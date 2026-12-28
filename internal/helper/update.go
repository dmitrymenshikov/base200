package helper

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const (
	updateUnitName = "base200-update"
	// Paths below are fixed; nothing in the request selects a binary or file.
	updateLogRoot       = "/var/lib/base200-updates/updates"
	updateInstalledFile = "/var/lib/base200/installed.json"
)

var (
	updateSystemctlBinary = "/usr/bin/systemctl"
	updateBinary          = "/usr/local/bin/base200"
)

func (s *Server) updateStart() Response {
	if _, err := os.Stat(systemdRunDir); err != nil {
		return Response{OK: false, Error: "systemd is not running"}
	}
	// A previous run may have left a failed unit with the same fixed name.
	_ = exec.Command(updateSystemctlBinary, "reset-failed", updateUnitName).Run()
	if exec.Command(updateSystemctlBinary, "is-active", "--quiet", updateUnitName).Run() == nil {
		return Response{OK: false, Error: "update is already running"}
	}
	args := []string{
		"--quiet", "--collect",
		"--unit", updateUnitName,
		"--description", "Base200 update",
		"--property=Type=simple",
		updateBinary, "update",
	}
	out, err := exec.Command(systemdRunBinary, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		if strings.Contains(msg, "already exists") || strings.Contains(msg, "already running") {
			return Response{OK: false, Error: "update is already running"}
		}
		return Response{OK: false, Error: "start update: " + msg}
	}
	return Response{OK: true, Data: map[string]string{"unit": updateUnitName, "status": "started"}}
}

func (s *Server) updateStatus() Response {
	state := "inactive"
	if out, err := exec.Command(updateSystemctlBinary, "is-active", updateUnitName).CombinedOutput(); err == nil || strings.TrimSpace(string(out)) != "" {
		if text := strings.TrimSpace(string(out)); text != "" {
			state = text
		}
	}
	data := map[string]string{
		"state":   state,
		"running": "0",
	}
	if state == "active" || state == "activating" || state == "reloading" {
		data["running"] = "1"
	}
	if exists, content, err := readNoFollow(updateInstalledFile, 1<<20); err == nil && exists {
		data["installed_b64"] = base64.StdEncoding.EncodeToString(content)
	}
	if logPath := latestUpdateLog(); logPath != "" {
		if exists, tail, _, err := readTailNoFollow(logPath, 16<<10); err == nil && exists {
			data["log_path"] = logPath
			data["log_tail_b64"] = base64.StdEncoding.EncodeToString(tail)
		}
	}
	return Response{OK: true, Data: data}
}

func latestUpdateLog() string {
	entries, err := os.ReadDir(updateLogRoot)
	if err != nil {
		return ""
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	return filepath.Join(updateLogRoot, names[len(names)-1], "update.log")
}
