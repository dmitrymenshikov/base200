package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// validateSFTPUsername uses the same UNIX login space as panel accounts: extra
// FTP logins may be chosen freely, without a b2s- prefix.
func validateSFTPUsername(username string) error {
	if !unixLoginRe.MatchString(username) {
		return fmt.Errorf("invalid SFTP username %q", username)
	}
	if reservedUnixLogins[username] {
		return fmt.Errorf("UNIX username %q is reserved", username)
	}
	return nil
}

// sftpOwnerOrAdmin reports whether the caller may manage this account.
func (s *Server) sftpOwnerOrAdmin(r *http.Request, acc *store.SFTPAccount) bool {
	p := principalFrom(r)
	if p == nil {
		return false
	}
	return p.Role == "admin" || p.UserID == acc.UserID
}

// sftpAccountView adds the connection details the Web UI needs to show: the
// chroot directory, sshd port and human-readable owner/site names. The core
// never returns a stored password - it is shown once on creation only.
type sftpAccountView struct {
	store.SFTPAccount
	Home          string `json:"home"`
	Port          int    `json:"port"`
	SiteDomain    string `json:"site_domain"`
	OwnerUsername string `json:"owner_username"`
}

// sftpHome is the UNIX home of the panel user who owns the account. All of
// that user's sites live inside it, so an SFTP login can edit their files.
func (s *Server) sftpHome(ctx context.Context, userID int64) string {
	if su, err := s.store.GetSystemUser(ctx, userID); err == nil && su.Home != "" {
		return su.Home
	}
	return ""
}

func (s *Server) sftpAccountHome(ctx context.Context, acc store.SFTPAccount) string {
	if home := s.sftpHome(ctx, acc.UserID); home != "" {
		return home
	}
	// Legacy account created before sites were moved into the user's home.
	if acc.SiteID > 0 {
		if site, err := s.store.GetSiteByID(ctx, acc.SiteID); err == nil {
			return filepath.Join(site.Root, "sftp")
		}
	}
	return ""
}

func (s *Server) sftpView(ctx context.Context, acc store.SFTPAccount) sftpAccountView {
	v := sftpAccountView{SFTPAccount: acc, Port: 22, Home: s.sftpAccountHome(ctx, acc)}
	if acc.SiteID > 0 {
		if site, err := s.store.GetSiteByID(ctx, acc.SiteID); err == nil {
			v.SiteDomain = site.Domain
		}
	}
	if u, err := s.store.GetUserByID(ctx, acc.UserID); err == nil {
		v.OwnerUsername = u.Username
	}
	return v
}

func jsonDecode(w http.ResponseWriter, r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return err
	}
	return nil
}

// canReadSite enforces owner checks for non-admin users.
func (s *Server) canReadSite(r *http.Request, siteID int64) bool {
	p := principalFrom(r)
	if p == nil {
		return false
	}
	if p.Role == "admin" {
		return true
	}
	ok, err := s.store.UserOwnsSite(r.Context(), p.UserID, siteID)
	return err == nil && ok
}

