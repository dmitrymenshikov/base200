package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/services"
	"github.com/dmitrymenshikov/base200/internal/store"
)

func (s *Server) listServices(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	list, err := s.store.ListServices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	for i := range list {
		s.syncService(r, &list[i])
	}
	if list == nil {
		list = []store.Service{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getService(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	svc, err := s.store.GetService(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, err, "service")
		return
	}
	s.syncService(r, svc)
	writeJSON(w, http.StatusOK, svc)
}

// syncService refreshes the systemd state of an installed service.
func (s *Server) syncService(r *http.Request, svc *store.Service) {
	if !svc.Installed {
		svc.Status = "not_installed"
		svc.Detail = "пакет не установлен — нажмите «Установить»"
		return
	}
	out, err := s.helper.ServiceUnit(svc.Unit, "status")
	if err != nil {
		svc.Status = "unknown"
		svc.Detail = strings.TrimSpace(err.Error())
		return
	}
	// Some units (e.g. postgresql) report "active (exited)" while healthy.
	active := strings.Contains(out, "Active: active")
	if active != svc.Active {
		svc.Active = active
		_ = s.store.SetServiceActive(r.Context(), svc.Name, active)
	}
	if active {
		svc.Status = "active"
	} else {
		svc.Status = "inactive"
	}
	// The full `systemctl status` output is far too verbose for a table cell.
	// Show only how long the unit has been in its current state (uptime).
	svc.Detail = serviceUptime(out)
}

// serviceUptime extracts the short uptime from a `systemctl status` line like
// "Active: active (running) since Wed 2026-11-25 10:32:31 +05; 4h 5min ago".
func serviceUptime(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if !strings.Contains(line, "Active:") {
			continue
		}
		pos := strings.LastIndex(line, ";")
		if pos < 0 {
			continue
		}
		uptime := strings.TrimSpace(line[pos+1:])
		uptime = strings.TrimSuffix(uptime, " ago")
		uptime = strings.NewReplacer(
			"ms", " мс", " days", " д", " day", " д",
			"weeks", " нед", "week", " нед",
			"months", " мес", "month", " мес",
			"years", " г", "year", " г",
			"min", " мин", "h", " ч", "s", " с",
		).Replace(uptime)
		return uptime
	}
	return ""
}

func (s *Server) installService(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	def, ok := services.Get(name)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown service "+name)
		return
	}
	svc, err := s.store.GetService(r.Context(), name)
	if err != nil {
		s.writeStoreError(w, err, "service")
		return
	}
	if svc.Installed {
		writeError(w, http.StatusConflict, "already_installed", "service "+name+" is already installed")
		return
	}
	payload, _ := json.Marshal(map[string]string{"name": def.Name})
	job, err := s.store.CreateJob(r.Context(), "service.install", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "service.install", "service:"+name, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) removeService(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	if _, ok := services.Get(name); !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown service "+name)
		return
	}
	payload, _ := json.Marshal(map[string]string{"name": name})
	job, err := s.store.CreateJob(r.Context(), "service.remove", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "service.remove", "service:"+name, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) serviceAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	svc, err := s.store.GetService(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, err, "service")
		return
	}
	if !svc.Installed {
		writeError(w, http.StatusConflict, "not_installed",
			"service "+svc.Name+" is not installed; install it before start/restart")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	switch req.Action {
	case "start", "stop", "restart", "reload":
	default:
		writeError(w, http.StatusBadRequest, "bad_request", "action must be start, stop, restart or reload")
		return
	}
	out, err := s.helper.ServiceUnit(svc.Unit, req.Action)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if req.Action == "start" || req.Action == "restart" || req.Action == "reload" {
		svc.Active = true
	} else {
		svc.Active = false
	}
	_ = s.store.SetServiceActive(r.Context(), svc.Name, svc.Active)
	s.audit(r, "service."+req.Action, "service:"+svc.Name, nil)
	writeJSON(w, http.StatusOK, map[string]any{"name": svc.Name, "status": out, "active": svc.Active})
}

type serviceConfigPatch struct {
	Port     *int    `json:"port"`
	MemoryMB *int    `json:"memory_mb"`
	Bind     *string `json:"bind"`
}

func (s *Server) updateService(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	name := r.PathValue("name")
	def, ok := services.Get(name)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown service "+name)
		return
	}
	svc, err := s.store.GetService(r.Context(), name)
	if err != nil {
		s.writeStoreError(w, err, "service")
		return
	}
	var patch serviceConfigPatch
	if err := jsonDecode(w, r, &patch); err != nil {
		return
	}
	if patch.Port != nil {
		if *patch.Port < 1 || *patch.Port > 65535 {
			writeError(w, http.StatusBadRequest, "bad_request", "port must be 1..65535")
			return
		}
		svc.Port = *patch.Port
	}
	if patch.MemoryMB != nil {
		if *patch.MemoryMB < 16 || *patch.MemoryMB > 65536 {
			writeError(w, http.StatusBadRequest, "bad_request", "memory_mb must be 16..65536")
			return
		}
		svc.MemoryMB = *patch.MemoryMB
	}
	if patch.Bind != nil {
		if *patch.Bind != "127.0.0.1" && *patch.Bind != "0.0.0.0" && *patch.Bind != "localhost" {
			writeError(w, http.StatusBadRequest, "bad_request", "bind must be localhost")
			return
		}
		svc.Bind = *patch.Bind
	}
	config, err := services.RenderConfig(def, svc)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	old := svc.Config
	if err := s.helper.WriteConfig(def.ConfigPath, config, 0o644); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if svc.Installed {
		if _, err := s.helper.ServiceUnit(svc.Unit, "restart"); err != nil {
			if old != "" {
				_ = s.helper.WriteConfig(def.ConfigPath, old, 0o644)
			}
			_, _ = s.helper.ServiceUnit(svc.Unit, "restart")
			writeError(w, http.StatusBadGateway, "service_error", err.Error())
			return
		}
	}
	if err := s.store.UpdateServiceConfig(r.Context(), name, svc.Port, svc.MemoryMB, svc.Bind, config); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "service.config.update", "service:"+name,
		map[string]any{"port": svc.Port, "memory_mb": svc.MemoryMB, "bind": svc.Bind})
	svc, _ = s.store.GetService(r.Context(), name)
	writeJSON(w, http.StatusOK, svc)
}
