package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// User is a panel account.
type User struct {
	ID           int64  `json:"id"`
	Username     string `json:"username"`
	Email        string `json:"email"`
	PasswordHash string `json:"-"`
	Role         string `json:"role"`
	IsActive     bool   `json:"is_active"`
	SystemUser   string `json:"system_user"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`

	// Hosting permissions and quotas for client accounts. A quota of -1 means
	// "no limit", 0 means "may not create".
	CanCreateSites bool  `json:"can_create_sites"`
	LimitSites     int64 `json:"limit_sites"`
	LimitDatabases int64 `json:"limit_databases"`
	LimitSFTP      int64 `json:"limit_sftp"`
}

// UserQuota is the mutable part of the hosting permissions above.
type UserQuota struct {
	CanCreateSites bool
	Sites          int64
	Databases      int64
	SFTP           int64
}

// Token is an API bearer token (the plaintext is never stored).
type Token struct {
	ID         int64   `json:"id"`
	UserID     int64   `json:"user_id"`
	Name       string  `json:"name"`
	CreatedAt  string  `json:"created_at"`
	ExpiresAt  string  `json:"expires_at"`
	LastUsedAt *string `json:"last_used_at,omitempty"`
	RevokedAt  *string `json:"revoked_at,omitempty"`
}

// AuditEvent records a mutating API action.
type AuditEvent struct {
	ID        int64  `json:"id"`
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	IP        string `json:"ip"`
	Payload   string `json:"payload"`
	CreatedAt string `json:"created_at"`
}

// Job is a queued long-running operation.
type Job struct {
	ID         int64   `json:"id"`
	Type       string  `json:"type"`
	Status     string  `json:"status"`
	Progress   string  `json:"progress"`
	Payload    string  `json:"payload"`
	Result     string  `json:"result"`
	Error      string  `json:"error"`
	CreatedBy  string  `json:"created_by"`
	CreatedAt  string  `json:"created_at"`
	StartedAt  *string `json:"started_at,omitempty"`
	FinishedAt *string `json:"finished_at,omitempty"`
}

