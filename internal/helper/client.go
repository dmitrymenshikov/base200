package helper

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/mail"
)

// Client talks to the root helper over a Unix socket.
type Client struct {
	Socket  string
	Timeout time.Duration
}

// NewClient creates a helper client.
func NewClient(socket string) *Client {
	return &Client{Socket: socket, Timeout: 3 * time.Second}
}

// Call performs one helper request with the default timeout.
func (c *Client) Call(op string, params map[string]string) (Response, error) {
	return c.CallLong(op, params, c.Timeout)
}

// maxHelperResponse caps one helper reply. A log tail is base64-encoded, so a
// 512 KiB payload arrives as ~700 KiB of JSON; a single Read() used to truncate
// anything larger than the socket buffer and break with "unexpected end of
// JSON input".
const maxHelperResponse = 8 << 20

// CallLong performs a helper request with an explicit timeout (apt operations).
func (c *Client) CallLong(op string, params map[string]string, timeout time.Duration) (Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return Response{}, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(timeout))
	req := Request{Op: op, Params: params}
	data, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	if _, err := conn.Write(append(data, '\n')); err != nil {
		return Response{}, err
	}
	// The helper closes the connection after one reply, so read to EOF but
	// never let a broken helper exhaust our memory.
	buf, err := io.ReadAll(io.LimitReader(conn, maxHelperResponse+1))
	if err != nil {
		return Response{}, err
	}
	if len(buf) > maxHelperResponse {
		return Response{}, fmt.Errorf("helper response exceeds %d bytes", maxHelperResponse)
	}
	var resp Response
	if err := json.Unmarshal(buf, &resp); err != nil {
		return Response{}, err
	}
	if !resp.OK {
		return resp, fmt.Errorf("helper: %s", resp.Error)
	}
	return resp, nil
}

// Ping checks helper availability.
func (c *Client) Ping() error {
	_, err := c.Call(OpPing, nil)
	return err
}

// SystemctlStatus returns the status of an allowlisted unit.
func (c *Client) SystemctlStatus(unit string) (string, error) {
	resp, err := c.Call(OpSystemctlStatus, map[string]string{"unit": unit})
	if err != nil {
		return "", err
	}
	return resp.Data["status"], nil
}

// UnitEnabled returns the raw `systemctl is-enabled` state (enabled, disabled,
// static, masked, ...). A disabled unit is not an RPC error.
func (c *Client) UnitEnabled(unit string) (string, error) {
	resp, err := c.Call(OpUnitEnabled, map[string]string{"unit": unit})
	if err != nil {
		return "", err
	}
	return resp.Data["status"], nil
}

// SystemReboot makes sure the listed units are enabled at boot and schedules a
// graceful `systemctl reboot`. It returns the units it had to enable and any
// non-fatal warnings. The actual reboot happens after the RPC response has
// been delivered, so the caller can report it to the user.
func (c *Client) SystemReboot(units []string) ([]string, []string, error) {
	resp, err := c.CallLong(OpSystemReboot, map[string]string{"units": strings.Join(units, ",")}, 30*time.Second)
	if err != nil {
		return nil, nil, err
	}
	return splitList(resp.Data["enabled"]), splitList(resp.Data["warnings"]), nil
}

func splitList(value string) []string {
	if value == "" {
		return []string{}
	}
	return strings.Split(value, ",")
}

// UpdateStatus is the helper's report about the detached update unit.
type UpdateStatus struct {
	State     string
	Running   bool
	Installed []byte
	LogPath   string
	LogTail   []byte
}

// UpdateStart starts the fixed `base200 update` command in a detached
// systemd transient unit. It takes no arguments.
func (c *Client) UpdateStart() error {
	resp, err := c.CallLong(OpUpdateStart, nil, 30*time.Second)
	if err != nil {
		return err
	}
	if resp.Data["status"] != "started" {
		return fmt.Errorf("unexpected helper response")
	}
	return nil
}

