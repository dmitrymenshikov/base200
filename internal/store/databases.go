package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Database is a logical database (or Redis logical DB) managed by Base200.
// It is metadata only: the actual engine is reached through the root helper.
type Database struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Engine    string  `json:"engine"`
	OwnerID   int64   `json:"owner_id"`
	RedisDB   int     `json:"redis_db,omitempty"`
	Status    string  `json:"status"`
	SiteIDs   []int64 `json:"site_ids"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

// DBUser is an account on one managed database. Password is filled only in
// the response to the create call; at rest only its encrypted form exists.
type DBUser struct {
	ID          int64  `json:"id"`
	DatabaseID  int64  `json:"database_id"`
	Username    string `json:"username"`
	Password    string `json:"password,omitempty"`
	PasswordEnc string `json:"-"`
	Privileges  string `json:"privileges"`
	OwnerID     int64  `json:"owner_id"`
	CreatedAt   string `json:"created_at"`
}

// DBUser privilege levels. Only these three values are ever sent to the
// privileged helper, which maps them to a fixed set of GRANT statements.
const (
	DBPrivRead      = "read"
	DBPrivReadWrite = "readwrite"
	DBPrivAll       = "all"
)

// BasicAuthUser is one htpasswd entry of a site.
type BasicAuthUser struct {
	ID           int64  `json:"id"`
	SiteID       int64  `json:"site_id"`
	Username     string `json:"username"`
	PasswordHash string `json:"-"`
	CreatedAt    string `json:"created_at"`
}

// Redirect is an explicit 301/302/307/308 rule for a site.
type Redirect struct {
	ID        int64  `json:"id"`
	SiteID    int64  `json:"site_id"`
	Source    string `json:"source"`
	Target    string `json:"target"`
	Code      int    `json:"code"`
	Enabled   bool   `json:"enabled"`
	Priority  int    `json:"priority"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

const databaseColumns = `id, name, engine, owner_id, redis_db, status, created_at, updated_at`

func scanDatabase(row *sql.Row) (*Database, error) {
	var d Database
	err := row.Scan(&d.ID, &d.Name, &d.Engine, &d.OwnerID, &d.RedisDB, &d.Status, &d.CreatedAt, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) databaseSiteIDs(ctx context.Context, dbID int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT site_id FROM site_databases WHERE database_id = ? ORDER BY site_id`, dbID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) withSiteIDs(ctx context.Context, list []Database) ([]Database, error) {
	for i := range list {
		ids, err := s.databaseSiteIDs(ctx, list[i].ID)
		if err != nil {
			return nil, err
		}
		list[i].SiteIDs = ids
	}
	return list, nil
}

// CreateDatabase stores a new database record.
func (s *Store) CreateDatabase(ctx context.Context, name, engine string, ownerID int64, redisDB int) (*Database, error) {
	now := nowUTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO databases (name, engine, owner_id, redis_db, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 'present', ?, ?)`,
		name, engine, ownerID, redisDB, now, now)
	if err != nil {
		return nil, err
	}
	return s.GetDatabaseByName(ctx, name)
}

// GetDatabaseByID returns one database record.
func (s *Store) GetDatabaseByID(ctx context.Context, id int64) (*Database, error) {
	d, err := scanDatabase(s.DB.QueryRowContext(ctx,
		`SELECT `+databaseColumns+` FROM databases WHERE id = ?`, id))
	if err == nil {
		d.SiteIDs, err = s.databaseSiteIDs(ctx, d.ID)
	}
	return d, err
}

// GetDatabaseByName returns one database record by its engine-unique name.
func (s *Store) GetDatabaseByName(ctx context.Context, name string) (*Database, error) {
	d, err := scanDatabase(s.DB.QueryRowContext(ctx,
		`SELECT `+databaseColumns+` FROM databases WHERE name = ?`, name))
	if err == nil {
		d.SiteIDs, err = s.databaseSiteIDs(ctx, d.ID)
	}
	return d, err
}

