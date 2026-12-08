package metrics

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// KernelLogClient is the subset of the root helper used for kernel log reads.
type KernelLogClient interface {
	KernelLog(minutes int) ([]string, error)
}

// JournalReader supplies recent kernel messages.
type JournalReader interface {
	KernelLines(ctx context.Context, minutes int) ([]string, error)
}

type helperJournal struct{ client KernelLogClient }

// NewHelperJournal reads kernel messages through the privileged helper.
func NewHelperJournal(c KernelLogClient) JournalReader {
	return &helperJournal{client: c}
}

func (j *helperJournal) KernelLines(_ context.Context, minutes int) ([]string, error) {
	return j.client.KernelLog(minutes)
}

var (
	reKilledProcess = regexp.MustCompile(`Killed process\s+(\d+)\s+\(([^)]+)\)`)
	reOOM           = regexp.MustCompile(`(?i)(out of memory|oom-kill|memory cgroup out of memory)`)
	reSegfault      = regexp.MustCompile(`(?i)segfault at`)
	reHungTask      = regexp.MustCompile(`(?i)(hung_task|blocked for more than)`)
	reHardware      = regexp.MustCompile(`(?i)(hardware error|machine check|mce:)`)
	// journalctl -o short-iso uses "+0000" (no colon) for the timezone.
	reShortISO = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?)([+-])(\d{2})(\d{2})$`)
)

// parseJournalTime understands both RFC3339Nano and journalctl's short-iso
// timestamps. Correct parsing matters for dedup: an unparsed line falls back
// to "now" and the same kernel message gets a new key on every scan.
func parseJournalTime(value string, now time.Time) time.Time {
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t
	}
	if m := reShortISO.FindStringSubmatch(value); m != nil {
		normalized := m[1] + m[2] + m[3] + ":" + m[4]
		if t, err := time.Parse(time.RFC3339Nano, normalized); err == nil {
			return t
		}
	}
	return now
}

// ParseKernelEvents extracts critical events from journalctl -k output.
// Lines that do not match are ignored. The returned key is the original line
// and can be used by the monitor to avoid duplicate events.
func ParseKernelEvents(lines []string, now time.Time) []Event {
	out := make([]Event, 0)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Fields(line)
		when := now
		if len(parts) > 0 {
			when = parseJournalTime(parts[0], now)
		}
		message := line
		if len(parts) > 3 && parts[1] != "" {
			message = strings.Join(parts[3:], " ")
		}

		var level, kind string
		switch {
		case reOOM.MatchString(line), reKilledProcess.MatchString(line):
			level, kind = "critical", "oom"
		case reHardware.MatchString(line):
			level, kind = "critical", "hardware"
		case reSegfault.MatchString(line):
			level, kind = "warning", "segfault"
		case reHungTask.MatchString(line):
			level, kind = "warning", "hung_task"
		default:
			continue
		}
		if m := reKilledProcess.FindStringSubmatch(line); len(m) == 3 {
			message = fmt.Sprintf("OOM killer: killed process %s (%s): %s", m[1], m[2], message)
		}
		if len(message) > 400 {
			message = message[:400]
		}
		out = append(out, Event{
			Time: when, Level: level, Type: kind,
			Source: "kernel", Message: message,
		})
	}
	return out
}
