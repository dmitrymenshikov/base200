package metrics

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"sync"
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

type fakeEventStore struct {
	mu      sync.Mutex
	events  []Event
	pruned  bool
	pruneAt time.Time
}

func (f *fakeEventStore) SaveEvent(_ context.Context, e Event) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, e)
	return nil
}

func (f *fakeEventStore) LoadEvents(_ context.Context, limit int) ([]Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]Event(nil), f.events...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeEventStore) PruneEvents(_ context.Context, before time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pruned = true
	f.pruneAt = before
	return nil
}

func (f *fakeEventStore) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.events)
}

func TestAlertDetails(t *testing.T) {
	sample := Sample{
		Time:  time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		Load1: 8.1, Load5: 6.4, Load15: 5.2,
		CPU:    CPUStat{Cores: 4, UsedPercent: 95, UserPercent: 60, SystemPercent: 20, IowaitPercent: 5},
		Memory: MemoryStat{UsedPercent: 93, Used: 7000, Total: 8000, SwapUsedPct: 12},
		Processes: []ProcessStat{
			{PID: 1, Name: "php-fpm", CPUPercent: 90},
			{PID: 2, Name: "mysqld", CPUPercent: 50},
			{PID: 3, Name: "nginx", CPUPercent: 40},
			{PID: 4, Name: "tar", CPUPercent: 30},
			{PID: 5, Name: "gzip", CPUPercent: 20},
			{PID: 6, Name: "bash", CPUPercent: 10},
		},
		processesRSS: []ProcessStat{
			{PID: 10, Name: "mysqld", RSSPercent: 40},
			{PID: 11, Name: "php-fpm", RSSPercent: 20},
			{PID: 12, Name: "php-fpm", RSSPercent: 15},
			{PID: 13, Name: "nginx", RSSPercent: 5},
			{PID: 14, Name: "bash", RSSPercent: 2},
			{PID: 15, Name: "sshd", RSSPercent: 1},
		},
	}

	cpu := cpuAlertDetails(sample)
	if cpu.CPU == nil || cpu.CPU.Cores != 4 || cpu.CPU.UsedPercent != 95 || cpu.CPU.Load1 != 8.1 || cpu.Memory != nil {
		t.Fatalf("bad cpu details: %+v", cpu)
	}
	if len(cpu.Processes) != eventTopProcesses || cpu.Processes[0].PID != 1 {
		t.Fatalf("cpu processes = %+v", cpu.Processes)
	}

	mem := memoryAlertDetails(sample)
	if mem.Memory == nil || mem.Memory.UsedPercent != 93 || mem.Memory.SwapUsedPercent != 12 || mem.CPU != nil {
		t.Fatalf("bad memory details: %+v", mem)
	}
	if len(mem.Processes) != eventTopProcesses || mem.Processes[0].PID != 10 {
		t.Fatalf("memory processes = %+v", mem.Processes)
	}
}

func TestAlertCooldownAndDetails(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewMonitor(NewCollector(""), time.Second, time.Minute, nil, 90, 90, log)
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	details := &EventDetails{CPU: &CPUEventDetails{UsedPercent: 95}}

	m.mu.Lock()
	first := m.alertLocked(now, "cpu.high", "warning", "cpu.high", "CPU usage is high: 95%", details)
	second := m.alertLocked(now.Add(time.Minute), "cpu.high", "warning", "cpu.high", "CPU usage is high: 96%", details)
	third := m.alertLocked(now.Add(alertCooldown+time.Second), "cpu.high", "warning", "cpu.high", "CPU usage is high: 97%", details)
	m.mu.Unlock()
	if first == nil || first.Details == nil || first.Details.CPU == nil {
		t.Fatalf("first alert = %+v", first)
	}
	if second != nil {
		t.Fatalf("alert inside cooldown fired: %+v", second)
	}
	if third == nil {
		t.Fatal("alert after cooldown did not fire")
	}
}

func TestCollectIssuesArePersistedAndDeduped(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := &fakeEventStore{}
	// A missing /proc tree makes every collector read produce an issue.
	m := NewMonitor(NewCollector(filepath.Join(t.TempDir(), "missing")), time.Second, time.Minute, nil, 0, 0, log)
	m.SetEventStore(store)
	m.collect()
	first := len(m.Events(50))
	if first == 0 || store.count() != first {
		t.Fatalf("events = %d, stored = %d", first, store.count())
	}
	if m.Events(1)[0].Type != "collect" {
		t.Fatalf("event = %+v", m.Events(1)[0])
	}
	// Repeated issues inside the cooldown must not flood the ring or storage.
	m.collect()
	if got := len(m.Events(50)); got != first {
		t.Fatalf("events after second collect = %d, want %d", got, first)
	}
	if store.count() != first {
		t.Fatalf("stored after second collect = %d, want %d", store.count(), first)
	}
}

func TestMonitorPersistsAndReloadsKernelEvents(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := &fakeEventStore{}
	lines := []string{
		"2026-11-23T10:00:00Z host kernel: Out of memory: Killed process 7 (php-fpm)",
	}
	j := &fakeJournal{lines: lines}
	ctx := context.Background()

	m1 := NewMonitor(NewCollector(""), time.Second, time.Minute, j, 0, 0, log)
	m1.SetEventStore(store)
	m1.loadEvents(ctx)
	if !store.pruned {
		t.Fatal("loadEvents did not prune old events")
	}
	m1.scanJournal(ctx)
	if store.count() != 1 {
		t.Fatalf("stored events = %d", store.count())
	}

	// Restart: loaded events fill the ring and seed dedup so the first journal
	// scan does not duplicate an event that is already saved.
	m2 := NewMonitor(NewCollector(""), time.Second, time.Minute, j, 0, 0, log)
	m2.SetEventStore(store)
	m2.loadEvents(ctx)
	events := m2.Events(10)
	if len(events) != 1 || events[0].Type != "oom" {
		t.Fatalf("reloaded events = %+v", events)
	}
	m2.scanJournal(ctx)
	if store.count() != 1 || len(m2.Events(10)) != 1 {
		t.Fatalf("restart duplicated event: stored=%d events=%d", store.count(), len(m2.Events(10)))
	}
}
