package store

import (
	"context"
	"testing"
)

func TestSchemaV4(t *testing.T) {
	st := openTest(t)
	var version int
	if err := st.DB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("user_version = %d, want %d", version, schemaVersion)
	}
	var col string
	err := st.DB.QueryRow(`SELECT name FROM pragma_table_info('sites') WHERE name = 'php_settings'`).Scan(&col)
	if err != nil || col != "php_settings" {
		t.Fatalf("sites.php_settings missing: %v", err)
	}
}

func TestPHPRegistryAndModules(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	base := PHPVersion{Version: "8.3", Status: "active", EOLDate: "2027-12-31",
		SecurityDate: "2026-12-31", MetadataSource: "builtin"}
	if err := st.EnsurePHPVersion(ctx, base); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsurePHPVersion(ctx, base); err != nil {
		t.Fatal("seed must be idempotent:", err)
	}
	if err := st.SetPHPInstalled(ctx, "8.3", true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPHPDefault(ctx, "8.3"); err != nil {
		t.Fatal(err)
	}
	v, err := st.GetPHPVersion(ctx, "8.3")
	if err != nil || !v.Installed || !v.Enabled || !v.IsDefault {
		t.Fatalf("version = %+v err=%v", v, err)
	}
	if err := st.SetPHPMetadata(ctx, "8.3", "eol", "2020-01-01", "", "endoflife.date"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPHPMetadata(ctx, "8.3", "active", "", "", "manual"); err != nil {
		t.Fatal(err)
	}
	v, _ = st.GetPHPVersion(ctx, "8.3")
	if v.Status != "active" || v.MetadataSource != "manual" {
		t.Fatalf("manual override: %+v", v)
	}
	if err := st.SetPHPMetadata(ctx, "8.3", "active", "2027-12-31", "", "manual"); err != nil {
		t.Fatal(err)
	}
	v, _ = st.GetPHPVersion(ctx, "8.3")
	if v.Status != "active" || v.MetadataSource != "manual" {
		t.Fatalf("manual metadata: %+v", v)
	}
	if err := st.SetPHPMetadata(ctx, "8.3", "eol", "", "", "endoflife.date"); err != nil {
		t.Fatal(err)
	}
	v, _ = st.GetPHPVersion(ctx, "8.3")
	if v.Status != "active" {
		t.Fatal("manual override was overwritten by refresh")
	}
	if err := st.SetPHPEnabled(ctx, "8.3", false); err != nil {
		t.Fatal(err)
	}
	v, _ = st.GetPHPVersion(ctx, "8.3")
	if v.Enabled || !v.IsDefault {
		t.Fatalf("toggle = %+v", v)
	}

	if err := st.UpsertPHPModule(ctx, "8.3", "redis", true, false); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPHPModuleEnabled(ctx, "8.3", "redis", true); err != nil {
		t.Fatal(err)
	}
	m, err := st.GetPHPModule(ctx, "8.3", "redis")
	if err != nil || !m.Installed || !m.Enabled {
		t.Fatalf("module = %+v err=%v", m, err)
	}
	if list, _ := st.ListPHPModules(ctx, "8.3"); len(list) != 1 {
		t.Fatalf("modules = %+v", list)
	}
	if err := st.DeletePHPModule(ctx, "8.3", "redis"); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListPHPModules(ctx, "8.3"); len(list) != 0 {
		t.Fatalf("modules after delete = %+v", list)
	}
}
