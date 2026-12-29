package helper

import (
	"fmt"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Paths accepted for privileged read/write/mkdir/chmod operations. The global
// allowedPrefixes list is deliberately broad for historical reasons; each
// helper operation must additionally use the narrow per-operation allowlist
// below so a compromised base200 daemon cannot turn an RPC into root code
// execution.
var (
	reSiteSlug      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)
	reLogin         = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}[a-z0-9_]$`)
	reNginxManaged  = regexp.MustCompile(`^/etc/nginx/conf\.d/base200-[A-Za-z0-9_-]+\.conf$`)
	reBasicAuthFile = regexp.MustCompile(`^/etc/nginx/\.base200-[a-z0-9][a-z0-9-]{0,30}[a-z0-9]\.htpasswd$`)
	reSnapshotNginx = regexp.MustCompile(`^/var/lib/base200/snapshots/[0-9]+/base200-[0-9]+\.conf$`)
	rePHPPool       = regexp.MustCompile(`^/etc/php/[0-9]+\.[0-9]+/fpm/pool\.d/base200-[A-Za-z0-9_-]+\.conf$`)
	reCronManaged   = regexp.MustCompile(`^/etc/cron\.d/base200-[0-9]+$`)
	reLogrotateSite = regexp.MustCompile(`^/etc/logrotate\.d/base200-site-[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)
	reSiteLogDir    = regexp.MustCompile(`^/var/log/base200/sites/[a-z0-9][a-z0-9-]{0,30}[a-z0-9]$`)
	reSnapshotDir   = regexp.MustCompile(`^/var/lib/base200/snapshots/[0-9]+$`)
	reDBDumpPath    = regexp.MustCompile(`^/var/lib/base200/backups/db-[A-Za-z0-9_]{1,63}-[0-9]+\.sql$`)
	reBackupArchive = regexp.MustCompile(`^/var/lib/base200/backups/[A-Za-z0-9_-]{1,64}/[0-9]+/data\.tar(\.gz|\.zst)$`)
	reIndexSuffix   = regexp.MustCompile(`^[a-zA-Z0-9._/-]{1,128}$`)
	reIndexPath     = regexp.MustCompile(`^/var/www/(?:users/[a-z][a-z0-9_-]{0,30}[a-z0-9_]/sites/[a-z0-9][a-z0-9-]{0,30}[a-z0-9]|[a-z0-9][a-z0-9-]{0,30}[a-z0-9])/public/(.+)$`)
)

var managedServiceConfigs = map[string]bool{
	"/etc/redis/redis.conf":                   true,
	"/etc/rabbitmq/rabbitmq.conf":             true,
	"/etc/memcached.conf":                     true,
	"/etc/postgresql/16/main/postgresql.conf": true,
	"/etc/mysql/mysql.conf.d/base200.cnf":     true,
	"/etc/base200/config.toml":                true,
}

func validSiteRootDir(dir string) bool {
	clean := filepath.Clean(dir)
	if strings.HasPrefix(clean, "/var/www/users/") {
		rest := strings.TrimPrefix(clean, "/var/www/users/")
		parts := strings.Split(rest, "/")
		return len(parts) == 3 && parts[1] == "sites" &&
			reLogin.MatchString(parts[0]) && reSiteSlug.MatchString(parts[2])
	}
	if strings.HasPrefix(clean, "/var/www/") {
		rest := strings.TrimPrefix(clean, "/var/www/")
		if strings.Contains(rest, "/") || rest == "users" || rest == "base200-acme" || rest == ".sftp-keys" {
			return false
		}
		return reSiteSlug.MatchString(rest)
	}
	return false
}

// ValidateReadPath restricts generic file reads to managed configs, logs and
// site/home trees. Secret locations (/var/lib/base200/master.key, databases,
// other configuration) are unreachable through read_file even for a
// compromised base200 daemon.
func ValidateReadPath(p string) error {
	if err := ValidatePath(p); err != nil {
		return err
	}
	clean := filepath.Clean(p)
	if strings.Contains(clean, "/.sftp-keys") || strings.Contains(clean, "/../") || strings.HasSuffix(clean, "/..") {
		return fmt.Errorf("path %q is not readable", clean)
	}
	if clean == "/etc/cron.d" {
		return nil
	}
	if reNginxManaged.MatchString(clean) || rePHPPool.MatchString(clean) {
		return nil
	}
	if clean == "/etc/nginx/base200-panel-server.inc" ||
		clean == "/etc/ssh/sshd_config.d/base200.conf" {
		return nil
	}
	if strings.HasPrefix(clean, "/var/www/") {
		return nil
	}
	if strings.HasPrefix(clean, "/var/log/base200/") {
		return nil
	}
	if strings.HasPrefix(clean, "/var/log/nginx/") || clean == "/var/log/mail.log" {
		return nil
	}
	return fmt.Errorf("path %q is not readable", clean)
}

