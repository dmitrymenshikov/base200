package sites

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// Per-site log rotation frequencies accepted by the API and logrotate.
const (
	LogRotateHourly = "hourly"
	LogRotateDaily  = "daily"
	LogRotateWeekly = "weekly"
)

// Log policy bounds. The size ceiling exists to survive a flood against one
// vhost (the realistic DDoS aftermath) without filling the disk.
const (
	LogKeepMin  = 0
	LogKeepMax  = 30
	LogMaxMBMin = 0 // 0 disables the size ceiling
	LogMaxMBMax = 10240
)

// SiteLogDir is the directory with this site's nginx logs. It lives outside
// /var/log/nginx on purpose: the panel rotates these files with its own
// per-site policy, and Debian's logrotate stanza globs the whole nginx
// directory — two stanzas for one file would rotate it twice.
func SiteLogDir(name string) string { return filepath.Join("/var/log/base200/sites", name) }

// SiteLogPath returns access.log or error.log for the site.
func SiteLogPath(name, kind string) string {
	file := "access.log"
	if kind == "error" {
		file = "error.log"
	}

	return filepath.Join(SiteLogDir(name), file)
}

// SiteLogrotatePath is the generated logrotate fragment for one site.
func SiteLogrotatePath(name string) string { return "/etc/logrotate.d/base200-site-" + name }

// ValidateLogPolicy checks operator input before it reaches logrotate.
func ValidateLogPolicy(rotate string, keep, maxMB int) error {
	switch rotate {
	case LogRotateHourly, LogRotateDaily, LogRotateWeekly:
	default:
		return fmt.Errorf("частота ротации должна быть hourly, daily или weekly")
	}
	if keep < LogKeepMin || keep > LogKeepMax {
		return fmt.Errorf("количество файлов должно быть от %d до %d", LogKeepMin, LogKeepMax)
	}
	if maxMB < LogMaxMBMin || maxMB > LogMaxMBMax {
		return fmt.Errorf("предельный размер должен быть от %d до %d МБ (0 — без предела)", LogMaxMBMin, LogMaxMBMax)
	}

	return nil
}

// RenderLogrotate emits the per-site logrotate fragment. maxsize is checked by
// base200-logrotate-sites.timer every minute, so the ceiling bites long before
// a flood could fill the disk. copytruncate keeps the inode: nginx writes logs
// with O_APPEND, so it keeps writing into the truncated file and a reload is
// not needed on every rotation.
func RenderLogrotate(site *store.Site) (string, error) {
	if err := ValidateName(site.Name); err != nil {
		return "", err
	}
	if err := ValidateLogPolicy(site.LogRotate, site.LogKeep, site.LogMaxMB); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Managed by Base200. Do not edit by hand.\n")
	fmt.Fprintf(&b, "%s\n%s {\n", SiteLogPath(site.Name, "access"), SiteLogPath(site.Name, "error"))
	fmt.Fprintf(&b, "    %s\n", site.LogRotate)
	if site.LogMaxMB > 0 {
		fmt.Fprintf(&b, "    maxsize %dM\n", site.LogMaxMB)
	}
	fmt.Fprintf(&b, "    rotate %d\n", site.LogKeep)
	b.WriteString("    missingok\n    notifempty\n    compress\n    delaycompress\n    copytruncate\n}\n")

	return b.String(), nil
}
