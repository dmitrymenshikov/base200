// Package api exposes the Base200 REST API.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/mail"
	"github.com/dmitrymenshikov/base200/internal/metrics"
	"github.com/dmitrymenshikov/base200/internal/secrets"
	"github.com/dmitrymenshikov/base200/internal/siteusage"
	"github.com/dmitrymenshikov/base200/internal/store"
	"github.com/dmitrymenshikov/base200/internal/update"
)

// Helper is the subset of the root helper used by the API.
type Helper interface {
	Ping() error
	SystemctlStatus(unit string) (string, error)
	UnitEnabled(unit string) (string, error)
	SystemReboot(units []string) (enabled []string, warnings []string, err error)
	UpdateStart() error
	UpdateStatus() (helper.UpdateStatus, error)
	WriteConfig(path, content string, mode int) error
	Mkdir(path string, mode int) error
	ReadFile(path string) (bool, []byte, error)
	ReadFileTail(path string) (bool, []byte, bool, error)
	ListDir(path string) ([]helper.DirEntry, error)
	DirSize(path string) (int64, error)
	RemovePath(path string, recursive bool) error
	Chown(path, owner string, recursive bool) error
	MoveSite(src, dst, owner string) error
	Chmod(path string, dirMode, fileMode int) error
	NginxTest() (bool, string, error)
	NginxReload() error
	PHPFPMTest(version string) (bool, string, error)
	PHPFPMReload(version string) error
	PHPModule(version, module, action string) error
	PHPModuleScan(version string) (enabled, available []string, err error)
	PHPPackages(version, action string, packages []string, ppa bool) (string, error)
	ToolPackages(key, action string) (string, error)
	SSHDTest() (bool, string, error)
	SSHDReload() error
	SFTPAccount(action, username, home, password, publicKey string) error
	SFTPAccountUpdate(username, home, password, publicKey string, clearKey bool) error
	ConfigureUserSSH(username, home, password, publicKey string, sshAccess, clearKey bool) error
	ServicePackages(pkg, action string) (string, error)
	ServiceUnit(unit, action string) (string, error)
	Certbot(action, domains string, dryRun bool, certPath string) (string, error)
	CertInfo(certPath string) (string, []byte, error)
	ReadCertFile(certPath string) ([]byte, error)
	WriteBasicAuthFile(path, user, password string) error
	Fail2banBanned() (string, error)
	UFW(action string, port int) (string, error)
	BackupCreate(kind, name, sites, dumps string, compressionLevel int) (string, int64, string, error)
	BackupRestore(kind, path string) ([]string, error)
	BackupDelete(path string) error

	MailInstall(mailname string) (string, error)
	MailApply(params map[string]string) error
	MailStatus() (installed, active, hasPassword bool, err error)
	MailQueue() (string, int, error)
	MailConnections() ([]mail.SMTPConnection, error)
	WorkerApply(spec helper.WorkerSpec) error
	WorkerDelete(unit string) error
	RabbitMQUser(username, password string) error

	// S12: privileged database and per-site auth operations.
	Database(action, engine, name, user, password, database string, privileges ...string) (map[string]string, error)
	DatabaseDump(database, engine, path string) (string, error)
	DatabaseRestore(database, engine, path string) error
	Redis(action string, db int) (string, error)
	BasicAuthWrite(path string, lines []string) error
	BasicAuthHash(password string) (string, error)
}

// Mode selects trust rules for a listener.
type Mode int

const (
	// ModeLocal trusts any process that can open the Unix socket.
	ModeLocal Mode = iota
	// ModeRemote requires a bearer token for every endpoint except login.
	ModeRemote
)

// Server serves the Base200 API over a Unix socket and optional TLS listener.
type Server struct {
	mu         sync.RWMutex
	cfg        config.Config
	configPath string
	store      *store.Store
	helper     Helper
	jobs       *jobs.Manager
	log        *slog.Logger
	started    time.Time
	limiter    *rateLimiter
	monitor    *metrics.Monitor
	usage      *siteusage.Collector
	mailMon    *mail.Monitor
	updates    *update.Service
	secrets    *secrets.Cipher

	localServer  *http.Server
	remoteServer *http.Server
}

