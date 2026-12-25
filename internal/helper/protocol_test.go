package helper

import (
	"strings"
	"testing"
)

func TestValidatePath(t *testing.T) {
	valid := []string{
		"/etc/base200/config.toml",
		"/etc/nginx/sites-available/example.conf",
		"/var/lib/base200/base200.db",
	}
	for _, p := range valid {
		if err := ValidatePath(p); err != nil {
			t.Errorf("ValidatePath(%q) = %v, want nil", p, err)
		}
	}
	invalid := []string{
		"", "etc/base200/config.toml", "/etc/base200/../passwd",
		"/etc/shadow", "/tmp/evil", "/etc/base200/../../etc/passwd",
	}
	for _, p := range invalid {
		if err := ValidatePath(p); err == nil {
			t.Errorf("ValidatePath(%q) = nil, want error", p)
		}
	}
}

func TestValidateUnit(t *testing.T) {
	if err := ValidateUnit("nginx"); err != nil {
		t.Fatalf("nginx: %v", err)
	}
	if err := ValidateUnit("rm -rf /"); err == nil {
		t.Fatal("arbitrary unit must be rejected")
	}
}

func TestValidateRemovePath(t *testing.T) {
	for _, p := range []string{"/etc/nginx/conf.d/base200-1.conf", "/var/www/demo/public/index.php"} {
		if err := ValidateRemovePath(p, false); err != nil {
			t.Errorf("remove %q: %v", p, err)
		}
	}
	for _, p := range []string{"/var/www/demo", "/var/www/users/alice/sites/demo", "/var/log/base200/sites/demo"} {
		if err := ValidateRemovePath(p, true); err != nil {
			t.Errorf("recursive remove %q: %v", p, err)
		}
	}
	for _, tc := range []struct {
		path      string
		recursive bool
	}{
		{"/etc/passwd", false}, {"/etc/nginx/nginx.conf", false},
		{"/var/www", true}, {"/var/www/../etc", true}, {"/tmp/evil", true},
		{"/var/www/users", true}, {"/var/www/users/alice", true},
		{"/var/www/base200-acme", true}, {"/var/www/users/.sftp-keys", true},
	} {
		if err := ValidateRemovePath(tc.path, tc.recursive); err == nil {
			t.Errorf("%q recursive=%v must fail", tc.path, tc.recursive)
		}
	}
}

func TestValidateWritePathAllowlist(t *testing.T) {
	valid := []struct {
		path    string
		private bool
		content string
	}{
		{"/etc/nginx/conf.d/base200-1.conf", false, "server {}"},
		{"/etc/nginx/conf.d/base200-zones.conf", false, "limit_req_zone"},
		{"/var/lib/base200/snapshots/123/base200-1.conf", false, "server {}"},
		{"/etc/base200/config.toml", false, "[api]\n"},
		{"/etc/php/8.4/fpm/pool.d/base200-panel.conf", false,
			"[base200-panel]\nuser = base200\ngroup = base200\nlisten = /run/php/base200-panel.sock\n"},
		{"/etc/php/8.4/fpm/pool.d/base200-demo.conf", true,
			"[base200-demo]\nuser = www-data\ngroup = www-data\nlisten = /run/php/base200-demo.sock\n"},
		{"/etc/cron.d/base200-1", false, "# Managed by Base200\n*/5 * * * * alice echo ok\n"},
		{"/etc/ssh/sshd_config.d/base200.conf", false,
			"# Managed by Base200. Do not edit by hand.\n\nMatch User alice\n    ChrootDirectory /var/www/users/alice\n    ForceCommand internal-sftp\n"},
		{"/etc/logrotate.d/base200-site-demo", false,
			"# Managed by Base200. Do not edit by hand.\n/var/log/base200/sites/demo/access.log\n/var/log/base200/sites/demo/error.log {\n    weekly\n    rotate 4\n    missingok\n    notifempty\n    compress\n    delaycompress\n    copytruncate\n}\n"},
		{"/var/www/users/alice/sites/demo/public/index.php", false, "<?php echo 1;"},
		{"/var/www/demo/public/sub/index.php", false, "<?php echo 1;"},
	}
	for _, tc := range valid {
		// The sshd test intentionally uses usernames only as content, so the
		// helper validator does not require the UNIX account to exist here.
		if err := ValidateWritePath(tc.path, tc.private, []byte(tc.content)); err != nil {
			t.Errorf("valid write %q: %v", tc.path, err)
		}
	}
	invalid := []struct {
		path    string
		private bool
		content string
	}{
		{"/etc/cron.d/base200-pwn", false, "* * * * * root id\n"},
		{"/etc/cron.d/base200-1", false, "* * * * * root id\n"},
		{"/etc/ssh/sshd_config.d/base200.conf", false, "PermitRootLogin yes\n"},
		{"/etc/php/8.4/fpm/pool.d/base200-evil.conf", true,
			"[base200-evil]\nuser = root\ngroup = root\nlisten = /run/php/base200-evil.sock\n"},
		{"/etc/php/8.4/fpm/pool.d/base200-evil.conf", true,
			"[base200-evil]\nuser = alice\ngroup = alice\nlisten = /run/php/base200-evil.sock\n"},
		{"/etc/php/8.4/fpm/pool.d/base200-evil.conf", true, "[base200-evil]\nuser = www-data\n"},
		{"/etc/logrotate.d/base200-site-demo", false,
			"# Managed by Base200. Do not edit by hand.\n/var/log/base200/sites/demo/access.log\n/var/log/base200/sites/demo/error.log {\n    weekly\n    postrotate\n        id\n    endscript\n}\n"},
		{"/etc/redis/redis.conf", true, "x"},
		{"/etc/cron.d/base200-1", true, ""},
		{"/var/www/users/.sftp-keys/alice", false, "ssh-ed25519 AAAA"},
		{"/var/www/users/alice/sites/demo/public/../../x", false, "x"},
		{"/etc/passwd", false, "x"},
	}
	for _, tc := range invalid {
		if err := ValidateWritePath(tc.path, tc.private, []byte(tc.content)); err == nil {
			t.Errorf("write %q (private=%v) must fail", tc.path, tc.private)
		}
	}
}

