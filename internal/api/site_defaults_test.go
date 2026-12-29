package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

func TestNewSiteIsActiveByDefaultAndHonoursExplicitFalse(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	owner := env.clientOwner(t)

	code, data := env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "active-by-default", "domain": "active.example.com", "preset_key": "symfony7",
		"owner_ids": owner,
	})
	if code != http.StatusCreated {
		t.Fatalf("create site = %d %s", code, data)
	}
	var created struct {
		IsActive bool `json:"is_active"`
	}
	if err := json.Unmarshal(data, &created); err != nil || !created.IsActive {
		t.Fatalf("new site must be active: %s (%v)", data, err)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "inactive-on-create", "domain": "inactive.example.com", "preset_key": "symfony7",
		"owner_ids": owner, "is_active": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("create inactive site = %d %s", code, data)
	}
	var inactive struct {
		IsActive bool `json:"is_active"`
	}
	if err := json.Unmarshal(data, &inactive); err != nil || inactive.IsActive {
		t.Fatalf("explicit is_active=false must be stored: %s (%v)", data, err)
	}
}

func TestSiteTransferMovesFilesAndRelatedData(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	ctx := context.Background()
	if err := env.store.SetServiceInstalled(ctx, "postgresql", true); err != nil {
		t.Fatal(err)
	}
	createUser := func(name string) int64 {
		code, data := env.request(t, http.MethodPost, "/api/v1/users", "", map[string]any{
			"username": name, "password": "owner-password", "role": "user", "email": name + "@example.com",
		})
		if code != http.StatusCreated {
			t.Fatalf("create user %s = %d %s", name, code, data)
		}
		var out struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(data, &out); err != nil || out.ID == 0 {
			t.Fatalf("user response: %s (%v)", data, err)
		}
		return out.ID
	}
	oldOwner := createUser("first-owner")
	newOwner := createUser("second-owner")

	code, data := env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "transfer-site", "domain": "transfer.example.com", "preset_key": "symfony7",
		"owner_ids": []int64{oldOwner},
	})
	if code != http.StatusCreated {
		t.Fatalf("create site = %d %s", code, data)
	}
	var site struct {
		ID   int64  `json:"id"`
		Root string `json:"root"`
	}
	if err := json.Unmarshal(data, &site); err != nil || site.ID == 0 {
		t.Fatalf("site response: %s (%v)", data, err)
	}
	wantOldRoot := "/var/www/users/first-owner/sites/transfer-site"
	wantNewRoot := "/var/www/users/second-owner/sites/transfer-site"
	if site.Root != wantOldRoot {
		t.Fatalf("initial root = %q, want %q", site.Root, wantOldRoot)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/databases", "", map[string]any{
		"name": "transfer_db", "engine": "postgresql", "owner_id": oldOwner,
	})
	if code != http.StatusCreated {
		t.Fatalf("create database = %d %s", code, data)
	}
	var db struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &db); err != nil || db.ID == 0 {
		t.Fatalf("database response: %s (%v)", data, err)
	}
	if code, data = env.request(t, http.MethodPut, "/api/v1/sites/"+itoa(site.ID)+"/databases", "", []int64{db.ID}); code != http.StatusOK {
		t.Fatalf("bind database = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/cron", "", map[string]any{
		"user_id": oldOwner, "site_id": site.ID, "schedule": "*/5 * * * *", "command": "echo ok",
	})
	if code != http.StatusCreated {
		t.Fatalf("create cron = %d %s", code, data)
	}
	var cron struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(data, &cron)

	code, data = env.request(t, http.MethodPatch, "/api/v1/sites/"+itoa(site.ID), "", map[string]any{
		"owner_ids": []int64{newOwner},
	})
	if code != http.StatusOK {
		t.Fatalf("transfer site = %d %s", code, data)
	}
	var moved struct {
		Root     string  `json:"root"`
		OwnerIDs []int64 `json:"owner_ids"`
	}
	if err := json.Unmarshal(data, &moved); err != nil {
		t.Fatal(err)
	}
	if moved.Root != wantNewRoot {
		t.Fatalf("transferred root = %q, want %q", moved.Root, wantNewRoot)
	}
	if len(moved.OwnerIDs) != 1 || moved.OwnerIDs[0] != newOwner {
		t.Fatalf("transferred owners = %v", moved.OwnerIDs)
	}
	if len(env.helper.movedSites) != 1 || env.helper.movedSites[0] != wantOldRoot+"->"+wantNewRoot+" (second-owner)" {
		t.Fatalf("move calls = %v", env.helper.movedSites)
	}
	storedDB, err := env.store.GetDatabaseByID(ctx, db.ID)
	if err != nil || storedDB.OwnerID != newOwner {
		t.Fatalf("database owner = %+v, err=%v", storedDB, err)
	}
	storedCron, err := env.store.GetCronJob(ctx, cron.ID)
	if err != nil || storedCron.UserID != newOwner {
		t.Fatalf("cron owner = %+v, err=%v", storedCron, err)
	}
}