// UpdateStatus returns the update unit state, installed.json and log tail.
func (c *Client) UpdateStatus() (UpdateStatus, error) {
	resp, err := c.Call(OpUpdateStatus, nil)
	if err != nil {
		return UpdateStatus{}, err
	}
	out := UpdateStatus{
		State:   resp.Data["state"],
		Running: resp.Data["running"] == "1",
		LogPath: resp.Data["log_path"],
	}
	if raw := resp.Data["installed_b64"]; raw != "" {
		if data, err := base64.StdEncoding.DecodeString(raw); err == nil {
			out.Installed = data
		}
	}
	if raw := resp.Data["log_tail_b64"]; raw != "" {
		if data, err := base64.StdEncoding.DecodeString(raw); err == nil {
			out.LogTail = data
		}
	}
	return out, nil
}

// Mkdir creates a managed directory with the given octal mode.
func (c *Client) Mkdir(path string, mode int) error {
	_, err := c.Call(OpMkdir, map[string]string{
		"path": path, "mode": fmt.Sprintf("%o", mode),
	})
	return err
}

// ReadFile reads a root-owned file under a managed path.
func (c *Client) ReadFile(path string) (bool, []byte, error) {
	resp, err := c.Call(OpReadFile, map[string]string{"path": path})
	if err != nil {
		return false, nil, err
	}
	if resp.Data["exists"] != "1" {
		return false, nil, nil
	}
	data, err := base64.StdEncoding.DecodeString(resp.Data["content_b64"])
	return true, data, err
}

// ReadFileTail returns at most the last 1 MiB of a file and reports whether
// the beginning was truncated. Log listings use it so a multi-gigabyte log
// never has to be read into memory.
func (c *Client) ReadFileTail(path string) (bool, []byte, bool, error) {
	resp, err := c.Call(OpReadFile, map[string]string{"path": path, "tail": "1"})
	if err != nil {
		return false, nil, false, err
	}
	if resp.Data["exists"] != "1" {
		return false, nil, false, nil
	}
	data, err := base64.StdEncoding.DecodeString(resp.Data["content_b64"])

	return true, data, resp.Data["truncated"] == "1", err
}

// RemovePath deletes a generated config or a whole site directory.
func (c *Client) RemovePath(path string, recursive bool) error {
	v := "0"
	if recursive {
		v = "1"
	}
	_, err := c.Call(OpRemovePath, map[string]string{"path": path, "recursive": v})
	return err
}

// MoveSite moves a site directory to another owner's home and chowns it.
func (c *Client) MoveSite(src, dst, owner string) error {
	_, err := c.CallLong(OpMoveSite, map[string]string{
		"src": filepath.Clean(src), "dst": filepath.Clean(dst), "owner": owner,
	}, 60*time.Second)
	return err
}

// Chown changes ownership of a managed file or site directory.
func (c *Client) Chown(path, owner string, recursive bool) error {
	v := "0"
	if recursive {
		v = "1"
	}
	_, err := c.Call(OpChown, map[string]string{
		"path": path, "owner": owner, "recursive": v,
	})
	return err
}

// Chmod applies directory and file modes recursively under a managed path.
// Used to make site files writable by both the site owner and the SFTP group.
func (c *Client) Chmod(path string, dirMode, fileMode int) error {
	_, err := c.Call(OpChmod, map[string]string{
		"path": path, "dir_mode": fmt.Sprintf("%o", dirMode), "file_mode": fmt.Sprintf("%o", fileMode),
	})
	return err
}

// NginxTest runs `nginx -t` through the helper. The output is returned even
// when the configuration is invalid.
func (c *Client) NginxTest() (bool, string, error) {
	resp, err := c.Call(OpNginxTest, nil)
	if err != nil {
		return false, "", err
	}
	return resp.Data["valid"] == "1", resp.Data["output"], nil
}

