package metrics

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Collector reads host counters from /proc. It keeps only the previous
// snapshot needed for rate calculations, so a sample costs a few file reads.
type Collector struct {
	proc string

	pageSize int
	topCount int

	prevCPU cpuCounters
	haveCPU bool

	prevNet  map[string][2]uint64
	prevNetT time.Time

	prevPid  map[int]uint64
	prevPidT time.Time
	havePid  bool
}

type cpuCounters struct {
	total, idle, user, system, iowait uint64
	cores                             int
}

// NewCollector creates a collector. procRoot is useful for tests; pass "" for /proc.
func NewCollector(procRoot string) *Collector {
	if procRoot == "" {
		procRoot = "/proc"
	}
	return &Collector{
		proc:     procRoot,
		pageSize: unix.Getpagesize(),
		topCount: 10,
		prevNet:  make(map[string][2]uint64),
		prevPid:  make(map[int]uint64),
	}
}

// Collect produces one sample. The first sample has zeroed rates because
// there is no previous counter snapshot yet.
func (c *Collector) Collect(now time.Time) (Sample, []Issue) {
	var issues []Issue
	warn := func(format string, args ...any) {
		issues = append(issues, Issue{Time: now, Message: fmt.Sprintf(format, args...)})
	}

	s := Sample{Time: now}
	if data, err := c.readFile("uptime"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) > 0 {
			if v, err := strconv.ParseFloat(fields[0], 64); err == nil {
				s.UptimeSeconds = v
			}
		}
	} else {
		warn("read uptime: %v", err)
	}
	if data, err := c.readFile("loadavg"); err == nil {
		fields := strings.Fields(string(data))
		for i, target := range []*float64{&s.Load1, &s.Load5, &s.Load15} {
			if i < len(fields) {
				if v, err := strconv.ParseFloat(fields[i], 64); err == nil {
					*target = v
				}
			}
		}
	} else {
		warn("read loadavg: %v", err)
	}

	cpu, err := c.readCPU()
	if err != nil {
		warn("read cpu: %v", err)
	} else {
		cores := cpu.cores
		if cores < 1 {
			cores = 1
		}
		s.CPU.Cores = cores
		if c.haveCPU {
			if dtotal := cpu.total - c.prevCPU.total; dtotal > 0 {
				s.CPU.UserPercent = percentDelta(cpu.user, c.prevCPU.user, dtotal)
				s.CPU.SystemPercent = percentDelta(cpu.system, c.prevCPU.system, dtotal)
				s.CPU.IowaitPercent = percentDelta(cpu.iowait, c.prevCPU.iowait, dtotal)
				idle := percentDelta(cpu.idle, c.prevCPU.idle, dtotal)
				s.CPU.UsedPercent = 100 - idle
				if s.CPU.UsedPercent < 0 {
					s.CPU.UsedPercent = 0
				}
				if s.CPU.UsedPercent > 100 {
					s.CPU.UsedPercent = 100
				}
			}
		}
		c.prevCPU = cpu
		c.haveCPU = true
	}

	if mi, err := c.readMemInfo(); err == nil {
		s.Memory = mi
	} else {
		warn("read meminfo: %v", err)
	}
	if disks, err := c.readDisks(); err == nil {
		s.Disks = disks
	} else {
		warn("read disks: %v", err)
	}
	if nets, err := c.readNetwork(now); err == nil {
		s.Network = nets
	} else {
		warn("read network: %v", err)
	}
	if procs, procsRSS, err := c.readProcesses(now, s.Memory.Total, s.CPU.Cores); err == nil {
		s.Processes = procs
		s.processesRSS = procsRSS
	} else {
		warn("read processes: %v", err)
	}

	return s, issues
}

func percentDelta(current, previous, total uint64) float64 {
	if current < previous || total == 0 {
		return 0
	}
	return float64(current-previous) / float64(total) * 100
}

func (c *Collector) readFile(name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(c.proc, name))
}

