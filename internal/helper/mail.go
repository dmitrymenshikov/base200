package helper

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/mail"
)

const (
	postfixMainCF     = "/etc/postfix/main.cf"
	postfixSaslFile   = "/etc/postfix/sasl_passwd"
	postfixBinary     = "/usr/sbin/postfix"
	postmapBinary     = "/usr/sbin/postmap"
	postqueueBinary   = "/usr/sbin/postqueue"
	sendmailBinary    = "/usr/sbin/sendmail"
	debconfSelections = "/usr/bin/debconf-set-selections"
	mailLogPath       = "/var/log/mail.log"
)

// mailInstall installs Postfix non-interactively and writes a minimal
// send-only configuration. It never opens an inbound SMTP port.
func (s *Server) mailInstall(mailname string) (string, error) {
	cfg := mail.PostfixConfig{Mode: "direct", Mailname: mailname}
	if err := mail.NormalizePostfixConfig(&cfg); err != nil {
		return "", err
	}
	if _, err := os.Stat(postfixBinary); err != nil {
		preseed := fmt.Sprintf("postfix postfix/main_mailer_type select No configuration\npostfix postfix/mailname string %s\n", cfg.Mailname)
		cmd := exec.Command(debconfSelections)
		cmd.Stdin = strings.NewReader(preseed)
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("debconf-set-selections: %v: %s", err, strings.TrimSpace(string(out)))
		}
		out, err := aptCombinedOutput("install", "-y", "-o", "DPkg::Lock::Timeout=180", "postfix")
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if len(msg) > 2000 {
				msg = msg[len(msg)-2000:]
			}
			return "", fmt.Errorf("apt-get install postfix: %w: %s", err, msg)
		}
	}
	if err := writePostfixConfig(cfg); err != nil {
		return "", err
	}
	if out, err := exec.Command("/usr/bin/systemctl", "enable", "postfix").CombinedOutput(); err != nil {
		return "", fmt.Errorf("enable postfix: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("/usr/bin/systemctl", "restart", "postfix").CombinedOutput(); err != nil {
		return "", fmt.Errorf("start postfix: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return "Postfix send-only установлен", nil
}

func writePostfixConfig(cfg mail.PostfixConfig) error {
	if err := os.MkdirAll("/etc/postfix", 0o755); err != nil {
		return err
	}
	if err := atomicWrite(postfixMainCF, []byte(mail.RenderPostfixMain(cfg)), 0o644, 0, 0); err != nil {
		return err
	}
	sasl := mail.RenderSaslPasswd(cfg)
	if sasl == "" {
		_ = os.Remove(postfixSaslFile)
		_ = os.Remove(postfixSaslFile + ".db")
		return nil
	}
	if err := atomicWrite(postfixSaslFile, []byte(sasl), 0o600, 0, 0); err != nil {
		return err
	}
	if out, err := exec.Command(postmapBinary, postfixSaslFile).CombinedOutput(); err != nil {
		return fmt.Errorf("postmap: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// existingSaslPassword returns the password from an existing sasl_passwd when
// the caller edited host/port/user but left the password field empty.
func existingSaslPassword(cfg mail.PostfixConfig) string {
	raw, err := os.ReadFile(postfixSaslFile)
	if err != nil {
		return ""
	}
	wantKey := fmt.Sprintf("[%s]:%d", cfg.Host, cfg.Port)
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) != 2 || fields[0] != wantKey {
			continue
		}
		userPass := strings.SplitN(fields[1], ":", 2)
		if len(userPass) == 2 && userPass[0] == cfg.Username {
			return userPass[1]
		}
	}
	return ""
}

func (s *Server) mailApply(params map[string]string) error {
	port, err := strconv.Atoi(params["port"])
	if err != nil {
		return fmt.Errorf("invalid port")
	}
	cfg := mail.PostfixConfig{
		Mode:     params["mode"],
		Host:     params["host"],
		Port:     port,
		Username: params["username"],
		Password: params["password"],
		TLS:      params["tls"],
		Mailname: params["mailname"],
	}
	if err := mail.NormalizePostfixConfig(&cfg); err != nil {
		return err
	}
	if _, err := os.Stat(postfixBinary); err != nil {
		return fmt.Errorf("postfix is not installed")
	}
	if cfg.HasAuth() && cfg.Password == "" {
		cfg.Password = existingSaslPassword(cfg)
		if cfg.Password == "" {
			return fmt.Errorf("SMTP password is required")
		}
	}
	if err := writePostfixConfig(cfg); err != nil {
		return err
	}
	if out, err := exec.Command(postfixBinary, "check").CombinedOutput(); err != nil {
		return fmt.Errorf("postfix check: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("/usr/bin/systemctl", "enable", "postfix").CombinedOutput(); err != nil {
		return fmt.Errorf("enable postfix: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("/usr/bin/systemctl", "restart", "postfix").CombinedOutput(); err != nil {
		return fmt.Errorf("restart postfix: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *Server) mailStatus() map[string]string {
	installed := "0"
	if st, err := os.Stat(postfixBinary); err == nil && !st.IsDir() {
		installed = "1"
	}
	sendmail := "0"
	if st, err := os.Stat(sendmailBinary); err == nil && !st.IsDir() {
		sendmail = "1"
	}
	active := "inactive"
	out, _ := exec.Command("/usr/bin/systemctl", "is-active", "postfix").CombinedOutput()
	if status := strings.TrimSpace(string(out)); status != "" {
		active = status
	}
	hasPassword := "0"
	if st, err := os.Stat(postfixSaslFile); err == nil && st.Size() > 0 {
		hasPassword = "1"
	}
	return map[string]string{
		"installed":    installed,
		"sendmail":     sendmail,
		"active":       active,
		"has_password": hasPassword,
	}
}

func (s *Server) mailQueue() (string, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, postqueueBinary, "-p").CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("postqueue: %v: %s", err, strings.TrimSpace(string(out)))
	}
	text := strings.TrimSpace(string(out))
	if len(text) > 4000 {
		text = text[len(text)-4000:]
	}
	count := 0
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || len(fields[0]) < 5 {
			continue
		}
		if strings.Trim(fields[0], "0123456789ABCDEF*!") == "" {
			count++
		}
	}
	return text, strconv.Itoa(count), nil
}

// mailConnections returns active outbound SMTP connections grouped by socket
// owner UID. It reads /proc/net/tcp{,6} only; no external command is run.
func (s *Server) mailConnections() (string, error) {
	ports := map[int]bool{25: true, 465: true, 587: true, 2525: true}
	conns := []mail.SMTPConnection{}
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		for _, line := range lines[1:] {
			fields := strings.Fields(line)
			if len(fields) < 10 {
				continue
			}
			state := fields[3]
			if state != "01" && state != "02" {
				continue
			}
			rem := fields[2]
			colon := strings.LastIndexByte(rem, ':')
			if colon < 0 {
				continue
			}
			port64, err := strconv.ParseInt(rem[colon+1:], 16, 32)
			if err != nil || !ports[int(port64)] {
				continue
			}
			uid, err := strconv.Atoi(fields[7])
			if err != nil {
				continue
			}
			conns = append(conns, mail.SMTPConnection{
				UID: uid, Local: fields[1], Remote: rem, State: state,
			})
		}
	}
	data, err := json.Marshal(conns)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// mailLogs returns the tail of the Postfix log. Kept for the API's optional
// explicit log endpoint; the UI mostly uses ReadFileTail directly.
func (s *Server) mailLogs(lines int) (string, error) {
	if lines < 1 || lines > 500 {
		lines = 200
	}
	exists, data, _, err := readTailNoFollow(mailLogPath, 1<<20)
	if err != nil || !exists {
		return "", err
	}
	parts := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n"), nil
}
