package sites

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/paths"
)

// Panel vhost files. The panel is a system site that does not live in the
// sites table: install.sh writes a plain-HTTP bootstrap listener and the shared
// server body, and the core replaces that listener with a TLS one as soon as it
// has a certificate (its own self-signed, or certbot's for the panel domain).
// The panel never gets a second port — it answers only on its own port.
const (
	PanelConfigPath     = "/etc/nginx/conf.d/base200-panel.conf"
	PanelACMEConfigPath = "/etc/nginx/conf.d/base200-panel-acme.conf"
	PanelServerInclude  = "/etc/nginx/base200-panel-server.inc"

	// PanelLegacyTLSConfigPath published the panel on :443 in an earlier
	// build; the file is removed so an old install does not keep a panel
	// listener on the standard HTTPS port.
	PanelLegacyTLSConfigPath = "/etc/nginx/conf.d/base200-panel-tls.conf"
)

var (
	rePanelListen     = regexp.MustCompile(`(?m)^\s*listen\s+([0-9]+)`)
	rePanelServerName = regexp.MustCompile(`(?m)^\s*server_name\s+([^;]+);`)
)

// PanelListener reports the port and primary hostname of the panel vhost. Both
// are read back from the file instead of being recomputed from the core
// config: the installer falls back to panel.<hostname> when panel.domain is
// empty, so the vhost — not the config — knows what the panel answers to.
func PanelListener(config string) (port, domain string) {
	if m := rePanelListen.FindStringSubmatch(config); len(m) == 2 {
		port = m[1]
	}
	if m := rePanelServerName.FindStringSubmatch(config); len(m) == 2 {
		for _, name := range strings.Fields(m[1]) {
			if name == "_" || strings.HasPrefix(name, "~") {
				continue
			}
			domain = name

			break
		}
	}

	return port, domain
}

// PanelACMEVhost answers HTTP-01 challenges for the panel domain. The panel
// listens on its own port, so without this block certbot has nothing to talk to
// on :80 and the panel certificate can never be issued.
func PanelACMEVhost(domain, panelPort string) string {
	return fmt.Sprintf(`# Managed by Base200. Do not edit by hand.

server {
    listen 80;
    listen [::]:80;
    server_name %s;
    location ^~ /.well-known/acme-challenge/ { root %s; }
    location / { return 301 https://%s:%s$request_uri; }
}
`, domain, paths.AcmeWebroot, domain, panelPort)
}

// PanelVhost renders the panel listener on its own port. With a certificate it
// speaks TLS only — no extra port is opened for the panel, and the ACME one is
// not a panel listener — so an operator gets https://<address>:<port>/ with a
// browser warning for the self-signed certificate. Without a certificate the
// bootstrap listener from install.sh stays on plain HTTP: nginx refuses to
// start on a missing ssl_certificate file.
//
// serverNames is the whole `server_name` line: a certbot certificate covers the
// panel domain, while the self-signed one also carries the IP addresses so the
// panel answers by IP without any DNS name. OCSP stapling is left out on
// purpose — the self-signed certificate has no OCSP responder and nginx would
// only log warnings.
func PanelVhost(port string, serverNames []string, certPath, keyPath string) string {
	names := strings.Join(serverNames, " ")
	if certPath == "" || keyPath == "" {
		return fmt.Sprintf(`# Managed by Base200. Do not edit by hand.

server {
    listen %s;
    server_name %s;
    fastcgi_read_timeout 600s;
    include %s;
}
`, port, names, PanelServerInclude)
	}

	return fmt.Sprintf(`# Managed by Base200. Do not edit by hand.

server {
    listen %s ssl http2;
    listen [::]:%s ssl http2;
    server_name %s;
    ssl_certificate %s;
    ssl_certificate_key %s;
    ssl_protocols TLSv1.2 TLSv1.3;
    fastcgi_read_timeout 600s;
    include %s;
}
`, port, port, names, certPath, keyPath, PanelServerInclude)
}
