// Package backups implements backup jobs and the built-in scheduler.
package backups

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// Helper is the privileged subset needed for archives.
type Helper interface {
	BackupCreate(kind, name, sites, dumps string, compressionLevel int) (string, int64, string, error)
	BackupRestore(kind, path string) ([]string, error)
	BackupDelete(path string) error
	RemovePath(path string, recursive bool) error
	DatabaseDump(database, engine, path string) (string, error)
	DatabaseRestore(database, engine, path string) error
}

var dbDumpNameRe = regexp.MustCompile(`^db-([A-Za-z0-9_]{1,63})-[0-9]+\.sql$`)

type runPayload struct {
	PolicyID  int64   `json:"policy_id"`
	BackupIDs []int64 `json:"backup_ids,omitempty"`
}

type panelPayload struct {
	BackupID int64 `json:"backup_id"`
}

type restorePayload struct {
	BackupID int64  `json:"backup_id"`
	Kind     string `json:"kind"`
}

// currentSiteNames lists existing site directories as potential pre-restore
// backup targets. An empty "sites" parameter makes the helper reject the
// request as "no sites selected", so it must be filled explicitly here.
func currentSiteNames() []string {
	var names []string
	seen := map[string]bool{}
	add := func(item string) {
		if seen[item] || helper.ValidateBackupTarget(item) != nil {
			return
		}
		seen[item] = true
		names = append(names, item)
	}
	// Modern layout: /var/www/users/<owner>/sites/<site>.
	users, _ := filepath.Glob("/var/www/users/*/sites/*")
	for _, path := range users {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			add(filepath.ToSlash(strings.TrimPrefix(path, "/var/www/")))
		}
	}
	// Legacy top-level site directories are still valid backup targets.
	entries, err := os.ReadDir("/var/www")
	if err != nil {
		return names
	}
	for _, entry := range entries {
		if entry.IsDir() {
			add(entry.Name())
		}
	}
	return names
}

// rotateBackups keeps the configured number of archives per policy target and
// removes older ones, both files and database rows.
func rotateBackups(ctx context.Context, st *store.Store, h Helper, log *slog.Logger, policyID int64, targetType string, targetID int64, keep int) {
	if keep < 1 {
		keep = 7
	}
	list, err := st.ListBackupsForPruneTarget(ctx, policyID, targetType, targetID)
	if err != nil {
		log.Warn("backup rotation: cannot list archives", "policy", policyID, "target", targetType, "target_id", targetID, "error", err)
		return
	}
	if len(list) <= keep {
		return
	}
	for _, old := range list[keep:] {
		if old.Path != "" {
			if err := h.BackupDelete(old.Path); err != nil {
				log.Warn("backup rotation: cannot remove archive", "id", old.ID, "error", err)
				continue
			}
		}
		if err := st.DeleteBackup(ctx, old.ID); err != nil {
			log.Warn("backup rotation: cannot remove record", "id", old.ID, "error", err)
		} else {
			log.Info("backup rotated out", "id", old.ID)
		}
	}
}

func runTargetBackup(ctx context.Context, st *store.Store, h Helper, policy *store.BackupPolicy, backup *store.Backup) (string, int64, string, error) {
	switch backup.TargetType {
	case "site":
		site, err := st.GetSiteByID(ctx, backup.TargetID)
		if err != nil {
			return "", 0, "", fmt.Errorf("site not found: %w", err)
		}
		// The helper archives paths relative to /var/www. Sites live in
		// their owner's home, so a bare slug would point to a directory
		// that no longer exists.
		target := strings.TrimPrefix(filepath.Clean(site.Root), "/var/www/")
		if err := helper.ValidateBackupTarget(target); err != nil {
			return "", 0, "", err
		}
		archiveName := fmt.Sprintf("policy-%d-site-%d", policy.ID, backup.TargetID)
		return h.BackupCreate("sites", archiveName, target, "", policy.CompressionLevel)
	case "database":
		db, err := st.GetDatabaseByID(ctx, backup.TargetID)
		if err != nil {
			return "", 0, "", fmt.Errorf("database not found: %w", err)
		}
		if db.Engine != "postgresql" && db.Engine != "mysql" {
			return "", 0, "", fmt.Errorf("unsupported database engine %q", db.Engine)
		}
		dump := fmt.Sprintf("/var/lib/base200/backups/db-%s-%d.sql", db.Name, time.Now().UnixNano())
		defer func() { _ = h.RemovePath(dump, false) }()
		if _, err := h.DatabaseDump(db.Name, db.Engine, dump); err != nil {
			return "", 0, "", err
		}
		archiveName := fmt.Sprintf("policy-%d-db-%d", policy.ID, backup.TargetID)
		return h.BackupCreate("sites", archiveName, "", dump, policy.CompressionLevel)
	default:
		return "", 0, "", fmt.Errorf("backup target type %q is not supported", backup.TargetType)
	}
}

