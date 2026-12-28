// Package config loads and saves Base200 configuration.
package config

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// DefaultPath is the system-wide configuration file.
const DefaultPath = "/etc/base200/config.toml"

// Config is the on-disk configuration.
type Config struct {
	PanelDomain   string `toml:"panel_domain" json:"panel_domain"`
	UpdatesMirror string `toml:"updates_mirror" json:"updates_mirror"`
	UpdatesAuto   bool   `toml:"updates_auto" json:"updates_auto"`
	APISocket     string `toml:"api_socket" json:"api_socket"`
	HelperSocket  string `toml:"helper_socket" json:"helper_socket"`
	DBPath        string `toml:"db_path" json:"db_path"`
	LogDir        string `toml:"log_dir" json:"log_dir"`
	LogLevel      string `toml:"log_level" json:"log_level"`
	PHPDefault    string `toml:"php_default" json:"php_default"`

	// Remote API (Sprint 2). Disabled by default.
	APIRemote      bool     `toml:"api_remote" json:"api_remote"`
	APIBind        string   `toml:"api_bind" json:"api_bind"`
	APIPort        int      `toml:"api_port" json:"api_port"`
	APIAllowlist   []string `toml:"api_allowlist" json:"api_allowlist"`
	APICORSOrigins []string `toml:"api_cors_origins" json:"api_cors_origins"`
	APITLSCert     string   `toml:"api_tls_cert" json:"api_tls_cert"`
	APITLSKey      string   `toml:"api_tls_key" json:"api_tls_key"`
	AuthTokenTTL   int      `toml:"auth_token_ttl_hours" json:"auth_token_ttl_hours"`

	// Monitoring (Sprint 3). Metrics stay in memory, never in the database.
	MetricsInterval       int     `toml:"metrics_interval_seconds" json:"metrics_interval_seconds"`
	MetricsHistoryMinutes int     `toml:"metrics_history_minutes" json:"metrics_history_minutes"`
	MetricsAlertCPU       float64 `toml:"metrics_alert_cpu" json:"metrics_alert_cpu"`
	MetricsAlertMemory    float64 `toml:"metrics_alert_memory" json:"metrics_alert_memory"`
}

// Default returns configuration suitable for a fresh Ubuntu install.
func Default() Config {
	return Config{
		PanelDomain:   "",
		UpdatesMirror: "https://release.base200.ru",
		UpdatesAuto:   false,
		APISocket:     "/run/base200/api.sock",
		HelperSocket:  "/run/base200/helper.sock",
		DBPath:        "/var/lib/base200/base200.db",
		LogDir:        "/var/log/base200",
		LogLevel:      "info",
		PHPDefault:    "8.4",

		APIRemote:      false,
		APIBind:        "0.0.0.0",
		APIPort:        8443,
		APIAllowlist:   nil,
		APICORSOrigins: nil,
		APITLSCert:     "/var/lib/base200/tls/server.crt",
		APITLSKey:      "/var/lib/base200/tls/server.key",
		AuthTokenTTL:   24,

		MetricsInterval:       1,
		MetricsHistoryMinutes: 60,
		MetricsAlertCPU:       90,
		MetricsAlertMemory:    90,
	}
}

// Load reads path, falling back to defaults for missing files.
func Load(path string) (Config, error) {
	cfg := Default()
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return cfg, fmt.Errorf("decode %s: %w", path, err)
	}
	return cfg, nil
}

