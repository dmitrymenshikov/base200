package metrics

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeFakeProc(t testing.TB, cpu, net string) string {
	t.Helper()
	root := t.TempDir()
	files := map[string]string{
		"stat":    cpu,
		"uptime":  "12345.67 98765.43\n",
		"loadavg": "0.50 0.40 0.30 1/100 999\n",
		"meminfo": "MemTotal:       1000000 kB\nMemFree:         200000 kB\nMemAvailable:    300000 kB\nBuffers:         100000 kB\nCached:          100000 kB\nSwapTotal:       100000 kB\nSwapFree:         50000 kB\n",
		"mounts":  "",
		"net/dev": net,
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pidDir := filepath.Join(root, "123")
	if err := os.MkdirAll(pidDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fields := make([]string, 52)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = "S"
	fields[2] = "1"
	fields[11] = "100"
	fields[12] = "50"
	fields[21] = "2048"
	if err := os.WriteFile(filepath.Join(pidDir, "stat"),
		[]byte("123 (bash) "+strings.Join(fields, " ")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pidDir, "cmdline"), []byte("/bin/bash\x00-l\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

const netLine1 = "Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n    eth0: 1000       10    0    0    0     0          0         0   2000      10    0    0    0     0       0          0\n"
const netLine2 = "Inter-|   Receive                                                |  Transmit\n face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n    eth0: 3000       20    0    0    0     0          0         0   6000      20    0    0    0     0       0          0\n"

func TestCollector(t *testing.T) {
	cpu1 := "cpu  100 0 50 850 10 0 0 0\ncpu0 50 0 25 425 5 0 0 0\ncpu1 50 0 25 425 5 0 0 0\n"
	cpu2 := "cpu  200 0 150 1600 50 0 0 0\ncpu0 100 0 75 800 25 0 0 0\ncpu1 100 0 75 800 25 0 0 0\n"
	root := writeFakeProc(t, cpu1, netLine1)
	c := NewCollector(root)
	base := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	s1, issues := c.Collect(base)
	if len(issues) != 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if s1.UptimeSeconds != 12345.67 || s1.Load1 != 0.5 || s1.CPU.Cores != 2 {
		t.Fatalf("bad static counters: %+v", s1)
	}
	if s1.Memory.Total != 1000000*1024 || s1.Memory.Used != 600000*1024 || s1.Memory.UsedPercent != 60 || s1.Memory.SwapUsedPct != 50 {
		t.Fatalf("bad memory: %+v", s1.Memory)
	}
	if s1.CPU.UsedPercent != 0 {
		t.Fatalf("first sample must have zero rates: %+v", s1.CPU)
	}
	if len(s1.Processes) != 1 || s1.Processes[0].PID != 123 {
		t.Fatalf("bad processes: %+v", s1.Processes)
	}
	if s1.Processes[0].Command != "/bin/bash -l" {
		t.Fatalf("bad command: %q", s1.Processes[0].Command)
	}

	if err := os.WriteFile(filepath.Join(root, "stat"), []byte(cpu2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "net/dev"), []byte(netLine2), 0o644); err != nil {
		t.Fatal(err)
	}
	fields := make([]string, 52)
	for i := range fields {
		fields[i] = "0"
	}
	fields[0] = "S"
	fields[11] = "200"
	fields[12] = "100"
	fields[21] = "2048"
	if err := os.WriteFile(filepath.Join(root, "123", "stat"),
		[]byte("123 (bash) "+strings.Join(fields, " ")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s2, _ := c.Collect(base.Add(time.Second))
	if s2.CPU.UsedPercent <= 0 || s2.CPU.UsedPercent > 100 {
		t.Fatalf("bad cpu percent: %f", s2.CPU.UsedPercent)
	}
	if want := float64(100) / float64(990) * 100; abs(s2.CPU.UserPercent-want) > 0.01 {
		t.Fatalf("user percent = %f, want %f", s2.CPU.UserPercent, want)
	}
	if len(s2.Network) != 1 || s2.Network[0].RxRate != 2000 || s2.Network[0].TxRate != 4000 {
		t.Fatalf("bad network rates: %+v", s2.Network)
	}
	if s2.Processes[0].CPUPercent <= 0 {
		t.Fatalf("process cpu percent must be positive after second sample")
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func TestCollectorTopProcessesByRSS(t *testing.T) {
	cpu1 := "cpu  100 0 50 850 10 0 0 0\ncpu0 50 0 25 425 5 0 0 0\ncpu1 50 0 25 425 5 0 0 0\n"
	root := writeFakeProc(t, cpu1, netLine1)
	writeStat := func(pid int, name string, utime, stime, rssPages string) {
		t.Helper()
		dir := filepath.Join(root, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		fields := make([]string, 52)
		for i := range fields {
			fields[i] = "0"
		}
		fields[0] = "S"
		fields[11] = utime
		fields[12] = stime
		fields[21] = rssPages
		if err := os.WriteFile(filepath.Join(dir, "stat"),
			[]byte(fmt.Sprintf("%d (%s) %s\n", pid, name, strings.Join(fields, " "))), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmdline"),
			[]byte("php-fpm: pool base200-"+name+"\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeStat(124, "shop", "0", "0", "1000")
	c := NewCollector(root)
	base := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	if _, issues := c.Collect(base); len(issues) != 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}

	writeStat(123, "bash", "1000", "500", "10")
	writeStat(124, "shop", "5", "5", "100000")
	s, issues := c.Collect(base.Add(time.Second))
	if len(issues) != 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(s.Processes) != 2 || s.Processes[0].PID != 123 {
		t.Fatalf("top cpu processes = %+v", s.Processes)
	}
	if len(s.processesRSS) != 2 || s.processesRSS[0].PID != 124 {
		t.Fatalf("top rss processes = %+v", s.processesRSS)
	}
	if s.processesRSS[0].Command != "php-fpm: pool base200-shop" {
		t.Fatalf("rss command = %q", s.processesRSS[0].Command)
	}
}

func TestParseKernelEvents(t *testing.T) {
	lines := []string{
		"2026-11-23T10:00:00+00:00 host kernel: Out of memory: Killed process 123 (mysqld) total-vm:1000000kB",
		"2026-11-23T10:01:00+00:00 host kernel: nginx[42]: segfault at 0 ip 0000 sp 0000 error 4",
		"2026-11-23T10:02:00+00:00 host kernel: regular message",
	}
	events := ParseKernelEvents(lines, time.Now())
	if len(events) != 2 {
		t.Fatalf("got %d events: %+v", len(events), events)
	}
	if events[0].Type != "oom" || events[0].Level != "critical" || !strings.Contains(events[0].Message, "123 (mysqld)") {
		t.Fatalf("bad oom event: %+v", events[0])
	}
	if events[1].Type != "segfault" || events[1].Level != "warning" {
		t.Fatalf("bad segfault event: %+v", events[1])
	}
	if events[0].Source != "kernel" {
		t.Fatalf("bad source: %q", events[0].Source)
	}
}

func BenchmarkCollectorCollect(b *testing.B) {
	root := writeFakeProc(b, "cpu  100 0 50 850 10 0 0 0\ncpu0 50 0 25 425 5 0 0 0\ncpu1 50 0 25 425 5 0 0 0\n", netLine1)
	c := NewCollector(root)
	base := time.Now()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.Collect(base.Add(time.Duration(i) * time.Second))
	}
}
