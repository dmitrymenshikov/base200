package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dmitrymenshikov/base200/internal/build"
)

// testMirror serves release artifacts over httptest. The production code
// builds its own mirror struct; tests use the same shape so no network access
// outside the test server is needed.
type testMirror struct {
	server *httptest.Server
	mu     sync.Mutex
	hits   map[string]int
}

func newTestMirror(files map[string][]byte) *testMirror {
	m := &testMirror{hits: map[string]int{}}
	m.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		m.mu.Lock()
		m.hits[name]++
		m.mu.Unlock()
		data, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	}))
	return m
}

func (m *testMirror) mirror() updateMirror {
	return updateMirror{remote: true, baseURL: m.server.URL, arch: runtime.GOARCH}
}

func (m *testMirror) hitCount(name string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.hits[name]
}

func makeWebTar(t *testing.T) []byte {
	t.Helper()
	files := map[string]string{
		"composer.json":    `{"name":"base200/web"}`,
		"public/index.php": "new-web",
		".env.local":       "SECRET=from-archive\n",
		"var/.gitkeep":     "",
	}
	names := []string{".env.local", "composer.json", "public/index.php", "var/.gitkeep"}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range names {
		content := files[name]
		header := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newSignedMirror(t *testing.T, version string, tamperHash, omitSignature, badSignature bool) (*testMirror, *rsa.PrivateKey) {
	t.Helper()
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	lines := []string{}
	add := func(name string, data []byte) {
		digest := sha256.Sum256(data)
		lines = append(lines, fmt.Sprintf("%x  %s\n", digest, name))
		files[name] = data
	}
	files["VERSION"] = []byte(version + "\n")
	binary := []byte(version + " (commit test)\n")
	for _, name := range binaryArtifacts {
		add(name+"-"+runtime.GOARCH, binary)
	}
	add("base200-web-"+runtime.GOARCH+".tar.gz", makeWebTar(t))
	if tamperHash {
		lines[0] = strings.Repeat("0", 64) + "  " + binaryArtifacts[0] + "-" + runtime.GOARCH + "\n"
	}
	sums := []byte(strings.Join(lines, ""))
	files["SHA256SUMS"] = sums
	if !omitSignature {
		digest := sha256.Sum256(sums)
		sig, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		if badSignature {
			sig[0] ^= 0xff
		}
		files["SHA256SUMS.sig"] = sig
	}
	m := newTestMirror(files)
	t.Cleanup(m.server.Close)
	return m, privateKey
}

type testHost struct {
	failMigration bool
	commands      []string
}

func (h *testHost) run(name string, args ...string) ([]byte, error) {
	h.commands = append(h.commands, name+" "+strings.Join(args, " "))
	if len(args) > 0 && args[0] == "version" {
		data, err := os.ReadFile(name)
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(string(data))
		if len(fields) == 0 {
			return nil, fmt.Errorf("binary %s contains no version", name)
		}
		return []byte(fields[0] + " (commit test)\n"), nil
	}
	switch name {
	case "/bin/tar":
		archive, dest := "", ""
		for i, arg := range args {
			if arg == "-xzf" && i+1 < len(args) {
				archive = args[i+1]
			}
			if arg == "-C" && i+1 < len(args) {
				dest = args[i+1]
			}
		}
		return nil, extractTestTar(archive, dest)
	case "/bin/chown", "/bin/chmod", "/usr/bin/systemctl":
		return nil, nil
	case "/bin/su":
		if h.failMigration {
			return []byte("migration failed"), fmt.Errorf("exit status 1")
		}
		return nil, nil
	default:
		if len(args) > 0 && args[0] == "status" && strings.HasSuffix(name, "/base200") {
			return []byte("Base200: работает\n"), nil
		}
		return nil, fmt.Errorf("unexpected command %s %v", name, args)
	}
}

func extractTestTar(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	reader := tar.NewReader(gz)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := safeArchivePath(header.Name); err != nil {
			return err
		}
		path := filepath.Join(dest, header.Name)
		if header.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		data, err := io.ReadAll(reader)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, data, os.FileMode(header.Mode)); err != nil {
			return err
		}
	}
}

