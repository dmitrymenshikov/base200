package helper

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestFIFOAndIntermediateSymlinkRejectedByOpenNoFollow(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if _, _, err := readNoFollow(fifo, 1024); err == nil {
		t.Fatal("FIFO must be rejected")
	}
	realDir := filepath.Join(dir, "real")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realDir, "file"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(dir, "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, _, err := readNoFollow(filepath.Join(linkDir, "file"), 1024); err == nil {
		t.Fatal("intermediate directory symlink must be rejected")
	}
}

func TestValidatePathSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	old := allowedPrefixes
	allowedPrefixes = []string{root}
	defer func() { allowedPrefixes = old }()

	if err := os.Mkdir(filepath.Join(root, "real"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real", "file.conf"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(outside, "secret"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "secret", "file.conf"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret"), filepath.Join(root, "escape")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "inside")); err != nil {
		t.Fatal(err)
	}

	if err := ValidatePath(filepath.Join(root, "real", "file.conf")); err != nil {
		t.Fatalf("regular managed path: %v", err)
	}
	if err := ValidatePath(filepath.Join(root, "inside", "file.conf")); err != nil {
		t.Fatalf("symlink staying inside allowed root: %v", err)
	}
	if err := ValidatePath(filepath.Join(root, "escape", "file.conf")); err == nil {
		t.Fatal("symlink escaping the allowed root must be rejected")
	}
}

func TestRejectSymlinkFinalComponent(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target.conf")
	if err := os.WriteFile(target, []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.conf")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := rejectSymlink(link); err == nil {
		t.Fatal("symlink must be rejected")
	}
	if err := rejectSymlink(target); err != nil {
		t.Fatalf("regular file: %v", err)
	}

	exists, data, err := readNoFollow(link, 1024)
	if err == nil || exists {
		t.Fatalf("readNoFollow(symlink) = %v, %q, %v", exists, data, err)
	}
	exists, data, err = readNoFollow(target, 1024)
	if err != nil || !exists || string(data) != "target" {
		t.Fatalf("readNoFollow(regular) = %v, %q, %v", exists, data, err)
	}
}

func TestStageRestoreDumpPrivate(t *testing.T) {
	name, cleanup, err := stageRestoreDump([]byte("SELECT 1;\n"))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	info, err := os.Stat(name)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("dump mode = %o, want 600", got)
	}
	dir := filepath.Dir(name)
	if !strings.HasPrefix(filepath.Base(dir), "base200-restore-") {
		t.Fatalf("staging dir = %q", dir)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirInfo.Mode().Perm(); got != 0o700 {
		t.Fatalf("staging dir mode = %o, want 700", got)
	}
	data, err := os.ReadFile(name)
	if err != nil || string(data) != "SELECT 1;\n" {
		t.Fatalf("staged data = %q (%v)", data, err)
	}
	cleanup()
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Fatalf("cleanup left the dump behind: %v", err)
	}
}

func TestSQLiteVacuumIntoConsistentSnapshot(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE items (id INTEGER PRIMARY KEY, value TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO items (value) VALUES ('kept')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	snapPath := filepath.Join(dir, "snapshot.db")
	if err := sqliteVacuumInto(src, snapPath); err != nil {
		t.Fatal(err)
	}
	snap, err := sql.Open("sqlite", snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	var value string
	if err := snap.QueryRow("SELECT value FROM items WHERE id = 1").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "kept" {
		t.Fatalf("snapshot value = %q", value)
	}
}

func TestPanelArchiveFilesContainStateAndSecrets(t *testing.T) {
	found := map[string]bool{}
	for _, entry := range panelArchiveFiles {
		found[entry.path] = true
	}
	for _, want := range []string{"etc/base200", panelDBPath, masterKeyPath} {
		if !found[want] {
			t.Errorf("panel archive is missing %q", want)
		}
	}
	args := strings.Join(panelArchiveArgs("/tmp/data.tar", false), " ")
	if !strings.Contains(args, "-cf /tmp/data.tar") {
		t.Fatalf("bad tar arguments: %s", args)
	}
}
