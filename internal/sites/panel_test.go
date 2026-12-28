package sites

import (
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/paths"
)

func TestPanelListener(t *testing.T) {
	config := "server {\n    listen 8081;\n    server_name panel.example.com _;\n" +
		"    include /etc/nginx/base200-panel-server.inc;\n}\n"
	port, domain := PanelListener(config)
	if port != "8081" || domain != "panel.example.com" {
		t.Fatalf("listener = %q/%q", port, domain)
	}
}

// The panel certificate can only be issued if the challenge is answered on the
// standard port, which the panel itself does not listen on.
func TestPanelACMEVhostServesChallenge(t *testing.T) {
	vhost := PanelACMEVhost("panel.example.com", "8081")
	for _, want := range []string{
		"listen 80;",
		"server_name panel.example.com;",
		"root " + paths.AcmeWebroot + ";",
		"return 301 https://panel.example.com:8081$request_uri;",
	} {
		if !strings.Contains(vhost, want) {
			t.Errorf("acme vhost missing %q:\n%s", want, vhost)
		}
	}
}

func TestPanelTLSVhost(t *testing.T) {
	vhost := PanelVhost("8888", []string{"panel.example.com", "203.0.113.5"},
		"/etc/letsencrypt/live/panel.example.com/fullchain.pem",
		"/etc/letsencrypt/live/panel.example.com/privkey.pem")
	for _, want := range []string{
		"listen 8888 ssl http2;",
		"server_name panel.example.com 203.0.113.5;",
		"ssl_certificate /etc/letsencrypt/live/panel.example.com/fullchain.pem;",
		"fastcgi_read_timeout 600s;",
		"include " + PanelServerInclude + ";",
	} {
		if !strings.Contains(vhost, want) {
			t.Errorf("tls vhost missing %q:\n%s", want, vhost)
		}
	}
	// The panel must not open a second (standard HTTPS) port.
	if strings.Contains(vhost, "listen 443") {
		t.Errorf("panel vhost must not listen on :443:\n%s", vhost)
	}
	// HSTS would force https on every port of the host, including the plain
	// http panel port, so the panel must not send it.
	if strings.Contains(vhost, "Strict-Transport-Security") {
		t.Errorf("panel tls vhost must not send HSTS:\n%s", vhost)
	}
}
