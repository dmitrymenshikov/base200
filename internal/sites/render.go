package sites

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"text/template"

	"github.com/dmitrymenshikov/base200/internal/paths"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// legacyAcmeWebroot is the webroot shipped before paths.AcmeWebroot. System presets
// are seeded into the database and never rewritten there, so an installed
// panel still carries the old path inside its templates.
const legacyAcmeWebroot = "/var/lib/base200/acme"

var (
	reName    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)
	reDomain  = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)
	rePreset  = regexp.MustCompile(`^[a-z][a-z0-9-]{1,39}$`)
	reIndex   = regexp.MustCompile(`^[a-zA-Z0-9._/-]{1,128}$`)
	reSlugify = regexp.MustCompile(`[^a-z0-9]+`)
)

// NameFromDomain derives a safe site directory name from a domain. It mirrors
// the Web UI slug generator and is the single server-side source of truth.
func NameFromDomain(domain string) string {
	slug := reSlugify.ReplaceAllString(strings.ToLower(domain), "-")
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	slug = strings.Trim(slug, "-")
	if len(slug) > 32 {
		slug = strings.TrimRight(slug[:32], "-")
	}
	if len(slug) < 2 {
		if slug == "" {
			slug = "site"
		} else {
			slug = "site-" + slug
		}
	}

	return strings.TrimRight(slug, "-")
}

// ValidateName checks a site slug used for directories and config names.
func ValidateName(name string) error {
	if !reName.MatchString(name) || strings.Contains(name, "--") {
		return fmt.Errorf("invalid site name %q: use 2..32 lowercase letters, digits or hyphens", name)
	}
	return nil
}

// ValidateDomain checks one hostname (no wildcards, no paths, no ports).
// Unicode hostnames are accepted and validated in their punycode form.
func ValidateDomain(domain string) error {
	normalized, err := NormalizeDomain(domain)
	if err != nil || len(normalized) > 253 || !reDomain.MatchString(normalized) {
		return fmt.Errorf("invalid domain %q", domain)
	}
	return nil
}

// ValidatePresetKey checks a stable preset key.
func ValidatePresetKey(key string) error {
	if !rePreset.MatchString(key) {
		return fmt.Errorf("invalid preset key %q", key)
	}
	return nil
}

// ValidateIndexFile checks a relative index file path.
func ValidateIndexFile(path string) error {
	if path == "" {
		return nil
	}
	if !reIndex.MatchString(path) || strings.HasPrefix(path, "/") || strings.Contains(path, "..") {
		return fmt.Errorf("invalid index file %q", path)
	}
	return nil
}

// ValidateAliases validates a list of additional hostnames.
func ValidateAliases(aliases []string) error {
	for _, a := range aliases {
		if err := ValidateDomain(a); err != nil {
			return err
		}
	}
	return nil
}

// ValidateCanonicalHost checks that the primary host is either the site's
// domain or one of its aliases. An empty value means "use the domain".
func ValidateCanonicalHost(host, domain string, aliases []string) error {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return nil
	}
	if err := ValidateDomain(host); err != nil {
		return err
	}
	normalizedHost, err := NormalizeDomain(host)
	if err != nil {
		return err
	}
	normalizedDomain, err := NormalizeDomain(domain)
	if err != nil {
		return err
	}
	if normalizedHost == normalizedDomain {
		return nil
	}
	for _, alias := range aliases {
		normalizedAlias, err := NormalizeDomain(alias)
		if err == nil && normalizedHost == normalizedAlias {
			return nil
		}
	}
	return fmt.Errorf("основной хост %q должен быть доменом сайта или одним из его алиасов", host)
}

// SiteRoot returns the directory layout path for a site. Sites owned by a
// panel account live inside that account's home directory, so an SFTP login
// to the account can see and edit all of its sites. Legacy sites without an
// owner keep the old /var/www/<name> layout.
func SiteRoot(name, systemUser string) string {
	if systemUser == "" {
		return "/var/www/" + name
	}
	return filepath.Join("/var/www/users", systemUser, "sites", name)
}

// ConfigPath returns the nginx config path for a site.
func ConfigPath(id int64) string { return fmt.Sprintf("/etc/nginx/conf.d/base200-%d.conf", id) }

