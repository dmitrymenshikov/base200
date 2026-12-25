package helper

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dmitrymenshikov/base200/internal/tools"
)

// toolPackages installs or removes one tool from the curated registry. Only
// registry keys reach apt: the caller cannot name an arbitrary package.
func toolPackages(key, action string) (string, error) {
	def, ok := tools.Get(key)
	if !ok {
		return "", fmt.Errorf("unknown tool %q", key)
	}
	if action != "install" && action != "remove" {
		return "", fmt.Errorf("action must be install or remove")
	}
	if def.Composer {
		if action == "install" {
			return installComposer()
		}
		if err := os.Remove("/usr/local/bin/composer"); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return "composer removed", nil
	}
	if len(def.Packages) == 0 {
		return "", fmt.Errorf("tool %q has no packages", key)
	}
	args := []string{action, "-y", "-o", "DPkg::Lock::Timeout=180"}
	args = append(args, def.Packages...)
	out, err := aptCombinedOutput(args...)
	if err != nil {
		msg := string(out)
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		return "", fmt.Errorf("apt-get %s: %w: %s", action, err, msg)
	}
	return string(out), nil
}

// installComposer uses the official installer. The target is a fixed path, so
// the panel can only install Composer, never an arbitrary file.
func installComposer() (string, error) {
	php := ""
	for _, candidate := range []string{"/usr/bin/php", "/usr/bin/php8.4", "/usr/bin/php8.3"} {
		if _, err := os.Stat(candidate); err == nil {
			php = candidate
			break
		}
	}
	if php == "" {
		return "", fmt.Errorf("no PHP CLI found for Composer")
	}
	dir, err := os.MkdirTemp("", "base200-composer-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	setup := filepath.Join(dir, "setup.php")
	if err := runFixed("/usr/bin/curl", "-fsSL", "--retry", "3", "--max-time", "120",
		"--proto", "=https", "https://getcomposer.org/installer", "-o", setup); err != nil {
		return "", fmt.Errorf("download Composer installer: %w", err)
	}
	if err := runFixed(php, setup, "--install-dir=/usr/local/bin",
		"--filename=composer", "--quiet"); err != nil {
		return "", fmt.Errorf("run Composer installer: %w", err)
	}
	if err := os.Chmod("/usr/local/bin/composer", 0o755); err != nil {
		return "", err
	}
	return "Composer installed to /usr/local/bin/composer", nil
}