func setupTestEnv(t *testing.T, pub *rsa.PublicKey) (*updateEnv, *testHost) {
	t.Helper()
	root := t.TempDir()
	host := &testHost{}
	env := &updateEnv{
		userBinDir:    filepath.Join(root, "usr/local/bin"),
		serviceBinDir: filepath.Join(root, "usr/lib/base200"),
		webRoot:       filepath.Join(root, "usr/share/base200/web"),
		stateDir:      filepath.Join(root, "var/lib/base200"),
		runDir:        filepath.Join(root, "run/base200"),
		phpDefault:    "8.4",
		panelPort:     "8080",
		publicKey:     pub,
		out:           io.Discard,
		run:           host.run,
		httpGet:       func(string) (int, error) { return 200, nil },
		chown:         func(string, int, int) error { return nil },
		now:           func() time.Time { return time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC) },
	}
	for _, dest := range env.targets() {
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"public", "var"} {
		if err := os.MkdirAll(filepath.Join(env.webRoot, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(env.webRoot, "public/index.php"), "old-web", 0o644)
	writeTestFile(t, filepath.Join(env.webRoot, ".env.local"), "SECRET=keep\n", 0o600)
	writeTestFile(t, filepath.Join(env.webRoot, "var/state.txt"), "state", 0o644)
	return env, host
}

func writeTestFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestVerifyUpdateSignatureAndHashes(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("00112233445566778899aabbccddeeff  base200-amd64\n")
	digest := sha256.Sum256(data)
	sig, err := rsa.SignPKCS1v15(rand.Reader, privateKey, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyUpdateSignature(&privateKey.PublicKey, data, sig); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := verifyUpdateSignature(&privateKey.PublicKey, []byte("tampered"), sig); err == nil {
		t.Fatal("tampered SHA256SUMS accepted")
	}
	if err := verifyUpdateSignature(nil, data, sig); err == nil {
		t.Fatal("nil public key accepted")
	}
	// The embedded key must be parseable; tests pass their own key instead.
	if _, err := parseUpdatePublicKey(updatePubKeyPEM); err != nil {
		t.Fatalf("embedded public key: %v", err)
	}
}

func TestUpdateSignedMirror(t *testing.T) {
	m, privateKey := newSignedMirror(t, "9.9.9", false, false, false)
	env, _ := setupTestEnv(t, &privateKey.PublicKey)
	if err := env.runUpdate(m.mirror(), "9.9.9", false); err != nil {
		t.Fatalf("update failed: %v", err)
	}
	for _, dest := range env.targets() {
		if !strings.Contains(readTestFile(t, dest), "9.9.9") {
			t.Fatalf("%s was not replaced", dest)
		}
	}
	if got := readTestFile(t, filepath.Join(env.webRoot, "public/index.php")); got != "new-web" {
		t.Fatalf("web file = %q", got)
	}
	envPath := filepath.Join(env.webRoot, ".env.local")
	if got := readTestFile(t, envPath); got != "SECRET=keep\n" {
		t.Fatalf(".env.local = %q", got)
	}
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o640 {
		t.Fatalf(".env.local mode = %o, want 640", perm)
	}
	if _, err := os.Stat(filepath.Join(env.webRoot, "var/state.txt")); err == nil {
		t.Fatal("old var/ was not moved aside")
	}
	if _, err := os.Stat(filepath.Join(env.webRoot, "var")); err != nil {
		t.Fatalf("new var/ missing: %v", err)
	}
	statePath := filepath.Join(env.stateDir, "installed.json")
	var state installedState
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	if state.Core != "9.9.9" || state.Web != "9.9.9" || state.Result != "ok" {
		t.Fatalf("installed state = %+v", state)
	}
	if m.hitCount("SHA256SUMS.sig") != 1 {
		t.Fatalf("signature was not fetched: %d", m.hitCount("SHA256SUMS.sig"))
	}
}

func TestUpdateRejectsTamperedHash(t *testing.T) {
	m, privateKey := newSignedMirror(t, "9.9.9", true, false, false)
	env, _ := setupTestEnv(t, &privateKey.PublicKey)
	err := env.runUpdate(m.mirror(), "9.9.9", false)
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum error, got %v", err)
	}
	if got := readTestFile(t, filepath.Join(env.userBinDir, "base200")); !strings.Contains(got, "old") {
		t.Fatalf("binary changed on failed update: %q", got)
	}
}

func TestUpdateRejectsMissingSignature(t *testing.T) {
	m, privateKey := newSignedMirror(t, "9.9.9", false, true, false)
	env, _ := setupTestEnv(t, &privateKey.PublicKey)
	err := env.runUpdate(m.mirror(), "9.9.9", false)
	if err == nil || !strings.Contains(err.Error(), "SHA256SUMS.sig") {
		t.Fatalf("expected missing signature error, got %v", err)
	}
	if got := readTestFile(t, filepath.Join(env.userBinDir, "base200")); !strings.Contains(got, "old") {
		t.Fatalf("binary changed on failed update: %q", got)
	}
}

func TestUpdateRejectsBadSignature(t *testing.T) {
	m, privateKey := newSignedMirror(t, "9.9.9", false, false, true)
	env, _ := setupTestEnv(t, &privateKey.PublicKey)
	err := env.runUpdate(m.mirror(), "9.9.9", false)
	if err == nil || !strings.Contains(err.Error(), "signature is invalid") {
		t.Fatalf("expected invalid signature error, got %v", err)
	}
	if got := readTestFile(t, filepath.Join(env.userBinDir, "base200")); !strings.Contains(got, "old") {
		t.Fatalf("binary changed on failed update: %q", got)
	}
}

func TestUpdateRollsBackOnMigrationFailure(t *testing.T) {
	m, privateKey := newSignedMirror(t, "9.9.9", false, false, false)
	env, host := setupTestEnv(t, &privateKey.PublicKey)
	host.failMigration = true
	err := env.runUpdate(m.mirror(), "9.9.9", false)
	if err == nil || !strings.Contains(err.Error(), "migrations failed") {
		t.Fatalf("expected migration failure, got %v", err)
	}
	if !strings.Contains(err.Error(), "откат выполнен") || !strings.Contains(err.Error(), "лог:") {
		t.Fatalf("error lacks rollback details: %v", err)
	}
	if got := readTestFile(t, filepath.Join(env.userBinDir, "base200")); !strings.Contains(got, "old") {
		t.Fatalf("binary not restored: %q", got)
	}
	if got := readTestFile(t, filepath.Join(env.webRoot, "public/index.php")); got != "old-web" {
		t.Fatalf("web file not restored: %q", got)
	}
	if got := readTestFile(t, filepath.Join(env.webRoot, ".env.local")); got != "SECRET=keep\n" {
		t.Fatalf(".env.local not restored: %q", got)
	}
	if got := readTestFile(t, filepath.Join(env.webRoot, "var/state.txt")); got != "state" {
		t.Fatalf("var/ not restored: %q", got)
	}
	if _, err := os.Stat(filepath.Join(env.stateDir, "installed.json")); err == nil {
		t.Fatal("installed.json written after failed update")
	}
}

func TestUpdateVersionNotNewerNoOp(t *testing.T) {
	for _, tc := range []struct {
		installed, available, want string
	}{
		{"0.1.0", "0.1.0", "up-to-date"},
		{"0.1.0", "0.0.9", "up-to-date"},
		{"0.1.0", "0.1.0-dev", "up-to-date"},
		{"0.1.0-dev", "0.1.0", "update"},
		{"0.1.0", "0.2.0", "update"},
	} {
		decision, err := updateDecision(tc.installed, tc.available, false)
		if err != nil {
			t.Fatal(err)
		}
		if decision.Action != tc.want {
			t.Errorf("%s -> %s: action = %s, want %s", tc.installed, tc.available, decision.Action, tc.want)
		}
	}
	decision, err := updateDecision("0.2.0", "0.1.0", true)
	if err != nil {
		t.Fatal(err)
	}
	if decision.Action != "downgrade" || len(decision.Notes) == 0 {
		t.Fatalf("explicit downgrade: %+v", decision)
	}
}

func TestUpdateCheckExitCodeAndJSON(t *testing.T) {
	available := "99.0.0"
	if cmp, err := compareSemver(available, build.Version); err != nil || cmp <= 0 {
		t.Fatalf("unexpected build version %q: %v", build.Version, err)
	}
	serverFiles := map[string][]byte{"VERSION": []byte(available + "\n")}
	m := newTestMirror(serverFiles)
	defer m.server.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeTestFile(t, cfgPath, fmt.Sprintf("updates_mirror = %q\n", m.server.URL), 0o640)
	oldConfig, oldOutput := configPath, outputFormat
	defer func() { configPath, outputFormat = oldConfig, oldOutput }()

	root := newRootCommand()
	root.SetArgs([]string{"update", "--config", cfgPath, "--check", "--output", "json", "--insecure-no-signature"})
	out, err := captureStdout(t, func() error { return root.Execute() })
	var exitErr *cliExitError
	if !errors.As(err, &exitErr) || exitErr.code != 10 {
		t.Fatalf("check error = %v, want exit 10", err)
	}
	var result updateCheck
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		t.Fatalf("check output %q: %v", out, err)
	}
	if result.Installed != build.Version || result.Available != available || result.Action != "update" {
		t.Fatalf("check result = %+v", result)
	}
	if len(result.Notes) == 0 {
		t.Fatalf("check notes empty: %+v", result)
	}
}

