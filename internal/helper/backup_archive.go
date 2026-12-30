package helper

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Backups are deliberately best-effort background work: they must not starve
// the panel, nginx, PHP-FPM or databases on a small VPS. The processes below
// run at the lowest CPU priority and in the idle I/O class, so they only use
// capacity that interactive services leave free.
const (
	backupReserveBytes int64 = 128 << 20
	backupCheckStep    int64 = 4 << 20
)

func lowPriorityCommand(name string, args ...string) *exec.Cmd {
	argv := make([]string, 0, len(args)+6)
	if _, err := os.Stat("/usr/bin/nice"); err == nil {
		argv = append(argv, "/usr/bin/nice", "-n", "19")
	}
	if _, err := os.Stat("/usr/bin/ionice"); err == nil {
		argv = append(argv, "/usr/bin/ionice", "-c", "3")
	}
	argv = append(argv, name)
	argv = append(argv, args...)
	return exec.Command(argv[0], argv[1:]...)
}

func backupFreeBytes(dir string) (int64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return int64(st.Bavail) * int64(st.Bsize), nil
}

func checkBackupSpace(dir string) error {
	free, err := backupFreeBytes(dir)
	if err != nil {
		return err
	}
	if free < backupReserveBytes {
		return fmt.Errorf("not enough free disk space for backup: %d MiB available, keeping %d MiB in reserve",
			free>>20, backupReserveBytes>>20)
	}
	return nil
}

// backupWriter writes through to a file, updates an optional SHA-256 hasher
// and aborts cleanly before the filesystem reserve is exhausted. The partial
// archive/dump is removed by the caller, leaving room for the panel and sites.
type backupWriter struct {
	out       *os.File
	hasher    hash.Hash
	dir       string
	written   int64
	nextCheck int64
	err       error
}

func newBackupWriter(out *os.File, dir string, hasher hash.Hash) *backupWriter {
	return &backupWriter{out: out, hasher: hasher, dir: dir}
}

func (w *backupWriter) Write(p []byte) (int, error) {
	if w.err != nil {
		return 0, w.err
	}
	if w.written >= w.nextCheck {
		free, err := backupFreeBytes(w.dir)
		if err != nil {
			w.err = err
			return 0, err
		}
		if free < backupReserveBytes+backupCheckStep {
			w.err = fmt.Errorf("not enough free disk space for backup: stopped with %d MiB free, keeping %d MiB in reserve",
				free>>20, backupReserveBytes>>20)
			return 0, w.err
		}
		w.nextCheck = w.written + backupCheckStep
	}
	n, err := w.out.Write(p)
	if n > 0 {
		if w.hasher != nil {
			_, _ = w.hasher.Write(p[:n])
		}
		w.written += int64(n)
	}
	if err != nil {
		w.err = err
	}
	return n, err
}

func (w *backupWriter) Err() error  { return w.err }
func (w *backupWriter) Size() int64 { return w.written }

// streamCommandToFile streams a dump command's stdout directly into path. It
// avoids buffering whole databases in helper memory and stops before the
// filesystem reserve disappears.
func streamCommandToFile(cmd *exec.Cmd, path string) (int64, error) {
	dir := filepath.Dir(path)
	if err := checkBackupSpace(dir); err != nil {
		return 0, err
	}
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return 0, err
	}
	success := false
	defer func() {
		_ = out.Close()
		if !success {
			_ = os.Remove(tmp)
		}
	}()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	writer := newBackupWriter(out, dir, nil)
	cmd.Stdout = writer
	runErr := cmd.Run()
	if writer.Err() != nil {
		return 0, writer.Err()
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		return 0, errors.New(msg)
	}
	if err := out.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return 0, err
	}
	success = true
	return writer.Size(), nil
}

