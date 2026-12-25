package api

import (
	"net/http"
	"strconv"

	"github.com/dmitrymenshikov/base200/internal/siteusage"
)

func validUsageWindow(window string) bool {
	for _, candidate := range siteusage.Windows {
		if window == candidate {
			return true
		}
	}
	return false
}

// siteUsage serves the diagnostics "Сайты" block: per-site requests, errors,
// CPU, RSS and disk for one window. A client sees only their own sites.
func (s *Server) siteUsage(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	if window == "" {
		window = siteusage.WindowHour
	}
	if !validUsageWindow(window) {
		writeError(w, http.StatusBadRequest, "bad_request", "window must be 1h, 24h, 7d or 30d")
		return
	}

	allowed := map[int64]bool(nil)
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		owned, err := s.store.UserSiteIDs(r.Context(), p.UserID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		allowed = make(map[int64]bool, len(owned))
		for _, id := range owned {
			allowed[id] = true
		}
	}

	rows := []siteusage.Stats{}
	if s.usage != nil {
		rows = s.usage.Stats(window)
	}
	out := make([]siteusage.Stats, 0, len(rows))
	for _, row := range rows {
		if allowed != nil && !allowed[row.SiteID] {
			continue
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window":    window,
		"collector": s.usage != nil,
		"sites":     out,
	})
}

// siteUsageSeries serves the latency chart of one site: zero-filled points
// with requests, avg/p95/max latency and upstream time for the chosen window.
func (s *Server) siteUsageSeries(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusForbidden, "forbidden", "site belongs to another owner")
		return
	}
	window := r.URL.Query().Get("window")
	if window == "" {
		window = siteusage.WindowDay
	}
	if !validUsageWindow(window) {
		writeError(w, http.StatusBadRequest, "bad_request", "window must be 1h, 24h, 7d or 30d")
		return
	}
	points := []siteusage.Point{}
	summary := siteusage.Point{}
	prevSummary := siteusage.Point{}
	if s.usage != nil {
		points = s.usage.Series(id, window)
		summary = s.usage.Summary(id, window)
		prevSummary = s.usage.PreviousSummary(r.Context(), id, window)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site_id":      id,
		"window":       window,
		"collector":    s.usage != nil,
		"summary":      summary,
		"summary_prev": prevSummary,
		"points":       points,
	})
}

// siteUsagePaths serves the slowest request paths of one site (avg/p95/max,
// requests, 5xx) aggregated from hourly path buckets.
func (s *Server) siteUsagePaths(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusForbidden, "forbidden", "site belongs to another owner")
		return
	}
	window := r.URL.Query().Get("window")
	if window == "" {
		window = siteusage.WindowDay
	}
	if !validUsageWindow(window) {
		writeError(w, http.StatusBadRequest, "bad_request", "window must be 1h, 24h, 7d or 30d")
		return
	}
	minRequests := int64(1)
	if raw := r.URL.Query().Get("min_requests"); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			minRequests = parsed
		}
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 100 {
		limit = 100
	}
	out := []siteusage.PathStat{}
	if s.usage != nil {
		rows, err := s.usage.Paths(r.Context(), id, window, minRequests, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		out = rows
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site_id": id,
		"window":  window,
		"paths":   out,
	})
}