// ValidateWritePath is the write/mkdir counterpart of ValidateReadPath.
func ValidateWritePath(p string, private bool, content []byte) error {
	if err := ValidatePath(p); err != nil {
		return err
	}
	clean := filepath.Clean(p)
	if private && !rePHPPool.MatchString(clean) {
		return fmt.Errorf("private config path %q is not allowed", clean)
	}
	if reNginxManaged.MatchString(clean) || reSnapshotNginx.MatchString(clean) {
		return nil
	}
	if rePHPPool.MatchString(clean) {
		return validatePoolConfig(clean, content)
	}
	if reCronManaged.MatchString(clean) {
		return validateCronContent(content)
	}
	if reLogrotateSite.MatchString(clean) {
		return validateLogrotateContent(clean, content)
	}
	if clean == "/etc/ssh/sshd_config.d/base200.conf" {
		return validateSSHDConfig(content)
	}
	if reIndexPath.MatchString(clean) {
		suffix := clean[strings.Index(clean, "/public/")+len("/public/"):]
		if suffix == "" || strings.Contains(suffix, "..") || !reIndexSuffix.MatchString(suffix) {
			return fmt.Errorf("invalid site index path %q", clean)
		}
		base := clean[:strings.Index(clean, "/public/")]
		if !validSiteRootDir(base) {
			return fmt.Errorf("site index path %q is not allowed", clean)
		}
		return nil
	}
	if managedServiceConfigs[clean] {
		return nil
	}
	return fmt.Errorf("write path %q is not allowed", clean)
}