func (s *Server) getUserSites(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	p := principalFrom(r)
	if !isAdmin(r) && (p == nil || p.UserID != id) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	ids, err := s.store.UserSiteIDs(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if ids == nil {
		ids = []int64{}
	}
	writeJSON(w, http.StatusOK, ids)
}

func (s *Server) setUserSites(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	usr, err := s.store.GetUserByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "user")
		return
	}
	var req struct {
		SiteIDs []int64 `json:"site_ids"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	for _, siteID := range req.SiteIDs {
		if _, err := s.store.GetSiteByID(r.Context(), siteID); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "unknown site id "+strconv.FormatInt(siteID, 10))
			return
		}
	}
	oldIDs, _ := s.store.UserSiteIDs(r.Context(), id)
	if err := s.store.SetUserSites(r.Context(), id, req.SiteIDs); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	// user assign/unassign is an ownership change, not an extra ACL: a site
	// lives in one user's home and is chowned to that account. Transfer every
	// assigned site to this user and give unassigned sites a fallback owner.
	assigned := make(map[int64]bool, len(req.SiteIDs))
	for _, siteID := range req.SiteIDs {
		assigned[siteID] = true
		if err := s.store.SetSiteOwners(r.Context(), siteID, []int64{id}); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	for _, siteID := range oldIDs {
		if assigned[siteID] {
			continue
		}
		owners, err := s.store.SiteOwnerIDs(r.Context(), siteID)
		if err == nil && len(owners) == 0 {
			if fallback, err := s.fallbackOwnerID(r.Context()); err == nil {
				_ = s.store.SetSiteOwners(r.Context(), siteID, []int64{fallback})
			}
		}
	}
	// Files of every assigned site belong to that user's UNIX account, and
	// php-fpm must run under it so uploaded files stay owned by the client.
	if usr.SystemUser != "" {
		for _, siteID := range req.SiteIDs {
			site, err := s.store.GetSiteByID(r.Context(), siteID)
			if err != nil {
				continue
			}
			_ = s.helper.Chown(site.Root, usr.SystemUser, true)
			_ = s.applySite(r.Context(), site)
		}
	}
	s.audit(r, "user.sites.update", "user:"+strconv.FormatInt(id, 10),
		map[string]any{"site_ids": req.SiteIDs})
	writeJSON(w, http.StatusOK, map[string]any{"user_id": id, "site_ids": req.SiteIDs})
}

type createSFTPRequest struct {
	UserID    int64  `json:"user_id"`
	SiteID    int64  `json:"site_id"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	PublicKey string `json:"public_key"`
}

func (s *Server) listSFTP(w http.ResponseWriter, r *http.Request) {
	userID := int64(0)
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		userID = p.UserID
	}
	list, err := s.store.ListSFTPAccounts(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	views := make([]sftpAccountView, 0, len(list))
	for _, acc := range list {
		views = append(views, s.sftpView(r.Context(), acc))
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) createSFTP(w http.ResponseWriter, r *http.Request) {
	var req createSFTPRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	// A client may create extra FTP logins for their own account, within the
	// quota set by the administrator. The primary SFTP access already exists
	// for every panel account, so this is purely optional.
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if err := s.checkQuota(r.Context(), p.UserID, quotaSFTP); err != nil {
			s.writeQuotaError(w, err)
			return
		}
		req.UserID = p.UserID
		if req.SiteID > 0 && !s.canReadSite(r, req.SiteID) {
			writeError(w, http.StatusNotFound, "not_found", "site not found")
			return
		}
	}
	u, err := s.store.GetUserByID(r.Context(), req.UserID)
	if err != nil {
		s.writeStoreError(w, err, "user")
		return
	}
	// The site is an optional label only: chroot is always the owner's home,
	// so the account sees every site of that user.
	var site *store.Site
	if req.SiteID > 0 {
		site, err = s.store.GetSiteByID(r.Context(), req.SiteID)
		if err != nil {
			s.writeStoreError(w, err, "site")
			return
		}
	}
	username := strings.TrimSpace(req.Username)
	if username == "" {
		// CLI compatibility; the web form requires an explicit login.
		username = "b2s-" + u.Username
	}
	if err := validateSFTPUsername(username); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if username == u.SystemUser {
		writeError(w, http.StatusConflict, "conflict", "этот логин уже используется основным аккаунтом")
		return
	}
	if _, err := s.store.GetSFTPAccountByUsername(r.Context(), username); err == nil {
		writeError(w, http.StatusConflict, "conflict", "SFTP username already exists")
		return
	}
	password := req.Password
	if password == "" && req.PublicKey == "" {
		buf := make([]byte, 18)
		if _, err := rand.Read(buf); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		password = base64.RawURLEncoding.EncodeToString(buf)
	}
	home := s.sftpHome(r.Context(), u.ID)
	if home == "" {
		home = filepath.Join("/var/www/users", "b2u-"+u.Username)
	}
	if err := s.helper.SFTPAccount("create", username, home, password, req.PublicKey); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	siteID := int64(0)
	if site != nil {
		siteID = site.ID
	}
	acc, err := s.store.CreateSFTPAccount(r.Context(), u.ID, siteID, username, req.PublicKey, true)
	if err != nil {
		_ = s.helper.SFTPAccount("delete", username, home, "", "")
		s.writeStoreError(w, err, "sftp account")
		return
	}
	if err := s.regenerateSSHD(r); err != nil {
		writeError(w, http.StatusBadGateway, "sshd_error", err.Error())
		return
	}
	s.audit(r, "sftp.create", "sftp:"+username, map[string]any{
		"id": acc.ID, "user": u.Username, "site": siteID,
	})
	response := map[string]any{"account": s.sftpView(r.Context(), *acc)}
	if password != "" {
		response["password"] = password
	}
	writeJSON(w, http.StatusCreated, response)
}

