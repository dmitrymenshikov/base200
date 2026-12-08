package jobs

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func TestRecoveredJobsAreNotQueued(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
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
		t.Fatalf("recover = %d, %v", n, err)
	}
	ids, err := st.QueuedJobIDs(ctx)
	if err != nil || len(ids) != 0 {
		t.Fatalf("queued ids after recovery = %+v (%v)", ids, err)
	}
	got, err := st.GetJob(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "failed" {
		t.Fatalf("recovered job status = %q, want failed", got.Status)
	}
}
