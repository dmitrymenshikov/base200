package helper

import (
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"

	"github.com/dmitrymenshikov/base200/internal/paths"
)

// Server is the root-privileged helper.
type Server struct {
	socketPath string
	uid        uint32
	gid        int
	log        *slog.Logger
}

// NewServer creates a helper server bound to socketPath and accepting only uid.
func NewServer(socketPath string, uid uint32, gid int, log *slog.Logger) *Server {
	return &Server{socketPath: socketPath, uid: uid, gid: gid, log: log}
}

// Serve listens on the Unix socket and handles calls until the process exits.
func (s *Server) Serve() error {
	if err := os.MkdirAll(filepath.Dir(s.socketPath), 0o750); err != nil {
		return err
	}
	_ = os.Remove(s.socketPath)
	ln, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return err
	}
	defer ln.Close()
	if err := os.Chmod(s.socketPath, 0o660); err != nil {
		return err
	}
	if err := os.Chown(s.socketPath, 0, s.gid); err != nil {
		return err
	}
	s.log.Info("helper listening", "socket", s.socketPath, "allowed_uid", s.uid)
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		go s.handle(conn)
	}
}

func (s *Server) handle(conn net.Conn) {
	defer conn.Close()
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return
	}
	cred, err := peerCred(uc)
	if err != nil || cred.Uid != s.uid {
		s.log.Warn("rejected helper call", "error", "peer credential check failed", "uid", credentialUID(cred))
		writeResponse(conn, Response{OK: false, Error: "permission denied"})
		return
	}
	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return
	}
	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		writeResponse(conn, Response{OK: false, Error: "invalid request"})
		return
	}
	resp := s.execute(req)
	s.log.Info("helper call", "op", req.Op, "uid", cred.Uid, "ok", resp.OK)
	writeResponse(conn, resp)
}

func peerCred(uc *net.UnixConn) (*unix.Ucred, error) {
	raw, err := uc.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *unix.Ucred
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		cred, sockErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	})
	if err != nil {
		return nil, err
	}
	if sockErr != nil {
		return nil, sockErr
	}
	return cred, nil
}

func credentialUID(cred *unix.Ucred) string {
	if cred == nil {
		return "unknown"
	}
	return fmt.Sprintf("%d", cred.Uid)
}

func writeResponse(w io.Writer, resp Response) {
	data, _ := json.Marshal(resp)
	_, _ = w.Write(append(data, '\n'))
}

// rejectSymlink refuses to operate through a symbolic link. os.Chown/os.Chmod
// follow the final link, so privileged operations must check it with Lstat
// first (filepath.Walk itself does not follow links, but its callback must
// skip them explicitly).
func rejectSymlink(path string) error {
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("symlink is not allowed: %s", path)
	}
	return nil
}

// atomicWrite replaces path with a temp file in the same directory. The
// rename never follows a symlink at the destination, and rejectSymlink keeps
// an existing link from being silently replaced by a privileged write.
func atomicWrite(path string, content []byte, mode os.FileMode, uid, gid int) error {
	if err := rejectSymlink(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".base200-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if uid >= 0 || gid >= 0 {
		if err := os.Chown(name, uid, gid); err != nil {
			return err
		}
	}
	return os.Rename(name, path)
}

// readNoFollow reads a managed file with O_NOFOLLOW after an Lstat check, so
// an attacker who swaps the entry between validation and open cannot make the
// root helper read an arbitrary file.
func readNoFollow(path string, limit int) (bool, []byte, error) {
	f, err := openNoFollow(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil, nil
		}
		return false, nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return false, nil, err
	}
	if len(data) > limit {
		return false, nil, fmt.Errorf("file too large")
	}
	return true, data, nil
}

// openNoFollow opens a regular file without following a symlink in the final
// path component. Callers validate the path first.
func openNoFollow(path string) (*os.File, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("symlink is not allowed: %s", path)
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// readTailNoFollow returns at most limit bytes from the end of the file and
// reports whether the beginning was cut off. A log that grew to gigabytes
// must never be read into memory as a whole: the panel only shows the tail.
func readTailNoFollow(path string, limit int) (bool, []byte, bool, error) {
	f, err := openNoFollow(path)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil, false, nil
		}
		return false, nil, false, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false, nil, false, err
	}
	offset := st.Size() - int64(limit)
	if offset < 0 {
		offset = 0
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return false, nil, false, err
		}
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return false, nil, false, err
	}

	return true, data, offset > 0, nil
}

func wwwDataGID() int {
	u, err := user.Lookup("www-data")
	if err != nil {
		return -1
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return -1
	}
	return gid
}

// writeHtpasswd keeps nginx-readable auth files root:www-data 0640 instead of
// leaving them world-readable.
func writeHtpasswd(path string, content []byte) error {
	return atomicWrite(path, content, 0o640, 0, wwwDataGID())
}

