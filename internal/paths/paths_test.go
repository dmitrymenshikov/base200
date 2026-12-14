package paths

import (
	"os"
	"strings"
	"testing"
)

// install.sh cannot import a Go constant, so the webroot is written there as a
// shell variable. The two copies must not drift: a webroot under
// /var/lib/base200 is unreachable for the nginx worker and every challenge is
// answered with 403.
func TestInstallScriptUsesSameAcmeWebroot(t *testing.T) {
	data, err := os.ReadFile("../../install.sh")
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	shell := string(data)
	want := `ACME_WEBROOT="` + AcmeWebroot + `"`
	if !strings.Contains(shell, want) {
		t.Fatalf("install.sh must define %s", want)
	}
	for _, line := range strings.Split(shell, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "ACME_WEBROOT=") && strings.TrimSpace(line) != want {
			t.Fatalf("install.sh defines a different webroot: %s", strings.TrimSpace(line))
		}
	}
}
