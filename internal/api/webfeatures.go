package api

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/sites"
	"github.com/dmitrymenshikov/base200/internal/store"
)

var allowedFeatures = map[string]bool{
	"gzip": true, "brotli": true, "cache": true, "hotlink": true,
	"error_pages": true, "ip_whitelist": true, "ip_blacklist": true,
	"rate_limit": true, "basic_auth": true, "redirect": true,
	"maintenance": true,
}

func (s *Server) getSiteFeatures(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	list, err := s.store.ListSiteFeatures(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.Feature{}
	}
	sanitizeFeatureList(list)
	writeJSON(w, http.StatusOK, list)
}

// sanitizeFeatureList keeps legacy plaintext Basic Auth credentials out of API
// responses even if an older database somehow still contains them.
func sanitizeFeatureList(list []store.Feature) {
	for i := range list {
		if list[i].Feature == "basic_auth" {
			delete(list[i].Settings, "user")
			delete(list[i].Settings, "password")
		}
	}
}

// validateFeatureSettings fills defaults and rejects values that could inject
// nginx directives or make `nginx -t` fail. The settings map is mutated in
// place before it is stored.
func validateFeatureSettings(name string, settings map[string]string) error {
	return sites.NormalizeFeatureSettings(name, settings)
}

func (s *Server) setSiteFeatures(w http.ResponseWriter, r *http.Request) {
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
	var req struct {
		Features map[string]map[string]string `json:"features"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	for name, settings := range req.Features {
		if !allowedFeatures[name] {
			writeError(w, http.StatusBadRequest, "bad_request", "unknown feature "+name)
			return
		}
		if settings == nil {
			settings = map[string]string{}
		}
		if err := validateFeatureSettings(name, settings); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		enabled := settings["enabled"] == "1" || settings["enabled"] == "true"
		if name == "basic_auth" {
			// Credentials belong to basic_auth_users (hashed); never persist
			// the legacy plaintext user/password in site_features.
			delete(settings, "user")
			delete(settings, "password")
		}
		if enabled && name == "rate_limit" {
			zone := "limit_req_zone $binary_remote_addr zone=base200:10m rate=10r/s;\n"
			if err := s.helper.WriteConfig("/etc/nginx/conf.d/base200-zones.conf", zone, 0o644); err != nil {
				writeError(w, http.StatusBadGateway, "helper_error", err.Error())
				return
			}
		}
		if err := s.store.SetSiteFeature(r.Context(), id, name, enabled, settings); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if name == "basic_auth" && enabled {
			if err := s.rewriteBasicAuth(r, site); err != nil {
				writeError(w, http.StatusBadGateway, "helper_error", err.Error())
				return
			}
		}
	}
	if err := s.applySite(r.Context(), site); err != nil {
		writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
		return
	}
	s.audit(r, "site.features.update", "site:"+site.Name, map[string]any{"features": req.Features})
	list, _ := s.store.ListSiteFeatures(r.Context(), id)
	sanitizeFeatureList(list)
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) siteLogs(w http.ResponseWriter, r *http.Request) {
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
	kind := r.URL.Query().Get("file")
	if kind != "access" && kind != "error" {
		kind = "access"
	}
	path := sites.SiteLogPath(site.Name, kind)
	exists, data, truncated, err := s.helper.ReadFileTail(path)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if !exists {
		// Sites applied before per-site log policy still write into
		// /var/log/nginx; keep their journals readable until the next apply.
		path = fmt.Sprintf("/var/log/nginx/%s.%s.log", site.Name, kind)
		exists, data, truncated, err = s.helper.ReadFileTail(path)
		if err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	lines := []string{}
	if exists {
		text := string(data)
		if truncated {
			// The buffer starts in the middle of a line: drop that fragment.
			if i := strings.IndexByte(text, '\n'); i >= 0 {
				text = text[i+1:]
			}
		}
		all := strings.Split(strings.TrimSpace(text), "\n")
		limit := 100
		if n, err := strconv.Atoi(r.URL.Query().Get("lines")); err == nil && n > 0 && n < 1000 {
			limit = n
		}
		if len(all) > limit {
			all = all[len(all)-limit:]
		}
		lines = all
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": kind, "path": path, "lines": lines})
}

func (s *Server) bannedIPs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	out, err := s.helper.Fail2banBanned()
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"raw": out})
}

type ufwRequest struct {
	Action string `json:"action"`
	Port   int    `json:"port"`
}

func (s *Server) ufwAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req ufwRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	out, err := s.helper.UFW(req.Action, req.Port)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "security.ufw", "firewall", map[string]any{"action": req.Action, "port": req.Port})
	writeJSON(w, http.StatusOK, map[string]any{"raw": out})
}

func (s *Server) listCron(w http.ResponseWriter, r *http.Request) {
	userID := int64(0)
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		userID = p.UserID
	}
	list, err := s.store.ListCronJobs(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.CronJob{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createCron(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		UserID   int64  `json:"user_id"`
		SiteID   int64  `json:"site_id"`
		Schedule string `json:"schedule"`
		Command  string `json:"command"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if !validCronSchedule(req.Schedule) {
		writeError(w, http.StatusBadRequest, "bad_request", "cron schedule must have 5 fields")
		return
	}
	if req.Command == "" || strings.ContainsAny(req.Command, "\r\n") || len(req.Command) > 4096 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid cron command")
		return
	}
	if _, err := s.store.GetUserByID(r.Context(), req.UserID); err != nil {
		s.writeStoreError(w, err, "user")
		return
	}
	job, err := s.store.CreateCronJob(r.Context(), req.UserID, req.SiteID, req.Schedule, req.Command, true)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.regenerateCron(r); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "cron.create", fmt.Sprintf("cron:%d", job.ID), map[string]any{"user_id": req.UserID})
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) deleteCron(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid cron id")
		return
	}
	if err := s.store.DeleteCronJob(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "cron job")
		return
	}
	if err := s.regenerateCron(r); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "cron.delete", fmt.Sprintf("cron:%d", id), nil)
	w.WriteHeader(http.StatusNoContent)
}

