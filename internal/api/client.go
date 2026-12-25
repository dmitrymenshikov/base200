package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/metrics"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// Client is a thin Unix-socket client for the local API.
type Client struct {
	Socket string
}

// Long-running operations answer only when the work is finished: certbot
// issues a certificate in tens of seconds (a renewal of several domains takes
// minutes) while the interactive deadline is five seconds. A short deadline
// made `base200 ssl issue` report "core unavailable" after the daemon had
// already issued the certificate.
const slowTimeout = 10 * time.Minute

func (c *Client) httpClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", c.Socket)
		},
	}
	return &http.Client{Transport: transport, Timeout: timeout}
}

func (c *Client) request(method, path string, body any) ([]byte, error) {
	return c.requestWithTimeout(5*time.Second, method, path, body)
}

// slowRequest is request with the certbot-sized deadline.
func (c *Client) slowRequest(method, path string, body any) ([]byte, error) {
	return c.requestWithTimeout(slowTimeout, method, path, body)
}

func (c *Client) requestWithTimeout(timeout time.Duration, method, path string, body any) ([]byte, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "http://base200"+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient(timeout).Do(req)
	if err != nil {
		return nil, fmt.Errorf("ядро Base200 недоступно (сокет %s). Проверьте: systemctl status base200d", c.Socket)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &env) == nil && env.Error.Message != "" {
			return nil, fmt.Errorf("%s: %s", env.Error.Code, env.Error.Message)
		}
		return nil, fmt.Errorf("daemon returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return data, nil
}

// GetStatus fetches /api/v1/system/status.
func (c *Client) GetStatus() (map[string]any, error) {
	data, err := c.request(http.MethodGet, "/api/v1/system/status", nil)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Reboot schedules a graceful system reboot through the root helper.
func (c *Client) Reboot() (map[string]any, error) {
	data, err := c.request(http.MethodPost, "/api/v1/system/reboot", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetConfig fetches /api/v1/system/config.
func (c *Client) GetConfig() (config.Config, error) {
	data, err := c.request(http.MethodGet, "/api/v1/system/config", nil)
	if err != nil {
		return config.Config{}, err
	}
	var out config.Config
	if err := json.Unmarshal(data, &out); err != nil {
		return config.Config{}, err
	}
	return out, nil
}

// SetConfig updates a configuration key through the daemon.
func (c *Client) SetConfig(key, value string) error {
	_, err := c.request(http.MethodPatch, "/api/v1/system/config", map[string]string{
		"key": key, "value": value,
	})
	return err
}

// ListUsers returns all panel users.
func (c *Client) ListUsers() ([]store.User, error) {
	data, err := c.request(http.MethodGet, "/api/v1/users", nil)
	if err != nil {
		return nil, err
	}
	var out []store.User
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateUser patches a user through the local API.
func (c *Client) UpdateUser(id int64, patch map[string]any) (*store.User, error) {
	data, err := c.request(http.MethodPatch, "/api/v1/users/"+strconv.FormatInt(id, 10), patch)
	if err != nil {
		return nil, err
	}
	var out store.User
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteUser removes a user through the local API.
func (c *Client) DeleteUser(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/users/"+strconv.FormatInt(id, 10), nil)
	return err
}

// ListBackupPolicies returns policies visible to the caller.
func (c *Client) ListBackupPolicies() ([]store.BackupPolicy, error) {
	data, err := c.request(http.MethodGet, "/api/v1/backups/policies", nil)
	if err != nil {
		return nil, err
	}
	var out []store.BackupPolicy
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateBackupPolicy stores a new backup policy.
func (c *Client) CreateBackupPolicy(req map[string]any) (*store.BackupPolicy, error) {
	data, err := c.request(http.MethodPost, "/api/v1/backups/policies", req)
	if err != nil {
		return nil, err
	}
	var out store.BackupPolicy
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RunBackup enqueues a backup job.
func (c *Client) RunBackup(policyID int64) (*store.Job, error) {
	data, err := c.request(http.MethodPost, "/api/v1/backups/run",
		map[string]int64{"policy_id": policyID})
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListBackups returns backup archives.
func (c *Client) ListBackups() ([]store.Backup, error) {
	data, err := c.request(http.MethodGet, "/api/v1/backups", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Backup
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RestoreBackup enqueues a restore job.
func (c *Client) RestoreBackup(id int64) (*store.Job, error) {
	data, err := c.request(http.MethodPost, "/api/v1/backups/restore",
		map[string]int64{"backup_id": id})
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteBackup removes a backup archive and its record.
func (c *Client) DeleteBackup(id int64) error {
	_, err := c.request(http.MethodDelete, fmt.Sprintf("/api/v1/backups/archive/%d", id), nil)
	return err
}

// PanelBackup enqueues a backup of Base200's own data.
func (c *Client) PanelBackup() (*store.Job, error) {
	data, err := c.request(http.MethodPost, "/api/v1/system/backups", nil)
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListSiteFeatures returns feature flags of a site.
func (c *Client) ListSiteFeatures(id int64) ([]store.Feature, error) {
	data, err := c.request(http.MethodGet, "/api/v1/sites/"+strconv.FormatInt(id, 10)+"/features", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Feature
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetSiteFeatures applies feature flags and re-applies the site config.
func (c *Client) SetSiteFeatures(id int64, features map[string]map[string]string) ([]store.Feature, error) {
	data, err := c.request(http.MethodPut, "/api/v1/sites/"+strconv.FormatInt(id, 10)+"/features",
		map[string]any{"features": features})
	if err != nil {
		return nil, err
	}
	var out []store.Feature
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// BannedIPs returns fail2ban's banned address list.
func (c *Client) BannedIPs() (string, error) {
	data, err := c.request(http.MethodGet, "/api/v1/security/banned", nil)
	if err != nil {
		return "", err
	}
	var out struct {
		Raw string `json:"raw"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return out.Raw, nil
}

// UFW runs a firewall action and returns its output.
func (c *Client) UFW(action string, port int) (string, error) {
	data, err := c.request(http.MethodPost, "/api/v1/security/ufw",
		map[string]any{"action": action, "port": port})
	if err != nil {
		return "", err
	}
	var out struct {
		Raw string `json:"raw"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	return out.Raw, nil
}

// ListCron returns cron jobs visible to the caller.
func (c *Client) ListCron() ([]store.CronJob, error) {
	data, err := c.request(http.MethodGet, "/api/v1/cron", nil)
	if err != nil {
		return nil, err
	}
	var out []store.CronJob
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateCronJob stores a new scheduled command.
func (c *Client) CreateCronJob(req map[string]any) (*store.CronJob, error) {
	data, err := c.request(http.MethodPost, "/api/v1/cron", req)
	if err != nil {
		return nil, err
	}
	var out store.CronJob
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteCronJob removes a scheduled command.
func (c *Client) DeleteCronJob(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/cron/"+strconv.FormatInt(id, 10), nil)
	return err
}

// ListCertificates returns certificate metadata including days_left.
func (c *Client) ListCertificates() ([]map[string]any, error) {
	data, err := c.request(http.MethodGet, "/api/v1/ssl/certificates", nil)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// IssueCertificate requests a certbot certificate for a site (0 = panel).
func (c *Client) IssueCertificate(req map[string]any) (map[string]any, error) {
	data, err := c.slowRequest(http.MethodPost, "/api/v1/ssl/issue", req)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RenewCertificates runs certbot renew (optionally dry-run).
func (c *Client) RenewCertificates(dryRun bool) (map[string]any, error) {
	data, err := c.slowRequest(http.MethodPost, "/api/v1/ssl/renew", map[string]bool{"dry_run": dryRun})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RevokeCertificate revokes a certificate by id.
func (c *Client) RevokeCertificate(id int64) error {
	_, err := c.request(http.MethodPost, "/api/v1/ssl/revoke", map[string]int64{"id": id})
	return err
}

// SSLRenewedHook is invoked by the certbot deploy hook.
func (c *Client) SSLRenewedHook() error {
	_, err := c.request(http.MethodPost, "/api/v1/system/ssl/renewed", nil)
	return err
}

// ListServices returns the managed service registry.
func (c *Client) ListServices() ([]store.Service, error) {
	data, err := c.request(http.MethodGet, "/api/v1/services", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Service
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// InstallService enqueues an install job.
func (c *Client) InstallService(name string) (*store.Job, error) {
	data, err := c.request(http.MethodPost, "/api/v1/services/"+name+"/install", nil)
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RemoveService enqueues a removal job.
func (c *Client) RemoveService(name string) (*store.Job, error) {
	data, err := c.request(http.MethodDelete, "/api/v1/services/"+name, nil)
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ServiceAction starts, stops or restarts a service.
func (c *Client) ServiceAction(name, action string) error {
	_, err := c.request(http.MethodPost, "/api/v1/services/"+name+"/action",
		map[string]string{"action": action})
	return err
}

// UpdateServiceConfig applies port/memory/bind settings.
func (c *Client) UpdateServiceConfig(name string, patch map[string]any) (*store.Service, error) {
	data, err := c.request(http.MethodPatch, "/api/v1/services/"+name, patch)
	if err != nil {
		return nil, err
	}
	var out store.Service
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetUserSites returns site ids owned by a user.
func (c *Client) GetUserSites(userID int64) ([]int64, error) {
	data, err := c.request(http.MethodGet, "/api/v1/users/"+strconv.FormatInt(userID, 10)+"/sites", nil)
	if err != nil {
		return nil, err
	}
	var out []int64
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// SetUserSites replaces the sites owned by a user.
func (c *Client) SetUserSites(userID int64, siteIDs []int64) error {
	_, err := c.request(http.MethodPut, "/api/v1/users/"+strconv.FormatInt(userID, 10)+"/sites",
		map[string]any{"site_ids": siteIDs})
	return err
}

// ListSFTP returns SFTP accounts visible to the caller.
func (c *Client) ListSFTP() ([]store.SFTPAccount, error) {
	data, err := c.request(http.MethodGet, "/api/v1/sftp", nil)
	if err != nil {
		return nil, err
	}
	var out []store.SFTPAccount
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateSFTP creates a system SFTP account. The returned password is only
// available in this response.
func (c *Client) CreateSFTP(req map[string]any) (*store.SFTPAccount, string, error) {
	data, err := c.request(http.MethodPost, "/api/v1/sftp", req)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		Account  store.SFTPAccount `json:"account"`
		Password string            `json:"password"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, "", err
	}
	return &out.Account, out.Password, nil
}

// SetSFTPActive enables or disables an SFTP account.
func (c *Client) SetSFTPActive(id int64, active bool) error {
	_, err := c.request(http.MethodPatch, "/api/v1/sftp/"+strconv.FormatInt(id, 10),
		map[string]bool{"is_active": active})
	return err
}

// DeleteSFTP removes an SFTP account.
func (c *Client) DeleteSFTP(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/sftp/"+strconv.FormatInt(id, 10), nil)
	return err
}

// ListSites returns all virtual hosts.
func (c *Client) ListSites() ([]store.Site, error) {
	data, err := c.request(http.MethodGet, "/api/v1/sites", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Site
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateSite provisions a virtual host through the local API.
func (c *Client) CreateSite(req map[string]any) (*store.Site, error) {
	data, err := c.request(http.MethodPost, "/api/v1/sites", req)
	if err != nil {
		return nil, err
	}
	var out store.Site
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteSite removes a site and its files.
func (c *Client) DeleteSite(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/sites/"+strconv.FormatInt(id, 10), nil)
	return err
}

// ApplySite re-renders and reloads a site config.
func (c *Client) ApplySite(id int64) error {
	_, err := c.request(http.MethodPost, "/api/v1/sites/"+strconv.FormatInt(id, 10)+"/apply", nil)
	return err
}

// SetSiteActive enables or disables a site (the nginx vhost is published or
// removed on apply).
func (c *Client) SetSiteActive(id int64, active bool) error {
	_, err := c.request(http.MethodPatch, "/api/v1/sites/"+strconv.FormatInt(id, 10),
		map[string]any{"is_active": active})
	return err
}

// ListPresets returns system and custom presets.
func (c *Client) ListPresets() ([]store.Preset, error) {
	data, err := c.request(http.MethodGet, "/api/v1/presets", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Preset
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// DeletePreset removes a preset. Shared, system and in-use presets are
// rejected by the core, so there is no force/detach path.
func (c *Client) DeletePreset(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/presets/"+strconv.FormatInt(id, 10), nil)
	return err
}

// DuplicatePreset clones a preset with a new key.
func (c *Client) DuplicatePreset(id int64) (*store.Preset, error) {
	data, err := c.request(http.MethodPost, "/api/v1/presets/"+strconv.FormatInt(id, 10)+"/duplicate", nil)
	if err != nil {
		return nil, err
	}
	var out store.Preset
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RestorePresets restores all system presets to their etalon templates.
func (c *Client) RestorePresets() (int, error) {
	data, err := c.request(http.MethodPost, "/api/v1/presets/restore-defaults", nil)
	if err != nil {
		return 0, err
	}
	var out struct {
		Restored int `json:"restored"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, err
	}
	return out.Restored, nil
}

// ListPHPVersions returns the built-in PHP registry.
func (c *Client) ListPHPVersions() ([]store.PHPVersion, error) {
	data, err := c.request(http.MethodGet, "/api/v1/php/versions", nil)
	if err != nil {
		return nil, err
	}
	var out []store.PHPVersion
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListJobs returns the recent background jobs (newest first).
func (c *Client) ListJobs(limit int) ([]store.Job, error) {
	path := "/api/v1/jobs"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	data, err := c.request(http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	var out []store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// InstallPHPVersion queues an async package install and returns its job.
func (c *Client) InstallPHPVersion(version string) (*store.Job, error) {
	data, err := c.request(http.MethodPost, "/api/v1/php/versions/"+version+"/install", nil)
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdatePHPVersion toggles enabled/default state or overrides metadata.
func (c *Client) UpdatePHPVersion(version string, patch map[string]any) (*store.PHPVersion, error) {
	data, err := c.request(http.MethodPatch, "/api/v1/php/versions/"+version, patch)
	if err != nil {
		return nil, err
	}
	var out store.PHPVersion
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RefreshPHPVersions fetches lifecycle metadata from endoflife.date.
func (c *Client) RefreshPHPVersions() (int, error) {
	data, err := c.request(http.MethodPost, "/api/v1/php/versions/refresh", nil)
	if err != nil {
		return 0, err
	}
	var out struct {
		Updated int `json:"updated"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return 0, err
	}
	return out.Updated, nil
}

// ListPHPModules returns modules of one PHP version.
func (c *Client) ListPHPModules(version string) ([]store.PHPModule, error) {
	data, err := c.request(http.MethodGet, "/api/v1/php/versions/"+version+"/modules", nil)
	if err != nil {
		return nil, err
	}
	var out []store.PHPModule
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// InstallPHPModule enqueues an asynchronous module install job.
func (c *Client) InstallPHPModule(version, name string) (*store.Job, error) {
	data, err := c.request(http.MethodPost, "/api/v1/php/versions/"+version+"/modules",
		map[string]string{"name": name})
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdatePHPModule enables or disables a module synchronously.
func (c *Client) UpdatePHPModule(version, name string, enabled bool) (*store.PHPModule, error) {
	data, err := c.request(http.MethodPatch,
		"/api/v1/php/versions/"+version+"/modules/"+name, map[string]bool{"enabled": enabled})
	if err != nil {
		return nil, err
	}
	var out store.PHPModule
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RemovePHPModule enqueues a module removal job.
func (c *Client) RemovePHPModule(version, name string) (*store.Job, error) {
	data, err := c.request(http.MethodDelete,
		"/api/v1/php/versions/"+version+"/modules/"+name, nil)
	if err != nil {
		return nil, err
	}
	var out store.Job
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MetricsResponse is the payload of GET /api/v1/metrics.
type MetricsResponse struct {
	Latest  metrics.Sample   `json:"latest"`
	HasData bool             `json:"has_data"`
	History []metrics.Sample `json:"history"`
}

// GetMetrics fetches the latest sample and short history.
func (c *Client) GetMetrics(minutes int) (*MetricsResponse, error) {
	data, err := c.request(http.MethodGet, "/api/v1/metrics?minutes="+strconv.Itoa(minutes), nil)
	if err != nil {
		return nil, err
	}
	var out MetricsResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListEvents returns recent critical system events.
func (c *Client) ListEvents(limit int) ([]metrics.Event, error) {
	data, err := c.request(http.MethodGet, "/api/v1/events?limit="+strconv.Itoa(limit), nil)
	if err != nil {
		return nil, err
	}
	var out []metrics.Event
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListAudit returns recent audit events.
func (c *Client) ListAudit(limit int) ([]store.AuditEvent, error) {
	data, err := c.request(http.MethodGet, "/api/v1/audit?limit="+strconv.Itoa(limit), nil)
	if err != nil {
		return nil, err
	}
	var out []store.AuditEvent
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}
