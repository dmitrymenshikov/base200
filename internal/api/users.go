package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/auth"
	"github.com/dmitrymenshikov/base200/internal/store"
)

var usernameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,31}$`)

// unixLoginRe is the UNIX account name space: useradd accepts lowercase
// letters, digits, underscores and dashes, starting with a letter.
var unixLoginRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}[a-z0-9_]$`)

// reservedUnixLogins cannot be used as a panel account's UNIX login.
var reservedUnixLogins = map[string]bool{
	"root": true, "daemon": true, "bin": true, "sys": true, "sync": true,
	"games": true, "man": true, "lp": true, "mail": true, "news": true,
	"uucp": true, "proxy": true, "www-data": true, "backup": true, "list": true,
	"irc": true, "gnats": true, "nobody": true, "messagebus": true,
	"sshd": true, "nginx": true, "postgres": true, "mysql": true, "redis": true,
	"memcached": true, "sftpusers": true, "base200": true, "base200d": true,
	"base200helper": true, "systemd-network": true, "systemd-timesync": true,
	"systemd-resolve": true, "systemd-journal": true,
}

func validRole(role string) bool { return role == "admin" || role == "user" }

// userView adds the UNIX account fields the edit form needs. They live in
// system_users, not on the users row, so every user response is augmented.
type userView struct {
	store.User
	SystemHome   string `json:"system_home,omitempty"`
	SSHAccess    bool   `json:"ssh_access"`
	SSHPublicKey string `json:"ssh_public_key"`
}

func (s *Server) userView(r *http.Request, u store.User) userView {
	view := userView{User: u}
	if su, err := s.store.GetSystemUser(r.Context(), u.ID); err == nil {
		view.SystemHome = su.Home
		view.SSHAccess = su.SSHAccess
		view.SSHPublicKey = su.PublicKey
	}
	return view
}

