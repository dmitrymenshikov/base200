// Package siteusage builds per-site numbers for the diagnostics screen:
// requests, errors and latency from the nginx access log, CPU/RSS from php-fpm
// pool workers and disk usage from the site directories. Site-level buckets
// and per-path hourly aggregates are flushed to the core database so charts
// survive daemon restarts; recent buckets stay in memory for live stats.
package siteusage

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UsageLogPath is the nginx access log the collector tails.
const UsageLogPath = "/var/log/base200/nginx-usage.log"

// NginxConfPath is the drop-in nginx config that defines the usage log format.
const NginxConfPath = "/etc/nginx/conf.d/base200-usage.conf"

// NginxConf is the desired content of NginxConfPath. Fields: host, status,
// body bytes, request time, method, request_uri (raw, query is stripped by the
// collector) and upstream_response_time. install.sh writes the same block;
// the daemon reconciles the file on start so upgrades pick up new fields.
const NginxConf = "# Managed by Base200. Request accounting for the diagnostics screen.\n" +
	"log_format base200_usage '$host $status $body_bytes_sent $request_time $request_method $request_uri $upstream_response_time';\n" +
	"access_log " + UsageLogPath + " base200_usage;\n"

// Time windows the API accepts.
const (
	WindowHour  = "1h"
	WindowDay   = "24h"
	WindowWeek  = "7d"
	WindowMonth = "30d"
)

// Windows lists the supported windows in display order.
var Windows = []string{WindowHour, WindowDay, WindowWeek, WindowMonth}

// Site is the slice of a site record the collector needs.
type Site struct {
	ID            int64
	Name          string
	Domain        string
	Root          string
	Hosts         []string
	RetentionDays int // 0 = global default (RetentionDays)
}

// History retention: a flat 30-day default horizon; a site may override it
// with its own usage_retention_days (1..365). Minute buckets are kept 48
// hours for all sites, hourly buckets and per-path hour aggregates follow the
// site horizon.
const (
	RetentionDays        = 30
	MaxRetentionDays     = 365
	MinuteRetentionHours = 48
	maxRetentionSlots    = MaxRetentionDays * 24
	minuteRetentionSlots = MinuteRetentionHours * 60
	hourRetentionSlots   = RetentionDays * 24
)

// retentionSlots turns a site's retention setting into hourly slots; 0 means
// the global default and values above MaxRetentionDays are clamped.
func retentionSlots(days int) int64 {
	if days <= 0 {
		days = RetentionDays
	}
	if days > MaxRetentionDays {
		days = MaxRetentionDays
	}
	return int64(days) * 24
}

// Path aggregation caps: at most MaxPathsPerHour distinct paths per site-hour;
// the rest folds into OtherPath so a crawler cannot grow the map unbounded.
const (
	MaxPathsPerHour = 100
	OtherPath       = "*"
	maxPathLength   = 160
)

// durationBoundsMs are the upper bounds of the latency histogram; the last
// cell is the overflow (> 5 s).
var durationBoundsMs = [7]int64{50, 100, 200, 500, 1000, 2000, 5000}

// HistBuckets is the number of histogram cells (bounds + overflow).
const HistBuckets = 8

// Buckets is one aggregation cell.
type Buckets struct {
	Requests       int64
	Errors4xx      int64
	Errors5xx      int64
	Bytes          int64
	DurationMicros int64
	UpstreamMicros int64
	MaxMicros      int64
	Hist           [HistBuckets]int64
}

func (b *Buckets) add(o Buckets) {
	b.Requests += o.Requests
	b.Errors4xx += o.Errors4xx
	b.Errors5xx += o.Errors5xx
	b.Bytes += o.Bytes
	b.DurationMicros += o.DurationMicros
	b.UpstreamMicros += o.UpstreamMicros
	if o.MaxMicros > b.MaxMicros {
		b.MaxMicros = o.MaxMicros
	}
	for i := range b.Hist {
		b.Hist[i] += o.Hist[i]
	}
}

func histIndex(micros int64) int {
	ms := float64(micros) / 1000
	for i, bound := range durationBoundsMs {
		if ms <= float64(bound) {
			return i
		}
	}
	return HistBuckets - 1
}

