package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestS12DatabasesAndUsers(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	token := env.login(t, "admin", "admin-password")
	if err := env.store.SetServiceInstalled(context.Background(), "postgresql", true); err != nil {
		t.Fatal(err)
	}

	code, data := env.request(t, http.MethodPost, "/api/v1/databases", token, map[string]any{
		"name": "site_db", "engine": "postgresql",
	})
	if code != http.StatusCreated {
		t.Fatalf("create database = %d %s", code, data)
	}
	var db struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(data, &db); err != nil || db.ID == 0 {
		t.Fatalf("database response: %s (%v)", data, err)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/databases/"+itoa(db.ID)+"/users", token, map[string]string{
		"username": "site_user", "password": "strong-password",
	})
	if code != http.StatusCreated {
		t.Fatalf("create db user = %d %s", code, data)
	}
	if !strings.Contains(string(data), `"password":"strong-password"`) {
		t.Fatalf("plaintext password must be returned once: %s", data)
	}
	if strings.Contains(string(data), "password_enc") {
		t.Fatalf("encrypted password leaked: %s", data)
	}

	// The panel edit form loads one user by name before it can PATCH:
	// without a GET handler every "Изменить" opened a 404 page.
	code, data = env.request(t, http.MethodGet, "/api/v1/databases/"+itoa(db.ID)+"/users/site_user", token, nil)
	if code != http.StatusOK || !strings.Contains(string(data), `"username":"site_user"`) {
		t.Fatalf("get db user = %d %s", code, data)
	}
	if strings.Contains(string(data), "password") {
		t.Fatalf("password must not be returned on read: %s", data)
	}
	if code, _ = env.request(t, http.MethodGet, "/api/v1/databases/"+itoa(db.ID)+"/users/missing", token, nil); code != http.StatusNotFound {
		t.Fatalf("missing db user = %d", code)
	}

	// Access level is editable without touching the stored password.
	code, data = env.request(t, http.MethodPatch, "/api/v1/databases/"+itoa(db.ID)+"/users/site_user", token, map[string]string{"privileges": "read"})
	if code != http.StatusOK || !strings.Contains(string(data), `"privileges":"read"`) {
		t.Fatalf("update db user = %d %s", code, data)
	}

	// A server account is global: a second DB user with the same name would
	// reuse the existing MySQL account and keep its old password.
	if code, data = env.request(t, http.MethodPost, "/api/v1/databases/"+itoa(db.ID)+"/users", token, map[string]string{
		"username": "site_user", "password": "another-password",
	}); code != http.StatusConflict {
		t.Fatalf("duplicate db user = %d %s", code, data)
	}

	code, data = env.request(t, http.MethodGet, "/api/v1/databases", token, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "site_db") {
		t.Fatalf("list databases = %d %s", code, data)
	}

	// The encrypted credential must be decryptable by the core cipher.
	stored, err := env.store.GetDBUser(context.Background(), db.ID, "site_user")
	if err != nil || stored.PasswordEnc == "" {
		t.Fatalf("stored db user: %v %+v", err, stored)
	}
	plain, err := env.server.secrets.Decrypt(stored.PasswordEnc)
	if err != nil || plain != "strong-password" {
		t.Fatalf("decrypted password = %q (%v)", plain, err)
	}

	if code, _ := env.request(t, http.MethodDelete, "/api/v1/databases/"+itoa(db.ID)+"/users/site_user", token, nil); code != http.StatusNoContent {
		t.Fatalf("delete db user = %d", code)
	}
	if code, _ := env.request(t, http.MethodDelete, "/api/v1/databases/"+itoa(db.ID), token, nil); code != http.StatusNoContent {
		t.Fatalf("delete database = %d", code)
	}
}

func TestS12MySQLDatabase(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	token := env.login(t, "admin", "admin-password")
	if err := env.store.SetServiceInstalled(context.Background(), "mysql", true); err != nil {
		t.Fatal(err)
	}

	code, data := env.request(t, http.MethodPost, "/api/v1/databases", token, map[string]any{
		"name": "mysql_db", "engine": "mysql", "owner_id": 1,
	})
	if code != http.StatusCreated {
		t.Fatalf("create mysql database = %d %s", code, data)
	}
	if !strings.Contains(string(data), `"engine":"mysql"`) {
		t.Fatalf("engine not persisted: %s", data)
	}

	// Unknown engines are rejected early instead of reaching the helper.
	if code, data = env.request(t, http.MethodPost, "/api/v1/databases", token, map[string]any{
		"name": "oracle_db", "engine": "oracle",
	}); code != http.StatusBadRequest {
		t.Fatalf("unknown engine = %d %s", code, data)
	}
}

