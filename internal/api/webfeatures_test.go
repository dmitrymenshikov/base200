package api

import "testing"

func TestValidateFeatureSettings(t *testing.T) {
	settings := map[string]string{"enabled": "1"}
	if err := validateFeatureSettings("gzip", settings); err != nil {
		t.Fatal(err)
	}
	if settings["level"] != "6" || settings["min_length"] != "256" {
		t.Fatalf("gzip defaults = %v", settings)
	}

	for _, tc := range []struct {
		feature  string
		settings map[string]string
	}{
		{"gzip", map[string]string{"level": "12"}},
		{"brotli", map[string]string{"quality": "0"}},
		{"rate_limit", map[string]string{"burst": "bad"}},
		{"error_pages", map[string]string{"not_found": "/404.html; return 200"}},
		{"redirect", map[string]string{"code": "418"}},
		{"cache", map[string]string{"expires": "1d; return 200"}},
		{"hotlink", map[string]string{"domains": "example.com; return 200"}},
		{"ip_whitelist", map[string]string{"list": "127.0.0.1; return 200"}},
		{"ip_blacklist", map[string]string{"list": "10.0.0.1\nreturn 200"}},
		{"redirect", map[string]string{"url": "http://example.com; return 200"}},
	} {
		if err := validateFeatureSettings(tc.feature, tc.settings); err == nil {
			t.Errorf("%s with %v must be rejected", tc.feature, tc.settings)
		}
	}

	brotli := map[string]string{"enabled": "1", "quality": "11"}
	if err := validateFeatureSettings("brotli", brotli); err != nil || brotli["quality"] != "11" {
		t.Fatalf("brotli quality = %v (%v)", brotli, err)
	}
	valid := map[string]string{"enabled": "1", "expires": "7d"}
	if err := validateFeatureSettings("cache", valid); err != nil || valid["expires"] != "7d" {
		t.Fatalf("cache expires = %v (%v)", valid, err)
	}
}
