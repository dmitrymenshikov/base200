package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/auth"
	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/jobs"
	"github.com/dmitrymenshikov/base200/internal/mail"
	"github.com/dmitrymenshikov/base200/internal/metrics"
	"github.com/dmitrymenshikov/base200/internal/phpversions"
	"github.com/dmitrymenshikov/base200/internal/services"
	"github.com/dmitrymenshikov/base200/internal/sites"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type fakeHelper struct {
	writtenPath    string
	writtenContent string
	err            error
	files          map[string][]byte
	removed        []string
	chowned        []string
	movedSites     []string
	reloads        int
	nginxValid     bool
	rebootUnits    []string
	enabledUnits   []string
	bootWarnings   []string
	unitStates     map[string]string
	sshCalls       []string
}

func (f *fakeHelper) Ping() error { return f.err }
func (f *fakeHelper) SystemctlStatus(unit string) (string, error) {
	if state := f.unitStates[unit]; state != "" {
		return state, f.err
	}
	return "active", f.err
}
func (f *fakeHelper) UnitEnabled(unit string) (string, error) {
	if state := f.unitStates[unit]; state != "" {
		return state, f.err
	}
	return "enabled", f.err
}
func (f *fakeHelper) SystemReboot(units []string) ([]string, []string, error) {
	f.rebootUnits = append([]string(nil), units...)
	return f.enabledUnits, f.bootWarnings, f.err
}
func (f *fakeHelper) UpdateStart() error { return f.err }
func (f *fakeHelper) UpdateStatus() (helper.UpdateStatus, error) {
	return helper.UpdateStatus{State: "inactive"}, f.err
}
func (f *fakeHelper) WriteConfig(path, content string, _ int) error {
	f.writtenPath = path
	f.writtenContent = content
	if f.files == nil {
		f.files = make(map[string][]byte)
	}
	f.files[path] = []byte(content)
	return f.err
}
func (f *fakeHelper) Mkdir(string, int) error { return f.err }
func (f *fakeHelper) ReadFile(path string) (bool, []byte, error) {
	if f.files == nil {
		return false, nil, nil
	}
	data, ok := f.files[path]
	return ok, data, f.err
}
func (f *fakeHelper) ReadFileTail(path string) (bool, []byte, bool, error) {
	exists, data, err := f.ReadFile(path)
	return exists, data, false, err
}
func (f *fakeHelper) RemovePath(path string, _ bool) error {
	f.removed = append(f.removed, path)
	delete(f.files, path)
	return f.err
}
func (f *fakeHelper) Chown(path, _ string, _ bool) error {
	f.chowned = append(f.chowned, path)
	return f.err
}
func (f *fakeHelper) MoveSite(src, dst, owner string) error {
	f.movedSites = append(f.movedSites, src+"->"+dst+" ("+owner+")")
	return f.err
}
func (f *fakeHelper) NginxTest() (bool, string, error) {
	return f.nginxValid, "", f.err
}
func (f *fakeHelper) NginxReload() error {
	f.reloads++
	return f.err
}
func (f *fakeHelper) PHPFPMTest(string) (bool, string, error) { return true, "", f.err }
func (f *fakeHelper) PHPFPMReload(string) error               { return f.err }
func (f *fakeHelper) PHPModule(string, string, string) error  { return f.err }
func (f *fakeHelper) PHPModuleScan(string) ([]string, []string, error) {
	return []string{"curl", "mbstring"}, []string{"curl", "mbstring", "gd"}, f.err
}
func (f *fakeHelper) PHPPackages(string, string, []string, bool) (string, error) {
	return "", f.err
}
func (f *fakeHelper) ToolPackages(string, string) (string, error) { return "", f.err }
func (f *fakeHelper) SSHDTest() (bool, string, error)             { return true, "", f.err }
func (f *fakeHelper) SSHDReload() error                           { return f.err }
func (f *fakeHelper) SFTPAccount(string, string, string, string, string) error {
	return f.err
}
func (f *fakeHelper) SFTPAccountUpdate(string, string, string, string, bool) error {
	return f.err
}
func (f *fakeHelper) ConfigureUserSSH(username, _, password, publicKey string, sshAccess, clearKey bool) error {
	f.sshCalls = append(f.sshCalls, fmt.Sprintf("%s|%t|%s|%s|%t", username, sshAccess, password, publicKey, clearKey))
	return f.err
}
func (f *fakeHelper) ServicePackages(string, string) (string, error) { return "", f.err }
func (f *fakeHelper) ServiceUnit(_, _ string) (string, error) {
	return "active (running)", f.err
}
func (f *fakeHelper) MailInstall(string) (string, error) { return "ok", f.err }
func (f *fakeHelper) MailApply(map[string]string) error  { return f.err }
func (f *fakeHelper) MailStatus() (bool, bool, bool, error) {
	return false, false, false, f.err
}
func (f *fakeHelper) MailQueue() (string, int, error) { return "", 0, f.err }
func (f *fakeHelper) MailConnections() ([]mail.SMTPConnection, error) {
	return nil, f.err
}
func (f *fakeHelper) WorkerApply(helper.WorkerSpec) error { return f.err }
func (f *fakeHelper) WorkerDelete(string) error           { return f.err }
func (f *fakeHelper) RabbitMQUser(string, string) error   { return f.err }
func (f *fakeHelper) Certbot(string, string, bool, string) (string, error) {
	return "ok", f.err
}
func (f *fakeHelper) CertInfo(string) (string, []byte, error) {
	return "notAfter=Nov 23 12:00:00 2027 GMT\nissuer=CN = Fake\n", []byte("cert"), f.err
}
func (f *fakeHelper) ReadCertFile(string) ([]byte, error)             { return []byte("key"), f.err }
func (f *fakeHelper) WriteBasicAuthFile(string, string, string) error { return f.err }
func (f *fakeHelper) Fail2banBanned() (string, error) {
	return " Currently banned: 1\n    Banned IP list: 1.2.3.4", f.err
}
func (f *fakeHelper) UFW(string, int) (string, error) { return "Status: active", f.err }
func (f *fakeHelper) BackupCreate(kind, name, sites, dumps string, _ int) (string, int64, string, error) {
	path := "/var/lib/base200/backups/" + name + "/1/data.tar.gz"
	f.files[path] = []byte("archive")
	return path, 7, "checksum", f.err
}
func (f *fakeHelper) BackupRestore(string, string) ([]string, error) { return nil, f.err }
func (f *fakeHelper) BackupDelete(path string) error {
	delete(f.files, path)
	return f.err
}
func (f *fakeHelper) ListDir(string) ([]helper.DirEntry, error) { return []helper.DirEntry{}, f.err }
func (f *fakeHelper) DirSize(string) (int64, error)             { return 1024, f.err }
func (f *fakeHelper) Chmod(string, int, int) error              { return f.err }
func (f *fakeHelper) Database(string, string, string, string, string, string, ...string) (map[string]string, error) {
	return map[string]string{}, f.err
}
func (f *fakeHelper) DatabaseDump(string, string, string) (string, error) {
	return "/tmp/test.sql", f.err
}
func (f *fakeHelper) DatabaseRestore(string, string, string) error { return f.err }
func (f *fakeHelper) Redis(string, int) (string, error)            { return "1", f.err }
func (f *fakeHelper) BasicAuthWrite(string, []string) error        { return f.err }
func (f *fakeHelper) BasicAuthHash(string) (string, error) {
	return "$apr1$test$hash", f.err
}

type testEnv struct {
	server   *Server
	store    *store.Store
	helper   *fakeHelper
	http     *httptest.Server
	client   *http.Client
	clientID int64
}