// AvgMillis is the mean request time of the cell.
func (b *Buckets) AvgMillis() float64 {
	if b.Requests <= 0 {
		return 0
	}
	return roundMillis(float64(b.DurationMicros) / float64(b.Requests) / 1000)
}

// MaxMillis is the slowest request in the cell.
func (b *Buckets) MaxMillis() float64 {
	return roundMillis(float64(b.MaxMicros) / 1000)
}

// UpstreamAvgMillis is the mean upstream (php-fpm) response time.
func (b *Buckets) UpstreamAvgMillis() float64 {
	if b.Requests <= 0 {
		return 0
	}
	return roundMillis(float64(b.UpstreamMicros) / float64(b.Requests) / 1000)
}

// PercentileMillis returns the upper bound of the histogram cell where the
// cumulative request share reaches q (0..100). The overflow cell reports the
// observed maximum so a p95 above 5 s is not flattened to 5 s.
func (b *Buckets) PercentileMillis(q float64) float64 {
	var total int64
	for _, n := range b.Hist {
		total += n
	}
	if total <= 0 {
		return 0
	}
	target := int64(math.Ceil(q / 100 * float64(total)))
	if target < 1 {
		target = 1
	}
	var cum int64
	for i, n := range b.Hist {
		cum += n
		if cum < target {
			continue
		}
		if i < len(durationBoundsMs) {
			return float64(durationBoundsMs[i])
		}
		if b.MaxMicros > 0 {
			return roundMillis(float64(b.MaxMicros) / 1000)
		}
		return float64(durationBoundsMs[len(durationBoundsMs)-1])
	}
	return b.MaxMillis()
}

func roundMillis(v float64) float64 {
	return math.Round(v*100) / 100
}

// Stats is one row of the diagnostics table.
type Stats struct {
	SiteID            int64   `json:"site_id"`
	Name              string  `json:"name"`
	Domain            string  `json:"domain"`
	Requests          int64   `json:"requests"`
	Errors4xx         int64   `json:"errors_4xx"`
	Errors5xx         int64   `json:"errors_5xx"`
	Bytes             int64   `json:"bytes"`
	AvgMillis         float64 `json:"avg_ms"`
	P95Millis         float64 `json:"p95_ms"`
	MaxMillis         float64 `json:"max_ms"`
	UpstreamAvgMillis float64 `json:"upstream_avg_ms"`
	ErrorRate         float64 `json:"error_rate"`
	CPUPercent        float64 `json:"cpu_percent"`
	RSSBytes          int64   `json:"rss_bytes"`
	DiskBytes         int64   `json:"disk_bytes"`
}

// Point is one time-series sample for the site chart.
type Point struct {
	Time              string  `json:"time"`
	Requests          int64   `json:"requests"`
	Errors4xx         int64   `json:"errors_4xx"`
	Errors5xx         int64   `json:"errors_5xx"`
	Bytes             int64   `json:"bytes"`
	AvgMillis         float64 `json:"avg_ms"`
	P95Millis         float64 `json:"p95_ms"`
	MaxMillis         float64 `json:"max_ms"`
	UpstreamAvgMillis float64 `json:"upstream_avg_ms"`
}

// PathStat is one row of the slow-pages table. Prev* fields compare the path
// with the preceding window of the same length; AvgChangePercent is the
// relative change of the average response time (0 when there is no previous
// traffic for the path).
type PathStat struct {
	Path              string  `json:"path"`
	Requests          int64   `json:"requests"`
	Errors5xx         int64   `json:"errors_5xx"`
	Bytes             int64   `json:"bytes"`
	AvgMillis         float64 `json:"avg_ms"`
	P95Millis         float64 `json:"p95_ms"`
	MaxMillis         float64 `json:"max_ms"`
	UpstreamAvgMillis float64 `json:"upstream_avg_ms"`
	PrevRequests      int64   `json:"prev_requests"`
	PrevAvgMillis     float64 `json:"prev_avg_ms"`
	AvgChangePercent  float64 `json:"avg_change_percent"`
}

