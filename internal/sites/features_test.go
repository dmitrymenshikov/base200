package sites

import (
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func TestFeatureSnippetRejectsInjectionValues(t *testing.T) {
	features := map[string]map[string]string{
		"cache":        {"enabled": "1", "expires": "1d; add_header X-Evil 1 #"},
		"hotlink":      {"enabled": "1", "domains": "example.com; return 200"},
		"ip_whitelist": {"enabled": "1", "list": "127.0.0.1; allow all"},
		"redirect":     {"enabled": "1", "code": "301", "url": "http://example.com; return 200"},
	}
	snippet := featureSnippet("demo", features)
	for _, bad := range []string{"X-Evil", "return 200", "allow all"} {
		if strings.Contains(snippet, bad) {
			t.Fatalf("unsafe snippet contains %q:\n%s", bad, snippet)
		}
	}
	if !strings.Contains(snippet, "expires 1d;") || !strings.Contains(snippet, "allow 127.0.0.1;") {
		t.Fatalf("safe fallbacks missing:\n%s", snippet)
	}
}

func TestSafeRedirectRuleSkipsStoredInjection(t *testing.T) {
	rules := []store.Redirect{
		{Source: "/old", Target: "https://example.com/new", Code: 301, Enabled: true},
		{Source: "/bad", Target: "https://example.com; return 200", Code: 301, Enabled: true},
	}
	snippet := redirectSnippet(rules)
	if !strings.Contains(snippet, "location ^~ /old") {
		t.Fatalf("valid redirect missing:\n%s", snippet)
	}
	if strings.Contains(snippet, "/bad") || strings.Contains(snippet, "return 200") {
		t.Fatalf("unsafe redirect rendered:\n%s", snippet)
	}
}
