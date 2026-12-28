package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/dmitrymenshikov/base200/internal/metrics"
)

func (s *Server) getMetrics(w http.ResponseWriter, r *http.Request) {
	m := s.currentMonitor()
	if m == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "metrics collector is not running")
		return
	}
	minutes := 10
	if raw := r.URL.Query().Get("minutes"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 1440 {
			writeError(w, http.StatusBadRequest, "invalid_request", "minutes must be 1..1440")
			return
		}
		minutes = v
	}
	latest, ok := m.Latest()
	writeJSON(w, http.StatusOK, map[string]any{
		"latest":   latest,
		"has_data": ok,
		"history":  m.History(minutes),
	})
}

func (s *Server) getMetricsStats(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	m := s.currentMonitor()
	if m == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "metrics collector is not running")
		return
	}
	writeJSON(w, http.StatusOK, m.Stats())
}

func (s *Server) listEvents(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	m := s.currentMonitor()
	if m == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "metrics collector is not running")
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 200 {
			writeError(w, http.StatusBadRequest, "invalid_request", "limit must be 1..200")
			return
		}
		limit = v
	}
	writeJSON(w, http.StatusOK, m.Events(limit))
}

// streamMetrics is an SSE endpoint. One message per sample is published by
// the monitor; kernel/threshold events arrive as "event" messages.
func (s *Server) streamMetrics(w http.ResponseWriter, r *http.Request) {
	m := s.currentMonitor()
	if m == nil {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "metrics collector is not running")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "internal", "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprint(w, "retry: 1000\n\n")
	flusher.Flush()

	id, ch := m.Subscribe()
	defer m.Unsubscribe(id)
	if latest, ok := m.Latest(); ok {
		writeSSE(w, "sample", latest)
		flusher.Flush()
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", msg.Event, msg.Data)
			flusher.Flush()
		case <-heartbeat.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

func writeSSE(w http.ResponseWriter, event string, data any) {
	body, err := json.Marshal(data)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, body)
}

func (s *Server) currentMonitor() *metrics.Monitor {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.monitor
}