func TestUpdateCheckUpToDate(t *testing.T) {
	serverFiles := map[string][]byte{"VERSION": []byte(build.Version + "\n")}
	m := newTestMirror(serverFiles)
	defer m.server.Close()
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	writeTestFile(t, cfgPath, fmt.Sprintf("updates_mirror = %q\n", m.server.URL), 0o640)
	oldConfig, oldOutput := configPath, outputFormat
	defer func() { configPath, outputFormat = oldConfig, oldOutput }()

	root := newRootCommand()
	root.SetArgs([]string{"update", "--config", cfgPath, "--check", "--output", "json", "--insecure-no-signature"})
	out, err := captureStdout(t, func() error { return root.Execute() })
	if err != nil {
		t.Fatalf("up-to-date check returned %v", err)
	}
	if !strings.Contains(out, `"action": "up-to-date"`) {
		t.Fatalf("check output = %q", out)
	}
}

func TestParallelUpdateRejected(t *testing.T) {
	m, privateKey := newSignedMirror(t, "9.9.9", false, false, false)
	env, _ := setupTestEnv(t, &privateKey.PublicKey)
	other, _ := setupTestEnv(t, &privateKey.PublicKey)
	other.runDir = env.runDir
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	defer other.unlock()
	err := env.runUpdate(m.mirror(), "9.9.9", false)
	if err == nil || !strings.Contains(err.Error(), "another update is already running") {
		t.Fatalf("expected lock error, got %v", err)
	}
	if m.hitCount("VERSION") != 0 {
		t.Fatalf("mirror was contacted while locked: %d hits", m.hitCount("VERSION"))
	}
}

