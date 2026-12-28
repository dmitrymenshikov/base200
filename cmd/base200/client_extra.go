package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dmitrymenshikov/base200/internal/store"
	"github.com/spf13/cobra"
)

// localAPIRequest is a small helper for endpoints that the shared api.Client
// does not expose yet (jobs, partial cron updates). It talks to the same local
// Unix socket and never to a database or a remote API.
func localAPIRequest(method, path string, body any) ([]byte, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "http://base200"+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, "unix", cfg.APISocket)
		},
	}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ядро Base200 недоступно (сокет %s). Проверьте: systemctl status base200d", cfg.APISocket)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &envelope) == nil && envelope.Error.Message != "" {
			return nil, fmt.Errorf("%s: %s", envelope.Error.Code, envelope.Error.Message)
		}
		return nil, fmt.Errorf("daemon returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return data, nil
}

func jobCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "job", Short: "Inspect background jobs"}
	cmd.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List recent jobs",
		RunE: func(_ *cobra.Command, _ []string) error {
			data, err := localAPIRequest(http.MethodGet, "/api/v1/jobs?limit=50", nil)
			if err != nil {
				return err
			}
			var jobs []store.Job
			if err := json.Unmarshal(data, &jobs); err != nil {
				return err
			}
			return emit(jobs, func() {
				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "ID\tTYPE\tSTATUS\tPROGRESS\tCREATED")
				for _, job := range jobs {
					fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", job.ID, job.Type, job.Status, job.Progress, job.CreatedAt)
				}
				_ = tw.Flush()
			})
		},
	})
	jobStatus := &cobra.Command{
		Use:   "status <id>",
		Short: "Show one job",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return err
			}
			data, err := localAPIRequest(http.MethodGet, "/api/v1/jobs/"+strconv.FormatInt(id, 10), nil)
			if err != nil {
				return err
			}
			var job store.Job
			if err := json.Unmarshal(data, &job); err != nil {
				return err
			}
			return emit(job, func() {
				fmt.Printf("job #%d: %s — %s\n", job.ID, job.Type, job.Status)
				fmt.Printf("  progress: %s\n", job.Progress)
				fmt.Printf("  created:  %s\n", job.CreatedAt)
				if job.StartedAt != nil {
					fmt.Printf("  started:  %s\n", *job.StartedAt)
				}
				if job.FinishedAt != nil {
					fmt.Printf("  finished: %s\n", *job.FinishedAt)
				}
				if job.Error != "" {
					fmt.Printf("  error:    %s\n", job.Error)
				}
				if job.Result != "" {
					fmt.Printf("  result:   %s\n", job.Result)
				}
			})
		},
	}
	cmd.AddCommand(jobStatus)
	return cmd
}
