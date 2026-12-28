package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/sites"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// panelSelfSignedCertPath is where the panel's own TLS material lives. The
// daemon owns /var/lib/base200 and nginx reads the files in its root master
// process, so no helper round-trip is needed.
var (
	panelSelfSignedCertPath = "/var/lib/base200/tls/panel.crt"
	panelSelfSignedKeyPath  = "/var/lib/base200/tls/panel.key"
)

// panelPoolPaths lists the panel FPM pool files. It is a variable so tests can
// point at a fixture instead of the real /etc/php tree.
var panelPoolPaths = func() []string {
	matches, err := filepath.Glob("/etc/php/*/fpm/pool.d/base200-panel.conf")
	if err != nil {
		return nil
	}

	return matches
}

// EnsurePanel makes every copy of the panel name agree with panel.domain and
// publishes the panel listener over TLS on its own port.
//
// The name lives in three places: config.toml (edited by `base200 config set`),
// the nginx vhost and the PANEL_HOST/DEFAULT_URI environment of the panel's FPM
// pool (both written by the installer). Without this reconcile, changing
// panel.domain only edits config.toml: nginx keeps answering the old name and
// the panel answers 404 for the new one.
func (s *Server) EnsurePanel() error {
	exists, content, err := s.helper.ReadFile(sites.PanelConfigPath)
	if err != nil {
		return err
	}
	if !exists {
		// No panel vhost on this machine: there is nothing to reconcile, and
		// failing here would block unrelated config changes.
		return nil
	}
	port, vhostName := sites.PanelListener(string(content))
	if port == "" || vhostName == "" {
		return fmt.Errorf("panel vhost %s has no listen port or server_name", sites.PanelConfigPath)
	}
	domain := strings.TrimSpace(s.Config().PanelDomain)
	if domain == "" {
		// No panel.domain configured: the installer fallback in the vhost
		// (panel.<hostname>) is the only source of the name.
		domain = vhostName
	} else if err := sites.ValidateDomain(domain); err != nil {
		return fmt.Errorf("panel.domain: %w", err)
	}
	if err := s.ensurePanelNaming(port, domain); err != nil {
		return err
	}
	if err := s.ensurePanelTLSListener(port, domain); err != nil {
		return err
	}

	return s.refreshPanelACMEVhost()
}

// ensurePanelNaming rewrites the panel name and URL in the FPM pool env. The
// pool file also carries APP_SECRET, so only those three env lines are touched.
func (s *Server) ensurePanelNaming(port, domain string) error {
	reload := ""
	for _, path := range panelPoolPaths() {
		exists, current, err := s.helper.ReadFile(path)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		updated := panelPoolConfig(string(current), domain, port)
		if updated == string(current) {
			continue
		}
		if err := s.helper.WriteConfig(path, updated, 0o640); err != nil {
			return err
		}
		if version := phpVersionFromPoolPath(path); version != "" {
			reload = version
		}
	}
	if reload == "" {
		return nil
	}

	return s.reloadPHPFPM(context.Background(), reload)
}

// panelPoolConfig returns the pool file with the panel name and URL updated.
func panelPoolConfig(content, domain, port string) string {
	entries := []struct{ key, value string }{
		{"PANEL_HOST", domain},
		{"PANEL_HOST_REGEX", "^" + regexp.QuoteMeta(domain) + "$"},
		{"DEFAULT_URI", "https://" + domain + ":" + port},
	}
	lines := strings.Split(content, "\n")
	seen := map[string]bool{}
	for i, line := range lines {
		for _, entry := range entries {
			if !strings.HasPrefix(strings.TrimSpace(line), "env["+entry.key+"] =") {
				continue
			}
			lines[i] = fmt.Sprintf("env[%s] = \"%s\"", entry.key, entry.value)
			seen[entry.key] = true
		}
	}
	for _, entry := range entries {
		if seen[entry.key] {
			continue
		}
		// Pool files written by older installers may miss an entry entirely.
		lines = append(lines, fmt.Sprintf("env[%s] = \"%s\"", entry.key, entry.value))
	}

	return strings.Join(lines, "\n")
}

// phpVersionFromPoolPath extracts "8.4" from
// /etc/php/8.4/fpm/pool.d/base200-panel.conf.
func phpVersionFromPoolPath(path string) string {
	parts := strings.Split(filepath.Clean(path), "/")
	for i, part := range parts {
		if part == "php" && i+1 < len(parts) {
			return parts[i+1]
		}
	}

	return ""
}

// ensurePanelTLSListener makes the panel answer over TLS on its own port, and
// only on that port: a certbot certificate for the panel domain wins when it
// exists, otherwise a self-signed one keeps https://<address>:<port>/ working
// (the browser warns about the untrusted issuer, but the login never travels in
// clear text and no DNS name is required).
func (s *Server) ensurePanelTLSListener(port, domain string) error {
	// The shared server body is written by install.sh; without it the rendered
	// vhost would not pass nginx -t on an install that predates the split.
	if exists, _, err := s.helper.ReadFile(sites.PanelServerInclude); err != nil || !exists {
		return fmt.Errorf("%s is missing: re-run the installer", sites.PanelServerInclude)
	}
	// An earlier build published the panel on :443; that listener must go, the
	// panel belongs on its own port only.
	if err := s.removeVhost(sites.PanelLegacyTLSConfigPath); err != nil {
		return err
	}
	certPath, keyPath := "", ""
	if cert := s.panelCertificate(); cert != nil {
		certPath, keyPath = cert.CertPath, cert.KeyPath
	} else {
		var err error
		if certPath, keyPath, err = ensureSelfSignedPanelCert(domain); err != nil {
			return err
		}
	}

	return s.writeVhost(sites.PanelConfigPath, sites.PanelVhost(port, panelServerNames(domain), certPath, keyPath))
}

