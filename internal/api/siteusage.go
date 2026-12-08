package api

import (
	"net/http"

	"github.com/dmitrymenshikov/base200/internal/siteusage"
)

// siteUsage serves the diagnostics "Сайты" block: per-site requests, errors,
// CPU, RSS and disk for one window. A client sees only their own sites.
func (s *Server) siteUsage(w http.ResponseWriter, r *http.Request) {
	window := r.URL.Query().Get("window")
	if window == "" {
		window = siteusage.WindowHour
	}
	valid := false
	for _, candidate := range siteusage.Windows {
		if window == candidate {
			valid = true
			break
		}
	}
	if !valid {
		writeError(w, http.StatusBadRequest, "bad_request", "window must be 1h, 24h or 7d")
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
