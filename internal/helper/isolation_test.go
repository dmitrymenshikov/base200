package helper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHardenSitePoolPermissions(t *testing.T) {
	origChown := chownPoolFile
	chownPoolFile = func(string, int, int) error { return nil }
	t.Cleanup(func() { chownPoolFile = origChown })
	dir := t.TempDir()
	sitePool := filepath.Join(dir, "base200-demo.conf")
	panelPool := filepath.Join(dir, "base200-panel.conf")
	for _, p := range []string{sitePool, panelPool} {
		if err := os.WriteFile(p, []byte("[pool]\n"), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	if err := hardenSitePoolGlob(filepath.Join(dir, "base200-*.conf")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(sitePool)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("site pool mode = %o, want 600", st.Mode().Perm())
	}
	pst, err := os.Lstat(panelPool)
	if err != nil {
		t.Fatal(err)
	}
	if pst.Mode().Perm() != 0o640 {
		t.Fatalf("panel pool mode = %o, want unchanged 640", pst.Mode().Perm())
	}
}
