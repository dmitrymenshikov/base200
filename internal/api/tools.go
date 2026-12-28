package api

import (
	"encoding/json"
	"net/http"

	"github.com/dmitrymenshikov/base200/internal/tools"
)

// toolRow is the panel-facing view of the CLI tool registry.
type toolRow struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Packages    []string `json:"packages"`
	Installed   bool     `json:"installed"`
}

func (s *Server) listTools(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	rows := make([]toolRow, 0, len(tools.All()))
	for _, def := range tools.All() {
		rows = append(rows, toolRow{
			Key: def.Key, Name: def.Name, Description: def.Description,
			Packages: def.Packages, Installed: def.Installed(),
		})
	}
	writeJSON(w, http.StatusOK, rows)
}

func (s *Server) installTool(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	key := r.PathValue("key")
	def, ok := tools.Get(key)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown tool "+key)
		return
	}
	if def.Installed() {
		writeError(w, http.StatusConflict, "already_installed", def.Name+" is already installed")
		return
	}
	payload, _ := json.Marshal(map[string]string{"key": key})
	job, err := s.store.CreateJob(r.Context(), "tool.install", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "tool.install", "tool:"+key, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) removeTool(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	key := r.PathValue("key")
	def, ok := tools.Get(key)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown tool "+key)
		return
	}
	if !def.Installed() {
		writeError(w, http.StatusConflict, "not_installed", def.Name+" is not installed")
		return
	}
	payload, _ := json.Marshal(map[string]string{"key": key})
	job, err := s.store.CreateJob(r.Context(), "tool.remove", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "tool.remove", "tool:"+key, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}
