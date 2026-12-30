package backups

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type targetSpec struct {
	Type string
	ID   int64
	Name string
}

// policyTargets resolves the policy's sites and databases into one backup
// target each. Missing objects are skipped so a stale id does not block the
// rest of the policy.
func policyTargets(ctx context.Context, st *store.Store, policy *store.BackupPolicy) ([]targetSpec, error) {
	seen := make(map[string]bool)
	var out []targetSpec
	add := func(kind string, id int64, name string) {
		key := fmt.Sprintf("%s:%d", kind, id)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, targetSpec{Type: kind, ID: id, Name: name})
	}
	for _, id := range policy.SiteIDs {
		site, err := st.GetSiteByID(ctx, id)
		if err != nil {
			continue
		}
		label := strings.TrimSpace(site.Domain)
		if label == "" {
			label = site.Name
		}
		if label == "" {
			label = fmt.Sprintf("site-%d", id)
		}
		add("site", id, label)
	}
	for _, id := range policy.DBIDs {
		db, err := st.GetDatabaseByID(ctx, id)
		if err != nil {
			continue
		}
		if db.Engine != "postgresql" && db.Engine != "mysql" {
			continue
		}
		add("database", id, db.Name)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no backup targets found for policy")
	}
	return out, nil
}

// QueueRun creates one queued backup record per selected site and database and
// enqueues the job that will process them sequentially. The operator sees the
// records in the Backups section immediately, before the worker starts.
func QueueRun(ctx context.Context, st *store.Store, jm *jobs.Manager, policyID int64, createdBy string) (*store.Job, error) {
	policy, err := st.GetBackupPolicy(ctx, policyID)
	if err != nil {
		return nil, err
	}
	targets, err := policyTargets(ctx, st, policy)
	if err != nil {
		return nil, err
	}
	created := make([]*store.Backup, 0, len(targets))
	rollback := func() {
		for _, b := range created {
			_ = st.DeleteBackup(ctx, b.ID)
		}
	}
	ids := make([]int64, 0, len(targets))
	for _, target := range targets {
		b, err := st.CreateQueuedBackup(ctx, policy.ID, "user", target.Name, target.Type, target.ID)
		if err != nil {
			rollback()
			return nil, err
		}
		created = append(created, b)
		ids = append(ids, b.ID)
	}
	payload, _ := json.Marshal(runPayload{PolicyID: policy.ID, BackupIDs: ids})
	var job *store.Job
	if jm != nil && jm.Registered("backup.run") {
		job, err = jm.Enqueue(ctx, "backup.run", string(payload), createdBy)
	} else {
		job, err = st.CreateJob(ctx, "backup.run", string(payload), createdBy)
	}
	if err != nil {
		rollback()
		return nil, err
	}
	return job, nil
}

// QueuePanelBackup creates a queued panel snapshot record and enqueues its job.
func QueuePanelBackup(ctx context.Context, st *store.Store, jm *jobs.Manager, createdBy string) (*store.Job, error) {
	backup, err := st.CreateQueuedBackup(ctx, 0, "panel", "panel", "panel", 0)
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(panelPayload{BackupID: backup.ID})
	var job *store.Job
	if jm != nil && jm.Registered("panel.backup") {
		job, err = jm.Enqueue(ctx, "panel.backup", string(payload), createdBy)
	} else {
		job, err = st.CreateJob(ctx, "panel.backup", string(payload), createdBy)
	}
	if err != nil {
		_ = st.DeleteBackup(ctx, backup.ID)
		return nil, err
	}
	return job, nil
}