// New creates an API server. helper and jm may be nil in tests and degraded mode.
func New(cfg config.Config, configPath string, st *store.Store, h Helper, jm *jobs.Manager, log *slog.Logger) *Server {
	if configPath == "" {
		configPath = config.DefaultPath
	}
	if log == nil {
		log = slog.Default()
	}
	// The master key stays next to core state; losing it only loses the
	// ability to decrypt stored DB passwords, never the state itself.
	var cipher *secrets.Cipher
	if cfg.DBPath != "" {
		var err error
		cipher, err = secrets.LoadOrCreate(filepath.Join(filepath.Dir(cfg.DBPath), "master.key"))
		if err != nil {
			log.Error("cannot load credential master key", "error", err)
		}
	}
	return &Server{
		cfg:        cfg,
		configPath: configPath,
		store:      st,
		helper:     h,
		jobs:       jm,
		log:        log,
		started:    time.Now(),
		limiter:    newRateLimiter(10, time.Minute),
		secrets:    cipher,
	}
}

// SetMonitor attaches the in-memory metrics monitor to the API.
func (s *Server) SetMonitor(m *metrics.Monitor) {
	s.mu.Lock()
	s.monitor = m
	s.mu.Unlock()
}

// SetUsage attaches the per-site usage collector (diagnostics "Сайты" block).
func (s *Server) SetUsage(u *siteusage.Collector) {
	s.mu.Lock()
	s.usage = u
	s.mu.Unlock()
}

// SetMailMonitor attaches the outgoing mail activity monitor.
func (s *Server) SetMailMonitor(m *mail.Monitor) {
	s.mu.Lock()
	s.mailMon = m
	s.mu.Unlock()
}

// SetUpdateService attaches the update checker/auto-updater.
func (s *Server) SetUpdateService(u *update.Service) {
	s.mu.Lock()
	s.updates = u
	s.mu.Unlock()
}

