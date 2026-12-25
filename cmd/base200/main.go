package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dmitrymenshikov/base200/internal/api"
	"github.com/dmitrymenshikov/base200/internal/build"
	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/metrics"
	"github.com/dmitrymenshikov/base200/internal/store"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

var configPath string
var outputFormat string

const (
	// userBinDir holds the only user-facing command: base200.
	userBinDir = "/usr/local/bin"
	// serviceBinDir holds internal daemon/helper binaries, kept out of PATH.
	serviceBinDir = "/usr/lib/base200"
	// webRoot is the system-site package shared by nginx and the panel.
	webRoot = "/usr/share/base200/web"
)

// Variables rather than constants so tests can point destructive commands at
// temporary directories. Production defaults are the real system paths.
var (
	cliUserBinDir      = userBinDir
	cliServiceBinDir   = serviceBinDir
	uninstallSystemctl = "/usr/bin/systemctl"
	uninstallDataPaths = []string{"/etc/base200", "/var/lib/base200", "/var/log/base200", "/run/base200"}
	uninstallAdminFile = "/root/.base200-admin-password"
	uninstallWebRoot   = webRoot
	uninstallWebParent = "/usr/share/base200"
	// The panel and per-site nginx/FPM configs are not part of the core data
	// paths, which is why the old uninstall left a working web panel behind.
	uninstallNginxConfigs = []string{
		"/etc/nginx/conf.d/base200-panel.conf",
		"/etc/nginx/conf.d/base200-usage.conf",
		"/etc/logrotate.d/base200-usage",
		"/etc/nginx/base200-tools.conf",
		"/etc/nginx/conf.d/base200-tools.conf",
	}
	uninstallNginxSiteGlob = "/etc/nginx/conf.d/base200-*.conf"
	uninstallFPMPoolGlob   = "/etc/php/*/fpm/pool.d/base200-*.conf"
	// systemd units and logrotate configs are owned by the installer, not by the
	// data directories above: without them a removed panel left dead units and a
	// logrotate job pointing at deleted logs.
	uninstallUnitPaths = []string{
		"/etc/systemd/system/base200d.service",
		"/etc/systemd/system/base200helper.service",
		"/etc/systemd/system/base200-logrotate-sites.service",
		"/etc/systemd/system/base200-logrotate-sites.timer",
		"/etc/systemd/system/timers.target.wants/base200-logrotate-sites.timer",
	}
	uninstallLogrotatePaths    = []string{"/etc/logrotate.d/base200", "/etc/logrotate.d/base200-usage"}
	uninstallLogrotateSiteGlob = "/etc/logrotate.d/base200-site-*"
	uninstallUserDataPaths     = []string{"/var/www/users"}
	uninstallUserdel           = "/usr/sbin/userdel"
)

const uninstallWarning = `ВНИМАНИЕ: Base200 будет удалён полностью и безвозвратно.
Будут удалены все записи и данные:
  - сайты, их файлы и SFTP-каталоги пользователей (включая /var/www/users);
  - базы данных, пользователи БД и всё, что создано через панель;
  - учётные записи панели, токены, сессии, настройки и ADMIN-пароль;
  - бэкапы, SSL-сертификаты, задания и журнал аудита;
  - веб-панель, конфигурация nginx/php-fpm, службы и бинарники Base200.
Программы и пакеты, установленные через раздел «Сервисы» (MySQL, PostgreSQL,
Redis и т.п.), остаются на машине — удалите их отдельно, если они не нужны.`

var confirmUninstall = askUninstallConfirmation

func askUninstallConfirmation() (bool, error) {
	info, err := os.Stdin.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false, fmt.Errorf("pass --yes to confirm removal")
	}
	fmt.Println(uninstallWarning)
	fmt.Print("Удалить Base200 вместе со всеми данными? [y/N]: ")
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && answer == "" {
		return false, fmt.Errorf("read confirmation: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes", "да":
		return true, nil
	default:
		return false, nil
	}
}

// Human-readable terminal output. Colours are disabled for pipes and when
// NO_COLOR is set, so scripts still get plain text.
const (
	ansiReset = "\033[0m"
	ansiGreen = "\033[32m"
	ansiRed   = "\033[31m"
	ansiDim   = "\033[2m"
)

func terminalColor() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	info, err := os.Stdout.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func paint(code, text string) string {
	if !terminalColor() {
		return text
	}
	return code + text + ansiReset
}

func statusBool(value any, key string) bool {
	m, ok := value.(map[string]any)
	if !ok {
		return false
	}
	v, _ := m[key].(bool)
	return v
}

func statusString(value any, key string) string {
	m, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// emit writes structured output in the requested format, falling back to the
// supplied table printer.
func emit(data any, tableFn func()) error {
	switch outputFormat {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(data)
	case "yaml":
		out, err := yaml.Marshal(data)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(out)
		return err
	default:
		tableFn()
		return nil
	}
}

func main() {
	root := newRootCommand()
	if err := root.Execute(); err != nil {
		var exitErr *cliExitError
		if errors.As(err, &exitErr) {
			if exitErr.message != "" {
				fmt.Fprintln(os.Stderr, exitErr.message)
			}
			os.Exit(exitErr.code)
		}
		fmt.Fprintln(os.Stderr, "base200:", err)
		os.Exit(1)
	}
}

func newRootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "base200",
		Short:         "Base200 control CLI",
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			switch outputFormat {
			case "table", "json", "yaml":
				return nil
			default:
				return fmt.Errorf("unknown --output %q (expected table, json or yaml)", outputFormat)
			}
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	root.PersistentFlags().StringVar(&configPath, "config", config.DefaultPath, "configuration file")
	root.PersistentFlags().StringVar(&outputFormat, "output", "table", "output format: table, json, yaml")

	root.AddCommand(versionCmd())
	root.AddCommand(statusCmd())
	root.AddCommand(configCmd())
	root.AddCommand(updateCmd())
	root.AddCommand(rebootCmd())
	root.AddCommand(userCmd())
	root.AddCommand(auditCmd())
	root.AddCommand(monitorCmd())
	root.AddCommand(topCmd())
	root.AddCommand(eventsCmd())
	root.AddCommand(siteCmd())
	root.AddCommand(presetCmd())
	root.AddCommand(phpCmd())
	root.AddCommand(sftpCmd())
	root.AddCommand(serviceCmd())
	root.AddCommand(sslCmd())
	root.AddCommand(featureCmd())
	root.AddCommand(securityCmd())
	root.AddCommand(cronCmd())
	root.AddCommand(backupCmd())
	root.AddCommand(dbCmd())
	root.AddCommand(tokenCmd())
	root.AddCommand(basicAuthCmd())
	root.AddCommand(redirectCmd())
	root.AddCommand(jobCmd())
	root.AddCommand(uninstallCmd())
	return root
}

