package store

import (
	"context"
	"strconv"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/auth"
)

func TestBackups(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, _ := st.CreateUser(ctx, "bob", "", hash, "user")
	p, err := st.CreateBackupPolicy(ctx, u.ID, "daily", []int64{1}, nil, "0 3 * * *", 7, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enabled || len(p.SiteIDs) != 1 || p.CompressionLevel != 3 || p.Retention != 7 {
		t.Fatalf("policy = %+v", p)
	}
	list, _ := st.ListBackupPolicies(ctx, u.ID)
	if len(list) != 1 {
		t.Fatalf("policies = %+v", list)
	}
	b, err := st.CreateBackup(ctx, p.ID, "user", "daily", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishBackup(ctx, b.ID, 123, "abc", "done", ""); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetBackup(ctx, b.ID)
	if got.Status != "done" || got.SizeBytes != 123 || got.Checksum != "abc" {
		t.Fatalf("backup = %+v", got)
	}
	if backups, _ := st.ListBackups(ctx, p.ID); len(backups) != 1 {
		t.Fatalf("backups = %+v", backups)
	}
	if err := st.DeleteBackupPolicy(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
}

func TestBackupPolicyUpdateAndRotation(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, _ := st.CreateUser(ctx, "bob", "", hash, "user")
	p, err := st.CreateBackupPolicy(ctx, u.ID, "daily", nil, nil, "0 3 * * *", 7, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := st.UpdateBackupPolicy(ctx, p.ID, u.ID, "nightly", []int64{1}, []int64{2}, "0 4 * * *", 2, 9, false)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "nightly" || updated.Retention != 2 || updated.CompressionLevel != 9 || updated.Enabled {
		t.Fatalf("updated policy = %+v", updated)
	}
	for i := 0; i < 3; i++ {
		item, err := st.CreateBackup(ctx, p.ID, "user", "nightly", "/var/lib/base200/backups/nightly/"+strconv.Itoa(i)+"/data.tar.gz")
		if err != nil {
			t.Fatal(err)
		}
		if err := st.FinishBackup(ctx, item.ID, 10, "sum", "done", ""); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := st.ListBackupsForPrune(ctx, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].Path == "" {
		t.Fatalf("prune rows = %+v", rows)
	}
	if err := st.DeleteBackup(ctx, rows[2].ID); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.ListBackupsForPrune(ctx, p.ID); len(left) != 2 {
		t.Fatalf("after pruning = %+v", left)
	}
}

func TestQueuedBackupTargetsAndRecovery(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, _ := st.CreateUser(ctx, "bob", "", hash, "user")
	p, err := st.CreateBackupPolicy(ctx, u.ID, "daily", []int64{1}, []int64{2}, "0 3 * * *", 2, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := st.CreateQueuedBackup(ctx, p.ID, "user", "example.com", "site", 1)
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != "queued" || b.TargetType != "site" || b.TargetID != 1 {
		t.Fatalf("queued backup = %+v", b)
	}
	if err := st.StartBackup(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetBackup(ctx, b.ID)
	if got.Status != "running" {
		t.Fatalf("status = %q, want running", got.Status)
	}
	if err := st.SetBackupPath(ctx, b.ID, "/var/lib/base200/backups/p1/1/data.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := st.FinishBackup(ctx, b.ID, 10, "sum", "done", ""); err != nil {
		t.Fatal(err)
	}
	rows, err := st.ListBackupsForPruneTarget(ctx, p.ID, "site", 1)
	if err != nil || len(rows) != 1 || rows[0].Path == "" {
		t.Fatalf("prune target rows = %+v, %v", rows, err)
	}
	other, err := st.CreateQueuedBackup(ctx, p.ID, "user", "db", "database", 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.RecoverInterruptedBackups(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetBackup(ctx, other.ID)
	if got.Status != "failed" || got.Error == "" {
		t.Fatalf("recovered backup = %+v", got)
	}
}
