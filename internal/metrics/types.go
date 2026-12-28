// Package metrics collects host metrics from /proc and keeps a short history.
package metrics

import "time"

// Sample is one point-in-time snapshot of the host.
type Sample struct {
	Time          time.Time     `json:"time"`
	UptimeSeconds float64       `json:"uptime_seconds"`
	Load1         float64       `json:"load1"`
	Load5         float64       `json:"load5"`
	Load15        float64       `json:"load15"`
	CPU           CPUStat       `json:"cpu"`
	Memory        MemoryStat    `json:"memory"`
	Disks         []DiskStat    `json:"disks"`
	Network       []NetStat     `json:"network"`
	Processes     []ProcessStat `json:"processes"`

	// processesRSS is the top-by-RSS snapshot for memory alerts. It is kept
	// internal so the public sample/SSE payload stays lean.
	processesRSS []ProcessStat
}

// CPUStat is aggregate CPU usage since the previous sample.
type CPUStat struct {
	Cores         int     `json:"cores"`
	UsedPercent   float64 `json:"used_percent"`
	UserPercent   float64 `json:"user_percent"`
	SystemPercent float64 `json:"system_percent"`
	IowaitPercent float64 `json:"iowait_percent"`
}

// MemoryStat is RAM and swap usage in bytes.
type MemoryStat struct {
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	Available   uint64  `json:"available"`
	Buffers     uint64  `json:"buffers"`
	Cached      uint64  `json:"cached"`
	UsedPercent float64 `json:"used_percent"`
	SwapTotal   uint64  `json:"swap_total"`
	SwapUsed    uint64  `json:"swap_used"`
	SwapUsedPct float64 `json:"swap_used_percent"`
}

// DiskStat is usage of one mounted filesystem.
type DiskStat struct {
	Mount       string  `json:"mount"`
	FSType      string  `json:"fstype"`
	Total       uint64  `json:"total"`
	Used        uint64  `json:"used"`
	Free        uint64  `json:"free"`
	UsedPercent float64 `json:"used_percent"`
}

// NetStat is traffic counters and rates for one interface.
type NetStat struct {
	Interface string  `json:"interface"`
	RxBytes   uint64  `json:"rx_bytes"`
	TxBytes   uint64  `json:"tx_bytes"`
	RxRate    float64 `json:"rx_rate"`
	TxRate    float64 `json:"tx_rate"`
}

// ProcessStat is one of the busiest processes.
type ProcessStat struct {
	PID        int     `json:"pid"`
	Name       string  `json:"name"`
	Command    string  `json:"command"`
	CPUPercent float64 `json:"cpu_percent"`
	RSSBytes   uint64  `json:"rss_bytes"`
	RSSPercent float64 `json:"rss_percent"`
}

// Event is a critical system event (OOM, kernel panic, hung task, alert).
type Event struct {
	Time    time.Time     `json:"time"`
	Level   string        `json:"level"`
	Type    string        `json:"type"`
	Source  string        `json:"source"`
	Message string        `json:"message"`
	Details *EventDetails `json:"details,omitempty"`
}

// EventDetails is typed diagnostic context attached to threshold alerts.
type EventDetails struct {
	CPU       *CPUEventDetails    `json:"cpu,omitempty"`
	Memory    *MemoryEventDetails `json:"memory,omitempty"`
	Processes []ProcessStat       `json:"processes,omitempty"`
}

// CPUEventDetails describes host load when a CPU alert fired.
type CPUEventDetails struct {
	Cores         int     `json:"cores"`
	UsedPercent   float64 `json:"used_percent"`
	UserPercent   float64 `json:"user_percent"`
	SystemPercent float64 `json:"system_percent"`
	IowaitPercent float64 `json:"iowait_percent"`
	Load1         float64 `json:"load1"`
	Load5         float64 `json:"load5"`
	Load15        float64 `json:"load15"`
}

// MemoryEventDetails describes RAM state when a memory alert fired.
type MemoryEventDetails struct {
	UsedPercent     float64 `json:"used_percent"`
	Used            uint64  `json:"used"`
	Total           uint64  `json:"total"`
	SwapUsedPercent float64 `json:"swap_used_percent"`
}

// Issue is a human-readable problem found while collecting.
type Issue struct {
	Time    time.Time
	Message string
}
