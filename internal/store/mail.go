package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// MailSettings is the admin-configured outbound mail relay. Passwords are not
// stored here: Postfix keeps them in /etc/postfix/sasl_passwd (0600 root), and
// the UI only learns whether one is present.
type MailSettings struct {
	Mode      string `json:"mode"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	TLS       string `json:"tls"`
	UpdatedAt string `json:"updated_at"`
}

func defaultMailSettings() MailSettings {
	return MailSettings{Mode: "direct", Port: 587, TLS: "starttls"}
}

// GetMailSettings returns the saved mail settings, falling back to defaults.
func (s *Store) GetMailSettings(ctx context.Context) (*MailSettings, error) {
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT data FROM mail_settings WHERE id = 1`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		m := defaultMailSettings()
		return &m, nil
	}
	if err != nil {
		return nil, err
	}
	m := defaultMailSettings()
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			return nil, err
		}
	}
	if m.Mode == "" {
		m.Mode = "direct"
	}
	if m.Port == 0 {
		m.Port = 587
	}
	if m.TLS == "" {
		m.TLS = "starttls"
	}
	return &m, nil
}

// SaveMailSettings persists the settings as a single JSON row.
func (s *Store) SaveMailSettings(ctx context.Context, m *MailSettings) error {
	m.UpdatedAt = nowUTC()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO mail_settings (id, data) VALUES (1, ?)
		 ON CONFLICT(id) DO UPDATE SET data = excluded.data`, string(data))
	return err
}
