package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// Helper is the privileged subset used by mail jobs.
type Helper interface {
	MailInstall(mailname string) (string, error)
}

// RegisterJobs wires the asynchronous Postfix installation into the queue.
func RegisterJobs(jm *jobs.Manager, st *store.Store, h Helper, log *slog.Logger) {
	jm.Register("mail.install", func(ctx context.Context, payload string) (string, error) {
		var p struct {
			Mailname string `json:"mailname"`
		}
		if err := json.Unmarshal([]byte(payload), &p); err != nil {
			return "", err
		}
		if err := NormalizePostfixConfig(&PostfixConfig{Mailname: p.Mailname}); err != nil {
			return "", err
		}
		jobs.Progress(ctx, st, "Устанавливаем Postfix (send-only)")
		out, err := h.MailInstall(p.Mailname)
		if err != nil {
			return "", fmt.Errorf("install postfix: %w", err)
		}
		jobs.Progress(ctx, st, "Postfix установлен")
		log.Info("mail relay installed")
		return out, nil
	})
}
