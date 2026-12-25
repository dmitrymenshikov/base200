package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestRebootAPIEnablesBootUnits(t *testing.T) {
	e := newTestEnv(t, ModeLocal)
	e.helper.enabledUnits = []string{"php8.4-fpm", "redis-server"}
	e.helper.bootWarnings = []string{"fail2ban: masked"}

	code, body := e.request(t, http.MethodPost, "/api/v1/system/reboot", "", map[string]any{})
	if code != http.StatusOK {
		t.Fatalf("reboot = %d: %s", code, body)
	}
	var resp struct {
		Status   string   `json:"status"`
		Units    []string `json:"units"`
		Enabled  []string `json:"enabled"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "rebooting" || len(resp.Enabled) != 2 || len(resp.Warnings) != 1 {
		t.Fatalf("unexpected reboot response: %+v", resp)
	}
	// Base200 itself, nginx, the PHP pool and ssh must always be in the list.
	seen := make(map[string]bool, len(resp.Units))
	for _, unit := range resp.Units {
		seen[unit] = true
	}
	for _, required := range []string{"base200d", "base200helper", "nginx", "ssh", "php8.4-fpm"} {
		if !seen[required] {
			t.Fatalf("%s is missing from boot units: %v", required, resp.Units)
		}
	}
	if len(e.helper.rebootUnits) == 0 {
		t.Fatal("helper did not receive the reboot call")
	}
	events, err := e.store.ListAudit(context.Background(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	var audited bool
	for _, event := range events {
		if event.Action == "system.reboot" {
			audited = true
		}
	}
	if !audited {
		t.Fatal("reboot was not written to the audit log")
	}
}

func TestBootCheckReportsFailedModules(t *testing.T) {
	e := newTestEnv(t, ModeLocal)
	e.helper.unitStates = map[string]string{"nginx": "inactive"}
	// The fake helper maps unknown units to active/enabled.

	code, body := e.request(t, http.MethodGet, "/api/v1/system/boot-check", "", nil)
	if code != http.StatusOK {
		t.Fatalf("boot-check = %d: %s", code, body)
	}
	var resp struct {
		OK    bool `json:"ok"`
		Units []struct {
			Unit   string `json:"unit"`
			Active string `json:"active"`
			OK     bool   `json:"ok"`
		} `json:"units"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK {
		t.Fatal("boot-check must report a down nginx unit")
	}
	var found bool
	for _, unit := range resp.Units {
		if unit.Unit == "nginx" {
			found = true
			if unit.OK || unit.Active != "inactive" {
				t.Fatalf("nginx check = %+v", unit)
			}
		}
	}
	if !found {
		t.Fatal("nginx missing from boot-check response")
	}
}

func TestRebootRequiresAdmin(t *testing.T) {
	e := newTestEnv(t, ModeRemote)
	code, _ := e.request(t, http.MethodPost, "/api/v1/system/reboot", "", map[string]any{})
	if code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated reboot = %d, want 401", code)
	}
}