// preRestoreSnapshot saves the current state of the target being restored
// before overwriting it. Legacy combined archives keep the old all-sites
// snapshot because their member list is not known from metadata alone.
func preRestoreSnapshot(ctx context.Context, st *store.Store, h Helper, log *slog.Logger, backup *store.Backup) {
	switch backup.TargetType {
	case "site":
		site, err := st.GetSiteByID(ctx, backup.TargetID)
		if err != nil {
			log.Warn("pre-restore snapshot skipped: site not found", "site", backup.TargetID, "error", err)
			return
		}
		target := strings.TrimPrefix(filepath.Clean(site.Root), "/var/www/")
		if err := helper.ValidateBackupTarget(target); err != nil {
			log.Warn("pre-restore snapshot skipped: invalid site path", "site", backup.TargetID, "error", err)
			return
		}
		if _, _, _, err := h.BackupCreate("sites", "pre-restore", target, "", 3); err != nil {
			log.Warn("pre-restore snapshot failed", "site", backup.TargetID, "error", err)
		} else {
			log.Info("pre-restore snapshot created", "site", backup.TargetID)
		}
	case "database":
		db, err := st.GetDatabaseByID(ctx, backup.TargetID)
		if err != nil {
			log.Warn("pre-restore snapshot skipped: database not found", "database", backup.TargetID, "error", err)
			return
		}
		if db.Engine != "postgresql" && db.Engine != "mysql" {
			return
		}
		dump := fmt.Sprintf("/var/lib/base200/backups/db-%s-%d.sql", db.Name, time.Now().UnixNano())
		defer func() { _ = h.RemovePath(dump, false) }()
		if _, err := h.DatabaseDump(db.Name, db.Engine, dump); err != nil {
			log.Warn("pre-restore snapshot dump failed", "database", db.Name, "error", err)
			return
		}
		if _, _, _, err := h.BackupCreate("sites", "pre-restore", "", dump, 3); err != nil {
			log.Warn("pre-restore snapshot failed", "database", db.Name, "error", err)
		} else {
			log.Info("pre-restore snapshot created", "database", db.Name)
		}
	case "panel":
		// Panel restore is not supported from the live daemon.
	default:
		if names := currentSiteNames(); len(names) > 0 {
			if _, _, _, err := h.BackupCreate("sites", "pre-restore", strings.Join(names, ","), "", 3); err == nil {
				log.Info("pre-restore snapshot created", "sites", len(names))
			} else {
				log.Warn("pre-restore snapshot failed", "error", err)
			}
		}
	}
}