// Config returns a snapshot of the current configuration.
func (s *Server) Config() config.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)

	mux.HandleFunc("POST /api/v1/auth/login", s.login)
	mux.HandleFunc("POST /api/v1/auth/logout", s.logout)
	mux.HandleFunc("POST /api/v1/auth/password", s.changePassword)
	mux.HandleFunc("GET /api/v1/auth/me", s.me)
	mux.HandleFunc("GET /api/v1/me/quotas", s.getMyQuotas)

	mux.HandleFunc("GET /api/v1/system/status", s.status)
	mux.HandleFunc("GET /api/v1/system/boot-check", s.bootCheck)
	mux.HandleFunc("POST /api/v1/system/reboot", s.reboot)
	mux.HandleFunc("GET /api/v1/system/config", s.getConfig)
	mux.HandleFunc("PATCH /api/v1/system/config", s.patchConfig)
	mux.HandleFunc("GET /api/v1/system/update", s.updateOverview)
	mux.HandleFunc("GET /api/v1/system/update/status", s.updateStatus)
	mux.HandleFunc("POST /api/v1/system/update/check", s.updateCheck)
	mux.HandleFunc("POST /api/v1/system/update", s.updateStart)

	mux.HandleFunc("GET /api/v1/users", s.listUsers)
	mux.HandleFunc("POST /api/v1/users", s.createUser)
	mux.HandleFunc("GET /api/v1/users/{id}", s.getUser)
	mux.HandleFunc("PATCH /api/v1/users/{id}", s.updateUser)
	mux.HandleFunc("DELETE /api/v1/users/{id}", s.deleteUser)
	mux.HandleFunc("GET /api/v1/users/{id}/sites", s.getUserSites)
	mux.HandleFunc("PUT /api/v1/users/{id}/sites", s.setUserSites)
	mux.HandleFunc("GET /api/v1/users/{id}/tokens", s.listUserTokens)
	mux.HandleFunc("POST /api/v1/users/{id}/tokens", s.createUserToken)
	mux.HandleFunc("DELETE /api/v1/tokens/{id}", s.deleteUserToken)

	mux.HandleFunc("GET /api/v1/audit", s.listAudit)

	mux.HandleFunc("GET /api/v1/jobs", s.listJobs)
	mux.HandleFunc("POST /api/v1/jobs", s.createJob)
	mux.HandleFunc("GET /api/v1/jobs/{id}", s.getJob)

	mux.HandleFunc("GET /api/v1/metrics", s.getMetrics)
	mux.HandleFunc("GET /api/v1/metrics/stream", s.streamMetrics)
	mux.HandleFunc("GET /api/v1/metrics/stats", s.getMetricsStats)
	mux.HandleFunc("GET /api/v1/events", s.listEvents)

	mux.HandleFunc("GET /api/v1/sites", s.listSites)
	mux.HandleFunc("GET /api/v1/sites/usage", s.siteUsage)
	mux.HandleFunc("POST /api/v1/sites", s.createSite)
	mux.HandleFunc("GET /api/v1/sites/{id}", s.getSite)
	mux.HandleFunc("PATCH /api/v1/sites/{id}", s.updateSite)
	mux.HandleFunc("DELETE /api/v1/sites/{id}", s.deleteSite)
	mux.HandleFunc("POST /api/v1/sites/{id}/apply", s.applySiteHandler)
	mux.HandleFunc("PUT /api/v1/sites/{id}/log-settings", s.updateSiteLogSettings)
	mux.HandleFunc("GET /api/v1/sites/{id}/databases", s.getSiteDatabases)
	mux.HandleFunc("PUT /api/v1/sites/{id}/databases", s.setSiteDatabases)
	mux.HandleFunc("GET /api/v1/sites/{id}/usage", s.getSiteUsage)
	mux.HandleFunc("GET /api/v1/sites/{id}/usage/series", s.siteUsageSeries)
	mux.HandleFunc("GET /api/v1/sites/{id}/usage/paths", s.siteUsagePaths)
	mux.HandleFunc("GET /api/v1/sites/{id}/basic-auth", s.listBasicAuthUsers)
	mux.HandleFunc("POST /api/v1/sites/{id}/basic-auth", s.createBasicAuthUser)
	mux.HandleFunc("PATCH /api/v1/sites/{id}/basic-auth/{username}", s.updateBasicAuthUser)
	mux.HandleFunc("DELETE /api/v1/sites/{id}/basic-auth/{username}", s.deleteBasicAuthUser)
	mux.HandleFunc("GET /api/v1/sites/{id}/redirects", s.listRedirects)
	mux.HandleFunc("POST /api/v1/sites/{id}/redirects", s.createRedirect)
	mux.HandleFunc("PATCH /api/v1/redirects/{id}", s.updateRedirect)
	mux.HandleFunc("DELETE /api/v1/redirects/{id}", s.deleteRedirect)

	mux.HandleFunc("GET /api/v1/presets", s.listPresets)
	mux.HandleFunc("POST /api/v1/presets", s.createPreset)
	mux.HandleFunc("POST /api/v1/presets/restore-defaults", s.restorePresets)
	mux.HandleFunc("GET /api/v1/presets/{id}", s.getPreset)
	mux.HandleFunc("PATCH /api/v1/presets/{id}", s.updatePreset)
	mux.HandleFunc("DELETE /api/v1/presets/{id}", s.deletePreset)
	mux.HandleFunc("POST /api/v1/presets/{id}/duplicate", s.duplicatePreset)

	mux.HandleFunc("GET /api/v1/php/versions", s.listPHPVersions)
	mux.HandleFunc("POST /api/v1/php/versions/refresh", s.refreshPHPVersions)
	mux.HandleFunc("GET /api/v1/php/versions/{version}", s.getPHPVersion)
	mux.HandleFunc("PATCH /api/v1/php/versions/{version}", s.updatePHPVersion)
	mux.HandleFunc("POST /api/v1/php/versions/{version}/install", s.installPHPVersion)
	mux.HandleFunc("POST /api/v1/php/versions/{version}/update", s.updatePHPVersionPackages)
	mux.HandleFunc("GET /api/v1/php/versions/{version}/modules", s.listPHPModules)
	mux.HandleFunc("POST /api/v1/php/versions/{version}/modules/refresh", s.refreshPHPModules)
	mux.HandleFunc("POST /api/v1/php/versions/{version}/modules", s.installPHPModule)
	mux.HandleFunc("PATCH /api/v1/php/versions/{version}/modules/{name}", s.updatePHPModule)
	mux.HandleFunc("DELETE /api/v1/php/versions/{version}/modules/{name}", s.removePHPModule)

	mux.HandleFunc("GET /api/v1/sftp", s.listSFTP)
	mux.HandleFunc("POST /api/v1/sftp", s.createSFTP)
	mux.HandleFunc("GET /api/v1/sftp/{id}", s.getSFTP)
	mux.HandleFunc("PATCH /api/v1/sftp/{id}", s.updateSFTP)
	mux.HandleFunc("POST /api/v1/sftp/{id}/reset-password", s.resetSFTPPassword)
	mux.HandleFunc("DELETE /api/v1/sftp/{id}", s.deleteSFTP)

	mux.HandleFunc("GET /api/v1/services", s.listServices)
	mux.HandleFunc("GET /api/v1/services/{name}", s.getService)
	mux.HandleFunc("POST /api/v1/services/{name}/install", s.installService)
	mux.HandleFunc("DELETE /api/v1/services/{name}", s.removeService)
	mux.HandleFunc("POST /api/v1/services/{name}/action", s.serviceAction)
	mux.HandleFunc("PATCH /api/v1/services/{name}", s.updateService)

	mux.HandleFunc("GET /api/v1/mail", s.mailOverview)
	mux.HandleFunc("POST /api/v1/mail/install", s.mailInstall)
	mux.HandleFunc("PATCH /api/v1/mail/config", s.mailConfig)
	mux.HandleFunc("GET /api/v1/mail/logs", s.mailLogs)
	mux.HandleFunc("GET /api/v1/mail/activity", s.mailActivity)
	mux.HandleFunc("GET /api/v1/mail/dns", s.mailDNS)

	mux.HandleFunc("GET /api/v1/services/connections", s.serviceConnections)

	mux.HandleFunc("GET /api/v1/sites/{id}/workers", s.listSiteWorkers)
	mux.HandleFunc("POST /api/v1/sites/{id}/workers", s.createSiteWorker)
	mux.HandleFunc("POST /api/v1/sites/{id}/workers/{worker}/action", s.siteWorkerAction)
	mux.HandleFunc("DELETE /api/v1/sites/{id}/workers/{worker}", s.deleteSiteWorker)

	mux.HandleFunc("GET /api/v1/tools", s.listTools)
	mux.HandleFunc("POST /api/v1/tools/{key}/install", s.installTool)
	mux.HandleFunc("DELETE /api/v1/tools/{key}", s.removeTool)

	mux.HandleFunc("GET /api/v1/ssl/certificates", s.listCertificates)
	mux.HandleFunc("POST /api/v1/ssl/issue", s.issueCertificate)
	mux.HandleFunc("POST /api/v1/ssl/renew", s.renewCertificates)
	mux.HandleFunc("POST /api/v1/ssl/revoke", s.revokeCertificate)
	mux.HandleFunc("POST /api/v1/system/ssl/renewed", s.renewedHook)

	mux.HandleFunc("GET /api/v1/sites/{id}/features", s.getSiteFeatures)
	mux.HandleFunc("PUT /api/v1/sites/{id}/features", s.setSiteFeatures)
	mux.HandleFunc("GET /api/v1/sites/{id}/logs", s.siteLogs)
	mux.HandleFunc("GET /api/v1/security/banned", s.bannedIPs)
	mux.HandleFunc("POST /api/v1/security/ufw", s.ufwAction)
	mux.HandleFunc("GET /api/v1/cron", s.listCron)
	mux.HandleFunc("POST /api/v1/cron", s.createCron)
	mux.HandleFunc("DELETE /api/v1/cron/{id}", s.deleteCron)
	mux.HandleFunc("PATCH /api/v1/cron/{id}", s.updateCron)

	mux.HandleFunc("GET /api/v1/backups/policies", s.listBackupPolicies)
	mux.HandleFunc("GET /api/v1/backups/policies/{id}", s.getBackupPolicy)
	mux.HandleFunc("POST /api/v1/backups/policies", s.createBackupPolicy)
	mux.HandleFunc("PATCH /api/v1/backups/policies/{id}", s.updateBackupPolicy)
	mux.HandleFunc("DELETE /api/v1/backups/policies/{id}", s.deleteBackupPolicy)
	mux.HandleFunc("GET /api/v1/backups", s.listBackups)
	mux.HandleFunc("GET /api/v1/backups/archive/{id}/download", s.downloadBackup)
	mux.HandleFunc("DELETE /api/v1/backups/archive/{id}", s.deleteBackup)
	mux.HandleFunc("POST /api/v1/backups/run", s.runBackup)
	mux.HandleFunc("POST /api/v1/backups/restore", s.restoreBackup)
	mux.HandleFunc("POST /api/v1/system/backups", s.panelBackup)

	// Databases and caches (FR-15).
	mux.HandleFunc("GET /api/v1/databases", s.listDatabases)
	mux.HandleFunc("POST /api/v1/databases", s.createDatabase)
	mux.HandleFunc("GET /api/v1/databases/{id}", s.getDatabase)
	mux.HandleFunc("PATCH /api/v1/databases/{id}", s.updateDatabase)
	mux.HandleFunc("DELETE /api/v1/databases/{id}", s.deleteDatabase)
	mux.HandleFunc("GET /api/v1/databases/{id}/users", s.listDBUsers)
	mux.HandleFunc("POST /api/v1/databases/{id}/users", s.createDBUser)
	mux.HandleFunc("GET /api/v1/databases/{id}/users/{username}", s.getDBUser)
	mux.HandleFunc("PATCH /api/v1/databases/{id}/users/{username}", s.updateDBUser)
	mux.HandleFunc("DELETE /api/v1/databases/{id}/users/{username}", s.deleteDBUser)
	mux.HandleFunc("POST /api/v1/databases/{id}/dump", s.dumpDatabase)
	mux.HandleFunc("POST /api/v1/databases/{id}/restore", s.restoreDatabase)
	mux.HandleFunc("GET /api/v1/files", s.listFiles)
	mux.HandleFunc("GET /api/v1/files/content", s.readFile)
	return mux
}

