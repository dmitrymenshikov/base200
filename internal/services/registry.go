// Package services owns the managed-service registry and config templates.
package services

import (
	"bytes"
	"context"
	"fmt"
	"text/template"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// Definition describes one apt/systemd service managed by Base200.
type Definition struct {
	Name       string
	Package    string
	Unit       string
	ConfigPath string
	Port       int
	MemoryMB   int
	Template   string
}

// All returns the built-in registry.
func All() []Definition {
	return []Definition{
		{
			Name: "redis", Package: "redis-server", Unit: "redis-server",
			ConfigPath: "/etc/redis/redis.conf", Port: 6379, MemoryMB: 256,
			Template: `bind {{.Bind}}
port {{.Port}}
{{if .Password}}requirepass {{.Password}}
{{end}}maxmemory {{.MemoryMB}}mb
maxmemory-policy allkeys-lru
save 900 1
appendonly no
daemonize yes
supervised systemd
dir /var/lib/redis
`,
		},
		{
			Name: "rabbitmq", Package: "rabbitmq-server", Unit: "rabbitmq-server",
			ConfigPath: "/etc/rabbitmq/rabbitmq.conf", Port: 5672, MemoryMB: 256,
			Template: `# Managed by Base200
listeners.tcp.default = {{.Bind}}:{{.Port}}
vm_memory_high_watermark.absolute = {{.MemoryMB}}MiB
`,
		},
		{
			Name: "memcached", Package: "memcached", Unit: "memcached",
			ConfigPath: "/etc/memcached.conf", Port: 11211, MemoryMB: 128,
			Template: `# Managed by Base200
-l {{.Bind}}
-p {{.Port}}
-m {{.MemoryMB}}
-u memcache
`,
		},
		{
			Name: "postgresql", Package: "postgresql", Unit: "postgresql",
			ConfigPath: "/etc/postgresql/16/main/postgresql.conf", Port: 5432, MemoryMB: 256,
			Template: `# Managed by Base200
port = {{.Port}}
listen_addresses = '{{.Bind}}'
shared_buffers = {{.MemoryMB}}MB
`,
		},
		{
			Name: "mysql", Package: "mysql-server", Unit: "mysql",
			ConfigPath: "/etc/mysql/mysql.conf.d/base200.cnf", Port: 3306, MemoryMB: 512,
			Template: `# Managed by Base200
[mysqld]
port = {{.Port}}
bind-address = {{.Bind}}
innodb_buffer_pool_size = {{.MemoryMB}}M
`,
		},
	}
}

// Get returns a definition by name.
func Get(name string) (Definition, bool) {
	for _, d := range All() {
		if d.Name == name {
			return d, true
		}
	}
	return Definition{}, false
}

// Seed inserts missing registry rows.
func Seed(ctx context.Context, st *store.Store) error {
	for _, d := range All() {
		if err := st.EnsureService(ctx, store.Service{
			Name: d.Name, Package: d.Package, Unit: d.Unit,
			Port: d.Port, MemoryMB: d.MemoryMB, Bind: "127.0.0.1",
		}); err != nil {
			return fmt.Errorf("seed service %s: %w", d.Name, err)
		}
	}
	return nil
}

// RenderConfig produces the service config from stored parameters.
func RenderConfig(d Definition, svc *store.Service) (string, error) {
	t, err := template.New("service").Parse(d.Template)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, svc); err != nil {
		return "", err
	}
	return buf.String(), nil
}
