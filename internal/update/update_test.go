package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestCompareSemver(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"0.3.0", "0.3.0", 0},
		{"0.3.0", "0.4.0", -1},
		{"0.10.0", "0.9.9", 1},
		{"1.0.0-rc.1", "1.0.0", -1},
		{"1.0.0-rc.1", "1.0.0-rc.2", -1},
	}
	for _, tc := range cases {
		got, err := CompareSemver(tc.a, tc.b)
		if err != nil {
			t.Fatalf("compare %s %s: %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("compare(%s, %s) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestChangelogSection(t *testing.T) {
	text := "# Changelog\n\n## [0.4.0] — 2026-12-28\n\n### Добавлено\n\n- Новая функция\n\n## [0.3.0] — 2026-12-28\n\n- Старое\n"
	got := changelogSection(text, "0.4.0")
	if !strings.Contains(got, "Новая функция") || strings.Contains(got, "Старое") {
		t.Fatalf("section = %q", got)
	}
	if got := changelogSection(text, "9.9.9"); got != "" {
		t.Fatalf("missing section = %q", got)
	}
}

func TestChangelogRangeIncludesSkippedVersions(t *testing.T) {
	text := "# Changelog\n\n## [0.4.3] — 2026-12-29\n\n- Третья\n\n## [0.4.2] — 2026-12-28\n\n- Вторая\n\n## [0.4.1] — 2026-12-28\n\n- Первая\n\n## [0.4.0] — 2026-12-28\n\n- Старая\n"
	got := changelogRange(text, "0.4.0", "0.4.3")
	for _, want := range []string{"### Версия 0.4.3", "Третья", "### Версия 0.4.2", "Вторая", "### Версия 0.4.1", "Первая"} {
		if !strings.Contains(got, want) {
			t.Fatalf("range missing %q: %q", want, got)
		}
	}
	if strings.Contains(got, "Старая") || strings.Contains(got, "Версия 0.4.0") {
		t.Fatalf("installed release must not be included: %q", got)
	}
	if strings.Index(got, "Версия 0.4.3") > strings.Index(got, "Версия 0.4.2") {
		t.Fatalf("newest release must come first: %q", got)
	}
}

func TestServiceCheckNotesCachingAndRestart(t *testing.T) {
	var versionHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/VERSION":
			versionHits.Add(1)
			_, _ = w.Write([]byte("0.4.0\n"))
		case "/repo/v0.4.0/CHANGELOG.md":
			_, _ = w.Write([]byte("# Changelog\n\n## [0.4.0] — 2026-12-28\n\n### Добавлено\n\n- Новая функция\n\n## [0.3.0] — 2026-12-28\n\n- Старое\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	st := newTestStore(t)
	svc := NewService(Options{
		Store:        st,
		Version:      "0.3.0",
		Mirror:       func() string { return srv.URL },
		NotesBaseURL: srv.URL + "/repo",
	})
	ctx := context.Background()

	state, err := svc.Check(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if state.Available != "0.4.0" || !state.Newer || state.CheckedAt == nil {
		t.Fatalf("state = %+v", state)
	}
	if !strings.Contains(state.Notes, "Новая функция") || state.NotesURL == "" {
		t.Fatalf("notes = %q url=%q err=%q", state.Notes, state.NotesURL, state.NotesError)
	}

	// Automatic checks must not hit the mirror more than once per day.
	if _, err := svc.Check(ctx, false); err != nil {
		t.Fatal(err)
	}
	if versionHits.Load() != 1 {
		t.Fatalf("version hits = %d, want 1", versionHits.Load())
	}
	// Manual check bypasses the daily cache.
	if _, err := svc.Check(ctx, true); err != nil {
		t.Fatal(err)
	}
	if versionHits.Load() != 2 {
		t.Fatalf("version hits after force = %d, want 2", versionHits.Load())
	}

	// A daemon restarted into the new version reconciles the state.
	restarted := NewService(Options{Store: st, Version: "0.4.0", Mirror: func() string { return srv.URL }})
	got, err := restarted.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.Installed != "0.4.0" || got.Newer {
		t.Fatalf("restarted state = %+v", got)
	}
}

func TestServiceCheckFailurePersists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer srv.Close()

	st := newTestStore(t)
	svc := NewService(Options{Store: st, Version: "0.3.0", Mirror: func() string { return srv.URL }})
	state, err := svc.Check(context.Background(), false)
	if err == nil {
		t.Fatal("expected check error")
	}
	if state.CheckedAt == nil || state.Error == "" {
		t.Fatalf("state = %+v", state)
	}
	reloaded, err := NewService(Options{Store: st, Version: "0.3.0", Mirror: func() string { return srv.URL }}).State(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Error == "" || reloaded.CheckedAt == nil {
		t.Fatalf("reloaded = %+v", reloaded)
	}
}

func TestAutoUpdateStartsOncePerVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/VERSION" {
			_, _ = w.Write([]byte("0.4.0\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	st := newTestStore(t)
	var starts atomic.Int32
	svc := NewService(Options{
		Store:        st,
		Version:      "0.3.0",
		Mirror:       func() string { return srv.URL },
		Auto:         func() bool { return true },
		Start:        func(context.Context) error { starts.Add(1); return nil },
		NotesBaseURL: srv.URL + "/missing",
	})
	ctx := context.Background()
	svc.step(ctx)
	svc.step(ctx)
	if starts.Load() != 1 {
		t.Fatalf("starts = %d, want 1", starts.Load())
	}
	state, err := svc.State(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if state.AutoAttemptVersion != "0.4.0" || state.AutoAttemptAt == nil {
		t.Fatalf("state = %+v", state)
	}
}

func TestLocalMirrorCheck(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("0.5.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := newTestStore(t)
	svc := NewService(Options{
		Store:        st,
		Version:      "0.3.0",
		Mirror:       func() string { return dir },
		NotesBaseURL: "http://127.0.0.1:1",
	})
	state, err := svc.Check(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !state.Newer || state.Available != "0.5.0" {
		t.Fatalf("state = %+v", state)
	}
	if state.NotesError == "" {
		t.Fatalf("expected notes error for unreachable repo, got %+v", state)
	}
}
