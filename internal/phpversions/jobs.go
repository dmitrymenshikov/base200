package phpversions

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// Helper is the privileged subset needed by the PHP job handlers.
type Helper interface {
	PHPPackages(version, action string, packages []string, ppa bool) (string, error)
	PHPModule(version, module, action string) error
	PHPModuleScan(version string) (enabled, available []string, err error)
	PHPFPMReload(version string) error
}

type phpJobPayload struct {
	Version string `json:"version"`
	Module  string `json:"module"`
}

// RegisterJobs wires asynchronous PHP installation/removal into the queue.
func RegisterJobs(jm *jobs.Manager, st *store.Store, h Helper, log *slog.Logger) {
	jm.Register("php.install", func(ctx context.Context, payload string) (string, error) {
		var p phpJobPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		def, ok := Get(p.Version)
		if !ok {
			return "", fmt.Errorf("PHP %s is not in the registry", p.Version)
		}
		out, err := h.PHPPackages(p.Version, "install", def.Packages, true)
		if err != nil {
			return "", fmt.Errorf("install PHP %s: %w", p.Version, err)
		}
		if err := st.EnsurePHPVersion(ctx, store.PHPVersion{
			Version: p.Version, Status: def.Status, EOLDate: def.EOLDate,
			SecurityDate: def.SecurityDate, MetadataSource: "builtin",
		}); err != nil {
			return "", err
		}
		if err := st.SetPHPInstalled(ctx, p.Version, true); err != nil {
			return "", err
		}
		// Reflect the real extension set instead of the static seed, so the
		// module screen is useful immediately after the version installs.
		if enabled, available, scanErr := h.PHPModuleScan(p.Version); scanErr == nil {
			enabledSet := make(map[string]bool, len(enabled))
			for _, name := range enabled {
				enabledSet[name] = true
			}
			for _, name := range available {
				_ = st.UpsertPHPModule(ctx, p.Version, name, true, enabledSet[name])
			}
		}
		log.Info("php version installed", "version", p.Version)
		return out, nil
	})

	jm.Register("php.update", func(ctx context.Context, payload string) (string, error) {
		var p phpJobPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		def, ok := Get(p.Version)
		if !ok {
			return "", fmt.Errorf("PHP %s is not in the registry", p.Version)
		}
		out, err := h.PHPPackages(p.Version, "install", def.Packages, true)
		if err != nil {
			return "", fmt.Errorf("update PHP %s: %w", p.Version, err)
		}
		log.Info("php version updated", "version", p.Version)
		return out, nil
	})

	jm.Register("php.module.install", func(ctx context.Context, payload string) (string, error) {
		var p phpJobPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		out, err := h.PHPPackages(p.Version, "install", []string{p.Module}, false)
		if err != nil {
			return "", fmt.Errorf("install module %s for PHP %s: %w", p.Module, p.Version, err)
		}
		if err := h.PHPModule(p.Version, p.Module, "enable"); err != nil {
			return "", fmt.Errorf("enable module %s: %w", p.Module, err)
		}
		if err := h.PHPFPMReload(p.Version); err != nil {
			return "", fmt.Errorf("reload php-fpm %s: %w", p.Version, err)
		}
		if err := st.UpsertPHPModule(ctx, p.Version, p.Module, true, true); err != nil {
			return "", err
		}
		log.Info("php module installed", "version", p.Version, "module", p.Module)
		return out, nil
	})

	jm.Register("php.module.remove", func(ctx context.Context, payload string) (string, error) {
		var p phpJobPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		_ = h.PHPModule(p.Version, p.Module, "disable")
		out, err := h.PHPPackages(p.Version, "remove", []string{p.Module}, false)
		if err != nil {
			return "", fmt.Errorf("remove module %s for PHP %s: %w", p.Module, p.Version, err)
		}
		if err := st.DeletePHPModule(ctx, p.Version, p.Module); err != nil {
			return "", err
		}
		log.Info("php module removed", "version", p.Version, "module", p.Module)
		return out, nil
	})
}
