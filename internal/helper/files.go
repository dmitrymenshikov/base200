package helper

import (
	"encoding/base64"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// DirEntry is the JSON-safe description of one directory item returned by
// the privileged list_dir operation. The Web UI never sees a raw filesystem
// path that it has not been granted access to by the API.
type DirEntry struct {
	Name    string `json:"name"`
	Type    string `json:"type"` // dir, file, link or other
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime string `json:"mod_time"`
}

// readDirEntries lists one validated directory without following symlinks.
// It opens the directory through openat(...O_NOFOLLOW) on every component so a
// swapped parent directory cannot redirect the listing to another tenant.
func readDirEntries(path string) ([]DirEntry, error) {
	dir, err := openDirNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	items, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]DirEntry, 0, len(items))
	for _, item := range items {
		entry := DirEntry{Name: item.Name(), Type: "other"}
		info, err := item.Info()
		if err == nil {
			entry.Size = info.Size()
			entry.Mode = info.Mode().String()
			entry.ModTime = info.ModTime().UTC().Format(time.RFC3339)
		}
		switch {
		case item.Type()&os.ModeSymlink != 0:
			entry.Type = "link"
		case item.IsDir():
			entry.Type = "dir"
		case item.Type().IsRegular():
			entry.Type = "file"
		}
		out = append(out, entry)
	}
	return out, nil
}

// ListDir lists a directory that has already passed the API's ownership
// checks. The helper only enforces the system-wide path allowlist.
func (c *Client) ListDir(path string) ([]DirEntry, error) {
	resp, err := c.Call(OpListDir, map[string]string{"path": filepath.Clean(path)})
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(resp.Data["entries_b64"])
	if err != nil {
		return nil, err
	}
	var entries []DirEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []DirEntry{}
	}
	return entries, nil
}

// DirSize returns the total size of a validated directory tree. Symlinks are
// not followed, so a site cannot inflate its number through a link.
func (c *Client) DirSize(path string) (int64, error) {
	resp, err := c.CallLong(OpDirSize, map[string]string{"path": filepath.Clean(path)}, 60*time.Second)
	if err != nil {
		return 0, err
	}
	bytes, err := strconv.ParseInt(resp.Data["bytes"], 10, 64)
	if err != nil {
		return 0, err
	}
	return bytes, nil
}

// dirSizeTree sums regular file sizes under root without following symlinks.
func dirSizeTree(root string) (int64, error) {
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// An unreadable subdirectory must not fail the whole walk: report
			// what is measurable instead of hiding the entire number.
			if path == root {
				return err
			}
			return nil
		}
		if entry.Type().IsRegular() {
			if info, statErr := entry.Info(); statErr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total, err
}
