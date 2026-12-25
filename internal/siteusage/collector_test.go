package siteusage

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func newTestCollector(t *testing.T) (*Collector, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "usage.log")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sites := func(context.Context) ([]Site, error) {
		return []Site{
			{ID: 1, Name: "demo", Domain: "demo.local", Root: "/srv/demo", Hosts: []string{"www.demo.local"}},
			{ID: 2, Name: "shop", Domain: "shop.local", Root: "/srv/shop"},
		}, nil
	}
	c := New(path, sites, func(context.Context, string) (int64, error) { return 2048, nil }, nil)
	c.Refresh(context.Background())
	return c, path
}

func appendLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, line := range lines {
		if _, err := file.WriteString(line + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

// Parsing and attribution: requests land on the right site, 5xx are counted,
// alias hosts resolve and foreign hosts are ignored.
func TestIngestCountsByHost(t *testing.T) {
	c, path := newTestCollector(t)
	c.ingest() // first pass only positions the reader at the end of the file

	appendLines(t, path,
		"demo.local 200 1000 0.010",
		"demo.local 500 200 0.500",
		"www.demo.local 404 10 0.001",
		"shop.local 503 0 1.000",
		"panel.local 200 500 0.02", // not a site: ignored
	)
	c.ingest()

	rows := c.Stats(WindowHour)
	byDomain := map[string]Stats{}
	for _, row := range rows {
		byDomain[row.Domain] = row
	}

	demo := byDomain["demo.local"]
	if demo.Requests != 3 || demo.Errors5xx != 1 || demo.Errors4xx != 1 || demo.Bytes != 1210 {
		t.Fatalf("demo buckets = %+v", demo)
	}
	if demo.AvgMillis < 169 || demo.AvgMillis > 172 {
		t.Fatalf("demo average = %v ms", demo.AvgMillis)
	}
	shop := byDomain["shop.local"]
	if shop.Requests != 1 || shop.Errors5xx != 1 || shop.Bytes != 0 {
		t.Fatalf("shop buckets = %+v", shop)
	}
	// Writes before the collector started are never replayed.
	appendLines(t, path, "demo.local 200 1 0.001")
	c.ingest()
	rows = c.Stats(WindowHour)
	for _, row := range rows {
		if row.Domain == "demo.local" && row.Requests != 4 {
			t.Fatalf("incremental read failed: %+v", row)
		}
	}
}

// A rotated log (smaller than the offset) is re-read from the start instead of
// losing everything.
func TestIngestHandlesRotation(t *testing.T) {
	c, path := newTestCollector(t)
	c.ingest()
	appendLines(t, path, "demo.local 200 100 0.001")
	c.ingest()

	if err := os.WriteFile(path, []byte("demo.local 200 50 0.001\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.ingest()

	rows := c.Stats(WindowHour)
	if len(rows) == 0 || rows[0].Domain != "demo.local" || rows[0].Requests != 2 {
		t.Fatalf("rotation was not handled: %+v", rows)
	}
}

// Windows aggregate different granularity but the same events.
func TestStatsWindows(t *testing.T) {
	c, path := newTestCollector(t)
	c.ingest()
	appendLines(t, path, "demo.local 500 10 0.1", "shop.local 200 20 0.2")
	c.ingest()

	for _, window := range Windows {
		rows := c.Stats(window)
		var requests int64
		for _, row := range rows {
			requests += row.Requests
		}
		if requests != 2 {
			t.Fatalf("%s requests = %d, want 2", window, requests)
		}
	}
	if rows := c.Stats(WindowHour); rows[0].Errors5xx != 1 {
		t.Fatalf("5xx must sort first: %+v", rows[0])
	}
	// Unknown windows fall back to the widest range instead of returning junk.
	if len(c.Stats("bogus")) != 2 {
		t.Fatal("unknown window must still return rows")
	}
}

// Disk numbers come from the injected helper so the package stays testable.
func TestSampleDisks(t *testing.T) {
	c, _ := newTestCollector(t)
	c.sampleDisks(context.Background())
	for _, row := range c.Stats(WindowDay) {
		if row.DiskBytes != 2048 {
			t.Fatalf("disk = %d, want 2048", row.DiskBytes)
		}
	}
}

// v3 lines feed the latency histogram, upstream time and the path table; the
// top-K cap folds the tail into OtherPath.
func TestV3LineParsingAndPathCap(t *testing.T) {
	c, path := newTestCollector(t)
	c.ingest()
	appendLines(t, path,
		"demo.local 200 1000 0.030 GET /api/items/123?page=2 0.020",
		"demo.local 500 10 0.900 GET /orders/550e8400-e29b-41d4-a716-446655440000/edit 0.800",
	)
	c.ingest()

	demo := c.Stats(WindowHour)[0]
	if demo.Domain != "demo.local" || demo.Requests != 2 || demo.AvgMillis != 465 || demo.MaxMillis != 900 {
		t.Fatalf("demo stats = %+v", demo)
	}
	if demo.P95Millis != 1000 {
		t.Fatalf("p95 = %v, want the overflow cell bound 1000", demo.P95Millis)
	}
	// 20 ms + 800 ms upstream over two requests.
	if demo.UpstreamAvgMillis != 410 {
		t.Fatalf("upstream avg = %v, want 410", demo.UpstreamAvgMillis)
	}

	for _, tc := range [][2]string{
		{"/api/items/123?page=2", "/api/items/*"},
		{"/orders/550e8400-e29b-41d4-a716-446655440000/edit", "/orders/*/edit"},
		{"/catalog/symfony/page", "/catalog/symfony/page"},
		{"?only=query", "/"},
	} {
		if got := NormalizePath(tc[0]); got != tc[1] {
			t.Errorf("NormalizePath(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}

	const hour = int64(7)
	for i := 0; i < MaxPathsPerHour; i++ {
		c.addPathLocked(1, hour, fmt.Sprintf("/p%d", i), Buckets{Requests: 1})
	}
	c.addPathLocked(1, hour, "/overflow", Buckets{Requests: 1})
	paths := c.pathHours[1][hour]
	if len(paths) != MaxPathsPerHour+1 || paths[OtherPath].Requests != 1 {
		t.Fatalf("paths = %d, other = %+v", len(paths), paths[OtherPath])
	}
}
