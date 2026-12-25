package store

import (
	"context"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/siteusage"
)

func histForTest(ms int64) [siteusage.HistBuckets]int64 {
	var h [siteusage.HistBuckets]int64
	idx := siteusage.HistBuckets - 1
	for i, bound := range []int64{50, 100, 200, 500, 1000, 2000, 5000} {
		if ms <= bound {
			idx = i
			break
		}
	}
	h[idx] = 1
	return h
}

func bucket(ms int64) siteusage.Buckets {
	return siteusage.Buckets{Requests: 1, DurationMicros: ms * 1000, MaxMicros: ms * 1000, Hist: histForTest(ms)}
}

// Persisted buckets survive a reopen, path hours are replaced wholesale and
// pruning drops rows outside the horizon.
func TestUsagePersistence(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	if err := st.UpsertUsage(ctx, []siteusage.UsageRow{
		{SiteID: 1, Resolution: "minute", BucketStart: 3600, Buckets: bucket(30)},
		{SiteID: 1, Resolution: "hour", BucketStart: 3600, Buckets: bucket(900)},
		{SiteID: 2, Resolution: "hour", BucketStart: 3600, Buckets: bucket(10)},
	}); err != nil {
		t.Fatal(err)
	}
	// Upsert of the same bucket replaces it instead of adding a second row.
	if err := st.UpsertUsage(ctx, []siteusage.UsageRow{{SiteID: 2, Resolution: "hour", BucketStart: 3600, Buckets: bucket(20)}}); err != nil {
		t.Fatal(err)
	}
	rows, err := st.LoadUsage(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}

	slow := siteusage.Buckets{Requests: 10, DurationMicros: 2_000_000, MaxMicros: 500_000, Hist: [siteusage.HistBuckets]int64{0, 0, 0, 0, 0, 0, 0, 10}}
	fast := siteusage.Buckets{Requests: 10, DurationMicros: 100_000, MaxMicros: 30_000, Hist: [siteusage.HistBuckets]int64{10}}
	if err := st.ReplacePathHour(ctx, 1, 3600, []siteusage.PathRow{
		{SiteID: 1, BucketStart: 3600, Path: "/slow", Buckets: slow},
		{SiteID: 1, BucketStart: 3600, Path: "/fast", Buckets: fast},
	}); err != nil {
		t.Fatal(err)
	}
	// Rewriting the hour drops /slow; the next hour adds another /fast bucket.
	if err := st.ReplacePathHour(ctx, 1, 3600, []siteusage.PathRow{{SiteID: 1, BucketStart: 3600, Path: "/fast", Buckets: fast}}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplacePathHour(ctx, 1, 7200, []siteusage.PathRow{{SiteID: 1, BucketStart: 7200, Path: "/fast", Buckets: fast}}); err != nil {
		t.Fatal(err)
	}
	paths, err := st.QueryPaths(ctx, 1, 3600, 100000, 1, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0].Path != "/fast" || paths[0].Requests != 20 || paths[0].P95Millis != 50 || paths[0].MaxMillis != 30 {
		t.Fatalf("paths = %+v", paths)
	}
	if none, err := st.QueryPaths(ctx, 1, 3600, 100000, 100, 10); err != nil || len(none) != 0 {
		t.Fatalf("min_requests filter failed: %+v, %v", none, err)
	}

	sum, err := st.SumUsage(ctx, 1, "hour", 3600, 7200)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Requests != 1 || sum.MaxMillis() != 900 || sum.PercentileMillis(95) != 1000 {
		t.Fatalf("sum = %+v", sum)
	}

	if err := st.PruneUsage(ctx, 7200, 7200); err != nil {
		t.Fatal(err)
	}
	rows, _ = st.LoadUsage(ctx, 0)
	if len(rows) != 0 {
		t.Fatalf("after prune rows = %+v", rows)
	}
}
