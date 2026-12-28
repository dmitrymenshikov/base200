package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"text/tabwriter"

	"github.com/spf13/cobra"
)

type usageSeriesResponse struct {
	SiteID int64  `json:"site_id"`
	Window string `json:"window"`
	Points []struct {
		Time          string  `json:"time"`
		Requests      int64   `json:"requests"`
		Errors5xx     int64   `json:"errors_5xx"`
		AvgMillis     float64 `json:"avg_ms"`
		P95Millis     float64 `json:"p95_ms"`
		MaxMillis     float64 `json:"max_ms"`
		UpstreamAvgMS float64 `json:"upstream_avg_ms"`
	} `json:"points"`
}

type usagePathsResponse struct {
	Paths []struct {
		Path      string  `json:"path"`
		Requests  int64   `json:"requests"`
		Errors5xx int64   `json:"errors_5xx"`
		AvgMillis float64 `json:"avg_ms"`
		P95Millis float64 `json:"p95_ms"`
		MaxMillis float64 `json:"max_ms"`
	} `json:"paths"`
}

// siteUsageCmd prints the latency summary of one site for a window plus the
// slowest request paths. The series is aggregated over its points to keep the
// table compact; --output json returns both payloads untouched.
func siteUsageCmd() *cobra.Command {
	var window string
	var minRequests int64
	var limit int
	cmd := &cobra.Command{
		Use:   "usage <name|id>",
		Short: "Show request latency (avg/p95/max) and slowest paths of a site",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			c, err := apiClient()
			if err != nil {
				return err
			}
			site, err := findSite(c, args[0])
			if err != nil {
				return err
			}
			query := url.Values{}
			query.Set("window", window)
			rawSeries, err := localAPIRequest("GET", "/api/v1/sites/"+fmt.Sprint(site.ID)+"/usage/series?"+query.Encode(), nil)
			if err != nil {
				return err
			}
			var series usageSeriesResponse
			if err := json.Unmarshal(rawSeries, &series); err != nil {
				return err
			}
			query.Set("min_requests", fmt.Sprint(minRequests))
			query.Set("limit", fmt.Sprint(limit))
			rawPaths, err := localAPIRequest("GET", "/api/v1/sites/"+fmt.Sprint(site.ID)+"/usage/paths?"+query.Encode(), nil)
			if err != nil {
				return err
			}
			var paths usagePathsResponse
			if err := json.Unmarshal(rawPaths, &paths); err != nil {
				return err
			}

			return emit(map[string]any{
				"site": site.Name, "window": window, "series": series.Points, "paths": paths.Paths,
			}, func() {
				var total, errors, maxMS, weighted float64
				for _, p := range series.Points {
					total += float64(p.Requests)
					errors += float64(p.Errors5xx)
					weighted += p.AvgMillis * float64(p.Requests)
					if p.MaxMillis > maxMS {
						maxMS = p.MaxMillis
					}
				}
				avg := 0.0
				if total > 0 {
					avg = weighted / total
				}
				fmt.Printf("site %s (id %d), window %s: requests %.0f, 5xx %.0f, avg %.0f ms, max %.0f ms\n",
					site.Name, site.ID, window, total, errors, avg, maxMS)

				tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "PATH\tREQUESTS\t5XX\tAVG, MS\tP95, MS\tMAX, MS")
				for _, row := range paths.Paths {
					fmt.Fprintf(tw, "%s\t%d\t%d\t%.0f\t%.0f\t%.0f\n",
						row.Path, row.Requests, row.Errors5xx, row.AvgMillis, row.P95Millis, row.MaxMillis)
				}
				_ = tw.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&window, "window", "24h", "window: 1h, 24h, 7d or 30d")
	cmd.Flags().Int64Var(&minRequests, "min-requests", 1, "skip paths with fewer requests in the window")
	cmd.Flags().IntVar(&limit, "limit", 10, "how many slowest paths to show")
	return cmd
}
