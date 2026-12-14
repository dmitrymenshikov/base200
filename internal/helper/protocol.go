// Package helper implements the narrow root-privileged RPC used by base200d.
package helper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Operations allowed over the helper socket. Arbitrary exec is never allowed.
const (
	OpPing            = "ping"
	OpSystemctlStatus = "systemctl_status"
	OpWriteConfig     = "write_config"
	// OpWritePrivateConfig writes a root:www-data 0640 file atomically. Used
	// for php-fpm pool files that carry decrypted DB_* credentials.
	OpWritePrivateConfig = "write_private_config"
	OpMkdir              = "mkdir"
	// OpKernelLog reads recent kernel messages for the OOM detector. Only a
	// fixed journalctl invocation is allowed; the caller supplies a minute
	// count, never a free-form command or filter.
	OpKernelLog = "kernel_log"

	// Operations used by the sites/preset engine (Sprint 4). All paths are
	// validated against the same allowlist and no shell is involved.
	OpReadFile    = "read_file"
	OpListDir     = "list_dir"
	OpRemovePath  = "remove_path"
	OpChown       = "chown"
	OpChmod       = "chmod"
	OpNginxTest   = "nginx_test"
	OpNginxReload = "nginx_reload"

	// System reboot (dashboard). The helper only enables allowlisted units
	// and runs a fixed `systemctl reboot`; no caller-supplied command is ever
	// executed.
	OpUnitEnabled  = "unit_enabled"
	OpSystemReboot = "system_reboot"

	// PHP management (Sprint 5). Version, module and package names are
	// validated; only fixed command argument lists are executed.
	OpPHPFPMTest   = "php_fpm_test"
	OpPHPFPMReload = "php_fpm_reload"
	OpPHPModule    = "php_module"
	OpPHPPackages  = "php_packages"
	// OpPHPModuleScan reports modules enabled for the FPM SAPI and every
	// module available in mods-available, so the panel shows real state.
	OpPHPModuleScan = "php_modules_scan"

	// SFTP accounts and sshd (Sprint 6).
	OpSSHDTest    = "sshd_test"
	OpSSHDReload  = "sshd_reload"
	OpSFTPAccount = "sftp_account"
	// OpUserSSH toggles shell access of an existing panel UNIX account and
	// writes its authorized_keys. Only fixed, validated username/home paths.
	OpUserSSH = "user_ssh"

	// Managed services (Sprint 7).
	OpServicePackages = "service_packages"
	OpServiceUnit     = "service_unit"
	// Developer CLI tools (git, Composer, ...). The helper accepts only keys
	// from the tools registry, never a package name from the caller.
	OpToolPackages = "tool_packages"

	// Certbot integration (Sprint 8).
	OpCertbot  = "certbot"
	OpCertInfo = "cert_info"
	OpCertRead = "cert_read"

	// Web features and security (Sprint 9).
	OpBasicAuthFile  = "basic_auth_file"
	OpFail2banBanned = "fail2ban_banned"
	OpUFW            = "ufw"

	// Backups (Sprint 10).
	OpBackupCreate  = "backup_create"
	OpBackupRestore = "backup_restore"
	OpBackupDelete  = "backup_delete"

	// Databases and per-site auth (Sprint 12). Identifiers are strictly
	// validated and every command uses a fixed argument list: no shell, no
	// arbitrary SQL from the caller.
	OpDatabase       = "database"
	OpBasicAuthWrite = "basic_auth_write"
	OpBasicAuthHash  = "basic_auth_hash"

	// Per-site disk accounting (diagnostics). The helper only walks a path
	// that passed the same allowlist as read_file/list_dir.
	OpDirSize = "dirsize"
)

// Request is a single helper call.
type Request struct {
	Op     string            `json:"op"`
	Params map[string]string `json:"params,omitempty"`
}

// Response is the result of a helper call.
type Response struct {
	OK    bool              `json:"ok"`
	Data  map[string]string `json:"data,omitempty"`
	Error string            `json:"error,omitempty"`
}

var allowedPrefixes = []string{
	"/etc/base200",
	"/etc/nginx",
	"/etc/php",
	"/etc/ssh/sshd_config.d",
	"/var/lib/base200",
	"/var/log/base200",
	"/var/www",
	"/etc/redis",
	"/etc/memcached.conf",
	"/etc/postgresql",
	"/etc/fail2ban",
	"/etc/cron.d",
	"/etc/logrotate.d",
	"/var/log/nginx",
}

var allowedUnits = map[string]bool{
	"base200d": true, "base200helper": true, "nginx": true,
	"php-fpm": true, "php8.4-fpm": true, "ssh": true,
	"postgresql": true, "mysql": true, "redis-server": true, "memcached": true,
	"certbot.timer": true, "fail2ban": true, "cron": true,
}

