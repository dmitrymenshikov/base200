package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefault(t *testing.T) {
	c := Default()
	if c.UpdatesMirror != "https://release.base200.ru" {
		t.Fatalf("mirror = %q", c.UpdatesMirror)
	}
	if c.PHPDefault != "8.4" {
		t.Fatalf("php default = %q", c.PHPDefault)
	}
	if !c.UpdatesAuto {
		t.Fatal("automatic updates must be enabled by default")
	}
	if c.HelperSocket != "/run/base200/helper.sock" {
		t.Fatalf("helper socket = %q", c.HelperSocket)
	}
}

func TestSetGet(t *testing.T) {
	c := Default()
	if err := c.Set("panel.domain", "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	got, err := c.Get("panel.domain")
	if err != nil || got != "panel.example.com" {
		t.Fatalf("got %q, err %v", got, err)
	}
	if err := c.Set("unknown.key", "x"); err == nil {
		t.Fatal("unknown key must fail")
	}
}

func TestMarshal(t *testing.T) {
	c := Default()
	c.PanelDomain = "panel.example.com"
	data, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Marshal produced invalid TOML: %v", err)
	}
	if got.PanelDomain != "panel.example.com" {
		t.Fatalf("panel domain = %q", got.PanelDomain)
	}
}

func TestMarshalLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	want := Default()
	want.PanelDomain = "panel.example.com"
	want.UpdatesMirror = "/tmp/mirror"
	data, err := Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.PanelDomain != want.PanelDomain || got.UpdatesMirror != want.UpdatesMirror {
		t.Fatalf("roundtrip mismatch: %+v", got)
	}
}

func TestRemoteAPISettings(t *testing.T) {
	c := Default()
	cases := map[string]string{
		"api.remote":           "true",
		"api.bind":             "127.0.0.1",
		"api.port":             "9443",
		"api.allowlist":        "127.0.0.1,10.0.0.0/8",
		"api.cors_origins":     "https://panel.example.com",
		"auth.token_ttl_hours": "48",
	}
	for k, v := range cases {
		if err := c.Set(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
		got, err := c.Get(k)
		if err != nil || got != v {
			t.Fatalf("get %s = %q, %v", k, got, err)
		}
	}
	if !c.APIRemote || c.APIPort != 9443 || len(c.APIAllowlist) != 2 || c.AuthTokenTTL != 48 {
		t.Fatalf("unexpected config: %+v", c)
	}
	if err := c.Set("api.port", "70000"); err == nil {
		t.Fatal("invalid port must fail")
	}
	if err := c.Set("api.remote", "yes"); err == nil {
		t.Fatal("invalid bool must fail")
	}
	data, err := Marshal(c)
	if err != nil || len(data) == 0 {
		t.Fatalf("marshal: %v", err)
	}
}

func TestMonitoringSettings(t *testing.T) {
	c := Default()
	if c.MetricsInterval != 1 || c.MetricsHistoryMinutes != 60 || c.MetricsAlertCPU != 90 || c.MetricsAlertMemory != 90 {
		t.Fatalf("bad defaults: %+v", c)
	}
	cases := map[string]string{
		"metrics.interval":        "5",
		"metrics.history_minutes": "120",
		"metrics.alert_cpu":       "85.5",
		"metrics.alert_memory":    "92",
	}
	for k, v := range cases {
		if err := c.Set(k, v); err != nil {
			t.Fatalf("set %s: %v", k, err)
		}
		got, err := c.Get(k)
		if err != nil || got != v {
			t.Fatalf("get %s = %q, %v", k, got, err)
		}
	}
	if c.MetricsInterval != 5 || c.MetricsHistoryMinutes != 120 || c.MetricsAlertCPU != 85.5 || c.MetricsAlertMemory != 92 {
		t.Fatalf("unexpected config: %+v", c)
	}
	for _, bad := range []struct{ key, value string }{
		{"metrics.interval", "0"},
		{"metrics.history_minutes", "2000"},
		{"metrics.alert_cpu", "101"},
		{"metrics.alert_memory", "abc"},
	} {
		if err := c.Set(bad.key, bad.value); err == nil {
			t.Fatalf("%s=%s must fail", bad.key, bad.value)
		}
	}
}
