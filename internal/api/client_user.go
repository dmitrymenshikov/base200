package api

import (
	"encoding/json"
	"net/http"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// CreateUserFull creates a panel account together with its UNIX/SFTP account.
// The plaintext SFTP password is returned only by this call. unixLogin may be
// empty: the core then uses the panel username.
func (c *Client) CreateUserFull(username, email, password, role, unixLogin string) (*store.User, string, error) {
	body := map[string]string{
		"username": username, "email": email, "password": password, "role": role,
	}
	if unixLogin != "" {
		body["unix_login"] = unixLogin
	}
	data, err := c.request(http.MethodPost, "/api/v1/users", body)
	if err != nil {
		return nil, "", err
	}
	var out struct {
		store.User
		SFTPPassword string `json:"sftp_password"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, "", err
	}
	return &out.User, out.SFTPPassword, nil
}
