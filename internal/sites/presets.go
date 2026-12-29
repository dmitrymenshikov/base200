// Package sites contains the site/preset domain logic: validation, built-in
// presets and nginx config rendering.
package sites

import (
	"context"
	_ "embed"
	"fmt"

	"github.com/dmitrymenshikov/base200/internal/paths"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// Definition is one built-in system preset shipped inside the binary.
type Definition struct {
	Key         string
	Name        string
	Description string
	Category    string
	Version     string
	Template    string
}

const phpLocation = `
    location ~ \.php$ {
        include snippets/fastcgi-php.conf;
        fastcgi_pass {{.PHPFPM}};
    }

    location ~ /\.(?!well-known).* {
        deny all;
    }
{{.Directives}}
}`

// frontController builds a front-controller vhost whose fallback targets the
// site's custom index file (or index.php when none is set).
func frontController(queryString string) string {
	tryFiles := "$uri $uri/ /{{if .CustomIndex}}{{.CustomIndex}}{{else}}index.php{{end}}?" + queryString
	return frontControllerWith(tryFiles, "{{if .CustomIndex}}{{.CustomIndex}} {{end}}index.html")
}

// frontControllerWith builds a vhost with a configurable index list. The
// default preset uses it to serve index.php or index.html.
func frontControllerWith(tryFiles, indexLine string) string {
	body := fmt.Sprintf(`{{.Logs}}{{.RedirectSnippet}}    root {{.Root}}/public;
    index %s;

    location / {
        try_files %s;
    }
{{.FeatureSnippet}}%s`, indexLine, tryFiles, phpLocation)
	return fmt.Sprintf(`# Managed by Base200. Do not edit by hand.
{{.CanonicalSnippet}}{{if .HTTPS}}
server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}}{{range .Aliases}} {{.}}{{end}};
    location ^~ /.well-known/acme-challenge/ { root %[1]s; }
{{if .HTTPSRedirect}}    location / { return 301 https://$host$request_uri; }
{{end}}}

server {
    listen 443 ssl{{if .HTTP2}} http2{{end}};
    listen [::]:443 ssl{{if .HTTP2}} http2{{end}};
    server_name {{.Domain}}{{range .Aliases}} {{.}}{{end}};
    ssl_certificate {{.CertPath}};
    ssl_certificate_key {{.KeyPath}};
    ssl_protocols TLSv1.2 TLSv1.3;
    ssl_stapling on;
    ssl_stapling_verify on;
    add_header Strict-Transport-Security "max-age=31536000; includeSubDomains" always;
    add_header X-Content-Type-Options nosniff always;
%[2]s{{else}}
server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}}{{range .Aliases}} {{.}}{{end}};
    location ^~ /.well-known/acme-challenge/ { root %[1]s; }
%[2]s{{end}}`, paths.AcmeWebroot, body)
}

// DefaultIndexPHP is the start page written into a new site's document root
// when the operator does not supply their own index file contents. The page
// lives in a separate file so it can be edited without touching Go code.
//
//go:embed default_index.php
var DefaultIndexPHP string

// SystemPresets returns the etalon presets compiled into the binary.
func SystemPresets() []Definition {
	return []Definition{
		{
			Key: "default", Name: "По умолчанию", Category: "static", Version: "1.0",
			Description: "Простой сайт: ищет index.php, затем index.html в каталоге public.",
			Template: frontControllerWith("$uri $uri/ =404",
				"{{if .CustomIndex}}{{.CustomIndex}} {{end}}index.php index.html"),
		},
		{
			Key: "symfony6", Name: "Symfony 6", Category: "php", Version: "6.x",
			Description: "Symfony 6 front controller (public/index.php).",
			Template:    frontController("$query_string"),
		},
		{
			Key: "symfony7", Name: "Symfony 7", Category: "php", Version: "7.x",
			Description: "Symfony 7 front controller (public/index.php).",
			Template:    frontController("$query_string"),
		},
		{
			Key: "laravel10", Name: "Laravel 10", Category: "php", Version: "10.x",
			Description: "Laravel 10 public/index.php front controller.",
			Template:    frontController("$query_string"),
		},
		{
			Key: "laravel11", Name: "Laravel 11", Category: "php", Version: "11.x",
			Description: "Laravel 11 public/index.php front controller.",
			Template:    frontController("$query_string"),
		},
		{
			Key: "wordpress6", Name: "WordPress 6", Category: "php", Version: "6.x",
			Description: "WordPress permalink support.",
			Template:    frontController("$args"),
		},
		{
			Key: "drupal10", Name: "Drupal 10", Category: "php", Version: "10.x",
			Description: "Drupal 10 index.php front controller.",
			Template:    frontController("$query_string"),
		},
		{
			Key: "drupal11", Name: "Drupal 11", Category: "php", Version: "11.x",
			Description: "Drupal 11 index.php front controller.",
			Template:    frontController("$query_string"),
		},
	}
}

// SeedPresets inserts missing system presets and flags changed etalons with
// update_available. It never overwrites admin edits and is idempotent.
func SeedPresets(ctx context.Context, st *store.Store) (inserted, flagged int, err error) {
	for _, def := range SystemPresets() {
		p, getErr := st.GetPresetByKey(ctx, def.Key)
		if getErr == store.ErrNotFound {
			if _, err = st.CreatePreset(ctx, def.Key, def.Name, def.Description,
				def.Category, def.Version, def.Template, "", true, 0); err != nil {
				return inserted, flagged, fmt.Errorf("seed preset %s: %w", def.Key, err)
			}
			inserted++
			continue
		}
		if getErr != nil {
			return inserted, flagged, getErr
		}
		want := p.Template != def.Template
		if want != p.UpdateAvailable {
			if err = st.SetPresetUpdateAvailable(ctx, def.Key, want); err != nil {
				return inserted, flagged, err
			}
			if want {
				flagged++
			}
		}
	}
	return inserted, flagged, nil
}

// RestoreDefaults recreates missing system presets and resets every edited
// system preset to its etalon. Custom presets are left untouched.
func RestoreDefaults(ctx context.Context, st *store.Store) (int, error) {
	changed := 0
	etalons := make(map[string]Definition)
	for _, def := range SystemPresets() {
		etalons[def.Key] = def
		p, err := st.GetPresetByKey(ctx, def.Key)
		if err == store.ErrNotFound {
			if _, err := st.CreatePreset(ctx, def.Key, def.Name, def.Description,
				def.Category, def.Version, def.Template, "", true, 0); err != nil {
				return changed, err
			}
			changed++
			continue
		}
		if err != nil {
			return changed, err
		}
		if p.Template != def.Template || p.UpdateAvailable || p.Name != def.Name ||
			p.Description != def.Description || p.Version != def.Version {
			if err := st.UpdatePreset(ctx, p.ID, def.Name, def.Description, def.Category,
				def.Version, def.Template, false); err != nil {
				return changed, err
			}
			changed++
		}
	}
	return changed, nil
}
