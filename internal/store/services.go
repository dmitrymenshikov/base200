package store

import (
	"context"
	"database/sql"
	"errors"
)

// EnsureService inserts a registry row if it is missing.
func (s *Store) EnsureService(ctx context.Context, svc Service) error {
	_, err := s.DB.ExecContext(ctx,
		`INSERT OR IGNORE INTO services (name, package, unit, installed, active, port, memory_mb, bind, username, password_enc, config)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		svc.Name, svc.Package, svc.Unit, boolInt(svc.Installed), boolInt(svc.Active),
		svc.Port, svc.MemoryMB, svc.Bind, svc.Username, svc.PasswordEnc, svc.Config)
	return err
}

func scanService(row *sql.Row) (*Service, error) {
	var svc Service
	var installed, active int
	err := row.Scan(&svc.Name, &svc.Package, &svc.Unit, &installed, &active,
		&svc.Port, &svc.MemoryMB, &svc.Bind, &svc.Config, &svc.Username, &svc.PasswordEnc)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	svc.Installed, svc.Active = installed == 1, active == 1
	svc.HasPassword = svc.PasswordEnc != ""
	return &svc, nil
}

// GetService returns one service.
func (s *Store) GetService(ctx context.Context, name string) (*Service, error) {
	return scanService(s.DB.QueryRowContext(ctx,
		`SELECT name, package, unit, installed, active, port, memory_mb, bind, config, username, password_enc
		 FROM services WHERE name = ?`, name))
}

// ListServices returns all services ordered by name.
func (s *Store) ListServices(ctx context.Context) ([]Service, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT name, package, unit, installed, active, port, memory_mb, bind, config, username, password_enc
		 FROM services ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Service
	for rows.Next() {
		var svc Service
		var installed, active int
		if err := rows.Scan(&svc.Name, &svc.Package, &svc.Unit, &installed, &active,
			&svc.Port, &svc.MemoryMB, &svc.Bind, &svc.Config, &svc.Username, &svc.PasswordEnc); err != nil {
			return nil, err
		}
		svc.Installed, svc.Active = installed == 1, active == 1
		svc.HasPassword = svc.PasswordEnc != ""
		out = append(out, svc)
	}
	return out, rows.Err()
}

// SetServiceInstalled records apt installation state.
func (s *Store) SetServiceInstalled(ctx context.Context, name string, installed bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE services SET installed = ? WHERE name = ?`, boolInt(installed), name)
	return err
}

// SetServiceActive records the observed systemd state.
func (s *Store) SetServiceActive(ctx context.Context, name string, active bool) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE services SET active = ? WHERE name = ?`, boolInt(active), name)
	return err
}

// UpdateServiceConfig stores port/memory/bind and the generated config.
func (s *Store) UpdateServiceConfig(ctx context.Context, name string, port, memoryMB int, bind, config string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE services SET port = ?, memory_mb = ?, bind = ?, config = ? WHERE name = ?`,
		port, memoryMB, bind, config, name)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateServiceAccount stores the shared login and encrypted password.
func (s *Store) UpdateServiceAccount(ctx context.Context, name, username, passwordEnc string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE services SET username = ?, password_enc = ? WHERE name = ?`,
		username, passwordEnc, name)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