func setupUninstallTest(t *testing.T) (string, func()) {
	t.Helper()
	base := t.TempDir()
	oldUser, oldService := cliUserBinDir, cliServiceBinDir
	oldSystemctl, oldPaths, oldAdmin := uninstallSystemctl, uninstallDataPaths, uninstallAdminFile
	oldWeb, oldParent := uninstallWebRoot, uninstallWebParent
	oldNginx, oldNginxGlob, oldFPMGlob := uninstallNginxConfigs, uninstallNginxSiteGlob, uninstallFPMPoolGlob
	oldUserData, oldUserdel := uninstallUserDataPaths, uninstallUserdel
	oldConfirm := confirmUninstall

	cliUserBinDir = filepath.Join(base, "usr/local/bin")
	cliServiceBinDir = filepath.Join(base, "usr/lib/base200")
	uninstallSystemctl = "/bin/true"
	uninstallUserdel = "/bin/true"
	uninstallWebParent = filepath.Join(base, "usr/share/base200")
	uninstallWebRoot = filepath.Join(uninstallWebParent, "web")
	uninstallNginxConfigs = []string{
		filepath.Join(base, "nginx/conf.d/base200-panel.conf"),
		filepath.Join(base, "nginx/base200-tools.conf"),
	}
	uninstallNginxSiteGlob = filepath.Join(base, "nginx/conf.d/base200-*.conf")
	uninstallFPMPoolGlob = filepath.Join(base, "php/*/fpm/pool.d/base200-*.conf")
	uninstallUserDataPaths = []string{filepath.Join(base, "var/www/users")}
	uninstallDataPaths = []string{
		filepath.Join(base, "etc/base200"),
		filepath.Join(base, "var/lib/base200"),
		filepath.Join(base, "var/log/base200"),
		filepath.Join(base, "run/base200"),
	}
	uninstallAdminFile = filepath.Join(base, "admin-password")
	confirmUninstall = func() (bool, error) { return true, nil }

	managed := append([]string{uninstallWebRoot}, uninstallNginxConfigs...)
	managed = append(managed,
		filepath.Join(base, "nginx/conf.d/base200-1.conf"),
		filepath.Join(base, "php/8.4/fpm/pool.d/base200-panel.conf"),
		filepath.Join(base, "php/8.4/fpm/pool.d/base200-demo.conf"),
	)
	managed = append(managed, uninstallUserDataPaths...)
	managed = append(managed, uninstallDataPaths...)
	for _, path := range managed {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path+".marker", "keep", 0o640)
	}
	if err := os.MkdirAll(uninstallWebRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(uninstallWebRoot, "index.php"), "panel", 0o640)
	writeTestFile(t, uninstallAdminFile, "admin", 0o600)

	return base, func() {
		cliUserBinDir, cliServiceBinDir = oldUser, oldService
		uninstallSystemctl, uninstallDataPaths, uninstallAdminFile = oldSystemctl, oldPaths, oldAdmin
		uninstallWebRoot, uninstallWebParent = oldWeb, oldParent
		uninstallNginxConfigs, uninstallNginxSiteGlob, uninstallFPMPoolGlob = oldNginx, oldNginxGlob, oldFPMGlob
		uninstallUserDataPaths, uninstallUserdel = oldUserData, oldUserdel
		confirmUninstall = oldConfirm
	}
}

