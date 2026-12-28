package metrics

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"
)

func TestParseKernelEventsShortISO(t *testing.T) {
	line := "2026-11-23T10:00:00+0000 host kernel: Out of memory: Killed process 7 (php-fpm) total-vm:1kB"
	events := ParseKernelEvents([]string{line}, time.Now())
	if len(events) != 1 || events[0].Type != "oom" {
		t.Fatalf("events = %+v", events)
	}
	want := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	if !events[0].Time.Equal(want) {
		t.Fatalf("event time = %s, want %s", events[0].Time, want)
	}

	// Fractional seconds with a short-iso zone must parse too.
	events = ParseKernelEvents([]string{
		"2026-11-23T10:00:00.123456+0000 host kernel: segfault at 0",
	}, time.Now())
	if len(events) != 1 || events[0].Type != "segfault" ||
		events[0].Time.Nanosecond() != 123456000 {
		t.Fatalf("fractional events = %+v", events)
	}
}

func TestMonitorShortISODedup(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	line := "2026-11-23T10:00:00+0000 host kernel: Out of memory: Killed process 7 (php-fpm)"
	j := &fakeJournal{lines: []string{line}}
	m := NewMonitor(NewCollector(""), time.Second, time.Minute, j, 0, 0, log)
	ctx := context.Background()
	m.scanJournal(ctx)
	m.scanJournal(ctx)
	if got := len(m.Events(10)); got != 1 {
		t.Fatalf("duplicate OOM events: %d", got)
	}
}

func TestUnsubscribeDoesNotCloseSubscriberChannel(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewMonitor(NewCollector(""), time.Second, time.Minute, nil, 0, 0, log)
	id, ch := m.Subscribe()
	m.Unsubscribe(id)
	if got := m.Stats().Subscribers; got != 0 {
		t.Fatalf("subscribers = %d", got)
	}
	// Publishing after unsubscribe used to panic with send on closed channel.
	for i := 0; i < 20; i++ {
		m.publish(Message{Event: "sample", Data: "{}"})
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("unsubscribed channel still receives messages")
		}
	default:
	}
}
