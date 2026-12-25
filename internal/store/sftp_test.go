package store

import (
	"context"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/auth"
)

func TestUserSitesAndSFTP(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, err := st.CreateUser(ctx, "bob", "", hash, "user")
	if err != nil {
		t.Fatal(err)
	}
	_, err = st.CreatePreset(ctx, "symfony7", "Symfony 7", "", "php", "7.x", "server {}", "", true, 0)
	if err != nil {
		t.Fatal(err)
	}
	s1, err := st.CreateSite(ctx, "demo", "demo.local", nil, "/var/www/demo", "symfony7", "8.4", "index.php", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := st.CreateSite(ctx, "other", "other.local", nil, "/var/www/other", "symfony7", "8.4", "index.php", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetUserSites(ctx, u.ID, []int64{s1.ID}); err != nil {
		t.Fatal(err)
	}
	ids, err := st.UserSiteIDs(ctx, u.ID)
	if err != nil || len(ids) != 1 || ids[0] != s1.ID {
		t.Fatalf("sites = %v err=%v", ids, err)
	}
	if ok, _ := st.UserOwnsSite(ctx, u.ID, s1.ID); !ok {
		t.Fatal("ownership missing")
	}
	if ok, _ := st.UserOwnsSite(ctx, u.ID, s2.ID); ok {
		t.Fatal("unexpected ownership")
	}
	if err := st.SetUserSites(ctx, u.ID, nil); err != nil {
		t.Fatal(err)
	}
	if ids, _ := st.UserSiteIDs(ctx, u.ID); len(ids) != 0 {
		t.Fatalf("sites after clear = %v", ids)
	}

	acc, err := st.CreateSFTPAccount(ctx, u.ID, s1.ID, "b2s-bob", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !acc.IsActive || acc.Username != "b2s-bob" {
		t.Fatalf("account = %+v", acc)
	}
	if _, err := st.CreateSFTPAccount(ctx, u.ID, s1.ID, "b2s-bob", "", true); err == nil {
		t.Fatal("duplicate username must fail")
	}
	list, _ := st.ListSFTPAccounts(ctx, u.ID)
	if len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
	if err := st.SetSFTPActive(ctx, acc.ID, false); err != nil {
		t.Fatal(err)
	}
	acc, _ = st.GetSFTPAccount(ctx, acc.ID)
	if acc.IsActive {
		t.Fatal("account still active")
	}
	if err := st.DeleteSFTPAccount(ctx, acc.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := st.ListSFTPAccounts(ctx, 0); len(list) != 0 {
		t.Fatalf("list after delete = %+v", list)
	}
	if err := st.DeleteSite(ctx, s1.ID); err != nil {
		t.Fatal(err)
	}
}