func newTestEnv(t *testing.T, mode Mode) *testEnv {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hash, _ := auth.HashPassword("admin-password")
	if _, err := st.CreateUser(context.Background(), "admin", "admin@example.com", hash, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sites.SeedPresets(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	ctxSeed := context.Background()
	if _, err := phpversions.Seed(ctxSeed, st, "8.4"); err != nil {
		t.Fatal(err)
	}
	if err := services.Seed(ctxSeed, st); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPHPInstalled(ctxSeed, "8.4", true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPHPDefault(ctxSeed, "8.4"); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.DBPath = filepath.Join(t.TempDir(), "unused.db")
	fh := &fakeHelper{files: map[string][]byte{}, nginxValid: true}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	jm := jobs.New(st, logger)
	jm.Register("system.echo", func(_ context.Context, payload string) (string, error) {
		return payload, nil
	})
	jm.Register("php.fpm.reload", func(_ context.Context, payload string) (string, error) {
		return payload, nil
	})
	go jm.Run(ctx)
	t.Cleanup(cancel)
	srv := New(cfg, config.DefaultPath, st, fh, jm, logger)
	hs := httptest.NewTLSServer(srv.Handler(mode))
	t.Cleanup(hs.Close)
	client := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}}
	return &testEnv{server: srv, store: st, helper: fh, http: hs, client: client}
}

func (e *testEnv) request(t *testing.T, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, e.http.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

func (e *testEnv) login(t *testing.T, username, password string) string {
	t.Helper()
	code, data := e.request(t, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"username": username, "password": password,
	})
	if code != http.StatusOK {
		t.Fatalf("login %s: %d %s", username, code, data)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Token == "" {
		t.Fatalf("login response: %s (%v)", data, err)
	}
	return out.Token
}

func TestRemoteAuthRBACAndAudit(t *testing.T) {
	env := newTestEnv(t, ModeRemote)

	if code, _ := env.request(t, http.MethodGet, "/api/v1/system/status", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d", code)
	}
	if code, _ := env.request(t, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"username": "admin", "password": "wrong-password",
	}); code != http.StatusUnauthorized {
		t.Fatalf("bad login = %d", code)
	}

	adminToken := env.login(t, "admin", "admin-password")
	code, data := env.request(t, http.MethodGet, "/api/v1/auth/me", adminToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), `"username":"admin"`) {
		t.Fatalf("me = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodGet, "/api/v1/system/status", adminToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), `"service":"base200"`) {
		t.Fatalf("status = %d %s", code, data)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/users", adminToken, map[string]string{
		"username": "bob", "password": "bob-password", "role": "user", "email": "bob@example.com",
	})
	if code != http.StatusCreated {
		t.Fatalf("create user = %d %s", code, data)
	}
	userToken := env.login(t, "bob", "bob-password")
	if code, _ := env.request(t, http.MethodGet, "/api/v1/users", userToken, nil); code != http.StatusForbidden {
		t.Fatalf("user list as bob = %d", code)
	}
	if code, _ := env.request(t, http.MethodPatch, "/api/v1/system/config", userToken, map[string]string{
		"key": "panel.domain", "value": "evil.example.com",
	}); code != http.StatusForbidden {
		t.Fatalf("config patch as bob = %d", code)
	}

	code, data = env.request(t, http.MethodPatch, "/api/v1/system/config", adminToken, map[string]string{
		"key": "panel.domain", "value": "panel.example.com",
	})
	if code != http.StatusOK {
		t.Fatalf("config patch = %d %s", code, data)
	}
	if env.helper.writtenPath != config.DefaultPath || !strings.Contains(env.helper.writtenContent, `panel_domain = "panel.example.com"`) {
		t.Fatalf("helper write: %q %q", env.helper.writtenPath, env.helper.writtenContent)
	}
	if env.server.Config().PanelDomain != "panel.example.com" {
		t.Fatal("in-memory config not updated")
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/jobs", adminToken, map[string]any{
		"type": "system.echo", "payload": map[string]any{"hello": "world"},
	})
	if code != http.StatusAccepted {
		t.Fatalf("create job = %d %s", code, data)
	}
	var job store.Job
	_ = json.Unmarshal(data, &job)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		code, data = env.request(t, http.MethodGet, "/api/v1/jobs/"+itoa(job.ID), adminToken, nil)
		if code == http.StatusOK {
			_ = json.Unmarshal(data, &job)
			if job.Status == "done" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if job.Status != "done" || !strings.Contains(job.Result, "hello") {
		t.Fatalf("job did not finish: %+v", job)
	}

	code, data = env.request(t, http.MethodGet, "/api/v1/audit?limit=100", adminToken, nil)
	if code != http.StatusOK {
		t.Fatalf("audit = %d %s", code, data)
	}
	for _, want := range []string{"auth.login", "user.create", "system.config.update", "job.create"} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("audit missing %q: %s", want, data)
		}
	}

	if code, _ := env.request(t, http.MethodPost, "/api/v1/auth/logout", adminToken, nil); code != http.StatusNoContent {
		t.Fatalf("logout = %d", code)
	}
	if code, _ := env.request(t, http.MethodGet, "/api/v1/system/status", adminToken, nil); code != http.StatusUnauthorized {
		t.Fatalf("status after logout = %d", code)
	}
}

func TestLocalTrustAndUserAdmin(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	code, data := env.request(t, http.MethodGet, "/api/v1/users", "", nil)
	if code != http.StatusOK || !strings.Contains(string(data), "admin") {
		t.Fatalf("local user list = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/users", "", map[string]string{
		"username": "carol", "password": "carol-password", "role": "user",
	})
	if code != http.StatusCreated {
		t.Fatalf("local create = %d %s", code, data)
	}
	if !strings.Contains(string(data), `"limit_sites":1`) ||
		!strings.Contains(string(data), `"limit_databases":1`) ||
		!strings.Contains(string(data), `"limit_sftp":1`) {
		t.Fatalf("default quotas = %s (want 1/1/1)", data)
	}
	if code, _ := env.request(t, http.MethodDelete, "/api/v1/users/1", "", nil); code != http.StatusConflict {
		t.Fatalf("delete last admin = %d", code)
	}
	code, data = env.request(t, http.MethodPatch, "/api/v1/users/2", "", map[string]any{"role": "admin"})
	if code != http.StatusOK || !strings.Contains(string(data), `"role":"admin"`) {
		t.Fatalf("local update = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodGet, "/api/v1/audit", "", nil)
	if code != http.StatusOK || !strings.Contains(string(data), "user.create") {
		t.Fatalf("local audit = %d %s", code, data)
	}
}

func TestLoginRateLimit(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	var last int
	for i := 0; i < 11; i++ {
		last, _ = env.request(t, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
			"username": "admin", "password": "wrong-password",
		})
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("last login = %d, want 429", last)
	}
}

func TestEnsureTLSCert(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "tls", "server.crt")
	keyPath := filepath.Join(dir, "tls", "server.key")
	if err := ensureTLSCert(certPath, keyPath, "panel.example.com"); err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, name := range leaf.DNSNames {
		if name == "panel.example.com" {
			found = true
		}
	}
	if !found {
		t.Fatalf("certificate SANs = %v", leaf.DNSNames)
	}
	info, err := os.Stat(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key permissions = %v", info.Mode())
	}
}

func startTestMonitor(t *testing.T, env *testEnv) *metrics.Monitor {
	t.Helper()
	m := metrics.NewMonitor(metrics.NewCollector(""), 100*time.Millisecond, time.Minute, nil, 0, 0,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go m.Start(ctx)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, ok := m.Latest(); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("monitor did not produce a sample")
		}
		time.Sleep(10 * time.Millisecond)
	}
	env.server.SetMonitor(m)
	return m
}

