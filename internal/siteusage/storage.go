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
	// LoadUsage returns minute rows with bucket_start >= minutesSince and hour
	// rows with bucket_start >= hoursSince (both unix seconds).
	LoadUsage(ctx context.Context, minutesSince, hoursSince int64) ([]UsageRow, error)
	// QueryPaths aggregates hourly path rows from fromHour (unix seconds) and
	// returns up to limit slowest paths with at least minRequests requests.
	QueryPaths(ctx context.Context, siteID, fromHour, minRequests int64, limit int) ([]PathStat, error)
	// PruneUsage deletes minute rows older than minutesBefore and hour/path
	// rows older than hoursBefore (unix seconds).
	PruneUsage(ctx context.Context, minutesBefore, hoursBefore int64) error
}