// NginxReload reloads nginx after a successful config test.
func (c *Client) NginxReload() error {
	_, err := c.Call(OpNginxReload, nil)
	return err
}

// BackupCreate produces a gzip tar archive and returns path/size/checksum.
func (c *Client) BackupCreate(kind, name, sites, dumps string, compressionLevel int) (string, int64, string, error) {
	resp, err := c.CallLong(OpBackupCreate, map[string]string{
		"kind": kind, "name": name, "sites": sites, "dumps": dumps,
		"compression_level": strconv.Itoa(compressionLevel),
	}, 10*time.Minute)
	if err != nil {
		return "", 0, "", err
	}
	size, _ := strconv.ParseInt(resp.Data["size"], 10, 64)
	return resp.Data["path"], size, resp.Data["checksum"], nil
}

// BackupRestore extracts site files into /var/www and returns the paths of
// any SQL dumps that were placed into the backup directory for the core to
// apply to their databases.
func (c *Client) BackupRestore(kind, path string) ([]string, error) {
	resp, err := c.CallLong(OpBackupRestore, map[string]string{
		"kind": kind, "path": path,
	}, 10*time.Minute)
	if err != nil {
		return nil, err
	}
	if resp.Data["dumps"] == "" {
		return nil, nil
	}
	return strings.Split(resp.Data["dumps"], ","), nil
}

// BackupDelete removes an archive file during rotation.
func (c *Client) BackupDelete(path string) error {
	_, err := c.Call(OpBackupDelete, map[string]string{"path": path})
	return err
}

// WriteBasicAuthFile creates an htpasswd file for a site.
func (c *Client) WriteBasicAuthFile(path, user, password string) error {
	_, err := c.Call(OpBasicAuthFile, map[string]string{
		"path": path, "user": user, "password": password,
	})
	return err
}