// ValidateMkdirPath only allows directories Base200 creates as root.
func ValidateMkdirPath(p string) error {
	if err := ValidatePath(p); err != nil {
		return err
	}
	clean := filepath.Clean(p)
	if reSiteLogDir.MatchString(clean) || reSnapshotDir.MatchString(clean) {
		return nil
	}
	if rePHPPool.MatchString(clean + "/base200-placeholder.conf") {
		return nil
	}
	if strings.HasPrefix(clean, "/var/www/") && !strings.Contains(clean, "/.sftp-keys") {
		base := clean
		for _, suffix := range []string{"/uploads"} {
			if strings.HasSuffix(base, suffix) {
				base = strings.TrimSuffix(base, suffix)
			}
		}
		if i := strings.Index(base, "/public/"); i >= 0 {
			base = base[:i]
		} else if strings.HasSuffix(base, "/public") {
			base = strings.TrimSuffix(base, "/public")
		}
		if validSiteRootDir(base) {
			rel := strings.TrimPrefix(clean, base)
			if rel == "" || strings.HasPrefix(rel, "/public") || strings.HasPrefix(rel, "/uploads") {
				if !strings.Contains(rel, "..") {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("mkdir path %q is not allowed", clean)
}

// ValidateChmodPath limits recursive chmod to a site root and modes that
// cannot expose files to other tenants or set setuid/setgid bits.
func ValidateChmodPath(p string, dirMode, fileMode uint64) error {
	if err := ValidatePath(p); err != nil {
		return err
	}
	clean := filepath.Clean(p)
	if !validSiteRootDir(clean) {
		return fmt.Errorf("chmod path %q is not a site root", clean)
	}
	if dirMode > 0o777 || fileMode > 0o777 {
		return fmt.Errorf("invalid chmod mode")
	}
	if dirMode&0o007 != 0 || fileMode&0o007 != 0 {
		return fmt.Errorf("chmod must not grant access to other users")
	}
	if dirMode&0o7000 != 0 || fileMode&0o7000 != 0 {
		return fmt.Errorf("chmod must not set special bits")
	}
	return nil
}

func validateCronContent(content []byte) error {
	text := strings.TrimRight(string(content), "\n")
	if text == "" {
		return nil
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "@") {
			return fmt.Errorf("special cron schedules are not allowed")
		}
		fields := strings.Fields(line)
		if len(fields) < 7 {
			return fmt.Errorf("invalid cron line")
		}
		runAs := fields[5]
		if runAs == "root" {
			return fmt.Errorf("cron jobs must not run as root")
		}
		if runAs != "base200" && ValidateSFTPUsername(runAs) != nil {
			return fmt.Errorf("invalid cron user %q", runAs)
		}
	}
	return nil
}

var reLogrotateLog = regexp.MustCompile(`^/var/log/base200/sites/([a-z0-9][a-z0-9-]{0,30}[a-z0-9])/(access|error)\.log( \{$)?$`)

func validateLogrotateContent(path string, content []byte) error {
	siteName := strings.TrimPrefix(filepath.Base(path), "base200-site-")
	if !reSiteSlug.MatchString(siteName) {
		return fmt.Errorf("invalid logrotate site name")
	}
	text := strings.TrimRight(string(content), "\n")
	if text == "" {
		return fmt.Errorf("empty logrotate file")
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 8 || lines[0] != "# Managed by Base200. Do not edit by hand." {
		return fmt.Errorf("invalid logrotate header")
	}
	// RenderLogrotate writes one log path per line:
	//   <site>/access.log
	//   <site>/error.log {
	first := reLogrotateLog.FindStringSubmatch(lines[1])
	second := reLogrotateLog.FindStringSubmatch(lines[2])
	if first == nil || second == nil ||
		first[1] != siteName || second[1] != siteName ||
		first[2] != "access" || second[2] != "error" ||
		first[3] != "" || second[3] != " {" {
		return fmt.Errorf("invalid logrotate paths")
	}
	closed := false
	for _, raw := range lines[3:] {
		line := strings.TrimSpace(raw)
		if line == "}" {
			closed = true
			continue
		}
		if closed {
			return fmt.Errorf("unexpected content after logrotate block")
		}
		switch {
		case line == "hourly" || line == "daily" || line == "weekly" || line == "monthly":
		case regexp.MustCompile(`^maxsize [0-9]{1,5}M$`).MatchString(line):
		case regexp.MustCompile(`^rotate [0-9]{1,2}$`).MatchString(line):
		case line == "missingok" || line == "notifempty" || line == "compress" || line == "delaycompress" || line == "copytruncate":
		default:
			return fmt.Errorf("directive %q is not allowed in site logrotate", line)
		}
	}
	if !closed {
		return fmt.Errorf("unclosed logrotate block")
	}
	return nil
}

func validateSSHDConfig(content []byte) error {
	text := strings.TrimRight(string(content), "\n")
	if text == "" {
		return nil
	}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed == "# Managed by Base200. Do not edit by hand." {
			if trimmed != "" && i != 0 {
				return fmt.Errorf("unexpected comment in sshd config")
			}
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "Match User "):
			name := strings.TrimSpace(strings.TrimPrefix(trimmed, "Match User "))
			if ValidateSFTPUsername(name) != nil {
				return fmt.Errorf("invalid Match User %q", name)
			}
		case strings.HasPrefix(trimmed, "ChrootDirectory "):
			dir := strings.TrimSpace(strings.TrimPrefix(trimmed, "ChrootDirectory "))
			clean := filepath.Clean(dir)
			if !strings.HasPrefix(clean, "/var/www/") || strings.Contains(dir, "..") || strings.ContainsAny(clean, " \t") {
				return fmt.Errorf("invalid ChrootDirectory %q", dir)
			}
		case trimmed == "ForceCommand internal-sftp", trimmed == "AllowTcpForwarding no",
			trimmed == "X11Forwarding no", trimmed == "PermitTTY no":
		case trimmed == "AuthorizedKeysFile "+SFTPKeysDir+"/%u":
		default:
			return fmt.Errorf("directive %q is not allowed in sshd config", trimmed)
		}
	}
	return nil
}

func validatePoolConfig(path string, content []byte) error {
	poolName := strings.TrimSuffix(filepath.Base(path), ".conf")
	if !strings.HasPrefix(poolName, "base200-") {
		return fmt.Errorf("invalid pool name %q", poolName)
	}
	text := strings.TrimRight(string(content), "\n")
	if text == "" {
		return fmt.Errorf("empty pool config")
	}
	lines := strings.Split(text, "\n")
	if strings.TrimSpace(lines[0]) != "["+poolName+"]" {
		return fmt.Errorf("pool section does not match file name")
	}
	isPanel := poolName == "base200-panel"
	var userValue, groupValue, listenValue string
	seenUser, seenGroup, seenListen := false, false, false
	for _, raw := range lines[1:] {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			return fmt.Errorf("unexpected pool section")
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("invalid pool line %q", line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "user":
			seenUser = true
			userValue = value
		case "group":
			seenGroup = true
			groupValue = value
		case "listen":
			seenListen = true
			listenValue = value
		}
	}
	if !seenUser || !seenGroup || !seenListen {
		return fmt.Errorf("pool config is missing user, group or listen")
	}
	if listenValue != "/run/php/"+poolName+".sock" {
		return fmt.Errorf("unexpected pool listen path %q", listenValue)
	}
	if userValue == "root" || groupValue == "root" {
		return fmt.Errorf("pool must not run as root")
	}
	if isPanel {
		if userValue != "base200" || groupValue != "base200" {
			return fmt.Errorf("panel pool must run as base200")
		}
		return nil
	}
	if userValue == "base200" {
		return fmt.Errorf("site pool must not run as base200")
	}
	if userValue != "www-data" && ValidateSFTPUsername(userValue) != nil {
		return fmt.Errorf("invalid pool user %q", userValue)
	}
	u, err := user.Lookup(userValue)
	if err != nil {
		return fmt.Errorf("unknown pool user %q", userValue)
	}
	if uid, _ := strconv.Atoi(u.Uid); uid == 0 {
		return fmt.Errorf("pool must not run as root")
	}
	if groupValue != userValue && groupValue != "www-data" {
		return fmt.Errorf("invalid pool group %q", groupValue)
	}
	return nil
}

// ValidateBackupArchivePath ensures restore input is an archive created in the
// standard per-policy directory layout.
func ValidateBackupArchivePath(path string) error {
	if err := ValidateBackupPath(path); err != nil {
		return err
	}
	clean := filepath.Clean(path)
	if !reBackupArchive.MatchString(clean) {
		return fmt.Errorf("backup path %q is not a managed archive", clean)
	}
	return nil
}
