package api

import "testing"

func TestServiceUptime(t *testing.T) {
	out := "● mysql.service - MySQL\n   Loaded: loaded (/usr/lib/systemd/system/mysql.service; enabled; preset: enabled)\n   Active: active (running) since Wed 2026-11-25 10:32:31 +05; 4h 5min ago\n"
	got := serviceUptime(out)
	if got != "4 ч 5 мин" {
		t.Fatalf("serviceUptime = %q, want %q", got, "4 ч 5 мин")
	}
	if got := serviceUptime("no status"); got != "" {
		t.Fatalf("serviceUptime = %q, want empty", got)
	}
}
