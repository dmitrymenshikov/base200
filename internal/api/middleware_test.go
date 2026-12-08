package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// A bearer token on the local socket must establish the caller's real role.
// Calls without a token stay administrative so CLI and install.sh keep working.
func TestLocalSocketHonoursBearerToken(t *testing.T) {
	e := newTestEnv(t, ModeLocal)
	ctx := context.Background()

	code, body := e.request(t, http.MethodPost, "/api/v1/users", "", map[string]any{
		"username": "bob", "email": "bob@example.com", "password": "bob-password", "role": "user",
	})
	if code != http.StatusCreated {
		t.Fatalf("create bob = %d: %s", code, body)
	}
	var user store.User
	if err := json.Unmarshal(body, &user); err != nil {
		t.Fatal(err)
	}

	mine, err := e.store.CreateSite(ctx, "mine", "mine.example.com", nil, "/var/www/mine", "static", "8.4", "index.html", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetSiteOwners(ctx, mine.ID, []int64{user.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.CreateSite(ctx, "other", "other.example.com", nil, "/var/www/other", "static", "8.4", "index.html", "", nil); err != nil {
		t.Fatal(err)
	}

	bobToken := e.login(t, "bob", "bob-password")

	code, body = e.request(t, http.MethodGet, "/api/v1/sites", bobToken, nil)
	if code != http.StatusOK {
		t.Fatalf("bob sites = %d: %s", code, body)
	}
	var sites []map[string]any
	if err := json.Unmarshal(body, &sites); err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 || sites[0]["name"] != "mine" {
		t.Fatalf("bob sees the wrong sites: %s", body)
	}

	// Admin-only sections must be forbidden for a client even on the local API.
	for _, path := range []string{"/api/v1/jobs", "/api/v1/audit", "/api/v1/system/config"} {
		if code, _ = e.request(t, http.MethodGet, path, bobToken, nil); code != http.StatusForbidden {
			t.Errorf("bob GET %s = %d, want 403", path, code)
		}
	}

	// A bad token must not silently fall back to the synthetic local admin.
	if code, _ = e.request(t, http.MethodGet, "/api/v1/sites", "invalid-token", nil); code != http.StatusUnauthorized {
		t.Errorf("invalid local token = %d, want 401", code)
	}

	// CLI-style calls without a token keep full administrative access.
	code, body = e.request(t, http.MethodGet, "/api/v1/sites", "", nil)
	if code != http.StatusOK || !json.Valid(body) {
		t.Fatalf("admin local sites = %d: %s", code, body)
	}
	var all []map[string]any
	if err := json.Unmarshal(body, &all); err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("local admin should see both sites, got %d", len(all))
	}
}