// Handler returns the HTTP handler for a listener mode.
func (s *Server) Handler(mode Mode) http.Handler {
	var h http.Handler = s.routes()
	h = s.identity(mode, h)
	h = s.recoverer(h)
	h = s.requestLogger(h)
	h = s.cors(h)
	if mode == ModeRemote {
		h = s.allowlist(h)
	}
	return h
}

// Serve listens on the configured Unix socket until the process exits.
func (s *Server) Serve() error {
	cfg := s.Config()
	path := cfg.APISocket
	if err := ensureSocketDir(path); err != nil {
		return err
	}
	ln, err := listenUnix(path, 0o660)
	if err != nil {
		return err
	}
	defer ln.Close()
	s.log.Info("local api listening", "socket", path)
	srv := &http.Server{Handler: s.Handler(ModeLocal), ReadHeaderTimeout: 5 * time.Second}
	s.mu.Lock()
	s.localServer = srv
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.localServer = nil
		s.mu.Unlock()
	}()
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown stops both listeners and lets in-flight requests finish before the
// daemon closes the database.
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.RLock()
	local, remote := s.localServer, s.remoteServer
	s.mu.RUnlock()
	var errs []error
	if local != nil {
		if err := local.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if remote != nil {
		if err := remote.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok\n"))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

type errorEnvelope struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	var body errorEnvelope
	body.Error.Code = code
	body.Error.Message = friendlyError(message)
	writeJSON(w, status, body)
}

// friendlyErrors translates low-level API and validator messages into plain
// Russian for the Web UI and CLI. Keys are the exact messages produced by the
// handlers; everything else falls through with a neutral prefix so the panel
// never shows a bare "invalid ..." line.
var friendlyErrors = map[string]string{
	"invalid JSON body":                        "Не удалось прочитать данные формы. Попробуйте ещё раз",
	"payload must be valid JSON":               "Данные задания должны быть в формате JSON",
	"authentication required":                  "Нужно войти в панель",
	"admin role required":                      "Нужны права администратора",
	"bearer token required":                    "Нужен API-токен",
	"invalid or expired token":                 "Токен недействителен или истёк",
	"invalid username or password":             "Неправильный логин или пароль",
	"username and password are required":       "Укажите логин и пароль",
	"account is disabled":                      "Учётная запись отключена",
	"too many login attempts; try again later": "Слишком много попыток входа. Попробуйте позже",
	"cannot generate token":                    "Не удалось создать токен",
	"cannot store token":                       "Не удалось сохранить токен",
	"internal server error":                    "Внутренняя ошибка сервера",
	"client address is not allowlisted":        "Ваш IP-адрес не разрешён",
	"invalid site id":                          "Неправильный адрес сайта. Выберите сайт из списка",
	"site not found":                           "Сайт не найден",
	"invalid database id":                      "Неправильный идентификатор базы данных",
	"database not found":                       "База данных не найдена",
	"invalid database name":                    "Неправильное имя базы. Используйте латинские буквы, цифры и подчёркивание",
	"engine must be postgresql or mysql":       "Выберите движок: PostgreSQL или MySQL",
	// Older installs may still hold this message in queued jobs or logs.
	"engine must be postgresql, mysql or redis":                 "Выберите движок",
	"database already exists in Base200":                        "База данных с таким именем уже существует",
	"cannot create a database for another owner":                "Нельзя создать базу для другого пользователя",
	"database belongs to another owner":                         "База принадлежит другому пользователю",
	"users are managed only for PostgreSQL and MySQL databases": "Пользователи создаются только для PostgreSQL и MySQL",
	"invalid username or password (min 8 chars)":                "Неправильный логин или пароль (минимум 8 символов)",
	"password must be at least 8 characters":                    "Пароль должен быть не короче 8 символов",
	"password must be at least 6 characters":                    "Пароль должен быть не короче 6 символов",
	"credential store is unavailable":                           "Хранилище паролей недоступно",
	"dumps are supported only for PostgreSQL and MySQL":         "Дампы доступны только для PostgreSQL и MySQL",
	"неизвестный уровень доступа":                               "Неизвестный уровень доступа. Выберите: только чтение, чтение и запись или все права",
	"invalid user id":                                      "Неправильный идентификатор пользователя",
	"invalid token id":                                     "Неправильный идентификатор токена",
	"invalid job id":                                       "Неправильный идентификатор задания",
	"job not found":                                        "Задание не найдено",
	"job runner is not configured":                         "Очередь заданий не настроена",
	"invalid policy id":                                    "Неправильный идентификатор политики",
	"backup is not finished successfully":                  "Бэкап ещё не завершился",
	"panel restore requires a stopped daemon":              "Восстановление панели выполняется только при остановленном демоне",
	"name and a 5-field schedule are required":             "Укажите название и расписание из 5 полей",
	"invalid preset id":                                    "Неправильный идентификатор пресета",
	"name and template are required":                       "Укажите название и шаблон",
	"name and template must not be empty":                  "Название и шаблон не могут быть пустыми",
	"port must be 1..65535":                                "Порт должен быть от 1 до 65535",
	"memory_mb must be 16..65536":                          "Память должна быть от 16 до 65536 МБ",
	"bind must be localhost":                               "Адрес должен быть локальным (127.0.0.1)",
	"action must be start, stop, restart or reload":        "Допустимые действия: start, stop, restart, reload",
	"invalid cron id":                                      "Неправильный идентификатор задания cron",
	"cron schedule must have 5 fields":                     "Расписание cron должно содержать 5 полей",
	"invalid cron command":                                 "Неправильная команда cron",
	"invalid schedule or command":                          "Проверьте расписание и команду",
	"minutes must be 1..1440":                              "Период должен быть от 1 до 1440 минут",
	"limit must be 1..200":                                 "Лимит должен быть от 1 до 200",
	"metrics collector is not running":                     "Сбор метрик не запущен",
	"enabled is required":                                  "Укажите, включено ли значение",
	"status must be active, security-only or eol":          "Статус должен быть active, security-only или eol",
	"cannot unset default without setting another version": "Сначала выберите другую версию по умолчанию",
	"SFTP username already exists":                         "Такой SFTP-пользователь уже существует",
	"basic_auth needs user and password (>=6 chars)":       "Укажите пользователя и пароль (не менее 6 символов)",
	"invalid redirect id":                                  "Неправильный идентификатор редиректа",
	"at least one domain is required":                      "Укажите хотя бы один домен",
	"name and a 5-field schedule":                          "Укажите название и расписание из 5 полей",
	"cannot delete the last active administrator":          "Нельзя удалить последнего активного администратора",
	"cannot delete your own account":                       "Нельзя удалить свою учётную запись",
	"cannot read another user":                             "Нет доступа к данным другого пользователя",
	"cannot attach another owner's database":               "Нельзя подключить базу другого пользователя",
}

func friendlyError(message string) string {
	if translated, ok := friendlyErrors[message]; ok {
		return translated
	}
	if translated, ok := friendlyRuntimeError(message); ok {
		return translated
	}
	// Messages built with a value at runtime.
	switch {
	case strings.HasPrefix(message, "invalid site name "):
		return "Неправильный адрес сайта «" + quotedValue(message) + "». Используйте 2–32 символа: строчные латинские буквы, цифры и дефис."
	case strings.HasPrefix(message, "invalid domain "):
		return "Неправильный адрес сайта «" + quotedValue(message) + "». Укажите домен без http:// и пути, например example.com."
	case strings.HasPrefix(message, "invalid preset key ") || strings.HasPrefix(message, "unknown preset "):
		return "Неизвестный пресет «" + lastValue(message) + "». Выберите пресет из списка."
	case strings.HasPrefix(message, "unknown PHP version "):
		return "Версия PHP «" + quotedValue(message) + "» не найдена. Выберите версию из списка."
	case strings.HasPrefix(message, "PHP ") && strings.Contains(message, "is not installed"):
		return "Версия PHP не установлена. Установите её в разделе «PHP»."
	case strings.HasPrefix(message, "PHP ") && strings.Contains(message, "end-of-life"):
		return "Версия PHP устарела (end-of-life). Выберите актуальную версию."
	case strings.HasPrefix(message, "unknown owner "):
		return "Владелец не найден. Выберите пользователя из списка."
	case strings.HasPrefix(message, "unknown service "):
		return "Неизвестный сервис «" + lastValue(message) + "». Выберите сервис из списка."
	case strings.HasPrefix(message, "unknown site id "):
		return "Сайт не найден. Выберите сайт из списка."
	case strings.HasPrefix(message, "invalid index file "):
		return "Неправильный путь к файлу «" + quotedValue(message) + "». Укажите путь без ведущего / и без «..»."
	case strings.HasPrefix(message, "invalid PHP setting key ") || strings.HasPrefix(message, "invalid value for PHP setting "):
		return "Неправильная настройка PHP «" + quotedValue(message) + "»."
	case strings.HasPrefix(message, "invalid UNIX username ") || strings.HasPrefix(message, "invalid SFTP username "):
		return "Неправильный системный логин «" + quotedValue(message) + "». Допустимы строчные латинские буквы, цифры, дефис и подчёркивание."
	case strings.HasPrefix(message, "UNIX username ") && strings.HasSuffix(message, "is reserved"):
		return "Этот системный логин зарезервирован системой. Выберите другой."
	case strings.Contains(message, "UNIX user ") && strings.Contains(message, "already exists"):
		return "Системный логин уже занят в системе. Выберите другой."
	case strings.HasPrefix(message, "invalid module name "):
		return "Неправильное имя модуля PHP «" + quotedValue(message) + "»."
	case strings.HasPrefix(message, "helper: ") || strings.HasPrefix(message, "nginx test failed") ||
		strings.HasPrefix(message, "php-fpm ") || strings.HasPrefix(message, "create site directory") ||
		strings.HasPrefix(message, "write nginx config") || strings.HasPrefix(message, "nginx reload"):
		return "Ошибка при настройке сервера: " + summarizeToolError(message)
	}
	return message
}

func quotedValue(message string) string {
	start := strings.IndexByte(message, '"')
	if start < 0 {
		return ""
	}
	rest := message[start+1:]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return rest
	}
	return rest[:end]
}

func lastValue(message string) string {
	parts := strings.Fields(message)
	if len(parts) == 0 {
		return ""
	}

	return parts[len(parts)-1]
}

func isNotFound(err error) bool {
	return errors.Is(err, store.ErrNotFound)
}
