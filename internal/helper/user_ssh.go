package helper

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// configureUserSSH toggles shell access for an existing panel UNIX account and
// maintains its authorized_keys. The caller cannot choose an arbitrary account:
// the account must exist and its passwd home must be the /var/www home that was
// passed in, which excludes root and service accounts.
func configureUserSSH(username, home, password, publicKey string, sshAccess, clearKey bool) error {
	if err := ValidateSFTPUsername(username); err != nil {
		return err
	}
	u, err := user.Lookup(username)
	if err != nil {
		return fmt.Errorf("system user %s not found", username)
	}
	wantHome := filepath.Clean(home)
	if err := ValidatePath(wantHome); err != nil ||
		!strings.HasPrefix(wantHome, "/var/www/users/") ||
		!ownsAccountHome(username, wantHome) ||
		filepath.Clean(u.HomeDir) != wantHome {
		return fmt.Errorf("home does not match the system account")
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)

	if password != "" {
		if len(password) < 8 || len(password) > 200 ||
			strings.ContainsAny(password, ":\r\n\x00") {
			return fmt.Errorf("invalid password")
		}
		cmd := exec.Command("/usr/sbin/chpasswd")
		cmd.Stdin = strings.NewReader(username + ":" + password + "\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("set password: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}

	shell := "/usr/sbin/nologin"
	if sshAccess {
		shell = "/bin/bash"
	}
	if out, err := exec.Command("/usr/sbin/usermod", "--shell", shell, username).CombinedOutput(); err != nil {
		return fmt.Errorf("set shell: %w: %s", err, strings.TrimSpace(string(out)))
	}

	sshDir := filepath.Join(wantHome, ".ssh")
	keyPath := filepath.Join(sshDir, "authorized_keys")
	switch {
	case clearKey:
		if st, err := os.Lstat(sshDir); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("refusing symlinked SSH directory %s", sshDir)
		}
		if err := os.Remove(keyPath); err != nil && !os.IsNotExist(err) {
			return err
		}
	case publicKey != "":
		if err := validateSSHPublicKey(publicKey); err != nil {
			return err
		}
		if err := ensureSSHDir(sshDir, uid, gid); err != nil {
			return err
		}
		if err := writeAuthorizedKeyFile(keyPath, publicKey, uid, gid, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// ensureSSHDir creates or repairs ~/.ssh without following symlinks. The home
// itself is root-owned; the .ssh directory may already be user-owned from an
// earlier key setup, so an attacker could replace entries inside it.
func ensureSSHDir(dir string, uid, gid int) error {
	st, err := os.Lstat(dir)
	switch {
	case os.IsNotExist(err):
		if err := os.Mkdir(dir, 0o700); err != nil {
			return err
		}
	case err != nil:
		return err
	case st.Mode()&os.ModeSymlink != 0 || !st.IsDir():
		return fmt.Errorf("refusing non-directory SSH path %s", dir)
	}
	if err := os.Chown(dir, uid, gid); err != nil {
		return err
	}
	return os.Chmod(dir, 0o700)
}

// writeAuthorizedKeyFile replaces a key atomically, refusing a symlink at the
// destination. os.WriteFile would follow authorized_keys -> /root/.bashrc and
// let a site user turn the next root helper write into arbitrary root file
// overwrite.
func writeAuthorizedKeyFile(keyPath, publicKey string, uid, gid int, mode os.FileMode) error {
	if st, err := os.Lstat(keyPath); err == nil && st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlinked authorized_keys %s", keyPath)
	} else if err != nil && !os.IsNotExist(err) {
		return err
	}
	return atomicWrite(keyPath, []byte(strings.TrimSpace(publicKey)+"\n"), mode, uid, gid)
}

func validateSSHPublicKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 4096 || strings.ContainsAny(key, "\r\n\x00") {
		return fmt.Errorf("invalid SSH public key")
	}
	for _, prefix := range []string{"ssh-", "ecdsa-", "sk-ssh-", "sk-ecdsa-"} {
		if strings.HasPrefix(key, prefix) {
			return nil
		}
	}
	return fmt.Errorf("invalid SSH public key: expected ssh-rsa, ssh-ed25519 or ecdsa key")
}

// SFTPKeysDir holds authorized_keys files for extra SFTP logins. Those logins
// are chrooted into the owner's home, so their keys cannot live in that home:
// every extra account would share (and could authenticate with) the owner's
// ~/.ssh/authorized_keys. sshd reads the per-login file instead.
const SFTPKeysDir = "/var/www/users/.sftp-keys"

// sftpAuthorizedKeysPath returns where the key for this account belongs. A
// panel owner's account (home basename == login) uses the normal ~/.ssh file;
// extra logins get a dedicated root-owned file outside the chroot.
func sftpAuthorizedKeysPath(username, home string) (string, bool) {
	cleanHome := filepath.Clean(home)
	if filepath.Base(cleanHome) == username {
		return filepath.Join(cleanHome, ".ssh", "authorized_keys"), false
	}
	return filepath.Join(SFTPKeysDir, username), true
}

// writeSFTPAuthorizedKey writes or removes the key file, creating the shared
// key directory for extra logins. Missing/empty key removes the file.
func writeSFTPAuthorizedKey(username, home, publicKey string, clear bool) error {
	keyPath, shared := sftpAuthorizedKeysPath(username, home)
	if clear || strings.TrimSpace(publicKey) == "" {
		if err := os.Remove(keyPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if err := validateSSHPublicKey(publicKey); err != nil {
		return err
	}
	if shared {
		if err := os.MkdirAll(SFTPKeysDir, 0o755); err != nil {
			return err
		}
		st, err := os.Lstat(SFTPKeysDir)
		if err != nil || st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
			return fmt.Errorf("invalid SFTP keys directory %s", SFTPKeysDir)
		}
		_ = os.Chown(SFTPKeysDir, 0, 0)
		_ = os.Chmod(SFTPKeysDir, 0o755)
		if err := writeAuthorizedKeyFile(keyPath, publicKey, 0, 0, 0o644); err != nil {
			return err
		}
		return nil
	}
	u, err := user.Lookup(username)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	dir := filepath.Dir(keyPath)
	if err := ensureSSHDir(dir, uid, gid); err != nil {
		return err
	}
	return writeAuthorizedKeyFile(keyPath, publicKey, uid, gid, 0o600)
}

// removeSFTPAuthorizedKey deletes the per-login key file on account removal.
func removeSFTPAuthorizedKey(username, home string) {
	keyPath, shared := sftpAuthorizedKeysPath(username, home)
	if shared {
		_ = os.Remove(keyPath)
	}
}

// /var/www/users/<username>. Legacy b2s-* SFTP logins share the owner's home
// and must never delete it.
func ownsAccountHome(username, home string) bool {
	return filepath.Base(filepath.Clean(home)) == username
}

// deleteUnixUser removes the UNIX account even when it is still busy. userdel
// refuses to touch an account used by a running process (an open SFTP session,
// a php-fpm worker); terminate those processes first and use --force so a
// leftover process cannot leave the account half-deleted.
func deleteUnixUser(username string) error {
	_ = exec.Command("/usr/bin/pkill", "-TERM", "-u", username).Run()
	for i := 0; i < 15; i++ {
		if err := exec.Command("/usr/bin/pgrep", "-u", username).Run(); err != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = exec.Command("/usr/bin/pkill", "-KILL", "-u", username).Run()
	out, err := exec.Command("/usr/sbin/userdel", "--force", username).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if strings.Contains(msg, "does not exist") {
			return nil
		}
		return fmt.Errorf("userdel: %s", msg)
	}
	return nil
}