func uninstallMarkersExist(paths []string) bool {
	for _, path := range paths {
		if _, err := os.Stat(path + ".marker"); err == nil {
			return true
		}
	}

	return false
}

func TestUninstallRemovesWebAndDataByDefault(t *testing.T) {
	base, restore := setupUninstallTest(t)
	defer restore() // temp root
	cfgPath := filepath.Join(base, "config.toml")
	writeTestFile(t, cfgPath, "", 0o640)

	paths := append(append([]string{uninstallWebRoot}, uninstallNginxConfigs...), uninstallDataPaths...)
	paths = append(paths, uninstallUserDataPaths...)
	paths = append(paths,
		filepath.Join(base, "nginx/conf.d/base200-1.conf"),
		filepath.Join(base, "php/8.4/fpm/pool.d/base200-panel.conf"),
		filepath.Join(base, "php/8.4/fpm/pool.d/base200-demo.conf"),
	)

	root := newRootCommand()
	root.SetArgs([]string{"uninstall", "--yes", "--config", cfgPath})
	out, err := captureStdout(t, func() error { return root.Execute() })
	if err != nil {
		t.Fatalf("uninstall failed: %v", err)
	}
	if !strings.Contains(out, "deleting all Base200 data") {
		t.Fatalf("expected data deletion notice, got: %s", out)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("path %s still exists: %v", path, err)
		}
	}
	if _, err := os.Stat(uninstallAdminFile); !os.IsNotExist(err) {
		t.Errorf("admin password still exists: %v", err)
	}
}

func TestUninstallKeepDataPreservesRecords(t *testing.T) {
	base, restore := setupUninstallTest(t)
	defer restore()
	cfgPath := filepath.Join(base, "config.toml")
	writeTestFile(t, cfgPath, "", 0o640)

	data := append(append([]string{}, uninstallDataPaths...), uninstallUserDataPaths...)
	root := newRootCommand()
	root.SetArgs([]string{"uninstall", "--yes", "--keep-data", "--config", cfgPath})
	if _, err := captureStdout(t, func() error { return root.Execute() }); err != nil {
		t.Fatalf("uninstall --keep-data failed: %v", err)
	}
	if _, err := os.Stat(uninstallWebRoot); !os.IsNotExist(err) {
		t.Errorf("web panel still exists: %v", err)
	}
	if !uninstallMarkersExist(data) {
		t.Fatal("--keep-data must preserve configuration and site files")
	}
	if _, err := os.Stat(uninstallAdminFile); err != nil {
		t.Fatalf("--keep-data must preserve admin password: %v", err)
	}
}

func TestUninstallCancelledKeepsEverything(t *testing.T) {
	base, restore := setupUninstallTest(t)
	defer restore()
	cfgPath := filepath.Join(base, "config.toml")
	writeTestFile(t, cfgPath, "", 0o640)
	confirmUninstall = func() (bool, error) { return false, nil }

	root := newRootCommand()
	root.SetArgs([]string{"uninstall", "--config", cfgPath})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "uninstall cancelled") {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(uninstallWebRoot, "index.php")); err != nil {
		t.Fatalf("web panel was removed after cancellation: %v", err)
	}
}

func TestUninstallUserLogin(t *testing.T) {
	for _, tc := range []struct {
		name       string
		username   string
		systemUser string
		want       string
	}{
		{"panel login is the system login", "alice", "alice", "alice"},
		{"legacy prefixed account", "alice", "", "b2u-alice"},
		{"service accounts stay", "root", "root", ""},
		{"invalid login is skipped", "alice", "Alice Smith", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := uninstallUserLogin(tc.username, tc.systemUser); got != tc.want {
				t.Fatalf("uninstallUserLogin(%q, %q) = %q, want %q", tc.username, tc.systemUser, got, tc.want)
			}
		})
	}
}

func TestOutputFormatValidated(t *testing.T) {
	old := outputFormat
	defer func() { outputFormat = old }()
	root := newRootCommand()
	root.SetArgs([]string{"--output", "bogus", "version"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "unknown --output") {
		t.Fatalf("expected --output validation error, got %v", err)
	}
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = writer
	fnErr := fn()
	_ = writer.Close()
	os.Stdout = old
	data, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), fnErr
}
