package store

import (
	"context"
	"testing"
)

func TestCertificates(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	c, err := st.CreateCertificate(ctx, 0, []string{"panel.example.com"},
		"/etc/letsencrypt/live/panel.example.com/fullchain.pem",
		"/etc/letsencrypt/live/panel.example.com/privkey.pem",
		"2027-01-01T00:00:00Z", "Fake CA")
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.GetSiteCertificate(ctx, 0)
	if err != nil || got.ID != c.ID || len(got.Domains) != 1 {
		t.Fatalf("cert = %+v err=%v", got, err)
	}
	if err := st.TouchCertificateRenewal(ctx, c.ID, "2028-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetCertificate(ctx, c.ID)
	if got.RenewedAt == "" || got.ExpiresAt != "2028-01-01T00:00:00Z" {
		t.Fatalf("renewal = %+v", got)
	}
	if err := st.RevokeCertificate(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetSiteCertificate(ctx, 0); err == nil {
		t.Fatal("revoked cert still active")
	}
}
