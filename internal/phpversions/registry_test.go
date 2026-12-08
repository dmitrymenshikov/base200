package phpversions

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func testStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRegistry(t *testing.T) {
	all := All()
	if len(all) != 9 {
		t.Fatalf("registry has %d versions", len(all))
	}
	if all[0].Version != "7.2" || all[0].Status != "eol" {
		t.Fatalf("7.2 must be EOL: %+v", all[0])
	}
	if all[len(all)-1].Version != "8.5" {
		t.Fatalf("last version = %s", all[len(all)-1].Version)
	}
	def, ok := Get(DefaultVersion)
	if !ok || def.Status != "active" || len(def.Packages) == 0 {
		t.Fatalf("default version: %+v %v", def, ok)
	}
	if !IsEOL("eol") || IsEOL("active") {
		t.Fatal("IsEOL is wrong")
	}
	if _, ok := Get("9.9"); ok {
		t.Fatal("unknown version must be rejected")
	}
}

func TestSeed(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	original := fpmInstalled
	fpmInstalled = func(v string) bool { return v == "8.4" }
	defer func() { fpmInstalled = original }()
	if _, err := Seed(ctx, st, "8.4"); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListPHPVersions(ctx)
	if err != nil || len(list) != 9 {
		t.Fatalf("versions = %d err=%v", len(list), err)
	}
	installed, defaults := 0, 0
	for _, v := range list {
		if v.Installed {
			installed++
		}
		if v.IsDefault {
			defaults++
		}
	}
	if installed != 1 || defaults != 1 {
		t.Fatalf("installed=%d defaults=%d", installed, defaults)
	}
	v, _ := st.GetPHPVersion(ctx, "8.4")
	if !v.Installed || !v.Enabled || !v.IsDefault {
		t.Fatalf("default version = %+v", v)
	}
	v72, _ := st.GetPHPVersion(ctx, "7.2")
	if v72.Installed || v72.Status != "eol" {
		t.Fatalf("7.2 = %+v", v72)
	}
	modules, _ := st.ListPHPModules(ctx, "8.4")
	if len(modules) != len(KnownModules) {
		t.Fatalf("modules = %d", len(modules))
	}
	// Idempotent; installed flags are re-synced with the filesystem.
	if err := st.SetPHPInstalled(ctx, "8.3", true); err != nil {
		t.Fatal(err)
	}
	if _, err := Seed(ctx, st, "8.4"); err != nil {
		t.Fatal(err)
	}
	v, _ = st.GetPHPVersion(ctx, "8.3")
	if v.Installed {
		t.Fatal("stale installed flag was not re-synced")
	}
}

func TestParseCycles(t *testing.T) {
	now := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)
	data := []byte(`[
		{"cycle":"7.2","eol":"2020-11-30","support":"2020-11-30"},
		{"cycle":"8.2","eol":"2026-12-31","support":"2026-12-31"},
		{"cycle":"8.5","eol":false,"support":"2028-11-30"},
		{"cycle":"9.9","eol":false,"support":false}
	]`)
	got, err := parseCycles(data, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("parsed %d versions: %+v", len(got), got)
	}
	if got["7.2"].Status != "eol" {
		t.Fatalf("7.2 status = %s", got["7.2"].Status)
	}
	if got["8.2"].Status != "active" {
		t.Fatalf("8.2 status = %s", got["8.2"].Status)
	}
	if got["8.5"].Status != "active" || got["8.5"].EOLDate != "" {
		t.Fatalf("8.5 = %+v", got["8.5"])
	}
	if _, ok := got["9.9"]; ok {
		t.Fatal("unknown cycle must be ignored")
	}
}
