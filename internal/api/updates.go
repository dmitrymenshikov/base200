package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/build"
	"github.com/dmitrymenshikov/base200/internal/update"
)

type installedStateJSON struct {
	Core       string `json:"core"`
	Web        string `json:"web"`
	Config     string `json:"config"`
	LastUpdate string `json:"last_update"`
	Result     string `json:"result"`
}

func (s *Server) currentUpdater() *update.Service {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.updates
}

func (s *Server) updateRunInfo() map[string]any {
	info := map[string]any{
		"running":  false,
		"state":    "unknown",
		"result":   "idle",
		"error":    "",
		"log_path": "",
		"log_tail": "",
	}
	if s.helper == nil {
		return info
	}
	st, err := s.helper.UpdateStatus()
	if err != nil {
		return info
	}
	info["running"] = st.Running
	info["state"] = st.State
	info["log_path"] = st.LogPath
	tail := strings.TrimSpace(string(st.LogTail))
	info["log_tail"] = tail
	if len(st.Installed) > 0 {
		var inst installedStateJSON
		if json.Unmarshal(st.Installed, &inst) == nil {
			info["installed_state"] = map[string]any{
				"core":        inst.Core,
				"web":         inst.Web,
				"config":      inst.Config,
				"last_update": inst.LastUpdate,
				"result":      inst.Result,
			}
			info["web_version"] = inst.Web
			info["last_update"] = inst.LastUpdate
			info["last_result"] = inst.Result
		}
	}
	result, errText := updateRunResult(st.Running, tail)
	info["result"] = result
	if errText != "" {
		info["error"] = errText
	}
	return info
}

func updateRunResult(running bool, tail string) (string, string) {
	if running {
		return "running", ""
	}
	if tail == "" {
		return "idle", ""
	}
	errText := ""
	for _, line := range strings.Split(tail, "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "error:") ||
			strings.Contains(line, "failure:") ||
			strings.Contains(line, "ОТКАТ НЕ УДАЛСЯ") {
			errText = line
		}
	}
	if errText != "" {
		return "failed", errText
	}
	if strings.Contains(tail, " complete") {
		return "ok", ""
	}
	if strings.Contains(tail, "started") {
		return "failed", "обновление не завершилось"
	}
	return "idle", ""
}

func (s *Server) updateOverviewPayload(ctx context.Context) map[string]any {
	state := update.State{Installed: build.Version}
	if svc := s.currentUpdater(); svc != nil {
		if got, err := svc.State(ctx); err == nil {
			state = got
		}
	}
	cfg := s.Config()
	return map[string]any{
		"installed":  build.Version,
		"commit":     build.Commit,
		"build_date": build.Date,
		"mirror":     cfg.UpdatesMirror,
		"auto":       cfg.UpdatesAuto,
		"check":      state,
		"run":        s.updateRunInfo(),
	}
}

func (s *Server) updateOverview(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.updateOverviewPayload(r.Context()))
}

func (s *Server) updateStatus(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.updateOverviewPayload(r.Context()))
}

func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	svc := s.currentUpdater()
	if svc == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "update service is not running")
		return
	}
	state, err := svc.Check(r.Context(), true)
	if err != nil && state.Installed == "" {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Server) updateStart(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	if err := s.helper.UpdateStart(); err != nil {
		msg := err.Error()
		if strings.Contains(strings.ToLower(msg), "already") {
			writeError(w, http.StatusConflict, "conflict", msg)
		} else {
			writeError(w, http.StatusBadGateway, "helper_error", msg)
		}
		return
	}
	payload := map[string]any{"installed": build.Version}
	if svc := s.currentUpdater(); svc != nil {
		if state, err := svc.State(r.Context()); err == nil {
			payload["available"] = state.Available
		}
	}
	s.audit(r, "system.update", "system", payload)
	writeJSON(w, http.StatusAccepted, map[string]any{"status": "started", "installed": build.Version})
}
