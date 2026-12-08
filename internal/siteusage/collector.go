// Package siteusage builds per-site numbers for the diagnostics screen:
// requests and 5xx errors from the nginx access log, CPU/RSS from php-fpm pool
// workers and disk usage from the site directories. Everything stays in memory:
// there is no per-site metrics table to migrate or prune.
package siteusage

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Time windows the API accepts.
const (
	WindowHour = "1h"
	WindowDay  = "24h"
	WindowWeek = "7d"
)

// Windows lists the supported windows in display order.
var Windows = []string{WindowHour, WindowDay, WindowWeek}

// Site is the slice of a site record the collector needs.
type Site struct {
	ID     int64
	Name   string
	Domain string
	Root   string
	Hosts  []string
}

// Buckets is one aggregation cell.
type Buckets struct {
	Requests       int64
	Errors4xx      int64
	Errors5xx      int64
	Bytes          int64
	DurationMicros int64
}

func (b *Buckets) add(o Buckets) {
	b.Requests += o.Requests
	b.Errors4xx += o.Errors4xx
	b.Errors5xx += o.Errors5xx
	b.Bytes += o.Bytes
	b.DurationMicros += o.DurationMicros
}

// Stats is one row of the diagnostics table.
type Stats struct {
	SiteID     int64   `json:"site_id"`
	Name       string  `json:"name"`
	Domain     string  `json:"domain"`
	Requests   int64   `json:"requests"`
	Errors4xx  int64   `json:"errors_4xx"`
	Errors5xx  int64   `json:"errors_5xx"`
	Bytes      int64   `json:"bytes"`
	AvgMillis  float64 `json:"avg_ms"`
	ErrorRate  float64 `json:"error_rate"`
	CPUPercent float64 `json:"cpu_percent"`
	RSSBytes   int64   `json:"rss_bytes"`
	DiskBytes  int64   `json:"disk_bytes"`
}

// Collector keeps the aggregates. Start it once; Stats and Lookup are safe for
// concurrent use.
type Collector struct {
	logPath string
	sites   func(context.Context) ([]Site, error)
	dirSize func(context.Context, string) (int64, error)
	log     *slog.Logger

	mu      sync.RWMutex
	siteBy  map[int64]Site
	hostTo  map[string]int64
	nameTo  map[string]int64
	minutes map[int64]map[int64]*Buckets // site → unix minute → cell
	hours   map[int64]map[int64]*Buckets // site → unix hour → cell
	cpu     map[int64]float64
	rss     map[int64]int64
	disk    map[int64]int64
	ticks   map[int64]uint64
	procAt  time.Time
	offset  int64
	started bool
}

// New creates a collector. sites and dirSize are injected so the package stays
// free of store/helper dependencies.
func New(logPath string, sites func(context.Context) ([]Site, error), dirSize func(context.Context, string) (int64, error), log *slog.Logger) *Collector {
	if log == nil {
		log = slog.Default()
	}
	return &Collector{
		logPath: logPath,
		sites:   sites,
		dirSize: dirSize,
		log:     log,
		siteBy:  map[int64]Site{},
		hostTo:  map[string]int64{},
		nameTo:  map[string]int64{},
		minutes: map[int64]map[int64]*Buckets{},
		hours:   map[int64]map[int64]*Buckets{},
		cpu:     map[int64]float64{},
		rss:     map[int64]int64{},
		disk:    map[int64]int64{},
		ticks:   map[int64]uint64{},
	}
}

// Start runs the collector until ctx is cancelled.
func (c *Collector) Start(ctx context.Context) {
	c.Refresh(ctx)
	c.sampleDisks(ctx)
	go func() {
		refresh := time.NewTicker(30 * time.Second)
		tail := time.NewTicker(2 * time.Second)
		proc := time.NewTicker(10 * time.Second)
		disk := time.NewTicker(5 * time.Minute)
		defer refresh.Stop()
		defer tail.Stop()
		defer proc.Stop()
		defer disk.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-refresh.C:
				c.Refresh(ctx)
			case <-tail.C:
				c.ingest()
			case <-proc.C:
				c.sampleProcesses()
			case <-disk.C:
				c.sampleDisks(ctx)
			}
		}
	}()
}

