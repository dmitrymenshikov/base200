// Package update checks the configured mirror for new Base200 releases and
// drives automatic updates. Installation itself is performed by the base200
// CLI in a detached systemd unit, so daemon/helper restarts do not interrupt it.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dmitrymenshikov/base200/internal/store"
)

const (
	// StateKey is the settings table row holding the persisted check state.
	StateKey = "updates.state"
	// DailyInterval is how often the daemon checks the mirror automatically.
	DailyInterval = 24 * time.Hour
	// repositoryRawBaseURL points at the source repository, not the mirror:
	// release notes live in CHANGELOG.md next to the code.
	defaultNotesBaseURL = "https://raw.githubusercontent.com/dmitrymenshikov/base200"
	defaultPollInterval = 10 * time.Minute
	requestTimeout      = 15 * time.Second
	maxDocumentBytes    = 1 << 20
)

var reVersion = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,63}$`)

// State is the persisted result of the last update check.
type State struct {
	Installed          string     `json:"installed"`
	Available          string     `json:"available,omitempty"`
	Newer              bool       `json:"newer"`
	CheckedAt          *time.Time `json:"checked_at,omitempty"`
	Notes              string     `json:"notes,omitempty"`
	NotesURL           string     `json:"notes_url,omitempty"`
	NotesError         string     `json:"notes_error,omitempty"`
	Error              string     `json:"error,omitempty"`
	AutoAttemptVersion string     `json:"auto_attempt_version,omitempty"`
	AutoAttemptAt      *time.Time `json:"auto_attempt_at,omitempty"`
	AutoError          string     `json:"auto_error,omitempty"`
}

// Options wires the update service to the daemon.
type Options struct {
	Store   *store.Store
	Version string
	Mirror  func() string
	Auto    func() bool
	Start   func(ctx context.Context) error
	Log     *slog.Logger
	Client  *http.Client
	// NotesBaseURL overrides the repository raw URL (tests only).
	NotesBaseURL string
}

// Service periodically checks the mirror, persists state and starts automatic
// updates when enabled. It is safe for concurrent use.
type Service struct {
	store   *store.Store
	version string
	mirror  func() string
	auto    func() bool
	start   func(ctx context.Context) error
	log     *slog.Logger
	client  *http.Client
	now     func() time.Time

	notesBaseURL string
	interval     time.Duration

	checkMu sync.Mutex
	mu      sync.Mutex
	loaded  bool
	state   State
}

// NewService creates the update service.
func NewService(opts Options) *Service {
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	client := opts.Client
	if client == nil {
		client = &http.Client{Timeout: requestTimeout}
	}
	notesURL := opts.NotesBaseURL
	if notesURL == "" {
		notesURL = defaultNotesBaseURL
	}
	return &Service{
		store:        opts.Store,
		version:      opts.Version,
		mirror:       opts.Mirror,
		auto:         opts.Auto,
		start:        opts.Start,
		log:          log,
		client:       client,
		now:          time.Now,
		notesBaseURL: notesURL,
		interval:     defaultPollInterval,
	}
}

func (s *Service) loadLocked(ctx context.Context) error {
	if s.loaded {
		return nil
	}
	st := State{Installed: s.version}
	if s.store != nil {
		raw, err := s.store.GetSetting(ctx, StateKey)
		if err != nil {
			return err
		}
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &st); err != nil {
				s.log.Warn("update state is corrupt, starting fresh", "error", err)
				st = State{Installed: s.version}
			}
		}
	}
	// The daemon may have been restarted by a successful update: reconcile the
	// installed version with the running binary and recompute availability.
	st.Installed = s.version
	st.Newer = false
	if st.Available != "" {
		if cmp, err := CompareSemver(s.version, st.Available); err == nil && cmp < 0 {
			st.Newer = true
		}
	}
	s.state = st
	s.loaded = true
	return nil
}

func (s *Service) save(ctx context.Context) error {
	if s.store == nil {
		return nil
	}
	data, err := json.Marshal(s.state)
	if err != nil {
		return err
	}
	return s.store.SetSetting(ctx, StateKey, string(data))
}

// State returns the last known check state.
func (s *Service) State(ctx context.Context) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(ctx); err != nil {
		return State{}, err
	}
	return s.state, nil
}

// Check queries the mirror unless the last check is younger than a day.
// force performs a manual check regardless of the interval.
func (s *Service) Check(ctx context.Context, force bool) (State, error) {
	s.checkMu.Lock()
	defer s.checkMu.Unlock()

	s.mu.Lock()
	if err := s.loadLocked(ctx); err != nil {
		s.mu.Unlock()
		return State{}, err
	}
	current := s.state
	s.mu.Unlock()

	now := s.now().UTC()
	if !force && current.CheckedAt != nil && now.Sub(*current.CheckedAt) < DailyInterval {
		return current, nil
	}

	recordError := func(err error) (State, error) {
		s.mu.Lock()
		s.state.CheckedAt = &now
		s.state.Error = err.Error()
		out := s.state
		if saveErr := s.save(ctx); saveErr != nil {
			s.log.Warn("save update state", "error", saveErr)
		}
		s.mu.Unlock()
		return out, err
	}

	mirror := ""
	if s.mirror != nil {
		mirror = strings.TrimSpace(s.mirror())
	}
	if mirror == "" {
		return recordError(fmt.Errorf("зеркало обновлений не настроено"))
	}
	raw, err := s.fetch(ctx, mirror, "VERSION")
	if err != nil {
		return recordError(fmt.Errorf("не удалось получить VERSION с %s: %w", mirror, err))
	}
	available := strings.TrimSpace(string(raw))
	if available == "" || strings.ContainsAny(available, "\r\n") || len(available) > 64 {
		return recordError(fmt.Errorf("некорректный VERSION на зеркале: %q", available))
	}
	cmp, err := CompareSemver(s.version, available)
	if err != nil {
		return recordError(fmt.Errorf("некорректная версия на зеркале %q: %w", available, err))
	}
	newer := cmp < 0
	notes, notesURL, notesErr := "", "", ""
	if newer {
		notesURL = repositoryNotesURL(available)
		fetched, fetchErr := s.fetchNotesBetween(ctx, s.version, available)
		if fetchErr != nil {
			notesErr = fetchErr.Error()
		} else {
			notes = fetched
		}
	}

	s.mu.Lock()
	s.state.CheckedAt = &now
	s.state.Available = available
	s.state.Newer = newer
	s.state.Error = ""
	s.state.Notes = notes
	s.state.NotesURL = notesURL
	s.state.NotesError = notesErr
	out := s.state
	if err := s.save(ctx); err != nil {
		s.log.Warn("save update state", "error", err)
	}
	s.mu.Unlock()
	return out, nil
}

// Run checks on startup and then waits for the daily deadline. Automatic
// updates start only when enabled in config and a newer signed release exists.
func (s *Service) Run(ctx context.Context) {
	s.step(ctx)
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.step(ctx)
		}
	}
}

func (s *Service) step(ctx context.Context) {
	st, err := s.Check(ctx, false)
	if err != nil {
		s.log.Debug("update check failed", "error", err)
	}
	if st.Error != "" || !st.Newer || st.Available == "" {
		return
	}
	if s.auto == nil || !s.auto() {
		return
	}
	now := s.now().UTC()
	if st.AutoAttemptVersion == st.Available && st.AutoAttemptAt != nil &&
		now.Sub(*st.AutoAttemptAt) < DailyInterval {
		return
	}

	s.mu.Lock()
	if !s.state.Newer || s.state.Available != st.Available {
		s.mu.Unlock()
		return
	}
	s.state.AutoAttemptVersion = st.Available
	s.state.AutoAttemptAt = &now
	s.state.AutoError = ""
	if err := s.save(ctx); err != nil {
		s.log.Warn("save update state", "error", err)
	}
	s.mu.Unlock()

	if s.start == nil {
		return
	}
	if err := s.start(ctx); err != nil {
		s.log.Warn("automatic update failed to start", "version", st.Available, "error", err)
		s.mu.Lock()
		s.state.AutoError = err.Error()
		if saveErr := s.save(ctx); saveErr != nil {
			s.log.Warn("save update state", "error", saveErr)
		}
		s.mu.Unlock()
		return
	}
	s.log.Info("automatic update started", "version", st.Available)
}

func (s *Service) fetch(ctx context.Context, mirror, name string) ([]byte, error) {
	lower := strings.ToLower(mirror)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return s.httpGet(ctx, strings.TrimRight(mirror, "/")+"/"+name)
	}
	path := mirror
	if strings.HasPrefix(lower, "file://") {
		u, err := url.Parse(mirror)
		if err != nil {
			return nil, err
		}
		if u.Host != "" && u.Host != "localhost" {
			return nil, fmt.Errorf("remote file:// mirror is not supported")
		}
		path = u.Path
	}
	f, err := os.Open(filepath.Join(path, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxDocumentBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, maxDocumentBytes)
	}
	return data, nil
}

func (s *Service) fetchNotes(ctx context.Context, version string) (string, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if _, err := parseSemver(clean); err != nil {
		return "", fmt.Errorf("invalid version for release notes: %w", err)
	}
	if !reVersion.MatchString(clean) {
		return "", fmt.Errorf("invalid version for release notes: %q", version)
	}
	target := strings.TrimRight(s.notesBaseURL, "/") + "/v" + clean + "/CHANGELOG.md"
	data, err := s.httpGet(ctx, target)
	if err != nil {
		return "", err
	}
	section := changelogSection(string(data), clean)
	if section == "" {
		return "", fmt.Errorf("раздел %s не найден в CHANGELOG.md", clean)
	}
	return section, nil
}

// fetchNotesBetween downloads the changelog of the target release and returns
// every release section newer than the installed version up to the target, so
// an operator who skipped several versions sees the whole chain of changes.
func (s *Service) fetchNotesBetween(ctx context.Context, installed, version string) (string, error) {
	clean := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if _, err := parseSemver(clean); err != nil {
		return "", fmt.Errorf("invalid version for release notes: %w", err)
	}
	if !reVersion.MatchString(clean) {
		return "", fmt.Errorf("invalid version for release notes: %q", version)
	}
	from := strings.TrimPrefix(strings.TrimSpace(installed), "v")
	if from != "" {
		if _, err := parseSemver(from); err != nil {
			return "", fmt.Errorf("invalid installed version for release notes: %w", err)
		}
	}
	target := strings.TrimRight(s.notesBaseURL, "/") + "/v" + clean + "/CHANGELOG.md"
	data, err := s.httpGet(ctx, target)
	if err != nil {
		return "", err
	}
	section := changelogRange(string(data), from, clean)
	if section == "" {
		if from == "" || from == clean {
			section = changelogSection(string(data), clean)
		}
	}
	if section == "" {
		return "", fmt.Errorf("разделы для %s не найдены в CHANGELOG.md", clean)
	}
	return section, nil
}

// changelogRange extracts sections of all releases in (from, to] in the order
// they appear in the changelog, with a version heading for each section.
func changelogRange(text, from, to string) string {
	lines := strings.Split(text, "\n")
	var sections []string
	var current string
	var body []string
	flush := func() {
		if current == "" {
			return
		}
		if from != "" {
			if cmp, err := CompareSemver(current, from); err != nil || cmp <= 0 {
				return
			}
		}
		if cmp, err := CompareSemver(current, to); err != nil || cmp > 0 {
			return
		}
		content := strings.TrimSpace(strings.Join(body, "\n"))
		heading := "### Версия " + current
		if content != "" {
			heading += "\n\n" + content
		}
		sections = append(sections, heading)
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## [") {
			flush()
			current = ""
			body = nil
			rest := trimmed[4:]
			if end := strings.Index(rest, "]"); end > 0 {
				current = rest[:end]
			}
			continue
		}
		if current != "" {
			body = append(body, line)
		}
	}
	flush()
	return strings.Join(sections, "\n\n")
}

func (s *Service) httpGet(ctx context.Context, target string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %s", target, resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDocumentBytes+1))
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", target, err)
	}
	if len(data) > maxDocumentBytes {
		return nil, fmt.Errorf("GET %s: response too large", target)
	}
	return data, nil
}

func repositoryNotesURL(version string) string {
	clean := strings.TrimPrefix(strings.TrimSpace(version), "v")
	return "https://github.com/dmitrymenshikov/base200/blob/v" + clean + "/CHANGELOG.md"
}

// changelogSection extracts the body of "## [version]" up to the next release.
func changelogSection(text, version string) string {
	header := "## [" + version + "]"
	var out []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## [") {
			if in {
				break
			}
			if strings.HasPrefix(trimmed, header) {
				in = true
			}
			continue
		}
		if in {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

type semver struct {
	core [3]uint64
	pre  string
}

func parseSemver(v string) (semver, error) {
	var out semver
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.SplitN(s, "+", 2)[0]
	parts := strings.SplitN(s, "-", 2)
	core := strings.Split(parts[0], ".")
	if len(core) != 3 {
		return out, fmt.Errorf("%q is not a semver version", v)
	}
	for i, part := range core {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return out, fmt.Errorf("%q is not a semver version: %w", v, err)
		}
		out.core[i] = n
	}
	if len(parts) == 2 {
		out.pre = parts[1]
		if out.pre == "" {
			return out, fmt.Errorf("%q has an empty pre-release", v)
		}
	}
	return out, nil
}

// CompareSemver returns -1 if a < b, 0 if equal, 1 if a > b.
func CompareSemver(a, b string) (int, error) {
	pa, err := parseSemver(a)
	if err != nil {
		return 0, err
	}
	pb, err := parseSemver(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if pa.core[i] < pb.core[i] {
			return -1, nil
		}
		if pa.core[i] > pb.core[i] {
			return 1, nil
		}
	}
	if pa.pre == pb.pre {
		return 0, nil
	}
	if pa.pre == "" {
		return 1, nil
	}
	if pb.pre == "" {
		return -1, nil
	}
	idsA, idsB := strings.Split(pa.pre, "."), strings.Split(pb.pre, ".")
	for i := 0; i < len(idsA) && i < len(idsB); i++ {
		na, errA := strconv.ParseUint(idsA[i], 10, 64)
		nb, errB := strconv.ParseUint(idsB[i], 10, 64)
		switch {
		case errA == nil && errB == nil:
			if na < nb {
				return -1, nil
			}
			if na > nb {
				return 1, nil
			}
		case errA == nil:
			return -1, nil
		case errB == nil:
			return 1, nil
		default:
			if idsA[i] < idsB[i] {
				return -1, nil
			}
			if idsA[i] > idsB[i] {
				return 1, nil
			}
		}
	}
	switch {
	case len(idsA) < len(idsB):
		return -1, nil
	case len(idsA) > len(idsB):
		return 1, nil
	}
	return 0, nil
}
