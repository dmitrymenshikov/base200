package store

import (
	"context"
	"database/sql"
	"errors"
)

// SiteWorker is one long-running worker daemon belonging to a site.
type SiteWorker struct {
	ID        int64  `json:"id"`
	SiteID    int64  `json:"site_id"`
	Name      string `json:"name"`
	Command   string `json:"command"`
	Unit      string `json:"unit"`
	Status    string `json:"status,omitempty"`
	Active    bool   `json:"active"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

const workerColumns = `id, site_id, name, command, unit, created_at, updated_at`

func scanWorker(row *sql.Row) (*SiteWorker, error) {
	var w SiteWorker
	err := row.Scan(&w.ID, &w.SiteID, &w.Name, &w.Command, &w.Unit, &w.CreatedAt, &w.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// ListSiteWorkers returns all workers of one site.
func (s *Store) ListSiteWorkers(ctx context.Context, siteID int64) ([]SiteWorker, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT `+workerColumns+` FROM site_workers WHERE site_id = ? ORDER BY name`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SiteWorker
	for rows.Next() {
		var w SiteWorker
		if err := rows.Scan(&w.ID, &w.SiteID, &w.Name, &w.Command, &w.Unit, &w.CreatedAt, &w.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// GetSiteWorker returns one worker scoped to its site.
func (s *Store) GetSiteWorker(ctx context.Context, siteID, workerID int64) (*SiteWorker, error) {
	return scanWorker(s.DB.QueryRowContext(ctx,
		`SELECT `+workerColumns+` FROM site_workers WHERE id = ? AND site_id = ?`, workerID, siteID))
}

// CreateSiteWorker inserts a worker row.
func (s *Store) CreateSiteWorker(ctx context.Context, siteID int64, name, command, unit string) (*SiteWorker, error) {
	now := nowUTC()
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO site_workers (site_id, name, command, unit, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)`, siteID, name, command, unit, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetSiteWorker(ctx, siteID, id)
}

// DeleteSiteWorker removes a worker row.
func (s *Store) DeleteSiteWorker(ctx context.Context, siteID, workerID int64) error {
	res, err := s.DB.ExecContext(ctx,
		`DELETE FROM site_workers WHERE id = ? AND site_id = ?`, workerID, siteID)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