// ListDatabases returns all databases, or only those of one owner (0 = all).
func (s *Store) ListDatabases(ctx context.Context, ownerID int64) ([]Database, error) {
	query := `SELECT ` + databaseColumns + ` FROM databases`
	var args []any
	if ownerID != 0 {
		query += ` WHERE owner_id = ?`
		args = append(args, ownerID)
	}
	query += ` ORDER BY name`
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Database
	for rows.Next() {
		var d Database
		if err := rows.Scan(&d.ID, &d.Name, &d.Engine, &d.OwnerID, &d.RedisDB, &d.Status, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s.withSiteIDs(ctx, out)
}

// RenameDatabase changes the engine-side name tracked in metadata.
func (s *Store) RenameDatabase(ctx context.Context, id int64, name string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE databases SET name = ?, updated_at = ? WHERE id = ?`, name, nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteDatabase removes metadata and all attached users/bindings.
func (s *Store) DeleteDatabase(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM databases WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// CreateDBUser stores the encrypted credential and access level of a database user.
func (s *Store) CreateDBUser(ctx context.Context, dbID, ownerID int64, username, passwordEnc, privileges string) (*DBUser, error) {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO db_users (database_id, username, password_enc, privileges, owner_id, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		dbID, username, passwordEnc, privileges, ownerID, nowUTC())
	if err != nil {
		return nil, err
	}
	return s.GetDBUser(ctx, dbID, username)
}

// GetDBUser returns one database user by database and username.
func (s *Store) GetDBUser(ctx context.Context, dbID int64, username string) (*DBUser, error) {
	var u DBUser
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, database_id, username, password_enc, privileges, owner_id, created_at
		 FROM db_users WHERE database_id = ? AND username = ?`, dbID, username).
		Scan(&u.ID, &u.DatabaseID, &u.Username, &u.PasswordEnc, &u.Privileges, &u.OwnerID, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

// ListDBUsers returns all users of one database.
func (s *Store) ListDBUsers(ctx context.Context, dbID int64) ([]DBUser, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, database_id, username, password_enc, privileges, owner_id, created_at
		 FROM db_users WHERE database_id = ? ORDER BY username`, dbID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DBUser
	for rows.Next() {
		var u DBUser
		if err := rows.Scan(&u.ID, &u.DatabaseID, &u.Username, &u.PasswordEnc, &u.Privileges, &u.OwnerID, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// DBUsernameExists reports whether a database user with this name is already
// recorded for any database. MySQL accounts and PostgreSQL roles are global,
// so a second DB user with the same name would reuse (and silently keep the
// old password of) the existing server account.
func (s *Store) DBUsernameExists(ctx context.Context, username string) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM db_users WHERE username = ?`, username).Scan(&n)
	return n > 0, err
}

// UpdateDBUserPassword replaces the encrypted credential.
func (s *Store) UpdateDBUserPassword(ctx context.Context, dbID int64, username, passwordEnc string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE db_users SET password_enc = ? WHERE database_id = ? AND username = ?`,
		passwordEnc, dbID, username)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateDBUserPrivileges replaces the stored access level of a database user.
func (s *Store) UpdateDBUserPrivileges(ctx context.Context, dbID int64, username, privileges string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE db_users SET privileges = ? WHERE database_id = ? AND username = ?`,
		privileges, dbID, username)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteDBUser removes one database user record.
func (s *Store) DeleteDBUser(ctx context.Context, dbID int64, username string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM db_users WHERE database_id = ? AND username = ?`, dbID, username)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetSiteDatabases replaces the database bindings of a site.
func (s *Store) SetSiteDatabases(ctx context.Context, siteID int64, dbIDs []int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM site_databases WHERE site_id = ?`, siteID); err != nil {
		return err
	}
	for i, dbID := range dbIDs {
		primary := 0
		if i == 0 {
			primary = 1
		}
		// A database can serve only one site: attaching it here detaches it
		// from the previous site instead of creating a second binding.
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM site_databases WHERE database_id = ? AND site_id <> ?`, dbID, siteID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO site_databases (site_id, database_id, is_primary) VALUES (?, ?, ?)`, siteID, dbID, primary); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SiteDatabaseIDs returns the database ids attached to a site.
func (s *Store) SiteDatabaseIDs(ctx context.Context, siteID int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT database_id FROM site_databases WHERE site_id = ? ORDER BY is_primary DESC, database_id`, siteID)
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

// SitesWithDatabase returns the sites a database is attached to. It is used to
// refresh their FPM pools after a DB user is created or changed.
func (s *Store) SitesWithDatabase(ctx context.Context, databaseID int64) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT site_id FROM site_databases WHERE database_id = ? ORDER BY site_id`, databaseID)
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

// DatabaseEnv returns DB_* variables for the primary database of a site.
// Values are decrypted here and written by the helper into the php-fpm pool.
func (s *Store) DatabaseEnv(ctx context.Context, siteID int64, decrypt func(string) (string, error)) (map[string]string, error) {
	env := map[string]string{}
	ids, err := s.SiteDatabaseIDs(ctx, siteID)
	if err != nil || len(ids) == 0 {
		return env, err
	}
	var d Database
	err = s.DB.QueryRowContext(ctx, `SELECT `+databaseColumns+` FROM databases WHERE id = ?`, ids[0]).
		Scan(&d.ID, &d.Name, &d.Engine, &d.OwnerID, &d.RedisDB, &d.Status, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return env, err
	}
	env["DB_HOST"] = "127.0.0.1"
	env["DB_NAME"] = d.Name
	if d.Engine == "redis" {
		env["DB_HOST"] = "127.0.0.1"
		env["DB_PORT"] = "6379"
		env["DB_NAME"] = fmt.Sprintf("%d", d.RedisDB)
		return env, nil
	}
	env["DB_PORT"] = "5432"
	if d.Engine == "mysql" {
		env["DB_PORT"] = "3306"
	}
	var u DBUser
	err = s.DB.QueryRowContext(ctx,
		`SELECT username, password_enc FROM db_users WHERE database_id = ? ORDER BY id LIMIT 1`, d.ID).
		Scan(&u.Username, &u.PasswordEnc)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return env, nil
		}
		return env, err
	}
	pass, err := decrypt(u.PasswordEnc)
	if err != nil {
		return env, err
	}
	env["DB_USER"] = u.Username
	env["DB_PASS"] = pass
	return env, nil
}

