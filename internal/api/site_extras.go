package api

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/store"
)

var (
	htpasswdUserRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
	redirectCode   = map[int]bool{301: true, 302: true, 307: true, 308: true}
)

// getSiteDatabases returns the ids of databases attached to a site.
func (s *Server) getSiteDatabases(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	ids, err := s.store.SiteDatabaseIDs(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if ids == nil {
		ids = []int64{}
	}
	writeJSON(w, http.StatusOK, ids)
}

// setSiteDatabases binds databases to a site and rewrites the php-fpm pool so
// DB_HOST/DB_NAME/DB_USER/DB_PASS are available to the site runtime. The site
// owner may bind their own databases; the database ownership check below still
// prevents attaching somebody else's database.
func (s *Server) setSiteDatabases(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	var ids []int64
	if err := jsonDecode(w, r, &ids); err != nil {
		return
	}
	for _, dbID := range ids {
		db, err := s.store.GetDatabaseByID(r.Context(), dbID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("unknown database %d", dbID))
			return
		}
		if !s.canManageDatabase(r, db.OwnerID) {
			writeError(w, http.StatusForbidden, "forbidden", "cannot attach another owner's database")
			return
		}
	}
	if err := s.store.SetSiteDatabases(r.Context(), id, ids); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.applySite(r.Context(), site); err != nil {
		writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
		return
	}
	s.audit(r, "site.databases.update", "site:"+site.Name, map[string]any{"database_ids": ids})
	writeJSON(w, http.StatusOK, ids)
}

func (s *Server) basicAuthPath(site *store.Site) string {
	return fmt.Sprintf("/etc/nginx/.base200-%s.htpasswd", site.Name)
}

func (s *Server) rewriteBasicAuth(r *http.Request, site *store.Site) error {
	list, err := s.store.ListBasicAuthUsers(r.Context(), site.ID)
	if err != nil {
		return err
	}
	lines := make([]string, 0, len(list))
	for _, u := range list {
		lines = append(lines, u.Username+":"+u.PasswordHash)
	}
	// Always write the file, even when there are no users: enabling Basic Auth
	// with an empty file denies everyone and never leaves nginx pointing at a
	// missing file.
	return s.helper.BasicAuthWrite(s.basicAuthPath(site), lines)
}

func (s *Server) listBasicAuthUsers(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	list, err := s.store.ListBasicAuthUsers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.BasicAuthUser{}
	}
	writeJSON(w, http.StatusOK, list)
}

type basicAuthRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) createBasicAuthUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	var req basicAuthRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if !htpasswdUserRe.MatchString(req.Username) || len(req.Password) < 6 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid username or password (min 6 chars)")
		return
	}
	hash, err := s.helper.BasicAuthHash(req.Password)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	u, err := s.store.CreateBasicAuthUser(r.Context(), id, req.Username, hash)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.rewriteBasicAuth(r, site); err != nil {
		_ = s.store.DeleteBasicAuthUser(r.Context(), id, req.Username)
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "site.basic_auth.create", "site:"+site.Name, map[string]any{"user": req.Username})
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) updateBasicAuthUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	username := r.PathValue("username")
	var req basicAuthRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if len(req.Password) < 6 {
		writeError(w, http.StatusBadRequest, "bad_request", "password must be at least 6 characters")
		return
	}
	hash, err := s.helper.BasicAuthHash(req.Password)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if err := s.store.UpdateBasicAuthPassword(r.Context(), id, username, hash); err != nil {
		s.writeStoreError(w, err, "basic auth user")
		return
	}
	if err := s.rewriteBasicAuth(r, site); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "site.basic_auth.password", "site:"+site.Name, map[string]any{"user": username})
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) deleteBasicAuthUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	username := r.PathValue("username")
	if err := s.store.DeleteBasicAuthUser(r.Context(), id, username); err != nil {
		s.writeStoreError(w, err, "basic auth user")
		return
	}
	if err := s.rewriteBasicAuth(r, site); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "site.basic_auth.delete", "site:"+site.Name, map[string]any{"user": username})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listRedirects(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	list, err := s.store.ListRedirects(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.Redirect{}
	}
	writeJSON(w, http.StatusOK, list)
}

type redirectRequest struct {
	Source   string `json:"source"`
	Target   string `json:"target"`
	Code     int    `json:"code"`
	Priority int    `json:"priority"`
	Enabled  *bool  `json:"enabled"`
}

