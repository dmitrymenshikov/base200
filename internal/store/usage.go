package store

import (
	"context"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/siteusage"
)

// Store implements siteusage.Storage: per-site request/latency buckets and
// per-path hourly aggregates with a flat retention horizon.
var _ siteusage.Storage = (*Store)(nil)

func encodeHits(h [siteusage.HistBuckets]int64) string {
	parts := make([]string, len(h))
	for i, n := range h {
		parts[i] = strconv.FormatInt(n, 10)
	}
	return strings.Join(parts, ",")
}

// parseHits sums comma-separated histogram counts. GROUP_CONCAT over several
// rows produces a multiple of HistBuckets numbers, so values accumulate by
// position modulo HistBuckets; a single row works the same way.
func parseHits(raw string) [siteusage.HistBuckets]int64 {
	var out [siteusage.HistBuckets]int64
	idx := 0
	for _, token := range strings.Split(raw, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if n, err := strconv.ParseInt(token, 10, 64); err == nil {
			out[idx%siteusage.HistBuckets] += n
		}
		idx++
	}
	return out
}

func scanUsageBucket(scan func(dest ...any) error, siteID *int64, resolution *string, bucketStart *int64, b *siteusage.Buckets) error {
	var hits string
	if err := scan(siteID, resolution, bucketStart,
		&b.Requests, &b.Errors4xx, &b.Errors5xx, &b.Bytes,
		&b.DurationMicros, &b.MaxMicros, &b.UpstreamMicros, &hits); err != nil {
		return err
	}
	b.Hist = parseHits(hits)
	return nil
}

