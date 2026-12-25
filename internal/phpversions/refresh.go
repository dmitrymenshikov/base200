package phpversions

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/dmitrymenshikov/base200/internal/store"
)

const endOfLifeURL = "https://endoflife.date/api/php.json"

type eolCycle struct {
	Cycle   string          `json:"cycle"`
	EOL     json.RawMessage `json:"eol"`
	Support json.RawMessage `json:"support"`
}

func rawDate(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var b bool
	if json.Unmarshal(raw, &b) == nil && b {
		return "supported"
	}
	return ""
}

func statusFor(eolDate, supportDate string, now time.Time) string {
	parse := func(v string) (time.Time, bool) {
		t, err := time.Parse("2006-01-02", v)
		return t, err == nil
	}
	if t, ok := parse(eolDate); ok && !now.Before(t) {
		return "eol"
	}
	if t, ok := parse(supportDate); ok && !now.Before(t) {
		return "security-only"
	}
	return "active"
}

func parseCycles(data []byte, now time.Time) (map[string]store.PHPVersion, error) {
	var cycles []eolCycle
	if err := json.Unmarshal(data, &cycles); err != nil {
		return nil, fmt.Errorf("parse endoflife.date response: %w", err)
	}
	out := make(map[string]store.PHPVersion)
	for _, c := range cycles {
		if _, ok := Get(c.Cycle); !ok {
			continue
		}
		eol := rawDate(c.EOL)
		support := rawDate(c.Support)
		out[c.Cycle] = store.PHPVersion{
			Version: c.Cycle, Status: statusFor(eol, support, now),
			EOLDate: eol, SecurityDate: support, MetadataSource: "endoflife.date",
		}
	}
	return out, nil
}

// Refresh replaces built-in lifecycle metadata from endoflife.date. It is an
// explicit opt-in operation: the panel stays fully offline by default.
func Refresh(ctx context.Context, st *store.Store) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endOfLifeURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return 0, fmt.Errorf("endoflife.date unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("endoflife.date returned %s", resp.Status)
	}
	all, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, err
	}
	versions, err := parseCycles(all, time.Now())
	if err != nil {
		return 0, err
	}
	updated := 0
	for _, v := range versions {
		if err := st.SetPHPMetadata(ctx, v.Version, v.Status, v.EOLDate,
			v.SecurityDate, v.MetadataSource); err != nil {
			return updated, err
		}
		updated++
	}
	return updated, nil
}
