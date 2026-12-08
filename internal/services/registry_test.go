package services

import (
	"strings"
	"testing"

	"github.com/dmitrymenshikov/base200/internal/store"
)

func TestRegistryAndRender(t *testing.T) {
	all := All()
	if len(all) != 4 {
		t.Fatalf("services = %d", len(all))
	}
	for _, want := range []string{"redis", "memcached", "postgresql", "mysql"} {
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
}