func (c *Collector) readCPU() (cpuCounters, error) {
	data, err := c.readFile("stat")
	if err != nil {
		return cpuCounters{}, err
	}
	var out cpuCounters
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 {
			continue
		}
		if fields[0] == "cpu" {
			if len(fields) < 9 {
				continue
			}
			vals := make([]uint64, 0, 8)
			for _, f := range fields[1:9] {
				v, err := strconv.ParseUint(f, 10, 64)
				if err != nil {
					return cpuCounters{}, err
				}
				vals = append(vals, v)
			}
			out.user = vals[0]
			out.idle = vals[3] + vals[4]
			out.system = vals[2]
			out.iowait = vals[4]
			out.total = out.user + vals[1] + out.system + out.idle + vals[5] + vals[6] + vals[7]
			continue
		}
		if strings.HasPrefix(fields[0], "cpu") {
			out.cores++
		}
	}
	if out.total == 0 {
		return cpuCounters{}, fmt.Errorf("no cpu counters in /proc/stat")
	}
	return out, nil
}

func (c *Collector) readMemInfo() (MemoryStat, error) {
	data, err := c.readFile("meminfo")
	if err != nil {
		return MemoryStat{}, err
	}
	values := map[string]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 2 {
			continue
		}
		key := strings.TrimSuffix(fields[0], ":")
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err == nil {
			values[key] = v
		}
	}
	// /proc/meminfo reports kB; the API contract uses bytes.
	kb := func(key string) uint64 { return values[key] * 1024 }
	m := MemoryStat{
		Total:     kb("MemTotal"),
		Free:      kb("MemFree"),
		Available: kb("MemAvailable"),
		Buffers:   kb("Buffers"),
		Cached:    kb("Cached"),
		SwapTotal: kb("SwapTotal"),
		SwapUsed:  kb("SwapTotal") - kb("SwapFree"),
	}
	if m.Total > 0 {
		m.Used = m.Total - m.Free - m.Buffers - m.Cached
		m.UsedPercent = float64(m.Used) / float64(m.Total) * 100
		if m.SwapTotal > 0 {
			m.SwapUsedPct = float64(m.SwapUsed) / float64(m.SwapTotal) * 100
		}
	}
	return m, nil
}

var diskFSTypes = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true,
	"btrfs": true, "zfs": true, "f2fs": true, "vfat": true,
}

func (c *Collector) readDisks() ([]DiskStat, error) {
	data, err := c.readFile("mounts")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []DiskStat
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 || !diskFSTypes[fields[2]] {
			continue
		}
		mount := unescapeMount(fields[1])
		if seen[mount] {
			continue
		}
		seen[mount] = true
		var st unix.Statfs_t
		if err := unix.Statfs(mount, &st); err != nil {
			continue
		}
		total := st.Blocks * uint64(st.Bsize)
		free := st.Bfree * uint64(st.Bsize)
		avail := st.Bavail * uint64(st.Bsize)
		d := DiskStat{Mount: mount, FSType: fields[2], Total: total, Free: free, Used: total - avail}
		if total > 0 {
			d.UsedPercent = float64(total-avail) / float64(total) * 100
		}
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mount < out[j].Mount })
	return out, nil
}

func unescapeMount(s string) string {
	for _, pair := range [][2]string{{"\\040", " "}, {"\\011", "\t"}, {"\\012", "\n"}, {"\\134", "\\"}} {
		s = strings.ReplaceAll(s, pair[0], pair[1])
	}
	return s
}

func (c *Collector) readNetwork(now time.Time) ([]NetStat, error) {
	data, err := c.readFile("net/dev")
	if err != nil {
		return nil, err
	}
	current := map[string][2]uint64{}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := scanner.Text()
		idx := strings.Index(line, ":")
		if idx < 0 {
			continue
		}
		name := strings.TrimSpace(line[:idx])
		fields := strings.Fields(line[idx+1:])
		if len(fields) < 9 || name == "lo" {
			continue
		}
		rx, err1 := strconv.ParseUint(fields[0], 10, 64)
		tx, err2 := strconv.ParseUint(fields[8], 10, 64)
		if err1 != nil || err2 != nil {
			continue
		}
		current[name] = [2]uint64{rx, tx}
	}
	dt := 0.0
	if !c.prevNetT.IsZero() {
		dt = now.Sub(c.prevNetT).Seconds()
	}
	var out []NetStat
	for name, counters := range current {
		n := NetStat{Interface: name, RxBytes: counters[0], TxBytes: counters[1]}
		if dt > 0 {
			if prev, ok := c.prevNet[name]; ok && counters[0] >= prev[0] && counters[1] >= prev[1] {
				n.RxRate = float64(counters[0]-prev[0]) / dt
				n.TxRate = float64(counters[1]-prev[1]) / dt
			}
		}
		out = append(out, n)
	}
	c.prevNet = current
	c.prevNetT = now
	sort.Slice(out, func(i, j int) bool { return out[i].Interface < out[j].Interface })
	return out, nil
}

