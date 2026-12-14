package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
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

// EnsurePanelTLS publishes the panel TLS listener. A certbot certificate for
// the panel domain wins when it exists; otherwise a self-signed certificate
// keeps the panel reachable over https://<ip>/ — the browser warns about an
// untrusted issuer, but the login never travels in clear text and no DNS name
// is required.
func (s *Server) EnsurePanelTLS() error {
	port, domain, err := s.panelListener()
	if err != nil {
		return err
	}
	if port == "443" {
		// The panel already owns :443 with a plain listener; an ssl block for
		// the same port and name cannot coexist with it.
		return nil
	}
	if cert := s.panelCertificate(); cert != nil {
		return s.writeVhost(sites.PanelTLSConfigPath, sites.PanelTLSVhost([]string{domain}, cert.CertPath, cert.KeyPath))
	}
	certPath, keyPath, err := ensureSelfSignedPanelCert(domain)
	if err != nil {
		return err
	}

	return s.writeVhost(sites.PanelTLSConfigPath, sites.PanelTLSVhost(panelServerNames(domain), certPath, keyPath))
}

// panelCertificateSiteID marks the certificates table rows that belong to the
// panel domain instead of a site.
const panelCertificateSiteID int64 = 0

// panelCertificate returns the active certbot certificate of the panel domain,
// but only while its files are still on disk: a row can outlive them (revoked
// outside the panel, deleted /etc/letsencrypt/live) and nginx refuses to start
// with a missing certificate file.
func (s *Server) panelCertificate() *store.Certificate {
	cert, err := s.store.GetSiteCertificate(context.Background(), panelCertificateSiteID)
	if err != nil || cert == nil {
		return nil
	}
	for _, path := range []string{cert.CertPath, cert.KeyPath} {
		if _, err := os.Stat(path); err != nil {
			return nil
		}
	}

	return cert
}

// panelServerNames lists everything the self-signed certificate has to cover:
// the panel hostname, the machine hostname and the addresses the panel may be
// reached on.
func panelServerNames(domain string) []string {
	names := []string{"localhost"}
	if hostname, err := os.Hostname(); err == nil && hostname != "" {
		names = append(names, hostname)
	}
	if domain != "" {
		names = append(names, domain)
	}
	for _, ip := range panelIPs() {
		names = append(names, ip.String())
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
// otherwise (a new IP or hostname must not keep the old certificate alive).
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
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: names[0], Organization: []string{"Base200 panel"}},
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
