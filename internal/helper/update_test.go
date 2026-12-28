package helper

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func setupUpdateStubs(t *testing.T, isActiveExit int) (dir string, systemdRunRecord string, systemctlRecord string, restore func()) {
	t.Helper()
	dir = t.TempDir()
	systemdRunRecord = filepath.Join(dir, "systemd-run.args")
	systemctlRecord = filepath.Join(dir, "systemctl.args")
	runStub := filepath.Join(dir, "systemd-run")
	writeStub(t, runStub, systemdRunRecord, 0)
	systemctlStub := filepath.Join(dir, "systemctl")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >> " + systemctlRecord + "\n" +
		"if [ \"$1\" = \"is-active\" ]; then exit " + strconv.Itoa(isActiveExit) + "; fi\nexit 0\n"
	if err := os.WriteFile(systemctlStub, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	oldRun, oldRunDir := systemdRunBinary, systemdRunDir
	oldSystemctl, oldBinary := updateSystemctlBinary, updateBinary
	systemdRunBinary = runStub
	systemdRunDir = dir
	updateSystemctlBinary = systemctlStub
	updateBinary = filepath.Join(dir, "base200")
	restore = func() {
		systemdRunBinary, systemdRunDir = oldRun, oldRunDir
		updateSystemctlBinary, updateBinary = oldSystemctl, oldBinary
	}
	return dir, systemdRunRecord, systemctlRecord, restore
}

func TestUpdateStartRunsFixedDetachedCommand(t *testing.T) {
	_, runRecord, systemctlRecord, restore := setupUpdateStubs(t, 3)
	defer restore()

	srv := &Server{}
	resp := srv.updateStart()
	if !resp.OK {
		t.Fatalf("updateStart failed: %+v", resp)
	}
	runArgs := readLines(t, runRecord)
	joined := strings.Join(runArgs, " ")
	if !strings.Contains(joined, "--unit base200-update") {
		t.Fatalf("missing fixed unit name: %q", joined)
	}
	if !strings.Contains(joined, updateBinary+" update") {
		t.Fatalf("missing fixed command: %q", joined)
	}
	if !strings.Contains(joined, "--collect") {
		t.Fatalf("transient unit must clean up: %q", joined)
	}
	systemctlArgs := readLines(t, systemctlRecord)
	if !strings.Contains(strings.Join(systemctlArgs, " "), "reset-failed base200-update") {
		t.Fatalf("systemctl calls = %v", systemctlArgs)
	}
}

func TestUpdateStartRejectsConcurrentRun(t *testing.T) {
	_, runRecord, _, restore := setupUpdateStubs(t, 0)
	defer restore()

	srv := &Server{}
	resp := srv.updateStart()
	if resp.OK || !strings.Contains(resp.Error, "already running") {
		t.Fatalf("expected already running error, got %+v", resp)
	}
	if data, err := os.ReadFile(runRecord); err == nil && strings.TrimSpace(string(data)) != "" {
		t.Fatalf("systemd-run must not be called while active: %s", data)
	}
}

func TestUpdateStartRequiresSystemd(t *testing.T) {
	_, _, _, restore := setupUpdateStubs(t, 3)
	defer restore()
	systemdRunDir = filepath.Join(t.TempDir(), "no-systemd")

	resp := (&Server{}).updateStart()
	if resp.OK || !strings.Contains(resp.Error, "systemd") {
		t.Fatalf("expected systemd error, got %+v", resp)
	}
}
