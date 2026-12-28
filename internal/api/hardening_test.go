package api

import (
	"testing"
	"time"
)

func TestRateLimiterDropsExpiredKeys(t *testing.T) {
	l := newRateLimiter(2, time.Minute)
	stale := time.Now().Add(-2 * time.Hour)
	l.hits["stale-client"] = []time.Time{stale, stale}
	if !l.allow("fresh-client") {
		t.Fatal("first request from a fresh client must be allowed")
	}
	if _, ok := l.hits["stale-client"]; ok {
		t.Fatal("expired rate-limiter key was not removed")
	}
	if len(l.hits["fresh-client"]) != 1 {
		t.Fatalf("fresh client hits = %+v", l.hits["fresh-client"])
	}
}

func TestValidCronSchedule(t *testing.T) {
	for _, schedule := range []string{
		"*/5 * * * *", "0 3 * * 1-5", "0,15,30,45 * * * *", "10 2 1,15 * 0",
	} {
		if !validCronSchedule(schedule) {
			t.Errorf("schedule %q must be valid", schedule)
		}
	}
	for _, schedule := range []string{
		"", "* * * *", "* * * * * *", "0 3 * * MON", "0 3 * * *;rm",
	} {
		if validCronSchedule(schedule) {
			t.Errorf("schedule %q must be rejected", schedule)
		}
	}
}

func TestEscapeCronPercent(t *testing.T) {
	in := `echo 100% && echo \%done`
	want := `echo 100\% && echo \%done`
	if got := escapeCronPercent(in); got != want {
		t.Fatalf("escapeCronPercent(%q) = %q, want %q", in, got, want)
	}
}