const (
	coreDBPath    = "/var/lib/base200/base200.db"
	panelDBPath   = "/var/lib/base200/panel.db"
	masterKeyPath = "/var/lib/base200/master.key"
)

// sqliteVacuumInto produces a transactionally consistent copy of a live
// SQLite database while the daemon keeps using it. Copying the .db file
// directly could capture a torn write or miss WAL frames.
func sqliteVacuumInto(src, dest string) error {
	db, err := sql.Open("sqlite", "file:"+src+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		return err
	}
	quoted := "'" + strings.ReplaceAll(dest, "'", "''") + "'"
	_, err = db.Exec("VACUUM INTO " + quoted)
	return err
}

// snapshotCoreDB writes base200.db into a private staging directory using the
// correct archive-relative path, so tar can append it to the panel archive.
func snapshotCoreDB(stageDir string) error {
	dest := filepath.Join(stageDir, "var", "lib", "base200", "base200.db")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	return sqliteVacuumInto(coreDBPath, dest)
}

// panelArchiveFiles are the archive-relative paths of a panel backup. The
// live core database is appended separately from a consistent VACUUM snapshot.
var panelArchiveFiles = []struct {
	path  string
	isDir bool
}{
	{"etc/base200", true},
	{"var/lib/base200/tls", true},
	{panelDBPath, false},
	{masterKeyPath, false},
}

// snapshotPanelDB snapshots the panel's session/2FA database the same way as
// the core database. It reports false when the file is not installed.
func snapshotPanelDB(stageDir string) (bool, error) {
	if _, err := os.Stat(panelDBPath); err != nil {
		return false, nil
	}
	dest := filepath.Join(stageDir, "var", "lib", "base200", "panel.db")
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return false, err
	}
	if err := sqliteVacuumInto(panelDBPath, dest); err != nil {
		return false, err
	}
	return true, nil
}

// panelArchiveArgs builds the tar file list for a panel backup. When the
// panel database was staged via VACUUM INTO, the live file is skipped.
func panelArchiveArgs(tarPath string, stagedPanel bool) []string {
	args := []string{"-C", "/", "-cf", tarPath}
	for _, entry := range panelArchiveFiles {
		if stagedPanel && entry.path == panelDBPath {
			continue
		}
		st, err := os.Stat("/" + entry.path)
		if err != nil || st.IsDir() != entry.isDir {
			continue
		}
		args = append(args, entry.path)
	}
	return args
}

// gzipFile writes a standard gzip stream; the result opens with any tar/gzip
// tool. The caller removes src afterwards.
func gzipFile(src, dst string, level int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	zw, err := gzip.NewWriterLevel(out, level)
	if err != nil {
		return err
	}
	if _, err := io.Copy(zw, in); err != nil {
		_ = zw.Close()
		return err
	}
	return zw.Close()
}

// gunzipFile extracts a gzip stream into dst.
func gunzipFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	zr, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	defer zr.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, zr)
	return err
}

// rebootUnits builds the ordered, deduplicated list of units that must be
// enabled before a graceful reboot. The core list is hard-coded; extras come
// from the caller and are validated against the same systemctl allowlist.
func rebootUnits(extra string) ([]string, error) {
	units := []string{"base200helper", "base200d", "nginx", "ssh", "fail2ban", "cron"}
	seen := make(map[string]bool, len(units))
	for _, unit := range units {
		seen[unit] = true
	}
	for _, raw := range strings.Split(extra, ",") {
		unit := strings.TrimSpace(raw)
		if unit == "" || seen[unit] {
			continue
		}
		if err := ValidateUnit(unit); err != nil {
			return nil, err
		}
		seen[unit] = true
		units = append(units, unit)
	}
	return units, nil
}

// enableBootUnits enables any allowlisted unit that is not already enabled at
// boot. Static/generated units need no enablement, masked units are reported
// as warnings because enabling them would fail.
func enableBootUnits(units []string) ([]string, []string) {
	var enabled, warnings []string
	for _, unit := range units {
		// is-enabled exits non-zero for disabled units: the exit status is the
		// answer, so it is deliberately ignored here.
		out, _ := exec.Command("/usr/bin/systemctl", "is-enabled", unit).CombinedOutput()
		state := strings.TrimSpace(string(out))
		switch state {
		case "enabled", "enabled-runtime", "static", "generated", "indirect", "alias", "transient":
			continue
		case "masked":
			warnings = append(warnings, unit+": masked")
			continue
		}
		out, err := exec.Command("/usr/bin/systemctl", "enable", unit).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = err.Error()
			}
			warnings = append(warnings, unit+": "+strings.ReplaceAll(msg, ",", ";"))
			continue
		}
		enabled = append(enabled, unit)
	}
	return enabled, warnings
}

