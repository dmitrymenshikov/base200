package helper

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A log that outgrew the read limit must still open: the panel shows the tail,
// and the helper never loads the whole file into memory.
func TestReadTailNoFollow(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("x", 1023) + "\n"
	for i := 0; i < 3*1024; i++ { // ~3 MiB
		if _, err := f.WriteString(line); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.WriteString("LAST LINE\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	exists, data, truncated, err := readTailNoFollow(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("file reported as missing")
	}
	if !truncated {
		t.Fatal("truncated flag not set for a file larger than the limit")
	}
	if len(data) > 1<<20 {
		t.Fatalf("read %d bytes, limit is 1 MiB", len(data))
	}
	if !strings.HasSuffix(string(data), "LAST LINE\n") {
		t.Fatalf("tail does not end with the last line: %q", string(data[len(data)-40:]))
	}

	// A small file is returned whole and not flagged.
	small := filepath.Join(dir, "small.log")
	if err := os.WriteFile(small, []byte("one\ntwo\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	exists, data, truncated, err = readTailNoFollow(small, 1<<20)
	if err != nil || !exists || truncated || string(data) != "one\ntwo\n" {
		t.Fatalf("small file: exists=%v truncated=%v data=%q err=%v", exists, truncated, data, err)
	}

	// Missing files stay a normal "not there", not an error.
	if exists, _, _, err := readTailNoFollow(filepath.Join(dir, "nope.log"), 1<<20); err != nil || exists {
		t.Fatalf("missing file: exists=%v err=%v", exists, err)
	}
}
