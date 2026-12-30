package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// BackupPolicy selects sites and databases owned by a user.
type BackupPolicy struct {
	ID               int64   `json:"id"`
	OwnerID          int64   `json:"owner_id"`
	Name             string  `json:"name"`
	SiteIDs          []int64 `json:"site_ids"`
	DBIDs            []int64 `json:"db_ids"`
	Schedule         string  `json:"schedule"`
	Retention        int     `json:"retention"`
	CompressionLevel int     `json:"compression_level"`
	Format           string  `json:"format"`
	Enabled          bool    `json:"enabled"`
	CreatedAt        string  `json:"created_at"`
}

// Backup is one finished, running or queued archive.
type Backup struct {
	ID         int64  `json:"id"`
	PolicyID   int64  `json:"policy_id"`
	Kind       string `json:"kind"`
	Name       string `json:"name"`
	TargetType string `json:"target_type"`
	TargetID   int64  `json:"target_id"`
	Path       string `json:"path"`
	SizeBytes  int64  `json:"size_bytes"`
	Checksum   string `json:"checksum"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	CreatedAt  string `json:"created_at"`
	FinishedAt string `json:"finished_at"`
}

const backupColumns = `id, policy_id, kind, name, target_type, target_id, path, size_bytes, checksum, status, error, created_at, finished_at`
const backupColumnsAliased = `b.id, b.policy_id, b.kind, b.name, b.target_type, b.target_id, b.path, b.size_bytes, b.checksum, b.status, b.error, b.created_at, b.finished_at`

func scanPolicy(row *sql.Row) (*BackupPolicy, error) {
	var p BackupPolicy
	var sites, dbs string
	var enabled int
	err := row.Scan(&p.ID, &p.OwnerID, &p.Name, &sites, &dbs, &p.Schedule,
		&p.Retention, &p.CompressionLevel, &p.Format, &enabled, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.Enabled = enabled == 1
	_ = json.Unmarshal([]byte(sites), &p.SiteIDs)
	_ = json.Unmarshal([]byte(dbs), &p.DBIDs)
	return &p, nil
}

// CreateBackupPolicy stores a new policy.
func (s *Store) CreateBackupPolicy(ctx context.Context, ownerID int64, name string, siteIDs, dbIDs []int64, schedule string, retention, compressionLevel int, enabled bool) (*BackupPolicy, error) {
	sites, _ := json.Marshal(siteIDs)
	dbs, _ := json.Marshal(dbIDs)
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO backup_policies (owner_id, name, site_ids, db_ids, schedule, retention, compression_level, enabled)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, ownerID, name, string(sites), string(dbs), schedule, retention, compressionLevel, boolInt(enabled))
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetBackupPolicy(ctx, id)
}

// GetBackupPolicy returns one policy.
func (s *Store) GetBackupPolicy(ctx context.Context, id int64) (*BackupPolicy, error) {
	return scanPolicy(s.DB.QueryRowContext(ctx,
		`SELECT id, owner_id, name, site_ids, db_ids, schedule, retention, compression_level, format, enabled, created_at
		 FROM backup_policies WHERE id = ?`, id))
}

// ListBackupPolicies returns policies of a user (0 = all).
func (s *Store) ListBackupPolicies(ctx context.Context, ownerID int64) ([]BackupPolicy, error) {
	query := `SELECT id, owner_id, name, site_ids, db_ids, schedule, retention, compression_level, format, enabled, created_at FROM backup_policies`
	args := []any{}
	if ownerID != 0 {
		query += ` WHERE owner_id = ?`
		args = append(args, ownerID)
	}
	query += ` ORDER BY id`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupPolicy
	for rows.Next() {
		var p BackupPolicy
		var sites, dbs string
		var enabled int
		if err := rows.Scan(&p.ID, &p.OwnerID, &p.Name, &sites, &dbs, &p.Schedule,
			&p.Retention, &p.CompressionLevel, &p.Format, &enabled, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.Enabled = enabled == 1
		_ = json.Unmarshal([]byte(sites), &p.SiteIDs)
		_ = json.Unmarshal([]byte(dbs), &p.DBIDs)
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdateBackupPolicy applies the editable fields of a policy.
func (s *Store) UpdateBackupPolicy(ctx context.Context, id int64, ownerID int64, name string, siteIDs, dbIDs []int64, schedule string, retention, compressionLevel int, enabled bool) (*BackupPolicy, error) {
	sites, _ := json.Marshal(siteIDs)
	dbs, _ := json.Marshal(dbIDs)
	_, err := s.DB.ExecContext(ctx,
		`UPDATE backup_policies SET owner_id = ?, name = ?, site_ids = ?, db_ids = ?, schedule = ?,
		 retention = ?, compression_level = ?, enabled = ? WHERE id = ?`,
		ownerID, name, string(sites), string(dbs), schedule, retention, compressionLevel, boolInt(enabled), id)
	if err != nil {
		return nil, err
	}
	return s.GetBackupPolicy(ctx, id)
}

// DeleteBackupPolicy removes a policy.
func (s *Store) DeleteBackupPolicy(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM backup_policies WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// CreateBackup registers a running backup.
func (s *Store) CreateBackup(ctx context.Context, policyID int64, kind, name, path string) (*Backup, error) {
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO backups (policy_id, kind, name, path) VALUES (?, ?, ?, ?)`,
		policyID, kind, name, path)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetBackup(ctx, id)
}

