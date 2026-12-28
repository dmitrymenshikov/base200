package helper

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Package management must leave the helper's sandbox: the unit strips CAP_SETUID,
// which breaks both apt downloads and maintainer scripts that drop privileges.
// Regression here costs a whole install — MySQL stayed half-configured in the
// field because its postinst could not switch to the mysql user.
func TestAptRunsInTransientUnit(t *testing.T) {
	dir := t.TempDir()
	aptStub := filepath.Join(dir, "apt-get")
	writeStub(t, aptStub, filepath.Join(dir, "apt.args"), 0)
	runStub := filepath.Join(dir, "systemd-run")
	writeStub(t, runStub, filepath.Join(dir, "run.args"), 0)
	defer swapAptBinaries(t, aptStub, runStub, dir)()

	if _, err := aptCombinedOutput("install", "-y", "mysql-server"); err != nil {
		t.Fatalf("aptCombinedOutput: %v", err)
	}
	runArgs := readLines(t, filepath.Join(dir, "run.args"))
	if len(runArgs) == 0 {
		t.Fatal("systemd-run was not used: apt would run inside the helper sandbox")
	}
	if !contains(runArgs, "--setenv=DEBIAN_FRONTEND=noninteractive") {
		t.Fatalf("transient unit must run non-interactively, got %v", runArgs)
	}
	if !contains(runArgs, aptStub) {
		t.Fatalf("transient unit must exec apt-get itself, got %v", runArgs)
	}
	if got, want := strings.Join(runArgs[len(runArgs)-3:], " "), "install -y mysql-server"; got != want {
		t.Fatalf("apt arguments changed: got %q, want %q", got, want)
	}
	if readLines(t, filepath.Join(dir, "apt.args")) != nil {
		t.Fatal("apt must not run inside the helper when systemd is available")
	}
}

// Without a systemd bus the helper must still work: it falls back to a direct
// call and pins apt's download sandbox there.
func TestAptFallsBackWithoutSystemd(t *testing.T) {
	dir := t.TempDir()
	aptStub := filepath.Join(dir, "apt-get")
	writeStub(t, aptStub, filepath.Join(dir, "apt.args"), 0)
	runStub := filepath.Join(dir, "systemd-run")
	writeStub(t, runStub, filepath.Join(dir, "run.args"), 1)
	defer swapAptBinaries(t, aptStub, runStub, filepath.Join(dir, "no-systemd"))()

	if _, err := aptCombinedOutput("update"); err != nil {
		t.Fatalf("aptCombinedOutput: %v", err)
	}
	got := readLines(t, filepath.Join(dir, "apt.args"))
	if len(got) < 2 || got[0] != "-o" || got[1] != "APT::Sandbox::User=root" {
		t.Fatalf("direct apt call must pin the download sandbox, got %v", got)
	}
}

func swapAptBinaries(t *testing.T, apt, run, systemdDir string) func() {
	t.Helper()
	oldApt, oldRun, oldDir := aptGetBinary, systemdRunBinary, systemdRunDir
	aptGetBinary, systemdRunBinary, systemdRunDir = apt, run, systemdDir
	return func() {
		aptGetBinary, systemdRunBinary, systemdRunDir = oldApt, oldRun, oldDir
	}
}

func writeStub(t *testing.T, path, record string, exitCode int) {
	t.Helper()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + record + "\nexit " +
		strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	return strings.Fields(string(raw))
}

func contains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
