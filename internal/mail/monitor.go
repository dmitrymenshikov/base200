package mail

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// SMTPConnection is one active outbound SMTP connection sampled by the helper.
type SMTPConnection struct {
	UID    int    `json:"uid"`
	Local  string `json:"local"`
	Remote string `json:"remote"`
	State  string `json:"state"`
}

// ConnectionActivity is one owner's outgoing SMTP connection rate.
type ConnectionActivity struct {
	UID       int       `json:"uid"`
	User      string    `json:"user"`
	Current   int       `json:"current"`
	PerMinute int       `json:"per_minute"`
	LastSeen  time.Time `json:"last_seen"`
}

// SenderActivity is one sender domain's queued-message rate from Postfix logs.
type SenderActivity struct {
	Domain    string    `json:"domain"`
	PerMinute int       `json:"per_minute"`
	LastSeen  time.Time `json:"last_seen"`
}

// Snapshot is the current monitoring view.
type Snapshot struct {
	SampledAt   time.Time            `json:"sampled_at"`
	Connections []ConnectionActivity `json:"connections"`
	Senders     []SenderActivity     `json:"senders"`
}

// Monitor tracks outbound SMTP connections (external SMTP clients) and sender
// domains from the Postfix log (sendmail/local relay path). No state is kept
// on disk: the history covers the last couple of minutes only.
type Monitor struct {
	helper HelperMonitor
	log    *slog.Logger

	mu          sync.Mutex
	connCurrent map[int]int
	connEvents  map[int][]time.Time
	connLast    map[int]time.Time
	seen        map[string]time.Time
	logEvents   map[string][]time.Time
	sampledAt   time.Time
}

// HelperMonitor is the helper subset used by the monitor.
type HelperMonitor interface {
	MailConnections() ([]SMTPConnection, error)
	ReadFileTail(path string) (bool, []byte, bool, error)
}

// NewMonitor creates an empty monitor.
func NewMonitor(h HelperMonitor, log *slog.Logger) *Monitor {
	if log == nil {
		log = slog.Default()
	}
	return &Monitor{
		helper:      h,
		log:         log,
		connCurrent: map[int]int{},
		connEvents:  map[int][]time.Time{},
		connLast:    map[int]time.Time{},
		seen:        map[string]time.Time{},
		logEvents:   map[string][]time.Time{},
	}
}

// Start samples connections every 2 seconds and the Postfix log every 10
// seconds until ctx is cancelled.
func (m *Monitor) Start(ctx context.Context) {
	connTicker := time.NewTicker(2 * time.Second)
	logTicker := time.NewTicker(10 * time.Second)
	defer connTicker.Stop()
	defer logTicker.Stop()
	m.sampleConnections(time.Now())
	m.sampleLog(time.Now())
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-connTicker.C:
			m.sampleConnections(now)
		case now := <-logTicker.C:
			m.sampleLog(now)
		}
	}
}

