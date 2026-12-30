package helper

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// restoreSiteBackup validates and extracts a site archive into /var/www.
// Database dumps stored in the archive are placed into the backup directory
// and returned so the core job can restore them into their databases.
// Panel restore is deliberately rejected: it is an offline host operation
// (the API also refuses it), and allowing a base200-owned daemon to ask the
// root helper to unpack into / is a direct root escalation vector.
func (s *Server) restoreSiteBackup(kind, archivePath string) ([]string, error) {
	if kind != "sites" {
		return nil, fmt.Errorf("restore kind %q is not allowed over the helper socket", kind)
	}
	if err := ValidateBackupArchivePath(archivePath); err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(archivePath)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(resolved, "/var/lib/base200/backups/") {
		return nil, fmt.Errorf("backup archive %q resolves outside the backup directory", archivePath)
	}
	st, err := os.Lstat(resolved)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("backup archive must be a regular file")
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); !ok || sys.Uid != 0 {
		return nil, fmt.Errorf("backup archive must be owned by root")
	}

	tmpDir, err := os.MkdirTemp("", "base200-restore-")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(tmpDir, 0o700); err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	tarPath := filepath.Join(tmpDir, "data.tar")
	if strings.HasSuffix(resolved, ".tar.zst") {
		out, err := exec.Command("/usr/bin/zstd", "-d", "-o", tarPath, resolved).CombinedOutput()
		if err != nil {
			return nil, fmt.Errorf("zstd: %s", strings.TrimSpace(string(out)))
		}
	} else if err := gunzipFile(resolved, tarPath); err != nil {
		return nil, err
	}

	if err := validateSiteTar(tarPath); err != nil {
		return nil, err
	}
	// Archive members hold both site trees (relative to /var/www) and SQL
	// dumps under var/lib/base200/backups. Keep dumps out of the web tree.
	out, err := exec.Command("/bin/tar", "-xf", tarPath, "-C", "/var/www", "--no-overwrite-dir",
		"--exclude=var/lib/base200/backups", "--exclude=var/lib/base200/backups/*").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("tar extract: %s", strings.TrimSpace(string(out)))
	}
	dumps, err := extractArchiveDumps(tarPath)
	if err != nil {
		return nil, err
	}
	return dumps, nil
}

// extractArchiveDumps writes regular SQL dump members to the backup directory
// and returns their paths. The archive itself has already been validated.
func extractArchiveDumps(tarPath string) ([]string, error) {
	f, err := os.Open(tarPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	var dumps []string
	cleanup := func() {
		for _, dump := range dumps {
			_ = os.Remove(dump)
		}
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			cleanup()
			return nil, err
		}
		clean := path.Clean(hdr.Name)
		if !strings.HasPrefix(clean, "var/lib/base200/backups/") {
			continue
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		dest := "/var/lib/base200/backups/" + path.Base(clean)
		if err := ValidateDBDumpPath(dest); err != nil {
			cleanup()
			return nil, err
		}
		if info, err := os.Lstat(dest); err == nil {
			if !info.Mode().IsRegular() {
				cleanup()
				return nil, fmt.Errorf("restore dump destination %q is not a regular file", dest)
			}
			if err := os.Remove(dest); err != nil {
				cleanup()
				return nil, err
			}
		} else if !os.IsNotExist(err) {
			cleanup()
			return nil, err
		}
		dst, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			cleanup()
			return nil, err
		}
		if _, err := io.Copy(dst, tr); err != nil {
			_ = dst.Close()
			cleanup()
			return nil, err
		}
		if err := dst.Close(); err != nil {
			cleanup()
			return nil, err
		}
		dumps = append(dumps, dest)
	}
	return dumps, nil
}

// validateSiteTar rejects absolute paths, traversal, symlinks/devices and
// entries outside the managed /var/www layout before root tar touches disk.
func validateSiteTar(tarPath string) error {
	f, err := os.Open(tarPath)
	if err != nil {
		return err
	}
	defer f.Close()
	tr := tar.NewReader(f)
	count := 0
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}
		count++
		if count > 500000 {
			return fmt.Errorf("archive contains too many entries")
		}
		if hdr.Name == "" || strings.HasPrefix(hdr.Name, "/") || strings.ContainsAny(hdr.Name, "\\\x00") {
			return fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		clean := path.Clean(hdr.Name)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
			return fmt.Errorf("unsafe archive entry %q", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeReg, tar.TypeRegA, tar.TypeDir:
		default:
			return fmt.Errorf("archive entry %q has unsupported type %q", hdr.Name, hdr.Typeflag)
		}
		if hdr.Size < 0 {
			return fmt.Errorf("archive entry %q has negative size", hdr.Name)
		}
		if !validSiteArchiveEntry(clean) {
			return fmt.Errorf("archive entry %q is outside the managed site paths", hdr.Name)
		}
	}
	return nil
}

func validSiteArchiveEntry(clean string) bool {
	if clean == "users" || strings.HasPrefix(clean, "users/") {
		parts := strings.Split(clean, "/")
		if len(parts) < 2 {
			return true
		}
		if parts[1] == ".sftp-keys" || parts[1] == "base200-acme" || !reLogin.MatchString(parts[1]) {
			return false
		}
		if len(parts) == 2 {
			return true
		}
		if parts[2] != "sites" {
			return false
		}
		if len(parts) == 3 {
			return true
		}
		return reSiteSlug.MatchString(parts[3])
	}
	if strings.HasPrefix(clean, "var/lib/base200/backups/") {
		return reDBDumpPath.MatchString("/" + clean)
	}
	// Legacy top-level site directory /var/www/<slug>. Reject common system
	// directory names so a malicious tar cannot look like a legitimate site.
	first := strings.Split(clean, "/")[0]
	switch first {
	case "users", ".sftp-keys", "base200-acme", "var", "etc", "usr", "bin", "sbin", "lib", "lib64", "boot", "dev", "proc", "sys", "run", "root", "home", "opt", "srv", "tmp":
		return false
	}
	return reSiteSlug.MatchString(first)
}