// ListBasicAuthUsers returns htpasswd entries of a site.
func (s *Store) ListBasicAuthUsers(ctx context.Context, siteID int64) ([]BasicAuthUser, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, site_id, username, password_hash, created_at FROM basic_auth_users WHERE site_id = ? ORDER BY username`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BasicAuthUser
	for rows.Next() {
		var u BasicAuthUser
		if err := rows.Scan(&u.ID, &u.SiteID, &u.Username, &u.PasswordHash, &u.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CreateBasicAuthUser stores one htpasswd entry.
func (s *Store) CreateBasicAuthUser(ctx context.Context, siteID int64, username, hash string) (*BasicAuthUser, error) {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO basic_auth_users (site_id, username, password_hash, created_at) VALUES (?, ?, ?, ?)`,
		siteID, username, hash, nowUTC())
	if err != nil {
		return nil, err
	}
	var u BasicAuthUser
	err = s.DB.QueryRowContext(ctx,
		`SELECT id, site_id, username, password_hash, created_at FROM basic_auth_users WHERE site_id = ? AND username = ?`,
		siteID, username).Scan(&u.ID, &u.SiteID, &u.Username, &u.PasswordHash, &u.CreatedAt)
	return &u, err
}

// UpdateBasicAuthPassword replaces the APR1 hash of one entry.
func (s *Store) UpdateBasicAuthPassword(ctx context.Context, siteID int64, username, hash string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE basic_auth_users SET password_hash = ? WHERE site_id = ? AND username = ?`, hash, siteID, username)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteBasicAuthUser removes one htpasswd entry.
func (s *Store) DeleteBasicAuthUser(ctx context.Context, siteID int64, username string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM basic_auth_users WHERE site_id = ? AND username = ?`, siteID, username)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListRedirects returns redirect rules ordered by priority.
func (s *Store) ListRedirects(ctx context.Context, siteID int64) ([]Redirect, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, site_id, source, target, code, enabled, priority, created_at, updated_at
		 FROM redirects WHERE site_id = ? ORDER BY priority, id`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Redirect
	for rows.Next() {
		var r Redirect
		var enabled int
		if err := rows.Scan(&r.ID, &r.SiteID, &r.Source, &r.Target, &r.Code, &enabled, &r.Priority, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Enabled = enabled == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateRedirect stores a new redirect rule.
func (s *Store) CreateRedirect(ctx context.Context, siteID int64, source, target string, code, priority int, enabled bool) (*Redirect, error) {
	now := nowUTC()
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO redirects (site_id, source, target, code, enabled, priority, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		siteID, source, target, code, boolInt(enabled), priority, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetRedirect(ctx, id)
}

// GetRedirect returns one rule.
func (s *Store) GetRedirect(ctx context.Context, id int64) (*Redirect, error) {
	var r Redirect
	var enabled int
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, site_id, source, target, code, enabled, priority, created_at, updated_at FROM redirects WHERE id = ?`, id).
		Scan(&r.ID, &r.SiteID, &r.Source, &r.Target, &r.Code, &enabled, &r.Priority, &r.CreatedAt, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	r.Enabled = enabled == 1
	return &r, err
}

// UpdateRedirect replaces all editable fields of a rule.
func (s *Store) UpdateRedirect(ctx context.Context, id int64, source, target string, code, priority int, enabled bool) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE redirects SET source = ?, target = ?, code = ?, priority = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		source, target, code, priority, boolInt(enabled), nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteRedirect removes one rule.
func (s *Store) DeleteRedirect(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM redirects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetSiteDatabasesOwner moves databases bound to a site to its new owner.
func (s *Store) SetSiteDatabasesOwner(ctx context.Context, siteID, ownerID int64) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE databases SET owner_id = ?, updated_at = ? WHERE id IN (SELECT database_id FROM site_databases WHERE site_id = ?)`,
		ownerID, nowUTC(), siteID)
	return err
}
