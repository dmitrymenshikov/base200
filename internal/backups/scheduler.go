package backups

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

func fieldMatches(field string, value int) bool {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			return true
		}
		if strings.HasPrefix(part, "*/") {
			step, err := strconv.Atoi(strings.TrimPrefix(part, "*/"))
			if err == nil && step > 0 && value%step == 0 {
				return true
			}
			continue
		}
		if v, err := strconv.Atoi(part); err == nil && v == value {
			return true
		}
	}
	return false
}

// Due reports whether a 5-field schedule matches the given time.
func Due(schedule string, now time.Time) bool {
	fields := strings.Fields(schedule)
	if len(fields) != 5 {
		return false
	}
	values := []int{now.Minute(), now.Hour(), now.Day(), int(now.Month()), int(now.Weekday())}
	for i, f := range fields {
		if !fieldMatches(f, values[i]) {
			return false
		}
	}
	return true
}

// Run evaluates policies every minute and enqueues due backups.
func Run(ctx context.Context, st *store.Store, jm *jobs.Manager, log *slog.Logger) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	lastRun := map[int64]time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			policies, err := st.ListBackupPolicies(ctx, 0)
			if err != nil {
				log.Warn("list backup policies", "error", err)
				continue
			}
			for _, p := range policies {
				if !p.Enabled || !Due(p.Schedule, now) {
					continue
				}
				if t, ok := lastRun[p.ID]; ok && now.Sub(t) < 2*time.Minute {
					continue
				}
				payload, _ := json.Marshal(runPayload{PolicyID: p.ID})
				if _, err := jm.Enqueue(ctx, "backup.run", string(payload), "scheduler"); err != nil {
					log.Warn("enqueue scheduled backup", "policy", p.Name, "error", err)
					continue
				}
				lastRun[p.ID] = now
				log.Info("scheduled backup queued", "policy", p.Name)
			}
		}
	}
}