// Refresh reloads the site/host maps so logs and pools resolve to live sites.
func (c *Collector) Refresh(ctx context.Context) {
	if c == nil || c.sites == nil {
		return
	}
	list, err := c.sites(ctx)
	if err != nil {
		c.log.Warn("site usage: list sites", "error", err)
		return
	}
	byID := make(map[int64]Site, len(list))
	hosts := make(map[string]int64, len(list)*2)
	names := make(map[string]int64, len(list))
	for _, site := range list {
		byID[site.ID] = site
		names[site.Name] = site.ID
		hosts[strings.ToLower(site.Domain)] = site.ID
		for _, alias := range site.Hosts {
			hosts[strings.ToLower(alias)] = site.ID
		}
	}
	c.mu.Lock()
	c.siteBy, c.hostTo, c.nameTo = byID, hosts, names
	c.mu.Unlock()
}

// Lookup maps a request host to a site id (0 when the host is not a site).
func (c *Collector) Lookup(host string) int64 {
	if c == nil {
		return 0
	}
	host = strings.ToLower(strings.TrimSpace(host))
	if i := strings.IndexByte(host, ':'); i > 0 {
		host = host[:i]
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hostTo[host]
}

func (c *Collector) ingest() {
	stat, err := os.Stat(c.logPath)
	if err != nil {
		return
	}
	size := stat.Size()
	c.mu.Lock()
	if !c.started {
		// History written before the daemon started is not attributable to a
		// window we can serve; start from the end of the file.
		c.offset, c.started = size, true
	}
	offset := c.offset
	if size < offset {
		offset = 0 // rotated
	}
	c.mu.Unlock()
	if size == offset {
		return
	}
	file, err := os.Open(c.logPath)
	if err != nil {
		return
	}
	defer file.Close()
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return
	}
	reader := bufio.NewReaderSize(file, 64*1024)
	now := time.Now()
	minute, hour := now.Unix()/60, now.Unix()/3600
	consumed := offset
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			break
		}
		consumed += int64(len(line))
		c.record(line, minute, hour)
	}
	c.mu.Lock()
	c.offset = consumed
	c.mu.Unlock()
	c.prune()
}

// record parses one nginx line: host status bytes request_time.
func (c *Collector) record(line string, minute, hour int64) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return
	}
	siteID := c.Lookup(fields[0])
	if siteID == 0 {
		return
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return
	}
	bytes, _ := strconv.ParseInt(strings.TrimSuffix(fields[2], "-"), 10, 64)
	// request_time is seconds with millisecond resolution.
	seconds, _ := strconv.ParseFloat(fields[3], 64)

	cell := Buckets{Requests: 1, Bytes: bytes, DurationMicros: int64(seconds * 1e6)}
	switch {
	case status >= 500:
		cell.Errors5xx = 1
	case status >= 400:
		cell.Errors4xx = 1
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.addLocked(c.minutes, siteID, minute, cell)
	c.addLocked(c.hours, siteID, hour, cell)
}

func (c *Collector) addLocked(set map[int64]map[int64]*Buckets, siteID, slot int64, cell Buckets) {
	bySlot, ok := set[siteID]
	if !ok {
		bySlot = map[int64]*Buckets{}
		set[siteID] = bySlot
	}
	bucket, ok := bySlot[slot]
	if !ok {
		bucket = &Buckets{}
		bySlot[slot] = bucket
	}
	bucket.add(cell)
}

// sampleProcesses reads php-fpm worker processes: each pool is one site.
func (c *Collector) sampleProcesses() {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return
	}
	c.mu.RLock()
	names := c.nameTo
	prevTicks, prevAt := c.ticks, c.procAt
	c.mu.RUnlock()
	if !prevAt.IsZero() && time.Since(prevAt) < time.Second {
		return
	}
	stamp := time.Now()
	ticks := map[int64]uint64{}
	rss := map[int64]int64{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		pool, ok := readPoolName(pid)
		if !ok {
			continue
		}
		siteID := names[strings.TrimPrefix(pool, "base200-")]
		if siteID == 0 {
			continue
		}
		if cpuTicks, ok := readCPUTicks(pid); ok {
			ticks[siteID] += cpuTicks
		}
		if resident, ok := readRSS(pid); ok {
			rss[siteID] += resident
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	elapsed := stamp.Sub(c.procAt).Seconds()
	for siteID, total := range ticks {
		cpu := 0.0
		if prev, ok := prevTicks[siteID]; ok && elapsed > 0 && total >= prev {
			cpu = float64(total-prev) / clockTicks / elapsed * 100
		}
		c.cpu[siteID] = cpu
	}
	for siteID := range prevTicks {
		if _, alive := ticks[siteID]; !alive {
			c.cpu[siteID] = 0
		}
	}
	for siteID, bytes := range rss {
		c.rss[siteID] = bytes
	}
	for siteID := range c.rss {
		if _, alive := rss[siteID]; !alive {
			c.rss[siteID] = 0
		}
	}
	c.ticks = ticks
	c.procAt = stamp
}

// readPoolName returns the php-fpm pool from the process title.
func readPoolName(pid int) (string, bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil || len(raw) == 0 {
		return "", false
	}
	title := strings.ReplaceAll(string(raw), "\x00", " ")
	title = strings.TrimSpace(title)
	if !strings.HasPrefix(title, "php-fpm: pool ") {
		return "", false
	}
	return strings.TrimPrefix(title, "php-fpm: pool "), true
}

const clockTicks = 100.0 // USER_HZ on Linux

// readCPUTicks sums utime+stime for a process.
func readCPUTicks(pid int) (uint64, bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, false
	}
	// The comm field may contain spaces and parentheses; fields start after the
	// last ')'. utime/stime are fields 14 and 15 of the stat line.
	end := strings.LastIndexByte(string(raw), ')')
	if end < 0 || end+2 >= len(raw) {
		return 0, false
	}
	fields := strings.Fields(string(raw[end+2:]))
	if len(fields) < 13 {
		return 0, false
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return utime + stime, true
}

// readRSS returns the resident set size in bytes.
func readRSS(pid int) (int64, bool) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0, false
	}
	pages, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return pages * int64(os.Getpagesize()), true
}

