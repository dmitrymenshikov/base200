package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/dmitrymenshikov/base200/internal/api"
	"github.com/dmitrymenshikov/base200/internal/backups"
	"github.com/dmitrymenshikov/base200/internal/build"
	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/logging"
	"github.com/dmitrymenshikov/base200/internal/mail"
	"github.com/dmitrymenshikov/base200/internal/metrics"
	"github.com/dmitrymenshikov/base200/internal/phpversions"
	"github.com/dmitrymenshikov/base200/internal/services"
	"github.com/dmitrymenshikov/base200/internal/sites"
	"github.com/dmitrymenshikov/base200/internal/siteusage"
	"github.com/dmitrymenshikov/base200/internal/store"
	"github.com/dmitrymenshikov/base200/internal/tools"
	"github.com/dmitrymenshikov/base200/internal/update"
)

func main() {
	path := flag.String("config", config.DefaultPath, "configuration file")
	showVersion := flag.Bool("version", false, "print version")
	flag.Parse()
	if *showVersion || flag.Arg(0) == "version" {
		fmt.Println(build.Full())
		return
	}
	cfg, err := config.Load(*path)
	if err != nil {
		logging.Fatalf("load config: %v", err)
	}
	var log *slog.Logger
	log, err = logging.Setup(cfg.LogDir, "daemon", cfg.LogLevel)
	if err != nil {
		logging.Fatalf("setup logging: %v", err)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Error("open database", "error", err)
		logging.Fatalf("open database: %v", err)
	}
	defer st.Close()

	if recovered, err := st.RecoverRunningJobs(context.Background()); err != nil {
		log.Warn("recover interrupted jobs", "error", err)
	} else if recovered > 0 {
		log.Warn("marked interrupted jobs as failed", "count", recovered)
	}
	if recovered, err := st.RecoverInterruptedBackups(context.Background()); err != nil {
		log.Warn("recover interrupted backups", "error", err)
	} else if recovered > 0 {
		log.Warn("marked interrupted backups as failed", "count", recovered)
	}

	// Idempotent: system presets are seeded on every start and after updates.
	if inserted, flagged, err := sites.SeedPresets(context.Background(), st); err != nil {
		logging.Fatalf("seed presets: %v", err)
	} else if inserted > 0 || flagged > 0 {
		log.Info("system presets updated", "inserted", inserted, "updates_available", flagged)
	}
	actualDefault, err := phpversions.Seed(context.Background(), st, cfg.PHPDefault)
	if err != nil {
		logging.Fatalf("seed php registry: %v", err)
	}
	if err := services.Seed(context.Background(), st); err != nil {
		logging.Fatalf("seed services: %v", err)
	}
	if actualDefault != "" && actualDefault != cfg.PHPDefault {
		log.Warn("configured PHP default is not installed; using an installed version",
			"configured", cfg.PHPDefault, "actual", actualDefault)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	hc := helper.NewClient(cfg.HelperSocket)
	jm := jobs.New(st, log)
	jm.Register("system.echo", func(ctx context.Context, payload string) (string, error) {
		return payload, nil
	})
	// Reloading php-fpm from an HTTP request would kill the very worker that
	// serves the panel. The daemon performs the reload asynchronously instead.
	jm.Register("php.fpm.reload", func(ctx context.Context, payload string) (string, error) {
		var req struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			return "", err
		}
		if err := hc.PHPFPMReload(req.Version); err != nil {
			return "", err
		}
		return "php-fpm " + req.Version + " reloaded", nil
	})
	phpversions.RegisterJobs(jm, st, hc, log)
	services.RegisterJobs(jm, st, hc, log)
	tools.RegisterJobs(jm, hc, log)
	backups.RegisterJobs(jm, st, hc, log)
	mail.RegisterJobs(jm, st, hc, log)
	var wg sync.WaitGroup
	start := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	start(func() { jm.Run(ctx) })
	start(func() { backups.Run(ctx, st, jm, log) })

	srv := api.New(cfg, *path, st, hc, jm, log)
	// The panel is served over TLS from the first start: a self-signed
	// certificate for the addresses it answers on, replaced by the certbot
	// certificate once the panel domain has one. A failure here must not stop
	// the daemon — the panel still answers over plain HTTP in that case.
	if err := srv.EnsurePanel(); err != nil {
		log.Warn("panel listener is not published", "error", err)
	}

	mon := metrics.NewMonitor(
		metrics.NewCollector(""),
		time.Duration(cfg.MetricsInterval)*time.Second,
		time.Duration(cfg.MetricsHistoryMinutes)*time.Minute,
		metrics.NewHelperJournal(hc),
		cfg.MetricsAlertCPU, cfg.MetricsAlertMemory, log,
	)
	mon.SetEventStore(st)
	srv.SetMonitor(mon)
	start(func() { mon.Start(ctx) })

	updater := update.NewService(update.Options{
		Store:   st,
		Version: build.Version,
		Mirror:  func() string { return srv.Config().UpdatesMirror },
		Auto:    func() bool { return srv.Config().UpdatesAuto },
		Start:   func(ctx context.Context) error { return hc.UpdateStart() },
		Log:     log,
	})
	srv.SetUpdateService(updater)
	start(func() { updater.Run(ctx) })

	// Per-site usage for diagnostics: nginx access log, php-fpm pool workers
	// and site directories.
	ensureUsageLogFormat(hc, log)
	usage := siteusage.New(
		siteusage.UsageLogPath,
		func(ctx context.Context) ([]siteusage.Site, error) {
			list, err := st.ListSites(ctx)
			if err != nil {
				return nil, err
			}
			out := make([]siteusage.Site, 0, len(list))
			for _, site := range list {
				out = append(out, siteusage.Site{
					ID: site.ID, Name: site.Name, Domain: site.Domain,
					Root: site.Root, Hosts: site.Aliases,
					RetentionDays: site.UsageRetentionDays,
				})
			}
			return out, nil
		},
		func(ctx context.Context, path string) (int64, error) {
			return hc.DirSize(path)
		}, log)
	usage.SetStorage(st)
	srv.SetUsage(usage)
	start(func() { usage.Start(ctx) })

	// Outgoing mail activity: per-UID SMTP connections and Postfix sender
	// rates for the "Почта" screen and the dashboard attention banner.
	mailMon := mail.NewMonitor(hc, log)
	srv.SetMailMonitor(mailMon)
	start(func() { mailMon.Start(ctx) })

	// Remove expired tokens periodically.
	start(func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := st.DeleteExpiredTokens(ctx); err != nil {
					log.Warn("cleanup expired tokens", "error", err)
				}
			}
		}
	})

	start(func() {
		if err := srv.Serve(); err != nil {
			log.Error("local api server stopped", "error", err)
			cancel()
		}
	})
	if cfg.APIRemote {
		start(func() {
			if err := srv.ServeRemote(ctx); err != nil {
				log.Error("remote api server stopped", "error", err)
			}
		})
	}
	log.Info("base200d started", "version", build.Version, "config", *path,
		"remote_api", cfg.APIRemote, "api_port", cfg.APIPort)

	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	<-ch
	log.Info("base200d stopping")
	cancel()
	shutdownCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Warn("api shutdown", "error", err)
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-shutdownCtx.Done():
		log.Warn("background workers did not stop before shutdown deadline")
	}
}

// ensureUsageLogFormat keeps the nginx usage drop-in on the format the
// collector parses. Upgrades append fields to the format; without this step
// existing installs would keep the old four-field line until install.sh runs.
func ensureUsageLogFormat(hc *helper.Client, log *slog.Logger) {
	_, current, err := hc.ReadFile(siteusage.NginxConfPath)
	if err != nil {
		log.Warn("site usage: read nginx log format", "error", err)
		return
	}
	if strings.TrimSpace(string(current)) == strings.TrimSpace(siteusage.NginxConf) {
		return
	}
	if err := hc.WriteConfig(siteusage.NginxConfPath, siteusage.NginxConf, 0o644); err != nil {
		log.Warn("site usage: write nginx log format", "error", err)
		return
	}
	if ok, output, err := hc.NginxTest(); err != nil || !ok {
		log.Warn("site usage: nginx test failed after log format update", "error", err, "output", output)
		return
	}
	if err := hc.NginxReload(); err != nil {
		log.Warn("site usage: nginx reload", "error", err)
	}
}
