package phpversions

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type fakeHelper struct {
	installed []string
	enabled   []string
	removed   []string
}

func (f *fakeHelper) PHPPackages(version, action string, packages []string, _ bool) (string, error) {
	if action == "remove" {
		f.removed = append(f.removed, packages...)
	} else {
		f.installed = append(f.installed, packages...)
	}
	return "ok", nil
}

func (f *fakeHelper) PHPModule(_, module, action string) error {
	if action == "enable" {
		f.enabled = append(f.enabled, module)
	}
	return nil
}

func (f *fakeHelper) PHPModuleScan(string) ([]string, []string, error) {
	return []string{"curl", "mbstring"}, []string{"curl", "mbstring", "gd"}, nil
}

func (f *fakeHelper) PHPFPMReload(string) error { return nil }

func TestPHPJobs(t *testing.T) {
	st := testStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fh := &fakeHelper{}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	jm := jobs.New(st, log)
	RegisterJobs(jm, st, fh, log)
	go jm.Run(ctx)

	job, err := jm.Enqueue(ctx, "php.install", `{"version":"8.3"}`, "test")
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, st, job.ID)

	v, err := st.GetPHPVersion(ctx, "8.3")
	if err != nil || !v.Installed {
		t.Fatalf("version after install: %+v %v", v, err)
	}
	if len(fh.installed) == 0 {
		t.Fatal("no packages were installed")
	}

	job, err = jm.Enqueue(ctx, "php.module.install", `{"version":"8.3","module":"redis"}`, "test")
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, st, job.ID)
	m, err := st.GetPHPModule(ctx, "8.3", "redis")
	if err != nil || !m.Installed || !m.Enabled {
		t.Fatalf("module after install: %+v %v", m, err)
	}

	job, err = jm.Enqueue(ctx, "php.module.remove", `{"version":"8.3","module":"redis"}`, "test")
	if err != nil {
		t.Fatal(err)
	}
	waitForJob(t, st, job.ID)
	if _, err := st.GetPHPModule(ctx, "8.3", "redis"); err == nil {
		t.Fatal("module was not removed")
	}
}

func waitForJob(t *testing.T, st *store.Store, id int64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		job, err := st.GetJob(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status == "done" {
			return
		}
		if job.Status == "failed" {
			t.Fatalf("job %d failed: %s", id, job.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d did not finish", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
