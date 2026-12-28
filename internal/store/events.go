package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/dmitrymenshikov/base200/internal/metrics"
)

// Store implements metrics.EventStore: critical system events are persisted
// so diagnostics survive daemon restarts.
var _ metrics.EventStore = (*Store)(nil)

// SaveEvent inserts one system event with optional typed details.
func (s *Store) SaveEvent(ctx context.Context, e metrics.Event) error {
	var details any
	if e.Details != nil {
		raw, err := json.Marshal(e.Details)
		if err != nil {
			return err
		}
		details = string(raw)
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO system_events (time_ns, level, type, source, message, details)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		e.Time.UnixNano(), e.Level, e.Type, e.Source, e.Message, details)
	return err
}

// LoadEvents returns the newest events first, up to limit.
func (s *Store) LoadEvents(ctx context.Context, limit int) ([]metrics.Event, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT time_ns, level, type, source, message, details
		 FROM system_events ORDER BY time_ns DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]metrics.Event, 0)
	for rows.Next() {
		var (
			ns      int64
			details sql.NullString
			e       metrics.Event
		)
		if err := rows.Scan(&ns, &e.Level, &e.Type, &e.Source, &e.Message, &details); err != nil {
			return nil, err
		}
		e.Time = time.Unix(0, ns).UTC()
		if details.Valid && details.String != "" {
			var d metrics.EventDetails
			if err := json.Unmarshal([]byte(details.String), &d); err == nil {
				e.Details = &d
			}
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// PruneEvents deletes events older than before.
func (s *Store) PruneEvents(ctx context.Context, before time.Time) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM system_events WHERE time_ns < ?`, before.UnixNano())
	return err
}
