package sites

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/paths"
)

// Panel vhost files. The panel is a system site that does not live in the
// sites table, so its config has three owners by design: install.sh writes the
// HTTP listener and the shared server body, the core adds the ACME listener
// before asking certbot for the certificate, and the TLS listener appears only
// once that certificate exists (nginx refuses to start on a missing file).
const (
	PanelConfigPath     = "/etc/nginx/conf.d/base200-panel.conf"
	PanelACMEConfigPath = "/etc/nginx/conf.d/base200-panel-acme.conf"
	PanelTLSConfigPath  = "/etc/nginx/conf.d/base200-panel-tls.conf"
	PanelServerInclude  = "/etc/nginx/base200-panel-server.inc"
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
    location / { return 301 http://%s:%s$request_uri; }
}
`, domain, paths.AcmeWebroot, domain, panelPort)
}

// PanelTLSVhost serves the panel over TLS. serverNames is the whole
// `server_name` line: a certbot certificate covers the panel domain, while the
// self-signed one also carries the IP addresses so https://<ip>/ answers
// without any DNS name. OCSP stapling is left out on purpose — the self-signed
// certificate has no OCSP responder and nginx would only log warnings.
func PanelTLSVhost(serverNames []string, certPath, keyPath string) string {
	return fmt.Sprintf(`# Managed by Base200. Do not edit by hand.

server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name %s;
    ssl_certificate %s;
    ssl_certificate_key %s;
    ssl_protocols TLSv1.2 TLSv1.3;
    include %s;
}
`, strings.Join(serverNames, " "), certPath, keyPath, PanelServerInclude)
}
