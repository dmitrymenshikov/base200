package store

import (
	"context"
	"database/sql"
	"errors"
)

// SetUserSites replaces the sites a user owns with the given list.
func (s *Store) SetUserSites(ctx context.Context, userID int64, siteIDs []int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_sites WHERE user_id = ?`, userID); err != nil {
		return err
	}
	for _, siteID := range siteIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO user_sites (user_id, site_id) VALUES (?, ?)`, userID, siteID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UserSiteIDs returns the ids of sites owned by a user.
func (s *Store) UserSiteIDs(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT site_id FROM user_sites WHERE user_id = ? ORDER BY site_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SiteOwnerIDs returns the ids of users owning a site.
func (s *Store) SiteOwnerIDs(ctx context.Context, siteID int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT user_id FROM user_sites WHERE site_id = ? ORDER BY user_id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SetSiteOwners replaces all owners of a site (used by the create wizard).
func (s *Store) SetSiteOwners(ctx context.Context, siteID int64, userIDs []int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM user_sites WHERE site_id = ?`, siteID); err != nil {
		return err
	}
	for _, userID := range userIDs {
		if _, err := tx.ExecContext(ctx,
			`INSERT OR IGNORE INTO user_sites (user_id, site_id) VALUES (?, ?)`, userID, siteID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// UserOwnsSite reports whether a user may see a site.
func (s *Store) UserOwnsSite(ctx context.Context, userID, siteID int64) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM user_sites WHERE user_id = ? AND site_id = ?`, userID, siteID).Scan(&n)
	return n > 0, err
}

// CreateSFTPAccount stores a new SFTP grant. siteID = 0 means "all sites".
func (s *Store) CreateSFTPAccount(ctx context.Context, userID, siteID int64, username, publicKey string, active bool) (*SFTPAccount, error) {
	var site any
	if siteID > 0 {
		site = siteID
	}
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO sftp_accounts (user_id, site_id, username, public_key, is_active)
		 VALUES (?, ?, ?, ?, ?)`, userID, site, username, publicKey, boolInt(active))
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetSFTPAccount(ctx, id)
}

func scanSFTP(row *sql.Row) (*SFTPAccount, error) {
	var a SFTPAccount
	var active int
	err := row.Scan(&a.ID, &a.UserID, &a.SiteID, &a.Username, &a.PublicKey, &active, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.IsActive = active == 1
	return &a, nil
}

// GetSFTPAccount returns one account by id.
func (s *Store) GetSFTPAccount(ctx context.Context, id int64) (*SFTPAccount, error) {
	return scanSFTP(s.DB.QueryRowContext(ctx,
		`SELECT id, user_id, COALESCE(site_id, 0), username, public_key, is_active, created_at
		 FROM sftp_accounts WHERE id = ?`, id))
}

// GetSFTPAccountByUsername returns one account by its system username.
func (s *Store) GetSFTPAccountByUsername(ctx context.Context, username string) (*SFTPAccount, error) {
	return scanSFTP(s.DB.QueryRowContext(ctx,
		`SELECT id, user_id, COALESCE(site_id, 0), username, public_key, is_active, created_at
		 FROM sftp_accounts WHERE username = ?`, username))
}

// ListSFTPAccounts returns all accounts (or only one user's when userID != 0).
func (s *Store) ListSFTPAccounts(ctx context.Context, userID int64) ([]SFTPAccount, error) {
	query := `SELECT id, user_id, COALESCE(site_id, 0), username, public_key, is_active, created_at FROM sftp_accounts`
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
	var out []SFTPAccount
	for rows.Next() {
		var a SFTPAccount
		var active int
		if err := rows.Scan(&a.ID, &a.UserID, &a.SiteID, &a.Username, &a.PublicKey, &active, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.IsActive = active == 1
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetSFTPActive toggles an SFTP account.
func (s *Store) SetSFTPActive(ctx context.Context, id int64, active bool) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE sftp_accounts SET is_active = ? WHERE id = ?`, boolInt(active), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetSFTPPublicKey stores the last accepted public key of an account.
func (s *Store) SetSFTPPublicKey(ctx context.Context, id int64, publicKey string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE sftp_accounts SET public_key = ? WHERE id = ?`, publicKey, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteSFTPAccount removes an account row.
func (s *Store) DeleteSFTPAccount(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM sftp_accounts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
