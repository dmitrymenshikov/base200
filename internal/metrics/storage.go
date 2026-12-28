package metrics

import (
	"context"
	"time"
)

// EventStore persists critical system events so diagnostics survive daemon
// restarts. *store.Store implements it; nil disables persistence (tests,
// minimal setups).
type EventStore interface {
	// SaveEvent stores one event.
	SaveEvent(ctx context.Context, e Event) error
	// LoadEvents returns the newest events first, up to limit.
	LoadEvents(ctx context.Context, limit int) ([]Event, error)
	// PruneEvents deletes events older than before.
	PruneEvents(ctx context.Context, before time.Time) error
}
