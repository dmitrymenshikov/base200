package store

import (
	"context"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/metrics"
)

func TestSystemEventsPersistence(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 1, 10, 0, 0, 123456789, time.UTC)

	cpu := metrics.Event{
		Time: base, Level: "warning", Type: "cpu.high", Source: "base200d",
		Message: "CPU usage is high: 95%",
		Details: &metrics.EventDetails{
			CPU: &metrics.CPUEventDetails{
				Cores: 4, UsedPercent: 95, UserPercent: 60,
				SystemPercent: 20, IowaitPercent: 5,
				Load1: 8.1, Load5: 6.4, Load15: 5.2,
			},
			Processes: []metrics.ProcessStat{
				{PID: 123, Name: "php-fpm", Command: "php-fpm: pool base200-shop", CPUPercent: 90, RSSBytes: 1024, RSSPercent: 12.5},
			},
		},
	}
	oom := metrics.Event{
		Time: base.Add(time.Second), Level: "critical", Type: "oom", Source: "kernel",
		Message: "Out of memory: Killed process 7 (php-fpm)",
	}
	if err := st.SaveEvent(ctx, cpu); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveEvent(ctx, oom); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.LoadEvents(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded) != 2 || loaded[0].Type != "oom" || loaded[1].Type != "cpu.high" {
		t.Fatalf("loaded = %+v", loaded)
	}
	if loaded[1].Details == nil || loaded[1].Details.CPU == nil {
		t.Fatalf("details lost: %+v", loaded[1])
	}
	if loaded[1].Details.CPU.Cores != 4 || loaded[1].Details.CPU.UsedPercent != 95 || loaded[1].Details.CPU.Load15 != 5.2 {
		t.Fatalf("cpu details = %+v", loaded[1].Details.CPU)
	}
	if len(loaded[1].Details.Processes) != 1 {
		t.Fatalf("processes = %+v", loaded[1].Details.Processes)
	}
	p := loaded[1].Details.Processes[0]
	if p.PID != 123 || p.Name != "php-fpm" || p.Command != "php-fpm: pool base200-shop" || p.CPUPercent != 90 || p.RSSPercent != 12.5 {
		t.Fatalf("process = %+v", p)
	}
	if !loaded[1].Time.Equal(base) {
		t.Fatalf("time = %s, want %s", loaded[1].Time, base)
	}
	if loaded[0].Details != nil {
		t.Fatalf("oom details = %+v, want nil", loaded[0].Details)
	}

	one, err := st.LoadEvents(ctx, 1)
	if err != nil || len(one) != 1 || one[0].Type != "oom" {
		t.Fatalf("limit 1 = %+v (%v)", one, err)
	}

	if err := st.PruneEvents(ctx, base.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	loaded, err = st.LoadEvents(ctx, 10)
	if err != nil || len(loaded) != 1 || loaded[0].Type != "oom" {
		t.Fatalf("after prune = %+v (%v)", loaded, err)
	}
}
