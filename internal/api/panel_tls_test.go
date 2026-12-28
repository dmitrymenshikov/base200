package api

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/sites"
)

// The self-signed panel certificate is what makes https://<ip>:<port>/ work
// without any DNS name: it has to list the addresses, not only the hostname.
func TestSelfSignedPanelCertCoversAddresses(t *testing.T) {
	names := []string{"panel.example.com", "localhost", "127.0.0.1", "203.0.113.5"}
	certPEM, keyPEM, err := generateSelfSigned(names)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("certificate is not PEM")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !coversNames(cert, names) {
		t.Fatalf("certificate does not cover %v: dns=%v ips=%v",
			names, cert.DNSNames, cert.IPAddresses)
	}
	if coversNames(cert, append(names, "other.example.com")) {
		t.Error("certificate claims a name it does not carry")
	}
	if time.Until(cert.NotAfter) < 30*24*time.Hour {
		t.Errorf("certificate expires too soon: %s", cert.NotAfter)
	}
	keyBlock, _ := pem.Decode(keyPEM)
	if keyBlock == nil {
		t.Fatal("key is not PEM")
	}
	if _, err := x509.ParseECPrivateKey(keyBlock.Bytes); err != nil {
		t.Fatalf("key does not parse: %v", err)
	}
}

// The panel pool file also carries APP_SECRET: renaming the panel must touch
// exactly three env lines and nothing else.
// The panel vhost must switch to the Let's Encrypt certificate even though
// /etc/letsencrypt/live is unreadable by the base200 daemon user: the root
// helper is the one that checks the files.
func TestEnsurePanelUsesIssuedCertificate(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	certDir := t.TempDir()
	origCert, origKey := panelSelfSignedCertPath, panelSelfSignedKeyPath
	panelSelfSignedCertPath = filepath.Join(certDir, "panel.crt")
	panelSelfSignedKeyPath = filepath.Join(certDir, "panel.key")
	origPools := panelPoolPaths
	panelPoolPaths = func() []string { return nil }
	t.Cleanup(func() {
		panelSelfSignedCertPath, panelSelfSignedKeyPath = origCert, origKey
		panelPoolPaths = origPools
	})
	env.helper.files[sites.PanelConfigPath] = []byte(strings.Join([]string{
		"server {",
		"    listen 8888;",
		"    server_name panel.example.com;",
		"    include " + sites.PanelServerInclude + ";",
		"}",
	}, "\n"))
	env.helper.files[sites.PanelServerInclude] = []byte("    root /usr/share/base200/web/public;\n")
	const certPath = "/etc/letsencrypt/live/panel.example.com/fullchain.pem"
	const keyPath = "/etc/letsencrypt/live/panel.example.com/privkey.pem"
	if _, err := env.store.CreateCertificate(context.Background(), panelCertificateSiteID,
		[]string{"panel.example.com"}, certPath, keyPath, "2027-03-28T00:00:00Z", "Let's Encrypt"); err != nil {
		t.Fatal(err)
	}

	if err := env.server.EnsurePanel(); err != nil {
		t.Fatal(err)
	}
	vhost := string(env.helper.files[sites.PanelConfigPath])
	if !strings.Contains(vhost, "ssl_certificate "+certPath+";") {
		t.Errorf("vhost did not switch to the issued certificate:\n%s", vhost)
	}
	if strings.Contains(vhost, panelSelfSignedCertPath) {
		t.Errorf("vhost still uses the self-signed certificate:\n%s", vhost)
	}
}

func TestPanelPoolConfigRenamesPanel(t *testing.T) {
	pool := strings.Join([]string{
		"[base200-panel]",
		"user = base200",
		`env[APP_ENV] = "prod"`,
		`env[APP_SECRET] = "keep-me"`,
		`env[PANEL_HOST] = "old.example.com"`,
		`env[PANEL_HOST_REGEX] = "^old\\.example\\.com$"`,
		`env[DEFAULT_URI] = "http://1.2.3.4:8888"`,
	}, "\n")
	updated := panelPoolConfig(pool, "panel.example.com", "8888")
	for _, want := range []string{
		`env[PANEL_HOST] = "panel.example.com"`,
		`env[PANEL_HOST_REGEX] = "^panel\.example\.com$"`,
		`env[DEFAULT_URI] = "https://panel.example.com:8888"`,
		`env[APP_SECRET] = "keep-me"`,
		`env[APP_ENV] = "prod"`,
	} {
		if !strings.Contains(updated, want) {
			t.Errorf("pool missing %q:\n%s", want, updated)
		}
	}
	if strings.Contains(updated, "old.example.com") {
		t.Errorf("old name survived:\n%s", updated)
	}
	if again := panelPoolConfig(updated, "panel.example.com", "8888"); again != updated {
		t.Errorf("config rewrite is not idempotent:\n%s", again)
	}
}

// `base200 config set panel.domain` has to reach the nginx vhost and the FPM
// pool, not only config.toml: the panel answers 404 on a host it does not know.
func TestEnsurePanelAppliesDomainChange(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	certDir := t.TempDir()
	origCert, origKey := panelSelfSignedCertPath, panelSelfSignedKeyPath
	panelSelfSignedCertPath = filepath.Join(certDir, "panel.crt")
	panelSelfSignedKeyPath = filepath.Join(certDir, "panel.key")
	poolPath := "/etc/php/8.4/fpm/pool.d/base200-panel.conf"
	origPools := panelPoolPaths
	panelPoolPaths = func() []string { return []string{poolPath} }
	t.Cleanup(func() {
		panelSelfSignedCertPath, panelSelfSignedKeyPath = origCert, origKey
		panelPoolPaths = origPools
	})
	env.helper.files[sites.PanelConfigPath] = []byte(strings.Join([]string{
		"server {",
		"    listen 8888;",
		"    server_name panel.old.example _;",
		"    include " + sites.PanelServerInclude + ";",
		"}",
	}, "\n"))
	env.helper.files[sites.PanelServerInclude] = []byte("    root /usr/share/base200/web/public;\n")
	env.helper.files[poolPath] = []byte(strings.Join([]string{
		"[base200-panel]",
		`env[APP_SECRET] = "keep-me"`,
		`env[PANEL_HOST] = "panel.old.example"`,
		`env[DEFAULT_URI] = "https://91.132.189.21:8888"`,
	}, "\n"))

	token := env.login(t, "admin", "admin-password")
	code, data := env.request(t, http.MethodPatch, "/api/v1/system/config", token,
		map[string]string{"key": "panel.domain", "value": "panel.example.com"})
	if code != http.StatusOK {
		t.Fatalf("config patch = %d %s", code, data)
	}

	vhost := string(env.helper.files[sites.PanelConfigPath])
	if !strings.Contains(vhost, "server_name panel.example.com") {
		t.Errorf("vhost did not follow panel.domain:\n%s", vhost)
	}
	if !strings.Contains(vhost, "listen 8888 ssl http2;") {
		t.Errorf("panel listener is not TLS:\n%s", vhost)
	}
	pool := string(env.helper.files[poolPath])
	if !strings.Contains(pool, `env[PANEL_HOST] = "panel.example.com"`) {
		t.Errorf("pool did not follow panel.domain:\n%s", pool)
	}
	if !strings.Contains(pool, `env[APP_SECRET] = "keep-me"`) {
		t.Errorf("pool lost its secret:\n%s", pool)
	}
}