var reManagedCronFile = regexp.MustCompile(`^base200-([0-9]+)$`)

// regenerateCron writes one crontab per user; jobs run as that account's UNIX
// user when present, otherwise as base200. Stale files for users without
// enabled jobs are removed so deleted/disabled jobs do not keep executing.
func (s *Server) regenerateCron(r *http.Request) error {
	list, err := s.store.ListCronJobs(r.Context(), 0)
	if err != nil {
		return err
	}
	byUser := map[int64][]store.CronJob{}
	active := map[int64]bool{}
	for _, job := range list {
		byUser[job.UserID] = append(byUser[job.UserID], job)
		if job.Enabled {
			active[job.UserID] = true
		}
	}
	for userID, jobs := range byUser {
		if !active[userID] {
			continue
		}
		runAs := "base200"
		if su, err := s.store.GetSystemUser(r.Context(), userID); err == nil && su.Username != "" {
			runAs = su.Username
		}
		var cfg strings.Builder
		cfg.WriteString("# Managed by Base200\n")
		for _, job := range jobs {
			if !job.Enabled {
				continue
			}
			// crontab(5): a bare % would start the command's standard input.
			fmt.Fprintf(&cfg, "%s %s %s\n", job.Schedule, runAs, escapeCronPercent(job.Command))
		}
		path := fmt.Sprintf("/etc/cron.d/base200-%d", userID)
		if err := s.helper.WriteConfig(path, cfg.String(), 0o644); err != nil {
			return err
		}
	}
	entries, err := s.helper.ListDir("/etc/cron.d")
	if err != nil {
		// Stale-file cleanup is best effort; the active crontabs were written.
		return nil
	}
	for _, entry := range entries {
		match := reManagedCronFile.FindStringSubmatch(entry.Name)
		if match == nil {
			continue
		}
		userID, err := strconv.ParseInt(match[1], 10, 64)
		if err != nil || active[userID] {
			continue
		}
		_ = s.helper.RemovePath("/etc/cron.d/"+entry.Name, false)
	}
	return nil
}