func pathStat(path string, b Buckets) PathStat {
	return PathStat{
		Path:              path,
		Requests:          b.Requests,
		Errors5xx:         b.Errors5xx,
		Bytes:             b.Bytes,
		AvgMillis:         b.AvgMillis(),
		P95Millis:         b.PercentileMillis(95),
		MaxMillis:         b.MaxMillis(),
		UpstreamAvgMillis: b.UpstreamAvgMillis(),
	}
}

// Collector keeps the aggregates. Start it once; Stats and Lookup are safe for
// concurrent use.
type Collector struct {
	logPath string
	sites   func(context.Context) ([]Site, error)
	dirSize func(context.Context, string) (int64, error)
	log     *slog.Logger

	mu        sync.RWMutex
	siteBy    map[int64]Site
	hostTo    map[string]int64
	nameTo    map[string]int64
	minutes   map[int64]map[int64]*Buckets            // site → unix minute → cell
	hours     map[int64]map[int64]*Buckets            // site → unix hour → cell
	pathHours map[int64]map[int64]map[string]*Buckets // site → unix hour → path → cell
	cpu       map[int64]float64
	rss       map[int64]int64
	disk      map[int64]int64
	ticks     map[int64]uint64
	procAt    time.Time
	offset    int64
	started   bool
	storage   Storage
}

// New creates a collector. sites and dirSize are injected so the package stays
// free of store/helper dependencies.
func New(logPath string, sites func(context.Context) ([]Site, error), dirSize func(context.Context, string) (int64, error), log *slog.Logger) *Collector {
	if log == nil {
		log = slog.Default()
	}
	return &Collector{
		logPath:   logPath,
		sites:     sites,
		dirSize:   dirSize,
		log:       log,
		siteBy:    map[int64]Site{},
		hostTo:    map[string]int64{},
		nameTo:    map[string]int64{},
		minutes:   map[int64]map[int64]*Buckets{},
		hours:     map[int64]map[int64]*Buckets{},
		pathHours: map[int64]map[int64]map[string]*Buckets{},
		cpu:       map[int64]float64{},
		rss:       map[int64]int64{},
		disk:      map[int64]int64{},
		ticks:     map[int64]uint64{},
	}
}