func TestValidateReadAndMkdirPaths(t *testing.T) {
	for _, p := range []string{
		"/var/www/users/alice/sites/demo/public/index.php",
		"/var/log/base200/sites/demo/access.log",
		"/var/log/nginx/demo.access.log",
		"/etc/nginx/conf.d/base200-1.conf",
		"/etc/cron.d",
	} {
		if err := ValidateReadPath(p); err != nil {
			t.Errorf("read %q: %v", p, err)
		}
	}
	for _, p := range []string{
		"/var/lib/base200/master.key", "/var/lib/base200/base200.db",
		"/etc/shadow", "/var/www/users/.sftp-keys/alice",
	} {
		if err := ValidateReadPath(p); err == nil {
			t.Errorf("read %q must fail", p)
		}
	}
	if err := ValidateMkdirPath("/var/www/users/alice/sites/demo/public"); err != nil {
		t.Fatalf("mkdir site public: %v", err)
	}
	for _, p := range []string{"/var/www/users", "/etc/cron.d/base200-1", "/var/www/users/.sftp-keys"} {
		if err := ValidateMkdirPath(p); err == nil {
			t.Errorf("mkdir %q must fail", p)
		}
	}
	if err := ValidateChmodPath("/var/www/users/alice/sites/demo", 0o770, 0o660); err != nil {
		t.Fatalf("chmod site: %v", err)
	}
	for _, tc := range []struct {
		path     string
		dirMode  uint64
		fileMode uint64
	}{
		{"/var/www/users", 0o770, 0o660},
		{"/var/www/users/alice/sites/demo", 0o777, 0o666},
		{"/var/www/users/alice/sites/demo", 0o4777, 0o660},
		{"/etc/nginx", 0o770, 0o660},
	} {
		if err := ValidateChmodPath(tc.path, tc.dirMode, tc.fileMode); err == nil {
			t.Errorf("chmod %q %o/%o must fail", tc.path, tc.dirMode, tc.fileMode)
		}
	}
}

func TestValidateChown(t *testing.T) {
	if err := ValidateChown("/var/www/demo", "www-data", true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path  string
		owner string
	}{
		{"/etc/passwd", "root"}, {"/var/www/demo", "nobody"}, {"/tmp/x", "www-data"},
	} {
		if err := ValidateChown(tc.path, tc.owner, false); err == nil {
			t.Errorf("%q %q must fail", tc.path, tc.owner)
		}
	}
}

func TestPHPValidation(t *testing.T) {
	for _, v := range []string{"8.4", "7.2", "10.1"} {
		if err := ValidatePHPVersion(v); err != nil {
			t.Errorf("version %q: %v", v, err)
		}
	}
	for _, v := range []string{"", "8", "8.4;rm -rf /", "../8.4"} {
		if err := ValidatePHPVersion(v); err == nil {
			t.Errorf("version %q must fail", v)
		}
	}
	if err := ValidatePHPModule("redis"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"", "../evil", "a b", strings.Repeat("a", 50)} {
		if err := ValidatePHPModule(m); err == nil {
			t.Errorf("module %q must fail", m)
		}
	}
	for _, p := range []string{"fpm", "mysql", "curl"} {
		if err := ValidatePHPPackage(p); err != nil {
			t.Errorf("package %q: %v", p, err)
		}
	}
	for _, p := range []string{"", "a;rm", "--force"} {
		if err := ValidatePHPPackage(p); err == nil {
			t.Errorf("package %q must fail", p)
		}
	}
	if err := ValidateUnit("php8.3-fpm"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateUnit("php;rm-fpm"); err == nil {
		t.Fatal("invalid php unit must fail")
	}
}

func TestValidateBackupTarget(t *testing.T) {
	for _, target := range []string{"demo-local", "users/b2u-admin/sites/demo-local"} {
		if err := ValidateBackupTarget(target); err != nil {
			t.Errorf("target %q: %v", target, err)
		}
	}
	for _, target := range []string{"../etc", "/etc", "users/x/../../etc", "users/x/sites/y;rm", ""} {
		if err := ValidateBackupTarget(target); err == nil {
			t.Errorf("target %q must fail", target)
		}
	}
}

func TestValidateSFTPUsername(t *testing.T) {
	for _, name := range []string{"b2s-bob", "b2s-a1", "bob", "client-1", "b2u-admin"} {
		if err := ValidateSFTPUsername(name); err != nil {
			t.Errorf("name %q: %v", name, err)
		}
	}
	for _, name := range []string{"", "Bob", "b2s-", "b2s-Bad", "../evil", "root", "www-data",
		"b2s-" + strings.Repeat("a", 40)} {
		if err := ValidateSFTPUsername(name); err == nil {
			t.Errorf("name %q must fail", name)
		}
	}
}