func (m *Monitor) sampleConnections(now time.Time) {
	if m.helper == nil {
		return
	}
	conns, err := m.helper.MailConnections()
	if err != nil {
		// A transient helper error must not clear the last known state.
		m.log.Debug("mail connections sample failed", "error", err)
		return
	}
	current := map[int]int{}
	activeKeys := map[string]int{}
	keys := []string{}
	for _, c := range conns {
		current[c.UID]++
		key := fmt.Sprintf("%d|%s|%s|%s", c.UID, c.Local, c.Remote, c.State)
		if _, ok := activeKeys[key]; !ok {
			keys = append(keys, key)
		}
		activeKeys[key] = c.UID
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := now.Add(-2 * time.Minute)
	for key, seen := range m.seen {
		if seen.Before(cutoff) || activeKeys[key] == 0 {
			// A disappeared and later re-appearing connection is a new event.
			delete(m.seen, key)
		}
	}
	for _, key := range keys {
		if _, ok := m.seen[key]; ok {
			m.seen[key] = now
			continue
		}
		m.seen[key] = now
		uid := activeKeys[key]
		m.connEvents[uid] = append(m.connEvents[uid], now)
	}
	for uid, times := range m.connEvents {
		kept := times[:0]
		for _, t := range times {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		m.connEvents[uid] = kept
	}
	for uid := range current {
		m.connLast[uid] = now
	}
	m.connCurrent = current
	m.sampledAt = now
}

func (m *Monitor) sampleLog(now time.Time) {
	if m.helper == nil {
		return
	}
	exists, data, _, err := m.helper.ReadFileTail("/var/log/mail.log")
	if err != nil {
		m.log.Debug("mail log sample failed", "error", err)
		return
	}
	events := map[string][]time.Time{}
	if exists {
		for _, line := range strings.Split(string(data), "\n") {
			t, ok := parseSyslogTime(line, now)
			if !ok || t.Before(now.Add(-2*time.Minute)) || t.After(now.Add(time.Minute)) {
				continue
			}
			if !strings.Contains(line, "postfix/qmgr") || !strings.Contains(line, "from=<") {
				continue
			}
			start := strings.Index(line, "from=<")
			if start < 0 {
				continue
			}
			end := strings.Index(line[start:], ">")
			if end < 0 {
				continue
			}
			sender := strings.ToLower(strings.TrimSpace(line[start+6 : start+end]))
			at := strings.LastIndex(sender, "@")
			if at < 0 || at == len(sender)-1 {
				continue
			}
			domain := sender[at+1:]
			events[domain] = append(events[domain], t)
		}
	}
	m.mu.Lock()
	m.logEvents = events
	m.mu.Unlock()
}

// Snapshot returns the last minute's rates and current connection counts.
func (m *Monitor) Snapshot() Snapshot {
	now := time.Now()
	cutoff := now.Add(-time.Minute)
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Snapshot{SampledAt: m.sampledAt, Connections: []ConnectionActivity{}, Senders: []SenderActivity{}}
	for uid, current := range m.connCurrent {
		perMinute := 0
		for _, t := range m.connEvents[uid] {
			if t.After(cutoff) {
				perMinute++
			}
		}
		out.Connections = append(out.Connections, ConnectionActivity{
			UID: uid, Current: current, PerMinute: perMinute, LastSeen: m.connLast[uid],
		})
	}
	sort.Slice(out.Connections, func(i, j int) bool {
		if out.Connections[i].PerMinute != out.Connections[j].PerMinute {
			return out.Connections[i].PerMinute > out.Connections[j].PerMinute
		}
		return out.Connections[i].UID < out.Connections[j].UID
	})
	for domain, times := range m.logEvents {
		count := 0
		var last time.Time
		for _, t := range times {
			if t.After(cutoff) {
				count++
				if t.After(last) {
					last = t
				}
			}
		}
		if count == 0 {
			continue
		}
		out.Senders = append(out.Senders, SenderActivity{Domain: domain, PerMinute: count, LastSeen: last})
	}
	sort.Slice(out.Senders, func(i, j int) bool {
		if out.Senders[i].PerMinute != out.Senders[j].PerMinute {
			return out.Senders[i].PerMinute > out.Senders[j].PerMinute
		}
		return out.Senders[i].Domain < out.Senders[j].Domain
	})
	return out
}

var syslogMonths = map[string]time.Month{
	"Jan": time.January, "Feb": time.February, "Mar": time.March,
	"Apr": time.April, "May": time.May, "Jun": time.June,
	"Jul": time.July, "Aug": time.August, "Sep": time.September,
	"Oct": time.October, "Nov": time.November, "Dec": time.December,
}

func parseSyslogTime(line string, now time.Time) (time.Time, bool) {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return time.Time{}, false
	}
	// Ubuntu 24.04 rsyslog writes RFC3339 timestamps by default; classic
	// syslog files still use "Dec 15 12:00:00".
	if t, err := time.Parse(time.RFC3339Nano, fields[0]); err == nil {
		return t, true
	}
	month, ok := syslogMonths[fields[0]]
	if !ok {
		return time.Time{}, false
	}
	day := 0
	if _, err := fmt.Sscanf(fields[1], "%d", &day); err != nil || day < 1 || day > 31 {
		return time.Time{}, false
	}
	var h, m, s int
	if _, err := fmt.Sscanf(fields[2], "%d:%d:%d", &h, &m, &s); err != nil {
		return time.Time{}, false
	}
	t := time.Date(now.Year(), month, day, h, m, s, 0, now.Location())
	if t.After(now.Add(24 * time.Hour)) {
		t = t.AddDate(-1, 0, 0)
	}
	return t, true
}