// refreshPanelACMEVhost keeps the :80 challenge block on the current name. It
// only updates a block that already exists: publishing one without asking for a
// certificate would add a redirect that leads nowhere.
func (s *Server) refreshPanelACMEVhost() error {
	if exists, _, err := s.helper.ReadFile(sites.PanelACMEConfigPath); err != nil || !exists {
		return err
	}

	return s.ensurePanelACMEVhost()
}

// panelCertificateSiteID marks the certificates table rows that belong to the
// panel domain instead of a site.
const panelCertificateSiteID int64 = 0

// panelCertificate returns the active certbot certificate of the panel domain,
// but only while its files are still readable: a row can outlive them (revoked
// outside the panel, deleted /etc/letsencrypt/live) and nginx refuses to start
// with a missing certificate file. The daemon runs as base200 while
// /etc/letsencrypt/live is 0700 root, so the check must go through the root
// helper instead of os.Stat — otherwise a valid Let's Encrypt certificate is
// treated as missing and the self-signed one stays in the vhost.
func (s *Server) panelCertificate() *store.Certificate {
	cert, err := s.store.GetSiteCertificate(context.Background(), panelCertificateSiteID)
	if err != nil || cert == nil {
		return nil
	}
	if _, _, err := s.helper.CertInfo(cert.CertPath); err != nil {
		return nil
	}
	if _, err := s.helper.ReadCertFile(cert.KeyPath); err != nil {
		return nil
	}

	return cert
}

// panelServerNames lists everything the panel answers on: the panel domain
// first (the vhost is the source of that name, and keeping it in front makes
// the next PanelListener() read the same value back), then the machine
// hostname, localhost and every reachable address.
func panelServerNames(domain string) []string {
	names := make([]string, 0, 8)
	seen := map[string]bool{}
	add := func(name string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		names = append(names, name)
	}
	add(domain)
	if hostname, err := os.Hostname(); err == nil {
		add(hostname)
	}
	add("localhost")
	for _, ip := range panelIPs() {
		add(ip.String())
	}

	return names
}

// panelIPs returns the addresses the panel answers on, so a certificate issued
// here is valid for https://<ip>/ and not only for its hostname.
func panelIPs() []net.IP {
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	ifaces, err := net.Interfaces()
	if err != nil {
		return ips
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			// Link-local and multicast addresses never appear in a URL; they
			// would only clutter the certificate and the server_name line.
			if ipNet.IP.IsUnspecified() || ipNet.IP.IsLinkLocalUnicast() ||
				ipNet.IP.IsLinkLocalMulticast() || ipNet.IP.IsMulticast() {
				continue
			}
			ips = append(ips, ipNet.IP)
		}
	}

	return ips
}

// ensureSelfSignedPanelCert reuses an existing certificate while it is still
// valid for every name and has at least a week left, and regenerates it
// otherwise (a new IP, hostname or panel domain must not keep the old
// certificate alive).
func ensureSelfSignedPanelCert(domain string) (string, string, error) {
	names := panelServerNames(domain)
	if certPEM, err := os.ReadFile(panelSelfSignedCertPath); err == nil {
		if block, _ := pem.Decode(certPEM); block != nil {
			if cert, err := x509.ParseCertificate(block.Bytes); err == nil &&
				time.Until(cert.NotAfter) > 7*24*time.Hour && coversNames(cert, names) {
				if _, err := os.Stat(panelSelfSignedKeyPath); err == nil {
					return panelSelfSignedCertPath, panelSelfSignedKeyPath, nil
				}
			}
		}
	}
	certPEM, keyPEM, err := generateSelfSigned(names)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(panelSelfSignedCertPath), 0o700); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(panelSelfSignedCertPath, certPEM, 0o600); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(panelSelfSignedKeyPath, keyPEM, 0o600); err != nil {
		return "", "", err
	}

	return panelSelfSignedCertPath, panelSelfSignedKeyPath, nil
}

// coversNames reports whether the certificate already lists every name and
// address the panel currently uses.
func coversNames(cert *x509.Certificate, names []string) bool {
	dns := map[string]bool{}
	for _, name := range cert.DNSNames {
		dns[name] = true
	}
	ips := map[string]bool{}
	for _, ip := range cert.IPAddresses {
		ips[ip.String()] = true
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			if !ips[ip.String()] {
				return false
			}
			continue
		}
		if !dns[name] {
			return false
		}
	}

	return true
}

// generateSelfSigned builds a one-year certificate for exactly these names.
func generateSelfSigned(names []string) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}
	commonName := "base200-panel"
	if len(names) > 0 {
		commonName = names[0]
	}
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName, Organization: []string{"Base200 panel"}},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
			continue
		}
		tmpl.DNSNames = append(tmpl.DNSNames, name)
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	return certPEM, keyPEM, nil
}
