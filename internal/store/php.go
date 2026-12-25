package store

import (
	"context"
	"database/sql"
	"errors"
)

// EnsurePHPVersion inserts a registry row if it does not exist yet.
func (s *Store) EnsurePHPVersion(ctx context.Context, v PHPVersion) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT OR IGNORE INTO php_versions
		 (version, status, eol_date, security_date, installed, enabled, is_default, metadata_source)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		v.Version, v.Status, v.EOLDate, v.SecurityDate,
		boolInt(v.Installed), boolInt(v.Enabled), boolInt(v.IsDefault), v.MetadataSource)
	return err
}

// SetPHPMetadata refreshes lifecycle metadata. Manual overrides are preserved
// unless the new source is also "manual".
func (s *Store) SetPHPMetadata(ctx context.Context, version, status, eol, security, source string) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE php_versions SET status = ?, eol_date = ?, security_date = ?, metadata_source = ?
		 WHERE version = ? AND (metadata_source <> 'manual' OR ? = 'manual')`,
		status, eol, security, source, version, source)
	return err
}

func scanPHPVersion(row *sql.Row) (*PHPVersion, error) {
	var v PHPVersion
	var installed, enabled, isDefault int
	err := row.Scan(&v.Version, &v.Status, &v.EOLDate, &v.SecurityDate,
		&installed, &enabled, &isDefault, &v.MetadataSource)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.Installed, v.Enabled, v.IsDefault = installed == 1, enabled == 1, isDefault == 1
	return &v, nil
}

// GetPHPVersion returns one registry row.
func (s *Store) GetPHPVersion(ctx context.Context, version string) (*PHPVersion, error) {
	return scanPHPVersion(s.DB.QueryRowContext(ctx,
		`SELECT version, status, eol_date, security_date, installed, enabled,
		 is_default, metadata_source FROM php_versions WHERE version = ?`, version))
}

// ListPHPVersions returns the registry ordered by version (oldest first).
func (s *Store) ListPHPVersions(ctx context.Context) ([]PHPVersion, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT version, status, eol_date, security_date, installed, enabled,
		 is_default, metadata_source FROM php_versions ORDER BY version`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PHPVersion
	for rows.Next() {
		var v PHPVersion
		var installed, enabled, isDefault int
		if err := rows.Scan(&v.Version, &v.Status, &v.EOLDate, &v.SecurityDate,
			&installed, &enabled, &isDefault, &v.MetadataSource); err != nil {
			return nil, err
		}
		v.Installed, v.Enabled, v.IsDefault = installed == 1, enabled == 1, isDefault == 1
		out = append(out, v)
	}
	return out, rows.Err()
}

// DefaultPHPVersion returns the version flagged as default, if any.
func (s *Store) DefaultPHPVersion(ctx context.Context) (string, error) {
	var version string
	err := s.DB.QueryRowContext(ctx,
		`SELECT version FROM php_versions WHERE is_default = 1 LIMIT 1`).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return version, err
}

// SetPHPInstalled records whether apt has the version installed.
func (s *Store) SetPHPInstalled(ctx context.Context, version string, installed bool) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE php_versions SET installed = ?, enabled = CASE WHEN ? THEN 1 ELSE enabled END
		 WHERE version = ?`, boolInt(installed), boolInt(installed), version)
	return err
}

// SetPHPEnabled toggles a version without changing installation state.
func (s *Store) SetPHPEnabled(ctx context.Context, version string, enabled bool) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE php_versions SET enabled = ? WHERE version = ?`, boolInt(enabled), version)
	return err
}

// SetPHPDefault clears the flag on all versions and sets it on one installed version.
func (s *Store) SetPHPDefault(ctx context.Context, version string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	v, err := scanPHPVersion(tx.QueryRowContext(ctx,
		`SELECT version, status, eol_date, security_date, installed, enabled,
		 is_default, metadata_source FROM php_versions WHERE version = ?`, version))
	if err != nil {
		return err
	}
	if !v.Installed {
		return ErrNotInstalled
	}
	if _, err := tx.ExecContext(ctx, `UPDATE php_versions SET is_default = 0`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE php_versions SET is_default = 1, enabled = 1 WHERE version = ?`, version); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrNotInstalled is returned when an operation needs an installed version.
var ErrNotInstalled = errors.New("php version is not installed")

// UpsertPHPModule records module state for a version.
func (s *Store) UpsertPHPModule(ctx context.Context, version, name string, installed, enabled bool) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO php_modules (version, name, installed, enabled) VALUES (?, ?, ?, ?)
		 ON CONFLICT(version, name) DO UPDATE SET
		 installed = excluded.installed, enabled = excluded.enabled`,
		version, name, boolInt(installed), boolInt(enabled))
	return err
}

// GetPHPModule returns one module row.
func (s *Store) GetPHPModule(ctx context.Context, version, name string) (*PHPModule, error) {
	var m PHPModule
	var installed, enabled int
	err := s.DB.QueryRowContext(ctx,
		`SELECT version, name, installed, enabled FROM php_modules WHERE version = ? AND name = ?`,
		version, name).Scan(&m.Version, &m.Name, &installed, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.Installed, m.Enabled = installed == 1, enabled == 1
	return &m, nil
}

// ListPHPModules returns modules of a version ordered by name.
func (s *Store) ListPHPModules(ctx context.Context, version string) ([]PHPModule, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT version, name, installed, enabled FROM php_modules WHERE version = ? ORDER BY name`, version)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PHPModule
	for rows.Next() {
		var m PHPModule
		var installed, enabled int
		if err := rows.Scan(&m.Version, &m.Name, &installed, &enabled); err != nil {
			return nil, err
		}
		m.Installed, m.Enabled = installed == 1, enabled == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

// SetPHPModuleEnabled toggles a module without changing installation state.
func (s *Store) SetPHPModuleEnabled(ctx context.Context, version, name string, enabled bool) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE php_modules SET enabled = ? WHERE version = ? AND name = ?`,
		boolInt(enabled), version, name)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeletePHPModule removes a module row.
func (s *Store) DeletePHPModule(ctx context.Context, version, name string) error {
	_, err := s.DB.ExecContext(ctx,
		`DELETE FROM php_modules WHERE version = ? AND name = ?`, version, name)
	return err
}
