package services

import (
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func TestRegistryAndRender(t *testing.T) {
	all := All()
	if len(all) != 5 {
		t.Fatalf("services = %d", len(all))
	}
	for _, want := range []string{"redis", "rabbitmq", "memcached", "postgresql", "mysql"} {
		if _, ok := Get(want); !ok {
			t.Fatalf("%s missing", want)
		}
	}
	def, _ := Get("redis")
	svc := &store.Service{Name: "redis", Port: 6380, MemoryMB: 512, Bind: "127.0.0.1"}
	config, err := RenderConfig(def, svc)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"port 6380", "maxmemory 512mb", "bind 127.0.0.1"} {
		if !strings.Contains(config, want) {
			t.Errorf("config missing %q:\n%s", want, config)
		}
	}
	svc.Password = "s3cretpass"
	withPass, err := RenderConfig(def, svc)
	if err != nil || !strings.Contains(withPass, "requirepass s3cretpass") {
		t.Fatalf("redis password config = %q (%v)", withPass, err)
	}
	rabbit, ok := Get("rabbitmq")
	if !ok {
		t.Fatal("rabbitmq missing")
	}
	rabbitCfg, err := RenderConfig(rabbit, &store.Service{Name: "rabbitmq", Port: 5673, MemoryMB: 384, Bind: "127.0.0.1"})
	if err != nil || !strings.Contains(rabbitCfg, "listeners.tcp.default = 127.0.0.1:5673") {
		t.Fatalf("rabbitmq config = %q (%v)", rabbitCfg, err)
	}
}
