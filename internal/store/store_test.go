package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/auth"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestUserCRUD(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, err := st.CreateUser(ctx, "admin", "admin@example.com", hash, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if !u.IsActive || u.Role != "admin" {
		t.Fatalf("unexpected user: %+v", u)
	}
	if _, err := st.CreateUser(ctx, "admin", "", hash, "user"); err == nil {
		t.Fatal("duplicate username must fail")
	}
	got, err := st.GetUserByUsername(ctx, "admin")
	if err != nil || got.ID != u.ID {
		t.Fatalf("get by username: %+v %v", got, err)
	}
	if _, err := st.GetUserByID(ctx, 9999); err != ErrNotFound {
		t.Fatalf("missing user error = %v", err)
	}
	if err := st.UpdateUser(ctx, u.ID, "new@example.com", "user", false); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetUserByID(ctx, u.ID)
	if got.Email != "new@example.com" || got.Role != "user" || got.IsActive {
		t.Fatalf("update failed: %+v", got)
	}
	if n, _ := st.CountActiveAdmins(ctx); n != 0 {
		t.Fatalf("admins = %d", n)
	}
	if err := st.UpdateUserPassword(ctx, u.ID, hash); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteUser(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if users, _ := st.ListUsers(ctx); len(users) != 0 {
		t.Fatalf("users = %d", len(users))
	}
}

func TestTokens(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	hash, _ := auth.HashPassword("password123")
	u, _ := st.CreateUser(ctx, "alice", "", hash, "user")

	plain, tokenHash, _ := auth.NewToken()
	tok, err := st.CreateToken(ctx, u.ID, "test", tokenHash, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	gotUser, gotTok, err := st.AuthenticateToken(ctx, auth.HashToken(plain))
	if err != nil || gotUser.ID != u.ID || gotTok.ID != tok.ID {
		t.Fatalf("authenticate: %+v %+v %v", gotUser, gotTok, err)
	}
	if _, _, err := st.AuthenticateToken(ctx, auth.HashToken("wrong")); err != ErrNotFound {
		t.Fatalf("wrong token error = %v", err)
	}
	if err := st.RevokeToken(ctx, tok.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateToken(ctx, tokenHash); err != ErrNotFound {
		t.Fatalf("revoked token error = %v", err)
	}

	expiredHash := auth.HashToken("expired-token")
	if _, err := st.CreateToken(ctx, u.ID, "expired", expiredHash, -time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateToken(ctx, expiredHash); err != ErrNotFound {
		t.Fatalf("expired token error = %v", err)
	}

	active, _ := st.CreateToken(ctx, u.ID, "active", auth.HashToken("active-token"), time.Hour)
	if err := st.RevokeAllTokens(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.AuthenticateToken(ctx, auth.HashToken("active-token")); err != ErrNotFound {
		t.Fatalf("revoked-all token error = %v", err)
	}
	tokens, err := st.ListTokens(ctx, u.ID)
	if err != nil || len(tokens) != 3 {
		t.Fatalf("tokens = %+v err=%v", tokens, err)
	}
	_ = active
}

func TestAuditAndJobs(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	if err := st.AddAudit(ctx, "admin", "user.create", "user:bob", "127.0.0.1", `{"id":2}`); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListAudit(ctx, 10, 0)
	if err != nil || len(events) != 1 || events[0].Actor != "admin" {
		t.Fatalf("audit = %+v err=%v", events, err)
	}

	j, err := st.CreateJob(ctx, "system.echo", `{"a":1}`, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if j.Status != "queued" {
		t.Fatalf("job = %+v", j)
	}
	if err := st.SetJobStatus(ctx, j.ID, "running", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := st.SetJobStatus(ctx, j.ID, "done", "ok", ""); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetJob(ctx, j.ID)
	if err != nil || got.Status != "done" || got.Result != "ok" || got.StartedAt == nil || got.FinishedAt == nil {
		t.Fatalf("job = %+v err=%v", got, err)
	}
	if ids, _ := st.QueuedJobIDs(ctx); len(ids) != 0 {
		t.Fatalf("queued = %v", ids)
	}
}