// Start runs the collector until ctx is cancelled.
func (c *Collector) Start(ctx context.Context) {
	c.Refresh(ctx)
	c.bootHistory(ctx)
	c.sampleDisks(ctx)
	go func() {
		refresh := time.NewTicker(30 * time.Second)
		tail := time.NewTicker(2 * time.Second)
		proc := time.NewTicker(10 * time.Second)
		disk := time.NewTicker(5 * time.Minute)
		flush := time.NewTicker(30 * time.Second)
		prune := time.NewTicker(time.Hour)
		defer refresh.Stop()
		defer tail.Stop()
		defer proc.Stop()
		defer disk.Stop()
		defer flush.Stop()
		defer prune.Stop()
		for {
			select {
			case <-ctx.Done():
				// Persist the final partial buckets; the store is still open
				// while the daemon waits for background workers to stop.
				c.flush(context.Background())
				return
			case <-refresh.C:
				c.Refresh(ctx)
			case <-tail.C:
				c.ingest()
			case <-proc.C:
				c.sampleProcesses()
			case <-disk.C:
				c.sampleDisks(ctx)
			case <-flush.C:
				c.flush(ctx)
			case <-prune.C:
				c.pruneStorage(ctx)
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

// record parses one nginx line: host status bytes request_time
// [method request_uri upstream_response_time]. v3 lines feed the path table;
// pre-upgrade four-field lines still count toward site totals.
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
	micros := int64(seconds * 1e6)

	var upstreamMicros int64
	if len(fields) >= 7 {
		// The upstream field is last: multiple attempts may embed spaces or
		// commas ("0.005, 0.002"), so the tail is summed token by token.
		upstreamMicros = parseUpstreamMicros(fields[6:])
	}

	cell := Buckets{
		Requests:       1,
		Bytes:          bytes,
		DurationMicros: micros,
		MaxMicros:      micros,
		UpstreamMicros: upstreamMicros,
	}
	cell.Hist[histIndex(micros)] = 1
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
	if len(fields) >= 7 {
		c.addPathLocked(siteID, hour, NormalizePath(fields[5]), cell)
	}
}

// parseUpstreamMicros sums upstream attempt times; "-" and empty tokens are
// skipped and a broken value contributes zero.
func parseUpstreamMicros(tokens []string) int64 {
	var total float64
	for _, token := range tokens {
		token = strings.Trim(token, ",:")
		if token == "" || token == "-" {
			continue
		}
		if seconds, err := strconv.ParseFloat(token, 64); err == nil && seconds >= 0 {
			total += seconds
		}
	}
	return int64(total * 1e6)
}

// NormalizePath reduces a raw $request_uri to a stable low-cardinality key:
// query and fragment are dropped, id-like segments become "*", the result is
// capped at maxPathLength.
func NormalizePath(uri string) string {
	if i := strings.IndexAny(uri, "?#"); i >= 0 {
		uri = uri[:i]
	}
	if uri == "" {
		return "/"
	}
	// Absolute-form request lines from proxies: http://host/path.
	if strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://") {
		rest := uri[strings.Index(uri, "://")+3:]
		if i := strings.IndexByte(rest, '/'); i >= 0 {
			uri = rest[i:]
		} else {
			uri = "/"
		}
	}
	if !strings.HasPrefix(uri, "/") {
		uri = "/" + uri
	}
	segments := strings.Split(uri, "/")
	for i, seg := range segments {
		if isIDSegment(seg) {
			segments[i] = "*"
		}
	}
	out := strings.Join(segments, "/")
	if len(out) > maxPathLength {
		out = out[:maxPathLength]
	}
	if out == "" {
		return "/"
	}
	return out
}

// isIDSegment matches path parts that vary per record: numbers, UUIDs and
// long hex or opaque tokens. Short slugs stay as-is — those are stable pages.
func isIDSegment(seg string) bool {
	if seg == "" {
		return false
	}
	if len(seg) > 40 {
		return true
	}
	digits, hex, hasDigit := true, true, false
	for _, r := range seg {
		if r >= '0' && r <= '9' {
			hasDigit = true
		} else {
			digits = false
		}
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == '-') {
			hex = false
		}
	}
	if digits {
		return true
	}
	// UUIDs and long hex ids collapse; words like "facade" stay readable.
	return hex && hasDigit && len(seg) >= 8
}

// addPathLocked records a path bucket with a per-site-hour cap: new paths
// beyond MaxPathsPerHour fold into OtherPath.
func (c *Collector) addPathLocked(siteID, hour int64, path string, cell Buckets) {
	byHour, ok := c.pathHours[siteID]
	if !ok {
		byHour = map[int64]map[string]*Buckets{}
		c.pathHours[siteID] = byHour
	}
	paths, ok := byHour[hour]
	if !ok {
		paths = map[string]*Buckets{}
		byHour[hour] = paths
	}
	if _, exists := paths[path]; !exists && len(paths) >= MaxPathsPerHour {
		path = OtherPath
	}
	bucket, ok := paths[path]
	if !ok {
		bucket = &Buckets{}
		paths[path] = bucket
	}
	bucket.add(cell)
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
		case WindowWeek:
			for slot, bucket := range c.hours[siteID] {
				if slot > hour-168 {
					total.add(*bucket)
				}
			}
		default: // 30d: the whole retained hourly series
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
			row.AvgMillis = total.AvgMillis()
			row.P95Millis = total.PercentileMillis(95)
			row.MaxMillis = total.MaxMillis()
			row.UpstreamAvgMillis = total.UpstreamAvgMillis()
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
		slots := retentionSlots(c.siteBy[siteID].RetentionDays)
		for slot := range bySlot {
			if slot <= hour-slots {
				delete(bySlot, slot)
			}
		}
		if len(bySlot) == 0 {
			delete(c.hours, siteID)
		}
	}
	// Path buckets only live in memory for the current and previous hour;
	// the full 30-day history is read from the database.
	for siteID, byHour := range c.pathHours {
		for slot := range byHour {
			if slot <= hour-2 {
				delete(byHour, slot)
			}
		}
		if len(byHour) == 0 {
			delete(c.pathHours, siteID)
		}
	}
}