func loadConfig() (config.Config, error) {
	return config.Load(configPath)
}

func apiClient() (*api.Client, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	return &api.Client{Socket: cfg.APISocket}, nil
}

func versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version",
		Run: func(_ *cobra.Command, _ []string) {
			fmt.Println(build.Full())
		},
	}
}

func statusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show daemon status",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			status, err := c.GetStatus()
			if err != nil {
				return err
			}
			return emit(status, func() {
				helperOK := statusBool(status["helper"], "reachable")
				dbOK := statusBool(status["database"], "ok")
				working := helperOK && dbOK
				state := paint(ansiRed, "не работает")
				if working {
					state = paint(ansiGreen, "работает")
				}
				fmt.Printf("Base200: %s\n", state)
				yesNo := func(v bool) string {
					if v {
						return paint(ansiGreen, "да")
					}
					return paint(ansiRed, "нет")
				}
				label := func(text string) string { return paint(ansiDim, text) }
				fmt.Printf("  %s:       %v\n", label("Версия"), status["version"])
				if installed, err := readInstalledState(); err == nil && installed.Web != "" {
					fmt.Printf("  %s: %s\n", label("Версия веба"), installed.Web)
				}
				fmt.Printf("  %s:      %s\n", label("Хелпер"), yesNo(helperOK))
				fmt.Printf("  %s: %s\n", label("База данных"), yesNo(dbOK))
				if uptime, ok := status["uptime_seconds"].(int); ok && uptime > 0 {
					fmt.Printf("  %s: %d мин %d с\n", label("Время работы"), uptime/60, uptime%60)
				}
				if domain := statusString(status["config"], "panel_domain"); domain != "" {
					fmt.Printf("  %s: %s\n", label("Домен панели"), domain)
				}
			})
		},
	}
}

func configCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Manage configuration"}
	cmd.AddCommand(&cobra.Command{
		Use:   "get [key]",
		Short: "Print all config or one key",
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			cfg, err := c.GetConfig()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return emit(cfg, func() {
					data, _ := json.MarshalIndent(cfg, "", "  ")
					fmt.Println(string(data))
				})
			}
			value, err := cfg.Get(args[0])
			if err != nil {
				return err
			}
			return emit(map[string]string{args[0]: value}, func() {
				fmt.Println(value)
			})
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "set <key> <value>",
		Short: "Set a configuration key",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if err := c.SetConfig(args[0], args[1]); err != nil {
				return err
			}
			fmt.Printf("%s = %s\n", args[0], args[1])
			return nil
		},
	})
	return cmd
}

func uninstallCmd() *cobra.Command {
	var yes, keepData, deleteData bool
	cmd := &cobra.Command{
		Use:   "uninstall",
		Short: "Remove Base200 from this machine",
		Long: "Remove binaries, services, the web panel and all Base200 data.\n" +
			"By default sites, databases, panel users, backups and their files are deleted.\n" +
			"Use --keep-data to keep configuration and state. Pass --yes to skip the prompt.",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_ = deleteData // deprecated flag, data is removed by default now
			if keepData && cmd.Flags().Changed("delete-data") {
				return fmt.Errorf("use either --keep-data or --delete-data, not both")
			}
			if !yes {
				confirmed, err := confirmUninstall()
				if err != nil {
					return err
				}
				if !confirmed {
					return fmt.Errorf("uninstall cancelled")
				}
			}
			if keepData {
				fmt.Println("keeping configuration and state (--keep-data)")
			} else {
				fmt.Println("deleting all Base200 data: sites, databases, users, backups and site files")
			}

			// Site roots and UNIX accounts must be read while the core is up.
			var siteRoots, systemUsers []string
			if !keepData {
				siteRoots, systemUsers = uninstallCollectData()
			}

			for _, unit := range []string{"base200d", "base200helper"} {
				_ = exec.Command(uninstallSystemctl, "disable", "--now", unit).Run()
			}
			// Web panel, nginx vhosts and every php-fpm pool created by Base200.
			for _, path := range uninstallManagedPaths() {
				if err := os.RemoveAll(path); err != nil {
					return fmt.Errorf("remove %s: %w", path, err)
				}
			}
			// Drop nginx/FPM configuration that referenced deleted pools.
			for _, unit := range []string{"nginx", "php8.4-fpm", "php8.3-fpm"} {
				_ = exec.Command(uninstallSystemctl, "reload", unit).Run()
			}
			// The unit files are gone now; without this systemd keeps reporting
			// removed services as "not-found" until the next boot.
			_ = exec.Command(uninstallSystemctl, "daemon-reload").Run()
			for _, name := range []string{"base200d", "base200helper"} {
				_ = os.Remove(filepath.Join(cliServiceBinDir, name))
			}
			_ = os.RemoveAll(cliServiceBinDir)
			// Clean up names from installations made before the single-entry-point change.
			for _, name := range []string{"base200", "base200ctl", "base200d", "base200helper"} {
				_ = os.Remove(filepath.Join(cliUserBinDir, name))
			}
			if !keepData {
				for _, root := range siteRoots {
					if err := os.RemoveAll(root); err != nil {
						return fmt.Errorf("remove site files %s: %w", root, err)
					}
				}
				for _, path := range append(append([]string{}, uninstallUserDataPaths...), uninstallDataPaths...) {
					if err := os.RemoveAll(path); err != nil {
						return fmt.Errorf("remove %s: %w", path, err)
					}
				}
				if err := os.Remove(uninstallAdminFile); err != nil && !os.IsNotExist(err) {
					return err
				}
				for _, name := range systemUsers {
					if err := exec.Command(uninstallUserdel, name).Run(); err != nil {
						fmt.Fprintf(os.Stderr, "не удалось удалить UNIX-пользователя %s: %v\n", name, err)
					}
				}
			}
			_ = exec.Command(uninstallSystemctl, "daemon-reload").Run()
			fmt.Println("Base200 removed")
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "skip the interactive confirmation")
	cmd.Flags().BoolVar(&keepData, "keep-data", false, "keep configuration, records and site files")
	cmd.Flags().BoolVar(&deleteData, "delete-data", false, "deprecated: data is deleted by default")
	return cmd
}