func (c *Collector) sampleDisks(ctx context.Context) {
	if c == nil || c.dirSize == nil {
		return
	}
	c.mu.RLock()
	sites := make([]Site, 0, len(c.siteBy))
	for _, site := range c.siteBy {
		sites = append(sites, site)
	}
	c.mu.RUnlock()
	for _, site := range sites {
		if site.Root == "" {
			continue
		}
		bytes, err := c.dirSize(ctx, filepath.Clean(site.Root))
		if err != nil {
			continue
		}
		c.mu.Lock()
		c.disk[site.ID] = bytes
		c.mu.Unlock()
	}
}

// Stats aggregates one window for every known site.
func (c *Collector) Stats(window string) []Stats {
	if c == nil {
		return []Stats{}
	}
	now := time.Now()
	minute, hour := now.Unix()/60, now.Unix()/3600

	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Stats, 0, len(c.siteBy))
	for siteID, site := range c.siteBy {
		var total Buckets
		switch window {
		case WindowHour:
			for slot, bucket := range c.minutes[siteID] {
				if slot > minute-60 {
					total.add(*bucket)
				}
			}
		case WindowDay:
			for slot, bucket := range c.hours[siteID] {
				if slot > hour-24 {
					total.add(*bucket)
				}
			}
		default: // 7d
			for _, bucket := range c.hours[siteID] {
				total.add(*bucket)
			}
		}
		row := Stats{
			SiteID:     siteID,
			Name:       site.Name,
			Domain:     site.Domain,
			Requests:   total.Requests,
			Errors4xx:  total.Errors4xx,
			Errors5xx:  total.Errors5xx,
			Bytes:      total.Bytes,
			CPUPercent: c.cpu[siteID],
			RSSBytes:   c.rss[siteID],
			DiskBytes:  c.disk[siteID],
		}
		if total.Requests > 0 {
			row.AvgMillis = float64(total.DurationMicros) / float64(total.Requests) / 1000
			row.ErrorRate = float64(total.Errors5xx) / float64(total.Requests) * 100
		}
		out = append(out, row)
	}
	sortStats(out)
	return out
}

// sortStats puts the noisiest sites first: 5xx, then requests, then disk.
func sortStats(rows []Stats) {
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && less(rows[j], rows[j-1]); j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
}

func less(a, b Stats) bool {
	if a.Errors5xx != b.Errors5xx {
		return a.Errors5xx > b.Errors5xx
	}
	if a.Requests != b.Requests {
		return a.Requests > b.Requests
	}
	return a.DiskBytes > b.DiskBytes
}

// prune drops buckets outside the retained windows. Called after ingest so the
// maps cannot grow without bound.
func (c *Collector) prune() {
	now := time.Now()
	minute, hour := now.Unix()/60, now.Unix()/3600
	c.mu.Lock()
	defer c.mu.Unlock()
	for siteID, bySlot := range c.minutes {
		for slot := range bySlot {
			if slot <= minute-60 {
				delete(bySlot, slot)
			}
		}
		if len(bySlot) == 0 {
			delete(c.minutes, siteID)
		}
	}
	for siteID, bySlot := range c.hours {
		for slot := range bySlot {
			if slot <= hour-168 {
				delete(bySlot, slot)
			}
		}
		if len(bySlot) == 0 {
			delete(c.hours, siteID)
		}
	}
}
