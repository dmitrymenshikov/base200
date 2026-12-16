package siteusage

import (
	"context"
	"math"
	"time"
)

// SetStorage attaches persistence. Call before Start; nil disables history.
func (c *Collector) SetStorage(st Storage) {
	if c != nil {
		c.storage = st
	}
}

// bootHistory loads retained hourly buckets and the last hour of minute
// buckets into memory so Stats and the chart survive a daemon restart. The
// flush loop keeps the database in sync afterwards.
func (c *Collector) bootHistory(ctx context.Context) {
	if c == nil || c.storage == nil {
		return
	}
	now := time.Now()
	curMin, curHour := now.Unix()/60, now.Unix()/3600
	rows, err := c.storage.LoadUsage(ctx, (curMin-60)*60)
	if err != nil {
		c.log.Warn("site usage: load history", "error", err)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, row := range rows {
		site, known := c.siteBy[row.SiteID]
		if !known {
			continue
		}
		switch row.Resolution {
		case "minute":
			slot := row.BucketStart / 60
			if slot > curMin-60 {
				c.addLocked(c.minutes, row.SiteID, slot, row.Buckets)
			}
		case "hour":
			slot := row.BucketStart / 3600
			if slot > curHour-retentionSlots(site.RetentionDays) && slot <= curHour {
				c.addLocked(c.hours, row.SiteID, slot, row.Buckets)
			}
		}
	}
}

// flush writes the current and previous minute/hour buckets and path rows to
// storage. Replace semantics (upsert / delete-insert per hour) make it safe to
// call repeatedly while the buckets are still filling.
func (c *Collector) flush(ctx context.Context) {
	if c == nil || c.storage == nil {
		return
	}
	now := time.Now().Unix()
	curMin, curHour := now/60, now/3600

	type pathJob struct {
		siteID    int64
		hourStart int64
		rows      []PathRow
	}
	var rows []UsageRow
	var jobs []pathJob

	c.mu.RLock()
	known := c.siteBy
	for _, slot := range []int64{curMin - 1, curMin} {
		for siteID, bySlot := range c.minutes {
			if _, ok := known[siteID]; !ok {
				continue
			}
			if b, ok := bySlot[slot]; ok {
				rows = append(rows, UsageRow{SiteID: siteID, Resolution: "minute", BucketStart: slot * 60, Buckets: *b})
			}
		}
	}
	for _, slot := range []int64{curHour - 1, curHour} {
		for siteID, bySlot := range c.hours {
			if _, ok := known[siteID]; !ok {
				continue
			}
			if b, ok := bySlot[slot]; ok {
				rows = append(rows, UsageRow{SiteID: siteID, Resolution: "hour", BucketStart: slot * 3600, Buckets: *b})
			}
		}
	}
	for siteID, byHour := range c.pathHours {
		if _, ok := known[siteID]; !ok {
			continue
		}
		for _, slot := range []int64{curHour - 1, curHour} {
			paths, ok := byHour[slot]
			if !ok || len(paths) == 0 {
				continue
			}
			jobRows := make([]PathRow, 0, len(paths))
			for path, b := range paths {
				jobRows = append(jobRows, PathRow{SiteID: siteID, BucketStart: slot * 3600, Path: path, Buckets: *b})
			}
			jobs = append(jobs, pathJob{siteID: siteID, hourStart: slot * 3600, rows: jobRows})
		}
	}
	c.mu.RUnlock()

	if len(rows) > 0 {
		if err := c.storage.UpsertUsage(ctx, rows); err != nil {
			c.log.Warn("site usage: flush buckets", "error", err)
		}
	}
	for _, job := range jobs {
		if err := c.storage.ReplacePathHour(ctx, job.siteID, job.hourStart, job.rows); err != nil {
			c.log.Warn("site usage: flush paths", "error", err, "site_id", job.siteID)
		}
	}
}

// pruneStorage trims persisted history: minutes globally to 48 hours, hours
// and paths per site to its configured horizon, plus a global sweep at the
// maximum horizon so rows of deleted sites do not linger.
func (c *Collector) pruneStorage(ctx context.Context) {
	if c == nil || c.storage == nil {
		return
	}
	now := time.Now().Unix()
	curMin, curHour := now/60, now/3600
	minutesBefore := (curMin - minuteRetentionSlots) * 60
	maxHoursBefore := (curHour - maxRetentionSlots) * 3600
	if err := c.storage.PruneUsage(ctx, minutesBefore, maxHoursBefore); err != nil {
		c.log.Warn("site usage: prune history", "error", err)
	}
	type siteTarget struct {
		id   int64
		days int
	}
	c.mu.RLock()
	targets := make([]siteTarget, 0, len(c.siteBy))
	for id, site := range c.siteBy {
		targets = append(targets, siteTarget{id: id, days: site.RetentionDays})
	}
	c.mu.RUnlock()
	for _, target := range targets {
		before := (curHour - retentionSlots(target.days)) * 3600
		if err := c.storage.PruneSiteUsage(ctx, target.id, before); err != nil {
			c.log.Warn("site usage: prune site history", "error", err, "site_id", target.id)
		}
	}
}

// windowSlots resolves the chart window into step, first slot and point count.
// Resolution: minutes for "1h", hours for "24h", "7d" and "30d".
func windowSlots(window string) (step, first, count int64) {
	now := time.Now().Unix()
	curMin, curHour := now/60, now/3600
	switch window {
	case WindowHour:
		step, count = 60, 60
		first = curMin - (count - 1)
	case WindowDay:
		step, count = 3600, 24
		first = curHour - (count - 1)
	case WindowWeek:
		step, count = 3600, 168
		first = curHour - (count - 1)
	default:
		step, count = 3600, hourRetentionSlots
		first = curHour - (count - 1)
	}
	return step, first, count
}

// pointFromBuckets renders one series point from its cell.
func pointFromBuckets(b *Buckets) Point {
	if b == nil {
		return Point{}
	}
	return Point{
		Requests:          b.Requests,
		Errors4xx:         b.Errors4xx,
		Errors5xx:         b.Errors5xx,
		Bytes:             b.Bytes,
		AvgMillis:         b.AvgMillis(),
		P95Millis:         b.PercentileMillis(95),
		MaxMillis:         b.MaxMillis(),
		UpstreamAvgMillis: b.UpstreamAvgMillis(),
	}
}

// Series returns the zero-filled latency/requests series for one site.
func (c *Collector) Series(siteID int64, window string) []Point {
	if c == nil {
		return []Point{}
	}
	step, first, count := windowSlots(window)
	points := make([]Point, 0, count)
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.hours
	if step == 60 {
		src = c.minutes
	}
	siteBuckets := src[siteID]
	for slot := first; slot < first+count; slot++ {
		p := pointFromBuckets(siteBuckets[slot])
		p.Time = time.Unix(slot*step, 0).UTC().Format(time.RFC3339)
		points = append(points, p)
	}
	return points
}

// Summary aggregates the whole window of one site: totals and latency over
// all requests, not an average of per-point averages.
func (c *Collector) Summary(siteID int64, window string) Point {
	if c == nil {
		return Point{}
	}
	step, first, count := windowSlots(window)
	var total Buckets
	c.mu.RLock()
	defer c.mu.RUnlock()
	src := c.hours
	if step == 60 {
		src = c.minutes
	}
	for slot := first; slot < first+count; slot++ {
		if b, ok := src[siteID][slot]; ok {
			total.add(*b)
		}
	}
	return pointFromBuckets(&total)
}

// Paths returns the slowest request paths for one site over a window with a
// comparison against the previous window of the same length. Path buckets are
// hourly, so "1h" covers the current hour bucket.
func (c *Collector) Paths(ctx context.Context, siteID int64, window string, minRequests int64, limit int) ([]PathStat, error) {
	if c == nil || c.storage == nil {
		return []PathStat{}, nil
	}
	curHour := time.Now().Unix() / 3600
	var fromHour, hours int64
	switch window {
	case WindowHour:
		fromHour, hours = curHour, 1
	case WindowDay:
		fromHour, hours = curHour-23, 24
	case WindowWeek:
		fromHour, hours = curHour-167, 168
	default:
		fromHour, hours = curHour-hourRetentionSlots+1, hourRetentionSlots
	}
	toHour := curHour + 1
	rows, err := c.storage.QueryPaths(ctx, siteID, fromHour*3600, toHour*3600, minRequests, limit)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return rows, nil
	}
	prevRows, err := c.storage.QueryPaths(ctx, siteID, (fromHour-hours)*3600, fromHour*3600, 1, MaxPathsPerHour*2)
	if err != nil {
		// A missing comparison must not hide the current slow pages.
		c.log.Warn("site usage: previous paths", "error", err, "site_id", siteID)
		return rows, nil
	}
	prev := make(map[string]PathStat, len(prevRows))
	for _, row := range prevRows {
		prev[row.Path] = row
	}
	for i := range rows {
		old, ok := prev[rows[i].Path]
		if !ok {
			continue
		}
		rows[i].PrevRequests = old.Requests
		rows[i].PrevAvgMillis = old.AvgMillis
		if old.AvgMillis > 0 {
			rows[i].AvgChangePercent = math.Round((rows[i].AvgMillis-old.AvgMillis)/old.AvgMillis*1000) / 10
		}
	}
	return rows, nil
}

// PreviousSummary aggregates the window right before the current one (same
// length) for trend indicators; the data comes from persisted buckets because
// the in-memory series only keeps the current window.
func (c *Collector) PreviousSummary(ctx context.Context, siteID int64, window string) Point {
	if c == nil || c.storage == nil {
		return Point{}
	}
	step, first, count := windowSlots(window)
	resolution := "hour"
	from, to := (first-count)*3600, first*3600
	if step == 60 {
		resolution = "minute"
		from, to = (first-count)*60, first*60
	}
	b, err := c.storage.SumUsage(ctx, siteID, resolution, from, to)
	if err != nil {
		c.log.Warn("site usage: previous summary", "error", err, "site_id", siteID)
		return Point{}
	}
	return pointFromBuckets(&b)
}