// Fail2banBanned returns the list of currently banned addresses.
func (c *Client) Fail2banBanned() (string, error) {
	resp, err := c.Call(OpFail2banBanned, nil)
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// UFW runs a firewall action (status/enable/disable/allow/deny).
func (c *Client) UFW(action string, port int) (string, error) {
	resp, err := c.Call(OpUFW, map[string]string{
		"action": action, "port": strconv.Itoa(port),
	})
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// Certbot runs a fixed certbot invocation through the helper.
func (c *Client) Certbot(action, domains string, dryRun bool, certPath string) (string, error) {
	v := "0"
	if dryRun {
		v = "1"
	}
	resp, err := c.CallLong(OpCertbot, map[string]string{
		"action": action, "domains": domains, "dry_run": v, "cert_path": certPath,
	}, 5*time.Minute)
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// CertInfo reads expiry, issuer and contents of a LetsEncrypt certificate.
func (c *Client) CertInfo(certPath string) (string, []byte, error) {
	resp, err := c.Call(OpCertInfo, map[string]string{"cert_path": certPath})
	if err != nil {
		return "", nil, err
	}
	content, err := base64.StdEncoding.DecodeString(resp.Data["content_b64"])
	if err != nil {
		return "", nil, err
	}
	return resp.Data["output"], content, nil
}

// ReadCertFile reads a file from /etc/letsencrypt/live (the private key has no
// certificate to parse, so CertInfo cannot be used for it).
func (c *Client) ReadCertFile(certPath string) ([]byte, error) {
	resp, err := c.Call(OpCertRead, map[string]string{"cert_path": certPath})
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(resp.Data["content_b64"])
}

// ServicePackages installs or removes a managed apt package.
func (c *Client) ServicePackages(pkg, action string) (string, error) {
	resp, err := c.CallLong(OpServicePackages, map[string]string{
		"package": pkg, "action": action,
	}, 20*time.Minute)
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// ServiceUnit runs a systemctl action on an allowlisted unit.
func (c *Client) ServiceUnit(unit, action string) (string, error) {
	resp, err := c.CallLong(OpServiceUnit, map[string]string{"unit": unit, "action": action}, 60*time.Second)
	if err != nil {
		return "", err
	}
	return resp.Data["status"], nil
}

// MailInstall installs the send-only Postfix package and writes its base
// configuration. Apt may take minutes, so the timeout is long.
func (c *Client) MailInstall(mailname string) (string, error) {
	resp, err := c.CallLong(OpMailInstall, map[string]string{"mailname": mailname}, 20*time.Minute)
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// MailApply regenerates main.cf/sasl_passwd and restarts Postfix.
func (c *Client) MailApply(params map[string]string) error {
	_, err := c.CallLong(OpMailApply, params, 30*time.Second)
	return err
}

// MailStatus reports whether Postfix/sendmail exist, whether the unit is
// active and whether a smarthost password is stored.
func (c *Client) MailStatus() (installed, active, hasPassword bool, err error) {
	resp, err := c.Call(OpMailStatus, nil)
	if err != nil {
		return false, false, false, err
	}
	return resp.Data["installed"] == "1", resp.Data["active"] == "active", resp.Data["has_password"] == "1", nil
}

// MailQueue returns the raw `postqueue -p` output and its entry count.
func (c *Client) MailQueue() (string, int, error) {
	resp, err := c.Call(OpMailQueue, nil)
	if err != nil {
		return "", 0, err
	}
	count, _ := strconv.Atoi(resp.Data["count"])
	return resp.Data["queue"], count, nil
}

// MailConnections samples active outbound SMTP connections.
func (c *Client) MailConnections() ([]mail.SMTPConnection, error) {
	resp, err := c.Call(OpMailConnections, nil)
	if err != nil {
		return nil, err
	}
	var out []mail.SMTPConnection
	if raw := resp.Data["connections"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// WorkerApply creates/updates and starts a generated site worker unit.
func (c *Client) WorkerApply(spec WorkerSpec) error {
	_, err := c.CallLong(OpWorkerApply, map[string]string{
		"unit": spec.Unit, "username": spec.Username, "workdir": spec.Workdir,
		"command": spec.Command, "description": spec.Description,
	}, 30*time.Second)
	return err
}

// WorkerDelete stops and removes a generated site worker unit.
func (c *Client) WorkerDelete(unit string) error {
	_, err := c.Call(OpWorkerDelete, map[string]string{"unit": unit})
	return err
}

// RabbitMQUser creates or updates the shared RabbitMQ account.
func (c *Client) RabbitMQUser(username, password string) error {
	_, err := c.CallLong(OpRabbitUser, map[string]string{
		"username": username, "password": password,
	}, 30*time.Second)
	return err
}

// SSHDTest validates the generated sshd configuration.
func (c *Client) SSHDTest() (bool, string, error) {
	resp, err := c.Call(OpSSHDTest, nil)
	if err != nil {
		return false, "", err
	}
	return resp.Data["valid"] == "1", resp.Data["output"], nil
}

// SSHDReload reloads the ssh daemon after a successful config test.
func (c *Client) SSHDReload() error {
	_, err := c.Call(OpSSHDReload, nil)
	return err
}

// SFTPAccount creates or removes a system SFTP account.
func (c *Client) SFTPAccount(action, username, home, password, publicKey string) error {
	_, err := c.Call(OpSFTPAccount, map[string]string{
		"action": action, "username": username, "home": home,
		"password": password, "public_key": publicKey,
	})
	return err
}

// SFTPAccountUpdate rotates the password and/or key of an extra SFTP login.
// clearKey removes the per-login authorized_keys file.
func (c *Client) SFTPAccountUpdate(username, home, password, publicKey string, clearKey bool) error {
	params := map[string]string{
		"action": "update", "username": username, "home": home,
		"password": password, "public_key": publicKey,
	}
	if clearKey {
		params["clear_key"] = "1"
	}
	_, err := c.Call(OpSFTPAccount, params)
	return err
}

// ConfigureUserSSH sets the shell, password and authorized_keys of a panel
// UNIX account. Empty password/key means "keep the current value"; clearKey
// removes authorized_keys.
func (c *Client) ConfigureUserSSH(username, home, password, publicKey string, sshAccess, clearKey bool) error {
	one := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	_, err := c.Call(OpUserSSH, map[string]string{
		"username": username, "home": home, "password": password,
		"public_key": publicKey, "ssh_access": one(sshAccess), "clear_key": one(clearKey),
	})
	return err
}

// PHPFPMTest runs `php-fpm<version> -t` through the helper.
func (c *Client) PHPFPMTest(version string) (bool, string, error) {
	resp, err := c.Call(OpPHPFPMTest, map[string]string{"version": version})
	if err != nil {
		return false, "", err
	}
	return resp.Data["valid"] == "1", resp.Data["output"], nil
}

// PHPFPMReload reloads the version-specific php-fpm service.
func (c *Client) PHPFPMReload(version string) error {
	_, err := c.Call(OpPHPFPMReload, map[string]string{"version": version})
	return err
}

// PHPModule enables or disables an extension with phpenmod/phpdismod.
func (c *Client) PHPModule(version, module, action string) error {
	_, err := c.Call(OpPHPModule, map[string]string{
		"version": version, "module": module, "action": action,
	})
	return err
}

// PHPPackages installs or removes apt packages named php<version>-<pkg>.
// Installation may take minutes, so it uses a long helper timeout.
func (c *Client) PHPPackages(version, action string, packages []string, ppa bool) (string, error) {
	v := "0"
	if ppa {
		v = "1"
	}
	resp, err := c.CallLong(OpPHPPackages, map[string]string{
		"version": version, "action": action,
		"packages": strings.Join(packages, ","), "ppa": v,
	}, 25*time.Minute)
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// ToolPackages installs or removes one developer CLI tool. apt holds the
// dpkg lock, so the helper uses a long timeout.
func (c *Client) ToolPackages(key, action string) (string, error) {
	resp, err := c.CallLong(OpToolPackages, map[string]string{
		"key": key, "action": action,
	}, 20*time.Minute)
	if err != nil {
		return "", err
	}
	return resp.Data["output"], nil
}

// PHPModuleScan returns modules enabled for FPM and every module available
// for the version, according to the real system state.
func (c *Client) PHPModuleScan(version string) (enabled, available []string, err error) {
	resp, err := c.Call(OpPHPModuleScan, map[string]string{"version": version})
	if err != nil {
		return nil, nil, err
	}
	split := func(raw string) []string {
		var out []string
		for _, part := range strings.Split(raw, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	}
	return split(resp.Data["enabled"]), split(resp.Data["available"]), nil
}

// KernelLog returns recent kernel log lines (journalctl -k) for OOM detection.
func (c *Client) KernelLog(minutes int) ([]string, error) {
	resp, err := c.Call(OpKernelLog, map[string]string{"minutes": strconv.Itoa(minutes)})
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(resp.Data["lines_b64"])
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil, nil
	}
	return strings.Split(text, "\n"), nil
}

// WriteConfig atomically writes a configuration file through the helper.
func (c *Client) WriteConfig(path, content string, mode int) error {
	_, err := c.Call(OpWriteConfig, map[string]string{
		"path":        path,
		"content_b64": base64.StdEncoding.EncodeToString([]byte(content)),
		"mode":        fmt.Sprintf("%o", mode),
	})
	return err
}

// WritePrivateConfig atomically writes a root:root 0600 file. It is used
// for php-fpm pool configs that contain decrypted DB_* credentials.
func (c *Client) WritePrivateConfig(path, content string) error {
	_, err := c.Call(OpWritePrivateConfig, map[string]string{
		"path":        path,
		"content_b64": base64.StdEncoding.EncodeToString([]byte(content)),
	})
	return err
}
