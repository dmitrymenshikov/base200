package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// Feature is one per-site web feature with its JSON settings.
type Feature struct {
	SiteID   int64             `json:"site_id"`
	Feature  string            `json:"feature"`
	Enabled  bool              `json:"enabled"`
	Settings map[string]string `json:"settings"`
}

// CronJob is a scheduled command owned by a panel user.
type CronJob struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"user_id"`
	SiteID    int64  `json:"site_id"`
	Schedule  string `json:"schedule"`
	Command   string `json:"command"`
	Enabled   bool   `json:"enabled"`
	CreatedAt string `json:"created_at"`
}

// SetSiteFeature inserts or updates one feature.
func (s *Store) SetSiteFeature(ctx context.Context, siteID int64, feature string, enabled bool, settings map[string]string) error {
	if settings == nil {
		settings = map[string]string{}
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO site_features (site_id, feature, enabled, settings) VALUES (?, ?, ?, ?)
		 ON CONFLICT(site_id, feature) DO UPDATE SET enabled = excluded.enabled, settings = excluded.settings`,
		siteID, feature, boolInt(enabled), string(data))
	return err
}

// ListSiteFeatures returns all feature rows of a site.
func (s *Store) ListSiteFeatures(ctx context.Context, siteID int64) ([]Feature, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT site_id, feature, enabled, settings FROM site_features WHERE site_id = ? ORDER BY feature`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Feature
	for rows.Next() {
		var f Feature
		var enabled int
		var settings string
		if err := rows.Scan(&f.SiteID, &f.Feature, &enabled, &settings); err != nil {
			return nil, err
		}
		f.Enabled = enabled == 1
		if err := json.Unmarshal([]byte(settings), &f.Settings); err != nil {
			f.Settings = map[string]string{}
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// CreateCronJob stores a scheduled command.
func (s *Store) CreateCronJob(ctx context.Context, userID, siteID int64, schedule, command string, enabled bool) (*CronJob, error) {
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO cron_jobs (user_id, site_id, schedule, command, enabled) VALUES (?, ?, ?, ?, ?)`,
		userID, siteID, schedule, command, boolInt(enabled))
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetCronJob(ctx, id)
}

func scanCron(row *sql.Row) (*CronJob, error) {
	var j CronJob
	var enabled int
	err := row.Scan(&j.ID, &j.UserID, &j.SiteID, &j.Schedule, &j.Command, &enabled, &j.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	j.Enabled = enabled == 1
	return &j, nil
}

// GetCronJob returns one job.
func (s *Store) GetCronJob(ctx context.Context, id int64) (*CronJob, error) {
	return scanCron(s.DB.QueryRowContext(ctx,
		`SELECT id, user_id, site_id, schedule, command, enabled, created_at FROM cron_jobs WHERE id = ?`, id))
}

// ListCronJobs returns jobs of one user (0 = all).
func (s *Store) ListCronJobs(ctx context.Context, userID int64) ([]CronJob, error) {
	query := `SELECT id, user_id, site_id, schedule, command, enabled, created_at FROM cron_jobs`
	args := []any{}
	if userID != 0 {
		query += ` WHERE user_id = ?`
		args = append(args, userID)
	}
	query += ` ORDER BY id`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CronJob
	for rows.Next() {
		var j CronJob
		var enabled int
		if err := rows.Scan(&j.ID, &j.UserID, &j.SiteID, &j.Schedule, &j.Command, &enabled, &j.CreatedAt); err != nil {
			return nil, err
		}
		j.Enabled = enabled == 1
		out = append(out, j)
	}
	return out, rows.Err()
}

// UpdateCronJob changes schedule, command, site and enabled flag.
func (s *Store) UpdateCronJob(ctx context.Context, id, siteID int64, schedule, command string, enabled bool) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE cron_jobs SET site_id = ?, schedule = ?, command = ?, enabled = ? WHERE id = ?`,
		siteID, schedule, command, boolInt(enabled), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteCronJob removes a cron job.
func (s *Store) DeleteCronJob(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM cron_jobs WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetSiteCronOwner moves cron jobs attached to a site to its new owner.
func (s *Store) SetSiteCronOwner(ctx context.Context, siteID, userID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE cron_jobs SET user_id = ? WHERE site_id = ?`, userID, siteID)
	return err
}
