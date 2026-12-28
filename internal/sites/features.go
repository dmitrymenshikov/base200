package sites

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

var (
	// Feature values are inserted into generated nginx directives. Keep the
	// accepted grammar deliberately narrow: no whitespace, comments, quotes,
	// semicolons or braces can reach featureSnippet from stored settings.
	reFeatureExpires = regexp.MustCompile(`^[1-9][0-9]{0,5}[smhdwMy]$`)
	reFeatureDomain  = regexp.MustCompile(`^(\*\.)?[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$`)
)

// NormalizeFeatureSettings validates and normalizes the values that are
// written into nginx by featureSnippet. It mutates settings in place.
func NormalizeFeatureSettings(name string, settings map[string]string) error {
	number := func(key string, min, max int, fallback string) error {
		raw := strings.TrimSpace(settings[key])
		if raw == "" {
			settings[key] = fallback
			return nil
		}
		value, err := strconv.Atoi(raw)
		if err != nil || value < min || value > max {
			return fmt.Errorf("%s.%s: expected an integer %d..%d", name, key, min, max)
		}
		settings[key] = strconv.Itoa(value)
		return nil
	}
	switch name {
	case "gzip":
		if err := number("level", 1, 9, "6"); err != nil {
			return err
		}
		if err := number("min_length", 0, 1000000, "256"); err != nil {
			return err
		}
	case "brotli":
		if err := number("quality", 1, 11, "6"); err != nil {
			return err
		}
	case "rate_limit":
		if err := number("burst", 1, 1000, "10"); err != nil {
			return err
		}
	case "cache":
		raw := strings.TrimSpace(settings["expires"])
		if raw == "" {
			raw = "1d"
		}
		if !reFeatureExpires.MatchString(raw) {
			return fmt.Errorf("cache.expires: expected a duration like 1h or 7d")
		}
		settings["expires"] = raw
	case "hotlink":
		raw := strings.TrimSpace(settings["domains"])
		domains, err := normalizeHotlinkDomains(raw)
		if err != nil {
			return err
		}
		settings["domains"] = domains
	case "error_pages":
		for key, fallback := range map[string]string{"not_found": "/404.html", "server_error": "/50x.html"} {
			value := strings.TrimSpace(settings[key])
			if value == "" {
				settings[key] = fallback
				continue
			}
			if !validErrorPage(value) {
				return fmt.Errorf("error_pages.%s: expected an absolute URL path", key)
			}
			settings[key] = value
		}
	case "ip_whitelist":
		list, err := normalizeIPList(settings["list"], "127.0.0.1")
		if err != nil {
			return fmt.Errorf("ip_whitelist.list: %w", err)
		}
		settings["list"] = list
	case "ip_blacklist":
		list, err := normalizeIPList(settings["list"], "")
		if err != nil {
			return fmt.Errorf("ip_blacklist.list: %w", err)
		}
		settings["list"] = list
	case "redirect":
		code := strings.TrimSpace(settings["code"])
		if code == "" {
			settings["code"] = "301"
		} else if code != "301" && code != "302" && code != "307" && code != "308" {
			return fmt.Errorf("redirect.code: expected 301, 302, 307 or 308")
		}
		url := strings.TrimSpace(settings["url"])
		if url == "" {
			url = "/"
		}
		if !validRedirectURL(url) {
			return fmt.Errorf("redirect.url: expected a relative path or http(s) URL")
		}
		settings["url"] = url
	}
	return nil
}

func normalizeHotlinkDomains(raw string) (string, error) {
	tokens := strings.Fields(raw)
	if len(tokens) == 0 {
		return "localhost", nil
	}
	for _, token := range tokens {
		switch token {
		case "none", "blocked", "server_names":
			continue
		}
		if !reFeatureDomain.MatchString(token) {
			return "", fmt.Errorf("hotlink.domains: invalid domain %q", token)
		}
	}
	return strings.Join(tokens, " "), nil
}

func normalizeIPList(raw, fallback string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	items := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		if item == "all" {
			items = append(items, item)
			continue
		}
		if net.ParseIP(item) != nil {
			items = append(items, item)
			continue
		}
		if _, _, err := net.ParseCIDR(item); err == nil {
			items = append(items, item)
			continue
		}
		return "", fmt.Errorf("invalid IP or CIDR %q", item)
	}
	if len(items) == 0 {
		return fallback, nil
	}
	return strings.Join(items, ", "), nil
}

func validErrorPage(value string) bool {
	if len(value) == 0 || len(value) > 256 || !strings.HasPrefix(value, "/") {
		return false
	}
	return !strings.ContainsAny(value, " \t\r\n{};\"'\\")
}

func validRedirectURL(value string) bool {
	if len(value) == 0 || len(value) > 512 {
		return false
	}
	if !strings.HasPrefix(value, "/") &&
		!strings.HasPrefix(value, "http://") &&
		!strings.HasPrefix(value, "https://") {
		return false
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f || strings.ContainsRune(";{}\"'`\\#", r) {
			return false
		}
	}
	return true
}

// Safe* helpers keep rendering defensive even if an older database row holds
// a value that predates NormalizeFeatureSettings.
func SafeFeatureInt(raw, fallback string, min, max int) string {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < min || v > max {
		return fallback
	}
	return strconv.Itoa(v)
}

func SafeFeatureExpires(raw string) string {
	raw = strings.TrimSpace(raw)
	if reFeatureExpires.MatchString(raw) {
		return raw
	}
	return "1d"
}

func SafeFeatureDomains(raw string) string {
	normalized, err := normalizeHotlinkDomains(strings.TrimSpace(raw))
	if err != nil {
		return "localhost"
	}
	return normalized
}

func SafeFeatureIPList(raw, fallback string) string {
	normalized, err := normalizeIPList(raw, fallback)
	if err != nil {
		if fallback != "" {
			return fallback
		}
		return ""
	}
	return normalized
}

func SafeFeatureErrorPage(raw, fallback string) string {
	raw = strings.TrimSpace(raw)
	if validErrorPage(raw) {
		return raw
	}
	return fallback
}

func SafeFeatureRedirectURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if validRedirectURL(raw) {
		return raw
	}
	return "/"
}

func SafeFeatureRedirectCode(raw string) string {
	switch strings.TrimSpace(raw) {
	case "301", "302", "307", "308":
		return strings.TrimSpace(raw)
	default:
		return "301"
	}
}
