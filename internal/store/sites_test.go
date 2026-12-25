package store

import (
	"context"
	"testing"
)

func TestSchemaV3(t *testing.T) {
	st := openTest(t)
	var version int
	if err := st.DB.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != schemaVersion {
		t.Fatalf("user_version = %d, want %d", version, schemaVersion)
	}
	for _, table := range []string{"presets", "sites"} {
		var name string
		err := st.DB.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		if err != nil || name != table {
			t.Fatalf("table %s missing: %v", table, err)
		}
	}
}

func TestPresetAndSiteCRUD(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	p, err := st.CreatePreset(ctx, "symfony7", "Symfony 7", "desc", "php", "7.x", "server {}", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !p.IsSystem || p.Key != "symfony7" {
		t.Fatalf("preset = %+v", p)
	}
	if _, err := st.CreatePreset(ctx, "symfony7", "", "", "", "", "", "", false, 0); err == nil {
		t.Fatal("duplicate preset key must fail")
	}
	got, err := st.GetPresetByKey(ctx, "symfony7")
	if err != nil || got.ID != p.ID {
		t.Fatalf("get preset: %+v %v", got, err)
	}
	if err := st.UpdatePreset(ctx, p.ID, "Symfony 7 edited", "d2", "php", "7.1", "server { x; }", true); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetPresetByID(ctx, p.ID)
	if got.Name != "Symfony 7 edited" || !got.UpdateAvailable {
		t.Fatalf("updated preset = %+v", got)
	}
	if err := st.SetPresetUpdateAvailable(ctx, p.Key, false); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetPresetByID(ctx, p.ID)
	if got.UpdateAvailable {
		t.Fatal("update flag not cleared")
	}

	site, err := st.CreateSite(ctx, "demo", "demo.example.com", []string{"www.demo.example.com"},
		"/var/www/demo", "symfony7", "8.4", "index.php", "location /a { }",
		map[string]string{"memory_limit": "256M"})
	if err != nil {
		t.Fatal(err)
	}
	if !site.IsActive || len(site.Aliases) != 1 || site.Aliases[0] != "www.demo.example.com" {
		t.Fatalf("site = %+v", site)
	}
	if n, _ := st.CountSitesUsingPreset(ctx, "symfony7"); n != 1 {
		t.Fatalf("usage = %d", n)
	}
	if err := st.SetSiteConfig(ctx, site.ID, "/etc/nginx/conf.d/base200-1.conf", "server {}"); err != nil {
		t.Fatal(err)
	}
	site, _ = st.GetSiteByID(ctx, site.ID)
	if site.ConfigSnapshot != "server {}" {
		t.Fatalf("snapshot = %q", site.ConfigSnapshot)
	}
	site.Domain = "new.example.com"
	site.Aliases = nil
	if err := st.UpdateSite(ctx, site); err != nil {
		t.Fatal(err)
	}
	site, _ = st.GetSiteByID(ctx, site.ID)
	if site.Domain != "new.example.com" || len(site.Aliases) != 0 {
		t.Fatalf("updated site = %+v", site)
	}
	if err := st.DeleteSite(ctx, site.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSiteByID(ctx, site.ID); err != ErrNotFound {
		t.Fatalf("deleted site error = %v", err)
	}
	if err := st.DeletePreset(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListPresets(ctx); len(list) != 0 {
		t.Fatalf("presets = %+v", list)
	}
}
