package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/build"
	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/sites"
)

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	cfg := s.Config()
	helperOK := true
	daemonUnit := "unknown"
	if s.helper == nil {
		helperOK = false
	} else if err := s.helper.Ping(); err != nil {
		helperOK = false
		s.log.Warn("helper unreachable", "error", err)
	} else if st, err := s.helper.SystemctlStatus("base200d"); err == nil {
		daemonUnit = st
	}
	dbOK := s.store != nil && s.store.DB.Ping() == nil

	resp := map[string]any{
		"service":        "base200",
		"version":        build.Version,
		"commit":         build.Commit,
		"build_date":     build.Date,
		"uptime_seconds": int(time.Since(s.started).Seconds()),
		"time":           time.Now().UTC().Format(time.RFC3339),
		"config": map[string]any{
			"panel_domain":   cfg.PanelDomain,
			"updates_mirror": cfg.UpdatesMirror,
			"updates_auto":   cfg.UpdatesAuto,
			"php_default":    cfg.PHPDefault,
			"remote_api":     cfg.APIRemote,
		},
		"helper":   map[string]any{"reachable": helperOK, "base200d": daemonUnit},
		"database": map[string]any{"ok": dbOK},
	}
	writeJSON(w, http.StatusOK, resp)
}

// bootUnits is the set of modules that must be enabled at boot and active
// after a reboot: Base200 itself, the web stack, and everything the panel
// installed through its own registries.
func (s *Server) bootUnits(r *http.Request) []string {
	units := []string{"base200helper", "base200d", "nginx", "ssh", "fail2ban", "cron"}
	seen := make(map[string]bool, len(units))
	add := func(unit string) {
		if unit == "" || seen[unit] {
			return
		}
		seen[unit] = true
		units = append(units, unit)
	}
	for _, unit := range units {
		seen[unit] = true
	}
	if version := strings.TrimSpace(s.Config().PHPDefault); version != "" {
		add("php" + version + "-fpm")
	}
	if s.store != nil {
		if versions, err := s.store.ListPHPVersions(r.Context()); err == nil {
			for _, version := range versions {
				if version.Installed && version.Enabled {
					add("php" + strings.TrimSpace(version.Version) + "-fpm")
				}
			}
		}
		if services, err := s.store.ListServices(r.Context()); err == nil {
			for _, svc := range services {
				if svc.Installed {
					add(svc.Unit)
				}
			}
		}
	}
	if s.helper != nil {
		if installed, _, _, err := s.helper.MailStatus(); err == nil && installed {
			add("postfix")
		}
	}
	return units
}

func enabledAtBoot(state string) bool {
	switch state {
	case "enabled", "enabled-runtime", "static", "generated", "indirect", "alias", "transient":
		return true
	}
	return false
}

// bootCheck is used by the dashboard after a reboot: it reports whether every
// required module is enabled at boot and currently active.
func (s *Server) bootCheck(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	units := s.bootUnits(r)
	checks := make([]map[string]any, 0, len(units))
	allOK := true
	for _, unit := range units {
		enabled, err := s.helper.UnitEnabled(unit)
		if err != nil {
			enabled = "unknown"
		}
		active, err := s.helper.SystemctlStatus(unit)
		if err != nil {
			active = "unknown"
		}
		ok := enabledAtBoot(enabled) && active == "active"
		if !ok {
			allOK = false
		}
		checks = append(checks, map[string]any{
			"unit": unit, "enabled": enabled, "active": active, "ok": ok,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": allOK, "units": checks})
}

// reboot schedules a graceful `systemctl reboot` through the root helper.
// The helper enables every required unit at boot first, so the panel, web
// server and installed services come back automatically.
func (s *Server) reboot(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	units := s.bootUnits(r)
	enabled, warnings, err := s.helper.SystemReboot(units)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "system.reboot", "system", map[string]any{
		"units": units, "enabled": enabled, "warnings": warnings,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "rebooting", "units": units,
		"enabled": enabled, "warnings": warnings,
	})
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.Config())
}

func (s *Server) patchConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if strings.TrimSpace(req.Key) == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "key is required")
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}

	if req.Key == "panel.domain" && strings.TrimSpace(req.Value) != "" {
		normalized, err := sites.NormalizeDomain(req.Value)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		req.Value = normalized
	}
	s.mu.Lock()
	updated := s.cfg
	if err := updated.Set(req.Key, req.Value); err != nil {
		s.mu.Unlock()
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	data, err := config.Marshal(updated)
	if err != nil {
		s.mu.Unlock()
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if err := s.helper.WriteConfig(s.configPath, string(data), 0o640); err != nil {
		s.mu.Unlock()
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.cfg = updated
	s.mu.Unlock()

	s.audit(r, "system.config.update", "config:"+req.Key, map[string]string{"key": req.Key, "value": req.Value})
	if req.Key == "panel.domain" {
		// The name lives in the nginx vhost and the panel's FPM pool as well:
		// apply it now, otherwise the panel answers 404 on the new host until
		// the next restart.
		if err := s.EnsurePanel(); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	if strings.HasPrefix(req.Key, "api.") {
		w.Header().Set("X-Base200-Restart-Required", "true")
	}
	writeJSON(w, http.StatusOK, updated)
}