// RegisterJobs wires backup creation/restoration into the queue.
func RegisterJobs(jm *jobs.Manager, st *store.Store, h Helper, log *slog.Logger) {
	jm.Register("backup.run", func(ctx context.Context, payload string) (result string, retErr error) {
		var p runPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		var backups []*store.Backup
		if len(p.BackupIDs) > 0 {
			for _, id := range p.BackupIDs {
				b, err := st.GetBackup(ctx, id)
				if errors.Is(err, store.ErrNotFound) {
					continue
				}
				if err != nil {
					return "", err
				}
				backups = append(backups, b)
			}
		}
		// Never leave records stuck in queued/running when the job aborts
		// early (deleted policy, helper failure, timeout).
		defer func() {
			if retErr == nil {
				return
			}
			ids := p.BackupIDs
			if len(ids) == 0 {
				for _, b := range backups {
					ids = append(ids, b.ID)
				}
			}
			for _, id := range ids {
				cur, err := st.GetBackup(ctx, id)
				if err != nil {
					continue
				}
				if cur.Status == "queued" || cur.Status == "running" {
					_ = st.FinishBackup(ctx, id, 0, "", "failed", retErr.Error())
				}
			}
		}()

		policy, err := st.GetBackupPolicy(ctx, p.PolicyID)
		if err != nil {
			return "", err
		}
		if len(p.BackupIDs) == 0 {
			// Backward compatibility for jobs queued by an older version:
			// create the per-target records right before processing them.
			targets, err := policyTargets(ctx, st, policy)
			if err != nil {
				return "", err
			}
			for _, target := range targets {
				b, err := st.CreateQueuedBackup(ctx, policy.ID, "user", target.Name, target.Type, target.ID)
				if err != nil {
					return "", err
				}
				backups = append(backups, b)
			}
		}
		if len(backups) == 0 {
			return "", fmt.Errorf("no backup targets found for policy")
		}
		var failures []string
		var results []string
		for i, backup := range backups {
			jobs.Progress(ctx, st, fmt.Sprintf("%s (%d/%d)", backup.Name, i+1, len(backups)))
			if err := st.StartBackup(ctx, backup.ID); err != nil {
				failures = append(failures, fmt.Sprintf("%s: %v", backup.Name, err))
				continue
			}
			path, size, checksum, err := runTargetBackup(ctx, st, h, policy, backup)
			if err != nil {
				_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
				failures = append(failures, fmt.Sprintf("%s: %v", backup.Name, err))
				continue
			}
			if err := st.SetBackupPath(ctx, backup.ID, path); err != nil {
				_ = h.BackupDelete(path)
				_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
				failures = append(failures, fmt.Sprintf("%s: %v", backup.Name, err))
				continue
			}
			if err := st.FinishBackup(ctx, backup.ID, size, checksum, "done", ""); err != nil {
				_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
				failures = append(failures, fmt.Sprintf("%s: %v", backup.Name, err))
				continue
			}
			rotateBackups(ctx, st, h, log, policy.ID, backup.TargetType, backup.TargetID, policy.Retention)
			results = append(results, fmt.Sprintf("%s: %s", backup.Name, path))
			log.Info("backup created", "policy", policy.Name, "id", backup.ID,
				"target", backup.TargetType, "target_id", backup.TargetID,
				"compression", policy.CompressionLevel)
		}
		result = strings.Join(results, "\n")
		if len(failures) > 0 {
			return result, fmt.Errorf("%s", strings.Join(failures, "; "))
		}
		return result, nil
	})

	jm.Register("backup.restore", func(ctx context.Context, payload string) (string, error) {
		var p restorePayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		backup, err := st.GetBackup(ctx, p.BackupID)
		if err != nil {
			return "", err
		}
		jobs.Progress(ctx, st, "Подготовка к восстановлению")
		preRestoreSnapshot(ctx, st, h, log, backup)
		jobs.Progress(ctx, st, "Восстановление из архива")
		dumps, err := h.BackupRestore("sites", backup.Path)
		if err != nil {
			return "", err
		}
		restoredDBs := make([]string, 0, len(dumps))
		for _, dump := range dumps {
			base := filepath.Base(dump)
			m := dbDumpNameRe.FindStringSubmatch(base)
			if m == nil {
				_ = h.RemovePath(dump, false)
				log.Warn("backup restore: skipping unknown dump file", "file", base)
				continue
			}
			db, err := st.GetDatabaseByName(ctx, m[1])
			if err != nil {
				_ = h.RemovePath(dump, false)
				log.Warn("backup restore: database not found", "name", m[1], "error", err)
				continue
			}
			if err := h.DatabaseRestore(db.Name, db.Engine, dump); err != nil {
				_ = h.RemovePath(dump, false)
				return "", fmt.Errorf("restore database %s: %w", db.Name, err)
			}
			_ = h.RemovePath(dump, false)
			restoredDBs = append(restoredDBs, db.Name)
		}
		log.Info("backup restored", "id", backup.ID, "target", backup.TargetType, "databases", len(restoredDBs))
		result := backup.Path
		if len(restoredDBs) > 0 {
			result += " | restored databases: " + strings.Join(restoredDBs, ",")
		}
		return result, nil
	})

	jm.Register("panel.backup", func(ctx context.Context, payload string) (string, error) {
		var p panelPayload
		if strings.TrimSpace(payload) != "" && strings.TrimSpace(payload) != "{}" {
			if err := json.Unmarshal([]byte(payload), &p); err != nil {
				return "", err
			}
		}
		var backup *store.Backup
		var err error
		if p.BackupID > 0 {
			backup, err = st.GetBackup(ctx, p.BackupID)
			if err != nil {
				return "", err
			}
		} else {
			backup, err = st.CreateQueuedBackup(ctx, 0, "panel", "panel", "panel", 0)
			if err != nil {
				return "", err
			}
		}
		if err := st.StartBackup(ctx, backup.ID); err != nil {
			return "", err
		}
		jobs.Progress(ctx, st, "Снимок панели")
		path, size, checksum, err := h.BackupCreate("panel", "panel", "", "", 3)
		if err != nil {
			_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
			return "", err
		}
		if err := st.SetBackupPath(ctx, backup.ID, path); err != nil {
			_ = h.BackupDelete(path)
			_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
			return "", err
		}
		if err := st.FinishBackup(ctx, backup.ID, size, checksum, "done", ""); err != nil {
			return "", err
		}
		return path, nil
	})

	// panel.restore is deliberately not registered: extracting an archive
	// over the live core database from inside base200d can corrupt the state
	// the daemon itself is using. Panel restores are an offline host operation.
}