func parseID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if users == nil {
		users = []store.User{}
	}
	// Each panel account has a UNIX account with its own directory. Expose it
	// so the UI can show it next to the user and after site creation.
	views := make([]userView, 0, len(users))
	for _, u := range users {
		views = append(views, s.userView(r, u))
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		Username       string `json:"username"`
		UnixLogin      string `json:"unix_login"`
		Email          string `json:"email"`
		Password       string `json:"password"`
		Role           string `json:"role"`
		CanCreateSites bool   `json:"can_create_sites"`
		LimitSites     *int64 `json:"limit_sites"`
		LimitDatabases *int64 `json:"limit_databases"`
		LimitSFTP      *int64 `json:"limit_sftp"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.Email = strings.TrimSpace(req.Email)
	if !usernameRe.MatchString(req.Username) {
		writeError(w, http.StatusBadRequest, "bad_request", "username must be 2-32 chars: lowercase letters, digits, _ or -")
		return
	}
	if req.Role == "" {
		req.Role = "user"
	}
	if !validRole(req.Role) {
		writeError(w, http.StatusBadRequest, "bad_request", "role must be admin or user")
		return
	}
	// The UNIX login is the SFTP/SSH login of the account and owns the home
	// where all of the user's sites live. It defaults to the panel username;
	// an administrator may choose another free name at creation time. It can
	// never be changed later because sites and ACLs refer to the home path.
	unixLogin := strings.TrimSpace(req.UnixLogin)
	if unixLogin == "" {
		unixLogin = req.Username
	}
	if !unixLoginRe.MatchString(unixLogin) {
		writeError(w, http.StatusBadRequest, "bad_request",
			"системный логин: 2–32 символа, строчные латинские буквы, цифры, _ или -, начинается с буквы")
		return
	}
	if reservedUnixLogins[unixLogin] {
		writeError(w, http.StatusBadRequest, "bad_request", "этот системный логин зарезервирован системой")
		return
	}
	if other, err := s.store.GetUserByUsername(r.Context(), unixLogin); err == nil && other.Username != req.Username {
		writeError(w, http.StatusConflict, "conflict", "этот системный логин уже занят другим аккаунтом панели")
		return
	}
	if len(req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "bad_request", "password must be at least 8 characters")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	u, err := s.store.CreateUser(r.Context(), req.Username, req.Email, hash, req.Role)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			writeError(w, http.StatusConflict, "conflict", "username already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	quota, quotaErr := quotaFromPointers(store.UserQuota{CanCreateSites: req.CanCreateSites, Sites: -1, Databases: -1, SFTP: -1},
		&req.CanCreateSites, req.LimitSites, req.LimitDatabases, req.LimitSFTP)
	if quotaErr != nil {
		_ = s.store.DeleteUser(r.Context(), u.ID)
		writeError(w, http.StatusBadRequest, "bad_request", quotaErr.Error())
		return
	}
	if err := s.store.SetUserQuota(r.Context(), u.ID, quota); err != nil {
		_ = s.store.DeleteUser(r.Context(), u.ID)
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}

	// Every panel account gets a real UNIX user (also its SFTP/SSH login).
	// New accounts use the login chosen by the administrator; older installs
	// keep their b2u-<login> names, which remain fully supported.
	sysUsername := unixLogin
	home := filepath.Join("/var/www/users", sysUsername)
	// The panel password is also the SFTP/SSH password: one credential per
	// account instead of a second random secret nobody can retrieve later.
	sftpPassword := req.Password
	rollback := func() {
		_ = s.helper.SFTPAccount("delete", sysUsername, home, "", "")
		_ = s.store.DeleteUser(r.Context(), u.ID)
	}
	// The helper creates and owns the home; doing it here as well would leave
	// an empty directory behind when the UNIX login is already taken.
	if err := s.helper.SFTPAccount("create", sysUsername, home, sftpPassword, ""); err != nil {
		rollback()
		writeError(w, http.StatusBadGateway, "helper_error", "system user: "+err.Error())
		return
	}
	if _, err := s.store.CreateSystemUser(r.Context(), u.ID, sysUsername, home); err != nil {
		rollback()
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.store.SetUserSystemUser(r.Context(), u.ID, sysUsername); err != nil {
		rollback()
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.regenerateSSHD(r); err != nil {
		rollback()
		writeError(w, http.StatusBadGateway, "sshd_error", err.Error())
		return
	}

	s.audit(r, "user.create", "user:"+u.Username, map[string]any{
		"id": u.ID, "role": u.Role, "system_user": sysUsername,
	})
	u, _ = s.store.GetUserByID(r.Context(), u.ID)
	writeJSON(w, http.StatusCreated, struct {
		userView
		SFTPPassword string `json:"sftp_password,omitempty"`
	}{userView: s.userView(r, *u), SFTPPassword: sftpPassword})
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	p := principalFrom(r)
	if p == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	if p.Role != "admin" && p.UserID != id {
		writeError(w, http.StatusForbidden, "forbidden", "cannot read another user")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), id)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.userView(r, *u))
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	var req struct {
		Email          *string `json:"email"`
		Role           *string `json:"role"`
		IsActive       *bool   `json:"is_active"`
		Password       *string `json:"password"`
		SSHAccess      *bool   `json:"ssh_access"`
		SSHPublicKey   *string `json:"ssh_public_key"`
		CanCreateSites *bool   `json:"can_create_sites"`
		LimitSites     *int64  `json:"limit_sites"`
		LimitDatabases *int64  `json:"limit_databases"`
		LimitSFTP      *int64  `json:"limit_sftp"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), id)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}

	email, role, active := u.Email, u.Role, u.IsActive
	if req.Email != nil {
		email = strings.TrimSpace(*req.Email)
	}
	if req.Role != nil {
		role = *req.Role
	}
	if !validRole(role) {
		writeError(w, http.StatusBadRequest, "bad_request", "role must be admin or user")
		return
	}
	if req.IsActive != nil {
		active = *req.IsActive
	}
	if req.Password != nil && len(*req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "bad_request", "password must be at least 8 characters")
		return
	}
	// Never remove the last active administrator, whether by demotion or disable.
	if u.Role == "admin" && u.IsActive && (role != "admin" || !active) {
		n, err := s.store.CountActiveAdmins(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if n <= 1 {
			writeError(w, http.StatusConflict, "conflict", "cannot remove the last active administrator")
			return
		}
	}
	if err := s.store.UpdateUser(r.Context(), id, email, role, active); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// Hosting permissions and quotas are optional in the patch: absent fields
	// keep their current value.
	quota, quotaErr := quotaFromPointers(store.UserQuota{
		CanCreateSites: u.CanCreateSites,
		Sites:          u.LimitSites,
		Databases:      u.LimitDatabases,
		SFTP:           u.LimitSFTP,
	}, req.CanCreateSites, req.LimitSites, req.LimitDatabases, req.LimitSFTP)
	if quotaErr != nil {
		writeError(w, http.StatusBadRequest, "bad_request", quotaErr.Error())
		return
	}
	if err := s.store.SetUserQuota(r.Context(), id, quota); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if req.Password != nil {
		hash, err := auth.HashPassword(*req.Password)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := s.store.UpdateUserPassword(r.Context(), id, hash); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		// Password change invalidates existing sessions for that user.
		if err := s.store.RevokeAllTokens(r.Context(), id); err != nil {
			s.log.Warn("revoke tokens after password change", "user", id, "error", err)
		}
	}

	// SSH access, the UNIX password and authorized_keys are optional. A
	// password change is also applied to the UNIX account, so SFTP/SSH use the
	// user's own password instead of the one-time random secret.
	if req.SSHAccess != nil || req.SSHPublicKey != nil || req.Password != nil {
		su, err := s.store.GetSystemUser(r.Context(), id)
		if err != nil {
			// A panel admin has no b2u-* account: a password change is fine,
			// but SSH settings cannot be applied.
			if req.SSHAccess != nil || req.SSHPublicKey != nil {
				writeError(w, http.StatusBadRequest, "no_system_user",
					"у пользователя нет UNIX-аккаунта; доступ по SSH недоступен")
				return
			}
		} else {
			sshAccess := su.SSHAccess
			if req.SSHAccess != nil {
				sshAccess = *req.SSHAccess
			}
			publicKey := su.PublicKey
			clearKey := false
			if req.SSHPublicKey != nil {
				publicKey = strings.TrimSpace(*req.SSHPublicKey)
				clearKey = publicKey == ""
			}
			plainPassword := ""
			if req.Password != nil {
				plainPassword = *req.Password
			}
			// First-time shell access needs a usable credential: the old SFTP
			// password was random and is unknown, so a key or a new password is
			// required.
			if sshAccess && !su.SSHAccess && publicKey == "" && plainPassword == "" {
				writeError(w, http.StatusBadRequest, "ssh_credentials_required",
					"для доступа по SSH укажите пароль или публичный ключ")
				return
			}
			if err := s.helper.ConfigureUserSSH(su.Username, su.Home, plainPassword, publicKey, sshAccess, clearKey); err != nil {
				writeError(w, http.StatusBadGateway, "helper_error", err.Error())
				return
			}
			if err := s.store.SetSystemUserSSH(r.Context(), id, sshAccess, publicKey); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
			if err := s.regenerateSSHD(r); err != nil {
				writeError(w, http.StatusBadGateway, "sshd_error", err.Error())
				return
			}
		}
	}

	fresh, err := s.store.GetUserByID(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "user.update", "user:"+fresh.Username, map[string]any{
		"id": fresh.ID, "role": fresh.Role, "is_active": fresh.IsActive,
		"password_changed": req.Password != nil,
		"ssh_access":       req.SSHAccess != nil && *req.SSHAccess,
		"ssh_key_changed":  req.SSHPublicKey != nil,
	})
	writeJSON(w, http.StatusOK, s.userView(r, *fresh))
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	if p := principalFrom(r); p != nil && p.UserID == id {
		writeError(w, http.StatusConflict, "conflict", "cannot delete your own account")
		return
	}
	u, err := s.store.GetUserByID(r.Context(), id)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if u.Role == "admin" && u.IsActive {
		n, err := s.store.CountActiveAdmins(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if n <= 1 {
			writeError(w, http.StatusConflict, "conflict", "cannot delete the last active administrator")
			return
		}
	}
	// Sites live inside the account's home: deleting the account without
	// moving them first would destroy the files and leave nginx/FPM pointing
	// into a removed directory. Transfer or delete them explicitly.
	if owned, err := s.store.CountSiteOwnership(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	} else if owned > 0 {
		writeError(w, http.StatusConflict, "user_owns_sites",
			"у пользователя есть сайты: сначала передайте их другому аккаунту или удалите")
		return
	}
	// Retire legacy per-site SFTP logins owned by this account before its
	// UNIX user disappears, so no orphaned system account is left behind.
	if accounts, err := s.store.ListSFTPAccounts(r.Context(), id); err == nil {
		for _, acc := range accounts {
			_ = s.helper.SFTPAccount("delete", acc.Username, s.sftpAccountHome(r.Context(), acc), "", "")
			_ = s.store.DeleteSFTPAccount(r.Context(), acc.ID)
		}
	}
	if su, err := s.store.GetSystemUser(r.Context(), id); err == nil {
		if err := s.helper.SFTPAccount("delete", su.Username, su.Home, "", ""); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
		_ = s.store.DeleteSystemUser(r.Context(), id)
		_ = s.regenerateSSHD(r)
	}
	if err := s.store.DeleteUser(r.Context(), id); err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "user.delete", "user:"+u.Username, map[string]any{"id": u.ID, "system_user": u.SystemUser})
	w.WriteHeader(http.StatusNoContent)
}