// UpsertUsage inserts or replaces site-level buckets (safe to call repeatedly
// while the current minute/hour is still filling).
func (s *Store) UpsertUsage(ctx context.Context, rows []siteusage.UsageRow) error {
	if len(rows) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO site_usage_buckets
		(site_id, resolution, bucket_start, requests, errors_4xx, errors_5xx, bytes, duration_us, max_us, upstream_us, hits)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(site_id, resolution, bucket_start) DO UPDATE SET
			requests = excluded.requests, errors_4xx = excluded.errors_4xx, errors_5xx = excluded.errors_5xx,
			bytes = excluded.bytes, duration_us = excluded.duration_us, max_us = excluded.max_us,
			upstream_us = excluded.upstream_us, hits = excluded.hits`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		b := row.Buckets
		if _, err := stmt.ExecContext(ctx, row.SiteID, row.Resolution, row.BucketStart,
			b.Requests, b.Errors4xx, b.Errors5xx, b.Bytes, b.DurationMicros, b.MaxMicros, b.UpstreamMicros,
			encodeHits(b.Hist)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ReplacePathHour rewrites all path rows of one site-hour so paths pushed out
// of the in-memory top-K do not linger in history.
func (s *Store) ReplacePathHour(ctx context.Context, siteID, hourStart int64, rows []siteusage.PathRow) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM site_path_usage WHERE site_id = ? AND bucket_start = ?`, siteID, hourStart); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO site_path_usage
		(site_id, bucket_start, path, requests, errors_4xx, errors_5xx, bytes, duration_us, max_us, upstream_us, hits)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, row := range rows {
		b := row.Buckets
		if _, err := stmt.ExecContext(ctx, siteID, hourStart, row.Path,
			b.Requests, b.Errors4xx, b.Errors5xx, b.Bytes, b.DurationMicros, b.MaxMicros, b.UpstreamMicros,
			encodeHits(b.Hist)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoadUsage returns minute rows newer than minutesSince plus every hourly row;
// the collector filters hours by each site's retention setting.
func (s *Store) LoadUsage(ctx context.Context, minutesSince int64) ([]siteusage.UsageRow, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT site_id, resolution, bucket_start,
		requests, errors_4xx, errors_5xx, bytes, duration_us, max_us, upstream_us, hits
		FROM site_usage_buckets
		WHERE (resolution = 'minute' AND bucket_start >= ?) OR resolution = 'hour'`,
		minutesSince)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []siteusage.UsageRow
	for rows.Next() {
		var row siteusage.UsageRow
		if err := scanUsageBucket(rows.Scan, &row.SiteID, &row.Resolution, &row.BucketStart, &row.Buckets); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// QueryPaths aggregates hourly path rows of one site in [fromHour, toHour)
// (unix seconds) and returns up to limit slowest paths (by average time) that
// saw at least minRequests requests.
func (s *Store) QueryPaths(ctx context.Context, siteID, fromHour, toHour, minRequests int64, limit int) ([]siteusage.PathStat, error) {
	if limit <= 0 {
		limit = 20
	}
	if toHour <= 0 {
		toHour = 1 << 62
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT path, SUM(requests), SUM(errors_5xx), SUM(bytes),
		SUM(duration_us), MAX(max_us), SUM(upstream_us), GROUP_CONCAT(hits, ',')
		FROM site_path_usage
		WHERE site_id = ? AND bucket_start >= ? AND bucket_start < ?
		GROUP BY path
		HAVING SUM(requests) >= ?
		ORDER BY SUM(duration_us) * 1.0 / SUM(requests) DESC
		LIMIT ?`, siteID, fromHour, toHour, minRequests, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []siteusage.PathStat{}
	for rows.Next() {
		var (
			path string
			b    siteusage.Buckets
			hits string
		)
		if err := rows.Scan(&path, &b.Requests, &b.Errors5xx, &b.Bytes,
			&b.DurationMicros, &b.MaxMicros, &b.UpstreamMicros, &hits); err != nil {
			return nil, err
		}
		b.Hist = parseHits(hits)
		out = append(out, siteusage.PathStat{
			Path:              path,
			Requests:          b.Requests,
			Errors5xx:         b.Errors5xx,
			Bytes:             b.Bytes,
			AvgMillis:         b.AvgMillis(),
			P95Millis:         b.PercentileMillis(95),
			MaxMillis:         b.MaxMillis(),
			UpstreamAvgMillis: b.UpstreamAvgMillis(),
		})
	}
	return out, rows.Err()
}

// SumUsage sums site-level buckets of one resolution in [from, to) unix
// seconds; used for previous-period comparisons.
func (s *Store) SumUsage(ctx context.Context, siteID int64, resolution string, from, to int64) (siteusage.Buckets, error) {
	var b siteusage.Buckets
	var hits string
	err := s.DB.QueryRowContext(ctx, `SELECT
		COALESCE(SUM(requests), 0), COALESCE(SUM(errors_4xx), 0), COALESCE(SUM(errors_5xx), 0),
		COALESCE(SUM(bytes), 0), COALESCE(SUM(duration_us), 0), COALESCE(MAX(max_us), 0),
		COALESCE(SUM(upstream_us), 0), COALESCE(GROUP_CONCAT(hits, ','), '')
		FROM site_usage_buckets
		WHERE site_id = ? AND resolution = ? AND bucket_start >= ? AND bucket_start < ?`,
		siteID, resolution, from, to).Scan(&b.Requests, &b.Errors4xx, &b.Errors5xx, &b.Bytes,
		&b.DurationMicros, &b.MaxMicros, &b.UpstreamMicros, &hits)
	if err != nil {
		return b, err
	}
	b.Hist = parseHits(hits)
	return b, nil
}

// PruneUsage trims history to the retention horizon: minutes older than
// minutesBefore and hourly/path rows older than hoursBefore (unix seconds).
func (s *Store) PruneUsage(ctx context.Context, minutesBefore, hoursBefore int64) error {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM site_usage_buckets WHERE resolution = 'minute' AND bucket_start < ?`, minutesBefore); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM site_usage_buckets WHERE resolution = 'hour' AND bucket_start < ?`, hoursBefore); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM site_path_usage WHERE bucket_start < ?`, hoursBefore); err != nil {
		return err
	}
	return nil
}

// PruneSiteUsage applies one site's retention horizon to hourly buckets and
// path rows.
func (s *Store) PruneSiteUsage(ctx context.Context, siteID, hoursBefore int64) error {
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM site_usage_buckets WHERE site_id = ? AND resolution = 'hour' AND bucket_start < ?`, siteID, hoursBefore); err != nil {
		return err
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM site_path_usage WHERE site_id = ? AND bucket_start < ?`, siteID, hoursBefore); err != nil {
		return err
	}
	return nil
}