// Preset is an nginx configuration template (system or user-defined).
type Preset struct {
	ID              int64  `json:"id"`
	Key             string `json:"key"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	Category        string `json:"category"`
	Version         string `json:"version"`
	Template        string `json:"template"`
	IsSystem        bool   `json:"is_system"`
	OriginKey       string `json:"origin_key"`
	UpdateAvailable bool   `json:"update_available"`
	// OwnerID is 0 for a shared preset (system or admin-created) and the
	// client's user id for a private one.
	OwnerID   int64  `json:"owner_id"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Certificate is a certbot-managed TLS certificate for a site or the panel.
type Certificate struct {
	ID        int64    `json:"id"`
	SiteID    int64    `json:"site_id"`
	Domains   []string `json:"domains"`
	CertPath  string   `json:"cert_path"`
	KeyPath   string   `json:"key_path"`
	ExpiresAt string   `json:"expires_at"`
	Issuer    string   `json:"issuer"`
	Status    string   `json:"status"`
	RenewedAt string   `json:"renewed_at"`
	CreatedAt string   `json:"created_at"`
}

// Service is one managed system service (redis, memcached, postgresql, mysql, rabbitmq).
type Service struct {
	Name        string `json:"name"`
	Package     string `json:"package"`
	Unit        string `json:"unit"`
	Installed   bool   `json:"installed"`
	Active      bool   `json:"active"`
	Port        int    `json:"port"`
	MemoryMB    int    `json:"memory_mb"`
	Bind        string `json:"bind"`
	Username    string `json:"username,omitempty"`
	PasswordEnc string `json:"-"`
	Password    string `json:"-"`
	HasPassword bool   `json:"has_password,omitempty"`
	// Config is derived from the structured fields. It is never returned by
	// the API and rows written by older versions are cleared by schema v23,
	// because rendered Redis configs contained requirepass in plaintext.
	Config string `json:"-"`
	// Status and Detail are computed at request time from systemd. They are
	// not stored columns: a down service must be visible even when its DBMS
	// cannot be reached.
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// SFTPAccount grants a panel user an additional SFTP login. SiteID is only an
// optional label (0 = all sites): every account is chrooted into the owner's
// home and therefore sees all of that user's sites.
type SFTPAccount struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"user_id"`
	SiteID    int64  `json:"site_id,omitempty"`
	Username  string `json:"username"`
	PublicKey string `json:"public_key,omitempty"`
	IsActive  bool   `json:"is_active"`
	CreatedAt string `json:"created_at"`
}

// PHPVersion is one row of the built-in PHP lifecycle registry.
type PHPVersion struct {
	Version        string `json:"version"`
	Status         string `json:"status"`
	EOLDate        string `json:"eol_date"`
	SecurityDate   string `json:"security_date"`
	Installed      bool   `json:"installed"`
	Enabled        bool   `json:"enabled"`
	IsDefault      bool   `json:"is_default"`
	MetadataSource string `json:"metadata_source"`
}

// PHPModule is an extension available for one PHP version.
type PHPModule struct {
	Version   string `json:"version"`
	Name      string `json:"name"`
	Installed bool   `json:"installed"`
	Enabled   bool   `json:"enabled"`
}

// Site is a virtual host managed by Base200.
type Site struct {
	ID             int64             `json:"id"`
	Name           string            `json:"name"`
	Domain         string            `json:"domain"`
	Aliases        []string          `json:"aliases"`
	Root           string            `json:"root"`
	PresetKey      string            `json:"preset_key"`
	PHPVersion     string            `json:"php_version"`
	IsActive       bool              `json:"is_active"`
	CustomIndex    string            `json:"custom_index"`
	Directives     string            `json:"directives"`
	CanonicalHost  string            `json:"canonical_host,omitempty"`
	HTTPSEnabled   bool              `json:"https_enabled"`
	HTTPSRedirect  bool              `json:"https_redirect"`
	HTTP2          bool              `json:"http2"`
	ConfigPath     string            `json:"config_path"`
	ConfigSnapshot string            `json:"config_snapshot"`
	PHPSettings    map[string]string `json:"php_settings,omitempty"`
	// Per-site nginx log policy. LogRotate is hourly|daily|weekly, LogKeep is
	// the number of rotated files, LogMaxMB is the size ceiling that triggers
	// rotation early (0 = no ceiling).
	LogRotate string `json:"log_rotate"`
	LogKeep   int    `json:"log_keep"`
	LogMaxMB  int    `json:"log_max_mb"`
	// UsageRetentionDays is the per-site metrics history horizon in days;
	// 0 means the global default (siteusage.RetentionDays).
	UsageRetentionDays int      `json:"usage_retention_days"`
	Warnings           []string `json:"warnings,omitempty"`
	CreatedAt          string   `json:"created_at"`
	UpdatedAt          string   `json:"updated_at"`
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

// CreateUser inserts a user and returns it.
func (s *Store) CreateUser(ctx context.Context, username, email, passwordHash, role string) (*User, error) {
	now := nowUTC()
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO users (username, email, password_hash, role, is_active, created_at, updated_at)
		 VALUES (?, ?, ?, ?, 1, ?, ?)`,
		username, email, passwordHash, role, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetUserByID(ctx, id)
}

// GetUserByID returns one user.
func (s *Store) GetUserByID(ctx context.Context, id int64) (*User, error) {
	return s.scanUser(s.DB.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, role, is_active, system_user, created_at, updated_at,
		        can_create_sites, limit_sites, limit_databases, limit_sftp
		 FROM users WHERE id = ?`, id))
}

// GetUserByUsername returns one user by login name.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	return s.scanUser(s.DB.QueryRowContext(ctx,
		`SELECT id, username, email, password_hash, role, is_active, system_user, created_at, updated_at,
		        can_create_sites, limit_sites, limit_databases, limit_sftp
		 FROM users WHERE username = ?`, username))
}

func (s *Store) scanUser(row *sql.Row) (*User, error) {
	var u User
	var active, canCreate int
	err := row.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &active, &u.SystemUser,
		&u.CreatedAt, &u.UpdatedAt, &canCreate, &u.LimitSites, &u.LimitDatabases, &u.LimitSFTP)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.IsActive = active == 1
	u.CanCreateSites = canCreate == 1
	return &u, nil
}

// ListUsers returns all users ordered by id.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, username, email, password_hash, role, is_active, system_user, created_at, updated_at,
		        can_create_sites, limit_sites, limit_databases, limit_sftp
		 FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var active, canCreate int
		if err := rows.Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &active, &u.SystemUser,
			&u.CreatedAt, &u.UpdatedAt, &canCreate, &u.LimitSites, &u.LimitDatabases, &u.LimitSFTP); err != nil {
			return nil, err
		}
		u.IsActive = active == 1
		u.CanCreateSites = canCreate == 1
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetUserQuota stores the hosting permission and the creation limits.
func (s *Store) SetUserQuota(ctx context.Context, id int64, quota UserQuota) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE users SET can_create_sites = ?, limit_sites = ?, limit_databases = ?, limit_sftp = ?,
		        updated_at = ? WHERE id = ?`,
		boolInt(quota.CanCreateSites), quota.Sites, quota.Databases, quota.SFTP, nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// CountSiteOwnership, CountDatabases and CountSFTPAccounts back the quota checks.
func (s *Store) CountSiteOwnership(ctx context.Context, userID int64) (int64, error) {
	return s.countInt(ctx, `SELECT COUNT(*) FROM user_sites WHERE user_id = ?`, userID)
}

func (s *Store) CountDatabases(ctx context.Context, userID int64) (int64, error) {
	return s.countInt(ctx, `SELECT COUNT(*) FROM databases WHERE owner_id = ?`, userID)
}

func (s *Store) CountSFTPAccounts(ctx context.Context, userID int64) (int64, error) {
	return s.countInt(ctx, `SELECT COUNT(*) FROM sftp_accounts WHERE user_id = ?`, userID)
}

func (s *Store) countInt(ctx context.Context, query string, args ...any) (int64, error) {
	var n int64
	err := s.DB.QueryRowContext(ctx, query, args...).Scan(&n)
	return n, err
}

// UpdateUser changes email, role and active flag.
func (s *Store) UpdateUser(ctx context.Context, id int64, email, role string, active bool) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE users SET email = ?, role = ?, is_active = ?, updated_at = ? WHERE id = ?`,
		email, role, boolInt(active), nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateUserPassword replaces the password hash.
func (s *Store) UpdateUserPassword(ctx context.Context, id int64, hash string) error {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, nowUTC(), id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteUser removes a user; tokens are removed by the foreign key.
func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// CountActiveAdmins returns the number of active admin accounts.
func (s *Store) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE role = 'admin' AND is_active = 1`).Scan(&n)
	return n, err
}

// CreateToken stores the hash of a new bearer token.
func (s *Store) CreateToken(ctx context.Context, userID int64, name, hash string, ttl time.Duration) (*Token, error) {
	now := time.Now().UTC()
	expires := now.Add(ttl).Format(time.RFC3339)
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO api_tokens (user_id, name, token_hash, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?)`, userID, name, hash, now.Format(time.RFC3339), expires)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	var t Token
	var lastUsed, revoked sql.NullString
	err = s.DB.QueryRowContext(ctx,
		`SELECT id, user_id, name, created_at, expires_at, last_used_at, revoked_at
		 FROM api_tokens WHERE id = ?`, id).
		Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.ExpiresAt, &lastUsed, &revoked)
	if err != nil {
		return nil, err
	}
	if lastUsed.Valid {
		t.LastUsedAt = &lastUsed.String
	}
	if revoked.Valid {
		t.RevokedAt = &revoked.String
	}
	return &t, nil
}

// AuthenticateToken resolves a token hash to an active user and records use.
func (s *Store) AuthenticateToken(ctx context.Context, hash string) (*User, *Token, error) {
	var u User
	var t Token
	var active int
	var lastUsed, revoked sql.NullString
	err := s.DB.QueryRowContext(ctx,
		`SELECT u.id, u.username, u.email, u.password_hash, u.role, u.is_active, u.system_user,
		        u.created_at, u.updated_at,
		        t.id, t.user_id, t.name, t.created_at, t.expires_at, t.last_used_at, t.revoked_at
		 FROM api_tokens t JOIN users u ON u.id = t.user_id
		 WHERE t.token_hash = ?`, hash).
		Scan(&u.ID, &u.Username, &u.Email, &u.PasswordHash, &u.Role, &active, &u.SystemUser,
			&u.CreatedAt, &u.UpdatedAt,
			&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.ExpiresAt, &lastUsed, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	u.IsActive = active == 1
	if !u.IsActive || revoked.Valid {
		return nil, nil, ErrNotFound
	}
	expires, err := time.Parse(time.RFC3339, t.ExpiresAt)
	if err != nil || time.Now().UTC().After(expires) {
		return nil, nil, ErrNotFound
	}
	if lastUsed.Valid {
		t.LastUsedAt = &lastUsed.String
	}
	now := nowUTC()
	if _, err := s.DB.ExecContext(ctx, `UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, now, t.ID); err != nil {
		return nil, nil, err
	}
	return &u, &t, nil
}

