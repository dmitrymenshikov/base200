package api

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/dmitrymenshikov/base200/internal/auth"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type principalKey struct{}

// Principal is the authenticated caller of a request.
type Principal struct {
	UserID   int64
	Username string
	Role     string
	TokenID  int64
	Local    bool
}

func withPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

func principalFrom(r *http.Request) *Principal {
	p, _ := r.Context().Value(principalKey{}).(*Principal)
	return p
}

func actor(r *http.Request) string {
	if p := principalFrom(r); p != nil {
		return p.Username
	}
	return "anonymous"
}

func isAdmin(r *http.Request) bool {
	p := principalFrom(r)
	return p != nil && p.Role == "admin"
}

func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) bool {
	if !isAdmin(r) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return false
	}
	return true
}

// tokenPrincipal authenticates a Bearer token for both listeners. On the local
// socket the header is optional; on the remote listener it is mandatory.
func (s *Server) tokenPrincipal(r *http.Request) (*Principal, error) {
	const prefix = "Bearer "
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		return nil, errors.New("bearer token required")
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, prefix))
	if token == "" {
		return nil, errors.New("bearer token required")
	}
	if s.store == nil {
		return nil, errors.New("authentication is unavailable")
	}
	u, t, err := s.store.AuthenticateToken(r.Context(), auth.HashToken(token))
	if err != nil {
		return nil, errors.New("invalid or expired token")
	}
	return &Principal{UserID: u.ID, Username: u.Username, Role: u.Role, TokenID: t.ID}, nil
}

// identity establishes the caller's rights. Local CLI/installer calls carry no
// token and stay synthetic admins (ADR-0003). The web panel sends the operator's
// token even over the local socket, so a client session is no longer silently
// promoted to admin.
func (s *Server) identity(mode Mode, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == ModeLocal {
			if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				p, err := s.tokenPrincipal(r)
				if err != nil {
					writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
					return
				}
				next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
				return
			}
			next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), &Principal{
				Username: "local",
				Role:     "admin",
				Local:    true,
			})))
			return
		}
		if r.URL.Path == "/healthz" || r.URL.Path == "/api/v1/auth/login" {
			next.ServeHTTP(w, r)
			return
		}
		p, err := s.tokenPrincipal(r)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
			return
		}
		next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// Flush forwards streaming flushes through the logging wrapper (SSE).
func (s *statusRecorder) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("panic in api handler", "path", r.URL.Path, "panic", rec)
				writeError(w, http.StatusInternalServerError, "internal", "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.log.Info("api request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
			"remote", clientIP(r),
			"actor", actor(r),
		)
	})
}

func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" {
			cfg := s.Config()
			allowed := false
			for _, o := range cfg.APICORSOrigins {
				if o == "*" || o == origin {
					allowed = true
					break
				}
			}
			if allowed {
				if contains(cfg.APICORSOrigins, "*") {
					w.Header().Set("Access-Control-Allow-Origin", "*")
				} else {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Add("Vary", "Origin")
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				w.Header().Set("Access-Control-Max-Age", "600")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) allowlist(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := s.Config()
		if len(cfg.APIAllowlist) == 0 {
			next.ServeHTTP(w, r)
			return
		}
		ip := net.ParseIP(clientIP(r))
		for _, entry := range cfg.APIAllowlist {
			if ip != nil && ipAllowed(ip, entry) {
				next.ServeHTTP(w, r)
				return
			}
		}
		writeError(w, http.StatusForbidden, "forbidden", "client address is not allowlisted")
	})
}

func ipAllowed(ip net.IP, entry string) bool {
	if strings.Contains(entry, "/") {
		_, network, err := net.ParseCIDR(entry)
		return err == nil && network.Contains(ip)
	}
	return net.ParseIP(entry) != nil && net.ParseIP(entry).Equal(ip)
}

func clientIP(r *http.Request) string {
	if r.RemoteAddr == "" || r.RemoteAddr == "@" {
		return "local"
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func contains(list []string, value string) bool {
	for _, v := range list {
		if v == value {
			return true
		}
	}
	return false
}

// audit records a mutating action, ignoring storage errors after logging them.
func (s *Server) audit(r *http.Request, action, resource string, payload any) {
	s.auditAs(r, actor(r), action, resource, payload)
}

// auditAs records a mutating action under an explicit actor (used by login,
// where the principal is established only after the audit event).
func (s *Server) auditAs(r *http.Request, actorName, action, resource string, payload any) {
	body := ""
	if payload != nil {
		if data, err := json.Marshal(payload); err == nil {
			body = string(data)
		}
	}
	body = store.SanitizeAuditPayload(body)
	if err := s.store.AddAudit(r.Context(), actorName, action, resource, clientIP(r), body); err != nil {
		s.log.Warn("write audit event", "action", action, "error", err)
	}
	s.log.Info("audit", "actor", actorName, "action", action, "resource", resource, "payload", body)
}

type rateLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	return &rateLimiter{limit: limit, window: window, hits: make(map[string][]time.Time)}
}

func (l *rateLimiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	cutoff := now.Add(-l.window)
	kept := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.hits[key] = kept
		l.cleanupLocked(cutoff)
		return false
	}
	l.hits[key] = append(kept, now)
	l.cleanupLocked(cutoff)
	return true
}

// cleanupLocked drops keys whose whole window has expired; without it a
// long-lived daemon accumulates one map entry per ever-seen client address.
func (l *rateLimiter) cleanupLocked(cutoff time.Time) {
	for key, hits := range l.hits {
		kept := hits[:0]
		for _, t := range hits {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		if len(kept) == 0 {
			delete(l.hits, key)
			continue
		}
		l.hits[key] = kept
	}
}

var reCronField = regexp.MustCompile(`^[0-9*/,-]+$`)

// validCronSchedule is the single 5-field validation used for user cron jobs
// and backup policies. It intentionally accepts the standard numeric cron
// syntax only (lists, ranges, steps and wildcards).
func validCronSchedule(schedule string) bool {
	fields := strings.Fields(schedule)
	if len(fields) != 5 {
		return false
	}
	for _, field := range fields {
		if !reCronField.MatchString(field) {
			return false
		}
	}
	return true
}

// escapeCronPercent protects crontab(5) semantics: a bare % starts the
// command's stdin, and an already escaped \% is left alone.
func escapeCronPercent(command string) string {
	var out strings.Builder
	for i := 0; i < len(command); i++ {
		if command[i] == '%' && (i == 0 || command[i-1] != '\\') {
			out.WriteByte('\\')
		}
		out.WriteByte(command[i])
	}
	return out.String()
}

// ensureSocketDir creates the socket parent directory.
func ensureSocketDir(path string) error {
	return os.MkdirAll(filepath.Dir(path), 0o750)
}

// listenUnix creates a Unix listener with the given socket mode.
func listenUnix(path string, mode os.FileMode) (net.Listener, error) {
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, mode); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// userFromRequest returns the database user for the current principal.
func (s *Server) userFromRequest(r *http.Request) (*store.User, error) {
	p := principalFrom(r)
	if p == nil || p.UserID == 0 {
		return nil, store.ErrNotFound
	}
	return s.store.GetUserByID(r.Context(), p.UserID)
}

// tokenTTL returns the configured token lifetime.
func (s *Server) tokenTTL() time.Duration {
	return time.Duration(s.Config().AuthTokenTTL) * time.Hour
}
