package siteusage

import "context"

// UsageRow is one persisted site-level aggregation bucket.
type UsageRow struct {
	SiteID      int64
	Resolution  string // "minute" | "hour"
	BucketStart int64  // unix seconds, UTC-aligned
	Buckets
}

// PathRow is one persisted hourly aggregation bucket for a request path.
type PathRow struct {
	SiteID      int64
	BucketStart int64 // unix seconds, hour-aligned
	Path        string
	Buckets
}

// Storage persists usage history so charts survive restarts. *store.Store
// implements it; nil disables persistence (tests, minimal setups).
type Storage interface {
	// UpsertUsage inserts or replaces site-level buckets.
	UpsertUsage(ctx context.Context, rows []UsageRow) error
	// ReplacePathHour rewrites all path rows of one site-hour in a transaction,
	// so paths pushed out of the top-K do not linger.
	ReplacePathHour(ctx context.Context, siteID, hourStart int64, rows []PathRow) error
	// LoadUsage returns minute rows newer than minutesSince (unix seconds)
	// plus all hourly rows; the collector filters hours by each site's
	// retention.
	LoadUsage(ctx context.Context, minutesSince int64) ([]UsageRow, error)
	// QueryPaths aggregates hourly path rows of one site in [fromHour, toHour)
	// (unix seconds) and returns up to limit slowest paths with at least
	// minRequests requests.
	QueryPaths(ctx context.Context, siteID, fromHour, toHour, minRequests int64, limit int) ([]PathStat, error)
	// SumUsage sums site-level buckets of one resolution in [from, to)
	// (bucket_start unix seconds) — used for previous-period comparisons.
	SumUsage(ctx context.Context, siteID int64, resolution string, from, to int64) (Buckets, error)
	// PruneUsage deletes minute rows older than minutesBefore and hour/path
	// rows older than hoursBefore (global sweep, unix seconds).
	PruneUsage(ctx context.Context, minutesBefore, hoursBefore int64) error
	// PruneSiteUsage deletes hour/path rows of one site older than hoursBefore.
	PruneSiteUsage(ctx context.Context, siteID, hoursBefore int64) error
}
