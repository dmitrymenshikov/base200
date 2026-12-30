// Package backups implements backup jobs and the built-in scheduler.
package backups

import (
	"context"
	"encoding/json"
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
	PolicyID int64 `json:"policy_id"`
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

// rotateBackups keeps the configured number of archives (retention) and
// removes older ones, both files and database rows.
func rotateBackups(ctx context.Context, st *store.Store, h Helper, log *slog.Logger, policyID int64, keep int) {
	if keep < 1 {
		keep = 7
	}
	list, err := st.ListBackupsForPrune(ctx, policyID)
	if err != nil {
		log.Warn("backup rotation: cannot list archives", "policy", policyID, "error", err)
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

// RegisterJobs wires backup creation/restoration into the queue.
func RegisterJobs(jm *jobs.Manager, st *store.Store, h Helper, log *slog.Logger) {
	jm.Register("backup.run", func(ctx context.Context, payload string) (string, error) {
		var p runPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		policy, err := st.GetBackupPolicy(ctx, p.PolicyID)
		if err != nil {
			return "", err
		}
		var names []string
		for _, id := range policy.SiteIDs {
			site, err := st.GetSiteByID(ctx, id)
			if err != nil {
				continue
			}
			// The helper archives paths relative to /var/www. Sites live in
			// their owner's home, so a bare slug would point to a directory
			// that no longer exists and fail the whole backup job.
			target := strings.TrimPrefix(filepath.Clean(site.Root), "/var/www/")
			if helper.ValidateBackupTarget(target) == nil {
				names = append(names, target)
			}
		}
		// FR-15.6: db_ids are real targets now. A dump failure fails the whole
		// policy instead of silently producing an incomplete archive.
		var dumps []string
		defer func() {
			// The dumps are part of the archive only on success; never leave
			// plain SQL files behind after failures either.
			for _, dump := range dumps {
				_ = h.RemovePath(dump, false)
			}
		}()
		for _, id := range policy.DBIDs {
			db, err := st.GetDatabaseByID(ctx, id)
			if err != nil {
				return "", err
			}
			if db.Engine != "postgresql" && db.Engine != "mysql" {
				continue
			}
			path := fmt.Sprintf("/var/lib/base200/backups/db-%s-%d.sql", db.Name, time.Now().UnixNano())
			if _, err := h.DatabaseDump(db.Name, db.Engine, path); err != nil {
				return "", err
			}
			dumps = append(dumps, path)
		}
		backup, err := st.CreateBackup(ctx, policy.ID, "user", policy.Name, "")
		if err != nil {
			return "", err
		}
		// Archive directory names are validated as ASCII by the helper; use the
		// stable policy id instead of the human-readable (possibly Cyrillic)
		// policy name.
		archiveName := fmt.Sprintf("policy-%d", policy.ID)
		path, size, checksum, err := h.BackupCreate("sites", archiveName, strings.Join(names, ","), strings.Join(dumps, ","), policy.CompressionLevel)
		if err != nil {
			_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
			return "", err
		}
		if err := st.FinishBackup(ctx, backup.ID, size, checksum, "done", ""); err != nil {
			return "", err
		}
		if _, err := st.DB.ExecContext(ctx, `UPDATE backups SET path = ? WHERE id = ?`, path, backup.ID); err != nil {
			return "", err
		}
		rotateBackups(ctx, st, h, log, policy.ID, policy.Retention)
		log.Info("backup created", "policy", policy.Name, "id", backup.ID, "dumps", len(dumps),
			"compression", policy.CompressionLevel)
		result := path
		if len(dumps) > 0 {
			result += " | databases: " + strings.Join(dumps, ",")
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
		if names := currentSiteNames(); len(names) > 0 {
			if _, _, _, err := h.BackupCreate("sites", "pre-restore", strings.Join(names, ","), "", 3); err == nil {
				log.Info("pre-restore snapshot created", "sites", len(names))
			} else {
				log.Warn("pre-restore snapshot failed", "error", err)
			}
		}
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
		log.Info("backup restored", "id", backup.ID, "databases", len(restoredDBs))
		result := backup.Path
		if len(restoredDBs) > 0 {
			result += " | restored databases: " + strings.Join(restoredDBs, ",")
		}
		return result, nil
	})

	jm.Register("panel.backup", func(ctx context.Context, _ string) (string, error) {
		backup, err := st.CreateBackup(ctx, 0, "panel", "panel", "")
		if err != nil {
			return "", err
		}
		path, size, checksum, err := h.BackupCreate("panel", "panel", "", "", 3)
		if err != nil {
			_ = st.FinishBackup(ctx, backup.ID, 0, "", "failed", err.Error())
			return "", err
		}
		if err := st.FinishBackup(ctx, backup.ID, size, checksum, "done", ""); err != nil {
			return "", err
		}
		if _, err := st.DB.ExecContext(ctx, `UPDATE backups SET path = ? WHERE id = ?`, path, backup.ID); err != nil {
			return "", err
		}
		return path, nil
	})

	// panel.restore is deliberately not registered: extracting an archive
	// over the live core database from inside base200d can corrupt the state
	// the daemon itself is using. Panel restores are an offline host operation.
}
