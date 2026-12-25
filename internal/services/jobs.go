package services

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// Helper is the privileged subset used by service jobs.
type Helper interface {
	ServicePackages(pkg, action string) (string, error)
	ServiceUnit(unit, action string) (string, error)
	WriteConfig(path, content string, mode int) error
}

type serviceJobPayload struct {
	Name string `json:"name"`
}

// RegisterJobs wires install/remove jobs into the queue.
func RegisterJobs(jm *jobs.Manager, st *store.Store, h Helper, log *slog.Logger) {
	jm.Register("service.install", func(ctx context.Context, payload string) (string, error) {
		var p serviceJobPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		def, ok := Get(p.Name)
		if !ok {
			return "", fmt.Errorf("unknown service %q", p.Name)
		}
		jobs.Progress(ctx, st, "Подготовка: проверка пакета "+def.Package)
		out, err := h.ServicePackages(def.Package, "install")
		if err != nil {
			return "", fmt.Errorf("install %s: %w", def.Name, err)
		}
		jobs.Progress(ctx, st, "Пакет установлен, применяем конфигурацию")
		if err := st.EnsureService(ctx, store.Service{
			Name: def.Name, Package: def.Package, Unit: def.Unit,
			Port: def.Port, MemoryMB: def.MemoryMB, Bind: "127.0.0.1",
		}); err != nil {
			return "", err
		}
		// RabbitMQ needs its managed config before the first start so it binds
		// loopback only and honours the advertised port/memory.
		if def.Name == "rabbitmq" {
			svc, err := st.GetService(ctx, def.Name)
			if err != nil {
				return "", err
			}
			config, err := RenderConfig(def, svc)
			if err != nil {
				return "", err
			}
			if err := h.WriteConfig(def.ConfigPath, config, 0o644); err != nil {
				return "", err
			}
			if err := st.UpdateServiceConfig(ctx, def.Name, svc.Port, svc.MemoryMB, svc.Bind, config); err != nil {
				return "", err
			}
		}
		jobs.Progress(ctx, st, "Включаем автозапуск и запускаем сервис")
		if _, err := h.ServiceUnit(def.Unit, "enable"); err != nil {
			return "", err
		}
		if _, err := h.ServiceUnit(def.Unit, "restart"); err != nil {
			return "", err
		}
		// A package that was installed but cannot start is not "installed"
		// from the panel's point of view: the UI must still offer a retry.
		if err := st.SetServiceInstalled(ctx, def.Name, true); err != nil {
			return "", err
		}
		if err := st.SetServiceActive(ctx, def.Name, true); err != nil {
			return "", err
		}
		jobs.Progress(ctx, st, "Сервис установлен и запущен")
		log.Info("service installed", "name", def.Name)
		return out, nil
	})

	jm.Register("service.remove", func(ctx context.Context, payload string) (string, error) {
		var p serviceJobPayload
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		def, ok := Get(p.Name)
		if !ok {
			return "", fmt.Errorf("unknown service %q", p.Name)
		}
		jobs.Progress(ctx, st, "Останавливаем сервис "+def.Name)
		_, _ = h.ServiceUnit(def.Unit, "stop")
		_, _ = h.ServiceUnit(def.Unit, "disable")
		jobs.Progress(ctx, st, "Удаляем пакет "+def.Package)
		out, err := h.ServicePackages(def.Package, "remove")
		if err != nil {
			return "", fmt.Errorf("remove %s: %w", def.Name, err)
		}
		if err := st.SetServiceInstalled(ctx, def.Name, false); err != nil {
			return "", err
		}
		if err := st.SetServiceActive(ctx, def.Name, false); err != nil {
			return "", err
		}
		log.Info("service removed", "name", def.Name)
		return out, nil
	})
}
