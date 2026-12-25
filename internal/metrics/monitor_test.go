package metrics

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"
)

type fakeJournal struct {
	lines []string
	err   error
}

func (f *fakeJournal) KernelLines(context.Context, int) ([]string, error) {
	return f.lines, f.err
}

func TestMonitorHistoryAndSubscribers(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewMonitor(NewCollector(""), time.Second, 2*time.Minute, nil, 0, 0, log)

	// Fill more samples than the buffer can hold to verify ring wrap.
	for i := 0; i < 130; i++ {
		m.collect()
	}
	m.mu.RLock()
	if m.sampleCount != len(m.samples) || m.sampleIdx != 10 {
		t.Fatalf("ring index = %d, count = %d, cap = %d", m.sampleIdx, m.sampleCount, len(m.samples))
	}
	m.mu.RUnlock()
	hist := m.History(5)
	if len(hist) != len(m.samples) {
		t.Fatalf("history = %d, want %d", len(hist), len(m.samples))
	}
	if _, ok := m.Latest(); !ok {
		t.Fatal("latest missing")
	}

	id, ch := m.Subscribe()
	if m.Stats().Samples == 0 {
		t.Fatal("sample counter is zero")
	}
	m.collect()
	select {
	case msg := <-ch:
		if msg.Event != "sample" || len(msg.Data) == 0 {
			t.Fatalf("bad message: %+v", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("no sample message delivered")
	}
	m.Unsubscribe(id)
	if m.Stats().Subscribers != 0 {
		t.Fatal("subscriber not removed")
	}
}

func TestMonitorEvents(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	j := &fakeJournal{lines: []string{
		"2026-11-23T10:00:00Z host kernel: Out of memory: Killed process 7 (php-fpm)",
	}}
	m := NewMonitor(NewCollector(""), time.Second, time.Minute, j, 0, 0, log)
	m.scanJournal(context.Background())
	m.scanJournal(context.Background()) // duplicate line must not be added twice
	events := m.Events(10)
	if len(events) != 1 || events[0].Type != "oom" {
		t.Fatalf("events: %+v", events)
	}
	if m.Stats().Events != 1 {
		t.Fatalf("event counter = %d", m.Stats().Events)
	}
}

func TestMonitorJournalError(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewMonitor(NewCollector(""), time.Second, time.Minute,
		&fakeJournal{err: errors.New("journal unavailable")}, 0, 0, log)
	m.scanJournal(context.Background())
	if len(m.Events(10)) != 0 {
		t.Fatal("unexpected events after journal error")
	}
}
