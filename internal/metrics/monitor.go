package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

const (
	maxEvents     = 200
	alertCooldown = 5 * time.Minute
	journalScan   = 30 * time.Second
)

// Message is one server-sent event delivered to API subscribers.
type Message struct {
	Event string `json:"event"`
	Data  string `json:"data"`
}

// Stats exposes collector overhead (used to verify the S3 resource budget).
type Stats struct {
	Samples        uint64    `json:"samples"`
	CollectErrors  uint64    `json:"collect_errors"`
	Events         uint64    `json:"events"`
	LastCollect    time.Time `json:"last_collect"`
	LastCollectMS  float64   `json:"last_collect_ms"`
	Subscribers    int       `json:"subscribers"`
	HistorySamples int       `json:"history_samples"`
}

// Monitor collects samples on a timer and keeps a bounded in-memory history.
// It never writes metrics to the database.
type Monitor struct {
	mu sync.RWMutex

	collector *Collector
	journal   JournalReader
	interval  time.Duration
	history   time.Duration
	alertCPU  float64
	alertMem  float64
	log       *slog.Logger

	samples     []Sample
	sampleIdx   int
	sampleCount int

	events     []Event
	eventIdx   int
	eventCount int

	subs    map[int]chan Message
	nextSub int

	seenEvents map[string]bool
	seenOrder  []string
	lastAlert  map[string]time.Time
	stats      Stats
}

// NewMonitor builds a monitor. journal and log may be nil.
func NewMonitor(c *Collector, interval, history time.Duration, journal JournalReader, alertCPU, alertMem float64, log *slog.Logger) *Monitor {
	if c == nil {
		c = NewCollector("")
	}
	if interval < time.Second || interval > time.Minute {
		interval = time.Second
	}
	if history < time.Minute || history > 24*time.Hour {
		history = time.Hour
	}
	if log == nil {
		log = slog.Default()
	}
	capacity := int(history / interval)
	if capacity > 3600 {
		capacity = 3600
	}
	return &Monitor{
		collector: c, journal: journal, interval: interval, history: history,
		alertCPU: alertCPU, alertMem: alertMem, log: log,
		samples:    make([]Sample, capacity),
		events:     make([]Event, maxEvents),
		subs:       make(map[int]chan Message),
		seenEvents: make(map[string]bool),
		lastAlert:  make(map[string]time.Time),
	}
}

// Start runs collection until ctx is cancelled.
func (m *Monitor) Start(ctx context.Context) {
	m.collect()
	m.scanJournal(ctx)
	go m.journalLoop(ctx)

	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.collect()
		}
	}
}

func (m *Monitor) journalLoop(ctx context.Context) {
	ticker := time.NewTicker(journalScan)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.scanJournal(ctx)
		}
	}
}

func (m *Monitor) collect() {
	start := time.Now()
	sample, issues := m.collector.Collect(start)
	elapsed := time.Since(start)

	m.mu.Lock()
	if len(m.samples) > 0 {
		m.samples[m.sampleIdx] = sample
		m.sampleIdx = (m.sampleIdx + 1) % len(m.samples)
		if m.sampleCount < len(m.samples) {
			m.sampleCount++
		}
	}
	m.stats.Samples++
	m.stats.LastCollect = start
	m.stats.LastCollectMS = float64(elapsed.Microseconds()) / 1000
	m.stats.HistorySamples = m.sampleCount
	for _, issue := range issues {
		m.addEventLocked(Event{
			Time: issue.Time, Level: "warning", Type: "collect",
			Source: "base200d", Message: issue.Message,
		})
		m.stats.CollectErrors++
	}
	now := sample.Time
	if m.alertCPU > 0 && sample.CPU.UsedPercent >= m.alertCPU {
		m.alertLocked(now, "cpu.high", "warning",
			"CPU usage is high: "+formatPercent(sample.CPU.UsedPercent))
	}
	if m.alertMem > 0 && sample.Memory.UsedPercent >= m.alertMem {
		m.alertLocked(now, "memory.high", "warning",
			"Memory usage is high: "+formatPercent(sample.Memory.UsedPercent))
	}
	m.mu.Unlock()

	m.publish(Message{Event: "sample", Data: marshal(sample)})
}

