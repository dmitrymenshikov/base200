package helper

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	workerDir       = "/usr/lib/base200/workers"
	systemdUnitDir  = "/etc/systemd/system"
	rabbitmqctlBin  = "/usr/sbin/rabbitmqctl"
	reRabbitMQUser  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// WorkerSpec describes one generated systemd worker unit.
type WorkerSpec struct {
	Unit        string
	Username    string
	Workdir     string
	Command     string
	Description string
}

func workerScriptPath(unit string) string {
	name := strings.TrimSuffix(unit, ".service")
	return filepath.Join(workerDir, name+".sh")
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// workerApply writes a root-owned launcher script and a systemd unit that runs
// it as the site's UNIX user, then enables and starts the unit.
func (s *Server) workerApply(params map[string]string) error {
	spec := WorkerSpec{
		Unit:        params["unit"],
		Username:    params["username"],
		Workdir:     params["workdir"],
		Command:     strings.TrimSpace(params["command"]),
		Description: strings.TrimSpace(params["description"]),
	}
	if !reWorkerUnit.MatchString(spec.Unit) {
		return fmt.Errorf("invalid worker unit %q", spec.Unit)
	}
	if err := ValidateSFTPUsername(spec.Username); err != nil {
		return err
	}
	u, err := user.Lookup(spec.Username)
	if err != nil {
		return fmt.Errorf("worker user %q not found", spec.Username)
	}
	if u.Uid == "0" {
		return fmt.Errorf("worker must not run as root")
	}
	if spec.Command == "" || len(spec.Command) > 2000 || strings.ContainsAny(spec.Command, "\x00\r\n") {
		return fmt.Errorf("invalid worker command")
	}
	if spec.Description == "" {
		spec.Description = spec.Unit
	}
	if len(spec.Description) > 120 || strings.ContainsAny(spec.Description, "\x00\r\n") {
		return fmt.Errorf("invalid worker description")
	}
	workdir := filepath.Clean(spec.Workdir)
	if workdir == "/var/www" || !strings.HasPrefix(workdir, "/var/www/") {
		return fmt.Errorf("invalid worker working directory")
	}
	if err := ValidatePath(workdir); err != nil {
		return err
	}
	if st, err := os.Stat(workdir); err != nil || !st.IsDir() {
		return fmt.Errorf("worker working directory does not exist")
	}
	if err := os.MkdirAll(workerDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(systemdUnitDir, 0o755); err != nil {
		return err
	}
	scriptPath := workerScriptPath(spec.Unit)
	script := "#!/bin/sh\ncd " + shellSingleQuote(workdir) + " || exit 1\nexec " + spec.Command + "\n"
	if err := atomicWrite(scriptPath, []byte(script), 0o755, 0, 0); err != nil {
		return err
	}
	unit := fmt.Sprintf(`[Unit]
Description=Base200 worker: %s
After=network.target

[Service]
Type=simple
User=%s
WorkingDirectory=%s
ExecStart=/bin/sh %s
Restart=always
RestartSec=3
KillMode=mixed
TimeoutStopSec=15
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
`, spec.Description, spec.Username, workdir, scriptPath)
	unitPath := filepath.Join(systemdUnitDir, spec.Unit)
	if err := atomicWrite(unitPath, []byte(unit), 0o644, 0, 0); err != nil {
		return err
	}
	if out, err := exec.Command("/usr/bin/systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemd daemon-reload: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("/usr/bin/systemctl", "enable", spec.Unit).CombinedOutput(); err != nil {
		return fmt.Errorf("enable worker: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("/usr/bin/systemctl", "restart", spec.Unit).CombinedOutput(); err != nil {
		return fmt.Errorf("start worker: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Server) workerDelete(unit string) error {
	if !reWorkerUnit.MatchString(unit) {
		return fmt.Errorf("invalid worker unit %q", unit)
	}
	_, _ = exec.Command("/usr/bin/systemctl", "stop", unit).CombinedOutput()
	_, _ = exec.Command("/usr/bin/systemctl", "disable", unit).CombinedOutput()
	_ = os.Remove(filepath.Join(systemdUnitDir, unit))
	_ = os.Remove(workerScriptPath(unit))
	if out, err := exec.Command("/usr/bin/systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemd daemon-reload: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// rabbitMQUser creates or updates the shared RabbitMQ account used by sites.
func (s *Server) rabbitMQUser(username, password string) error {
	if !reRabbitMQUser.MatchString(username) {
		return fmt.Errorf("invalid RabbitMQ username")
	}
	if len(password) < 8 || len(password) > 128 || strings.ContainsAny(password, "\x00\r\n") {
		return fmt.Errorf("RabbitMQ password must be 8..128 characters without line breaks")
	}
	if _, err := os.Stat(rabbitmqctlBin); err != nil {
		return fmt.Errorf("rabbitmqctl is not installed")
	}
	run := func(args ...string) (string, error) {
		cmd := exec.Command(rabbitmqctlBin, args...)
		cmd.Env = append(os.Environ(), "HOME=/var/lib/rabbitmq")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if _, err := run("add_user", username, password); err != nil {
		if _, changeErr := run("change_password", username, password); changeErr != nil {
			return fmt.Errorf("rabbitmq user update failed: %s", strings.TrimSpace(err.Error()))
		}
	}
	if out, err := run("set_permissions", "-p", "/", username, ".*", ".*", ".*"); err != nil {
		return fmt.Errorf("rabbitmq set_permissions: %v: %s", err, out)
	}
	return nil
}