func validateRedirect(req *redirectRequest) error {
	if req.Source == "" || len(req.Source) > 512 || !strings.HasPrefix(req.Source, "/") ||
		strings.ContainsAny(req.Source, "\r\n{};") {
		return fmt.Errorf("source must start with / and contain no whitespace or braces")
	}
	if req.Target == "" || len(req.Target) > 512 || strings.ContainsAny(req.Target, "\r\n{};") {
		return fmt.Errorf("invalid redirect target")
	}
	if !redirectCode[req.Code] {
		return fmt.Errorf("code must be 301, 302, 307 or 308")
	}
	return nil
}

func (s *Server) createRedirect(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	var req redirectRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if req.Code == 0 {
		req.Code = 301
	}
	if req.Priority == 0 {
		req.Priority = 100
	}
	if err := validateRedirect(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	rule, err := s.store.CreateRedirect(r.Context(), id, req.Source, req.Target, req.Code, req.Priority, enabled)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.applySite(r.Context(), site); err != nil {
		_ = s.store.DeleteRedirect(r.Context(), rule.ID)
		writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
		return
	}
	s.audit(r, "site.redirect.create", "site:"+site.Name, map[string]any{"id": rule.ID})
	writeJSON(w, http.StatusCreated, rule)
}

func (s *Server) updateRedirect(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid redirect id")
		return
	}
	old, err := s.store.GetRedirect(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "redirect")
		return
	}
	if !s.canReadSite(r, old.SiteID) {
		writeError(w, http.StatusNotFound, "not_found", "redirect not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), old.SiteID)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	var req redirectRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if req.Source == "" {
		req.Source = old.Source
	}
	if req.Target == "" {
		req.Target = old.Target
	}
	if req.Code == 0 {
		req.Code = old.Code
	}
	if req.Priority == 0 {
		req.Priority = old.Priority
	}
	if err := validateRedirect(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	enabled := old.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if err := s.store.UpdateRedirect(r.Context(), id, req.Source, req.Target, req.Code, req.Priority, enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.applySite(r.Context(), site); err != nil {
		writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
		return
	}
	s.audit(r, "site.redirect.update", "site:"+site.Name, map[string]any{"id": id})
	updated, _ := s.store.GetRedirect(r.Context(), id)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteRedirect(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid redirect id")
		return
	}
	rule, err := s.store.GetRedirect(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "redirect")
		return
	}
	if !s.canReadSite(r, rule.SiteID) {
		writeError(w, http.StatusNotFound, "not_found", "redirect not found")
		return
	}
	site, _ := s.store.GetSiteByID(r.Context(), rule.SiteID)
	if err := s.store.DeleteRedirect(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if site != nil {
		if err := s.applySite(r.Context(), site); err != nil {
			writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
			return
		}
	}
	s.audit(r, "site.redirect.delete", "site:"+site.Name, map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

// updateCron edits schedule/command of an existing job and regenerates the
// system crontab. Toggle-only changes keep working through the same method.
func (s *Server) updateCron(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid cron id")
		return
	}
	job, err := s.store.GetCronJob(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "cron job")
		return
	}
	var req struct {
		Schedule *string `json:"schedule"`
		Command  *string `json:"command"`
		SiteID   *int64  `json:"site_id"`
		Enabled  *bool   `json:"enabled"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	schedule, command, siteID, enabled := job.Schedule, job.Command, job.SiteID, job.Enabled
	if req.Schedule != nil {
		schedule = *req.Schedule
	}
	if req.Command != nil {
		command = *req.Command
	}
	if req.SiteID != nil {
		siteID = *req.SiteID
	}
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if !validCronSchedule(schedule) ||
		command == "" || strings.ContainsAny(command, "\r\n") {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid schedule or command")
		return
	}
	if err := s.store.UpdateCronJob(r.Context(), id, siteID, schedule, command, enabled); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.regenerateCron(r); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "cron.update", "cron:"+strconv64(id), nil)
	updated, _ := s.store.GetCronJob(r.Context(), id)
	writeJSON(w, http.StatusOK, updated)
}

func strconv64(v int64) string { return fmt.Sprintf("%d", v) }

// siteView enriches a site with ownership and database bindings. Ownership
// lives in user_sites; exposing it here lets the panel render owner selectors
// without a second round trip, while the underlying sites table stays stable.
type SiteView struct {
	store.Site
	OwnerIDs    []int64 `json:"owner_ids"`
	DatabaseIDs []int64 `json:"database_ids"`
	// Paths are computed for the Web UI: every user and every site has its own
	// directory, and the operator should see them right after creation.
	OwnerHome  string `json:"owner_home,omitempty"`
	PublicRoot string `json:"public_root,omitempty"`
}

func (s *Server) siteViews(ctx context.Context, sites []store.Site) ([]SiteView, error) {
	out := make([]SiteView, 0, len(sites))
	for _, site := range sites {
		view := SiteView{
			Site: site, OwnerIDs: []int64{}, DatabaseIDs: []int64{},
			PublicRoot: site.Root + "/public",
		}
		if ids, err := s.store.SiteOwnerIDs(ctx, site.ID); err == nil {
			view.OwnerIDs = ids
			if len(ids) > 0 {
				if su, err := s.store.GetSystemUser(ctx, ids[0]); err == nil {
					view.OwnerHome = su.Home
				}
			}
		}
		if ids, err := s.store.SiteDatabaseIDs(ctx, site.ID); err == nil {
			view.DatabaseIDs = ids
		}
		out = append(out, view)
	}
	return out, nil
}

// siteOwnerAccount returns the UNIX account that owns a site's files. Sites
// without an owner keep running as www-data. Each owner has a private primary
// group with the same name; the pool and site files use it.
func (s *Server) siteOwnerAccount(ctx context.Context, siteID int64) (string, string) {
	owner, group := "www-data", "www-data"
	ids, err := s.store.SiteOwnerIDs(ctx, siteID)
	if err != nil || len(ids) == 0 {
		return owner, group
	}
	if su, err := s.store.GetSystemUser(ctx, ids[0]); err == nil && su.Username != "" {
		owner = su.Username
		group = su.Username
	}
	return owner, group
}

func (s *Server) SiteView(ctx context.Context, site *store.Site) SiteView {
	views, _ := s.siteViews(ctx, []store.Site{*site})
	if len(views) == 0 {
		return SiteView{Site: *site}
	}
	return views[0]
}

// applySiteWithEnv is a thin wrapper used by applySite in sites.go; declared
// here so both files share the same secret cipher without an import cycle.
func (s *Server) databaseEnvForSite(ctx context.Context, siteID int64) map[string]string {
	if s.secrets == nil {
		return nil
	}
	env, err := s.store.DatabaseEnv(ctx, siteID, s.secrets.Decrypt)
	if err != nil {
		return nil
	}
	return env
}

// siteUsageResponse is a read-only snapshot used by the site detail page.
type siteUsageResponse struct {
	SiteBytes  int64           `json:"site_bytes"`
	Databases  []databaseUsage `json:"databases"`
	TotalBytes int64           `json:"total_bytes"`
	Error      string          `json:"error,omitempty"`
}

type databaseUsage struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Bytes int64  `json:"bytes"`
	Error string `json:"error,omitempty"`
}

// getSiteUsage reports how much disk the site files and its bound databases
// occupy. Files are measured through the root helper's fixed dirsize call:
// site directories are 0770 and the daemon user base200 cannot traverse them,
// so running `du` from the daemon always failed. Database sizes come from the
// same helper (the panel never connects to a site's DBMS itself).
func (s *Server) getSiteUsage(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}

	usage := siteUsageResponse{Databases: []databaseUsage{}}
	root := filepath.Clean(site.Root)
	if strings.HasPrefix(root, "/var/www/") && root != "/var/www" {
		if s.helper == nil {
			usage.Error = "не удалось измерить каталог сайта"
		} else if size, err := s.helper.DirSize(root); err != nil {
			usage.Error = "не удалось измерить каталог сайта"
		} else {
			usage.SiteBytes = size
		}
	} else {
		usage.Error = "небезопасный путь каталога сайта"
	}
	usage.TotalBytes = usage.SiteBytes

	ids, err := s.store.SiteDatabaseIDs(r.Context(), id)
	if err == nil {
		for _, dbID := range ids {
			db, dbErr := s.store.GetDatabaseByID(r.Context(), dbID)
			if dbErr != nil {
				continue
			}
			row := databaseUsage{ID: dbID, Name: db.Name}
			if s.helper != nil && (db.Engine == "postgresql" || db.Engine == "mysql") {
				data, callErr := s.helper.Database("size", db.Engine, "", "", "", db.Name)
				if callErr != nil {
					row.Error = "БД недоступна"
				} else if raw := strings.TrimSpace(data["bytes"]); raw != "" {
					row.Bytes, _ = strconv.ParseInt(raw, 10, 64)
				}
			} else {
				row.Error = "размер БД недоступен"
			}
			usage.Databases = append(usage.Databases, row)
			usage.TotalBytes += row.Bytes
		}
	}

	writeJSON(w, http.StatusOK, usage)
}
