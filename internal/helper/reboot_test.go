package helper

import (
	"reflect"
	"testing"
)

func TestRebootUnitsAreAllowlistedAndDeduplicated(t *testing.T) {
	units, err := rebootUnits("php8.4-fpm, redis-server, base200d, cron")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"base200helper", "base200d", "nginx", "ssh", "fail2ban", "cron",
		"php8.4-fpm", "redis-server",
	}
	if !reflect.DeepEqual(units, want) {
		t.Fatalf("boot units = %v, want %v", units, want)
	}
}

func TestRebootUnitsRejectUnknownUnits(t *testing.T) {
	for _, extra := range []string{"../../evil", "rm -rf /", "nginx; reboot", "php9.9-fpmx"} {
		if _, err := rebootUnits(extra); err == nil {
			t.Errorf("unit %q was accepted", extra)
		}
	}
}