type procSample struct {
	pid    int
	jiffy  uint64
	name   string
	cpu    float64
	rss    uint64
	rssPct float64
}

// readProcesses returns the busiest processes by CPU and by RSS. Both lists
// are built from the same /proc scan; cmdline is read once per pid.
func (c *Collector) readProcesses(now time.Time, memTotal uint64, cores int) ([]ProcessStat, []ProcessStat, error) {
	entries, err := os.ReadDir(c.proc)
	if err != nil {
		return nil, nil, err
	}
	if cores < 1 {
		cores = 1
	}
	current := map[int]uint64{}
	dt := 0.0
	if c.havePid && !c.prevPidT.IsZero() {
		dt = now.Sub(c.prevPidT).Seconds()
	}
	var candidates []procSample
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(c.proc, entry.Name(), "stat"))
		if err != nil {
			continue
		}
		text := string(raw)
		commStart := strings.IndexByte(text, '(')
		commEnd := strings.LastIndexByte(text, ')')
		if commStart < 0 || commEnd <= commStart || commEnd+1 >= len(text) {
			continue
		}
		fields := strings.Fields(text[commEnd+1:])
		if len(fields) < 22 {
			continue
		}
		utime, err1 := strconv.ParseUint(fields[11], 10, 64)
		stime, err2 := strconv.ParseUint(fields[12], 10, 64)
		rssPages, err3 := strconv.ParseUint(fields[21], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		jiffy := utime + stime
		current[pid] = jiffy
		candidates = append(candidates, procSample{
			pid: pid, jiffy: jiffy,
			name: strings.TrimSpace(text[commStart+1 : commEnd]),
			rss:  rssPages * uint64(c.pageSize),
		})
	}

	var totalDelta uint64
	if dt > 0 {
		for pid, jiffy := range current {
			if prev, ok := c.prevPid[pid]; ok && jiffy >= prev {
				totalDelta += jiffy - prev
			}
		}
	}
	for i := range candidates {
		p := &candidates[i]
		if dt > 0 && totalDelta > 0 {
			if prev, ok := c.prevPid[p.pid]; ok && p.jiffy >= prev {
				p.cpu = float64(p.jiffy-prev) / float64(totalDelta) * float64(cores) * 100
				if p.cpu > 100 {
					p.cpu = 100
				}
			}
		}
		if memTotal > 0 {
			p.rssPct = float64(p.rss) / float64(memTotal) * 100
		}
	}

	byCPU := append([]procSample(nil), candidates...)
	sort.Slice(byCPU, func(i, j int) bool {
		if byCPU[i].cpu != byCPU[j].cpu {
			return byCPU[i].cpu > byCPU[j].cpu
		}
		return byCPU[i].rss > byCPU[j].rss
	})
	byRSS := append([]procSample(nil), candidates...)
	sort.Slice(byRSS, func(i, j int) bool {
		if byRSS[i].rss != byRSS[j].rss {
			return byRSS[i].rss > byRSS[j].rss
		}
		return byRSS[i].cpu > byRSS[j].cpu
	})
	n := c.topCount
	if n > len(byCPU) {
		n = len(byCPU)
	}
	commands := make(map[int]string)
	stat := func(p procSample) ProcessStat {
		command, ok := commands[p.pid]
		if !ok {
			cmdline, err := os.ReadFile(filepath.Join(c.proc, strconv.Itoa(p.pid), "cmdline"))
			if err == nil {
				command = strings.TrimSpace(strings.ReplaceAll(string(cmdline), "\x00", " "))
				if len(command) > 200 {
					command = command[:200]
				}
			}
			commands[p.pid] = command
		}
		return ProcessStat{
			PID: p.pid, Name: p.name, Command: command,
			CPUPercent: p.cpu, RSSBytes: p.rss, RSSPercent: p.rssPct,
		}
	}
	out := make([]ProcessStat, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, stat(byCPU[i]))
	}
	outRSS := make([]ProcessStat, 0, n)
	for i := 0; i < n; i++ {
		outRSS = append(outRSS, stat(byRSS[i]))
	}
	c.prevPid = current
	c.prevPidT = now
	c.havePid = true
	return out, outRSS, nil
}
