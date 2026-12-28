package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dmitrymenshikov/base200/internal/build"
	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/spf13/cobra"
)

const (
	// installedStatePath records what the last successful update installed.
	installedStatePath = "/var/lib/base200/installed.json"
	updateStateDir     = "/var/lib/base200"
	// updateWorkRoot holds update staging/backups and is root:root 0700.
	// /var/lib/base200 itself is writable by the base200 service account,
	// so staging there would let a compromised panel swap binaries after
	// their checksum/self-check and before installation.
	updateWorkRoot   = "/var/lib/base200-updates"
	updateRunDir     = "/run/base200"
	updatesDirName   = "updates"
	updateRetention  = 3
	maxArtifactBytes = 512 << 20
	panelNginxConfig = "/etc/nginx/conf.d/base200-panel.conf"
)

var (
	binaryArtifacts = []string{"base200", "base200d", "base200helper"}
	webArtifact     = "web.tar.gz"
	allArtifacts    = append(append([]string{}, binaryArtifacts...), webArtifact)
	backupStampRE   = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}`)
	listenPortRE    = regexp.MustCompile(`(?m)^\s*listen\s+(\d+)\s*;`)
)

// cliExitError lets --check report "update available" with a distinct code
// without printing the usual "base200: ..." prefix.
type cliExitError struct {
	code    int
	message string
}

func (e *cliExitError) Error() string {
	if e.message != "" {
		return e.message
	}
	return fmt.Sprintf("exit status %d", e.code)
}

type installedState struct {
	Core       string `json:"core" yaml:"core"`
	Web        string `json:"web" yaml:"web"`
	Config     string `json:"config" yaml:"config"`
	LastUpdate string `json:"last_update" yaml:"last_update"`
	Result     string `json:"result" yaml:"result"`
}

type updateCheck struct {
	Installed string   `json:"installed" yaml:"installed"`
	Available string   `json:"available" yaml:"available"`
	Action    string   `json:"action" yaml:"action"`
	Notes     []string `json:"notes" yaml:"notes"`
}

// updateMirror abstracts a remote https mirror and an on-disk dev mirror.
// Remote layouts use <name>-<arch>; local layouts use plain names, matching
// install.sh's local-file mode.
type updateMirror struct {
	remote  bool
	baseURL string
	root    string
	arch    string
}

func (m updateMirror) display() string {
	if m.remote {
		return m.baseURL
	}
	return m.root
}

func (m updateMirror) artifactName(logical string) string {
	if !m.remote {
		return logical
	}
	return m.withArch(logical)
}

func (m updateMirror) withArch(logical string) string {
	if logical == webArtifact {
		return "base200-web-" + m.arch + ".tar.gz"
	}
	for _, name := range binaryArtifacts {
		if logical == name {
			return name + "-" + m.arch
		}
	}
	return logical
}

// resolveUpdateMirror rejects plain http mirrors (except an explicitly
// authorised loopback dev mirror) so downloads cannot be trivially MITM'd.
func resolveUpdateMirror(mirror string, allowInsecure bool) (updateMirror, error) {
	s := strings.TrimSpace(mirror)
	if s == "" {
		return updateMirror{}, fmt.Errorf("mirror is empty: set updates.mirror or pass --mirror")
	}
	arch := runtime.GOARCH
	lower := strings.ToLower(s)
	switch {
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		u, err := url.Parse(s)
		if err != nil || u.Host == "" {
			return updateMirror{}, fmt.Errorf("invalid mirror URL %q", s)
		}
		if strings.HasPrefix(lower, "http://") {
			host := strings.ToLower(u.Hostname())
			loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
			if !loopback {
				return updateMirror{}, fmt.Errorf("mirror %q uses http://: use https:// or a local path (with --insecure-no-signature for a local dev mirror)", s)
			}
			if !allowInsecure {
				return updateMirror{}, fmt.Errorf("mirror %q uses http://: use https://, a local path, or --insecure-no-signature for a local dev mirror", s)
			}
		}
		return updateMirror{remote: true, baseURL: strings.TrimSuffix(s, "/"), arch: arch}, nil
	case strings.HasPrefix(lower, "file://"):
		u, err := url.Parse(s)
		if err != nil {
			return updateMirror{}, fmt.Errorf("invalid file:// mirror %q: %w", s, err)
		}
		if u.Host != "" && u.Host != "localhost" {
			return updateMirror{}, fmt.Errorf("remote file:// host is not supported: %q", s)
		}
		if u.Path == "" {
			return updateMirror{}, fmt.Errorf("file:// mirror has no path: %q", s)
		}
		return updateMirror{root: filepath.Clean(u.Path), arch: arch}, nil
	default:
		path := s
		if !filepath.IsAbs(path) {
			abs, err := filepath.Abs(path)
			if err != nil {
				return updateMirror{}, err
			}
			path = abs
			if _, err := os.Stat(path); err != nil {
				return updateMirror{}, fmt.Errorf("local mirror %q does not exist: %w", s, err)
			}
		}
		return updateMirror{root: filepath.Clean(path), arch: arch}, nil
	}
}

func parseUpdatePublicKey(text string) (*rsa.PublicKey, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, fmt.Errorf("release public key is not valid PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse release public key: %w", err)
	}
	pub, ok := parsed.(*rsa.PublicKey)
	if !ok {
		return nil, fmt.Errorf("release public key is not RSA")
	}
	return pub, nil
}

// verifyUpdateSignature accepts a raw PKCS#1 v1.5 signature over the exact
// bytes of SHA256SUMS (openssl dgst -sha256 -sign output).
func verifyUpdateSignature(pub *rsa.PublicKey, sums, sig []byte) error {
	if pub == nil {
		return fmt.Errorf("release public key is not loaded")
	}
	digest := sha256.Sum256(sums)
	if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, digest[:], sig); err != nil {
		return fmt.Errorf("RSA verification failed: %w", err)
	}
	return nil
}

func parseSHA256Sums(data []byte) (map[string]string, error) {
	out := map[string]string{}
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("invalid SHA256SUMS line %q", line)
		}
		sum := strings.ToLower(fields[0])
		if len(sum) != 64 {
			return nil, fmt.Errorf("invalid SHA256SUMS line %q", line)
		}
		if _, err := hex.DecodeString(sum); err != nil {
			return nil, fmt.Errorf("invalid SHA256SUMS line %q", line)
		}
		name := strings.TrimPrefix(fields[1], "*")
		name = strings.TrimPrefix(filepath.ToSlash(name), "./")
		if _, exists := out[name]; exists {
			return nil, fmt.Errorf("duplicate SHA256SUMS entry for %q", name)
		}
		out[name] = sum
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("SHA256SUMS is empty")
	}
	return out, nil
}

func verifyArtifactHashes(sumsData []byte, artifacts map[string][]byte, m updateMirror) error {
	sums, err := parseSHA256Sums(sumsData)
	if err != nil {
		return err
	}
	check := func(logical string, data []byte) error {
		candidates := []string{m.artifactName(logical)}
		if m.remote {
			candidates = append(candidates, logical)
		} else {
			candidates = append(candidates, m.withArch(logical))
		}
		var want string
		for _, name := range candidates {
			if value, ok := sums[name]; ok {
				want = value
				break
			}
		}
		if want == "" {
			return fmt.Errorf("SHA256SUMS has no entry for %s (tried: %s)", logical, strings.Join(candidates, ", "))
		}
		actual := sha256.Sum256(data)
		got := hex.EncodeToString(actual[:])
		if got != want {
			return fmt.Errorf("checksum mismatch for %s: expected %s, got %s", logical, want, got)
		}
		return nil
	}
	// Some mirrors also list VERSION; verify it when present.
	if data, ok := artifacts["VERSION"]; ok {
		if _, ok := sums["VERSION"]; ok {
			if err := check("VERSION", data); err != nil {
				return err
			}
		}
	}
	for _, name := range allArtifacts {
		data, ok := artifacts[name]
		if !ok {
			return fmt.Errorf("artifact %s was not downloaded", name)
		}
		if err := check(name, data); err != nil {
			return err
		}
	}
	return nil
}

type semver struct {
	core [3]uint64
	pre  string
}

func parseSemver(s string) (semver, error) {
	var out semver
	v := strings.TrimSpace(s)
	v = strings.TrimPrefix(v, "v")
	v = strings.SplitN(v, "+", 2)[0]
	parts := strings.SplitN(v, "-", 2)
	core := strings.Split(parts[0], ".")
	if len(core) != 3 {
		return out, fmt.Errorf("%q is not a semver version", s)
	}
	for i, part := range core {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return out, fmt.Errorf("%q is not a semver version: %w", s, err)
		}
		out.core[i] = n
	}
	if len(parts) == 2 {
		out.pre = parts[1]
		if out.pre == "" {
			return out, fmt.Errorf("%q has an empty pre-release", s)
		}
	}
	return out, nil
}

// compareSemver returns -1 if a < b, 0 if equal, 1 if a > b.
func compareSemver(a, b string) (int, error) {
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

func updateDecision(installed, available string, explicit bool) (updateCheck, error) {
	decision := updateCheck{Installed: installed, Available: available, Notes: []string{}}
	if strings.TrimSpace(available) == "" {
		return decision, fmt.Errorf("mirror returned an empty version")
	}
	if explicit {
		cmp, err := compareSemver(installed, available)
		if err != nil {
			return decision, err
		}
		if cmp > 0 {
			decision.Action = "downgrade"
			decision.Notes = append(decision.Notes,
				fmt.Sprintf("ВНИМАНИЕ: запрошен даунгрейд %s → %s", installed, available))
		} else {
			decision.Action = "install"
			decision.Notes = append(decision.Notes, "установка явно запрошенной версии")
		}
		return decision, nil
	}
	cmp, err := compareSemver(installed, available)
	if err != nil {
		return decision, err
	}
	if cmp >= 0 {
		decision.Action = "up-to-date"
		decision.Notes = append(decision.Notes, "уже актуальна")
		return decision, nil
	}
	decision.Action = "update"
	decision.Notes = append(decision.Notes, fmt.Sprintf("доступна версия %s", available))
	return decision, nil
}

func updateCmd() *cobra.Command {
	var mirror, targetVersion string
	var check, insecure bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Safely update core and Web UI from a signed mirror",
		RunE: func(_ *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if mirror == "" {
				mirror = cfg.UpdatesMirror
			}
			ms, err := resolveUpdateMirror(mirror, insecure)
			if err != nil {
				return err
			}
			if insecure {
				fmt.Fprintln(os.Stderr, "WARNING: --insecure-no-signature: проверка подписи SHA256SUMS отключена;")
				fmt.Fprintln(os.Stderr, "         используйте только локальное dev-зеркало. Контрольные суммы всё равно проверяются.")
			}
			env, err := newUpdateEnv(cfg)
			if err != nil {
				return err
			}
			if outputFormat != "table" {
				// Machine-readable output must contain only the structured document.
				env.out = io.Discard
			}
			installed := build.Version
			available := strings.TrimSpace(targetVersion)
			if available == "" {
				available, err = fetchVersion(env, ms)
				if err != nil {
					return fmt.Errorf("не удалось получить VERSION с %s: %w", ms.display(), err)
				}
			}
			decision, err := updateDecision(installed, available, targetVersion != "")
			if err != nil {
				return err
			}
			if check {
				if err := emit(decision, func() {
					fmt.Printf("installed: %s\navailable: %s\n", installed, available)
					for _, note := range decision.Notes {
						fmt.Println(note)
					}
					if decision.Action == "up-to-date" {
						fmt.Println("обновление не требуется")
					} else {
						fmt.Println("доступно обновление")
					}
				}); err != nil {
					return err
				}
				if decision.Action == "up-to-date" {
					return nil
				}
				return &cliExitError{code: 10}
			}
			if decision.Action == "up-to-date" {
				if err := emit(decision, func() {
					fmt.Printf("уже актуальна: %s\n", installed)
				}); err != nil {
					return err
				}
				return nil
			}
			return env.runUpdate(ms, available, insecure)
		},
	}
	cmd.Flags().StringVar(&mirror, "mirror", "", "override updates.mirror (https:// URL or local path)")
	cmd.Flags().BoolVar(&check, "check", false, "only check for a new version (exit 10 if an update is available)")
	cmd.Flags().StringVar(&targetVersion, "version", "", "install an explicit version (allows downgrade)")
	cmd.Flags().BoolVar(&insecure, "insecure-no-signature", false,
		"skip SHA256SUMS.sig verification (local dev mirror only; checksums still verified)")
	return cmd
}

// updateEnv holds every side-effecting dependency of an update, so tests can
// swap commands, HTTP probes and paths without touching the host system.
type updateEnv struct {
	userBinDir    string
	serviceBinDir string
	webRoot       string
	stateDir      string
	updatesRoot   string
	runDir        string
	phpDefault    string
	panelPort     string
	publicKey     *rsa.PublicKey
	out           io.Writer
	logFile       io.Writer
	lockFile      *os.File
	run           func(name string, args ...string) ([]byte, error)
	httpGet       func(string) (int, error)
	chown         func(string, int, int) error
	now           func() time.Time
}

func newUpdateEnv(cfg config.Config) (*updateEnv, error) {
	pub, err := parseUpdatePublicKey(updatePubKeyPEM)
	if err != nil {
		return nil, err
	}
	php := strings.TrimSpace(cfg.PHPDefault)
	if php == "" {
		php = "8.4"
	}
	return &updateEnv{
		userBinDir:    cliUserBinDir,
		serviceBinDir: cliServiceBinDir,
		webRoot:       webRoot,
		stateDir:      updateStateDir,
		updatesRoot:   updateWorkRoot,
		runDir:        updateRunDir,
		phpDefault:    php,
		panelPort:     detectPanelPort(),
		publicKey:     pub,
		out:           os.Stdout,
		run:           defaultRun,
		httpGet:       defaultHTTPGet,
		chown:         os.Chown,
		now:           time.Now,
	}, nil
}

func detectPanelPort() string {
	if value := strings.TrimSpace(os.Getenv("BASE200_PANEL_PORT")); value != "" {
		return value
	}
	if data, err := os.ReadFile(panelNginxConfig); err == nil {
		if match := listenPortRE.FindSubmatch(data); len(match) == 2 {
			return string(match[1])
		}
	}
	return defaultPanelPort
}

// defaultPanelPort is what install.sh uses when BASE200_PANEL_PORT is not set.
const defaultPanelPort = "8888"

func defaultRun(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func defaultHTTPGet(target string) (int, error) {
	// The probe talks to 127.0.0.1 on the panel port and the panel's
	// certificate is usually self-signed, so verification would only turn a
	// healthy panel into a failed health check.
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	resp, err := client.Get(target)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

func (e *updateEnv) logf(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	if e.out != nil {
		_, _ = io.WriteString(e.out, line)
	}
	if e.logFile != nil {
		_, _ = io.WriteString(e.logFile, line)
	}
}

func (e *updateEnv) targets() map[string]string {
	return map[string]string{
		"base200":       filepath.Join(e.userBinDir, "base200"),
		"base200d":      filepath.Join(e.serviceBinDir, "base200d"),
		"base200helper": filepath.Join(e.serviceBinDir, "base200helper"),
	}
}

func (e *updateEnv) lock() error {
	if err := os.MkdirAll(e.runDir, 0o750); err != nil {
		return err
	}
	path := filepath.Join(e.runDir, "update.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o660)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return fmt.Errorf("another update is already running (lock %s)", path)
		}
		return fmt.Errorf("lock %s: %w", path, err)
	}
	e.lockFile = f
	return nil
}

func (e *updateEnv) unlock() {
	if e.lockFile == nil {
		return
	}
	_ = syscall.Flock(int(e.lockFile.Fd()), syscall.LOCK_UN)
	_ = e.lockFile.Close()
	e.lockFile = nil
}

func (e *updateEnv) fetch(m updateMirror, logical string) ([]byte, error) {
	name := m.artifactName(logical)
	if !m.remote {
		path := filepath.Join(m.root, name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		}
		e.logf("loaded %s (%d bytes)", path, len(data))
		return data, nil
	}
	target := m.baseURL + "/" + name
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		client := &http.Client{Timeout: 2 * time.Minute}
		resp, err := client.Get(target)
		if err != nil {
			lastErr = fmt.Errorf("GET %s: %w", target, err)
		} else {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxArtifactBytes+1))
			_ = resp.Body.Close()
			switch {
			case resp.StatusCode != http.StatusOK:
				lastErr = fmt.Errorf("GET %s: HTTP %s", target, resp.Status)
			case readErr != nil:
				lastErr = fmt.Errorf("GET %s: read body: %w", target, readErr)
			case len(data) > maxArtifactBytes:
				lastErr = fmt.Errorf("GET %s: artifact exceeds %d bytes", target, maxArtifactBytes)
			default:
				e.logf("downloaded %s (%d bytes)", name, len(data))
				return data, nil
			}
		}
		if attempt < 3 {
			e.logf("retry %d/3 for %s: %v", attempt+1, name, lastErr)
			time.Sleep(time.Duration(attempt) * 200 * time.Millisecond)
		}
	}
	return nil, lastErr
}

func fetchVersion(e *updateEnv, m updateMirror) (string, error) {
	data, err := e.fetch(m, "VERSION")
	if err != nil {
		return "", err
	}
	version := strings.TrimSpace(string(data))
	if version == "" || strings.ContainsAny(version, "\r\n") || len(version) > 64 {
		return "", fmt.Errorf("unexpected VERSION contents %q at %s", version, m.display())
	}
	return version, nil
}

func (e *updateEnv) runUpdate(m updateMirror, version string, insecure bool) (retErr error) {
	if err := e.lock(); err != nil {
		return err
	}
	defer e.unlock()

	updatesBase := e.updatesRoot
	if updatesBase == "" {
		// Tests set only stateDir; production always gets the root-only dir.
		updatesBase = e.stateDir
	}
	if err := os.MkdirAll(updatesBase, 0o700); err != nil {
		return err
	}
	if st, err := os.Lstat(updatesBase); err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("update staging root %s must be a real directory", updatesBase)
	}
	if err := os.Chmod(updatesBase, 0o700); err != nil {
		return err
	}
	updatesDir := filepath.Join(updatesBase, updatesDirName)
	if err := os.MkdirAll(updatesDir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(updatesDir, 0o700); err != nil {
		return err
	}
	stamp := e.now().UTC().Format("20060102T150405.000000000")
	backupDir := filepath.Join(updatesDir, stamp)
	if _, err := os.Stat(backupDir); err == nil {
		backupDir += "-" + strconv.Itoa(os.Getpid())
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return err
	}
	logPath := filepath.Join(backupDir, "update.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return fmt.Errorf("create update log %s: %w", logPath, err)
	}
	defer logFile.Close()
	e.logFile = logFile
	defer func() { e.logFile = nil }()

	changed := false
	defer func() {
		if retErr == nil {
			return
		}
		e.logf("error: %v", retErr)
		if changed {
			e.logf("failure: %v; rolling back", retErr)
			if rbErr := e.rollback(backupDir); rbErr != nil {
				retErr = fmt.Errorf("%w; ОТКАТ НЕ УДАЛСЯ: %v; лог: %s", retErr, rbErr, logPath)
			} else {
				retErr = fmt.Errorf("%w; откат выполнен из %s; лог: %s", retErr, backupDir, logPath)
			}
		} else {
			retErr = fmt.Errorf("%w; лог: %s", retErr, logPath)
		}
	}()

	e.logf("update to %s from %s started", version, m.display())
	staging := filepath.Join(backupDir, "staging")
	if err := os.MkdirAll(staging, 0o750); err != nil {
		return err
	}

	// Stage every artifact before touching the running system.
	artifacts := map[string][]byte{}
	for _, name := range []string{"VERSION", "SHA256SUMS"} {
		data, err := e.fetch(m, name)
		if err != nil {
			return err
		}
		artifacts[name] = data
		if err := os.WriteFile(filepath.Join(staging, m.artifactName(name)), data, 0o644); err != nil {
			return err
		}
	}
	if got := strings.TrimSpace(string(artifacts["VERSION"])); got != version {
		return fmt.Errorf("VERSION on mirror is %q, requested %q", got, version)
	}
	if !insecure {
		sig, err := e.fetch(m, "SHA256SUMS.sig")
		if err != nil {
			return fmt.Errorf("SHA256SUMS.sig unavailable (%s): %w; для локального dev-зеркала используйте --insecure-no-signature", m.display(), err)
		}
		if err := verifyUpdateSignature(e.publicKey, artifacts["SHA256SUMS"], sig); err != nil {
			return fmt.Errorf("SHA256SUMS signature is invalid: %w", err)
		}
		e.logf("SHA256SUMS signature verified")
	} else {
		e.logf("WARNING: signature verification disabled by --insecure-no-signature")
	}
	for _, name := range allArtifacts {
		data, err := e.fetch(m, name)
		if err != nil {
			return err
		}
		artifacts[name] = data
		mode := os.FileMode(0o644)
		for _, binary := range binaryArtifacts {
			if name == binary {
				mode = 0o755
			}
		}
		if err := os.WriteFile(filepath.Join(staging, m.artifactName(name)), data, mode); err != nil {
			return err
		}
	}
	e.logf("verifying checksums")
	if err := verifyArtifactHashes(artifacts["SHA256SUMS"], artifacts, m); err != nil {
		return err
	}
	// Only now may staged binaries be executed: hashes and signature are valid.
	wantVersion := strings.TrimPrefix(strings.TrimSpace(version), "v")
	for _, name := range binaryArtifacts {
		path := filepath.Join(staging, m.artifactName(name))
		if err := os.Chmod(path, 0o755); err != nil {
			return err
		}
		out, err := e.run(path, "version")
		if err != nil {
			return fmt.Errorf("downloaded %s failed its version check: %w: %s", name, err, strings.TrimSpace(string(out)))
		}
		fields := strings.Fields(string(out))
		got := ""
		if len(fields) > 0 {
			got = strings.TrimPrefix(fields[0], "v")
		}
		if got != wantVersion {
			return fmt.Errorf("downloaded %s reports version %q, expected %q", name, got, wantVersion)
		}
		e.logf("%s self-check: %s", name, got)
	}

	if err := e.backupCurrent(backupDir); err != nil {
		return err
	}
	changed = true

	e.logf("replacing binaries")
	for name, dest := range e.targets() {
		src := filepath.Join(staging, m.artifactName(name))
		if err := installFile(src, dest, 0o755); err != nil {
			return fmt.Errorf("install %s: %w", dest, err)
		}
		e.logf("updated %s", dest)
	}
	if err := e.updateWeb(filepath.Join(staging, m.artifactName(webArtifact)), staging); err != nil {
		return err
	}
	e.logf("restarting services")
	for _, unit := range []string{"base200helper", "base200d"} {
		if out, err := e.run("/usr/bin/systemctl", "restart", unit); err != nil {
			return fmt.Errorf("systemctl restart %s: %w: %s", unit, err, strings.TrimSpace(string(out)))
		}
	}
	if err := e.healthCheck(); err != nil {
		return err
	}
	state := installedState{
		Core:       version,
		Web:        version,
		Config:     config.DefaultPath,
		LastUpdate: e.now().UTC().Format(time.RFC3339),
		Result:     "ok",
	}
	if err := writeInstalledState(e.stateDir, state); err != nil {
		return err
	}
	e.logf("update to %s complete", version)
	pruneBackups(updatesDir, backupDir)
	return nil
}

func installFile(src, dest string, mode os.FileMode) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".base200-new-")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	return os.Rename(tmpPath, dest)
}

func (e *updateEnv) backupCurrent(backupDir string) error {
	binDir := filepath.Join(backupDir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return err
	}
	for name, dest := range e.targets() {
		data, err := os.ReadFile(dest)
		if os.IsNotExist(err) {
			e.logf("no existing %s to back up", dest)
			continue
		}
		if err != nil {
			return fmt.Errorf("backup %s: %w", dest, err)
		}
		if err := os.WriteFile(filepath.Join(binDir, name), data, 0o755); err != nil {
			return err
		}
	}
	webBackup := filepath.Join(backupDir, "web")
	if err := os.MkdirAll(webBackup, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(e.webRoot); err == nil {
		if err := copyTreeContents(e.webRoot, webBackup); err != nil {
			return fmt.Errorf("backup web root: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	e.logf("backup saved to %s", backupDir)
	return nil
}

// copyTreeContents copies the contents of src into an existing dst, preserving
// modes and symlinks, like `cp -a src/. dst/` (without following links).
func copyTreeContents(src, dst string) error {
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath, dstPath := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
		info, err := os.Lstat(srcPath)
		if err != nil {
			return err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(srcPath)
			if err != nil {
				return err
			}
			if err := os.RemoveAll(dstPath); err != nil {
				return err
			}
			if err := os.Symlink(target, dstPath); err != nil {
				return err
			}
		case info.IsDir():
			if err := copyTreeContents(srcPath, dstPath); err != nil {
				return err
			}
		default:
			data, err := os.ReadFile(srcPath)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dstPath, data, info.Mode().Perm()); err != nil {
				return err
			}
		}
	}
	return nil
}

func clearDirContents(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (e *updateEnv) rollback(backupDir string) error {
	var problems []string
	for name, dest := range e.targets() {
		path := filepath.Join(backupDir, "bin", name)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if err := installBytes(dest, data, 0o755); err != nil {
			problems = append(problems, err.Error())
		}
	}
	webBackup := filepath.Join(backupDir, "web")
	if _, err := os.Stat(webBackup); err == nil {
		if err := os.MkdirAll(e.webRoot, 0o755); err == nil {
			if err := clearDirContents(e.webRoot); err == nil {
				if err := copyTreeContents(webBackup, e.webRoot); err != nil {
					problems = append(problems, err.Error())
				}
			} else {
				problems = append(problems, err.Error())
			}
		} else {
			problems = append(problems, err.Error())
		}
	}
	// Restore the pre-update var/ directory moved aside by updateWeb.
	varOld := filepath.Join(backupDir, "staging", "var.old")
	if _, err := os.Stat(varOld); err == nil {
		if err := os.RemoveAll(filepath.Join(e.webRoot, "var")); err != nil {
			problems = append(problems, err.Error())
		} else if err := os.Rename(varOld, filepath.Join(e.webRoot, "var")); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if _, err := os.Stat(filepath.Join(e.webRoot, "var")); err == nil {
		if out, err := e.run("/bin/chmod", "-R", "a+rX,go-w", e.webRoot); err != nil {
			problems = append(problems, fmt.Sprintf("chmod web root: %v: %s", err, strings.TrimSpace(string(out))))
		}
		if out, err := e.run("/bin/chown", "-R", "base200:base200", filepath.Join(e.webRoot, "var")); err != nil {
			problems = append(problems, fmt.Sprintf("chown web var: %v: %s", err, strings.TrimSpace(string(out))))
		}
	}
	// The restored .env.local contains APP_SECRET and must stay readable by
	// base200 (0600 root would lock the panel out after a rollback).
	envPath := filepath.Join(e.webRoot, ".env.local")
	if st, err := os.Lstat(envPath); err == nil && st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0 {
		if err := os.Chmod(envPath, 0o640); err != nil {
			problems = append(problems, err.Error())
		}
		uid, gid := 0, 0
		if u, lookupErr := user.Lookup("base200"); lookupErr == nil {
			uid, _ = strconv.Atoi(u.Uid)
			gid, _ = strconv.Atoi(u.Gid)
		}
		if err := e.chown(envPath, uid, gid); err != nil {
			problems = append(problems, err.Error())
		}
	}
	for _, unit := range []string{"base200helper", "base200d"} {
		if out, err := e.run("/usr/bin/systemctl", "restart", unit); err != nil {
			problems = append(problems, fmt.Sprintf("restart %s: %v: %s", unit, err, strings.TrimSpace(string(out))))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	e.logf("rollback completed")
	return nil
}

func installBytes(dest string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), ".base200-rollback-")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		return err
	}
	return os.Rename(tmpPath, dest)
}

func validateUpdateTar(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	// The published web package is .tar.gz; accept plain tar as well so local
	// test mirrors and hand-built archives pass the same safety checks.
	var input io.Reader = f
	magic := make([]byte, 2)
	if n, _ := io.ReadFull(f, magic); n == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		gz, err := gzip.NewReader(f)
		if err != nil {
			return fmt.Errorf("open gzip archive: %w", err)
		}
		defer gz.Close()
		input = gz
	} else if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	reader := tar.NewReader(input)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		if err := safeArchivePath(header.Name); err != nil {
			return err
		}
		// The web tree has no symlinks; rejecting links here means later
		// recursive chown/chmod and extraction can never be redirected by an
		// archive entry.
		switch header.Typeflag {
		case tar.TypeReg, tar.TypeRegA, tar.TypeDir:
		default:
			return fmt.Errorf("unsupported archive entry type %q for %q", header.Typeflag, header.Name)
		}
	}
}

func safeArchivePath(name string) error {
	if name == "" || filepath.IsAbs(name) || strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
		return fmt.Errorf("unsafe archive path %q", name)
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if part == ".." {
			return fmt.Errorf("unsafe archive path %q", name)
		}
	}
	return nil
}

// updateWeb installs the staged web archive. On any error the caller rolls
// back from the backup taken before binaries were replaced.
func (e *updateEnv) updateWeb(archivePath, staging string) error {
	if err := validateUpdateTar(archivePath); err != nil {
		return fmt.Errorf("web archive %s: %w", archivePath, err)
	}
	stage := filepath.Join(staging, "web-new")
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return err
	}
	if out, err := e.run("/bin/tar", "--no-same-owner", "-xzf", archivePath, "-C", stage); err != nil {
		return fmt.Errorf("extract web archive: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// Secrets are never taken from an archive.
	_ = os.Remove(filepath.Join(stage, ".env.local"))

	envPath := filepath.Join(e.webRoot, ".env.local")
	// Remember the owner: the file is recreated as root, but FPM (and the
	// migration command) runs as base200 and must still be able to read it.
	envUID, envGID := -1, -1
	var envData []byte
	if st, statErr := os.Lstat(envPath); statErr == nil {
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return fmt.Errorf("refusing non-regular %s", envPath)
		}
		if raw, ok := st.Sys().(*syscall.Stat_t); ok {
			envUID, envGID = int(raw.Uid), int(raw.Gid)
		}
		if data, readErr := os.ReadFile(envPath); readErr == nil {
			envData = data
		} else if !os.IsNotExist(readErr) {
			return readErr
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	// The panel FPM pool always runs as base200: never leave the env file
	// owned by root (which a previous rollback or manual install could do).
	if envUID <= 0 {
		envUID, envGID = -1, -1
		if u, lookupErr := user.Lookup("base200"); lookupErr == nil {
			envUID, _ = strconv.Atoi(u.Uid)
			envGID, _ = strconv.Atoi(u.Gid)
		}
	}
	// Move the old var out of the way; it is deleted only after migrations.
	varOld := filepath.Join(staging, "var.old")
	if _, err := os.Stat(filepath.Join(e.webRoot, "var")); err == nil {
		if err := os.Rename(filepath.Join(e.webRoot, "var"), varOld); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	// Replace the web tree as a whole: the old base200-owned directory is
	// removed and the new tree is created root-owned first, so a panel
	// symlink cannot redirect a root copy/chown/chmod.
	if err := os.RemoveAll(e.webRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(e.webRoot, 0o755); err != nil {
		return err
	}
	if err := copyTreeContents(stage, e.webRoot); err != nil {
		return fmt.Errorf("copy web files: %w", err)
	}
	if out, err := e.run("/bin/chown", "-R", "root:root", e.webRoot); err != nil {
		return fmt.Errorf("chown web root: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := e.run("/bin/chmod", "-R", "a+rX,go-w", e.webRoot); err != nil {
		return fmt.Errorf("chmod web root: %w: %s", err, strings.TrimSpace(string(out)))
	}
	varDir := filepath.Join(e.webRoot, "var")
	if err := os.MkdirAll(varDir, 0o750); err != nil {
		return err
	}
	if out, err := e.run("/bin/chown", "-R", "base200:base200", varDir); err != nil {
		return fmt.Errorf("chown web var: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// .env.local is restored last from a root-owned parent directory with an
	// atomic rename, so a symlink at the destination is replaced, not followed.
	if len(envData) > 0 {
		if err := os.MkdirAll(filepath.Dir(e.webRoot), 0o755); err != nil {
			return err
		}
		tmp, err := os.CreateTemp(filepath.Dir(e.webRoot), ".env.local-*")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		defer os.Remove(tmpPath)
		if _, err := tmp.Write(envData); err != nil {
			_ = tmp.Close()
			return err
		}
		if err := tmp.Sync(); err != nil {
			_ = tmp.Close()
			return err
		}
		if err := tmp.Close(); err != nil {
			return err
		}
		if err := os.Chmod(tmpPath, 0o640); err != nil {
			return err
		}
		if envUID >= 0 {
			if err := e.chown(tmpPath, envUID, envGID); err != nil {
				return err
			}
		}
		if err := os.Rename(tmpPath, envPath); err != nil {
			return err
		}
	}
	panelPHP := e.panelPHPVersion()
	if !regexp.MustCompile(`^\d+\.\d+$`).MatchString(panelPHP) {
		return fmt.Errorf("invalid panel PHP version %q", panelPHP)
	}
	command := "cd " + shellQuote(e.webRoot) + " && APP_ENV=prod APP_DEBUG=0 php" + panelPHP + " bin/console doctrine:migrations:migrate --no-interaction"
	if out, err := e.run("/bin/su", "-s", "/bin/sh", "base200", "-c", command); err != nil {
		return fmt.Errorf("web migrations failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	if out, err := e.run("/usr/bin/systemctl", "reload", "nginx"); err != nil {
		return fmt.Errorf("reload nginx: %w: %s", err, strings.TrimSpace(string(out)))
	}
	fpmUnit := "php" + panelPHP + "-fpm"
	if out, err := e.run("/usr/bin/systemctl", "restart", fpmUnit); err != nil {
		return fmt.Errorf("restart %s: %w: %s", fpmUnit, err, strings.TrimSpace(string(out)))
	}
	// Keep var.old as a safety net until every step has succeeded.
	if err := os.RemoveAll(varOld); err != nil {
		return err
	}
	e.logf("updated Web UI %s", e.webRoot)
	return nil
}

// panelPHPVersion is the PHP version that owns the panel FPM pool. The site
// default can point at another version (e.g. a legacy site still on 8.3), so
// the pool file — not config.php_default — is the reliable source.
func (e *updateEnv) panelPHPVersion() string {
	matches, _ := filepath.Glob("/etc/php/*/fpm/pool.d/base200-panel.conf")
	versionRE := regexp.MustCompile(`^\d+\.\d+$`)
	for _, path := range matches {
		parts := strings.Split(filepath.ToSlash(path), "/")
		// /etc/php/8.4/fpm/pool.d/base200-panel.conf
		if len(parts) >= 4 && versionRE.MatchString(parts[3]) {
			return parts[3]
		}
	}
	if v := strings.TrimPrefix(e.phpDefault, "php"); versionRE.MatchString(v) {
		return v
	}
	return "8.4"
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func (e *updateEnv) healthCheck() error {
	var lastErr error
	statusBin := filepath.Join(e.userBinDir, "base200")
	for attempt := 0; attempt < 5; attempt++ {
		out, err := e.run(statusBin, "status")
		if err == nil {
			lastErr = nil
			break
		}
		lastErr = fmt.Errorf("base200 status: %w: %s", err, strings.TrimSpace(string(out)))
		time.Sleep(time.Duration(100*(attempt+1)) * time.Millisecond)
	}
	if lastErr != nil {
		return fmt.Errorf("health check failed: %w", lastErr)
	}
	// The panel answers over TLS on its own port once a certificate exists, and
	// over plain HTTP before that (bootstrap listener from install.sh).
	targets := []string{
		"https://127.0.0.1:" + e.panelPort + "/login",
		"http://127.0.0.1:" + e.panelPort + "/login",
	}
	target := targets[0]
	for attempt := 0; attempt < 5; attempt++ {
		target = targets[attempt%len(targets)]
		code, err := e.httpGet(target)
		if err == nil && code >= 200 && code < 400 {
			e.logf("health check passed: status + GET %s (%d)", target, code)
			return nil
		}
		lastErr = fmt.Errorf("GET %s: HTTP %d (%v)", target, code, err)
		time.Sleep(time.Duration(100*(attempt+1)) * time.Millisecond)
	}
	return fmt.Errorf("health check failed: %w", lastErr)
}

func writeInstalledState(stateDir string, state installedState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(stateDir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(stateDir, ".installed-*.json")
	if err != nil {
		return err
	}
	path := tmp.Name()
	defer os.Remove(path)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o640); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(stateDir, "installed.json"))
}

func readInstalledState() (installedState, error) {
	var state installedState
	data, err := os.ReadFile(installedStatePath)
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, err
	}
	return state, nil
}

func pruneBackups(updatesDir, keep string) {
	entries, err := os.ReadDir(updatesDir)
	if err != nil {
		return
	}
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() && backupStampRE.MatchString(entry.Name()) && entry.Name() != filepath.Base(keep) {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	total := len(names) + 1 // the just-finished update is always kept
	for i := 0; i < total-updateRetention; i++ {
		path := filepath.Join(updatesDir, names[i])
		if err := os.RemoveAll(path); err != nil {
			fmt.Fprintln(os.Stderr, "base200: cannot prune old update backup", path, err)
		}
	}
}
