package helper

import (
	"archive/tar"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreRejectsPanelKind(t *testing.T) {
	s := &Server{}
	if _, err := s.restoreSiteBackup("panel", "/var/lib/base200/backups/x/1/data.tar.gz"); err == nil {
		t.Fatal("panel restore must be rejected over the helper socket")
	}
	if err := ValidateBackupPath("/var/lib/base200/backups/x/1/data.tar.gz"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateBackupPath("/var/lib/base200/backups/evil.tar.gz"); err == nil {
		t.Fatal("archive outside the managed layout must be rejected")
	}
}

func TestValidateSiteTarRejectsUnsafeEntries(t *testing.T) {
	write := func(t *testing.T, hdr *tar.Header, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "a.tar")
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		tw := tar.NewWriter(f)
		hdr.Size = int64(len(body))
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return p
	}
	good := write(t, &tar.Header{Name: "users/alice/sites/demo/public/index.php", Typeflag: tar.TypeReg, Mode: 0o644}, "ok")
	if err := validateSiteTar(good); err != nil {
		t.Fatalf("valid tar rejected: %v", err)
	}
	for _, name := range []string{"../etc/cron.d/x", "/etc/passwd", "users/.sftp-keys/x", "etc/cron.d/x"} {
		p := write(t, &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644}, "bad")
		if err := validateSiteTar(p); err == nil {
			t.Errorf("unsafe entry %q accepted", name)
		}
	}
	link := write(t, &tar.Header{Name: "users/alice/sites/demo/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o777}, "")
	if err := validateSiteTar(link); err == nil {
		t.Fatal("symlink entry must be rejected")
	}
}
