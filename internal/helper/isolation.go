package helper

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

const hostingIsolationMarker = "/etc/base200/.hosting-isolation-v1"

// ensurePrivateGroup creates one private primary group per hosting account.
// Previously all accounts shared sftpusers (and www-data), so every site's PHP
// process could read other tenants' files and pool configs.
func ensurePrivateGroup(name string) (int, error) {
	if err := ValidateSFTPUsername(name); err != nil {
		return 0, err
	}
	if g, err := user.LookupGroup(name); err == nil {
		return strconv.Atoi(g.Gid)
	}
	if out, err := exec.Command("/usr/sbin/groupadd", "--system", name).CombinedOutput(); err != nil {
		if g, lookupErr := user.LookupGroup(name); lookupErr == nil {
			return strconv.Atoi(g.Gid)
		}
		return 0, fmt.Errorf("groupadd %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

func addUserToGroup(username, group string) error {
	out, err := exec.Command("/usr/bin/gpasswd", "-a", username, group).CombinedOutput()
	if err != nil {
		return fmt.Errorf("add %s to %s: %w: %s", username, group, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func removeUserFromGroup(username, group string) {
	// gpasswd exits non-zero when the user is not a member; that is fine.
	_, _ = exec.Command("/usr/bin/gpasswd", "-d", username, group).CombinedOutput()
}

// ownerFromHome returns the panel owner login for a home below /var/www/users.
func ownerFromHome(home string) string {
	clean := filepath.Clean(home)
	const prefix = "/var/www/users/"
	if !strings.HasPrefix(clean, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(clean, prefix)
	parts := strings.Split(rest, string(filepath.Separator))
	if len(parts) == 0 {
		return ""
	}
	owner := parts[0]
	if ValidateSFTPUsername(owner) != nil {
		return ""
	}
	return owner
}

// createHostingUser creates a hosting UNIX account with a private primary
// group. Owner accounts get nginx (www-data) as a member of their group so
// nginx can serve their files; extra SFTP logins join their owner's group so
// they can edit the same sites. No hosting account is placed in www-data or
// the shared sftpusers group.
func createHostingUser(username, home string) error {
	gid, err := ensurePrivateGroup(username)
	if err != nil {
		return err
	}
	out, err := exec.Command("/usr/sbin/useradd", "--system", "--no-create-home",
		"--shell", "/usr/sbin/nologin", "--gid", strconv.Itoa(gid),
		"--home-dir", home, username).CombinedOutput()
	if err != nil {
		return fmt.Errorf("useradd %s: %w: %s", username, err, strings.TrimSpace(string(out)))
	}
	if ownsAccountHome(username, home) {
		if err := addUserToGroup("www-data", username); err != nil {
			return err
		}
		return nil
	}
	if owner := ownerFromHome(home); owner != "" {
		if _, err := ensurePrivateGroup(owner); err != nil {
			return err
		}
		if err := addUserToGroup(username, owner); err != nil {
			return err
		}
	}
	return nil
}

// hardenSitePoolPermissions tightens FPM pool configs left by older versions.
// Site pools contain decoded DB_* credentials and were root:www-data 0640;
// nginx/site processes must not be able to read them, so every helper start
// ensures root:root 0600 for base200-*.conf except the panel pool.
func hardenSitePoolPermissions() error {
	return hardenSitePoolGlob("/etc/php/*/fpm/pool.d/base200-*.conf")
}

// chownPoolFile is a variable so tests running without root can stub ownership changes.
var chownPoolFile = os.Chown

func hardenSitePoolGlob(pattern string) error {
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return err
	}
	var errs []string
	for _, p := range matches {
		if filepath.Base(p) == "base200-panel.conf" {
			continue
		}
		st, err := os.Lstat(p)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			errs = append(errs, fmt.Sprintf("pool config %s is not a regular file", p))
			continue
		}
		if err := chownPoolFile(p, 0, 0); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if err := os.Chmod(p, 0o600); err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("harden site pool permissions: %s", strings.Join(errs, "; "))
	}
	return nil
}

// migrateHostingIsolation is a one-time idempotent upgrade for installs that
// already created hosting accounts in the shared sftpusers/www-data groups.
// It gives every account a private primary group, moves site trees to that
// group with the site root no longer traversable by other tenants, and leaves
// a marker so later helper restarts do not walk large site trees again.
func (s *Server) migrateHostingIsolation() error {
	if _, err := os.Stat(hostingIsolationMarker); err == nil {
		return nil
	}
	raw, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return err
	}
	var errs []string
	record := func(err error) {
		if err != nil {
			errs = append(errs, err.Error())
		}
	}
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 7 {
			continue
		}
		username, gidRaw, home := fields[0], fields[3], fields[5]
		if !strings.HasPrefix(filepath.Clean(home), "/var/www/users/") || ValidateSFTPUsername(username) != nil {
			continue
		}
		gid, _ := strconv.Atoi(gidRaw)
		groupGID, groupErr := ensurePrivateGroup(username)
		if groupErr != nil {
			record(groupErr)
			continue
		}
		if gid != groupGID {
			if out, err := exec.Command("/usr/sbin/usermod", "-g", username, username).CombinedOutput(); err != nil {
				record(fmt.Errorf("usermod -g %s: %w: %s", username, err, strings.TrimSpace(string(out))))
				continue
			}
		}
		removeUserFromGroup(username, "www-data")
		removeUserFromGroup(username, "sftpusers")
		if ownsAccountHome(username, home) {
			record(addUserToGroup("www-data", username))
			record(s.migrateOwnerSiteTrees(username, home))
			continue
		}
		if owner := ownerFromHome(home); owner != "" {
			if _, err := ensurePrivateGroup(owner); err != nil {
				record(err)
				continue
			}
			record(addUserToGroup(username, owner))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("hosting isolation migration: %s", strings.Join(errs, "; "))
	}
	if err := os.WriteFile(hostingIsolationMarker, []byte("1\n"), 0o600); err != nil {
		return err
	}
	return nil
}

func (s *Server) migrateOwnerSiteTrees(username, home string) error {
	u, err := user.Lookup(username)
	if err != nil {
		return err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("invalid uid/gid for %s", username)
	}
	sitesDir := filepath.Join(home, "sites")
	entries, err := os.ReadDir(sitesDir)
	if err == nil {
		for _, entry := range entries {
			sitePath := filepath.Join(sitesDir, entry.Name())
			st, statErr := os.Lstat(sitePath)
			if statErr != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if err := chownTree(sitePath, uid, gid); err != nil {
				return err
			}
			if err := os.Chmod(sitePath, 0o770); err != nil {
				return err
			}
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	uploads := filepath.Join(home, "uploads")
	if st, statErr := os.Lstat(uploads); statErr == nil && st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
		return chownTree(uploads, uid, gid)
	}
	return nil
}

func chownTree(root string, uid, gid int) error {
	return filepath.Walk(root, func(p string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil
		}
		return os.Chown(p, uid, gid)
	})
}
