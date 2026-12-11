package helper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The helper runs inside a systemd sandbox that strips CAP_SETUID, so apt must
// not try to drop to the _apt user while downloading (see apt.go). A regression
// here costs a whole install: mysql-server silently stays uninstalled.
func TestAptGetPinsDownloadSandbox(t *testing.T) {
	dir := t.TempDir()
	record := filepath.Join(dir, "args")
	stub := filepath.Join(dir, "apt-get")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + "\n"
	if err := os.WriteFile(stub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	old := aptGetBinary
	aptGetBinary = stub
	defer func() { aptGetBinary = old }()

	if err := runApt("install", "-y", "mysql-server"); err != nil {
		t.Fatalf("runApt: %v", err)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(raw))
	if len(got) < 2 || got[0] != "-o" || got[1] != "APT::Sandbox::User=root" {
		t.Fatalf("apt must pin the download sandbox, got args %v", got)
	}
	want := []string{"install", "-y", "mysql-server"}
	if strings.Join(got[2:], " ") != strings.Join(want, " ") {
		t.Fatalf("apt arguments changed: got %v, want %v appended", got[2:], want)
	}
}