func TestS12SiteOwnersBasicAuthRedirects(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	token := env.login(t, "admin", "admin-password")

	code, data := env.request(t, http.MethodPost, "/api/v1/users", token, map[string]string{
		"username": "owner", "password": "owner-password", "role": "user", "email": "owner@example.com",
	})
	if code != http.StatusCreated {
		t.Fatalf("create owner = %d %s", code, data)
	}
	var user struct {
		ID         int64  `json:"id"`
		SystemUser string `json:"system_user"`
	}
	_ = json.Unmarshal(data, &user)
	if user.SystemUser != "owner" {
		t.Fatalf("system user not returned: %s", data)
	}
	if su, err := env.store.GetSystemUser(context.Background(), user.ID); err != nil || su.Username != user.SystemUser {
		t.Fatalf("stored system user: %v %+v", err, su)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/sites", token, map[string]any{
		"name": "demo-site", "domain": "demo.example.com", "preset_key": "symfony7",
		"php_version": "8.4", "owner_ids": []int64{user.ID},
	})
	if code != http.StatusCreated {
		t.Fatalf("create site = %d %s", code, data)
	}
	var site struct {
		ID       int64   `json:"id"`
		OwnerIDs []int64 `json:"owner_ids"`
	}
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatal(err)
	}
	if len(site.OwnerIDs) != 1 || site.OwnerIDs[0] != user.ID {
		t.Fatalf("owner_ids = %v", site.OwnerIDs)
	}

	path := "/api/v1/sites/" + itoa(site.ID)
	code, data = env.request(t, http.MethodPost, path+"/basic-auth", token, map[string]string{
		"username": "editor", "password": "secret123",
	})
	if code != http.StatusCreated {
		t.Fatalf("create basic auth user = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodGet, path+"/basic-auth", token, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "editor") {
		t.Fatalf("list basic auth = %d %s", code, data)
	}

	code, data = env.request(t, http.MethodPost, path+"/redirects", token, map[string]any{
		"source": "/old", "target": "https://example.com/new", "code": 301, "enabled": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create redirect = %d %s", code, data)
	}
	var rule struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(data, &rule)
	code, data = env.request(t, http.MethodPatch, "/api/v1/redirects/"+itoa(rule.ID), token, map[string]any{
		"code": 302,
	})
	if code != http.StatusOK || !strings.Contains(string(data), `"code":302`) {
		t.Fatalf("update redirect = %d %s", code, data)
	}

	// A client only sees sites assigned to them.
	userToken := env.login(t, "owner", "owner-password")
	code, data = env.request(t, http.MethodGet, "/api/v1/sites", userToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "demo-site") {
		t.Fatalf("owned site list = %d %s", code, data)
	}
}

func TestS12TokensAndCronEdit(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	token := env.login(t, "admin", "admin-password")

	code, data := env.request(t, http.MethodGet, "/api/v1/users/1/tokens", token, nil)
	if code != http.StatusOK {
		t.Fatalf("list tokens = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/users/1/tokens", token, map[string]any{
		"name": "panel", "ttl_hours": 48,
	})
	if code != http.StatusCreated || !strings.Contains(string(data), `"plain"`) {
		t.Fatalf("create token = %d %s", code, data)
	}
	var out struct {
		Token struct {
			ID int64 `json:"id"`
		} `json:"token"`
	}
	_ = json.Unmarshal(data, &out)
	if out.Token.ID == 0 {
		t.Fatalf("token id missing: %s", data)
	}
	if code, _ := env.request(t, http.MethodDelete, "/api/v1/tokens/"+itoa(out.Token.ID), token, nil); code != http.StatusNoContent {
		t.Fatalf("revoke token = %d", code)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/cron", token, map[string]any{
		"user_id": 1, "schedule": "*/5 * * * *", "command": "echo ok",
	})
	if code != http.StatusCreated {
		t.Fatalf("create cron = %d %s", code, data)
	}
	var job struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(data, &job)
	code, data = env.request(t, http.MethodPatch, "/api/v1/cron/"+itoa(job.ID), token, map[string]any{
		"schedule": "0 * * * *", "enabled": false,
	})
	if code != http.StatusOK || !strings.Contains(string(data), `"enabled":false`) {
		t.Fatalf("edit cron = %d %s", code, data)
	}
}

func TestSiteHasExactlyOneOwner(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	token := env.login(t, "admin", "admin-password")

	createUser := func(name string) int64 {
		code, data := env.request(t, http.MethodPost, "/api/v1/users", token, map[string]string{
			"username": name, "password": "owner-password", "role": "user", "email": name + "@example.com",
		})
		if code != http.StatusCreated {
			t.Fatalf("create %s = %d %s", name, code, data)
		}
		var user struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(data, &user); err != nil || user.ID == 0 {
			t.Fatalf("user response: %s (%v)", data, err)
		}
		return user.ID
	}
	first := createUser("first-owner")
	second := createUser("second-owner")

	// Two owners on create are rejected: the site directory can only live in
	// one user's home and be chowned to that user.
	code, data := env.request(t, http.MethodPost, "/api/v1/sites", token, map[string]any{
		"name": "multi-owner", "domain": "multi.example.com", "preset_key": "symfony7",
		"owner_ids": []int64{first, second},
	})
	if code != http.StatusBadRequest {
		t.Fatalf("create with two owners = %d %s", code, data)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/sites", token, map[string]any{
		"name": "single-owner", "domain": "single.example.com", "preset_key": "symfony7",
		"owner_ids": []int64{first},
	})
	if code != http.StatusCreated {
		t.Fatalf("create with one owner = %d %s", code, data)
	}
	var site struct {
		ID       int64   `json:"id"`
		OwnerIDs []int64 `json:"owner_ids"`
	}
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatal(err)
	}

	path := "/api/v1/sites/" + itoa(site.ID)
	for _, ids := range [][]int64{{first, second}, {}} {
		code, data = env.request(t, http.MethodPatch, path, token, map[string]any{"owner_ids": ids})
		if code != http.StatusBadRequest {
			t.Fatalf("update with %d owners = %d %s", len(ids), code, data)
		}
	}
	code, data = env.request(t, http.MethodPatch, path, token, map[string]any{"owner_ids": []int64{second}})
	if code != http.StatusOK {
		t.Fatalf("update to another single owner = %d %s", code, data)
	}
	owners, err := env.store.SiteOwnerIDs(context.Background(), site.ID)
	if err != nil || len(owners) != 1 || owners[0] != second {
		t.Fatalf("stored owners = %v (%v)", owners, err)
	}
}