// runTarGzipStream writes tar directly into a low-priority gzip process and
// hashes the compressed stream on the way to disk. No uncompressed temporary
// tar file and no second read for checksums are needed.
func runTarGzipStream(tarArgs []string, archive string, level, gid int) (int64, string, error) {
	tarCmd := lowPriorityCommand("/bin/tar", tarArgs...)
	var tarErr bytes.Buffer
	tarCmd.Stderr = &tarErr

	gzipBin := "/bin/gzip"
	if _, err := os.Stat(gzipBin); err != nil {
		gzipBin = "/usr/bin/gzip"
	}
	gzipCmd := lowPriorityCommand(gzipBin, "-c", "-"+strconv.Itoa(level))
	var gzipErr bytes.Buffer
	gzipCmd.Stderr = &gzipErr

	pr, pw, err := os.Pipe()
	if err != nil {
		return 0, "", err
	}
	tarCmd.Stdout = pw
	gzipCmd.Stdin = pr

	tmp := archive + ".tmp"
	_ = os.Remove(tmp)
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return 0, "", err
	}
	success := false
	defer func() {
		_ = out.Close()
		if !success {
			_ = os.Remove(tmp)
		}
	}()
	hasher := sha256.New()
	writer := newBackupWriter(out, filepath.Dir(archive), hasher)
	gzipCmd.Stdout = writer

	if err := tarCmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return 0, "", err
	}
	if err := gzipCmd.Start(); err != nil {
		_ = tarCmd.Process.Kill()
		_ = tarCmd.Wait()
		_ = pr.Close()
		_ = pw.Close()
		return 0, "", err
	}
	_ = pw.Close()
	_ = pr.Close()

	tarWaitErr := tarCmd.Wait()
	gzipWaitErr := gzipCmd.Wait()
	if writer.Err() != nil {
		return 0, "", writer.Err()
	}
	if tarWaitErr != nil {
		msg := strings.TrimSpace(tarErr.String())
		if msg == "" {
			msg = tarWaitErr.Error()
		}
		return 0, "", fmt.Errorf("tar: %s", msg)
	}
	if gzipWaitErr != nil {
		msg := strings.TrimSpace(gzipErr.String())
		if msg == "" {
			msg = gzipWaitErr.Error()
		}
		return 0, "", fmt.Errorf("gzip: %s", msg)
	}
	if err := out.Close(); err != nil {
		return 0, "", err
	}
	if err := os.Chown(tmp, 0, gid); err != nil {
		return 0, "", err
	}
	if err := os.Chmod(tmp, 0o640); err != nil {
		return 0, "", err
	}
	if err := os.Rename(tmp, archive); err != nil {
		return 0, "", err
	}
	success = true
	return writer.Size(), fmt.Sprintf("%x", hasher.Sum(nil)), nil
}

func (s *Server) opBackupCreate(p map[string]string) Response {
	kind := p["kind"]
	if kind != "sites" && kind != "panel" {
		return Response{OK: false, Error: "backup kind must be sites or panel"}
	}
	name := p["name"]
	if err := ValidateBackupName(name); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	const backupRoot = "/var/lib/base200/backups"
	if err := checkBackupSpace(backupRoot); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	dir := fmt.Sprintf("%s/%s/%d", backupRoot, name, time.Now().UnixNano())
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	keep := false
	defer func() {
		if !keep {
			_ = os.RemoveAll(dir)
		}
	}()
	// base200d (the API reader) runs as the base200 user. Give it group
	// access to the archive directory so downloads can stream the file.
	if err := os.Chown(dir, 0, s.gid); err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	var tarArgs []string
	if kind == "panel" {
		// VACUUM INTO yields a consistent snapshot without interrupting
		// the live database; panel.db and master.key are included too.
		stageDir, err := os.MkdirTemp("", "base200-panel-snap-")
		if err != nil {
			return Response{OK: false, Error: err.Error()}
		}
		defer os.RemoveAll(stageDir)
		if err := snapshotCoreDB(stageDir); err != nil {
			return Response{OK: false, Error: "snapshot core db: " + err.Error()}
		}
		stagedPanel, err := snapshotPanelDB(stageDir)
		if err != nil {
			return Response{OK: false, Error: "snapshot panel db: " + err.Error()}
		}
		tarArgs = panelArchiveArgs("-", stagedPanel)
		tarArgs = append(tarArgs, "-C", stageDir, "var/lib/base200/base200.db")
		if stagedPanel {
			tarArgs = append(tarArgs, "var/lib/base200/panel.db")
		}
	} else {
		tarArgs = []string{"-C", "/var/www", "-cf", "-"}
		sitesAdded := 0
		for _, raw := range strings.Split(p["sites"], ",") {
			item := strings.TrimSpace(raw)
			if item == "" {
				continue
			}
			if err := ValidateBackupTarget(item); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			tarArgs = append(tarArgs, item)
			sitesAdded++
		}
		dumpsAdded := 0
		// Database dumps live outside /var/www; include them in the same
		// archive with an explicit -C / for their validated paths.
		for _, raw := range strings.Split(p["dumps"], ",") {
			dump := strings.TrimSpace(raw)
			if dump == "" {
				continue
			}
			if err := ValidateDBDumpPath(dump); err != nil {
				return Response{OK: false, Error: err.Error()}
			}
			tarArgs = append(tarArgs, "-C", "/", strings.TrimPrefix(filepath.Clean(dump), "/"))
			dumpsAdded++
		}
		if sitesAdded == 0 && dumpsAdded == 0 {
			return Response{OK: false, Error: "no sites selected"}
		}
	}
	level, err := strconv.Atoi(p["compression_level"])
	if err != nil || level < 1 || level > 9 {
		level = 3
	}
	archive := filepath.Join(dir, "data.tar.gz")
	size, sum, err := runTarGzipStream(tarArgs, archive, level, s.gid)
	if err != nil {
		return Response{OK: false, Error: err.Error()}
	}
	keep = true
	return Response{OK: true, Data: map[string]string{
		"path": archive, "size": strconv.FormatInt(size, 10), "checksum": sum,
	}}
}

var _ io.Writer = (*backupWriter)(nil)