// resolvePath resolves symlinks of the longest existing prefix and appends the
// remaining components. Validation therefore works for files that are about to
// be created, while an existing symlink that escapes an allowlisted root is
// detected before any privileged operation touches it.
func resolvePath(p string) (string, error) {
	cur := filepath.Clean(p)
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			out := resolved
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return out, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			// A loop, dangling target or permission error must not be treated
			// as "safe because it does not exist yet".
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(p), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func withinPath(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+string(filepath.Separator))
}

// ValidatePath rejects traversal, symlink escapes and paths outside the
// allowlisted prefixes. The resolved path (not just the textual one) must stay
// inside an allowlisted root.
func ValidatePath(p string) error {
	if p == "" || !filepath.IsAbs(p) {
		return fmt.Errorf("path must be absolute")
	}
	clean := filepath.Clean(p)
	if strings.Contains(clean, "..") {
		return fmt.Errorf("path traversal is not allowed")
	}
	resolved, err := resolvePath(clean)
	if err != nil {
		return fmt.Errorf("resolve path %q: %w", clean, err)
	}
	for _, prefix := range allowedPrefixes {
		resolvedPrefix, err := resolvePath(prefix)
		if err != nil {
			resolvedPrefix = prefix
		}
		if withinPath(resolved, resolvedPrefix) {
			return nil
		}
	}
	return fmt.Errorf("path %q resolves to %q outside allowed prefixes", clean, resolved)
}

// ValidateRemovePath restricts deletion to generated nginx configs and site
// directories. Recursive removal is limited to /var/www/<site-slug>.
func ValidateRemovePath(p string, recursive bool) error {
	if err := ValidatePath(p); err != nil {
		return err
	}
	clean := filepath.Clean(p)
	if recursive {
		if !strings.HasPrefix(clean, "/var/www/") || clean == "/var/www" {
			return fmt.Errorf("recursive removal is only allowed under /var/www")
		}
		name := filepath.Base(clean)
		if !regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`).MatchString(name) {
			return fmt.Errorf("invalid site directory %q", name)
		}
		return nil
	}
	if strings.HasPrefix(clean, "/etc/nginx/conf.d/base200-") ||
		strings.HasPrefix(clean, "/var/www/") {
		return nil
	}
	if strings.HasPrefix(clean, "/etc/php/") &&
		strings.Contains(clean, "/fpm/pool.d/base200-") &&
		strings.HasSuffix(clean, ".conf") {
		return nil
	}
	return fmt.Errorf("path %q is not removable", clean)
}

// ValidateChown restricts ownership changes to a few known service accounts
// and to the paths Base200 manages.
func ValidateChown(p, owner string, recursive bool) error {
	if err := ValidatePath(p); err != nil {
		return err
	}
	clean := filepath.Clean(p)
	if !strings.HasPrefix(clean, "/var/www/") && !strings.HasPrefix(clean, "/etc/nginx/conf.d/base200-") {
		return fmt.Errorf("path %q is not chownable", clean)
	}
	switch owner {
	case "root", "base200", "www-data":
	default:
		if err := ValidateSFTPUsername(owner); err != nil {
			return fmt.Errorf("owner %q is not allowed", owner)
		}
	}
	if recursive && (!strings.HasPrefix(clean, "/var/www/") || clean == "/var/www") {
		return fmt.Errorf("recursive chown is only allowed under /var/www")
	}
	return nil
}

var (
	rePHPVersion   = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	rePHPModule    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,40}$`)
	rePHPPackage   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	reSFTPUsername = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}[a-z0-9_]$`)
)

// ValidateBackupName allows only safe archive directory names.
func ValidateBackupName(name string) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString(name) {
		return fmt.Errorf("invalid backup name %q", name)
	}
	return nil
}

// ValidateBackupPath limits restore sources to the backup directory.
// Both the current .tar.gz and legacy .tar.zst archives are accepted.
func ValidateBackupPath(path string) error {
	clean := filepath.Clean(path)
	if !strings.HasPrefix(clean, "/var/lib/base200/backups/") ||
		(!strings.HasSuffix(clean, ".tar.gz") && !strings.HasSuffix(clean, ".tar.zst")) {
		return fmt.Errorf("backup path %q is not allowed", clean)
	}
	return nil
}

// ValidateBackupItem validates a site slug or database name.
func ValidateBackupItem(item string) error {
	if !regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`).MatchString(item) {
		return fmt.Errorf("invalid backup item %q", item)
	}
	return nil
}

// ValidateBackupTarget accepts either a legacy top-level site directory or a
// modern site path relative to /var/www. No "..", absolute paths or shell
// metacharacters can reach tar.
func ValidateBackupTarget(item string) error {
	if ValidateBackupItem(item) == nil {
		return nil
	}
	if !regexp.MustCompile(`^users/[a-zA-Z0-9_-]{1,32}/sites/[a-zA-Z0-9_-]{1,64}$`).MatchString(item) {
		return fmt.Errorf("invalid backup target %q", item)
	}
	return nil
}

