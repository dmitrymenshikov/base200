package helper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ensurePHPRepository configures the maintained packages.sury.org repository.
//
// ppa:ondrej/php is frozen and its own banner points at packages.sury.org.
// Installing through the PPA (or add-apt-repository) depends on Launchpad and
// keyserver.ubuntu.com, which intermittently return 503 — that is exactly how
// a PHP 8.4 install used to degrade to the distro's 8.3. The direct setup only
// needs packages.sury.org and is idempotent.
func ensurePHPRepository() error {
	if _, err := os.Stat("/etc/apt/sources.list.d/php.sources"); err == nil {
		return nil
	}
	if matches, _ := filepath.Glob("/etc/apt/sources.list.d/php.list"); len(matches) > 0 {
		return nil
	}

	if err := runApt("install", "-y", "-qq",
		"-o", "DPkg::Lock::Timeout=180",
		"ca-certificates", "curl", "gnupg"); err != nil {
		return fmt.Errorf("prepare repository packages: %w", err)
	}

	dir, err := os.MkdirTemp("", "base200-sury-")
	if err != nil {
		return fmt.Errorf("temp dir for sury keyring: %w", err)
	}
	defer os.RemoveAll(dir)
	keyring := filepath.Join(dir, "debsuryorg-archive-keyring.deb")
	if err := runFixed("/usr/bin/curl", "-fsSL", "--retry", "3", "--max-time", "60",
		"--proto", "=https", "https://packages.sury.org/debsuryorg-archive-keyring.deb", "-o", keyring); err != nil {
		return fmt.Errorf("download sury keyring: %w", err)
	}
	if err := runFixed("/usr/bin/dpkg", "-i", keyring); err != nil {
		return fmt.Errorf("install sury keyring: %w", err)
	}

	codename := osReleaseValue("/etc/os-release", "VERSION_CODENAME")
	if codename == "" {
		codename = "noble"
	}
	content := "Types: deb\n" +
		"URIs: https://packages.sury.org/php/\n" +
		"Suites: " + codename + "\n" +
		"Components: main\n" +
		"Signed-By: /usr/share/keyrings/debsuryorg-archive-keyring.gpg\n"
	if err := os.WriteFile("/etc/apt/sources.list.d/php.sources", []byte(content), 0o644); err != nil {
		return err
	}

	// Drop the frozen PPA if an older install left it behind: two sources for
	// the same packages make apt prompt and then fail in a non-interactive run.
	for _, pattern := range []string{
		"/etc/apt/sources.list.d/ondrej-ubuntu-php-*.sources",
		"/etc/apt/sources.list.d/ondrej-ubuntu-php-*.list",
	} {
		matches, _ := filepath.Glob(pattern)
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}

	if err := runApt("update", "-qq",
		"-o", "DPkg::Lock::Timeout=180"); err != nil {
		return fmt.Errorf("apt-get update: %w", err)
	}
	return nil
}

// aptUpdate is used before retrying an install: a transient repository failure
// must not degrade the requested PHP version to the distribution default.
func aptUpdate() error {
	return runApt("update", "-qq",
		"-o", "DPkg::Lock::Timeout=180")
}

func runFixed(name string, args ...string) error {
	return runCmd(exec.Command(name, args...), name+" "+strings.Join(args, " "))
}

// runApt runs apt-get through aptCombinedOutput, so every package operation gets
// a clean root context (see apt.go).
func runApt(args ...string) error {
	out, err := aptCombinedOutput(args...)
	return runOutput("apt-get "+strings.Join(args, " "), out, err)
}

func runCmd(cmd *exec.Cmd, label string) error {
	out, err := cmd.CombinedOutput()
	return runOutput(label, out, err)
}

func runOutput(label string, out []byte, err error) error {
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 1500 {
			msg = msg[len(msg)-1500:]
		}
		return fmt.Errorf("%s: %w: %s", label, err, msg)
	}
	return nil
}

func osReleaseValue(path, key string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if !strings.HasPrefix(line, key+"=") {
			continue
		}
		return strings.Trim(strings.TrimPrefix(line, key+"="), `"'`)
	}
	return ""
}
