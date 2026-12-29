package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestNewSiteIsActiveByDefaultAndHonoursExplicitFalse(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	owner := env.clientOwner(t)

	code, data := env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "active-by-default", "domain": "active.example.com", "preset_key": "symfony7",
		"owner_ids": owner,
	})
	if code != http.StatusCreated {
		t.Fatalf("create site = %d %s", code, data)
	}
	var created struct {
		IsActive bool `json:"is_active"`
	}
	if err := json.Unmarshal(data, &created); err != nil || !created.IsActive {
		t.Fatalf("new site must be active: %s (%v)", data, err)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "inactive-on-create", "domain": "inactive.example.com", "preset_key": "symfony7",
		"owner_ids": owner, "is_active": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("create inactive site = %d %s", code, data)
	}
	var inactive struct {
		IsActive bool `json:"is_active"`
	}
	if err := json.Unmarshal(data, &inactive); err != nil || inactive.IsActive {
		t.Fatalf("explicit is_active=false must be stored: %s (%v)", data, err)
	}
}