// uninstallManagedPaths lists everything installed outside the core data
// directories: the system web site, nginx vhosts and php-fpm pools.
func uninstallManagedPaths() []string {
	paths := []string{uninstallWebRoot, uninstallWebParent}
	paths = append(paths, uninstallNginxConfigs...)
	paths = append(paths, uninstallUnitPaths...)
	paths = append(paths, uninstallLogrotatePaths...)
	for _, pattern := range []string{uninstallNginxSiteGlob, uninstallFPMPoolGlob, uninstallLogrotateSiteGlob} {
		matches, err := filepath.Glob(pattern)
		if err == nil {
			paths = append(paths, matches...)
		}
	}

	return paths
}

// uninstallCollectData reads site roots and UNIX accounts before the core is
// stopped. Everything outside /var/www is ignored: uninstall must never delete
// arbitrary operator files.
func uninstallCollectData() (siteRoots []string, systemUsers []string) {
	client, err := apiClient()
	if err != nil {
		return nil, nil
	}
	sites, err := client.ListSites()
	if err == nil {
		for _, site := range sites {
			root := filepath.Clean(site.Root)
			if strings.HasPrefix(root, "/var/www/") && root != "/var/www" {
				siteRoots = append(siteRoots, root)
			}
		}
	}
	users, err := client.ListUsers()
	if err == nil {
		for _, user := range users {
			if name := uninstallUserLogin(user.Username, user.SystemUser); name != "" {
				systemUsers = append(systemUsers, name)
			}
		}
	}

	return siteRoots, systemUsers
}

// uninstallUserLogin resolves the UNIX account owned by a panel account.
// Since S14 the system login is the panel login itself (no prefix); older
// installations used b2u-<username>. Anything that is not a plain login is
// skipped, and so are the accounts Base200 itself runs as: a leftover admin
// account keeps the login taken, and the next install then fails with
// "UNIX user admin already exists".
func uninstallUserLogin(username, systemUser string) string {
	name := strings.TrimSpace(systemUser)
	if name == "" {
		name = "b2u-" + username
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return ""
		}
	}
	switch name {
	case "", "root", "base200", "www-data", "sftpusers":
		return ""
	}
	return name
}

func userCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "user", Short: "Manage panel users"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List users",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			users, err := c.ListUsers()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tUSERNAME\tROLE\tACTIVE\tEMAIL")
			for _, u := range users {
				fmt.Fprintf(tw, "%d\t%s\t%s\t%t\t%s\n", u.ID, u.Username, u.Role, u.IsActive, u.Email)
			}
			return tw.Flush()
		},
	})
	var (
		password  string
		fromStdin bool
		email     string
		role      string
		unixLogin string
	)
	create := &cobra.Command{
		Use:   "create <username>",
		Short: "Create a user",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			pw, err := cliPasswordValue(password, fromStdin)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, sftpPassword, err := c.CreateUserFull(args[0], email, pw, role, unixLogin)
			if err != nil {
				return err
			}
			fmt.Printf("created user %s (id %d, role %s)\n", u.Username, u.ID, u.Role)
			fmt.Printf("system user: %s (home %s)\n", u.SystemUser, "/var/www/users/"+u.SystemUser)
			if sftpPassword != "" {
				fmt.Printf("SFTP password (shown once): %s\n", sftpPassword)
			}
			return nil
		},
	}
	create.Flags().StringVar(&password, "password", "", "password (or use --password-stdin)")
	create.Flags().BoolVar(&fromStdin, "password-stdin", false, "read password from stdin")
	create.Flags().StringVar(&email, "email", "", "email address")
	create.Flags().StringVar(&role, "role", "user", "role: admin or user")
	create.Flags().StringVar(&unixLogin, "unix-login", "", "UNIX login for SFTP/SSH (defaults to the panel username)")
	cmd.AddCommand(create)

	cmd.AddCommand(&cobra.Command{
		Use:   "delete <username>",
		Short: "Delete a user",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, err := findUser(c, args[0])
			if err != nil {
				return err
			}
			if err := c.DeleteUser(u.ID); err != nil {
				return err
			}
			fmt.Printf("deleted user %s\n", u.Username)
			return nil
		},
	})

	var (
		newPassword  string
		newFromStdin bool
	)
	passwd := &cobra.Command{
		Use:   "passwd <username>",
		Short: "Change a user password (revokes their tokens)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			pw, err := cliPasswordValue(newPassword, newFromStdin)
			if err != nil {
				return err
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, err := findUser(c, args[0])
			if err != nil {
				return err
			}
			if _, err := c.UpdateUser(u.ID, map[string]any{"password": pw}); err != nil {
				return err
			}
			fmt.Printf("password updated for %s\n", u.Username)
			return nil
		},
	}
	passwd.Flags().StringVar(&newPassword, "password", "", "new password")
	passwd.Flags().BoolVar(&newFromStdin, "password-stdin", false, "read password from stdin")
	cmd.AddCommand(passwd)

	for _, state := range []struct {
		name  string
		value bool
	}{{"enable", true}, {"disable", false}} {
		state := state
		cmd.AddCommand(&cobra.Command{
			Use:   state.name + " <username>",
			Short: state.name[:1] + strings.ToUpper(state.name[1:]) + " a user",
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				u, err := findUser(c, args[0])
				if err != nil {
					return err
				}
				if _, err := c.UpdateUser(u.ID, map[string]any{"is_active": state.value}); err != nil {
					return err
				}
				fmt.Printf("%sd user %s\n", state.name, u.Username)
				return nil
			},
		})
	}
	for _, cfg := range []struct {
		use, short string
		assign     bool
	}{
		{"assign <user> <site>", "Give a user access to a site", true},
		{"unassign <user> <site>", "Revoke a user's access to a site", false},
	} {
		cfg := cfg
		cmd.AddCommand(&cobra.Command{
			Use: cfg.use, Short: cfg.short, Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				u, err := findUser(c, args[0])
				if err != nil {
					return err
				}
				site, err := findSite(c, args[1])
				if err != nil {
					return err
				}
				ids, err := c.GetUserSites(u.ID)
				if err != nil {
					return err
				}
				set := map[int64]bool{}
				for _, id := range ids {
					set[id] = true
				}
				if cfg.assign {
					set[site.ID] = true
				} else {
					delete(set, site.ID)
				}
				out := make([]int64, 0, len(set))
				for id := range set {
					out = append(out, id)
				}
				sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
				if err := c.SetUserSites(u.ID, out); err != nil {
					return err
				}
				fmt.Printf("user %s sites: %v\n", u.Username, out)
				return nil
			},
		})
	}
	return cmd
}

