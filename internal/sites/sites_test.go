package sites

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/paths"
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

func TestValidation(t *testing.T) {
	for _, name := range []string{"site", "my-site-01", "a1"} {
		if err := ValidateName(name); err != nil {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for _, name := range []string{"", "UPPER", "-bad", "bad-", "a--b", strings.Repeat("a", 40)} {
		if err := ValidateName(name); err == nil {
			t.Errorf("name %q must fail", name)
		}
	}
	for _, domain := range []string{"example.com", "www.example.com", "a.io"} {
		if err := ValidateDomain(domain); err != nil {
			t.Errorf("domain %q: %v", domain, err)
		}
	}
	for _, domain := range []string{"", "*.example.com", "example.com/path", "bad..com", "-bad.com"} {
		if err := ValidateDomain(domain); err == nil {
			t.Errorf("domain %q must fail", domain)
		}
	}
	for _, key := range []string{"symfony7", "my-preset"} {
		if err := ValidatePresetKey(key); err != nil {
			t.Errorf("key %q: %v", key, err)
		}
	}
	for _, key := range []string{"", "Bad", "a", "has space"} {
		if err := ValidatePresetKey(key); err == nil {
			t.Errorf("key %q must fail", key)
		}
	}
	if err := ValidateIndexFile("../etc/passwd"); err == nil {
		t.Fatal("traversal index must fail")
	}
	if err := ValidateIndexFile("public/index.php"); err != nil {
		t.Fatal(err)
	}
}

func TestRender(t *testing.T) {
	var tpl string
	for _, def := range SystemPresets() {
		if def.Key == "symfony7" {
			tpl = def.Template
			break
		}
	}
	if tpl == "" {
		t.Fatal("symfony7 preset missing")
	}
	s := &store.Site{
		Name: "demo", Domain: "demo.example.com",
		Aliases: []string{"www.demo.example.com"}, Root: "/var/www/demo",
		CustomIndex: "app.php", Directives: "    location /custom { return 200; }",
	}
	config, err := Render(tpl, s, SiteFPMSocket(s), false, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"demo.example.com www.demo.example.com",
		"root /var/www/demo/public;",
		"index app.php index.html;",
		"try_files $uri $uri/ /app.php?$query_string;",
		"fastcgi_pass unix:/run/php/base200-demo.sock;",
		"return 200;",
		"access_log /var/log/base200/sites/demo/access.log;",
		"error_log /var/log/base200/sites/demo/error.log;",
	} {
		if !strings.Contains(config, want) {
			t.Errorf("config missing %q\n%s", want, config)
		}
	}
	if got := strings.Count(config, "access_log "); got != 1 {
		t.Errorf("access_log appears %d times, want 1:\n%s", got, config)
	}
	if !strings.HasPrefix(config, "# Managed by Base200") {
		t.Fatal("missing management header")
	}
}

func TestRenderFrontControllerFallbacks(t *testing.T) {
	findPreset := func(key string) string {
		for _, def := range SystemPresets() {
			if def.Key == key {
				return def.Template
			}
		}
		t.Fatalf("preset %q missing", key)
		return ""
	}
	cases := []struct {
		key         string
		customIndex string
		want        string
	}{
		{"symfony7", "", "try_files $uri $uri/ /index.php?$query_string;"},
		{"drupal10", "start.php", "try_files $uri $uri/ /start.php?$query_string;"},
		{"wordpress6", "app.php", "try_files $uri $uri/ /app.php?$args;"},
	}
	for _, tc := range cases {
		s := &store.Site{
			Name: "demo", Domain: "demo.example.com", Root: "/var/www/demo",
			CustomIndex: tc.customIndex,
		}
		config, err := Render(findPreset(tc.key), s, SiteFPMSocket(s), false, "", "", nil)
		if err != nil {
			t.Fatalf("%s render: %v", tc.key, err)
		}
		if !strings.Contains(config, tc.want) {
			t.Errorf("%s (custom_index=%q) missing %q:\n%s", tc.key, tc.customIndex, tc.want, config)
		}
	}
}

// Presets seeded before the {{.Logs}} placeholder are stored in the database
// and never overwritten, so an installed panel must still get per-site logs.
func TestRenderAddsLogsToLegacyPreset(t *testing.T) {
	tpl := "# Managed by Base200. Do not edit by hand.\n\nserver {\n    listen 80;\n    server_name demo.example.com;\n    location ^~ /.well-known/acme-challenge/ { root /var/lib/base200/acme; }\n    root /var/www/demo/public;\n    index index.php;\n}\n"
	s := &store.Site{Name: "demo", Domain: "demo.example.com", Root: "/var/www/demo"}
	config, err := Render(tpl, s, SiteFPMSocket(s), false, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"access_log /var/log/base200/sites/demo/access.log;",
		"error_log /var/log/base200/sites/demo/error.log;",
	} {
		if !strings.Contains(config, want) {
			t.Errorf("config missing %q\n%s", want, config)
		}
	}
	if strings.Count(config, "access_log ") != 1 {
		t.Errorf("access_log duplicated:\n%s", config)
	}
	// The ACME root must not be mistaken for the content root.
	if !strings.Contains(config, "    root /var/www/demo/public;") {
		t.Errorf("content root lost:\n%s", config)
	}
	// Presets seeded before the webroot moved still carry the old path, which
	// the nginx worker cannot traverse; Render has to rewrite it.
	if strings.Contains(config, "/var/lib/base200/acme") {
		t.Errorf("legacy acme webroot survived:\n%s", config)
	}
	if !strings.Contains(config, "root "+paths.AcmeWebroot+";") {
		t.Errorf("challenges not served from %s:\n%s", paths.AcmeWebroot, config)
	}
}

// Only the content-serving server block logs requests: the canonical-host
// redirect blocks must stay silent, or every redirect is logged twice.
func TestRenderLogsOnlyInContentBlock(t *testing.T) {
	var tpl string
	for _, def := range SystemPresets() {
		if def.Key == "symfony7" {
			tpl = def.Template
		}
	}
	s := &store.Site{Name: "demo", Domain: "demo.example.com", Root: "/var/www/demo",
		CanonicalHost: "www.demo.example.com", Aliases: []string{"www.demo.example.com"}}
	config, err := Render(tpl, s, SiteFPMSocket(s), false, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(config, "access_log "); got != 1 {
		t.Errorf("access_log appears %d times, want 1:\n%s", got, config)
	}
	if strings.Count(config, "server {") < 2 {
		t.Errorf("canonical redirect block missing:\n%s", config)
	}
}

func TestNameFromDomain(t *testing.T) {
	cases := map[string]string{
		"base200.ru":          "base200-ru",
		"b":                   "site-b",
		"-":                   "site",
		"":                    "site",
		"My Site.Example.COM": "my-site-example-com",
	}
	for domain, want := range cases {
		got := NameFromDomain(domain)
		if got != want {
			t.Errorf("NameFromDomain(%q) = %q, want %q", domain, got, want)
		}
		if err := ValidateName(got); err != nil {
			t.Errorf("NameFromDomain(%q) produced invalid name %q: %v", domain, got, err)
		}
	}
}

func TestDefaultPresetServesBothIndexFiles(t *testing.T) {
	var found bool
	for _, def := range SystemPresets() {
		if def.Key != "default" {
			continue
		}
		found = true
		for _, want := range []string{"index.php", "index.html", "fastcgi_pass"} {
			if !strings.Contains(def.Template, want) {
				t.Errorf("default preset missing %q:\n%s", want, def.Template)
			}
		}
	}
	if !found {
		t.Fatal("default preset is missing")
	}
}

func TestSeedAndRestoreDefaults(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	inserted, flagged, err := SeedPresets(ctx, st)
	if err != nil || inserted != len(SystemPresets()) || flagged != 0 {
		t.Fatalf("seed: inserted=%d flagged=%d err=%v", inserted, flagged, err)
	}
	// Second seed must be a no-op.
	inserted, flagged, err = SeedPresets(ctx, st)
	if err != nil || inserted != 0 || flagged != 0 {
		t.Fatalf("reseed: inserted=%d flagged=%d err=%v", inserted, flagged, err)
	}
	p, err := st.GetPresetByKey(ctx, "symfony7")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdatePreset(ctx, p.ID, p.Name, p.Description, p.Category, p.Version, "broken", false); err != nil {
		t.Fatal(err)
	}
	_, flagged, err = SeedPresets(ctx, st)
	if err != nil || flagged != 1 {
		t.Fatalf("flag: %d %v", flagged, err)
	}
	if _, err := st.CreatePreset(ctx, "custom", "Custom", "", "php", "", "server {}", "", false, 0); err != nil {
		t.Fatal(err)
	}
	n, err := RestoreDefaults(ctx, st)
	if err != nil || n != 1 {
		t.Fatalf("restore: %d %v", n, err)
	}
	p, _ = st.GetPresetByKey(ctx, "symfony7")
	if p.Template != SystemPresets()[1].Template || p.UpdateAvailable {
		t.Fatalf("restored preset = %+v", p)
	}
	if list, _ := st.ListPresets(ctx); len(list) != len(SystemPresets())+1 {
		t.Fatalf("custom preset was touched: %+v", list)
	}
	if n, _ := RestoreDefaults(ctx, st); n != 0 {
		t.Fatalf("second restore changed %d presets", n)
	}
}

func TestRenderHTTPSSettings(t *testing.T) {
	var tpl string
	for _, def := range SystemPresets() {
		if def.Key == "symfony7" {
			tpl = def.Template
			break
		}
	}
	s := &store.Site{
		Name: "demo", Domain: "demo.example.com",
		Aliases: []string{"www.demo.example.com"}, Root: "/var/www/demo",
		CanonicalHost: "www.demo.example.com",
		HTTPSEnabled:  true, HTTPSRedirect: true, HTTP2: true,
	}
	redirects := []store.Redirect{{Source: "/old", Target: "/new", Code: 301, Enabled: true}}
	config, err := Render(tpl, s, SiteFPMSocket(s), true,
		"/etc/ssl/cert.pem", "/etc/ssl/key.pem", nil, redirects...)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"listen 443 ssl http2;",
		// A server-level `return` runs before location matching and would
		// swallow /.well-known/acme-challenge/, so the redirect lives in a
		// location of its own.
		"location / { return 301 https://$host$request_uri; }",
		"location / { return 301 http://www.demo.example.com$request_uri; }",
		"location ^~ /.well-known/acme-challenge/",
		"location ^~ /old { return 301 /new; }",
	} {
		if !strings.Contains(config, want) {
			t.Errorf("config missing %q\n%s", want, config)
		}
	}
}

func TestDefaultIndexPHP(t *testing.T) {
	for _, want := range []string{"<?php", "<!doctype html>", "BASE200", "htmlspecialchars"} {
		if !strings.Contains(DefaultIndexPHP, want) {
			t.Errorf("embedded start page missing %q", want)
		}
	}
}

func TestFeatureSnippetSettings(t *testing.T) {
	features := map[string]map[string]string{
		"gzip":        {"enabled": "1", "level": "9", "min_length": "1024"},
		"brotli":      {"enabled": "1", "quality": "11"},
		"error_pages": {"enabled": "1", "not_found": "/errors/404.html", "server_error": "/errors/50x.html"},
	}
	snippet := featureSnippet("demo", features)
	for _, want := range []string{
		"gzip_comp_level 9;", "gzip_min_length 1024;", "brotli_quality 11;",
		"error_page 404 /errors/404.html;", "error_page 500 502 503 504 /errors/50x.html;",
	} {
		if !strings.Contains(snippet, want) {
			t.Errorf("missing %q in snippet:\n%s", want, snippet)
		}
	}
}

func TestIDNCounters(t *testing.T) {
	for raw, want := range map[string]string{
		"Пример.РФ":       "xn--e1afmkfd.xn--p1ai",
		"www.пример.рф":   "www.xn--e1afmkfd.xn--p1ai",
		"example.com":     "example.com",
		"EXAMPLE.COM":     "example.com",
	} {
		got, err := NormalizeDomain(raw)
		if err != nil || got != want {
			t.Errorf("NormalizeDomain(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if got := ToUnicode("xn--e1afmkfd.xn--p1ai"); got != "пример.рф" {
		t.Errorf("ToUnicode = %q", got)
	}
	if err := ValidateDomain("пример.рф"); err != nil {
		t.Errorf("Unicode domain must validate: %v", err)
	}
	if err := ValidateDomain("xn--bad-"); err == nil {
		t.Error("broken punycode must be rejected")
	}
}
