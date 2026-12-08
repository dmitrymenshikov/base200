package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := s.store.ListJobs(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if items == nil {
		items = []store.Job{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid job id")
		return
	}
	j, err := s.store.GetJob(r.Context(), id)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "not_found", "job not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) createJob(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "jobs_unavailable", "job runner is not configured")
		return
	}
	var req struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	payload := "{}"
	if len(req.Payload) > 0 {
		if !json.Valid(req.Payload) {
			writeError(w, http.StatusBadRequest, "bad_request", "payload must be valid JSON")
			return
		}
		payload = string(req.Payload)
	}
	j, err := s.jobs.Enqueue(r.Context(), req.Type, payload, actor(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.audit(r, "job.create", "job:"+strconv.FormatInt(j.ID, 10), map[string]any{"type": j.Type})
	writeJSON(w, http.StatusAccepted, j)
}
