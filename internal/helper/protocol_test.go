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
	if err := ValidateRemovePath("/var/www/demo", true); err != nil {
		t.Errorf("recursive remove: %v", err)
	}
	for _, tc := range []struct {
		path      string
		recursive bool
	}{
		{"/etc/passwd", false}, {"/etc/nginx/nginx.conf", false},
		{"/var/www", true}, {"/var/www/../etc", true}, {"/tmp/evil", true},
	} {
		if err := ValidateRemovePath(tc.path, tc.recursive); err == nil {
			t.Errorf("%q recursive=%v must fail", tc.path, tc.recursive)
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