// CreateQueuedBackup registers one pending backup of a specific site or
// database. The row exists before the worker starts so the operator sees the
// queued status immediately.
func (s *Store) CreateQueuedBackup(ctx context.Context, policyID int64, kind, name, targetType string, targetID int64) (*Backup, error) {
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO backups (policy_id, kind, name, target_type, target_id, status)
		 VALUES (?, ?, ?, ?, ?, 'queued')`,
		policyID, kind, name, targetType, targetID)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetBackup(ctx, id)
}

func scanBackupRow(scan func(...any) error) (*Backup, error) {
	var b Backup
	err := scan(&b.ID, &b.PolicyID, &b.Kind, &b.Name, &b.TargetType, &b.TargetID,
		&b.Path, &b.SizeBytes, &b.Checksum, &b.Status, &b.Error, &b.CreatedAt, &b.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// GetBackup returns one backup.
func (s *Store) GetBackup(ctx context.Context, id int64) (*Backup, error) {
	return scanBackupRow(s.DB.QueryRowContext(ctx,
		`SELECT `+backupColumns+` FROM backups WHERE id = ?`, id).Scan)
}

// ListBackups returns newest backups first (0 = all).
func (s *Store) ListBackups(ctx context.Context, policyID int64) ([]Backup, error) {
	query := `SELECT ` + backupColumns + ` FROM backups`
	args := []any{}
	if policyID != 0 {
		query += ` WHERE policy_id = ?`
		args = append(args, policyID)
	}
	query += ` ORDER BY id DESC LIMIT 100`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Backup
	for rows.Next() {
		b, err := scanBackupRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

// ListBackupsForOwner returns the newest archives produced by the policies of
// one user (policyID 0 = all of that user's policies). Client operators only
// ever see backups of their own policies.
func (s *Store) ListBackupsForOwner(ctx context.Context, ownerID, policyID int64) ([]Backup, error) {
	query := `SELECT ` + backupColumnsAliased + `
		FROM backups b JOIN backup_policies p ON p.id = b.policy_id
		WHERE p.owner_id = ?`
	args := []any{ownerID}
	if policyID != 0 {
		query += ` AND b.policy_id = ?`
		args = append(args, policyID)
	}
	query += ` ORDER BY b.id DESC LIMIT 100`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Backup
	for rows.Next() {
		b, err := scanBackupRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}

// BackupOwner returns the owner of the policy that produced a backup (0 for
// panel snapshots and orphans, which are admin-only).
func (s *Store) BackupOwner(ctx context.Context, backupID int64) (int64, error) {
	var owner int64
	err := s.DB.QueryRowContext(ctx,
		`SELECT COALESCE(p.owner_id, 0) FROM backups b
		 LEFT JOIN backup_policies p ON p.id = b.policy_id WHERE b.id = ?`, backupID).Scan(&owner)
	if err != nil {
		return 0, err
	}
	return owner, nil
}

// StartBackup moves a queued backup to running before work begins.
func (s *Store) StartBackup(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE backups SET status = 'running', error = '', finished_at = '' WHERE id = ?`, id)
	return err
}

// SetBackupPath stores the archive location once it is known.
func (s *Store) SetBackupPath(ctx context.Context, id int64, path string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE backups SET path = ? WHERE id = ?`, path, id)
	return err
}

// FinishBackup records the final state of a backup.
func (s *Store) FinishBackup(ctx context.Context, id int64, size int64, checksum, status, errMsg string) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE backups SET size_bytes = ?, checksum = ?, status = ?, error = ?, finished_at = ?
		 WHERE id = ?`, size, checksum, status, errMsg, nowUTC(), id)
	return err
}

// RecoverInterruptedBackups marks backups left queued or running by a crash or
// restart as failed. Jobs that are still queued re-activate their records when
// they actually start, so nothing stays stuck in an active state.
func (s *Store) RecoverInterruptedBackups(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE backups SET status = 'failed', error = ?, finished_at = ?
		 WHERE status IN ('queued', 'running')`, "interrupted by daemon restart", nowUTC())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// BackupForPrune is the minimum data needed to rotate old archives.
type BackupForPrune struct {
	ID   int64
	Path string
}

// ListBackupsForPrune returns all archives of a policy, newest first.
func (s *Store) ListBackupsForPrune(ctx context.Context, policyID int64) ([]BackupForPrune, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, path FROM backups WHERE policy_id = ? ORDER BY id DESC`, policyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupForPrune
	for rows.Next() {
		var item BackupForPrune
		if err := rows.Scan(&item.ID, &item.Path); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListBackupsForPruneTarget returns finished archives of one target within a
// policy, newest first, so retention is applied per site and per database.
func (s *Store) ListBackupsForPruneTarget(ctx context.Context, policyID int64, targetType string, targetID int64) ([]BackupForPrune, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, path FROM backups
		 WHERE policy_id = ? AND target_type = ? AND target_id = ? AND status = 'done' AND path != ''
		 ORDER BY id DESC`, policyID, targetType, targetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BackupForPrune
	for rows.Next() {
		var item BackupForPrune
		if err := rows.Scan(&item.ID, &item.Path); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// DeleteBackup removes an archive record after its file was removed.
func (s *Store) DeleteBackup(ctx context.Context, id int64) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM backups WHERE id = ?`, id)
	return err
}

// ListPolicyBackups returns every archive of a policy without the UI limit.
func (s *Store) ListPolicyBackups(ctx context.Context, policyID int64) ([]Backup, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+backupColumns+` FROM backups WHERE policy_id = ? ORDER BY id DESC`, policyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Backup
	for rows.Next() {
		b, err := scanBackupRow(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *b)
	}
	return out, rows.Err()
}