func (s *Server) execute(req Request) Response {
	switch req.Op {
	case OpPing:
		return Response{OK: true, Data: map[string]string{"pong": "1"}}
	case OpSystemctlStatus:
		unit := req.Params["unit"]
		if err := ValidateUnit(unit); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/bin/systemctl", "is-active", unit).CombinedOutput()
		status := strings.TrimSpace(string(out))
		if err != nil && status == "" {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"unit": unit, "status": status}}
	case OpUnitEnabled:
		unit := req.Params["unit"]
		if err := ValidateUnit(unit); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/bin/systemctl", "is-enabled", unit).CombinedOutput()
		status := strings.TrimSpace(string(out))
		if err != nil && status == "" {
			return Response{OK: false, Error: err.Error()}
		}
		// is-enabled exits non-zero for disabled units: that is a valid state.
		return Response{OK: true, Data: map[string]string{"unit": unit, "status": status}}
	case OpSystemReboot:
		units, err := rebootUnits(req.Params["units"])
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		enabled, warnings := enableBootUnits(units)
		// The RPC response must reach the panel before PID 1 starts stopping
		// services, so the reboot is scheduled just after this handler returns.
		go func() {
			time.Sleep(1500 * time.Millisecond)
			out, err := exec.Command("/usr/bin/systemctl", "reboot").CombinedOutput()
			if err != nil {
				s.log.Error("system reboot failed", "error", err, "output", strings.TrimSpace(string(out)))
			}
		}()
		return Response{OK: true, Data: map[string]string{
			"status":   "rebooting",
			"enabled":  strings.Join(enabled, ","),
			"warnings": strings.Join(warnings, ","),
		}}
	case OpWriteConfig, OpWritePrivateConfig:
		path := req.Params["path"]
		if err := ValidatePath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		content, err := base64.StdEncoding.DecodeString(req.Params["content_b64"])
		if err != nil {
			return Response{OK: false, Error: "invalid base64 content"}
		}
		if len(content) > 1<<20 {
			return Response{OK: false, Error: "content too large"}
		}
		mode, uid, gid := 0o640, -1, -1
		if req.Op == OpWritePrivateConfig {
			gid = wwwDataGID()
			if gid < 0 {
				return Response{OK: false, Error: "www-data group is not available"}
			}
		} else {
			if v := req.Params["mode"]; v != "" {
				n, err := strconv.ParseInt(v, 8, 32)
				if err != nil || n < 0 || n > 0o777 {
					return Response{OK: false, Error: "invalid mode"}
				}
				mode = int(n)
			}
			// Preserve the owner and group of an existing file. New files are
			// root-owned; some (e.g. /etc/base200/config.toml) must stay readable
			// by the base200 daemon. Lstat never follows a symlink.
			if st, err := os.Lstat(path); err == nil {
				if sys, ok := st.Sys().(*syscall.Stat_t); ok {
					uid, gid = int(sys.Uid), int(sys.Gid)
				}
			}
		}
		if err := atomicWrite(path, content, os.FileMode(mode), uid, gid); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path}}
	case OpKernelLog:
		minutes, err := strconv.Atoi(req.Params["minutes"])
		if err != nil || minutes < 1 || minutes > 1440 {
			return Response{OK: false, Error: "minutes must be 1..1440"}
		}
		// Fixed arguments: no user-controlled shell string is ever executed.
		out, err := exec.Command("/usr/bin/journalctl", "-k", "--no-pager",
			"-o", "short-iso", "--since", fmt.Sprintf("-%d min", minutes)).
			CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(err.Error())}
		}
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) > 500 {
			lines = lines[len(lines)-500:]
		}
		return Response{OK: true, Data: map[string]string{
			"lines_b64": base64.StdEncoding.EncodeToString([]byte(strings.Join(lines, "\n"))),
			"count":     strconv.Itoa(len(lines)),
		}}
	case OpReadFile:
		path := req.Params["path"]
		if err := ValidatePath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if req.Params["tail"] == "1" {
			// The panel's log viewer needs the last lines, and a log can grow
			// far beyond memory: read only the tail of the file.
			exists, data, truncated, err := readTailNoFollow(path, 512<<10)
			if err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			if !exists {
				return Response{OK: true, Data: map[string]string{"exists": "0"}}
			}
			out := map[string]string{
				"exists": "1", "content_b64": base64.StdEncoding.EncodeToString(data),
			}
			if truncated {
				out["truncated"] = "1"
			}
			return Response{OK: true, Data: out}
		}
		exists, data, err := readNoFollow(path, 1<<20)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if !exists {
			return Response{OK: true, Data: map[string]string{"exists": "0"}}
		}
		return Response{OK: true, Data: map[string]string{
			"exists": "1", "content_b64": base64.StdEncoding.EncodeToString(data),
		}}
	case OpListDir:
		path := req.Params["path"]
		if err := ValidatePath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		entries, err := readDirEntries(path)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		encoded, err := json.Marshal(entries)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{
			"entries_b64": base64.StdEncoding.EncodeToString(encoded),
		}}
	case OpDirSize:
		path := req.Params["path"]
		if err := ValidatePath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		total, err := dirSizeTree(path)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"bytes": strconv.FormatInt(total, 10)}}
	case OpRemovePath:
		path := req.Params["path"]
		recursive := req.Params["recursive"] == "1"
		if err := ValidateRemovePath(path, recursive); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		var err error
		if recursive {
			err = os.RemoveAll(path)
		} else {
			err = os.Remove(path)
			if os.IsNotExist(err) {
				err = nil
			}
		}
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path}}
	case OpChmod:
		path := req.Params["path"]
		if err := ValidatePath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := rejectSymlink(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		dirMode, err1 := strconv.ParseUint(req.Params["dir_mode"], 8, 32)
		fileMode, err2 := strconv.ParseUint(req.Params["file_mode"], 8, 32)
		if err1 != nil || err2 != nil || dirMode > 0o777 || fileMode > 0o777 {
			return Response{OK: false, Error: "invalid chmod mode"}
		}
		err := filepath.Walk(path, func(p string, info os.FileInfo, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			// Never change a link's own mode or a target behind it.
			if info.Mode()&os.ModeSymlink != 0 {
				return nil
			}
			mode := os.FileMode(fileMode)
			if info.IsDir() {
				mode = os.FileMode(dirMode)
			}
			return os.Chmod(p, mode)
		})
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true}
	case OpChown:
		path := req.Params["path"]
		owner := req.Params["owner"]
		recursive := req.Params["recursive"] == "1"
		if err := ValidateChown(path, owner, recursive); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := rejectSymlink(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		u, err := user.Lookup(owner)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		uid, err1 := strconv.Atoi(u.Uid)
		gid, err2 := strconv.Atoi(u.Gid)
		if err1 != nil || err2 != nil {
			return Response{OK: false, Error: "invalid uid/gid"}
		}
		if recursive {
			err = filepath.Walk(path, func(p string, info os.FileInfo, walkErr error) error {
				if walkErr != nil {
					return walkErr
				}
				if info.Mode()&os.ModeSymlink != 0 {
					return nil
				}
				return os.Chown(p, uid, gid)
			})
		} else {
			err = os.Chown(path, uid, gid)
		}
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path}}
	case OpNginxTest:
		bin := "/usr/sbin/nginx"
		if _, err := os.Stat(bin); err != nil {
			bin = "/usr/bin/nginx"
		}
		out, err := exec.Command(bin, "-t").CombinedOutput()
		valid := "1"
		if err != nil {
			valid = "0"
		}
		return Response{OK: true, Data: map[string]string{
			"valid": valid, "output": string(out),
		}}
	case OpNginxReload:
		if err := ValidateUnit("nginx"); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/bin/systemctl", "reload", "nginx").CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpPHPFPMTest:
		version := req.Params["version"]
		if err := ValidatePHPVersion(version); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		bin := "/usr/sbin/php-fpm" + version
		if _, err := os.Stat(bin); err != nil {
			return Response{OK: true, Data: map[string]string{
				"valid": "0", "output": "php-fpm" + version + " is not installed",
			}}
		}
		out, err := exec.Command(bin, "-t").CombinedOutput()
		valid := "1"
		if err != nil {
			valid = "0"
		}
		return Response{OK: true, Data: map[string]string{
			"valid": valid, "output": string(out),
		}}
	case OpPHPFPMReload:
		version := req.Params["version"]
		if err := ValidatePHPVersion(version); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		unit := "php" + version + "-fpm"
		if err := ValidateUnit(unit); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/bin/systemctl", "reload", unit).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"unit": unit}}
	case OpPHPModule:
		version, module, action := req.Params["version"], req.Params["module"], req.Params["action"]
		if err := ValidatePHPVersion(version); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := ValidatePHPModule(module); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		bin := ""
		switch action {
		case "enable":
			bin = "/usr/sbin/phpenmod"
		case "disable":
			bin = "/usr/sbin/phpdismod"
		default:
			return Response{OK: false, Error: "action must be enable or disable"}
		}
		if _, err := os.Stat(bin); err != nil {
			bin = strings.Replace(bin, "/usr/sbin/", "/usr/bin/", 1)
		}
		out, err := exec.Command(bin, "-v", version, module).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpPHPModuleScan:
		version := req.Params["version"]
		if err := ValidatePHPVersion(version); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		enabled, available, err := scanPHPModules(version)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{
			"enabled":   strings.Join(enabled, ","),
			"available": strings.Join(available, ","),
		}}
	case OpPHPPackages:
		version := req.Params["version"]
		if err := ValidatePHPVersion(version); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		action := req.Params["action"]
		if action != "install" && action != "remove" {
			return Response{OK: false, Error: "action must be install or remove"}
		}
		var packages []string
		for _, raw := range strings.Split(req.Params["packages"], ",") {
			name := strings.TrimSpace(raw)
			if name == "" {
				continue
			}
			if err := ValidatePHPPackage(name); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			packages = append(packages, "php"+version+"-"+name)
		}
		if len(packages) == 0 {
			return Response{OK: false, Error: "no packages requested"}
		}
		if req.Params["ppa"] == "1" {
			if err := ensurePHPRepository(); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			// Refresh package lists even when the repository is already
			// configured: an "update" of an installed version must see new
			// patch releases, not a stale apt cache.
			if err := aptUpdate(); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
		}
		args := append([]string{action, "-y", "-o", "DPkg::Lock::Timeout=180"}, packages...)
		var out []byte
		var err error
		// Repository mirrors intermittently fail. Retry a few times; already
		// downloaded .deb files are reused by apt.
		for attempt := 1; attempt <= 3; attempt++ {
			out, err = aptCombinedOutput(args...)
			if err == nil {
				break
			}
			if attempt < 3 {
				time.Sleep(10 * time.Second)
				_ = aptUpdate()
			}
		}
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if len(msg) > 2000 {
				msg = msg[len(msg)-2000:]
			}
			return Response{OK: false, Error: msg}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpSSHDTest:
		out, err := exec.Command("/usr/sbin/sshd", "-t").CombinedOutput()
		valid := "1"
		if err != nil {
			valid = "0"
		}
		return Response{OK: true, Data: map[string]string{
			"valid": valid, "output": string(out),
		}}
	case OpSSHDReload:
		if err := ValidateUnit("ssh"); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/bin/systemctl", "reload", "ssh").CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpSFTPAccount:
		username := req.Params["username"]
		if err := ValidateSFTPUsername(username); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		home := req.Params["home"]
		if err := ValidatePath(home); err != nil || !strings.HasPrefix(filepath.Clean(home), "/var/www/") {
			return Response{OK: false, Error: "SFTP home must be under /var/www/"}
		}
		switch req.Params["action"] {
		case "create":
			// Never adopt or overwrite a pre-existing account: it may be a
			// system user or another panel account's login.
			if _, err := user.Lookup(username); err == nil {
				return Response{OK: false, Error: fmt.Sprintf("UNIX user %s already exists", username)}
			}
			{
				out, err := exec.Command("/usr/sbin/useradd", "--system",
					"--no-create-home", "--shell", "/usr/sbin/nologin",
					"--gid", "sftpusers", "--groups", "www-data",
					"--home-dir", home, username).CombinedOutput()
				if err != nil {
					return Response{OK: false, Error: strings.TrimSpace(string(out))}
				}
			}
			if password := req.Params["password"]; password != "" {
				// chpasswd reads "user:password" from stdin, so the secret
				// never appears in argv or in the process table.
				if strings.ContainsAny(password, ":\r\n\x00") {
					return Response{OK: false, Error: "invalid password"}
				}
				cmd := exec.Command("/usr/sbin/chpasswd")
				cmd.Stdin = strings.NewReader(username + ":" + password + "\n")
				out, err := cmd.CombinedOutput()
				if err != nil {
					return Response{OK: false, Error: strings.TrimSpace(string(out))}
				}
			}
			u, err := user.Lookup(username)
			if err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			uid, _ := strconv.Atoi(u.Uid)
			gid, _ := strconv.Atoi(u.Gid)
			// sshd requires every chroot path component to be root-owned and
			// not writable by group or others.
			siteRoot := filepath.Dir(home)
			_ = os.Chown(siteRoot, 0, 0)
			_ = os.Chmod(siteRoot, 0o755)
			if err := os.MkdirAll(home, 0o755); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			_ = os.Chown(home, 0, 0)
			_ = os.Chmod(home, 0o755)
			// The owner account gets a private uploads dir; extra logins share
			// the owner's home and must not fight over it.
			if ownsAccountHome(username, home) {
				uploads := filepath.Join(home, "uploads")
				if err := os.MkdirAll(uploads, 0o700); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
				if err := os.Chown(uploads, uid, gid); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
			}
			if key := req.Params["public_key"]; key != "" {
				if err := writeSFTPAuthorizedKey(username, home, key, false); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
			}
			return Response{OK: true, Data: map[string]string{"username": username, "home": home}}
		case "update":
			// Password and/or key rotation for an existing account. The home
			// must still be the passwd home under /var/www/users.
			cleanHome := filepath.Clean(home)
			if !strings.HasPrefix(cleanHome, "/var/www/users/") {
				return Response{OK: false, Error: "refusing to update a non-panel account"}
			}
			if u, err := user.Lookup(username); err != nil || filepath.Clean(u.HomeDir) != cleanHome {
				return Response{OK: false, Error: "system user not found or home mismatch"}
			}
			if password := req.Params["password"]; password != "" {
				if strings.ContainsAny(password, ":\r\n\x00") {
					return Response{OK: false, Error: "invalid password"}
				}
				cmd := exec.Command("/usr/sbin/chpasswd")
				cmd.Stdin = strings.NewReader(username + ":" + password + "\n")
				if out, err := cmd.CombinedOutput(); err != nil {
					return Response{OK: false, Error: strings.TrimSpace(string(out))}
				}
			}
			if _, ok := req.Params["public_key"]; ok {
				clear := req.Params["clear_key"] == "1"
				if err := writeSFTPAuthorizedKey(username, cleanHome, req.Params["public_key"], clear); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
			}
			return Response{OK: true, Data: map[string]string{"username": username}}
		case "delete":
			// Refuse to delete accounts the panel does not own. The home
			// passed by the caller must be the account's passwd home and live
			// under /var/www/users; otherwise this is a system or user account
			// that merely shares a name (a failed create must not remove it).
			cleanHome := filepath.Clean(home)
			if !strings.HasPrefix(cleanHome, "/var/www/users/") {
				return Response{OK: false, Error: "refusing to delete a non-panel account"}
			}
			if u, err := user.Lookup(username); err == nil && filepath.Clean(u.HomeDir) != cleanHome {
				return Response{OK: false, Error: "refusing to delete a non-panel account"}
			}
			// A live SFTP/SSH session or a php-fpm worker still running as
			// this account makes userdel fail with "currently used by
			// process N". Terminate those processes and force the removal,
			// otherwise the account stays half-deleted and blocks retries.
			if err := deleteUnixUser(username); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			removeSFTPAuthorizedKey(username, cleanHome)
			// Remove the home only when it belongs to this account. A legacy
			// b2s-* SFTP login is chrooted into another account's home and
			// must never delete the owner's sites.
			if ownsAccountHome(username, cleanHome) {
				if err := os.RemoveAll(cleanHome); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
			}
			return Response{OK: true, Data: map[string]string{"username": username}}
		default:
			return Response{OK: false, Error: "action must be create or delete"}
		}
	case OpUserSSH:
		err := configureUserSSH(
			req.Params["username"], req.Params["home"],
			req.Params["password"], req.Params["public_key"],
			req.Params["ssh_access"] == "1", req.Params["clear_key"] == "1",
		)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"username": req.Params["username"]}}
	case OpServicePackages:
		pkg := req.Params["package"]
		if err := ValidateServicePackage(pkg); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		action := req.Params["action"]
		if action != "install" && action != "remove" {
			return Response{OK: false, Error: "action must be install or remove"}
		}
		args := []string{action, "-y", pkg}
		var out []byte
		var err error
		for attempt := 1; attempt <= 3; attempt++ {
			out, err = aptCombinedOutput(args...)
			if err == nil {
				break
			}
			if attempt < 3 {
				time.Sleep(10 * time.Second)
				_, _ = aptCombinedOutput("update")
			}
		}
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if len(msg) > 2000 {
				msg = msg[len(msg)-2000:]
			}
			return Response{OK: false, Error: msg}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpServiceUnit:
		unit := req.Params["unit"]
		if err := ValidateUnit(unit); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		action := req.Params["action"]
		var sub string
		switch action {
		case "start", "stop", "restart", "reload", "status", "enable", "disable":
			sub = action
		default:
			return Response{OK: false, Error: "invalid service action"}
		}
		out, err := exec.Command("/usr/bin/systemctl", sub, unit).CombinedOutput()
		if err != nil && action != "status" {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"status": strings.TrimSpace(string(out))}}
	case OpToolPackages:
		out, err := toolPackages(req.Params["key"], req.Params["action"])
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"output": out}}
	case OpMailInstall:
		out, err := s.mailInstall(req.Params["mailname"])
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"output": out}}
	case OpMailApply:
		if err := s.mailApply(req.Params); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true}
	case OpMailStatus:
		return Response{OK: true, Data: s.mailStatus()}
	case OpMailQueue:
		text, count, err := s.mailQueue()
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"queue": text, "count": count}}
	case OpMailConnections:
		data, err := s.mailConnections()
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"connections": data}}
	case OpWorkerApply:
		if err := s.workerApply(req.Params); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true}
	case OpWorkerDelete:
		if err := s.workerDelete(req.Params["unit"]); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true}
	case OpRabbitUser:
		if err := s.rabbitMQUser(req.Params["username"], req.Params["password"]); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true}
	case OpCertbot:
		action := req.Params["action"]
		var args []string
		switch action {
		case "issue":
			raw := strings.Split(req.Params["domains"], ",")
			var domains []string
			domainRe := regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{1,250}$`)
			for _, d := range raw {
				d = strings.TrimSpace(d)
				if d == "" {
					continue
				}
				if !domainRe.MatchString(d) || len(domains) >= 10 {
					return Response{OK: false, Error: "invalid domain list"}
				}
				domains = append(domains, d)
			}
			if len(domains) == 0 {
				return Response{OK: false, Error: "no domains requested"}
			}
			if err := ensureAcmeWebroot(); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			args = []string{"certonly", "--webroot", "-w", paths.AcmeWebroot,
				"--non-interactive", "--agree-tos", "--register-unsafely-without-email", "--expand"}
			if req.Params["dry_run"] == "1" {
				args = append(args, "--dry-run")
			}
			for _, d := range domains {
				args = append(args, "-d", d)
			}
		case "renew":
			args = []string{"renew", "--non-interactive"}
			if req.Params["dry_run"] == "1" {
				args = append(args, "--dry-run")
			}
		case "revoke":
			path := req.Params["cert_path"]
			if err := ValidateCertPath(path); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			args = []string{"revoke", "--cert-path", path, "--non-interactive"}
		default:
			return Response{OK: false, Error: "invalid certbot action"}
		}
		out, err := exec.Command("/usr/bin/certbot", args...).CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if len(msg) > 2000 {
				msg = msg[len(msg)-2000:]
			}
			return Response{OK: false, Error: msg}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpCertInfo:
		path := req.Params["cert_path"]
		if err := ValidateCertPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		out, err := exec.Command("/usr/bin/openssl", "x509", "-noout",
			"-enddate", "-issuer", "-in", path).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if len(content) > 1<<20 {
			return Response{OK: false, Error: "certificate too large"}
		}
		return Response{OK: true, Data: map[string]string{
			"output":      string(out),
			"content_b64": base64.StdEncoding.EncodeToString(content),
		}}
	case OpCertRead:
		// The private key is not a certificate: openssl x509 cannot read it,
		// so the panel gets the raw file under the same path validation.
		path := req.Params["cert_path"]
		if err := ValidateCertPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if len(content) > 1<<20 {
			return Response{OK: false, Error: "certificate file too large"}
		}
		return Response{OK: true, Data: map[string]string{
			"content_b64": base64.StdEncoding.EncodeToString(content),
		}}
	case OpBasicAuthFile:
		path := req.Params["path"]
		if err := ValidateBasicAuthPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		user := req.Params["user"]
		if user == "" || strings.ContainsAny(user, ":\r\n") || len(user) > 64 {
			return Response{OK: false, Error: "invalid htpasswd user"}
		}
		password := req.Params["password"]
		if len(password) < 6 || len(password) > 256 || strings.ContainsAny(password, "\x00\r\n") {
			return Response{OK: false, Error: "invalid htpasswd password"}
		}
		hash, err := opensslPasswdHash("-apr1", password)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		line := user + ":" + hash + "\n"
		if err := writeHtpasswd(path, []byte(line)); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path}}
	case OpFail2banBanned:
		out, err := exec.Command("/usr/bin/fail2ban-client", "banned").CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpUFW:
		action := req.Params["action"]
		var args []string
		switch action {
		case "status":
			args = []string{"status"}
		case "enable":
			args = []string{"--force", "enable"}
		case "disable":
			args = []string{"disable"}
		case "allow", "deny":
			port, err := strconv.Atoi(req.Params["port"])
			if err != nil || port < 1 || port > 65535 {
				return Response{OK: false, Error: "port must be 1..65535"}
			}
			if action == "deny" && port == 22 {
				return Response{OK: false, Error: "refusing to deny SSH port 22"}
			}
			args = []string{action, strconv.Itoa(port)}
		default:
			return Response{OK: false, Error: "invalid ufw action"}
		}
		out, err := exec.Command("/usr/sbin/ufw", args...).CombinedOutput()
		if err != nil && action != "status" {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"output": string(out)}}
	case OpBackupCreate:
		kind := req.Params["kind"]
		name := req.Params["name"]
		if err := ValidateBackupName(name); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		dir := fmt.Sprintf("/var/lib/base200/backups/%s/%d", name, time.Now().UnixNano())
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		// base200d (the API reader) runs as the base200 user. Give it group
		// access to the archive directory so downloads can stream the file.
		if err := os.Chown(dir, 0, s.gid); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		tarPath := filepath.Join(dir, "data.tar")
		var args []string
		var stageDir string
		var stagedPanel bool
		if kind == "panel" {
			// VACUUM INTO yields a consistent snapshot without interrupting
			// the live database; panel.db and master.key are included too.
			var err error
			stageDir, err = os.MkdirTemp("", "base200-panel-snap-")
			if err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			defer os.RemoveAll(stageDir)
			if err := snapshotCoreDB(stageDir); err != nil {
				return Response{OK: false, Error: "snapshot core db: " + err.Error()}
			}
			stagedPanel, err = snapshotPanelDB(stageDir)
			if err != nil {
				return Response{OK: false, Error: "snapshot panel db: " + err.Error()}
			}
			args = panelArchiveArgs(tarPath, stagedPanel)
		} else {
			args = []string{"-C", "/var/www", "-cf", tarPath}
			for _, raw := range strings.Split(req.Params["sites"], ",") {
				item := strings.TrimSpace(raw)
				if item == "" {
					continue
				}
				if err := ValidateBackupTarget(item); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
				args = append(args, item)
			}
			if len(args) == 3 {
				return Response{OK: false, Error: "no sites selected"}
			}
			// Database dumps live outside /var/www; include them in the same
			// archive with an explicit -C / for their validated paths.
			for _, raw := range strings.Split(req.Params["dumps"], ",") {
				dump := strings.TrimSpace(raw)
				if dump == "" {
					continue
				}
				if err := ValidateDBDumpPath(dump); err != nil {
					return Response{OK: false, Error: err.Error()}
				}
				args = append(args, "-C", "/", strings.TrimPrefix(filepath.Clean(dump), "/"))
			}
		}
		out, err := exec.Command("/bin/tar", args...).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		if kind == "panel" {
			members := []string{"var/lib/base200/base200.db"}
			if stagedPanel {
				members = append(members, "var/lib/base200/panel.db")
			}
			appendArgs := append([]string{"-C", stageDir, "-rf", tarPath}, members...)
			out, err = exec.Command("/bin/tar", appendArgs...).CombinedOutput()
			if err != nil {
				return Response{OK: false, Error: strings.TrimSpace(string(out))}
			}
		}
		level, err := strconv.Atoi(req.Params["compression_level"])
		if err != nil || level < 1 || level > 9 {
			level = 3
		}
		archive := tarPath + ".gz"
		if err := gzipFile(tarPath, archive, level); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		_ = os.Remove(tarPath)
		_ = os.Chown(archive, 0, s.gid)
		_ = os.Chmod(archive, 0o640)
		data, err := os.ReadFile(archive)
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		return Response{OK: true, Data: map[string]string{
			"path": archive, "size": strconv.Itoa(len(data)), "checksum": sum,
		}}
	case OpBackupRestore:
		path := req.Params["path"]
		if err := ValidateBackupPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		dir := filepath.Dir(path)
		tarPath := filepath.Join(dir, "restore.tar")
		if strings.HasSuffix(path, ".tar.zst") {
			// Archives made by older versions still need zstd to be opened.
			out, err := exec.Command("/usr/bin/zstd", "-d", "-o", tarPath, path).CombinedOutput()
			if err != nil {
				return Response{OK: false, Error: strings.TrimSpace(string(out))}
			}
		} else if err := gunzipFile(path, tarPath); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		defer os.Remove(tarPath)
		target := "/var/www"
		if req.Params["kind"] == "panel" {
			target = "/"
		}
		out, err := exec.Command("/bin/tar", "-xf", tarPath, "-C", target).CombinedOutput()
		if err != nil {
			return Response{OK: false, Error: strings.TrimSpace(string(out))}
		}
		return Response{OK: true, Data: map[string]string{"restored_to": target}}
	case OpBackupDelete:
		path := req.Params["path"]
		if err := ValidateBackupPath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return Response{OK: false, Error: err.Error()}
		}
		// The archive lives in <policy>/<timestamp>/; remove the now-empty
		// timestamp directory so the backup root stays tidy.
		dir := filepath.Dir(path)
		if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
			_ = os.Remove(dir)
		}
		return Response{OK: true, Data: map[string]string{"deleted": path}}
	case OpDatabase:
		return s.executeDatabase(req.Params)
	case OpBasicAuthWrite:
		return s.executeBasicAuthWrite(req.Params)
	case OpBasicAuthHash:
		return s.executeBasicAuthHash(req.Params)
	case OpMkdir:
		path := req.Params["path"]
		if err := ValidatePath(path); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		mode := 0o750
		if v := req.Params["mode"]; v != "" {
			n, err := strconv.ParseInt(v, 8, 32)
			if err != nil {
				return Response{OK: false, Error: "invalid mode"}
			}
			mode = int(n)
		}
		if err := os.MkdirAll(path, os.FileMode(mode)); err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		return Response{OK: true, Data: map[string]string{"path": path}}
	default:
		return Response{OK: false, Error: "unknown operation"}
	}
}

// ensureAcmeWebroot keeps the HTTP-01 webroot writable for certbot (root) and
// readable for the nginx worker (www-data). The directory must stay outside
// /var/lib/base200, which is 0750 base200:base200: a challenge file placed
// there is unreachable for www-data and nginx answers 403.
func ensureAcmeWebroot() error {
	if err := os.MkdirAll(paths.AcmeWebroot, 0o755); err != nil {
		return err
	}
	return os.Chmod(paths.AcmeWebroot, 0o755)
}
