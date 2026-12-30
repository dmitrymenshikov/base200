// Package jobs provides the persistent queue for long-running operations.
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// Handler executes one job payload.
type Handler func(ctx context.Context, payload string) (string, error)

type jobIDContextKey struct{}

// ID returns the job currently being executed, or 0 outside a worker.
// Handlers use it to publish progress without changing their signature.
func ID(ctx context.Context) int64 {
	id, _ := ctx.Value(jobIDContextKey{}).(int64)
	return id
}

// Progress publishes a short human-readable stage for the running job.
// It is a no-op when called outside the worker.
func Progress(ctx context.Context, st *store.Store, text string) {
	if id := ID(ctx); id != 0 && st != nil {
		_ = st.SetJobProgress(ctx, id, text)
	}
}

// Manager persists and runs jobs in a single worker.
type Manager struct {
	store    *store.Store
	log      *slog.Logger
	mu       sync.RWMutex
	handlers map[string]Handler
	queue    chan int64
}

// New creates a manager backed by st.
func New(st *store.Store, log *slog.Logger) *Manager {
	return &Manager{
		store:    st,
		log:      log,
		handlers: make(map[string]Handler),
		queue:    make(chan int64, 128),
	}
}

// Register adds a handler for a job type. Not safe to call while Run is active.
func (m *Manager) Register(typ string, h Handler) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.handlers[typ] = h
}

// Registered reports whether a job type has a handler.
func (m *Manager) Registered(typ string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.handlers[typ]
	return ok
}

// Enqueue stores a job and wakes the worker.
func (m *Manager) Enqueue(ctx context.Context, typ, payload, createdBy string) (*store.Job, error) {
	if !m.Registered(typ) {
		return nil, fmt.Errorf("unknown job type %q", typ)
	}
	j, err := m.store.CreateJob(ctx, typ, payload, createdBy)
	if err != nil {
		return nil, err
	}
	select {
	case m.queue <- j.ID:
	default:
		// The worker also scans queued rows on each iteration.
		m.log.Warn("job queue is full; job will be picked up later", "job", j.ID)
	}
	return j, nil
}

// Run processes jobs until ctx is cancelled.
func (m *Manager) Run(ctx context.Context) {
	m.scan(ctx)
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-m.queue:
			m.execute(ctx, id)
		case <-ticker.C:
			m.scan(ctx)
		}
	}
}

// scan re-enqueues jobs left queued by a crash or a full in-memory buffer.
func (m *Manager) scan(ctx context.Context) {
	ids, err := m.store.QueuedJobIDs(ctx)
	if err != nil {
		m.log.Warn("scan queued jobs", "error", err)
		return
	}
	for _, id := range ids {
		select {
		case m.queue <- id:
		default:
			return
		}
	}
}

func (m *Manager) execute(ctx context.Context, id int64) {
	j, err := m.store.GetJob(ctx, id)
	if err != nil {
		m.log.Warn("load job", "id", id, "error", err)
		return
	}
	if j.Status != "queued" {
		return
	}
	m.mu.RLock()
	handler := m.handlers[j.Type]
	m.mu.RUnlock()
	if handler == nil {
		_ = m.store.SetJobStatus(ctx, id, "failed", "", "no handler registered")
		return
	}
	if err := m.store.SetJobStatus(ctx, id, "running", "", ""); err != nil {
		m.log.Warn("mark job running", "id", id, "error", err)
		return
	}
	timeout := 30 * time.Minute
	switch j.Type {
	case "backup.run", "backup.restore", "panel.backup":
		// Backups run at low CPU/IO priority and may legitimately take hours.
		timeout = 12 * time.Hour
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	runCtx = context.WithValue(runCtx, jobIDContextKey{}, id)
	result, runErr := safeRun(runCtx, handler, j.Payload)
	if runErr != nil {
		if err := m.store.SetJobStatus(ctx, id, "failed", result, runErr.Error()); err != nil {
			m.log.Warn("mark job failed", "id", id, "error", err)
		}
		m.log.Warn("job failed", "id", id, "type", j.Type, "error", runErr)
		return
	}
	if err := m.store.SetJobStatus(ctx, id, "done", result, ""); err != nil {
		m.log.Warn("mark job done", "id", id, "error", err)
	}
}

func safeRun(ctx context.Context, h Handler, payload string) (result string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("job panicked: %v", r)
		}
	}()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return h(ctx, payload)
}