// SiteFPMSocket is the per-site php-fpm pool socket used by nginx.
func SiteFPMSocket(site *store.Site) string {
	return "unix:/run/php/base200-" + site.Name + ".sock"
}

// PoolPath is the php-fpm pool config dedicated to one site.
func PoolPath(site *store.Site) string {
	return fmt.Sprintf("/etc/php/%s/fpm/pool.d/base200-%s.conf", site.PHPVersion, site.Name)
}

var reSettingKey = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// ValidatePHPSettings checks per-site php_admin_value keys and values.
func ValidatePHPSettings(settings map[string]string) error {
	for key, value := range settings {
		if !reSettingKey.MatchString(key) {
			return fmt.Errorf("invalid PHP setting key %q", key)
		}
		if len(value) > 256 || strings.ContainsAny(value, "\r\n") {
			return fmt.Errorf("invalid value for PHP setting %q", key)
		}
	}
	return nil
}

// RenderPoolWithEnv runs the pool as the owning UNIX user and adds DB_*
// variables so CMS applications can read credentials from getenv().
func RenderPoolWithEnv(site *store.Site, env map[string]string, user, group string) string {
	keys := make([]string, 0, len(site.PHPSettings))
	for key := range site.PHPSettings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var buf strings.Builder
	// php-fpm requires the section header to be the first statement of an
	// included pool file; comments must come after it.
	fmt.Fprintf(&buf, "[base200-%s]\n", site.Name)
	fmt.Fprintf(&buf, "; Managed by Base200 - site %s\n", site.Name)
	fmt.Fprintf(&buf, "user = %s\ngroup = %s\n", user, group)
	fmt.Fprintf(&buf, "listen = /run/php/base200-%s.sock\n", site.Name)
	buf.WriteString("listen.owner = www-data\nlisten.group = www-data\nlisten.mode = 0660\n")
	buf.WriteString("pm = ondemand\npm.max_children = 5\npm.process_idle_timeout = 10s\n")
	buf.WriteString("chdir = /\n")
	for _, key := range keys {
		fmt.Fprintf(&buf, "php_admin_value[%s] = %s\n", key, site.PHPSettings[key])
	}
	if len(env) > 0 {
		envKeys := make([]string, 0, len(env))
		for key := range env {
			envKeys = append(envKeys, key)
		}
		sort.Strings(envKeys)
		buf.WriteString("\n; Database credentials injected by Base200 (FR-15.4)\n")
		for _, key := range envKeys {
			value := strings.ReplaceAll(strings.ReplaceAll(env[key], `\`, `\\`), `'`, `\'`)
			fmt.Fprintf(&buf, "env[%s] = '%s'\n", key, value)
		}
	}
	return buf.String()
}

type renderData struct {
	Name             string
	Domain           string
	Aliases          []string
	Root             string
	PHPFPM           string
	CustomIndex      string
	Directives       string
	IsActive         bool
	HTTPS            bool
	HTTPSRedirect    bool
	HTTP2            bool
	CertPath         string
	KeyPath          string
	Features         map[string]map[string]string
	FeatureSnippet   string
	Logs             string
	CanonicalSnippet string
	RedirectSnippet  string
}

// featureSnippet renders enabled web features as nginx directives.
func featureSnippet(siteName string, features map[string]map[string]string) string {
	on := func(name string) bool {
		settings := features[name]
		return settings != nil && settings["enabled"] == "1"
	}
	get := func(name, key, fallback string) string {
		if settings := features[name]; settings != nil {
			if v := settings[key]; v != "" {
				return v
			}
		}
		return fallback
	}
	var b strings.Builder
	if on("gzip") {
		fmt.Fprintf(&b, "    gzip on;\n    gzip_comp_level %s;\n    gzip_min_length %s;\n",
			SafeFeatureInt(get("gzip", "level", "6"), "6", 1, 9),
			SafeFeatureInt(get("gzip", "min_length", "256"), "256", 0, 1000000))
		b.WriteString("    gzip_types text/plain text/css application/json application/javascript application/xml;\n")
	}
	if on("brotli") {
		fmt.Fprintf(&b, "    brotli on;\n    brotli_quality %s;\n",
			SafeFeatureInt(get("brotli", "quality", "6"), "6", 1, 11))
	}
	if on("cache") {
		fmt.Fprintf(&b, "    expires %s;\n", SafeFeatureExpires(get("cache", "expires", "1d")))
	}
	if on("hotlink") {
		fmt.Fprintf(&b, "    valid_referers none blocked %s;\n",
			SafeFeatureDomains(get("hotlink", "domains", "localhost")))
		b.WriteString("    if ($invalid_referer) { return 403; }\n")
	}
	if on("error_pages") {
		fmt.Fprintf(&b, "    error_page 404 %s;\n    error_page 500 502 503 504 %s;\n",
			SafeFeatureErrorPage(get("error_pages", "not_found", "/404.html"), "/404.html"),
			SafeFeatureErrorPage(get("error_pages", "server_error", "/50x.html"), "/50x.html"))
	}
	if on("ip_whitelist") {
		for _, ip := range strings.Split(SafeFeatureIPList(get("ip_whitelist", "list", "127.0.0.1"), "127.0.0.1"), ",") {
			if ip = strings.TrimSpace(ip); ip != "" {
				fmt.Fprintf(&b, "    allow %s;\n", ip)
			}
		}
		b.WriteString("    deny all;\n")
	}
	if on("ip_blacklist") {
		for _, ip := range strings.Split(SafeFeatureIPList(get("ip_blacklist", "list", ""), ""), ",") {
			if ip = strings.TrimSpace(ip); ip != "" {
				fmt.Fprintf(&b, "    deny %s;\n", ip)
			}
		}
	}
	if on("rate_limit") {
		fmt.Fprintf(&b, "    limit_req zone=base200 burst=%s nodelay;\n",
			SafeFeatureInt(get("rate_limit", "burst", "10"), "10", 1, 1000))
	}
	if on("basic_auth") {
		b.WriteString("    auth_basic \"Restricted\";\n")
		fmt.Fprintf(&b, "    auth_basic_user_file /etc/nginx/.base200-%s.htpasswd;\n", siteName)
	}
	if on("redirect") {
		fmt.Fprintf(&b, "    return %s %s;\n",
			SafeFeatureRedirectCode(get("redirect", "code", "301")),
			SafeFeatureRedirectURL(get("redirect", "url", "/")))
	}
	if on("maintenance") {
		b.WriteString("    return 503;\n")
	}
	return b.String()
}

// canonicalSnippet redirects every non-primary hostname to the canonical one.
// These server blocks go first so nginx matches them before the main vhost.
func canonicalSnippet(s *store.Site, https bool, certPath, keyPath string) string {
	canonical := strings.ToLower(strings.TrimSpace(s.CanonicalHost))
	if canonical == "" || canonical == strings.ToLower(s.Domain) {
		return ""
	}
	names := []string{}
	if !strings.EqualFold(s.Domain, canonical) {
		names = append(names, s.Domain)
	}
	for _, alias := range s.Aliases {
		if !strings.EqualFold(alias, canonical) {
			names = append(names, alias)
		}
	}
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "server {\n    listen 80;\n    server_name %s;\n", strings.Join(names, " "))
	b.WriteString("    location ^~ /.well-known/acme-challenge/ { root " + paths.AcmeWebroot + "; }\n")
	// The redirect belongs to `location /`, not to the server block: a
	// server-level `return` is executed in the server rewrite phase, before
	// nginx matches any location, so it would answer the challenge request
	// with a redirect and the ACME snippet above would never be reached.
	fmt.Fprintf(&b, "    location / { return 301 http://%s$request_uri; }\n}\n\n", canonical)
	if https && certPath != "" && keyPath != "" {
		fmt.Fprintf(&b, "server {\n    listen 443 ssl;\n    server_name %s;\n", strings.Join(names, " "))
		fmt.Fprintf(&b, "    ssl_certificate %s;\n    ssl_certificate_key %s;\n", certPath, keyPath)
		fmt.Fprintf(&b, "    return 301 https://%s$request_uri;\n}\n\n", canonical)
	}
	return b.String()
}

// redirectSnippet turns stored redirect rules into nginx locations.
func redirectSnippet(redirects []store.Redirect) string {
	var b strings.Builder
	for _, rule := range redirects {
		if !rule.Enabled || rule.Source == "" || rule.Target == "" {
			continue
		}
		// Rows may predate stricter API validation; never let a stored value
		// break out of the generated location directive.
		if len(rule.Source) > 512 || len(rule.Target) > 512 ||
			!strings.HasPrefix(rule.Source, "/") ||
			strings.ContainsAny(rule.Source, "\r\n	 ;{}") ||
			strings.ContainsAny(rule.Target, "\r\n	;{}#") {
			continue
		}
		if rule.Code != 301 && rule.Code != 302 && rule.Code != 307 && rule.Code != 308 {
			continue
		}
		fmt.Fprintf(&b, "    location ^~ %s { return %d %s; }\n", rule.Source, rule.Code, rule.Target)
	}
	return b.String()
}

// siteLogDirectives makes nginx write one access and one error log per site.
// The panel's "Журналы" page reads exactly these files, so without them the
// page stays empty even while the site answers 500.
func siteLogDirectives(name string) string {
	return fmt.Sprintf("    access_log %s;\n    error_log %s;\n", SiteLogPath(name, "access"), SiteLogPath(name, "error"))
}

// withSiteLogs adds the log directives to a preset template that predates the
// {{.Logs}} placeholder. System presets are seeded into the database and are
// never overwritten by SeedPresets, so an installed panel keeps the old
// template text; the directives are inserted before the first `root`
// directive, which only the content-serving server block contains (redirect
// blocks do not have one).
func withSiteLogs(cfg, name string) string {
	if strings.Contains(cfg, "access_log ") {
		return cfg
	}
	lines := strings.Split(cfg, "\n")
	for i, line := range lines {
		if !strings.HasPrefix(strings.TrimSpace(line), "root ") {
			continue
		}
		out := make([]string, 0, len(lines)+2)
		out = append(out, lines[:i]...)
		out = append(out, strings.TrimRight(siteLogDirectives(name), "\n"))
		out = append(out, lines[i:]...)

		return strings.Join(out, "\n")
	}

	return cfg
}

// withAcmeWebroot points presets that still carry the old webroot at the
// current one. System presets live in the database and SeedPresets never
// rewrites them, so an installed panel would otherwise keep serving challenges
// from the unreachable directory until an operator re-creates the preset.
func withAcmeWebroot(cfg string) string {
	return strings.ReplaceAll(cfg, legacyAcmeWebroot, paths.AcmeWebroot)
}

// Render produces the final nginx configuration from a preset template.
// Redirect rules are optional so existing callers keep working unchanged.
func Render(tpl string, s *store.Site, fpm string, https bool, certPath, keyPath string, features map[string]map[string]string, redirects ...store.Redirect) (string, error) {
	t, err := template.New("nginx").Option("missingkey=error").Parse(tpl)
	if err != nil {
		return "", fmt.Errorf("parse preset template: %w", err)
	}
	aliases := s.Aliases
	if aliases == nil {
		aliases = []string{}
	}
	var buf bytes.Buffer
	effectiveHTTPS := https && s.HTTPSEnabled
	if err := t.Execute(&buf, renderData{
		Name: s.Name, Domain: s.Domain, Aliases: aliases,
		Root: s.Root, PHPFPM: fpm, CustomIndex: s.CustomIndex,
		Directives: s.Directives, IsActive: s.IsActive,
		HTTPS: effectiveHTTPS, HTTPSRedirect: s.HTTPSRedirect, HTTP2: s.HTTP2,
		CertPath: certPath, KeyPath: keyPath,
		Features: features, FeatureSnippet: featureSnippet(s.Name, features),
		Logs:             siteLogDirectives(s.Name),
		CanonicalSnippet: canonicalSnippet(s, effectiveHTTPS, certPath, keyPath),
		RedirectSnippet:  redirectSnippet(redirects),
	}); err != nil {
		return "", fmt.Errorf("render preset template: %w", err)
	}

	return withAcmeWebroot(withSiteLogs(buf.String(), s.Name)), nil
}