// Marshal encodes cfg as TOML.
func Marshal(cfg Config) ([]byte, error) {
	var buf bytes.Buffer
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Set assigns a value to a known key.
func (c *Config) Set(key, value string) error {
	switch key {
	case "panel.domain":
		c.PanelDomain = value
	case "updates.mirror":
		c.UpdatesMirror = value
	case "updates.auto":
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("updates.auto must be true or false")
		}
		c.UpdatesAuto = v
	case "api.socket":
		c.APISocket = value
	case "helper.socket":
		c.HelperSocket = value
	case "db.path":
		c.DBPath = value
	case "log.dir":
		c.LogDir = value
	case "log.level":
		c.LogLevel = value
	case "php.default":
		c.PHPDefault = value
	case "api.remote":
		v, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("api.remote must be true or false")
		}
		c.APIRemote = v
	case "api.bind":
		c.APIBind = value
	case "api.port":
		v, err := strconv.Atoi(value)
		if err != nil || v < 1 || v > 65535 {
			return fmt.Errorf("api.port must be 1..65535")
		}
		c.APIPort = v
	case "api.allowlist":
		c.APIAllowlist = splitList(value)
	case "api.cors_origins":
		c.APICORSOrigins = splitList(value)
	case "api.tls_cert":
		c.APITLSCert = value
	case "api.tls_key":
		c.APITLSKey = value
	case "auth.token_ttl_hours":
		v, err := strconv.Atoi(value)
		if err != nil || v < 1 || v > 8760 {
			return fmt.Errorf("auth.token_ttl_hours must be 1..8760")
		}
		c.AuthTokenTTL = v
	case "metrics.interval":
		v, err := strconv.Atoi(value)
		if err != nil || v < 1 || v > 60 {
			return fmt.Errorf("metrics.interval must be 1..60 seconds")
		}
		c.MetricsInterval = v
	case "metrics.history_minutes":
		v, err := strconv.Atoi(value)
		if err != nil || v < 1 || v > 1440 {
			return fmt.Errorf("metrics.history_minutes must be 1..1440")
		}
		c.MetricsHistoryMinutes = v
	case "metrics.alert_cpu":
		v, err := strconv.ParseFloat(value, 64)
		if err != nil || v < 1 || v > 100 {
			return fmt.Errorf("metrics.alert_cpu must be 1..100")
		}
		c.MetricsAlertCPU = v
	case "metrics.alert_memory":
		v, err := strconv.ParseFloat(value, 64)
		if err != nil || v < 1 || v > 100 {
			return fmt.Errorf("metrics.alert_memory must be 1..100")
		}
		c.MetricsAlertMemory = v
	default:
		return fmt.Errorf("unknown key %q", key)
	}
	return nil
}

// Get returns a value for a known key.
func (c Config) Get(key string) (string, error) {
	switch key {
	case "panel.domain":
		return c.PanelDomain, nil
	case "updates.mirror":
		return c.UpdatesMirror, nil
	case "updates.auto":
		return strconv.FormatBool(c.UpdatesAuto), nil
	case "api.socket":
		return c.APISocket, nil
	case "helper.socket":
		return c.HelperSocket, nil
	case "db.path":
		return c.DBPath, nil
	case "log.dir":
		return c.LogDir, nil
	case "log.level":
		return c.LogLevel, nil
	case "php.default":
		return c.PHPDefault, nil
	case "api.remote":
		return strconv.FormatBool(c.APIRemote), nil
	case "api.bind":
		return c.APIBind, nil
	case "api.port":
		return strconv.Itoa(c.APIPort), nil
	case "api.allowlist":
		return strings.Join(c.APIAllowlist, ","), nil
	case "api.cors_origins":
		return strings.Join(c.APICORSOrigins, ","), nil
	case "api.tls_cert":
		return c.APITLSCert, nil
	case "api.tls_key":
		return c.APITLSKey, nil
	case "auth.token_ttl_hours":
		return strconv.Itoa(c.AuthTokenTTL), nil
	case "metrics.interval":
		return strconv.Itoa(c.MetricsInterval), nil
	case "metrics.history_minutes":
		return strconv.Itoa(c.MetricsHistoryMinutes), nil
	case "metrics.alert_cpu":
		return strconv.FormatFloat(c.MetricsAlertCPU, 'f', -1, 64), nil
	case "metrics.alert_memory":
		return strconv.FormatFloat(c.MetricsAlertMemory, 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("unknown key %q", key)
	}
}

func splitList(v string) []string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