func (s *Server) getSFTP(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid account id")
		return
	}
	acc, err := s.store.GetSFTPAccount(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "sftp account")
		return
	}
	if !s.sftpOwnerOrAdmin(r, acc) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	writeJSON(w, http.StatusOK, s.sftpView(r.Context(), *acc))
}

func (s *Server) updateSFTP(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid account id")
		return
	}
	acc, err := s.store.GetSFTPAccount(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "sftp account")
		return
	}
	if !s.sftpOwnerOrAdmin(r, acc) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	var req struct {
		IsActive  *bool   `json:"is_active"`
		Password  *string `json:"password"`
		PublicKey *string `json:"public_key"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if req.IsActive == nil && req.Password == nil && req.PublicKey == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "is_active, password or public_key is required")
		return
	}
	home := s.sftpAccountHome(r.Context(), *acc)
	if home == "" {
		writeError(w, http.StatusConflict, "conflict", "SFTP account has no owner home")
		return
	}
	if req.Password != nil && *req.Password != "" && len(*req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "bad_request", "password must be at least 8 characters")
		return
	}
	if req.Password != nil || req.PublicKey != nil {
		password, key := "", ""
		clearKey := false
		if req.Password != nil {
			password = *req.Password
		}
		if req.PublicKey != nil {
			key = strings.TrimSpace(*req.PublicKey)
			clearKey = key == ""
		}
		if err := s.helper.SFTPAccountUpdate(acc.Username, home, password, key, clearKey); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
		if req.PublicKey != nil {
			if err := s.store.SetSFTPPublicKey(r.Context(), id, key); err != nil {
				s.writeStoreError(w, err, "sftp account")
				return
			}
		}
	}
	if req.IsActive != nil {
		if err := s.store.SetSFTPActive(r.Context(), id, *req.IsActive); err != nil {
			s.writeStoreError(w, err, "sftp account")
			return
		}
		if err := s.regenerateSSHD(r); err != nil {
			_ = s.store.SetSFTPActive(r.Context(), id, acc.IsActive)
			writeError(w, http.StatusBadGateway, "sshd_error", err.Error())
			return
		}
	}
	s.audit(r, "sftp.update", "sftp:"+acc.Username, map[string]any{
		"is_active":        req.IsActive != nil && *req.IsActive,
		"password_changed": req.Password != nil && *req.Password != "",
		"key_changed":      req.PublicKey != nil,
	})
	acc, _ = s.store.GetSFTPAccount(r.Context(), id)
	writeJSON(w, http.StatusOK, s.sftpView(r.Context(), *acc))
}

// resetSFTPPassword generates a new password for an extra login and returns it
// once. The owner and an administrator may do this; no password is stored.
func (s *Server) resetSFTPPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid account id")
		return
	}
	acc, err := s.store.GetSFTPAccount(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "sftp account")
		return
	}
	if !s.sftpOwnerOrAdmin(r, acc) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	home := s.sftpAccountHome(r.Context(), *acc)
	if home == "" {
		writeError(w, http.StatusConflict, "conflict", "SFTP account has no owner home")
		return
	}
	buf := make([]byte, 18)
	if _, err := rand.Read(buf); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	password := base64.RawURLEncoding.EncodeToString(buf)
	if err := s.helper.SFTPAccountUpdate(acc.Username, home, password, "", false); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "sftp.password.reset", "sftp:"+acc.Username, nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"username": acc.Username, "password": password, "home": home,
	})
}

func (s *Server) deleteSFTP(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid account id")
		return
	}
	acc, err := s.store.GetSFTPAccount(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "sftp account")
		return
	}
	if !s.sftpOwnerOrAdmin(r, acc) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	if err := s.helper.SFTPAccount("delete", acc.Username, s.sftpAccountHome(r.Context(), *acc), "", ""); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if err := s.store.DeleteSFTPAccount(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "sftp account")
		return
	}
	if err := s.regenerateSSHD(r); err != nil {
		writeError(w, http.StatusBadGateway, "sshd_error", err.Error())
		return
	}
	s.audit(r, "sftp.delete", "sftp:"+acc.Username, nil)
	w.WriteHeader(http.StatusNoContent)
}

// regenerateSSHD writes Match blocks for every active SFTP account. The
// previous config is restored if validation fails.
func (s *Server) regenerateSSHD(r *http.Request) error {
	accounts, err := s.store.ListSFTPAccounts(r.Context(), 0)
	if err != nil {
		return err
	}
	var cfg strings.Builder
	cfg.WriteString("# Managed by Base200. Do not edit by hand.\n")
	for _, acc := range accounts {
		if !acc.IsActive {
			continue
		}
		home := s.sftpAccountHome(r.Context(), acc)
		if home == "" {
			continue
		}
		fmt.Fprintf(&cfg, "\nMatch User %s\n", acc.Username)
		fmt.Fprintf(&cfg, "    ChrootDirectory %s\n", home)
		// Extra logins are chrooted into the owner's home, so ~/.ssh would be
		// shared between all of them. Keep their keys in a per-login file.
		if filepath.Base(filepath.Clean(home)) != acc.Username {
			fmt.Fprintf(&cfg, "    AuthorizedKeysFile %s/%%u\n", helper.SFTPKeysDir)
		}
		cfg.WriteString("    ForceCommand internal-sftp\n")
		cfg.WriteString("    AllowTcpForwarding no\n")
		cfg.WriteString("    X11Forwarding no\n")
		cfg.WriteString("    PermitTTY no\n")
	}
	// Every panel account also has a UNIX user whose home is its SFTP root.
	systemUsers, err := s.store.ListSystemUsers(r.Context())
	if err != nil {
		return err
	}
	for _, su := range systemUsers {
		// SSH-enabled accounts keep a normal shell and are not chrooted; they
		// still get SFTP through the standard subsystem. Everyone else is
		// restricted to the chrooted SFTP-only Match block.
		if su.SSHAccess {
			continue
		}
		fmt.Fprintf(&cfg, "\nMatch User %s\n", su.Username)
		fmt.Fprintf(&cfg, "    ChrootDirectory %s\n", su.Home)
		cfg.WriteString("    ForceCommand internal-sftp\n")
		cfg.WriteString("    AllowTcpForwarding no\n")
		cfg.WriteString("    X11Forwarding no\n")
		cfg.WriteString("    PermitTTY no\n")
	}
	path := "/etc/ssh/sshd_config.d/base200.conf"
	existed, old, err := s.helper.ReadFile(path)
	if err != nil {
		return err
	}
	if err := s.helper.WriteConfig(path, cfg.String(), 0o600); err != nil {
		return err
	}
	valid, output, err := s.helper.SSHDTest()
	if err != nil || !valid {
		if existed {
			_ = s.helper.WriteConfig(path, string(old), 0o600)
		} else {
			_ = s.helper.RemovePath(path, false)
		}
		return fmt.Errorf("sshd -t failed: %s", strings.TrimSpace(output))
	}
	return s.helper.SSHDReload()
}
