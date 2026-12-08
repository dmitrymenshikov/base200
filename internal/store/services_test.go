package store

import (
	"context"
	"testing"
)

func TestServices(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	if err := st.EnsureService(ctx, Service{Name: "redis", Package: "redis-server",
		Unit: "redis-server", Port: 6379, MemoryMB: 256, Bind: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	if err := st.EnsureService(ctx, Service{Name: "redis", Package: "redis-server"}); err != nil {
		t.Fatal("seed must be idempotent:", err)
	}
	if err := st.SetServiceInstalled(ctx, "redis", true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetServiceActive(ctx, "redis", true); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateServiceConfig(ctx, "redis", 6380, 512, "localhost", "port 6380\n"); err != nil {
		t.Fatal(err)
	}
	svc, err := st.GetService(ctx, "redis")
	if err != nil || !svc.Installed || !svc.Active || svc.Port != 6380 || svc.MemoryMB != 512 {
		t.Fatalf("service = %+v err=%v", svc, err)
	}
	if list, _ := st.ListServices(ctx); len(list) != 1 {
		t.Fatalf("list = %+v", list)
	}
}
