package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

func scanCertificate(row *sql.Row) (*Certificate, error) {
	var c Certificate
	var domains string
	err := row.Scan(&c.ID, &c.SiteID, &domains, &c.CertPath, &c.KeyPath,
		&c.ExpiresAt, &c.Issuer, &c.Status, &c.RenewedAt, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(domains), &c.Domains); err != nil {
		c.Domains = []string{}
	}
	return &c, nil
}

// CreateCertificate records an issued certificate.
func (s *Store) CreateCertificate(ctx context.Context, siteID int64, domains []string, certPath, keyPath, expiresAt, issuer string) (*Certificate, error) {
	data, err := json.Marshal(domains)
	if err != nil {
		return nil, err
	}
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO certificates (site_id, domains, cert_path, key_path, expires_at, issuer, status)
		 VALUES (?, ?, ?, ?, ?, ?, 'active')`,
		siteID, string(data), certPath, keyPath, expiresAt, issuer)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetCertificate(ctx, id)
}

// GetCertificate returns one certificate by id.
func (s *Store) GetCertificate(ctx context.Context, id int64) (*Certificate, error) {
	return scanCertificate(s.DB.QueryRowContext(ctx,
		`SELECT id, site_id, domains, cert_path, key_path, expires_at, issuer, status, renewed_at, created_at
		 FROM certificates WHERE id = ?`, id))
}

// GetSiteCertificate returns the active certificate of a site (0 for panel).
func (s *Store) GetSiteCertificate(ctx context.Context, siteID int64) (*Certificate, error) {
	return scanCertificate(s.DB.QueryRowContext(ctx,
		`SELECT id, site_id, domains, cert_path, key_path, expires_at, issuer, status, renewed_at, created_at
		 FROM certificates WHERE site_id = ? AND status = 'active' ORDER BY id DESC LIMIT 1`, siteID))
}

// ListCertificates returns all certificates, newest first.
func (s *Store) ListCertificates(ctx context.Context) ([]Certificate, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, site_id, domains, cert_path, key_path, expires_at, issuer, status, renewed_at, created_at
		 FROM certificates ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Certificate
	for rows.Next() {
		var c Certificate
		var domains string
		if err := rows.Scan(&c.ID, &c.SiteID, &domains, &c.CertPath, &c.KeyPath,
			&c.ExpiresAt, &c.Issuer, &c.Status, &c.RenewedAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(domains), &c.Domains); err != nil {
			c.Domains = []string{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// TouchCertificateRenewal records a successful renewal.
func (s *Store) TouchCertificateRenewal(ctx context.Context, id int64, expiresAt string) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE certificates SET renewed_at = ?, expires_at = ? WHERE id = ?`,
		nowUTC(), expiresAt, id)
	return err
}

// RevokeCertificate marks a certificate as revoked.
func (s *Store) RevokeCertificate(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE certificates SET status = 'revoked' WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListSiteCertificates returns every certificate issued for one site.
func (s *Store) ListSiteCertificates(ctx context.Context, siteID int64) ([]Certificate, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, site_id, domains, cert_path, key_path, expires_at, issuer, status, renewed_at, created_at
		 FROM certificates WHERE site_id = ? ORDER BY id DESC`, siteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Certificate
	for rows.Next() {
		var c Certificate
		var domains string
		if err := rows.Scan(&c.ID, &c.SiteID, &domains, &c.CertPath, &c.KeyPath,
			&c.ExpiresAt, &c.Issuer, &c.Status, &c.RenewedAt, &c.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(domains), &c.Domains); err != nil {
			c.Domains = []string{}
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
