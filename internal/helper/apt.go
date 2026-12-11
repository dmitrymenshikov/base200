package helper

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
)

// Variables so tests can substitute stubs for the real binaries.
var (
	aptGetBinary     = "/usr/bin/apt-get"
	systemdRunBinary = "/usr/bin/systemd-run"
	systemdRunDir    = "/run/systemd/system"
)

var aptUnitSeq atomic.Uint64

// aptCombinedOutput runs apt-get for the helper's package operations.
//
// Package management must NOT run inside the helper's own sandbox. The unit is
// started with NoNewPrivileges together with ProtectKernel*/RestrictAddressFamilies,
// and under that combination systemd drops CAP_SETUID from the process. apt breaks
// twice because of it: its http method cannot switch to the _apt user (downloads
// die with "seteuid 42 failed", exit 112), and maintainer scripts that drop
// privileges fail too — mysql-server's postinst runs `setpriv --reuid=mysql` and
// aborts with "Operation not permitted", leaving the package half-configured.
//
// A transient unit gets a clean root context, exactly like a manual
// `apt-get install` from a root shell, so both paths work while the helper keeps
// its hardening.
func aptCombinedOutput(args ...string) ([]byte, error) {
	if _, err := os.Stat(systemdRunDir); err == nil {
		out, err := runAptUnit(args...)
		if err == nil {
			return out, nil
		}
		if !unitCreationFailed(out) {
			// apt itself failed; its output is the useful part.
			return out, err
		}
		// No bus (chroot or container without systemd): fall through to a direct
		// call, which still works outside a sandbox.
	}
	return aptGetCmd(args...).CombinedOutput()
}

// aptGetCmd is the direct path, used when systemd is unavailable. The download
// sandbox is pinned to root here as well: without CAP_SETUID apt cannot create
// the _apt context and refuses to download anything.
func aptGetCmd(args ...string) *exec.Cmd {
	return exec.Command(aptGetBinary, append([]string{"-o", "APT::Sandbox::User=root"}, args...)...)
}

func runAptUnit(args ...string) ([]byte, error) {
	unit := fmt.Sprintf("base200-apt-%d-%d", os.Getpid(), aptUnitSeq.Add(1))
	runArgs := []string{
		"--quiet", "--pipe", "--wait", "--collect",
		"--unit", unit,
		// oneshot plus an explicit timeout: an install may take minutes, while
		// the default start timeout would kill it.
		"--property=Type=oneshot",
		"--property=TimeoutStartSec=30min",
		"--setenv=DEBIAN_FRONTEND=noninteractive",
		aptGetBinary,
	}
	runArgs = append(runArgs, args...)
	return exec.Command(systemdRunBinary, runArgs...).CombinedOutput()
}

// unitCreationFailed separates "systemd-run could not create the unit" (fall back
// to a direct call) from "apt failed inside the unit" (report the failure).
func unitCreationFailed(out []byte) bool {
	msg := string(out)
	return strings.Contains(msg, "Failed to connect to bus") ||
		strings.Contains(msg, "Failed to start transient service unit")
}
