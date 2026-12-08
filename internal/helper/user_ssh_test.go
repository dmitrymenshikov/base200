package helper

import "testing"

func TestConfigureUserSSHRejectsForeignUser(t *testing.T) {
	if err := configureUserSSH("root", "/root", "", "", true, false); err == nil {
		t.Fatal("root must not be configurable through the panel")
	}
	if err := configureUserSSH("b2u-test", "/etc", "", "", true, false); err == nil {
		t.Fatal("home outside /var/www must be rejected")
	}
}

func TestValidateSSHPublicKey(t *testing.T) {
	valid := []string{
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest admin@example",
		"ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ test@example",
		"ecdsa-sha2-nistp256 AAAAE2VjZHNhLXNoYTItbmlzdHAyNTYAAAAI test@example",
	}
	for _, key := range valid {
		if err := validateSSHPublicKey(key); err != nil {
			t.Errorf("valid key rejected: %v", err)
		}
	}
	invalid := []string{
		"",
		"not-a-key",
		"ssh-ed25519 AAAA\nssh-rsa BBBB",
		"ssh-ed25519 " + string(make([]byte, 5000)),
	}
	for _, key := range invalid {
		if err := validateSSHPublicKey(key); err == nil {
			t.Errorf("invalid key accepted: %.40q", key)
		}
	}
}

func TestPanelOwnerHomeRemoval(t *testing.T) {
	if !ownsAccountHome("b2u-client", "/var/www/users/b2u-client") {
		t.Fatal("panel owner account must remove its home on delete")
	}
	if !ownsAccountHome("client", "/var/www/users/client") {
		t.Fatal("plain login must remove its own home on delete")
	}
	if ownsAccountHome("b2s-client", "/var/www/users/b2u-client") {
		t.Fatal("additional SFTP account must never remove the owner's home")
	}
}
