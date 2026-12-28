package mail

import (
	"strings"
	"testing"
)

func TestRenderPostfixMainSmarthost(t *testing.T) {
	cfg := PostfixConfig{
		Mode: "smarthost", Host: "smtp.example.com", Port: 587,
		Username: "user@example.com", Password: "secret", TLS: "starttls",
		Mailname: "panel.example.com",
	}
	if err := NormalizePostfixConfig(&cfg); err != nil {
		t.Fatal(err)
	}
	main := RenderPostfixMain(cfg)
	for _, want := range []string{
		"inet_interfaces = loopback-only",
		"relayhost = [smtp.example.com]:587",
		"smtp_sasl_auth_enable = yes",
		"smtp_tls_security_level = encrypt",
	} {
		if !strings.Contains(main, want) {
			t.Fatalf("main.cf missing %q:\n%s", want, main)
		}
	}
	if got := RenderSaslPasswd(cfg); got != "[smtp.example.com]:587 user@example.com:secret\n" {
		t.Fatalf("sasl_passwd = %q", got)
	}
	if strings.Contains(RenderPostfixMain(PostfixConfig{Mode: "direct", Mailname: "panel.example.com"}), "relayhost") {
		t.Fatal("direct mode must not have relayhost")
	}
}

func TestNormalizePostfixConfigRejectsNewlines(t *testing.T) {
	cfg := PostfixConfig{Mode: "smarthost", Host: "smtp.example.com", Port: 587, Username: "u\nx", Mailname: "panel.example.com"}
	if err := NormalizePostfixConfig(&cfg); err == nil {
		t.Fatal("expected invalid username error")
	}
}
