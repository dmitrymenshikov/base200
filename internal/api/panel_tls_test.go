package api

import (
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"
)

// The self-signed panel certificate is what makes https://<ip>/ work without
// any DNS name: it has to list the addresses, not only the hostname.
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
