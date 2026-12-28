package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/update"
)

func TestUpdateEndpoints(t *testing.T) {
	env := newTestEnv(t, ModeRemote)

	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/VERSION":
			_, _ = w.Write([]byte("9.9.9\n"))
		case "/repo/v9.9.9/CHANGELOG.md":
			_, _ = w.Write([]byte("## [9.9.9] — 2026-12-28\n\n### Добавлено\n\n- Тестовая функция\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirror.Close()

	env.server.mu.Lock()
	env.server.cfg.UpdatesMirror = mirror.URL
	env.server.mu.Unlock()
	svc := update.NewService(update.Options{
		Store:        env.store,
		Version:      "0.3.0",
		Mirror:       func() string { return env.server.Config().UpdatesMirror },
		NotesBaseURL: mirror.URL + "/repo",
	})
	env.server.SetUpdateService(svc)

	admin := env.login(t, "admin", "admin-password")
	if _, err := env.store.CreateUser(context.Background(), "bob", "", mustHash(t, "bob-password-123"), "user"); err != nil {
		t.Fatal(err)
	}
	bob := env.login(t, "bob", "bob-password-123")

	if code, _ := env.request(t, http.MethodGet, "/api/v1/system/update", bob, nil); code != http.StatusForbidden {
		t.Fatalf("bob update overview = %d", code)
	}
	if code, _ := env.request(t, http.MethodPost, "/api/v1/system/update/check", bob, nil); code != http.StatusForbidden {
		t.Fatalf("bob update check = %d", code)
	}
	if code, _ := env.request(t, http.MethodPost, "/api/v1/system/update", bob, nil); code != http.StatusForbidden {
		t.Fatalf("bob update start = %d", code)
	}

	code, data := env.request(t, http.MethodPost, "/api/v1/system/update/check", admin, nil)
	if code != http.StatusOK {
		t.Fatalf("check = %d %s", code, data)
	}
	var state update.State
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if !state.Newer || state.Available != "9.9.9" || !strings.Contains(state.Notes, "Тестовая функция") {
		t.Fatalf("state = %+v", state)
	}

	code, data = env.request(t, http.MethodGet, "/api/v1/system/update", admin, nil)
	if code != http.StatusOK {
		t.Fatalf("overview = %d %s", code, data)
	}
	var overview map[string]any
	if err := json.Unmarshal(data, &overview); err != nil {
		t.Fatal(err)
	}
	check, _ := overview["check"].(map[string]any)
	if overview["installed"] == "" || check["available"] != "9.9.9" {
		t.Fatalf("overview = %s", data)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/system/update", admin, nil)
	if code != http.StatusAccepted {
		t.Fatalf("start = %d %s", code, data)
	}
	audit, err := env.store.ListAudit(context.Background(), 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range audit {
		if event.Action == "system.update" {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit missing system.update: %+v", audit)
	}
}
