package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func idPath(id int64) string { return strconv.FormatInt(id, 10) }

// ListDatabases returns all databases visible to the caller.
func (c *Client) ListDatabases() ([]store.Database, error) {
	data, err := c.request(http.MethodGet, "/api/v1/databases", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Database
	err = json.Unmarshal(data, &out)
	return out, err
}

// CreateDatabase stores and provisions a new logical database.
func (c *Client) CreateDatabase(name, engine string, ownerID int64) (*store.Database, error) {
	data, err := c.request(http.MethodPost, "/api/v1/databases", map[string]any{
		"name": name, "engine": engine, "owner_id": ownerID,
	})
	if err != nil {
		return nil, err
	}
	var out store.Database
	err = json.Unmarshal(data, &out)
	return &out, err
}

// DeleteDatabase removes a database and its credentials.
func (c *Client) DeleteDatabase(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/databases/"+idPath(id), nil)
	return err
}

// DumpDatabase writes a plain SQL dump under /var/lib/base200/backups and
// returns its path.
func (c *Client) DumpDatabase(id int64) (string, error) {
	data, err := c.request(http.MethodPost, "/api/v1/databases/"+idPath(id)+"/dump", map[string]any{})
	if err != nil {
		return "", err
	}
	var out struct {
		Path string `json:"path"`
	}
	err = json.Unmarshal(data, &out)
	return out.Path, err
}

// RestoreDatabase loads a SQL dump into the database. The path must point to a
// .sql file directly inside /var/lib/base200/backups; the API and the helper
// reject anything else.
func (c *Client) RestoreDatabase(id int64, path string) error {
	_, err := c.request(http.MethodPost, "/api/v1/databases/"+idPath(id)+"/restore", map[string]string{"path": path})
	return err
}

// CreateDBUser creates an engine user and returns the plaintext once.
func (c *Client) CreateDBUser(dbID int64, username, password, privileges string) (*store.DBUser, error) {
	data, err := c.request(http.MethodPost, "/api/v1/databases/"+idPath(dbID)+"/users",
		map[string]string{"username": username, "password": password, "privileges": privileges})
	if err != nil {
		return nil, err
	}
	var out store.DBUser
	err = json.Unmarshal(data, &out)
	return &out, err
}

// UpdateDBUser changes the password and/or access level of a database user.
// Empty values are ignored, so either field can be updated independently.
func (c *Client) UpdateDBUser(dbID int64, username, password, privileges string) (*store.DBUser, error) {
	data, err := c.request(http.MethodPatch,
		"/api/v1/databases/"+idPath(dbID)+"/users/"+username,
		map[string]string{"password": password, "privileges": privileges})
	if err != nil {
		return nil, err
	}
	var out store.DBUser
	err = json.Unmarshal(data, &out)
	return &out, err
}

// ListDBUsers returns database users (without plaintext passwords).
func (c *Client) ListDBUsers(dbID int64) ([]store.DBUser, error) {
	data, err := c.request(http.MethodGet, "/api/v1/databases/"+idPath(dbID)+"/users", nil)
	if err != nil {
		return nil, err
	}
	var out []store.DBUser
	err = json.Unmarshal(data, &out)
	return out, err
}

// ListSitesWithOwners returns sites enriched with owner_ids and database_ids.
func (c *Client) ListSitesWithOwners() ([]SiteView, error) {
	data, err := c.request(http.MethodGet, "/api/v1/sites", nil)
	if err != nil {
		return nil, err
	}
	var out []SiteView
	err = json.Unmarshal(data, &out)
	return out, err
}

// BasicAuthUsers returns the htpasswd entries of a site.
func (c *Client) BasicAuthUsers(siteID int64) ([]store.BasicAuthUser, error) {
	data, err := c.request(http.MethodGet, "/api/v1/sites/"+idPath(siteID)+"/basic-auth", nil)
	if err != nil {
		return nil, err
	}
	var out []store.BasicAuthUser
	err = json.Unmarshal(data, &out)
	return out, err
}

// CreateBasicAuthUser adds one htpasswd entry.
func (c *Client) CreateBasicAuthUser(siteID int64, username, password string) error {
	_, err := c.request(http.MethodPost, "/api/v1/sites/"+idPath(siteID)+"/basic-auth",
		map[string]string{"username": username, "password": password})
	return err
}

// Redirects returns the redirect rules of a site.
func (c *Client) Redirects(siteID int64) ([]store.Redirect, error) {
	data, err := c.request(http.MethodGet, "/api/v1/sites/"+idPath(siteID)+"/redirects", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Redirect
	err = json.Unmarshal(data, &out)
	return out, err
}

// CreateRedirect adds a redirect rule.
func (c *Client) CreateRedirect(siteID int64, source, target string, code int) error {
	_, err := c.request(http.MethodPost, "/api/v1/sites/"+idPath(siteID)+"/redirects", map[string]any{
		"source": source, "target": target, "code": code, "enabled": true,
	})
	return err
}

// DeleteRedirect removes a redirect rule.
func (c *Client) DeleteRedirect(id int64) error {
	_, err := c.request(http.MethodDelete, "/api/v1/redirects/"+idPath(id), nil)
	return err
}

// UserTokens returns the bearer tokens of a user.
func (c *Client) UserTokens(userID int64) ([]store.Token, error) {
	data, err := c.request(http.MethodGet, "/api/v1/users/"+idPath(userID)+"/tokens", nil)
	if err != nil {
		return nil, err
	}
	var out []store.Token
	err = json.Unmarshal(data, &out)
	return out, err
}

// CreateUserToken issues a token and returns the plaintext once.
func (c *Client) CreateUserToken(userID int64, name string, ttlHours int) (string, error) {
	data, err := c.request(http.MethodPost, "/api/v1/users/"+idPath(userID)+"/tokens", map[string]any{
		"name": name, "ttl_hours": ttlHours,
	})
	if err != nil {
		return "", err
	}
	var out struct {
		Plain string `json:"plain"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", err
	}
	if out.Plain == "" {
		return "", fmt.Errorf("token response did not contain a plaintext value")
	}
	return out.Plain, nil
}
