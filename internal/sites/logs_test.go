package sites

import (
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func TestRenderLogrotate(t *testing.T) {
	site := &store.Site{Name: "demo", LogRotate: LogRotateHourly, LogKeep: 4, LogMaxMB: 50}
	cfg, err := RenderLogrotate(site)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/var/log/base200/sites/demo/access.log",
		"/var/log/base200/sites/demo/error.log",
		"    hourly\n",
		"    maxsize 50M\n",
		"    rotate 4\n",
		"copytruncate",
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("logrotate fragment missing %q:\n%s", want, cfg)
		}
	}
	if strings.Contains(cfg, "/var/log/nginx/") {
		t.Errorf("logs must stay out of the distro-rotated directory:\n%s", cfg)
	}

	// 0 disables the size ceiling: no maxsize directive, rotation by time only.
	site.LogMaxMB = 0
	cfg, err = RenderLogrotate(site)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(cfg, "maxsize") {
		t.Errorf("maxsize must be omitted when the ceiling is disabled:\n%s", cfg)
	}

	// An invalid policy never reaches logrotate.
	site.LogRotate = "minutely"
	if _, err := RenderLogrotate(site); err == nil {
		t.Fatal("invalid frequency must be rejected")
	}
}

func TestValidateLogPolicy(t *testing.T) {
	if err := ValidateLogPolicy(LogRotateDaily, 5, 100); err != nil {
		t.Fatalf("defaults rejected: %v", err)
	}
	if err := ValidateLogPolicy(LogRotateWeekly, 0, 0); err != nil {
		t.Fatalf("zero keep/ceiling rejected: %v", err)
	}
	cases := []struct {
		rotate string
		keep   int
		maxMB  int
	}{
		{"", 5, 100},
		{"yearly", 5, 100},
		{LogRotateDaily, -1, 100},
		{LogRotateDaily, LogKeepMax + 1, 100},
		{LogRotateDaily, 5, -1},
		{LogRotateDaily, 5, LogMaxMBMax + 1},
	}
	for _, c := range cases {
		if err := ValidateLogPolicy(c.rotate, c.keep, c.maxMB); err == nil {
			t.Errorf("policy %+v must be rejected", c)
		}
	}
}