func TestMetricsAPI(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	startTestMonitor(t, env)

	// Any authenticated role may read metrics.
	token := env.login(t, "admin", "admin-password")
	code, data := env.request(t, http.MethodGet, "/api/v1/metrics?minutes=5", token, nil)
	if code != http.StatusOK {
		t.Fatalf("metrics = %d: %s", code, data)
	}
	var body struct {
		HasData bool             `json:"has_data"`
		Latest  metrics.Sample   `json:"latest"`
		History []metrics.Sample `json:"history"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		t.Fatal(err)
	}
	if !body.HasData || body.Latest.CPU.Cores == 0 || len(body.History) == 0 {
		t.Fatalf("bad metrics payload: %s", data)
	}
	if code, _ := env.request(t, http.MethodGet, "/api/v1/metrics?minutes=0", token, nil); code != http.StatusBadRequest {
		t.Fatalf("invalid minutes = %d", code)
	}
}

func TestEventsAndStatsRequireAdmin(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	m := startTestMonitor(t, env)
	if _, err := env.store.CreateUser(context.Background(), "bob", "", mustHash(t, "bob-password-123"), "user"); err != nil {
		t.Fatal(err)
	}
	bob := env.login(t, "bob", "bob-password-123")
	admin := env.login(t, "admin", "admin-password")

	if code, _ := env.request(t, http.MethodGet, "/api/v1/events", bob, nil); code != http.StatusForbidden {
		t.Fatalf("bob events = %d", code)
	}
	if code, _ := env.request(t, http.MethodGet, "/api/v1/metrics/stats", bob, nil); code != http.StatusForbidden {
		t.Fatalf("bob stats = %d", code)
	}
	code, data := env.request(t, http.MethodGet, "/api/v1/events", admin, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "[") {
		t.Fatalf("events = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodGet, "/api/v1/metrics/stats", admin, nil)
	if code != http.StatusOK {
		t.Fatalf("stats = %d %s", code, data)
	}
	var stats metrics.Stats
	if err := json.Unmarshal(data, &stats); err != nil || stats.Samples == 0 {
		t.Fatalf("stats payload: %s (%v)", data, err)
	}
	_ = m
}

func TestMetricsSSE(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	startTestMonitor(t, env)
	token := env.login(t, "admin", "admin-password")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, env.http.URL+"/api/v1/metrics/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := env.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("stream status = %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type = %q", ct)
	}
	reader := bufio.NewReader(resp.Body)
	got := false
	for i := 0; i < 30; i++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "event: sample") {
			got = true
			break
		}
	}
	if !got {
		t.Fatal("no sample event received")
	}
}

func mustHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

// clientOwner creates a client account and returns it as an owner_ids payload.
// Administrators are rejected as site owners, so tests that need a working
// site must create a client first.
func (e *testEnv) clientOwner(t *testing.T) []int64 {
	t.Helper()
	if e.clientID != 0 {
		return []int64{e.clientID}
	}
	user, err := e.store.CreateUser(context.Background(), "client", "client@example.com",
		mustHash(t, "client-password-123"), "user")
	if err != nil {
		t.Fatalf("create client user: %v", err)
	}
	e.clientID = user.ID

	return []int64{user.ID}
}

// Administrators administer the panel and never own sites: an explicit admin
// owner is rejected, and the fallback never picks an admin either.
func TestSiteOwnerMustBeClient(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	admin, err := env.store.GetUserByUsername(context.Background(), "admin")
	if err != nil {
		t.Fatal(err)
	}

	code, data := env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "adminsite", "domain": "adminsite.local", "preset_key": "symfony7",
		"owner_ids": []int64{admin.ID},
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "cannot own a site") {
		t.Fatalf("admin as owner = %d: %s", code, data)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "noclient", "domain": "noclient.local", "preset_key": "symfony7",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("fallback must not pick an admin = %d: %s", code, data)
	}

	if _, err := env.store.CreateUser(context.Background(), "client", "client@example.com",
		mustHash(t, "client-password-123"), "user"); err != nil {
		t.Fatal(err)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "clientsite", "domain": "clientsite.local", "preset_key": "symfony7",
	})
	if code != http.StatusCreated {
		t.Fatalf("fallback to client = %d: %s", code, data)
	}
}

// Clients see only their own certificates and backup archives: another user's
// data answers 404, not "access denied", so ids cannot be probed.
func TestClientScoping(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	admin := env.login(t, "admin", "admin-password")
	ctx := context.Background()

	mkClient := func(name string) (*store.User, *store.Site) {
		user, err := env.store.CreateUser(ctx, name, "", mustHash(t, name+"-password-123"), "user")
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		code, data := env.request(t, http.MethodPost, "/api/v1/sites", admin, map[string]any{
			"name": name + "site", "domain": name + ".local", "preset_key": "symfony7",
			"owner_ids": []int64{user.ID},
		})
		if code != http.StatusCreated {
			t.Fatalf("site for %s = %d: %s", name, code, data)
		}
		var site store.Site
		if err := json.Unmarshal(data, &site); err != nil {
			t.Fatal(err)
		}

		return user, &site
	}
	bob, bobSite := mkClient("bob")
	alice, aliceSite := mkClient("alice")

	if _, err := env.store.CreateCertificate(ctx, bobSite.ID, []string{"bob.local"},
		"/etc/le/bob/fullchain.pem", "/etc/le/bob/privkey.pem", "2030-01-01T00:00:00Z", "LE"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.store.CreateCertificate(ctx, aliceSite.ID, []string{"alice.local"},
		"/etc/le/alice/fullchain.pem", "/etc/le/alice/privkey.pem", "2030-01-01T00:00:00Z", "LE"); err != nil {
		t.Fatal(err)
	}

	bobToken := env.login(t, "bob", "bob-password-123")
	code, data := env.request(t, http.MethodGet, "/api/v1/ssl/certificates", bobToken, nil)
	if code != http.StatusOK {
		t.Fatalf("bob certificates = %d: %s", code, data)
	}
	if !strings.Contains(string(data), "bob.local") || strings.Contains(string(data), "alice.local") {
		t.Fatalf("bob sees foreign certificates: %s", data)
	}
	_, data = env.request(t, http.MethodGet, "/api/v1/ssl/certificates", admin, nil)
	if !strings.Contains(string(data), "alice.local") {
		t.Fatalf("admin must see every certificate: %s", data)
	}

	policy, err := env.store.CreateBackupPolicy(ctx, alice.ID, "alice-nightly",
		[]int64{aliceSite.ID}, nil, "0 3 * * *", 3, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := env.store.CreateBackup(ctx, policy.ID, "sites", "alice-archive", "/var/lib/base200/backups/alice/1/data.tar.gz")
	if err != nil {
		t.Fatal(err)
	}

	code, data = env.request(t, http.MethodGet, "/api/v1/backups", bobToken, nil)
	if code != http.StatusOK || strings.Contains(string(data), "alice-archive") {
		t.Fatalf("bob sees foreign backups (%d): %s", code, data)
	}
	_, data = env.request(t, http.MethodGet, "/api/v1/backups", admin, nil)
	if !strings.Contains(string(data), "alice-archive") {
		t.Fatalf("admin must see every archive: %s", data)
	}

	code, _ = env.request(t, http.MethodGet,
		"/api/v1/backups/archive/"+itoa(backup.ID)+"/download", bobToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("bob downloading a foreign archive = %d, want 404", code)
	}

	code, _ = env.request(t, http.MethodPost, "/api/v1/ssl/issue", bobToken,
		map[string]any{"site_id": aliceSite.ID, "domains": []string{"alice.local"}})
	if code != http.StatusNotFound {
		t.Fatalf("bob issuing a certificate for a foreign site = %d, want 404", code)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/ssl/issue", bobToken,
		map[string]any{"site_id": 0, "domains": []string{"everything.local"}})
	if code != http.StatusForbidden {
		t.Fatalf("bob issuing for all sites = %d, want 403", code)
	}
	_ = bob
}

// Per-user hosting permissions and quotas: a client may create sites only when
// allowed, never above the limit, and the limits apply to every creator.
func TestUserQuotas(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	admin := env.login(t, "admin", "admin-password")
	clientID := env.clientOwner(t)[0]
	clientToken := env.login(t, "client", "client-password-123")

	newSite := func(name, domain string) (int, []byte) {
		return env.request(t, http.MethodPost, "/api/v1/sites", clientToken, map[string]any{
			"name": name, "domain": domain, "preset_key": "symfony7",
		})
	}

	// Without the permission flag a client cannot create sites at all.
	code, data := newSite("mine", "mine.local")
	if code != http.StatusForbidden {
		t.Fatalf("site without permission = %d: %s", code, data)
	}

	// Grant the right with a limit of one site.
	code, data = env.request(t, http.MethodPatch, "/api/v1/users/"+itoa(clientID), admin, map[string]any{
		"can_create_sites": true, "limit_sites": 1,
	})
	if code != http.StatusOK {
		t.Fatalf("grant permission = %d: %s", code, data)
	}

	code, data = newSite("mine", "mine.local")
	if code != http.StatusCreated {
		t.Fatalf("first site = %d: %s", code, data)
	}
	code, data = newSite("mine2", "mine2.local")
	if code != http.StatusConflict || !strings.Contains(strings.ToLower(string(data)), "limit") {
		t.Fatalf("second site = %d: %s (want 409 limit)", code, data)
	}

	// The quotas endpoint reports the operator's own usage.
	code, data = env.request(t, http.MethodGet, "/api/v1/me/quotas", clientToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), `"sites":1`) {
		t.Fatalf("quotas = %d: %s", code, data)
	}

	// A database quota of 0 blocks creation before anything is provisioned.
	if code, data = env.request(t, http.MethodPatch, "/api/v1/users/"+itoa(clientID), admin,
		map[string]any{"limit_databases": 0}); code != http.StatusOK {
		t.Fatalf("set db quota = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/databases", clientToken,
		map[string]any{"name": "clientdb", "engine": "mysql"})
	if code != http.StatusConflict || !strings.Contains(strings.ToLower(string(data)), "limit") {
		t.Fatalf("database over quota = %d: %s (want 409 limit)", code, data)
	}

	// Invalid quota values are rejected instead of silently stored.
	code, data = env.request(t, http.MethodPatch, "/api/v1/users/"+itoa(clientID), admin,
		map[string]any{"limit_sites": -5})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid quota = %d: %s", code, data)
	}
}

func TestSitesAndPresetsAPI(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	owner := env.clientOwner(t)

	// Presets are seeded at daemon start.
	code, data := env.request(t, http.MethodGet, "/api/v1/presets", "", nil)
	if code != http.StatusOK {
		t.Fatalf("presets = %d: %s", code, data)
	}
	var presets []store.Preset
	if err := json.Unmarshal(data, &presets); err != nil {
		t.Fatal(err)
	}
	if len(presets) < 5 || !presets[0].IsSystem {
		t.Fatalf("bad preset list: %s", data)
	}

	// Invalid input.
	code, _ = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "BAD", "domain": "x.example.com", "preset_key": "symfony7",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid name = %d", code)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "demo", "domain": "demo.example.com", "preset_key": "missing",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("unknown preset = %d", code)
	}

	// Create a site and verify config generation through the fake helper.
	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "demo", "domain": "demo.example.com",
		"aliases": []string{"www.demo.example.com"}, "preset_key": "symfony7",
		"owner_ids":  owner,
		"directives": "    location /ping { return 200; }",
	})
	if code != http.StatusCreated {
		t.Fatalf("create site = %d: %s", code, data)
	}
	var site store.Site
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatal(err)
	}
	if site.PresetKey != "symfony7" || site.ConfigSnapshot == "" {
		t.Fatalf("bad site: %+v", site)
	}
	if !strings.Contains(site.ConfigSnapshot, "demo.example.com www.demo.example.com") ||
		!strings.Contains(site.ConfigSnapshot, "return 200;") {
		t.Fatalf("bad rendered config: %s", site.ConfigSnapshot)
	}
	if env.helper.reloads != 1 {
		t.Fatalf("nginx reloads = %d", env.helper.reloads)
	}
	if _, ok := env.helper.files[sites.ConfigPath(site.ID)]; !ok {
		t.Fatal("config was not written")
	}

	// Disk usage is measured by the root helper, not `du` as the daemon user.
	code, data = env.request(t, http.MethodGet, "/api/v1/sites/"+itoa(site.ID)+"/usage", "", nil)
	if code != http.StatusOK || !strings.Contains(string(data), `"site_bytes":1024`) || strings.Contains(string(data), `"error"`) {
		t.Fatalf("site usage = %d: %s", code, data)
	}

	// Per-site log policy: safe defaults, validation and the generated
	// logrotate fragment the panel's rotation timer consumes.
	if site.LogRotate != sites.LogRotateDaily || site.LogKeep != 5 || site.LogMaxMB != 100 {
		t.Fatalf("default log policy = %q/%d/%d", site.LogRotate, site.LogKeep, site.LogMaxMB)
	}
	if frag, ok := env.helper.files[sites.SiteLogrotatePath("demo")]; !ok ||
		!strings.Contains(string(frag), "rotate 5") || !strings.Contains(string(frag), "maxsize 100M") {
		t.Fatalf("default logrotate fragment = %q (exists=%v)", frag, ok)
	}
	logPath := "/api/v1/sites/" + strconv.FormatInt(site.ID, 10) + "/log-settings"
	if code, _ = env.request(t, http.MethodPut, logPath, "", map[string]any{
		"rotate": "minutely", "keep": 3, "max_mb": 10,
	}); code != http.StatusBadRequest {
		t.Fatalf("invalid log frequency = %d", code)
	}
	if code, data = env.request(t, http.MethodPut, logPath, "", map[string]any{
		"rotate": "hourly", "keep": 3, "max_mb": 25,
	}); code != http.StatusOK {
		t.Fatalf("update log settings = %d: %s", code, data)
	}
	frag := string(env.helper.files[sites.SiteLogrotatePath("demo")])
	if !strings.Contains(frag, "hourly") || !strings.Contains(frag, "maxsize 25M") || !strings.Contains(frag, "rotate 3") {
		t.Fatalf("logrotate fragment not regenerated:\n%s", frag)
	}
	if code, data = env.request(t, http.MethodGet, "/api/v1/sites/"+strconv.FormatInt(site.ID, 10), "", nil); code != http.StatusOK ||
		!strings.Contains(string(data), `"log_rotate":"hourly"`) || !strings.Contains(string(data), `"log_max_mb":25`) {
		t.Fatalf("site does not expose log policy: %d %s", code, data)
	}
	// Only administrators change a disk-safety policy.
	if code, _ = env.request(t, http.MethodPut, logPath, env.login(t, "client", "client-password-123"), map[string]any{
		"rotate": "daily", "keep": 5, "max_mb": 100,
	}); code != http.StatusForbidden {
		t.Fatalf("client changed log settings = %d", code)
	}

	// Applying again must be idempotent and produce a backup snapshot.
	code, data = env.request(t, http.MethodPost,
		"/api/v1/sites/"+strconv.FormatInt(site.ID, 10)+"/apply", "", nil)
	if code != http.StatusOK {
		t.Fatalf("apply = %d: %s", code, data)
	}
	for path := range env.helper.files {
		if strings.Contains(path, "/var/lib/base200/snapshots/") {
			goto foundSnapshot
		}
	}
	t.Fatal("no config snapshot was created")
foundSnapshot:

	// A preset in use cannot be deleted at all: it is a live dependency.
	symfony, err := env.store.GetPresetByKey(context.Background(), "symfony7")
	if err != nil {
		t.Fatal(err)
	}
	idPath := "/api/v1/presets/" + strconv.FormatInt(symfony.ID, 10)
	code, _ = env.request(t, http.MethodDelete, idPath, "", nil)
	if code != http.StatusConflict {
		t.Fatalf("delete in-use preset = %d", code)
	}
	// A system preset is never deletable, even when unused.
	code, _ = env.request(t, http.MethodDelete,
		"/api/v1/presets/"+strconv.FormatInt(mustPresetID(t, env, "laravel10"), 10), "", nil)
	if code != http.StatusConflict {
		t.Fatalf("delete system preset = %d", code)
	}
	got, _ := env.store.GetSiteByID(context.Background(), site.ID)
	if got.PresetKey != "symfony7" || got.ConfigSnapshot == "" {
		t.Fatalf("delete attempt broke site: %+v", got)
	}

	// A user-owned preset can be deleted when no site uses it.
	code, data = env.request(t, http.MethodPost,
		"/api/v1/presets/"+strconv.FormatInt(mustPresetID(t, env, "laravel10"), 10)+"/duplicate", "", nil)
	if code != http.StatusCreated {
		t.Fatalf("duplicate for delete = %d: %s", code, data)
	}
	var deletable store.Preset
	if err := json.Unmarshal(data, &deletable); err != nil {
		t.Fatal(err)
	}
	code, _ = env.request(t, http.MethodDelete,
		"/api/v1/presets/"+strconv.FormatInt(deletable.ID, 10), "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete unused custom preset = %d", code)
	}

	// Duplicate + restore defaults.
	laravel, err := env.store.GetPresetByKey(context.Background(), "laravel10")
	if err != nil {
		t.Fatal(err)
	}
	code, data = env.request(t, http.MethodPost,
		"/api/v1/presets/"+strconv.FormatInt(laravel.ID, 10)+"/duplicate", "", nil)
	if code != http.StatusCreated {
		t.Fatalf("duplicate = %d: %s", code, data)
	}
	var dup store.Preset
	if err := json.Unmarshal(data, &dup); err != nil {
		t.Fatal(err)
	}
	if dup.IsSystem || dup.OriginKey != "laravel10" || !strings.HasPrefix(dup.Key, "laravel10-copy") {
		t.Fatalf("bad duplicate: %+v", dup)
	}
	code, data = env.request(t, http.MethodPatch, idPath, "", map[string]any{"template": "broken"})
	if code != http.StatusOK {
		t.Fatalf("admin must be able to edit a system preset = %d: %s", code, data)
	}
	wp, _ := env.store.GetPresetByKey(context.Background(), "wordpress6")
	code, _ = env.request(t, http.MethodPatch,
		"/api/v1/presets/"+strconv.FormatInt(wp.ID, 10), "", map[string]any{"template": "broken"})
	if code != http.StatusOK {
		t.Fatalf("patch preset = %d", code)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/presets/restore-defaults", "", nil)
	// Three edits landed: symfony7 and wordpress6 were changed above.
	if code != http.StatusOK || !strings.Contains(string(data), `"restored":2`) {
		t.Fatalf("restore defaults = %d: %s", code, data)
	}
	wp, _ = env.store.GetPresetByKey(context.Background(), "wordpress6")
	if !strings.HasPrefix(wp.Template, "# Managed by Base200") {
		t.Fatal("system preset not restored")
	}
	if _, err := env.store.GetPresetByKey(context.Background(), "symfony7"); err != nil {
		t.Fatalf("deleted system preset was not recreated: %v", err)
	}

	// Deleting the site removes its config.
	code, _ = env.request(t, http.MethodDelete,
		"/api/v1/sites/"+strconv.FormatInt(site.ID, 10), "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete site = %d", code)
	}
	if _, ok := env.helper.files[sites.ConfigPath(site.ID)]; ok {
		t.Fatal("config file still present")
	}
}

func TestSiteApplyFailureRollsBack(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	env.helper.nginxValid = false
	code, data := env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "broken", "domain": "broken.example.com", "preset_key": "symfony6",
		"owner_ids": env.clientOwner(t),
	})
	if code != http.StatusBadGateway {
		t.Fatalf("create with invalid nginx config = %d: %s", code, data)
	}
	if list, _ := env.store.ListSites(context.Background()); len(list) != 0 {
		t.Fatalf("site row was not rolled back: %+v", list)
	}
	if len(env.helper.removed) == 0 {
		t.Fatal("site files were not cleaned up")
	}
}

func TestPHPAPI(t *testing.T) {
	env := newTestEnv(t, ModeLocal)

	code, data := env.request(t, http.MethodGet, "/api/v1/php/versions", "", nil)
	if code != http.StatusOK {
		t.Fatalf("versions = %d: %s", code, data)
	}
	var versions []store.PHPVersion
	if err := json.Unmarshal(data, &versions); err != nil {
		t.Fatal(err)
	}
	if len(versions) != 9 || versions[0].Installed {
		t.Fatalf("bad versions: %s", data)
	}
	defaultFound := false
	for _, v := range versions {
		if v.Version == "8.4" && v.Installed && v.IsDefault && v.Enabled {
			defaultFound = true
		}
	}
	if !defaultFound {
		t.Fatalf("8.4 must be installed/enabled/default: %s", data)
	}

	// EOL versions require explicit confirmation.
	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "old", "domain": "old.example.com", "preset_key": "symfony6", "php_version": "7.2",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "end-of-life") {
		t.Fatalf("EOL guard = %d: %s", code, data)
	}
	if err := env.store.SetPHPInstalled(context.Background(), "7.2", true); err != nil {
		t.Fatal(err)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "old", "domain": "old.example.com", "preset_key": "symfony6",
		"php_version": "7.2", "eol_confirmed": true,
		"owner_ids": env.clientOwner(t),
	})
	if code != http.StatusCreated {
		t.Fatalf("EOL confirmed create = %d: %s", code, data)
	}
	if !strings.Contains(string(data), "end-of-life") {
		t.Fatalf("no EOL warning in response: %s", data)
	}
	var oldSite store.Site
	if err := json.Unmarshal(data, &oldSite); err != nil {
		t.Fatal(err)
	}

	// Per-site settings are isolated in the PHP-FPM pool.
	code, data = env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "main", "domain": "main.example.com", "preset_key": "symfony7",
		"php_settings": map[string]string{"memory_limit": "512M"},
		"owner_ids":    env.clientOwner(t),
	})
	if code != http.StatusCreated {
		t.Fatalf("create with settings = %d: %s", code, data)
	}
	var main store.Site
	if err := json.Unmarshal(data, &main); err != nil {
		t.Fatal(err)
	}
	pool, ok := env.helper.files[sites.PoolPath(&main)]
	if !ok || !strings.Contains(string(pool), "php_admin_value[memory_limit] = 512M") {
		t.Fatalf("pool config missing setting: %s", pool)
	}
	if strings.Contains(string(pool), "base200-old") {
		t.Fatal("settings leaked between sites")
	}
	oldPool := env.helper.files[sites.PoolPath(&oldSite)]
	if strings.Contains(string(oldPool), "memory_limit") {
		t.Fatal("setting leaked into another site pool")
	}

	// Version management.
	code, data = env.request(t, http.MethodPatch, "/api/v1/php/versions/8.5", "", map[string]any{"is_default": true})
	if code != http.StatusBadRequest {
		t.Fatalf("default uninstalled = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/php/versions/8.5/install", "", nil)
	if code != http.StatusAccepted {
		t.Fatalf("install job = %d: %s", code, data)
	}
	jobs, _ := env.store.ListJobs(context.Background(), 50)
	var installJobs []store.Job
	for _, job := range jobs {
		if job.Type == "php.install" {
			installJobs = append(installJobs, job)
		}
	}
	if len(installJobs) != 1 {
		t.Fatalf("php.install jobs = %+v (all jobs: %+v)", installJobs, jobs)
	}
	code, data = env.request(t, http.MethodPatch, "/api/v1/php/versions/8.4", "", map[string]any{"status": "eol"})
	if code != http.StatusOK {
		t.Fatalf("metadata override = %d: %s", code, data)
	}
	var v store.PHPVersion
	if err := json.Unmarshal(data, &v); err != nil || v.MetadataSource != "manual" || v.Status != "eol" {
		t.Fatalf("override = %+v err=%v", v, err)
	}

	// Modules.
	code, data = env.request(t, http.MethodGet, "/api/v1/php/versions/8.4/modules", "", nil)
	if code != http.StatusOK {
		t.Fatalf("modules = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPatch,
		"/api/v1/php/versions/8.4/modules/redis", "", map[string]bool{"enabled": true})
	if code != http.StatusOK || !strings.Contains(string(data), `"enabled":true`) {
		t.Fatalf("enable module = %d: %s", code, data)
	}
	m, _ := env.store.GetPHPModule(context.Background(), "8.4", "redis")
	if !m.Enabled {
		t.Fatal("module not enabled in DB")
	}
}

func TestSFTPAndOwnerCheck(t *testing.T) {
	env := newTestEnv(t, ModeRemote)

	admin := env.login(t, "admin", "admin-password")
	if _, err := env.store.CreateUser(context.Background(), "bob", "", mustHash(t, "bob-password-123"), "user"); err != nil {
		t.Fatal(err)
	}

	code, data := env.request(t, http.MethodPost, "/api/v1/sites", admin, map[string]any{
		"name": "shared", "domain": "shared.local", "preset_key": "symfony7",
	})
	if code != http.StatusCreated {
		t.Fatalf("create site = %d: %s", code, data)
	}
	var site store.Site
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatal(err)
	}
	bob, err := env.store.GetUserByUsername(context.Background(), "bob")
	if err != nil {
		t.Fatal(err)
	}

	code, _ = env.request(t, http.MethodPut,
		"/api/v1/users/"+strconv.FormatInt(bob.ID, 10)+"/sites", admin,
		map[string]any{"site_ids": []int64{site.ID}})
	if code != http.StatusOK {
		t.Fatalf("assign = %d", code)
	}
	ids, err := env.store.UserSiteIDs(context.Background(), bob.ID)
	if err != nil || len(ids) != 1 {
		t.Fatalf("ids = %v err=%v", ids, err)
	}

	bobToken := env.login(t, "bob", "bob-password-123")
	code, data = env.request(t, http.MethodGet, "/api/v1/sites", bobToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "shared") {
		t.Fatalf("bob sites = %d %s", code, data)
	}
	code, _ = env.request(t, http.MethodGet,
		"/api/v1/sites/"+strconv.FormatInt(site.ID, 10), bobToken, nil)
	if code != http.StatusOK {
		t.Fatalf("bob own site = %d", code)
	}
	code, _ = env.request(t, http.MethodGet, "/api/v1/sites/9999", bobToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("bob foreign site = %d", code)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/sites", bobToken, map[string]any{
		"name": "forbidden", "domain": "forbidden.local", "preset_key": "symfony7",
	})
	if code != http.StatusForbidden {
		t.Fatalf("bob create = %d", code)
	}

	code, data = env.request(t, http.MethodPost, "/api/v1/sftp", admin, map[string]any{
		"user_id": bob.ID, "site_id": site.ID, "password": "sftp-pass-123",
	})
	if code != http.StatusCreated {
		t.Fatalf("create sftp = %d: %s", code, data)
	}
	var resp struct {
		Account  store.SFTPAccount `json:"account"`
		Password string            `json:"password"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Account.Username != "b2s-bob" || resp.Password != "sftp-pass-123" {
		t.Fatalf("response = %+v", resp)
	}
	sshd, ok := env.helper.files["/etc/ssh/sshd_config.d/base200.conf"]
	if !ok || !strings.Contains(string(sshd), "Match User b2s-bob") ||
		!strings.Contains(string(sshd), "ForceCommand internal-sftp") {
		t.Fatalf("sshd config = %s", sshd)
	}
	code, data = env.request(t, http.MethodGet, "/api/v1/sftp", bobToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "b2s-bob") {
		t.Fatalf("bob sftp list = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodGet,
		"/api/v1/sftp/"+strconv.FormatInt(resp.Account.ID, 10), bobToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "b2s-bob") {
		t.Fatalf("bob sftp get = %d %s", code, data)
	}
	code, data = env.request(t, http.MethodPost,
		"/api/v1/sftp/"+strconv.FormatInt(resp.Account.ID, 10)+"/reset-password", bobToken, nil)
	if code != http.StatusOK || !strings.Contains(string(data), "password") {
		t.Fatalf("bob reset sftp password = %d %s", code, data)
	}
	code, _ = env.request(t, http.MethodPatch,
		"/api/v1/sftp/"+strconv.FormatInt(resp.Account.ID, 10), bobToken,
		map[string]any{"is_active": true})
	if code != http.StatusOK {
		t.Fatalf("bob update sftp = %d", code)
	}
	// A custom login without a b2s- prefix and without a site label.
	code, data = env.request(t, http.MethodPost, "/api/v1/sftp", admin, map[string]any{
		"user_id": bob.ID, "username": "bob-ftp", "password": "sftp-pass-456",
	})
	if code != http.StatusCreated || !strings.Contains(string(data), "bob-ftp") {
		t.Fatalf("create custom sftp = %d: %s", code, data)
	}
	var custom struct {
		Account store.SFTPAccount `json:"account"`
	}
	_ = json.Unmarshal(data, &custom)
	if custom.Account.SiteID != 0 {
		t.Fatalf("site must be optional: %+v", custom.Account)
	}
	code, _ = env.request(t, http.MethodDelete,
		"/api/v1/sftp/"+strconv.FormatInt(custom.Account.ID, 10), admin, nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete custom sftp = %d", code)
	}
	// The owner may delete their own extra login; this used to fail for
	// non-admins and with "currently used by process N" on the host.
	code, _ = env.request(t, http.MethodDelete,
		"/api/v1/sftp/"+strconv.FormatInt(resp.Account.ID, 10), bobToken, nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete own sftp = %d", code)
	}
	if list, _ := env.store.ListSFTPAccounts(context.Background(), 0); len(list) != 0 {
		t.Fatalf("accounts after delete = %+v", list)
	}
}

func TestServicesAPI(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	code, data := env.request(t, http.MethodGet, "/api/v1/services", "", nil)
	if code != http.StatusOK {
		t.Fatalf("services = %d: %s", code, data)
	}
	var list []store.Service
	if err := json.Unmarshal(data, &list); err != nil || len(list) != 5 {
		t.Fatalf("services: %s err=%v", data, err)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/services/redis/install", "", nil)
	if code != http.StatusAccepted {
		t.Fatalf("install = %d: %s", code, data)
	}
	// The install runs as an async job; mark it done so the action guard sees
	// an installed service (restarting a missing unit is rejected with 409).
	if err := env.store.SetServiceInstalled(context.Background(), "redis", true); err != nil {
		t.Fatal(err)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/services/redis/action", "",
		map[string]string{"action": "restart"})
	if code != http.StatusOK {
		t.Fatalf("restart = %d", code)
	}
	code, data = env.request(t, http.MethodPatch, "/api/v1/services/redis", "",
		map[string]any{"port": 6380, "memory_mb": 512, "password": "s3cret-pass-123"})
	if code != http.StatusOK || !strings.Contains(string(data), "6380") {
		t.Fatalf("config = %d: %s", code, data)
	}
	if strings.Contains(string(data), "s3cret-pass-123") || strings.Contains(string(data), "requirepass") ||
		strings.Contains(string(data), `"config"`) {
		t.Fatalf("service response leaked config/password: %s", data)
	}
	cfg, ok := env.helper.files["/etc/redis/redis.conf"]
	if !ok || !strings.Contains(string(cfg), "port 6380") ||
		!strings.Contains(string(cfg), "requirepass s3cret-pass-123") {
		t.Fatalf("redis config = %s", cfg)
	}
	stored, err := env.store.GetService(context.Background(), "redis")
	if err != nil {
		t.Fatal(err)
	}
	if stored.Config != "" || stored.Password == "s3cret-pass-123" {
		t.Fatalf("redis secret persisted in DB: %+v", stored)
	}
	// A second update must decrypt the stored password and keep requirepass
	// in the rendered config (used for rollback as well).
	code, data = env.request(t, http.MethodPatch, "/api/v1/services/redis", "",
		map[string]any{"port": 6381})
	if code != http.StatusOK {
		t.Fatalf("second config = %d: %s", code, data)
	}
	cfg = env.helper.files["/etc/redis/redis.conf"]
	if !strings.Contains(string(cfg), "port 6381") ||
		!strings.Contains(string(cfg), "requirepass s3cret-pass-123") {
		t.Fatalf("redis config after second patch = %s", cfg)
	}
}

func TestSSLAPI(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	code, _ := env.request(t, http.MethodPost, "/api/v1/ssl/issue", "", map[string]any{
		"site_id": 0, "domains": []string{"panel.example.com"}, "dry_run": true,
	})
	// Certbot is not installed in the test container: only dry-run plumbing
	// is exercised via the fake helper in the dedicated helper test below.
	if code != http.StatusOK && code != http.StatusBadGateway {
		t.Fatalf("dry run = %d", code)
	}

	// Seed a certificate directly and verify the API projection.
	cert, err := env.store.CreateCertificate(context.Background(), 0,
		[]string{"panel.example.com"}, "/etc/letsencrypt/live/panel.example.com/fullchain.pem",
		"/etc/letsencrypt/live/panel.example.com/privkey.pem", "2030-01-01T00:00:00Z", "Fake")
	if err != nil {
		t.Fatal(err)
	}
	code, data := env.request(t, http.MethodGet, "/api/v1/ssl/certificates", "", nil)
	if code != http.StatusOK || !strings.Contains(string(data), "panel.example.com") {
		t.Fatalf("certificates = %d %s", code, data)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/system/ssl/renewed", "", nil)
	if code != http.StatusOK {
		t.Fatalf("renewed hook = %d", code)
	}
	got, _ := env.store.GetCertificate(context.Background(), cert.ID)
	if got.RenewedAt == "" {
		t.Fatal("renewed_at not set")
	}
}

// Shared Redis/RabbitMQ credentials are server-wide, so clients must never
// receive them from the connections endpoint.
func TestServiceConnectionsRequireAdmin(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	hash, _ := auth.HashPassword("client-password")
	if _, err := env.store.CreateUser(context.Background(), "client1", "c1@example.com", hash, "user"); err != nil {
		t.Fatal(err)
	}
	clientToken := env.login(t, "client1", "client-password")
	if code, data := env.request(t, http.MethodGet, "/api/v1/services/connections", clientToken, nil); code != http.StatusForbidden {
		t.Fatalf("client connections = %d: %s, want 403", code, data)
	}
	adminToken := env.login(t, "admin", "admin-password")
	if code, data := env.request(t, http.MethodGet, "/api/v1/services/connections", adminToken, nil); code != http.StatusOK {
		t.Fatalf("admin connections = %d: %s", code, data)
	}
}

func TestWebFeaturesAndSecurityAPI(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	code, data := env.request(t, http.MethodPost, "/api/v1/sites", "", map[string]any{
		"name": "features", "domain": "features.local", "preset_key": "symfony7",
		"owner_ids": env.clientOwner(t),
	})
	if code != http.StatusCreated {
		t.Fatalf("create = %d: %s", code, data)
	}
	var site store.Site
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatal(err)
	}
	code, data = env.request(t, http.MethodPut,
		"/api/v1/sites/"+strconv.FormatInt(site.ID, 10)+"/features", "",
		map[string]any{"features": map[string]any{
			"gzip":        map[string]string{"enabled": "1"},
			"maintenance": map[string]string{"enabled": "1"},
		}})
	if code != http.StatusOK {
		t.Fatalf("features = %d: %s", code, data)
	}
	cfg := env.helper.files[sites.ConfigPath(site.ID)]
	if !strings.Contains(string(cfg), "gzip on;") || !strings.Contains(string(cfg), "return 503;") {
		t.Fatalf("config missing features: %s", cfg)
	}
	code, _ = env.request(t, http.MethodGet, "/api/v1/security/banned", "", nil)
	if code != http.StatusOK {
		t.Fatalf("banned = %d", code)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/security/ufw", "",
		map[string]any{"action": "status"})
	if code != http.StatusOK {
		t.Fatalf("ufw = %d", code)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/cron", "", map[string]any{
		"user_id": 1, "schedule": "*/5 * * * *", "command": "/usr/bin/true",
	})
	if code != http.StatusCreated {
		t.Fatalf("cron = %d: %s", code, data)
	}
	cronFile, ok := env.helper.files["/etc/cron.d/base200-1"]
	if !ok || !strings.Contains(string(cronFile), "*/5 * * * *") {
		t.Fatalf("cron file = %s", cronFile)
	}
}

func TestBackupsAPI(t *testing.T) {
	env := newTestEnv(t, ModeLocal)
	db, err := env.store.CreateDatabase(context.Background(), "daily_db", "mysql", 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	site, err := env.store.CreateSite(context.Background(), "demo", "demo.example", nil,
		"/var/www/users/admin/sites/demo", "php", "8.4", "index.php", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	code, data := env.request(t, http.MethodPost, "/api/v1/backups/policies", "", map[string]any{
		"owner_id": 1, "name": "daily", "site_ids": []int64{site.ID}, "db_ids": []int64{db.ID},
		"schedule": "0 3 * * *",
	})
	if code != http.StatusCreated {
		t.Fatalf("policy = %d: %s", code, data)
	}
	var p store.BackupPolicy
	if err := json.Unmarshal(data, &p); err != nil {
		t.Fatal(err)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/run", "",
		map[string]int64{"policy_id": p.ID})
	if code != http.StatusAccepted {
		t.Fatalf("run = %d: %s", code, data)
	}
	// One queued record per selected site and database appears immediately.
	code, data = env.request(t, http.MethodGet, "/api/v1/backups", "", nil)
	if code != http.StatusOK || !strings.HasPrefix(string(data), "[") {
		t.Fatalf("backups = %d %s", code, data)
	}
	var queued []store.Backup
	if err := json.Unmarshal(data, &queued); err != nil {
		t.Fatal(err)
	}
	if len(queued) != 2 {
		t.Fatalf("queued backups = %+v", queued)
	}
	targets := map[string]store.Backup{}
	for _, b := range queued {
		if b.Status != "queued" {
			t.Fatalf("backup status = %q, want queued", b.Status)
		}
		targets[b.TargetType] = b
	}
	if b, ok := targets["site"]; !ok || b.TargetID != site.ID || b.Name != "demo.example" {
		t.Fatalf("site backup = %+v", b)
	}
	if b, ok := targets["database"]; !ok || b.TargetID != db.ID || b.Name != "daily_db" {
		t.Fatalf("database backup = %+v", b)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/system/backups", "", nil)
	if code != http.StatusAccepted {
		t.Fatalf("panel backup = %d: %s", code, data)
	}

	path := "/var/lib/base200/backups/" + p.Name + "/1/data.tar.gz"
	b, err := env.store.CreateBackup(context.Background(), p.ID, "sites", p.Name, path)
	if err != nil {
		t.Fatal(err)
	}
	code, data = env.request(t, http.MethodDelete, "/api/v1/backups/archive/"+strconv.FormatInt(b.ID, 10), "", nil)
	if code != http.StatusNoContent {
		t.Fatalf("delete = %d: %s", code, data)
	}
	if _, err := env.store.GetBackup(context.Background(), b.ID); err == nil {
		t.Fatal("backup record still present after delete")
	}
	if _, ok := env.helper.files[path]; ok {
		t.Fatal("archive file still present after delete")
	}
}

func TestBackupPolicyClientOwnership(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	ctx := context.Background()
	admin := env.login(t, "admin", "admin-password")
	adminUser, err := env.store.GetUserByUsername(ctx, "admin")
	if err != nil {
		t.Fatal(err)
	}

	mkClient := func(name string) (*store.User, *store.Site, *store.Database) {
		user, err := env.store.CreateUser(ctx, name, "", mustHash(t, name+"-password-123"), "user")
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		code, data := env.request(t, http.MethodPost, "/api/v1/sites", admin, map[string]any{
			"name": name + "site", "domain": name + ".local", "preset_key": "symfony7",
			"owner_ids": []int64{user.ID},
		})
		if code != http.StatusCreated {
			t.Fatalf("site for %s = %d: %s", name, code, data)
		}
		var site store.Site
		if err := json.Unmarshal(data, &site); err != nil {
			t.Fatal(err)
		}
		db, err := env.store.CreateDatabase(ctx, name+"_db", "mysql", user.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		return user, &site, db
	}
	alice, aliceSite, aliceDB := mkClient("alice")
	bob, bobSite, bobDB := mkClient("bob")
	aliceToken := env.login(t, "alice", "alice-password-123")
	bobToken := env.login(t, "bob", "bob-password-123")

	// A client can create a policy for their own data even if the body tries
	// to assign another owner; owner_id is forced to the authenticated user.
	code, data := env.request(t, http.MethodPost, "/api/v1/backups/policies", aliceToken, map[string]any{
		"owner_id": bob.ID, "name": "alice-nightly",
		"site_ids": []int64{aliceSite.ID}, "db_ids": []int64{aliceDB.ID},
		"schedule": "0 3 * * *", "retention": 5, "compression_level": 4,
	})
	if code != http.StatusCreated {
		t.Fatalf("alice create policy = %d: %s", code, data)
	}
	var alicePolicy store.BackupPolicy
	if err := json.Unmarshal(data, &alicePolicy); err != nil {
		t.Fatal(err)
	}
	if alicePolicy.OwnerID != alice.ID {
		t.Fatalf("owner_id = %d, want %d", alicePolicy.OwnerID, alice.ID)
	}

	// Foreign data and empty targets are rejected for a client policy.
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", aliceToken, map[string]any{
		"owner_id": alice.ID, "name": "foreign", "site_ids": []int64{bobSite.ID},
		"db_ids": []int64{}, "schedule": "0 3 * * *",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "does not belong") {
		t.Fatalf("alice foreign site = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", aliceToken, map[string]any{
		"owner_id": alice.ID, "name": "foreign-db", "site_ids": []int64{},
		"db_ids": []int64{bobDB.ID}, "schedule": "0 3 * * *",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "does not belong") {
		t.Fatalf("alice foreign db = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", aliceToken, map[string]any{
		"owner_id": alice.ID, "name": "empty", "site_ids": []int64{}, "db_ids": []int64{},
		"schedule": "0 3 * * *",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "at least one") {
		t.Fatalf("alice empty targets = %d: %s", code, data)
	}
	// An admin policy also requires at least one target and a valid owner.
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", admin, map[string]any{
		"owner_id": adminUser.ID, "name": "empty-admin", "site_ids": []int64{}, "db_ids": []int64{},
		"schedule": "0 3 * * *",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "at least one") {
		t.Fatalf("admin empty targets = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", admin, map[string]any{
		"name": "no-owner", "site_ids": []int64{aliceSite.ID}, "db_ids": []int64{},
		"schedule": "0 3 * * *",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "owner_id") {
		t.Fatalf("admin missing owner = %d: %s", code, data)
	}
	// Client-owned policies are limited to that client's data on update too.
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", admin, map[string]any{
		"owner_id": alice.ID, "name": "alice-for-bob", "site_ids": []int64{bobSite.ID},
		"db_ids": []int64{}, "schedule": "0 3 * * *",
	})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "does not belong") {
		t.Fatalf("admin client-owned foreign site = %d: %s", code, data)
	}

	// A policy owned by the admin may span every user's sites and databases.
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/policies", admin, map[string]any{
		"owner_id": adminUser.ID, "name": "global-admin",
		"site_ids": []int64{aliceSite.ID, bobSite.ID},
		"db_ids":   []int64{aliceDB.ID, bobDB.ID},
		"schedule": "0 4 * * *",
	})
	if code != http.StatusCreated {
		t.Fatalf("admin global policy = %d: %s", code, data)
	}
	var adminPolicy store.BackupPolicy
	if err := json.Unmarshal(data, &adminPolicy); err != nil {
		t.Fatal(err)
	}
	if adminPolicy.OwnerID != adminUser.ID || len(adminPolicy.SiteIDs) != 2 || len(adminPolicy.DBIDs) != 2 {
		t.Fatalf("admin policy = %+v", adminPolicy)
	}

	// Alice can update, run and delete her own policy, but not Bob's policy.
	code, data = env.request(t, http.MethodPatch, "/api/v1/backups/policies/"+itoa(alicePolicy.ID), aliceToken,
		map[string]any{"name": "alice-updated", "schedule": "0 5 * * *"})
	if code != http.StatusOK || !strings.Contains(string(data), "alice-updated") {
		t.Fatalf("alice update policy = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPatch, "/api/v1/backups/policies/"+itoa(alicePolicy.ID), aliceToken,
		map[string]any{"site_ids": []int64{bobSite.ID}})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "does not belong") {
		t.Fatalf("alice patch foreign site = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/run", aliceToken,
		map[string]any{"policy_id": alicePolicy.ID})
	if code != http.StatusAccepted {
		t.Fatalf("alice run own policy = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPatch, "/api/v1/backups/policies/"+itoa(adminPolicy.ID), aliceToken,
		map[string]any{"name": "hijack"})
	if code != http.StatusNotFound {
		t.Fatalf("alice update admin policy = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodPost, "/api/v1/backups/run", aliceToken,
		map[string]any{"policy_id": adminPolicy.ID})
	if code != http.StatusNotFound {
		t.Fatalf("alice run admin policy = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodDelete, "/api/v1/backups/policies/"+itoa(adminPolicy.ID), aliceToken, nil)
	if code != http.StatusNotFound {
		t.Fatalf("alice delete admin policy = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodGet, "/api/v1/backups/policies", bobToken, nil)
	if code != http.StatusOK || strings.Contains(string(data), "alice-updated") || strings.Contains(string(data), "global-admin") {
		t.Fatalf("bob sees foreign policies = %d: %s", code, data)
	}
	code, data = env.request(t, http.MethodDelete, "/api/v1/backups/policies/"+itoa(alicePolicy.ID), aliceToken, nil)
	if code != http.StatusNoContent {
		t.Fatalf("alice delete own policy = %d: %s", code, data)
	}
}

func mustPresetID(t *testing.T, env *testEnv, key string) int64 {
	t.Helper()
	p, err := env.store.GetPresetByKey(context.Background(), key)
	if err != nil {
		t.Fatalf("preset %s: %v", key, err)
	}
	return p.ID
}

// Presets are an administrator-only feature: a client must never control raw
// nginx template text. Clients only see and select shared (owner_id = 0)
// presets, and all preset mutations are rejected with 403.
func TestPresetOwnership(t *testing.T) {
	env := newTestEnv(t, ModeRemote)
	hash, _ := auth.HashPassword("client-password")
	ctx := context.Background()
	if _, err := env.store.CreateUser(ctx, "client1", "c1@example.com", hash, "user"); err != nil {
		t.Fatal(err)
	}
	t1 := env.login(t, "client1", "client-password")

	code, _ := env.request(t, http.MethodPost, "/api/v1/presets", t1, map[string]any{
		"key": "client1-tpl", "name": "Client one", "template": "server {}",
	})
	if code != http.StatusForbidden {
		t.Fatalf("client create preset = %d, want 403", code)
	}

	shared := mustPresetID(t, env, "default")
	code, data := env.request(t, http.MethodGet, "/api/v1/presets", t1, nil)
	if code != http.StatusOK || !strings.Contains(string(data), `"key":"default"`) {
		t.Fatalf("client list shared presets = %d: %s", code, data)
	}
	code, _ = env.request(t, http.MethodPatch, "/api/v1/presets/"+strconv.FormatInt(shared, 10), t1,
		map[string]any{"template": "server { return 200; }"})
	if code != http.StatusForbidden {
		t.Fatalf("client patch preset = %d, want 403", code)
	}
	code, _ = env.request(t, http.MethodDelete, "/api/v1/presets/"+strconv.FormatInt(shared, 10), t1, nil)
	if code != http.StatusForbidden {
		t.Fatalf("client delete preset = %d, want 403", code)
	}
	code, _ = env.request(t, http.MethodPost, "/api/v1/presets/"+strconv.FormatInt(shared, 10)+"/duplicate", t1, nil)
	if code != http.StatusForbidden {
		t.Fatalf("client duplicate preset = %d, want 403", code)
	}
}

// SSH access for a panel account: the init password/keys are optional, but a
// first-time enable needs at least one credential; the key is exposed back to
// the admin form and the UNIX account is configured through the helper.
func TestUserSSHAccess(t *testing.T) {
	env := newTestEnv(t, ModeLocal)

	code, data := env.request(t, http.MethodPost, "/api/v1/users", "", map[string]any{
		"username": "sshuser", "password": "password-123", "role": "user",
	})
	if code != http.StatusCreated {
		t.Fatalf("create user = %d: %s", code, data)
	}
	var created struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &created); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/users/" + strconv.FormatInt(created.ID, 10)

	// No password and no key: refuse to enable a shell nobody can log into.
	code, data = env.request(t, http.MethodPatch, path, "", map[string]any{"ssh_access": true})
	if code != http.StatusBadRequest || !strings.Contains(string(data), "ssh_credentials_required") {
		t.Fatalf("enable without credentials = %d: %s", code, data)
	}

	const key = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestKeyForBase200 admin@test"
	code, data = env.request(t, http.MethodPatch, path, "", map[string]any{
		"ssh_access": true, "ssh_public_key": key,
	})
	if code != http.StatusOK {
		t.Fatalf("enable with key = %d: %s", code, data)
	}
	var view struct {
		SSHAccess    bool   `json:"ssh_access"`
		SSHPublicKey string `json:"ssh_public_key"`
	}
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatal(err)
	}
	if !view.SSHAccess || view.SSHPublicKey != key {
		t.Fatalf("ssh view = %+v", view)
	}
	if len(env.helper.sshCalls) == 0 || !strings.Contains(env.helper.sshCalls[len(env.helper.sshCalls)-1], "|true||"+key) {
		t.Fatalf("helper calls = %v", env.helper.sshCalls)
	}

	// Changing the password also sets the UNIX/SFTP password.
	code, data = env.request(t, http.MethodPatch, path, "", map[string]any{"password": "new-password-123"})
	if code != http.StatusOK {
		t.Fatalf("password update = %d: %s", code, data)
	}
	if last := env.helper.sshCalls[len(env.helper.sshCalls)-1]; !strings.Contains(last, "|true|new-password-123|") {
		t.Fatalf("password was not synced to UNIX: %s", last)
	}

	// Clearing the key removes authorized_keys but keeps the shell flag.
	code, data = env.request(t, http.MethodPatch, path, "", map[string]any{"ssh_public_key": ""})
	if code != http.StatusOK {
		t.Fatalf("clear key = %d: %s", code, data)
	}
	if last := env.helper.sshCalls[len(env.helper.sshCalls)-1]; !strings.HasSuffix(last, "|true") {
		t.Fatalf("key was not cleared: %s", last)
	}

	// Disabling SSH returns the account to the SFTP-only configuration.
	code, data = env.request(t, http.MethodPatch, path, "", map[string]any{"ssh_access": false})
	if code != http.StatusOK {
		t.Fatalf("disable ssh = %d: %s", code, data)
	}
	if last := env.helper.sshCalls[len(env.helper.sshCalls)-1]; !strings.Contains(last, "|false|") {
		t.Fatalf("disable not applied: %s", last)
	}

	// A panel administrator has no b2u-* UNIX account. Changing the panel
	// password must still succeed instead of failing on the missing account.
	code, data = env.request(t, http.MethodPatch, "/api/v1/users/1", "", map[string]any{
		"password": "admin-new-password-123",
	})
	if code != http.StatusOK {
		t.Fatalf("admin password without system user = %d: %s", code, data)
	}
}