func findUser(c *api.Client, username string) (*store.User, error) {
	users, err := c.ListUsers()
	if err != nil {
		return nil, err
	}
	for i := range users {
		if users[i].Username == username {
			return &users[i], nil
		}
	}
	if id, err := strconv.ParseInt(username, 10, 64); err == nil {
		for i := range users {
			if users[i].ID == id {
				return &users[i], nil
			}
		}
	}
	return nil, fmt.Errorf("user %q not found", username)
}

func passwordValue(password string, fromStdin bool) (string, error) {
	if fromStdin {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(data)), nil
	}
	if password == "" {
		return "", fmt.Errorf("provide --password or --password-stdin")
	}
	return password, nil
}

// cliPasswordValue prefers stdin; passing a password in argv is supported for
// compatibility but warned about, since it leaks via /proc and shell history.
func cliPasswordValue(password string, fromStdin bool) (string, error) {
	if fromStdin {
		return passwordValue("", true)
	}
	if password != "" {
		fmt.Fprintln(os.Stderr, "WARNING: --password exposes the password in the process list; prefer --password-stdin")
	}
	return passwordValue(password, false)
}

// dbPasswordValue also accepts DB_PASSWORD, so database passwords never have
// to appear in argv at all.
func dbPasswordValue(password string, fromStdin bool) (string, error) {
	if !fromStdin && password == "" {
		password = os.Getenv("DB_PASSWORD")
	}
	return cliPasswordValue(password, fromStdin)
}

func monitorCmd() *cobra.Command {
	var once bool
	var seconds int
	cmd := &cobra.Command{
		Use:   "monitor",
		Short: "Live system metrics (Ctrl-C to exit)",
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			for {
				if !once {
					fmt.Print("\033[H\033[2J")
				}
				resp, err := c.GetMetrics(10)
				if err != nil {
					return err
				}
				printSummary(resp)
				if once {
					return nil
				}
				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(time.Duration(seconds) * time.Second):
				}
			}
		},
	}
	cmd.Flags().BoolVar(&once, "once", false, "print one snapshot and exit")
	cmd.Flags().IntVar(&seconds, "interval", 1, "refresh interval in seconds")
	return cmd
}

func printSummary(resp *api.MetricsResponse) {
	s := resp.Latest
	fmt.Printf("Base200 monitor — %s  uptime %s  load %.2f %.2f %.2f\n\n",
		s.Time.Local().Format("15:04:05"), formatUptime(s.UptimeSeconds), s.Load1, s.Load5, s.Load15)
	fmt.Printf("CPU  %6.1f%%  (%d cores, user %.1f%%, sys %.1f%%, iowait %.1f%%)\n",
		s.CPU.UsedPercent, s.CPU.Cores, s.CPU.UserPercent, s.CPU.SystemPercent, s.CPU.IowaitPercent)
	m := s.Memory
	fmt.Printf("MEM  %6.1f%%  used %s / %s  available %s  swap %s/%s\n",
		m.UsedPercent, humanBytes(m.Used), humanBytes(m.Total), humanBytes(m.Available),
		humanBytes(m.SwapUsed), humanBytes(m.SwapTotal))
	fmt.Println()
	fmt.Println("  PID  CPU%    RSS  COMMAND")
	for _, p := range s.Processes {
		fmt.Printf("%6d %5.1f %7s  %s\n", p.PID, p.CPUPercent, humanBytes(p.RSSBytes), shortName(p))
	}
	fmt.Println()
	fmt.Println("DISK        SIZE   USED  USE%  MOUNT")
	for _, d := range s.Disks {
		fmt.Printf("%6s %7s %7s %5.1f%%  %s\n", d.FSType, humanBytes(d.Total), humanBytes(d.Used), d.UsedPercent, d.Mount)
	}
	fmt.Println()
	fmt.Println("NET               RX          TX      RX/s      TX/s")
	for _, n := range s.Network {
		fmt.Printf("%-16s %10s %10s %9s %9s\n", n.Interface, humanBytes(n.RxBytes),
			humanBytes(n.TxBytes), humanBytes(uint64(n.RxRate)), humanBytes(uint64(n.TxRate)))
	}
	if !resp.HasData {
		fmt.Println("\n(no samples yet — collector is starting)")
	}
}

func shortName(p metrics.ProcessStat) string {
	if p.Command != "" {
		return p.Command
	}
	return p.Name
}

func humanBytes(v uint64) string {
	const unit = 1024
	if v < unit {
		return fmt.Sprintf("%dB", v)
	}
	div, n := uint64(unit), "K"
	for v >= div*unit && n != "G" {
		div *= unit
		switch n {
		case "K":
			n = "M"
		case "M":
			n = "G"
		}
	}
	return fmt.Sprintf("%.1f%s", float64(v)/float64(div), n)
}

func formatUptime(seconds float64) string {
	s := int(seconds)
	h := s / 3600
	m := (s % 3600) / 60
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	return fmt.Sprintf("%dm%02ds", m, s%60)
}

func topCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "top",
		Short: "Show busiest processes (one shot)",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			resp, err := c.GetMetrics(1)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "PID\tCPU%\tRSS\tMEM%\tCOMMAND")
			for _, p := range resp.Latest.Processes {
				fmt.Fprintf(tw, "%d\t%.1f\t%s\t%.2f\t%s\n", p.PID, p.CPUPercent,
					humanBytes(p.RSSBytes), p.RSSPercent, shortName(p))
			}
			return tw.Flush()
		},
	}
}

func eventsCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "events",
		Short: "Show critical system events (OOM, segfault, alerts)",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			events, err := c.ListEvents(limit)
			if err != nil {
				return err
			}
			if len(events) == 0 {
				fmt.Println("no events")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TIME\tLEVEL\tTYPE\tMESSAGE")
			for _, e := range events {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", e.Time.Local().Format("2006-01-02 15:04:05"),
					e.Level, e.Type, e.Message)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 30, "number of events")
	return cmd
}

func siteCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "site", Short: "Manage virtual hosts"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List sites",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			sites, err := c.ListSitesWithOwners()
			if err != nil {
				return err
			}
			return emit(sites, func() {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tNAME\tDOMAIN\tPRESET\tPHP\tOWNERS\tACTIVE")
				for _, s := range sites {
					fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%v\t%t\n", s.ID, s.Name, s.Domain, s.PresetKey, s.PHPVersion, s.OwnerIDs, s.IsActive)
				}
				_ = tw.Flush()
			})
		},
	})

	var domain, preset, php, indexFile, indexContent, directives string
	var aliases []string
	var phpSettings map[string]string
	var ownerID int64
	var eolConfirmed bool
	create := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a site with an nginx preset",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if domain == "" {
				return fmt.Errorf("--domain is required")
			}
			if preset == "" {
				return fmt.Errorf("--preset is required (see: base200 preset list)")
			}
			req := map[string]any{
				"name": args[0], "domain": domain, "aliases": aliases,
				"preset_key": preset, "php_version": php,
				"custom_index": indexFile, "index_content": indexContent,
				"directives": directives, "php_settings": phpSettings,
				"eol_confirmed": eolConfirmed,
			}
			// One owner only; without --owner the core picks the first admin.
			if ownerID > 0 {
				req["owner_ids"] = []int64{ownerID}
			}
			s, err := c.CreateSite(req)
			if err != nil {
				return err
			}
			fmt.Printf("created site %s (id %d, domain %s, preset %s)\n", s.Name, s.ID, s.Domain, s.PresetKey)
			for _, w := range s.Warnings {
				fmt.Println("WARNING:", w)
			}
			return nil
		},
	}
	create.Flags().StringVar(&domain, "domain", "", "primary domain")
	create.Flags().StringSliceVar(&aliases, "alias", nil, "additional domains (repeatable)")
	create.Flags().StringVar(&preset, "preset", "", "preset key")
	create.Flags().StringVar(&php, "php", "", "PHP version (default from config)")
	create.Flags().StringVar(&indexFile, "index", "index.php", "index file relative to public/")
	create.Flags().StringVar(&indexContent, "index-content", "", "index file contents (default stub)")
	create.Flags().StringVar(&directives, "directives", "", "extra nginx directives")
	create.Flags().StringToStringVar(&phpSettings, "php-setting", nil, "php_admin_value key=value (repeatable)")
	create.Flags().Int64Var(&ownerID, "owner", 0, "owner user id (one only); site directory and files belong to its system user")
	create.Flags().BoolVar(&eolConfirmed, "eol-confirmed", false, "allow an EOL PHP version")
	cmd.AddCommand(create)

	for _, cfg := range []struct {
		use, short string
		fn         func(*api.Client, int64) error
	}{
		{"apply <name|id>", "Re-render and reload the site config", func(c *api.Client, id int64) error {
			if err := c.ApplySite(id); err != nil {
				return err
			}
			fmt.Println("config applied and nginx reloaded")
			return nil
		}},
		{"delete <name|id>", "Delete a site and its files", func(c *api.Client, id int64) error {
			if err := c.DeleteSite(id); err != nil {
				return err
			}
			fmt.Println("site deleted")
			return nil
		}},
	} {
		cfg := cfg
		cmd.AddCommand(&cobra.Command{
			Use: cfg.use, Short: cfg.short, Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				s, err := findSite(c, args[0])
				if err != nil {
					return err
				}
				return cfg.fn(c, s.ID)
			},
		})
	}
	cmd.AddCommand(siteUpdateCmd(), siteUsageCmd())
	return cmd
}

func findSite(c *api.Client, ref string) (*store.Site, error) {
	list, err := c.ListSites()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Name == ref {
			return &list[i], nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for i := range list {
			if list[i].ID == id {
				return &list[i], nil
			}
		}
	}
	return nil, fmt.Errorf("site %q not found", ref)
}

func presetCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "preset", Short: "Manage nginx presets"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List presets",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListPresets()
			if err != nil {
				return err
			}
			return emit(list, func() {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tKEY\tNAME\tVERSION\tSYSTEM\tUPDATE\tUSES")
				for _, p := range list {
					system := ""
					if p.IsSystem {
						system = "yes"
					}
					update := ""
					if p.UpdateAvailable {
						update = "yes"
					}
					fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.Key, p.Name, p.Version, system, update, p.OriginKey)
				}
				_ = tw.Flush()
			})
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "restore-defaults",
		Short: "Restore system presets from the binary",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			n, err := c.RestorePresets()
			if err != nil {
				return err
			}
			fmt.Printf("restored %d system preset(s)\n", n)
			return nil
		},
	})
	del := &cobra.Command{
		Use:   "delete <key|id>",
		Short: "Delete a preset (system and in-use presets are protected)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			p, err := findPreset(c, args[0])
			if err != nil {
				return err
			}
			if err := c.DeletePreset(p.ID); err != nil {
				return err
			}
			fmt.Println("preset deleted")
			return nil
		},
	}
	cmd.AddCommand(del)
	cmd.AddCommand(&cobra.Command{
		Use:   "duplicate <key|id>",
		Short: "Clone a preset with a new key",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			p, err := findPreset(c, args[0])
			if err != nil {
				return err
			}
			dup, err := c.DuplicatePreset(p.ID)
			if err != nil {
				return err
			}
			fmt.Printf("created preset %s (id %d, origin %s)\n", dup.Key, dup.ID, dup.OriginKey)
			return nil
		},
	})
	return cmd
}

func findPreset(c *api.Client, ref string) (*store.Preset, error) {
	list, err := c.ListPresets()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].Key == ref {
			return &list[i], nil
		}
	}
	if id, err := strconv.ParseInt(ref, 10, 64); err == nil {
		for i := range list {
			if list[i].ID == id {
				return &list[i], nil
			}
		}
	}
	return nil, fmt.Errorf("preset %q not found", ref)
}

func backupCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "backup", Short: "Manage site and panel backups"}
	cmd.AddCommand(&cobra.Command{
		Use:   "policies",
		Short: "List backup policies",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListBackupPolicies()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tOWNER\tNAME\tSITES\tSCHEDULE\tCOPIES\tCOMPRESSION\tENABLED")
			for _, p := range list {
				fmt.Fprintf(tw, "%d\t%d\t%s\t%v\t%s\t%d\t%d\t%t\n",
					p.ID, p.OwnerID, p.Name, p.SiteIDs, p.Schedule, p.Retention, p.CompressionLevel, p.Enabled)
			}
			return tw.Flush()
		},
	})
	var owner, retention, compression int
	var schedule string
	var siteIDs, dbIDs []int64
	add := &cobra.Command{
		Use:   "policy-add <name>",
		Short: "Create a backup policy",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if schedule == "" {
				return fmt.Errorf("--schedule is required")
			}
			p, err := c.CreateBackupPolicy(map[string]any{
				"owner_id": owner, "name": args[0], "site_ids": siteIDs, "db_ids": dbIDs,
				"schedule": schedule, "retention": retention,
				"compression_level": compression,
			})
			if err != nil {
				return err
			}
			fmt.Printf("created backup policy #%d\n", p.ID)
			return nil
		},
	}
	add.Flags().IntVar(&owner, "owner", 1, "panel user id")
	add.Flags().Int64SliceVar(&siteIDs, "site", nil, "site ids (repeatable)")
	add.Flags().Int64SliceVar(&dbIDs, "db", nil, "database ids to dump (repeatable)")
	add.Flags().StringVar(&schedule, "schedule", "", "5-field cron schedule")
	add.Flags().IntVar(&retention, "retention", 7, "number of archives to keep")
	add.Flags().IntVar(&compression, "compression", 3, "gzip compression level (1..9)")
	cmd.AddCommand(add)
	cmd.AddCommand(&cobra.Command{
		Use:   "run <policy-id>",
		Short: "Run a backup policy now",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			job, err := c.RunBackup(id)
			if err != nil {
				return err
			}
			fmt.Printf("backup queued as job #%d\n", job.ID)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List backup archives",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListBackups()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tPOLICY\tKIND\tSTATUS\tSIZE\tCHECKSUM\tPATH")
			for _, b := range list {
				sum := b.Checksum
				if len(sum) > 8 {
					sum = sum[:8]
				}
				fmt.Fprintf(tw, "%d\t%d\t%s\t%s\t%d\t%s\t%s\n",
					b.ID, b.PolicyID, b.Kind, b.Status, b.SizeBytes, sum, b.Path)
			}
			return tw.Flush()
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "restore <backup-id>",
		Short: "Restore a backup (a pre-restore snapshot is taken)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			job, err := c.RestoreBackup(id)
			if err != nil {
				return err
			}
			fmt.Printf("restore queued as job #%d\n", job.ID)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "delete <backup-id>",
		Short: "Delete a backup archive and its record",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			if err := c.DeleteBackup(id); err != nil {
				return err
			}
			fmt.Printf("backup #%d deleted\n", id)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "panel",
		Short: "Back up Base200's own database and config",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			job, err := c.PanelBackup()
			if err != nil {
				return err
			}
			fmt.Printf("panel backup queued as job #%d\n", job.ID)
			return nil
		},
	})
	return cmd
}

func featureCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "feature", Short: "Manage site web features"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list <site>",
		Short: "Show enabled web features",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			site, err := findSite(c, args[0])
			if err != nil {
				return err
			}
			list, err := c.ListSiteFeatures(site.ID)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "FEATURE\tENABLED\tSETTINGS")
			for _, f := range list {
				settings, _ := json.Marshal(f.Settings)
				fmt.Fprintf(tw, "%s\t%t\t%s\n", f.Feature, f.Enabled, settings)
			}
			return tw.Flush()
		},
	})
	var enable, disable []string
	set := &cobra.Command{
		Use:   "set <site>",
		Short: "Enable or disable web features",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			site, err := findSite(c, args[0])
			if err != nil {
				return err
			}
			features := map[string]map[string]string{}
			for _, name := range enable {
				features[name] = map[string]string{"enabled": "1"}
			}
			for _, name := range disable {
				features[name] = map[string]string{"enabled": "0"}
			}
			if len(features) == 0 {
				return fmt.Errorf("use --enable or --disable")
			}
			list, err := c.SetSiteFeatures(site.ID, features)
			if err != nil {
				return err
			}
			fmt.Printf("applied %d feature(s) to %s\n", len(list), site.Name)
			return nil
		},
	}
	set.Flags().StringSliceVar(&enable, "enable", nil, "features to enable")
	set.Flags().StringSliceVar(&disable, "disable", nil, "features to disable")
	cmd.AddCommand(set)
	return cmd
}

func securityCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "security", Short: "Firewall and fail2ban"}
	cmd.AddCommand(&cobra.Command{
		Use:   "banned",
		Short: "Show banned IP addresses",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			out, err := c.BannedIPs()
			if err != nil {
				return err
			}
			fmt.Print(out)
			if !strings.HasSuffix(out, "\n") {
				fmt.Println()
			}
			return nil
		},
	})
	var port int
	ufw := &cobra.Command{
		Use:   "ufw <status|enable|disable|allow|deny> [port]",
		Short: "Manage ufw",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if len(args) == 2 {
				port, err = strconv.Atoi(args[1])
				if err != nil {
					return err
				}
			}
			out, err := c.UFW(args[0], port)
			if err != nil {
				return err
			}
			fmt.Print(out)
			if !strings.HasSuffix(out, "\n") {
				fmt.Println()
			}
			return nil
		},
	}
	ufw.Flags().IntVar(&port, "port", 0, "port for allow/deny")
	cmd.AddCommand(ufw)
	return cmd
}

func cronCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "cron", Short: "Manage scheduled commands"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List cron jobs",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListCron()
			if err != nil {
				return err
			}
			return emit(list, func() {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tUSER\tSCHEDULE\tCOMMAND")
				for _, j := range list {
					fmt.Fprintf(tw, "%d\t%d\t%s\t%s\n", j.ID, j.UserID, j.Schedule, j.Command)
				}
				_ = tw.Flush()
			})
		},
	})
	var userRef, schedule string
	add := &cobra.Command{
		Use:   "add <command>",
		Short: "Add a cron job for a user",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if userRef == "" || schedule == "" {
				return fmt.Errorf("--user and --schedule are required")
			}
			u, err := findUser(c, userRef)
			if err != nil {
				return err
			}
			job, err := c.CreateCronJob(map[string]any{
				"user_id": u.ID, "schedule": schedule, "command": args[0],
			})
			if err != nil {
				return err
			}
			fmt.Printf("created cron job #%d\n", job.ID)
			return nil
		},
	}
	add.Flags().StringVar(&userRef, "user", "", "panel user")
	add.Flags().StringVar(&schedule, "schedule", "", "5-field cron schedule")
	cmd.AddCommand(add)

	var editSchedule string
	var editEnabled bool
	edit := &cobra.Command{
		Use:   "edit <id> [command]",
		Short: "Edit schedule, command or enabled state of a cron job",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			patch := map[string]any{}
			if cmd.Flags().Changed("schedule") {
				patch["schedule"] = editSchedule
			}
			if cmd.Flags().Changed("enabled") {
				patch["enabled"] = editEnabled
			}
			if len(args) == 2 {
				patch["command"] = args[1]
			}
			if len(patch) == 0 {
				return fmt.Errorf("nothing to edit: pass --schedule, --enabled or a new command")
			}
			_, err = localAPIRequest(http.MethodPatch, "/api/v1/cron/"+strconv.FormatInt(id, 10), patch)
			return err
		},
	}
	edit.Flags().StringVar(&editSchedule, "schedule", "*/5 * * * *", "5-field cron schedule (only when supplied)")
	edit.Flags().BoolVar(&editEnabled, "enabled", true, "enable the job (only when supplied)")
	cmd.AddCommand(edit)

	cmd.AddCommand(&cobra.Command{
		Use:   "delete <id>",
		Short: "Delete a cron job",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			return c.DeleteCronJob(id)
		},
	})
	return cmd
}

func sslCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "ssl", Short: "Manage TLS certificates (certbot)"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List certificates and expiry warnings",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListCertificates()
			if err != nil {
				return err
			}
			if len(list) == 0 {
				fmt.Println("no certificates")
				return nil
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tSITE\tDOMAINS\tEXPIRES\tDAYS\tSTATUS")
			for _, item := range list {
				domains := item["domains"]
				fmt.Fprintf(tw, "%v\t%v\t%v\t%v\t%v\t%v\n", item["id"], item["site_id"],
					domains, item["expires_at"], item["days_left"], item["status"])
			}
			if err := tw.Flush(); err != nil {
				return err
			}
			for _, item := range list {
				if days, ok := item["days_left"].(float64); ok && days < 30 {
					fmt.Printf("WARNING: certificate %v expires in %.0f day(s)\n", item["id"], days)
				}
			}
			return nil
		},
	})
	var domains []string
	var dryRun bool
	var siteID int64
	issue := &cobra.Command{
		Use:   "issue",
		Short: "Issue a certificate via certbot HTTP-01",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			out, err := c.IssueCertificate(map[string]any{
				"site_id": siteID, "domains": domains, "dry_run": dryRun,
			})
			if err != nil {
				return err
			}
			fmt.Printf("issued (dry_run=%t): %v\n", dryRun, out["id"])
			return nil
		},
	}
	issue.Flags().Int64Var(&siteID, "site", 0, "site id (0 = panel domain)")
	issue.Flags().StringSliceVar(&domains, "domain", nil, "domains (repeatable)")
	issue.Flags().BoolVar(&dryRun, "dry-run", false, "certbot dry run")
	cmd.AddCommand(issue)
	renew := &cobra.Command{
		Use:   "renew",
		Short: "Renew certificates with certbot",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			out, err := c.RenewCertificates(dryRun)
			if err != nil {
				return err
			}
			fmt.Printf("renewal finished (dry_run=%t)\n", out["dry_run"])
			return nil
		},
	}
	renew.Flags().BoolVar(&dryRun, "dry-run", false, "certbot dry run")
	cmd.AddCommand(renew)
	cmd.AddCommand(&cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke a certificate",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			return c.RevokeCertificate(id)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "deploy-hook",
		Short: "Reload configs after certbot renewal",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			return c.SSLRenewedHook()
		},
	})
	return cmd
}

func serviceCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "service", Short: "Manage Redis, MySQL, Memcached and PostgreSQL"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List services and their state",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListServices()
			if err != nil {
				return err
			}
			return emit(list, func() {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tUNIT\tINSTALLED\tACTIVE\tPORT\tMEMORY\tBIND")
				for _, s := range list {
					fmt.Fprintf(tw, "%s\t%s\t%t\t%t\t%d\t%dMB\t%s\n",
						s.Name, s.Unit, s.Installed, s.Active, s.Port, s.MemoryMB, s.Bind)
				}
				_ = tw.Flush()
			})
		},
	})
	for _, cfg := range []struct {
		use, short string
		fn         func(*api.Client, string) error
	}{
		{"install <name>", "Install a service via Job", func(c *api.Client, n string) error {
			job, err := c.InstallService(n)
			if err != nil {
				return err
			}
			fmt.Printf("install queued as job #%d\n", job.ID)
			return nil
		}},
		{"remove <name>", "Remove a service via Job", func(c *api.Client, n string) error {
			job, err := c.RemoveService(n)
			if err != nil {
				return err
			}
			fmt.Printf("removal queued as job #%d\n", job.ID)
			return nil
		}},
	} {
		cfg := cfg
		cmd.AddCommand(&cobra.Command{
			Use: cfg.use, Short: cfg.short, Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				return cfg.fn(c, args[0])
			},
		})
	}
	for _, action := range []string{"start", "stop", "restart"} {
		action := action
		cmd.AddCommand(&cobra.Command{
			Use: action + " <name>", Short: action[:1] + strings.ToUpper(action[1:]) + " a service",
			Args: cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				return c.ServiceAction(args[0], action)
			},
		})
	}
	var port, memory int
	var bind string
	config := &cobra.Command{
		Use:   "config <name>",
		Short: "Apply base service settings",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			patch := map[string]any{}
			if port != 0 {
				patch["port"] = port
			}
			if memory != 0 {
				patch["memory_mb"] = memory
			}
			if bind != "" {
				patch["bind"] = bind
			}
			svc, err := c.UpdateServiceConfig(args[0], patch)
			if err != nil {
				return err
			}
			fmt.Printf("%s: port=%d memory=%dMB bind=%s\n", svc.Name, svc.Port, svc.MemoryMB, svc.Bind)
			return nil
		},
	}
	config.Flags().IntVar(&port, "port", 0, "listen port")
	config.Flags().IntVar(&memory, "memory", 0, "memory limit in MB")
	config.Flags().StringVar(&bind, "bind", "", "bind address (127.0.0.1, localhost, 0.0.0.0)")
	cmd.AddCommand(config)
	return cmd
}

func sftpCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "sftp", Short: "Manage legacy per-site SFTP accounts"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List SFTP accounts",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListSFTP()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tUSERNAME\tUSER_ID\tSITE_ID\tACTIVE")
			for _, a := range list {
				fmt.Fprintf(tw, "%d\t%s\t%d\t%d\t%t\n", a.ID, a.Username, a.UserID, a.SiteID, a.IsActive)
			}
			return tw.Flush()
		},
	})
	var userRef, password, publicKey string
	var sftpStdin bool
	create := &cobra.Command{
		Use:   "create <user> <site>",
		Short: "Create an SFTP account for a user and site",
		Args:  cobra.ExactArgs(2),
		RunE: func(_ *cobra.Command, args []string) error {
			pw := ""
			if password != "" || sftpStdin {
				var err error
				pw, err = cliPasswordValue(password, sftpStdin)
				if err != nil {
					return err
				}
			}
			c, err := apiClient()
			if err != nil {
				return err
			}
			u, err := findUser(c, args[0])
			if err != nil {
				return err
			}
			site, err := findSite(c, args[1])
			if err != nil {
				return err
			}
			acc, generated, err := c.CreateSFTP(map[string]any{
				"user_id": u.ID, "site_id": site.ID,
				"username": userRef, "password": pw, "public_key": publicKey,
			})
			if err != nil {
				return err
			}
			fmt.Printf("created SFTP account %s (id %d, chroot %s/sftp)\n",
				acc.Username, acc.ID, site.Root)
			if generated != "" {
				fmt.Printf("password: %s\n", generated)
			}
			return nil
		},
	}
	create.Flags().StringVar(&userRef, "username", "", "system username (default b2s-<user>)")
	create.Flags().StringVar(&password, "password", "", "password (generated if empty; prefer --password-stdin)")
	create.Flags().BoolVar(&sftpStdin, "password-stdin", false, "read password from stdin")
	create.Flags().StringVar(&publicKey, "public-key", "", "SSH public key")
	cmd.AddCommand(create)

	for _, state := range []struct {
		name  string
		value bool
	}{{name: "enable", value: true}, {name: "disable", value: false}} {
		state := state
		cmd.AddCommand(&cobra.Command{
			Use:   state.name + " <id>",
			Short: state.name[:1] + strings.ToUpper(state.name[1:]) + " an SFTP account",
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				id, err := strconv.ParseInt(args[0], 10, 64)
				if err != nil {
					return err
				}
				return c.SetSFTPActive(id, state.value)
			},
		})
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "delete <id>",
		Short: "Delete an SFTP account",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			if err := c.DeleteSFTP(id); err != nil {
				return err
			}
			fmt.Println("SFTP account deleted")
			return nil
		},
	})
	return cmd
}

func phpCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "php", Short: "Manage PHP versions and modules"}
	var refresh bool
	versions := &cobra.Command{
		Use:   "versions",
		Short: "Show the PHP lifecycle registry",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if refresh {
				n, err := c.RefreshPHPVersions()
				if err != nil {
					return err
				}
				fmt.Printf("updated %d version(s) from endoflife.date\n", n)
			}
			list, err := c.ListPHPVersions()
			if err != nil {
				return err
			}
			activeJobs := map[string]string{}
			if jobs, jobErr := c.ListJobs(100); jobErr == nil {
				for _, job := range jobs {
					if job.Type != "php.install" || (job.Status != "queued" && job.Status != "running") {
						continue
					}
					var payload struct {
						Version string `json:"version"`
					}
					if json.Unmarshal([]byte(job.Payload), &payload) == nil && payload.Version != "" {
						activeJobs[payload.Version] = fmt.Sprintf("#%d %s", job.ID, job.Status)
					}
				}
			}
			return emit(list, func() {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "VERSION	STATUS	EOL	INSTALLED	ENABLED	DEFAULT	SOURCE	JOB")
				for _, v := range list {
					fmt.Fprintf(tw, "%s	%s	%s	%t	%t	%t	%s	%s\n",
						v.Version, v.Status, v.EOLDate, v.Installed, v.Enabled, v.IsDefault, v.MetadataSource, activeJobs[v.Version])
				}
				_ = tw.Flush()
			})
		},
	}
	versions.Flags().BoolVar(&refresh, "refresh", false, "fetch lifecycle data from endoflife.date")
	cmd.AddCommand(versions)

	cmd.AddCommand(&cobra.Command{
		Use:   "install <version>",
		Short: "Install a PHP version asynchronously (ondrej/php PPA)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			job, err := c.InstallPHPVersion(args[0])
			if err != nil {
				return err
			}
			fmt.Printf("install queued as job #%d; watch with: base200 php versions (or the panel: Задания)\n", job.ID)
			return nil
		},
	})
	for _, state := range []struct {
		name  string
		value bool
	}{{name: "enable", value: true}, {name: "disable", value: false}} {
		state := state
		cmd.AddCommand(&cobra.Command{
			Use:   state.name + " <version>",
			Short: state.name[:1] + strings.ToUpper(state.name[1:]) + " a PHP version",
			Args:  cobra.ExactArgs(1),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				_, err = c.UpdatePHPVersion(args[0], map[string]any{"enabled": state.value})
				return err
			},
		})
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "default <version>",
		Short: "Make an installed PHP version the default",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			if _, err := c.UpdatePHPVersion(args[0], map[string]any{"is_default": true}); err != nil {
				return err
			}
			fmt.Printf("PHP %s is now the default\n", args[0])
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:   "modules <version>",
		Short: "List modules of a PHP version",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			list, err := c.ListPHPModules(args[0])
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "MODULE\tINSTALLED\tENABLED")
			for _, m := range list {
				fmt.Fprintf(tw, "%s\t%t\t%t\n", m.Name, m.Installed, m.Enabled)
			}
			return tw.Flush()
		},
	})

	module := &cobra.Command{Use: "module", Short: "Manage PHP modules"}
	for _, cfg := range []struct {
		use, short string
		fn         func(*api.Client, string, string) error
	}{
		{"install <version> <module>", "Install a module asynchronously", func(c *api.Client, v, m string) error {
			job, err := c.InstallPHPModule(v, m)
			if err != nil {
				return err
			}
			fmt.Printf("module install queued as job #%d\n", job.ID)
			return nil
		}},
		{"remove <version> <module>", "Remove a module asynchronously", func(c *api.Client, v, m string) error {
			job, err := c.RemovePHPModule(v, m)
			if err != nil {
				return err
			}
			fmt.Printf("module removal queued as job #%d\n", job.ID)
			return nil
		}},
		{"enable <version> <module>", "Enable a module", func(c *api.Client, v, m string) error {
			_, err := c.UpdatePHPModule(v, m, true)
			return err
		}},
		{"disable <version> <module>", "Disable a module", func(c *api.Client, v, m string) error {
			_, err := c.UpdatePHPModule(v, m, false)
			return err
		}},
	} {
		cfg := cfg
		module.AddCommand(&cobra.Command{
			Use: cfg.use, Short: cfg.short, Args: cobra.ExactArgs(2),
			RunE: func(_ *cobra.Command, args []string) error {
				c, err := apiClient()
				if err != nil {
					return err
				}
				return cfg.fn(c, args[0], args[1])
			},
		})
	}
	cmd.AddCommand(module)
	return cmd
}

func auditCmd() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:   "audit",
		Short: "Show recent audit events",
		RunE: func(_ *cobra.Command, _ []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			events, err := c.ListAudit(limit)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TIME\tACTOR\tACTION\tRESOURCE\tIP")
			for _, e := range events {
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", e.CreatedAt, e.Actor, e.Action, e.Resource, e.IP)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 50, "number of events")
	return cmd
}
