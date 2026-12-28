package backups

import (
	"testing"
	"time"
)

func TestDue(t *testing.T) {
	now := time.Date(2026, 11, 23, 3, 0, 0, 0, time.UTC)
	if !Due("0 3 * * *", now) {
		t.Fatal("daily 03:00 must be due")
	}
	if Due("0 4 * * *", now) {
		t.Fatal("04:00 must not be due")
	}
	if !Due("*/5 * * * *", time.Date(2026, 11, 23, 3, 15, 0, 0, time.UTC)) {
		t.Fatal("*/5 must match minute 15")
	}
	if Due("bad schedule", now) {
		t.Fatal("invalid schedule must not be due")
	}
}
