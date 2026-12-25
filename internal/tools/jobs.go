package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/dmitrymenshikov/base200/internal/jobs"
)

// Helper is the privileged subset needed to install CLI tools.
type Helper interface {
	ToolPackages(key, action string) (string, error)
}

type toolJobPayload struct {
	Key string `json:"key"`
}

// RegisterJobs wires tool install/remove into the background queue: apt can
// hold the dpkg lock for minutes and must not run inside an HTTP request.
func RegisterJobs(jm *jobs.Manager, h Helper, log *slog.Logger) {
	for _, action := range []string{"install", "remove"} {
		action := action
		jm.Register("tool."+action, func(_ context.Context, payload string) (string, error) {
			var p toolJobPayload
			if err := json.Unmarshal([]byte(payload), &p); err != nil {
				return "", err
			}
			def, ok := Get(p.Key)
			if !ok {
				return "", fmt.Errorf("unknown tool %q", p.Key)
			}
			out, err := h.ToolPackages(def.Key, action)
			if err != nil {
				return "", fmt.Errorf("%s %s: %w", action, def.Name, err)
			}
			log.Info("tool changed", "tool", def.Key, "action", action)
			return out, nil
		})
	}
}
