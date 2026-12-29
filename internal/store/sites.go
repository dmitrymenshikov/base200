package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
)

const presetColumns = `id, key, name, description, category, version, template,
		is_system, origin_key, update_available, owner_id, created_at, updated_at`

const siteColumns = `id, name, domain, aliases, root, preset_key, php_version,
		is_active, custom_index, directives, canonical_host, https_enabled,
		https_redirect, http2, config_path, config_snapshot,
		php_settings, log_rotate, log_keep, log_max_mb, usage_retention_days,
		created_at, updated_at`

func scanPreset(row *sql.Row) (*Preset, error) {
	var p Preset
	var system, update int
	err := row.Scan(&p.ID, &p.Key, &p.Name, &p.Description, &p.Category, &p.Version,
		&p.Template, &system, &p.OriginKey, &update, &p.OwnerID, &p.CreatedAt, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.IsSystem = system == 1
	p.UpdateAvailable = update == 1
	return &p, nil
}

func scanSite(row *sql.Row) (*Site, error) {
	var s Site
	var active, httpsEnabled, httpsRedirect, http2 int
	var aliases, settings string
	err := row.Scan(&s.ID, &s.Name, &s.Domain, &aliases, &s.Root, &s.PresetKey,
		&s.PHPVersion, &active, &s.CustomIndex, &s.Directives, &s.CanonicalHost,
		&httpsEnabled, &httpsRedirect, &http2, &s.ConfigPath,
		&s.ConfigSnapshot, &settings, &s.LogRotate, &s.LogKeep, &s.LogMaxMB,
		&s.UsageRetentionDays, &s.CreatedAt, &s.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.IsActive = active == 1
	s.HTTPSEnabled = httpsEnabled == 1
	s.HTTPSRedirect = httpsRedirect == 1
	s.HTTP2 = http2 == 1
	if err := json.Unmarshal([]byte(aliases), &s.Aliases); err != nil {
		s.Aliases = []string{}
	}
	if err := json.Unmarshal([]byte(settings), &s.PHPSettings); err != nil {
		s.PHPSettings = map[string]string{}
	}
	return &s, nil
}

func scanSites(rows *sql.Rows) ([]Site, error) {
	defer rows.Close()
	var out []Site
	for rows.Next() {
		var s Site
		var active, httpsEnabled, httpsRedirect, http2 int
		var aliases, settings string
		if err := rows.Scan(&s.ID, &s.Name, &s.Domain, &aliases, &s.Root, &s.PresetKey,
			&s.PHPVersion, &active, &s.CustomIndex, &s.Directives, &s.CanonicalHost,
			&httpsEnabled, &httpsRedirect, &http2, &s.ConfigPath,
			&s.ConfigSnapshot, &settings, &s.LogRotate, &s.LogKeep, &s.LogMaxMB,
			&s.UsageRetentionDays, &s.CreatedAt, &s.UpdatedAt); err != nil {
			return nil, err
		}
		s.IsActive = active == 1
		s.HTTPSEnabled = httpsEnabled == 1
		s.HTTPSRedirect = httpsRedirect == 1
		s.HTTP2 = http2 == 1
		if err := json.Unmarshal([]byte(aliases), &s.Aliases); err != nil {
			s.Aliases = []string{}
		}
		if err := json.Unmarshal([]byte(settings), &s.PHPSettings); err != nil {
			s.PHPSettings = map[string]string{}
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// CreatePreset inserts a preset.
func (s *Store) CreatePreset(ctx context.Context, key, name, description, category, version, template, originKey string, isSystem bool, ownerID int64) (*Preset, error) {
	now := nowUTC()
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO presets (key, name, description, category, version, template,
		 is_system, origin_key, update_available, owner_id, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
		key, name, description, category, version, template, boolInt(isSystem), originKey, ownerID, now, now)
	if err != nil {
		return nil, err
	}
	return s.GetPresetByKey(ctx, key)
}

// GetPresetByID returns one preset by id.
func (s *Store) GetPresetByID(ctx context.Context, id int64) (*Preset, error) {
	return scanPreset(s.DB.QueryRowContext(ctx,
		`SELECT `+presetColumns+` FROM presets WHERE id = ?`, id))
}

// GetPresetByKey returns one preset by its stable key.
func (s *Store) GetPresetByKey(ctx context.Context, key string) (*Preset, error) {
	return scanPreset(s.DB.QueryRowContext(ctx,
		`SELECT `+presetColumns+` FROM presets WHERE key = ?`, key))
}

// ListPresets returns all presets, shared/system ones first.
func (s *Store) ListPresets(ctx context.Context) ([]Preset, error) {
	return s.listPresets(ctx, `SELECT `+presetColumns+` FROM presets ORDER BY is_system DESC, owner_id, key`)
}

// ListPresetsForUser returns shared presets and the user's own ones.
func (s *Store) ListPresetsForUser(ctx context.Context, userID int64) ([]Preset, error) {
	return s.listPresets(ctx, `SELECT `+presetColumns+` FROM presets
		WHERE owner_id = 0 OR owner_id = `+strconv.FormatInt(userID, 10)+`
		ORDER BY is_system DESC, owner_id, key`)
}

func (s *Store) listPresets(ctx context.Context, query string) ([]Preset, error) {
	rows, err := s.DB.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Preset
	for rows.Next() {
		var p Preset
		var system, update int
		if err := rows.Scan(&p.ID, &p.Key, &p.Name, &p.Description, &p.Category, &p.Version,
			&p.Template, &system, &p.OriginKey, &update, &p.OwnerID, &p.CreatedAt, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.IsSystem = system == 1
		p.UpdateAvailable = update == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

// UpdatePreset replaces the user-editable fields of a preset.
func (s *Store) UpdatePreset(ctx context.Context, id int64, name, description, category, version, template string, updateAvailable bool) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE presets SET name = ?, description = ?, category = ?, version = ?,
		 template = ?, update_available = ?, updated_at = ? WHERE id = ?`,
		name, description, category, version, template, boolInt(updateAvailable), nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetPresetUpdateAvailable flips only the update flag, preserving admin edits.
func (s *Store) SetPresetUpdateAvailable(ctx context.Context, key string, available bool) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE presets SET update_available = ? WHERE key = ?`, boolInt(available), key)
	return err
}

// DeletePreset removes a preset row.
func (s *Store) DeletePreset(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM presets WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// CountSitesUsingPreset returns how many sites reference a preset key.
func (s *Store) CountSitesUsingPreset(ctx context.Context, key string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sites WHERE preset_key = ?`, key).Scan(&n)
	return n, err
}

// CreateSite inserts a site row.
func (s *Store) CreateSite(ctx context.Context, name, domain string, aliases []string, root, presetKey, phpVersion, customIndex, directives string, phpSettings map[string]string) (*Site, error) {
	if aliases == nil {
		aliases = []string{}
	}
	data, err := json.Marshal(aliases)
	if err != nil {
		return nil, err
	}
	settings, err := marshalSettings(phpSettings)
	if err != nil {
		return nil, err
	}
	now := nowUTC()
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO sites (name, domain, aliases, root, preset_key, php_version,
		 is_active, custom_index, directives, canonical_host, https_enabled,
		 https_redirect, http2, config_path, config_snapshot,
		 php_settings, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, '', 0, 1, 1, '', '', ?, ?, ?)`,
		name, domain, string(data), root, presetKey, phpVersion, customIndex, directives, settings, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetSiteByID(ctx, id)
}

// GetSiteByID returns one site.
func (s *Store) GetSiteByID(ctx context.Context, id int64) (*Site, error) {
	return scanSite(s.DB.QueryRowContext(ctx,
		`SELECT `+siteColumns+` FROM sites WHERE id = ?`, id))
}

// ListSites returns all sites ordered by id.
func (s *Store) ListSites(ctx context.Context) ([]Site, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+siteColumns+` FROM sites ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return scanSites(rows)
}

// UpdateSite replaces the user-editable fields of a site.
func (s *Store) UpdateSite(ctx context.Context, s2 *Site) error {
	data, err := json.Marshal(s2.Aliases)
	if err != nil {
		return err
	}
	settings, err := marshalSettings(s2.PHPSettings)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx,
		`UPDATE sites SET root = ?, domain = ?, aliases = ?, preset_key = ?, php_version = ?,
		 is_active = ?, custom_index = ?, directives = ?, canonical_host = ?,
		 https_enabled = ?, https_redirect = ?, http2 = ?, config_path = ?,
		 config_snapshot = ?, php_settings = ?, usage_retention_days = ?, updated_at = ? WHERE id = ?`,
		s2.Root, s2.Domain, string(data), s2.PresetKey, s2.PHPVersion, boolInt(s2.IsActive),
		s2.CustomIndex, s2.Directives, s2.CanonicalHost, boolInt(s2.HTTPSEnabled),
		boolInt(s2.HTTPSRedirect), boolInt(s2.HTTP2), s2.ConfigPath, s2.ConfigSnapshot,
		settings, s2.UsageRetentionDays, nowUTC(), s2.ID)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateSiteLogSettings stores the per-site rotation policy. UpdateSite keeps
// its explicit column list, so a generic site edit never resets these values.
func (s *Store) UpdateSiteLogSettings(ctx context.Context, id int64, rotate string, keep, maxMB int) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE sites SET log_rotate = ?, log_keep = ?, log_max_mb = ?, updated_at = ? WHERE id = ?`,
		rotate, keep, maxMB, nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// SetSiteConfig stores the rendered config and its backup snapshot.
func (s *Store) SetSiteConfig(ctx context.Context, id int64, path, snapshot string) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE sites SET config_path = ?, config_snapshot = ?, updated_at = ? WHERE id = ?`,
		path, snapshot, nowUTC(), id)
	return err
}

func marshalSettings(settings map[string]string) (string, error) {
	if settings == nil {
		return "{}", nil
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// DeleteSite removes a site together with the rows that have no foreign key
// cascade (cron jobs, certificates, usage history). Rows with REFERENCES
// sites ON DELETE CASCADE follow the site row automatically.
func (s *Store) DeleteSite(ctx context.Context, id int64) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM cron_jobs WHERE site_id = ?`,
		`DELETE FROM certificates WHERE site_id = ?`,
		`DELETE FROM site_usage_buckets WHERE site_id = ?`,
		`DELETE FROM site_path_usage WHERE site_id = ?`,
		`DELETE FROM sites WHERE id = ?`,
	} {
		res, err := tx.ExecContext(ctx, stmt, id)
		if err != nil {
			return err
		}
		if stmt == `DELETE FROM sites WHERE id = ?` {
			if err := requireAffected(res); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
