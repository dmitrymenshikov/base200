package store

import (
	"context"
	"database/sql"
	"errors"
)

// SystemUser is the UNIX account backing one panel account.
type SystemUser struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"user_id"`
	Username  string `json:"username"`
	Home      string `json:"home"`
	SSHAccess bool   `json:"ssh_access"`
	PublicKey string `json:"public_key"`
	CreatedAt string `json:"created_at"`
}

// CreateSystemUser records the UNIX account created by the root helper.
func (s *Store) CreateSystemUser(ctx context.Context, userID int64, username, home string) (*SystemUser, error) {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO system_users (user_id, username, home, created_at) VALUES (?, ?, ?, ?)`,
		userID, username, home, nowUTC())
	if err != nil {
		return nil, err
	}
	return s.GetSystemUser(ctx, userID)
}

// GetSystemUser returns the UNIX account of a panel user.
func (s *Store) GetSystemUser(ctx context.Context, userID int64) (*SystemUser, error) {
	var u SystemUser
	var sshAccess int
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, user_id, username, home, ssh_access, public_key, created_at
		 FROM system_users WHERE user_id = ?`, userID).
		Scan(&u.ID, &u.UserID, &u.Username, &u.Home, &sshAccess, &u.PublicKey, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	u.SSHAccess = sshAccess == 1
	return &u, err
}

// ListSystemUsers returns all system accounts (used to regenerate sshd config).
func (s *Store) ListSystemUsers(ctx context.Context) ([]SystemUser, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, user_id, username, home, ssh_access, public_key, created_at
		 FROM system_users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SystemUser
	for rows.Next() {
		var u SystemUser
		var sshAccess int
		if err := rows.Scan(&u.ID, &u.UserID, &u.Username, &u.Home, &sshAccess, &u.PublicKey, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.SSHAccess = sshAccess == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetSystemUserSSH stores SSH access state and the last accepted public key.
func (s *Store) SetSystemUserSSH(ctx context.Context, userID int64, access bool, publicKey string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE system_users SET ssh_access = ?, public_key = ? WHERE user_id = ?`,
		boolInt(access), publicKey, userID)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteSystemUser removes the record after the helper deleted the UNIX user.
func (s *Store) DeleteSystemUser(ctx context.Context, userID int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM system_users WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetUserSystemUser stores the UNIX username on the users row for quick joins.
func (s *Store) SetUserSystemUser(ctx context.Context, userID int64, username string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE users SET system_user = ?, updated_at = ? WHERE id = ?`, username, nowUTC(), userID)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
