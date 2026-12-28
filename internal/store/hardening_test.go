package store

import (
	"context"
	"strings"
	"testing"
)

func TestWALPragmas(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	var mode string
	if err := st.DB.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(mode, "wal") {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}
	var sync int
	if err := st.DB.QueryRowContext(ctx, "PRAGMA synchronous").Scan(&sync); err != nil {
		t.Fatal(err)
	}
	if sync != 1 {
		t.Fatalf("synchronous = %d, want 1 (NORMAL)", sync)
	}
	var timeout int
	if err := st.DB.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&timeout); err != nil {
		t.Fatal(err)
	}
	if timeout != 5000 {
		t.Fatalf("busy_timeout = %d, want 5000", timeout)
	}
}

func TestSanitizeAuditPayload(t *testing.T) {
	in := `{"token_id":7,"password":"hunter2","features":{"basic_auth":{"password":"secret","user":"admin"}},"nested":[{"api_key":"key123"}]}`
	out := SanitizeAuditPayload(in)
	if out == in {
		t.Fatal("payload was not sanitized")
	}
	for _, secret := range []string{"hunter2", "secret", "key123"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked into %s", secret, out)
		}
	}
	if !strings.Contains(out, `"token_id":7`) {
		t.Fatalf("identifier was redacted: %s", out)
	}
	if !strings.Contains(out, `"user":"admin"`) {
		t.Fatalf("safe field was changed: %s", out)
	}
	if got := SanitizeAuditPayload("not json"); got != "not json" {
		t.Fatalf("non-JSON payload = %q", got)
	}
}

func TestRecoverRunningJobs(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	job, err := st.CreateJob(ctx, "system.echo", `{}`, "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetJobStatus(ctx, job.ID, "running", "", ""); err != nil {
		t.Fatal(err)
	}
	n, err := st.RecoverRunningJobs(ctx)
	if err != nil || n != 1 {
		t.Fatalf("recover = %d, %v; want 1, nil", n, err)
	}
	got, err := st.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" || !strings.Contains(got.Error, "interrupted") {
		t.Fatalf("recovered job = %+v", got)
	}
	if n, err := st.RecoverRunningJobs(ctx); err != nil || n != 0 {
		t.Fatalf("second recover = %d, %v", n, err)
	}
}

func TestAuditStoresSanitizedPayload(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	if err := st.AddAudit(ctx, "admin", "user.create", "user:bob", "127.0.0.1",
		`{"password":"hunter2"}`); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListAudit(ctx, 10, 0)
	if err != nil || len(events) != 1 {
		t.Fatalf("audit events = %+v (%v)", events, err)
	}
	if strings.Contains(events[0].Payload, "hunter2") || !strings.Contains(events[0].Payload, "***") {
		t.Fatalf("stored payload = %s", events[0].Payload)
	}
}
