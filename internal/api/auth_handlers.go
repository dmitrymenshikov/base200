package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/auth"
)

var dummyHash string

func init() {
	// A valid hash lets failed logins for unknown users take the same path.
	dummyHash, _ = auth.HashPassword("base200-dummy-password")
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.limiter.allow("login:" + clientIP(r)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "too many login attempts; try again later")
		return
	}
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Name     string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "username and password are required")
		return
	}

	u, err := s.store.GetUserByUsername(r.Context(), req.Username)
	if err != nil {
		_, _ = auth.VerifyPassword(dummyHash, req.Password)
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	ok, err := auth.VerifyPassword(u.PasswordHash, req.Password)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	if !u.IsActive {
		writeError(w, http.StatusForbidden, "account_disabled", "account is disabled")
		return
	}

	plain, hash, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "cannot generate token")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = "api"
	}
	tok, err := s.store.CreateToken(r.Context(), u.ID, name, hash, s.tokenTTL())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "cannot store token")
		return
	}
	s.auditAs(r, u.Username, "auth.login", "user:"+u.Username, map[string]any{"token_id": tok.ID, "token_name": tok.Name})
	writeJSON(w, http.StatusOK, map[string]any{
		"token":      plain,
		"token_type": "Bearer",
		"expires_at": tok.ExpiresAt,
		"user":       u,
	})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil || p.TokenID == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.store.RevokeToken(r.Context(), p.TokenID, p.UserID); err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "auth.logout", "token:"+itoa(p.TokenID), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if p.Local {
		writeJSON(w, http.StatusOK, map[string]any{
			"id": 0, "username": "local", "email": "", "role": "admin",
			"is_active": true, "local": true,
		})
		return
	}
	u, err := s.userFromRequest(r)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "user no longer exists")
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// changePassword is the self-service counterpart of the admin-only PATCH
// /users/{id}: a signed-in operator proves the old password and sets a new
// one without being able to change their role or disable their account.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil {
		writeError(w, http.StatusForbidden, "forbidden", "authentication required")
		return
	}
	var req struct {
		UserID          int64  `json:"user_id"`
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	// The panel talks over the trusted local socket, where identity comes from
	// the authenticated panel session rather than from a bearer token. Remote
	// callers are always identified by their token and cannot pick a user.
	userID, keepTokenID := p.UserID, p.TokenID
	if p.Local {
		userID, keepTokenID = req.UserID, 0
		if userID <= 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "user_id is required for local calls")
			return
		}
	} else if req.UserID != 0 && req.UserID != userID {
		writeError(w, http.StatusForbidden, "forbidden", "cannot change another user's password")
		return
	}
	if req.CurrentPassword == "" || req.NewPassword == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "current and new password are required")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "bad_request", "password must be at least 8 characters")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), userID)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	ok, err := auth.VerifyPassword(u.PasswordHash, req.CurrentPassword)
	if err != nil || !ok {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "current password is incorrect")
		return
	}
	hash, err := auth.HashPassword(req.NewPassword)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.store.UpdateUserPassword(r.Context(), u.ID, hash); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// Other sessions and API tokens must stop working; a remote caller's own
	// token stays valid so the change does not log them out mid-request.
	if err := s.store.RevokeAllTokensExcept(r.Context(), u.ID, keepTokenID); err != nil {
		s.log.Warn("revoke tokens after password change", "user", u.ID, "error", err)
	}
	s.audit(r, "auth.password.change", "user:"+u.Username, map[string]any{"token_id": keepTokenID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "password_changed": true})
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}