// ValidateBasicAuthPath allows only generated htpasswd files in nginx config dir.
func ValidateBasicAuthPath(path string) error {
	clean := filepath.Clean(path)
	if !strings.HasPrefix(clean, "/etc/nginx/.base200-") || !strings.HasSuffix(clean, ".htpasswd") {
		return fmt.Errorf("path %q is not a Base200 htpasswd file", clean)
	}
	return nil
}

// ValidateCertPath allows reading only letsencrypt live certificates.
func ValidateCertPath(path string) error {
	if !strings.HasPrefix(filepath.Clean(path), "/etc/letsencrypt/live/") {
		return fmt.Errorf("cert path %q is not allowed", path)
	}
	return nil
}

// ValidateSFTPUsername validates a UNIX login that may be handed to useradd,
// userdel or usermod. It accepts the legacy b2u-*/b2s-* names as well as the
// plain logins new panel accounts use, and rejects system accounts that must
// never be managed by the panel.
func ValidateSFTPUsername(username string) error {
	if !reSFTPUsername.MatchString(username) {
		return fmt.Errorf("invalid UNIX username %q", username)
	}
	if reservedUNIXUsers[username] {
		return fmt.Errorf("UNIX username %q is reserved", username)
	}
	return nil
}

// reservedUNIXUsers are existing system or service accounts. Creating or
// deleting them through the panel would break the host, so they are refused
// even though they match the username pattern.
var reservedUNIXUsers = map[string]bool{
	"root": true, "daemon": true, "bin": true, "sys": true, "sync": true,
	"games": true, "man": true, "lp": true, "mail": true, "news": true,
	"uucp": true, "proxy": true, "www-data": true, "backup": true, "list": true,
	"irc": true, "gnats": true, "nobody": true, "messagebus": true,
	"sshd": true, "nginx": true, "postgres": true, "mysql": true, "redis": true,
	"memcached": true, "sftpusers": true, "base200": true, "base200d": true,
	"base200helper": true, "systemd-network": true, "systemd-timesync": true,
	"systemd-resolve": true, "systemd-journal": true,
}

// ValidatePHPVersion accepts only x.y version strings.
func ValidatePHPVersion(version string) error {
	if !rePHPVersion.MatchString(version) {
		return fmt.Errorf("invalid PHP version %q", version)
	}
	return nil
}

// ValidatePHPModule accepts only safe module/package suffixes.
func ValidatePHPModule(name string) error {
	if !rePHPModule.MatchString(name) {
		return fmt.Errorf("invalid PHP module %q", name)
	}
	return nil
}

// ValidatePHPPackage accepts only safe apt package suffixes.
func ValidatePHPPackage(name string) error {
	if !rePHPPackage.MatchString(name) {
		return fmt.Errorf("invalid PHP package %q", name)
	}
	return nil
}

// ValidateServicePackage restricts apt operations to the three managed services.
func ValidateServicePackage(pkg string) error {
	switch pkg {
	case "redis-server", "memcached", "postgresql", "mysql-server", "certbot", "fail2ban", "ufw", "zstd", "sshpass", "brotli":
		return nil
	}
	return fmt.Errorf("package %q is not managed", pkg)
}

var (
	reDBIdentifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)
	reDBPath       = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,128}$`)
)

// ValidateDBIdentifier accepts PostgreSQL/Redis identifiers. Reserved roles
// cannot be managed through the panel.
func ValidateDBIdentifier(value string) error {
	if !reDBIdentifier.MatchString(value) {
		return fmt.Errorf("invalid database identifier %q", value)
	}
	switch strings.ToLower(value) {
	case "postgres", "template0", "template1", "root", "base200":
		return fmt.Errorf("identifier %q is reserved", value)
	}
	return nil
}

// ValidateDBPassword rejects empty and control-character passwords.
func ValidateDBPassword(value string) error {
	if len(value) < 8 || len(value) > 256 || strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("database password must be 8..256 characters without line breaks")
	}
	return nil
}

// ValidateDBDumpPath limits database dump files to the backups directory.
func ValidateDBDumpPath(path string) error {
	if !strings.HasPrefix(filepath.Clean(path), "/var/lib/base200/backups/") ||
		!strings.HasSuffix(path, ".sql") || !reDBPath.MatchString(filepath.Base(path)) {
		return fmt.Errorf("database dump path %q is not allowed", path)
	}
	return nil
}

// ValidateUnit restricts systemctl calls to known units and phpX.Y-fpm.
func ValidateUnit(unit string) error {
	if allowedUnits[unit] {
		return nil
	}
	if strings.HasPrefix(unit, "php") && strings.HasSuffix(unit, "-fpm") {
		version := strings.TrimSuffix(strings.TrimPrefix(unit, "php"), "-fpm")
		if rePHPVersion.MatchString(version) {
			return nil
		}
	}
	return fmt.Errorf("unit %q is not allowed", unit)
}