func formatPercent(v float64) string {
	if v >= 100 {
		return "100%"
	}
	if v >= 10 {
		return fmt.Sprintf("%.0f%%", v)
	}
	return fmt.Sprintf("%.1f%%", v)
}

func marshal(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func (m *Monitor) alertLocked(now time.Time, kind, level, message string) {
	if last, ok := m.lastAlert[kind]; ok && now.Sub(last) < alertCooldown {
		return
	}
	m.lastAlert[kind] = now
	m.addEventLocked(Event{Time: now, Level: level, Type: kind, Source: "base200d", Message: message})
}

func (m *Monitor) scanJournal(ctx context.Context) {
	if m.journal == nil {
		return
	}
	lines, err := m.journal.KernelLines(ctx, 30)
	if err != nil {
		m.log.Debug("read kernel journal", "error", err)
		return
	}
	events := ParseKernelEvents(lines, time.Now())
	for _, e := range events {
		key := e.Time.UTC().Format(time.RFC3339Nano) + "|" + e.Message
		m.mu.Lock()
		if m.seenEvents[key] {
			m.mu.Unlock()
			continue
		}
		m.seenEvents[key] = true
		m.seenOrder = append(m.seenOrder, key)
		if len(m.seenOrder) > 500 {
			delete(m.seenEvents, m.seenOrder[0])
			m.seenOrder = m.seenOrder[1:]
		}
		m.addEventLocked(e)
		m.mu.Unlock()
		m.publish(Message{Event: "event", Data: marshal(e)})
	}
}

func (m *Monitor) addEventLocked(e Event) {
	m.events[m.eventIdx] = e
	m.eventIdx = (m.eventIdx + 1) % len(m.events)
	if m.eventCount < len(m.events) {
		m.eventCount++
	}
	m.stats.Events++
}

// Latest returns the most recent sample, if any.
func (m *Monitor) Latest() (Sample, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sampleCount == 0 {
		return Sample{}, false
	}
	idx := (m.sampleIdx - 1 + len(m.samples)) % len(m.samples)
	return m.samples[idx], true
}

// History returns stored samples from the last minutes, oldest first.
func (m *Monitor) History(minutes int) []Sample {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sampleCount == 0 {
		return []Sample{}
	}
	limit := time.Duration(minutes) * time.Minute
	if limit <= 0 || limit > m.history {
		limit = m.history
	}
	cutoff := time.Now().Add(-limit)
	out := make([]Sample, 0, m.sampleCount)
	for i := 0; i < m.sampleCount; i++ {
		idx := (m.sampleIdx - m.sampleCount + i + len(m.samples)) % len(m.samples)
		if m.samples[idx].Time.After(cutoff) {
			out = append(out, m.samples[idx])
		}
	}
	return out
}

// Events returns the newest events first.
func (m *Monitor) Events(limit int) []Event {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if limit <= 0 || limit > m.eventCount {
		limit = m.eventCount
	}
	out := make([]Event, 0, limit)
	for i := 0; i < limit; i++ {
		idx := (m.eventIdx - 1 - i + len(m.events)) % len(m.events)
		out = append(out, m.events[idx])
	}
	return out
}

// Stats returns a snapshot of collector overhead.
func (m *Monitor) Stats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := m.stats
	st.Subscribers = len(m.subs)
	return st
}

// Subscribe registers a new SSE subscriber. Callers must Unsubscribe when done.
func (m *Monitor) Subscribe() (int, <-chan Message) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.nextSub
	m.nextSub++
	ch := make(chan Message, 8)
	m.subs[id] = ch
	return id, ch
}

// Unsubscribe removes a subscriber. The channel is deliberately left open:
// publish() snapshots subscribers under RLock, so closing here could race
// with an in-flight send and panic. Dropping the map entry is enough to stop
// delivery, and the channel is collected once the reader releases it.
func (m *Monitor) Unsubscribe(id int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.subs, id)
}

func (m *Monitor) publish(msg Message) {
	m.mu.RLock()
	targets := make([]chan Message, 0, len(m.subs))
	for _, ch := range m.subs {
		targets = append(targets, ch)
	}
	m.mu.RUnlock()
	for _, ch := range targets {
		select {
		case ch <- msg:
		default:
			// Slow SSE clients drop updates instead of blocking collection.
		}
	}
}