// RevokeToken marks a token as revoked. A zero userID revokes any token.
func (s *Store) RevokeToken(ctx context.Context, id, userID int64) error {
	query := `UPDATE api_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`
	args := []any{nowUTC(), id}
	if userID != 0 {
		query += ` AND user_id = ?`
		args = append(args, userID)
	}
	res, err := s.DB.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// RevokeAllTokens revokes every active token of a user.
func (s *Store) RevokeAllTokens(ctx context.Context, userID int64) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`, nowUTC(), userID)
	return err
}

// RevokeAllTokensExcept revokes every active token of a user except the one
// that performed a self-service password change, so the operator stays signed
// in while other sessions are terminated.
func (s *Store) RevokeAllTokensExcept(ctx context.Context, userID, keepTokenID int64) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE api_tokens SET revoked_at = ? WHERE user_id = ? AND id <> ? AND revoked_at IS NULL`,
		nowUTC(), userID, keepTokenID)
	return err
}

// ListTokens returns tokens for a user (or all users when userID is 0).
func (s *Store) ListTokens(ctx context.Context, userID int64) ([]Token, error) {
	query := `SELECT id, user_id, name, created_at, expires_at, last_used_at, revoked_at FROM api_tokens`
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
	var out []Token
	for rows.Next() {
		var t Token
		var lastUsed, revoked sql.NullString
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.CreatedAt, &t.ExpiresAt, &lastUsed, &revoked); err != nil {
			return nil, err
		}
		if lastUsed.Valid {
			t.LastUsedAt = &lastUsed.String
		}
		if revoked.Valid {
			t.RevokedAt = &revoked.String
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteExpiredTokens removes expired or revoked tokens older than a day.
func (s *Store) DeleteExpiredTokens(ctx context.Context) error {
	cutoff := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	_, err := s.DB.ExecContext(ctx,
		`DELETE FROM api_tokens WHERE expires_at < ? OR (revoked_at IS NOT NULL AND revoked_at < ?)`,
		nowUTC(), cutoff)
	return err
}

// SanitizeAuditPayload redacts secret-looking JSON keys in audit payloads.
// It is a no-op for non-JSON data and never changes the original value.
func SanitizeAuditPayload(payload string) string {
	if payload == "" || !json.Valid([]byte(payload)) {
		return payload
	}
	var value any
	if err := json.Unmarshal([]byte(payload), &value); err != nil {
		return payload
	}
	redactSecrets(value)
	out, err := json.Marshal(value)
	if err != nil {
		return payload
	}
	return string(out)
}

func redactSecrets(value any) {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if isSecretKey(key) {
				v[key] = "***"
				continue
			}
			redactSecrets(child)
		}
	case []any:
		for _, child := range v {
			redactSecrets(child)
		}
	}
}

