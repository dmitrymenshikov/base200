package helper

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// scanPHPModules returns the modules enabled for the FPM SAPI and every module
// that can be enabled from /etc/php/<ver>/mods-available.
//
// Debian's phpenmod/phpdismod work by (un)linking mods-available/*.ini into
// <sapi>/conf.d/NN-<name>.ini. The symlink is therefore the authoritative
// on/off state for FPM: `php -m` runs the CLI SAPI (opcache is hidden there)
// and `phpquery -M` lists availability rather than loaded modules.
func scanPHPModules(version string) (enabled, available []string, err error) {
	if _, statErr := os.Stat("/usr/bin/php" + version); statErr != nil {
		return nil, nil, fmt.Errorf("PHP %s is not installed", version)
	}

	availableSet := map[string]bool{}
	matches, _ := filepath.Glob("/etc/php/" + version + "/mods-available/*.ini")
	for _, path := range matches {
		name := moduleName(filepath.Base(path))
		if name == "" {
			continue
		}
		availableSet[name] = true
	}

	enabledSet := map[string]bool{}
	links, _ := filepath.Glob("/etc/php/" + version + "/fpm/conf.d/*.ini")
	for _, link := range links {
		name := moduleName(filepath.Base(link))
		if name != "" {
			enabledSet[name] = true
		}
	}

	enabledOut := make([]string, 0, len(enabledSet))
	for name := range enabledSet {
		if availableSet[name] {
			enabledOut = append(enabledOut, name)
		}
	}
	sort.Strings(enabledOut)
	available = make([]string, 0, len(availableSet))
	for name := range availableSet {
		available = append(available, name)
	}
	sort.Strings(available)
	return enabledOut, available, nil
}

// moduleName strips the .ini suffix and the numeric priority prefix
// (20-curl.ini -> curl). Names that cannot be passed to phpenmod are dropped.
func moduleName(file string) string {
	name := strings.TrimSuffix(file, ".ini")
	if i := strings.Index(name, "-"); i >= 0 && i+1 < len(name) {
		prefix := name[:i]
		if prefix != "" && strings.Trim(prefix, "0123456789") == "" {
			name = name[i+1:]
		}
	}
	name = strings.ToLower(name)
	if !rePHPModule.MatchString(name) {
		return ""
	}
	return name
}
