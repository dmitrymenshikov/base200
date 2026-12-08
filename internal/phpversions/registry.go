// Package phpversions holds the built-in PHP lifecycle registry. Metadata is
// compiled into the binary so the panel works offline; --refresh can replace
// it with data from a public source.
package phpversions

import (
	"context"
	"fmt"
	"os"
	"sort"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// Definition is one built-in PHP version entry.
type Definition struct {
	Version      string
	Status       string
	EOLDate      string
	SecurityDate string
	Packages     []string
}

// DefaultVersion is installed and enabled on a fresh system.
const DefaultVersion = "8.4"

var defaultPackages = []string{"fpm", "cli", "mysql", "xml", "mbstring", "curl", "zip", "sqlite3"}

// All returns the 7.2 → 8.5 registry (oldest first).
func All() []Definition {
	return []Definition{
		{Version: "7.2", Status: "eol", EOLDate: "2020-11-30", SecurityDate: "2020-11-30"},
		{Version: "7.3", Status: "eol", EOLDate: "2021-12-06", SecurityDate: "2021-12-06"},
		{Version: "7.4", Status: "eol", EOLDate: "2022-11-28", SecurityDate: "2022-11-28"},
		{Version: "8.0", Status: "eol", EOLDate: "2023-11-26", SecurityDate: "2023-11-26"},
		{Version: "8.1", Status: "eol", EOLDate: "2025-12-31", SecurityDate: "2025-12-31"},
		{Version: "8.2", Status: "security-only", EOLDate: "2026-12-31", SecurityDate: "2026-12-31"},
		{Version: "8.3", Status: "active", EOLDate: "2027-12-31", SecurityDate: "2026-12-31"},
		{Version: "8.4", Status: "active", EOLDate: "2028-12-31", SecurityDate: "2027-12-31"},
		{Version: "8.5", Status: "active", EOLDate: "2029-12-31", SecurityDate: "2028-11-30"},
	}
}

// KnownModules are shown for every version before a real system scan (S5+).
// Names must be real apt suffixes: "mysql" is a package, but the extension is
// called mysqli/mysqlnd, so it must not appear as a module.
var KnownModules = []string{
	"bcmath", "curl", "gd", "imagick", "intl", "mbstring", "memcached",
	"opcache", "redis", "soap", "xml", "zip", "xdebug",
}

// Get returns a definition by version string.
func Get(version string) (Definition, bool) {
	for _, d := range All() {
		if d.Version == version {
			d.Packages = defaultPackages
			return d, true
		}
	}
	return Definition{}, false
}

// IsEOL reports whether a status should trigger the API/CLI warning.
func IsEOL(status string) bool { return status == "eol" }

// Seed inserts missing versions, refreshes built-in metadata and synchronises
// installed flags with the actual /usr/sbin/php-fpmX.Y binaries. It returns
// the version selected as default. Manual metadata overrides are preserved.
func Seed(ctx context.Context, st *store.Store, preferred string) (string, error) {
	var installedVersions []string
	for _, d := range All() {
		installed := fpmInstalled(d.Version)
		if installed {
			installedVersions = append(installedVersions, d.Version)
		}
		v := store.PHPVersion{
			Version: d.Version, Status: d.Status, EOLDate: d.EOLDate,
			SecurityDate: d.SecurityDate, Installed: installed, Enabled: installed,
			MetadataSource: "builtin",
		}
		if err := st.EnsurePHPVersion(ctx, v); err != nil {
			return "", fmt.Errorf("seed php %s: %w", d.Version, err)
		}
		if err := st.SetPHPMetadata(ctx, d.Version, d.Status, d.EOLDate,
			d.SecurityDate, "builtin"); err != nil {
			return "", err
		}
		if err := st.SetPHPInstalled(ctx, d.Version, installed); err != nil {
			return "", err
		}
		if _, err := st.GetPHPModule(ctx, d.Version, "curl"); err == store.ErrNotFound {
			for _, name := range KnownModules {
				moduleInstalled := installed && isCore(name)
				if err := st.UpsertPHPModule(ctx, d.Version, name, moduleInstalled, moduleInstalled); err != nil {
					return "", err
				}
			}
		}
	}
	if len(installedVersions) == 0 {
		return "", nil
	}
	defaultVersion := preferred
	if defaultVersion == "" || !contains(installedVersions, defaultVersion) {
		sort.Sort(sort.Reverse(sort.StringSlice(installedVersions)))
		defaultVersion = installedVersions[0]
	}
	if err := st.SetPHPDefault(ctx, defaultVersion); err != nil {
		return "", err
	}
	return defaultVersion, nil
}

// fpmInstalled is a variable so tests can simulate installed binaries.
var fpmInstalled = phpFPMInstalled

func phpFPMInstalled(version string) bool {
	if _, err := os.Stat("/usr/sbin/php-fpm" + version); err == nil {
		return true
	}
	if _, err := os.Stat("/usr/bin/php" + version); err == nil {
		return true
	}
	return false
}

func contains(list []string, value string) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}

func isCore(name string) bool {
	switch name {
	case "curl", "mbstring", "mysql", "xml", "zip", "opcache":
		return true
	}
	return false
}