func isSecretKey(key string) bool {
	lower := strings.ToLower(key)
	// Identifiers are useful in audit trails and are not credentials.
	if lower == "id" || strings.HasSuffix(lower, "_id") {
		return false
	}
	for _, fragment := range []string{
		"password", "passwd", "secret", "token", "api_key", "private_key",
		"credential", "authorization",
	} {
		if strings.Contains(lower, fragment) {
			return true
		}
	}
	return false
}

// AddAudit appends an audit event, masking secrets even if a caller passes a
// raw request body as the payload.
func (s *Store) AddAudit(ctx context.Context, actor, action, resource, ip, payload string) error {
	payload = SanitizeAuditPayload(payload)
	if len(payload) > 4096 {
		payload = payload[:4096]
	}
	_, err := s.DB.ExecContext(ctx,
		`INSERT INTO audit_events (actor, action, resource, ip, payload) VALUES (?, ?, ?, ?, ?)`,
		actor, action, resource, ip, payload)
	return err
}

// ListAudit returns the newest audit events.
func (s *Store) ListAudit(ctx context.Context, limit, offset int) ([]AuditEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, actor, action, resource, ip, payload, created_at
		 FROM audit_events ORDER BY id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var e AuditEvent
		if err := rows.Scan(&e.ID, &e.Actor, &e.Action, &e.Resource, &e.IP, &e.Payload, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CreateJob enqueues a job row.
func (s *Store) CreateJob(ctx context.Context, typ, payload, createdBy string) (*Job, error) {
	if payload == "" {
		payload = "{}"
	}
	if !json.Valid([]byte(payload)) {
		return nil, fmt.Errorf("payload must be valid JSON")
	}
	res, err := s.DB.ExecContext(ctx,
		`INSERT INTO jobs (type, status, payload, created_by, created_at) VALUES (?, 'queued', ?, ?, ?)`,
		typ, payload, createdBy, nowUTC())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.GetJob(ctx, id)
}

// GetJob returns one job.
func (s *Store) GetJob(ctx context.Context, id int64) (*Job, error) {
	var j Job
	var started, finished sql.NullString
	err := s.DB.QueryRowContext(ctx,
		`SELECT id, type, status, progress, payload, result, error, created_by, created_at, started_at, finished_at
		 FROM jobs WHERE id = ?`, id).
		Scan(&j.ID, &j.Type, &j.Status, &j.Progress, &j.Payload, &j.Result, &j.Error, &j.CreatedBy, &j.CreatedAt, &started, &finished)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if started.Valid {
		j.StartedAt = &started.String
	}
	if finished.Valid {
		j.FinishedAt = &finished.String
	}
	return &j, nil
}

// ListJobs returns the newest jobs.
func (s *Store) ListJobs(ctx context.Context, limit int) ([]Job, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx,
		`SELECT id, type, status, progress, payload, result, error, created_by, created_at, started_at, finished_at
		 FROM jobs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		var j Job
		var started, finished sql.NullString
		if err := rows.Scan(&j.ID, &j.Type, &j.Status, &j.Progress, &j.Payload, &j.Result, &j.Error, &j.CreatedBy, &j.CreatedAt, &started, &finished); err != nil {
			return nil, err
		}
		if started.Valid {
			j.StartedAt = &started.String
		}
		if finished.Valid {
			j.FinishedAt = &finished.String
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// RecoverRunningJobs marks jobs left "running" by a crash or restart as
// failed. Re-running them blindly could repeat a half-applied destructive
// operation, so an operator (or a new job) decides whether to retry.
func (s *Store) RecoverRunningJobs(ctx context.Context) (int64, error) {
	res, err := s.DB.ExecContext(ctx,
		`UPDATE jobs SET status = 'failed', error = ?, finished_at = ?, progress = ''
		 WHERE status = 'running'`, "interrupted by daemon restart", nowUTC())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetJobStatus updates a job state and timestamps.
func (s *Store) SetJobStatus(ctx context.Context, id int64, status, result, errMsg string) error {
	now := nowUTC()
	query := `UPDATE jobs SET status = ?, result = ?, error = ?`
	args := []any{status, result, errMsg}
	switch status {
	case "running":
		query += `, started_at = ?`
		args = append(args, now)
	case "done", "failed":
		query += `, finished_at = ?`
		args = append(args, now)
	}
	query += ` WHERE id = ?`
	args = append(args, id)
	_, err := s.DB.ExecContext(ctx, query, args...)
	return err
}

// SetJobProgress stores the current human-readable stage of a running job.
// It never changes the job status, so the UI can poll it while work continues.
func (s *Store) SetJobProgress(ctx context.Context, id int64, progress string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE jobs SET progress = ? WHERE id = ?`, progress, id)
	return err
}

// QueuedJobIDs returns ids of jobs waiting to run, oldest first.
func (s *Store) QueuedJobIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id FROM jobs WHERE status = 'queued' ORDER BY id`)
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

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func requireAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
