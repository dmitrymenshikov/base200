// Package mail owns the outgoing mail relay configuration, monitoring and
// DNS recommendations. Base200 runs Postfix in send-only mode: it accepts mail
// from local sites via sendmail/loopback SMTP and relays it directly or through
// an external smarthost. No inbound mail server or mailboxes are managed.
package mail

import (
	"fmt"
	"regexp"
	"strings"
)

// PostfixConfig is the complete managed Postfix configuration.
type PostfixConfig struct {
	Mode     string `json:"mode"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	TLS      string `json:"tls"`
	Mailname string `json:"mailname"`
}

var (
	reMailHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)
	reMailname = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,252}$`)
)

// NormalizePostfixConfig fills defaults and rejects values that could break
// the generated Postfix configuration or inject extra directives.
func NormalizePostfixConfig(cfg *PostfixConfig) error {
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode == "" {
		cfg.Mode = "direct"
	}
	if cfg.Mode != "direct" && cfg.Mode != "smarthost" {
		return fmt.Errorf("mode must be direct or smarthost")
	}
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.Username = strings.TrimSpace(cfg.Username)
	cfg.TLS = strings.ToLower(strings.TrimSpace(cfg.TLS))
	if cfg.TLS == "" {
		cfg.TLS = "starttls"
	}
	if cfg.TLS != "starttls" && cfg.TLS != "ssl" && cfg.TLS != "none" {
		return fmt.Errorf("tls must be starttls, ssl or none")
	}
	if cfg.Port == 0 {
		cfg.Port = 587
	}
	if cfg.Port < 1 || cfg.Port > 65535 {
		return fmt.Errorf("port must be 1..65535")
	}
	cfg.Mailname = strings.TrimSpace(cfg.Mailname)
	if cfg.Mailname == "" {
		cfg.Mailname = "base200.local"
	}
	if !reMailname.MatchString(cfg.Mailname) {
		return fmt.Errorf("invalid mailname %q", cfg.Mailname)
	}
	if cfg.Mode == "smarthost" {
		if cfg.Host == "" || !reMailHost.MatchString(cfg.Host) {
			return fmt.Errorf("invalid smarthost host %q", cfg.Host)
		}
		if len(cfg.Username) > 200 || strings.ContainsAny(cfg.Username, ":\r\n") {
			return fmt.Errorf("invalid smarthost username")
		}
		if len(cfg.Password) > 512 || strings.ContainsAny(cfg.Password, "\r\n") {
			return fmt.Errorf("invalid smarthost password")
		}
	}
	return nil
}

// HasAuth reports whether the smarthost uses SMTP authentication.
func (cfg PostfixConfig) HasAuth() bool {
	return cfg.Mode == "smarthost" && cfg.Username != ""
}

// RenderPostfixMain builds /etc/postfix/main.cf. The relay listens only on
// loopback, accepts mail only from local sites, never delivers locally, and
// uses the smarthost credentials map when authentication is configured.
func RenderPostfixMain(cfg PostfixConfig) string {
	var b strings.Builder
	b.WriteString("# Managed by Base200. Do not edit by hand.\n")
	b.WriteString("compatibility_level = 3.6\n")
	b.WriteString("queue_directory = /var/spool/postfix\n")
	b.WriteString("command_directory = /usr/sbin\n")
	b.WriteString("daemon_directory = /usr/lib/postfix/sbin\n")
	b.WriteString("data_directory = /var/lib/postfix\n")
	b.WriteString("mail_owner = postfix\n")
	b.WriteString("setgid_group = postdrop\n")
	fmt.Fprintf(&b, "myhostname = %s\n", cfg.Mailname)
	b.WriteString("myorigin = $myhostname\n")
	b.WriteString("inet_interfaces = loopback-only\n")
	b.WriteString("inet_protocols = ipv4\n")
	b.WriteString("mydestination =\n")
	b.WriteString("local_transport = error:local delivery disabled\n")
	b.WriteString("mynetworks = 127.0.0.0/8 [::1]/128\n")
	b.WriteString("smtpd_relay_restrictions = permit_mynetworks, reject\n")
	b.WriteString("smtpd_recipient_restrictions = permit_mynetworks, reject\n")
	b.WriteString("smtpd_sasl_auth_enable = no\n")
	b.WriteString("disable_vrfy_command = yes\n")
	b.WriteString("smtpd_helo_required = yes\n")
	b.WriteString("biff = no\n")
	b.WriteString("append_dot_mydomain = no\n")
	b.WriteString("readme_directory = no\n")
	b.WriteString("message_size_limit = 52428800\n")
	if cfg.Mode == "smarthost" {
		fmt.Fprintf(&b, "relayhost = [%s]:%d\n", cfg.Host, cfg.Port)
		if cfg.HasAuth() {
			b.WriteString("smtp_sasl_auth_enable = yes\n")
			b.WriteString("smtp_sasl_password_maps = hash:/etc/postfix/sasl_passwd\n")
			b.WriteString("smtp_sasl_security_options = noanonymous\n")
			b.WriteString("smtp_sasl_tls_security_options = noanonymous\n")
		}
		switch cfg.TLS {
		case "ssl":
			b.WriteString("smtp_tls_security_level = encrypt\n")
			b.WriteString("smtp_tls_wrappermode = yes\n")
		case "starttls":
			b.WriteString("smtp_tls_security_level = encrypt\n")
		default:
			b.WriteString("smtp_tls_security_level = may\n")
		}
		b.WriteString("smtp_tls_CAfile = /etc/ssl/certs/ca-certificates.crt\n")
	}
	return b.String()
}

// RenderSaslPasswd builds /etc/postfix/sasl_passwd for authenticated relays.
func RenderSaslPasswd(cfg PostfixConfig) string {
	if !cfg.HasAuth() {
		return ""
	}
	return fmt.Sprintf("[%s]:%d %s:%s\n", cfg.Host, cfg.Port, cfg.Username, cfg.Password)
}
