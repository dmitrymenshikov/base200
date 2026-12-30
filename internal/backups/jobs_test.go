package backups

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/auth"
	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type fakeCreate struct {
	kind, name, sites, dumps string
	level                    int
}

type fakeBackupHelper struct {
	mu      sync.Mutex
	creates []fakeCreate
	dumps   []string
}

func (f *fakeBackupHelper) BackupCreate(kind, name, sites, dumps string, level int) (string, int64, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, fakeCreate{kind, name, sites, dumps, level})
	return fmt.Sprintf("/var/lib/base200/backups/%s/%d/data.tar.gz", name, len(f.creates)), 42, "sum", nil
}
func (f *fakeBackupHelper) BackupRestore(string, string) ([]string, error) { return nil, nil }
func (f *fakeBackupHelper) BackupDelete(string) error                      { return nil }
func (f *fakeBackupHelper) RemovePath(string, bool) error                  { return nil }
func (f *fakeBackupHelper) DatabaseDump(database, _, path string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dumps = append(f.dumps, database)
	return path, nil
}
func (f *fakeBackupHelper) DatabaseRestore(string, string, string) error { return nil }

func waitForJobDone(t *testing.T, st *store.Store, id int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		j, err := st.GetJob(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if j.Status == "done" {
			return
		}
		if j.Status == "failed" {
			t.Fatalf("job %d failed: %s", id, j.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d did not finish", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPerTargetBackupRun(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "backups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, err := st.CreateUser(ctx, "bob", "", hash, "user")
	if err != nil {
		t.Fatal(err)
	}
	site, err := st.CreateSite(ctx, "demo", "demo.example", nil,
		"/var/www/users/bob/sites/demo", "php", "8.4", "index.php", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	db, err := st.CreateDatabase(ctx, "demo_db", "mysql", u.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := st.CreateBackupPolicy(ctx, u.ID, "daily",
		[]int64{site.ID}, []int64{db.ID}, "0 3 * * *", 7, 3, true)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	jm := jobs.New(st, log)
	fh := &fakeBackupHelper{}
	RegisterJobs(jm, st, fh, log)

	job, err := QueueRun(ctx, st, jm, policy.ID, "test")
	if err != nil {
		t.Fatal(err)
	}
	list, err := st.ListBackups(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("queued backups = %+v", list)
	}
	for _, b := range list {
		if b.Status != "queued" {
			t.Fatalf("initial backup status = %q, want queued", b.Status)
		}
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go jm.Run(runCtx)
	waitForJobDone(t, st, job.ID)

	list, err = st.ListBackups(ctx, policy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("finished backups = %+v", list)
	}
	paths := map[string]bool{}
	for _, b := range list {
		if b.Status != "done" || b.Path == "" || b.SizeBytes != 42 || b.Checksum != "sum" {
			t.Fatalf("finished backup = %+v", b)
		}
		paths[b.Path] = true
	}
	if len(paths) != 2 {
		t.Fatalf("archives must be separate: %+v", list)
	}
	if len(fh.creates) != 2 {
		t.Fatalf("BackupCreate calls = %+v", fh.creates)
	}
	for _, c := range fh.creates {
		if c.name == fmt.Sprintf("policy-%d-site-%d", policy.ID, site.ID) {
			if c.sites == "" || c.dumps != "" {
				t.Fatalf("site archive args = %+v", c)
			}
		} else if c.name == fmt.Sprintf("policy-%d-db-%d", policy.ID, db.ID) {
			if c.sites != "" || c.dumps == "" {
				t.Fatalf("database archive args = %+v", c)
			}
		} else {
			t.Fatalf("unexpected archive name %q", c.name)
		}
	}
	if len(fh.dumps) != 1 || fh.dumps[0] != "demo_db" {
		t.Fatalf("database dumps = %+v", fh.dumps)
	}
}
