package helper

import "os/exec"

// aptGetBinary is a variable so tests can substitute a stub for apt-get.
var aptGetBinary = "/usr/bin/apt-get"

// aptGetCmd builds an apt-get command for the helper's package operations.
//
// The download sandbox is pinned to root on purpose. The helper unit runs with
// NoNewPrivileges=true together with ProtectKernelTunables/Modules/ControlGroups
// and RestrictAddressFamilies; under that combination systemd starts the process
// without CAP_SETUID, so apt cannot switch its http method to the _apt user and
// dies with "seteuid 42 failed" (exit 112) before installing anything — which is
// how a clean install ended up with no MySQL at all.
//
// The helper is root either way and package integrity still comes from the
// signed repository metadata, so apt's inner sandbox buys nothing here: it is
// the caller's sandbox that must not strip the CAP_SETUID apt needs to drop
// privileges with.
func aptGetCmd(args ...string) *exec.Cmd {
	return exec.Command(aptGetBinary, append([]string{"-o", "APT::Sandbox::User=root"}, args...)...)
}
