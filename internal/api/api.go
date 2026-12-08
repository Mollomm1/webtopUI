// Package api implements the /api/v1 REST API (api/openapi.yaml).
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/catalog"
	"webtopui/internal/config"
	"webtopui/internal/gateway"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

type API struct {
	cfg      *config.Config
	st       *store.Store
	mgr      *sessions.Manager
	gw       *gateway.Gateway
	reg      *catalog.Registry
	log      *slog.Logger
	pwPolicy auth.PasswordPolicy
	version  string
	limiter  *limiter

	setupMu    sync.Mutex
	setupToken string
}

type Deps struct {
	Config   *config.Config
	Store    *store.Store
	Manager  *sessions.Manager
	Gateway  *gateway.Gateway
	Registry *catalog.Registry
	Log      *slog.Logger
	Version  string
}

func New(d Deps) *API {
	return &API{
		cfg: d.Config, st: d.Store, mgr: d.Manager, gw: d.Gateway, reg: d.Registry, log: d.Log, version: d.Version,
		pwPolicy: auth.PasswordPolicy{MinLength: d.Config.Security.PasswordMinLength},
		limiter:  newLimiter(20, time.Minute),
	}
}

// SetSetupToken arms first-run setup (called at start when no user exists).
func (a *API) SetSetupToken(tok string) {
	a.setupMu.Lock()
	a.setupToken = tok
	a.setupMu.Unlock()
}

// Register adds every /api/v1 route to mux.
func (a *API) Register(mux *http.ServeMux) {
	h := func(pattern string, fn http.HandlerFunc) { mux.HandleFunc(pattern, fn) }

	h("GET /api/v1/info", a.getInfo)
	h("POST /api/v1/setup", a.public(a.completeSetup))
	h("POST /api/v1/auth/login", a.public(a.login))
	h("POST /api/v1/auth/logout", a.authed(a.logout))
	h("GET /api/v1/auth/me", a.authed(a.me))
	h("POST /api/v1/auth/password", a.authed(a.changePassword))

	h("GET /api/v1/catalog", a.user(a.listCatalog))
	h("GET /api/v1/sessions", a.user(a.listMySessions))
	h("POST /api/v1/sessions", a.user(a.createSession))
	h("GET /api/v1/sessions/{id}", a.user(a.getSession))
	h("DELETE /api/v1/sessions/{id}", a.user(a.deleteSession))
	h("POST /api/v1/sessions/{id}/connect", a.user(a.connectSession))
	h("POST /api/v1/sessions/{id}/keepalive", a.user(a.keepaliveSession))

	h("GET /api/v1/admin/policy-definitions", a.admin(a.listPolicyDefinitions))
	h("GET /api/v1/admin/settings", a.admin(a.getSystemSettings))
	h("PUT /api/v1/admin/settings", a.admin(a.putSystemSettings))
	h("GET /api/v1/admin/users", a.admin(a.listUsers))
	h("POST /api/v1/admin/users", a.admin(a.createUser))
	h("GET /api/v1/admin/users/{id}", a.admin(a.getUser))
	h("PATCH /api/v1/admin/users/{id}", a.admin(a.updateUser))
	h("DELETE /api/v1/admin/users/{id}", a.admin(a.deleteUser))
	h("POST /api/v1/admin/users/{id}/password", a.admin(a.resetUserPassword))
	h("POST /api/v1/admin/users/{id}/unlock", a.admin(a.unlockUser))
	h("GET /api/v1/admin/groups", a.admin(a.listGroups))
	h("POST /api/v1/admin/groups", a.admin(a.createGroup))
	h("GET /api/v1/admin/groups/{id}", a.admin(a.getGroup))
	h("PATCH /api/v1/admin/groups/{id}", a.admin(a.updateGroup))
	h("DELETE /api/v1/admin/groups/{id}", a.admin(a.deleteGroup))
	h("GET /api/v1/admin/registry", a.admin(a.listRegistry))
	h("POST /api/v1/admin/registry/{id}/install", a.admin(a.installRegistryEntry))
	h("GET /api/v1/admin/workspaces", a.admin(a.listWorkspaces))
	h("POST /api/v1/admin/workspaces", a.admin(a.createWorkspace))
	h("GET /api/v1/admin/workspaces/{id}", a.admin(a.getWorkspace))
	h("PATCH /api/v1/admin/workspaces/{id}", a.admin(a.updateWorkspace))
	h("DELETE /api/v1/admin/workspaces/{id}", a.admin(a.deleteWorkspace))
	h("POST /api/v1/admin/workspaces/{id}/pull", a.admin(a.pullWorkspace))
	h("POST /api/v1/admin/workspaces/{id}/check-update", a.admin(a.checkWorkspaceUpdate))
	h("GET /api/v1/admin/sessions", a.admin(a.listAllSessions))
	h("DELETE /api/v1/admin/sessions/{id}", a.admin(a.terminateSession))

	h("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such API endpoint")
	})
}

// ---- request context ----

type reqCtx struct {
	user  *store.User
	login *store.AuthSession
	ip    string
}

type handler func(w http.ResponseWriter, r *http.Request, c *reqCtx)

// CookieName is the dashboard login cookie.
func (a *API) CookieName() string {
	if a.cfg.Secure() {
		return "__Host-webtopui_session"
	}
	return "webtopui_session"
}

// Authenticate resolves the login cookie of r (nil when absent or invalid).
func (a *API) Authenticate(r *http.Request) (*store.User, *store.AuthSession) {
	c, err := r.Cookie(a.CookieName())
	if err != nil || c.Value == "" {
		return nil, nil
	}
	login, u, err := a.st.GetAuthSession(r.Context(), auth.HashToken(c.Value))
	if err != nil || u.Disabled {
		return nil, nil
	}
	// Slide the idle timeout, at most once a minute.
	if time.Since(login.LastSeenAt) > time.Minute {
		_ = a.st.ExtendAuthSession(r.Context(), login.ID, time.Now().Add(a.cfg.LoginIdle),
			login.CreatedAt.Add(a.cfg.LoginLifetime))
	}
	return u, login
}

func (a *API) public(fn handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.sameOrigin(r) {
			writeError(w, http.StatusForbidden, "bad_origin", "cross-origin request refused")
			return
		}
		fn(w, r, &reqCtx{ip: a.ClientIP(r)})
	}
}

// authed requires a login; mutating requests also need the CSRF header.
func (a *API) authed(fn handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, login := a.Authenticate(r)
		if u == nil {
			writeError(w, http.StatusUnauthorized, "unauthenticated", "not logged in")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !a.sameOrigin(r) {
				writeError(w, http.StatusForbidden, "bad_origin", "cross-origin request refused")
				return
			}
			tok := r.Header.Get("X-CSRF-Token")
			if subtle.ConstantTimeCompare([]byte(tok), []byte(login.CSRFToken)) != 1 {
				writeError(w, http.StatusForbidden, "csrf", "missing or invalid X-CSRF-Token header")
				return
			}
		}
		fn(w, r, &reqCtx{user: u, login: login, ip: a.ClientIP(r)})
	}
}

// user is authed + the password does not have to be changed first.
func (a *API) user(fn handler) http.HandlerFunc {
	return a.authed(func(w http.ResponseWriter, r *http.Request, c *reqCtx) {
		if c.user.MustChangePassword {
			writeError(w, http.StatusForbidden, "must_change_password", "change your password first")
			return
		}
		fn(w, r, c)
	})
}

func (a *API) admin(fn handler) http.HandlerFunc {
	return a.user(func(w http.ResponseWriter, r *http.Request, c *reqCtx) {
		if c.user.Role != "admin" {
			writeError(w, http.StatusForbidden, "forbidden", "admin only")
			return
		}
		fn(w, r, c)
	})
}

// sameOrigin accepts requests whose Origin (or, failing that, Sec-Fetch-Site)
// shows they come from the dashboard. Session origins are other origins, so
// a desktop page cannot drive the API with the user's cookie.
func (a *API) sameOrigin(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		return o == a.cfg.PublicOrigin()
	}
	switch r.Header.Get("Sec-Fetch-Site") {
	case "", "same-origin", "none":
		return true
	}
	return false
}

// ClientIP returns the caller's address, honoring X-Forwarded-For from trusted proxies.
func (a *API) ClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !a.trusted(addr) {
		return host
	}
	xff := r.Header.Values("X-Forwarded-For")
	parts := strings.Split(strings.Join(xff, ","), ",")
	for i := len(parts) - 1; i >= 0; i-- {
		p := strings.TrimSpace(parts[i])
		pa, err := netip.ParseAddr(p)
		if err != nil {
			break
		}
		if !a.trusted(pa) {
			return p
		}
		host = p
	}
	return host
}

func (a *API) trusted(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range a.cfg.TrustedPrefix {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// ---- helpers ----

type apiError struct {
	Error     string            `json:"error"`
	Code      string            `json:"code,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"`
	SessionID string            `json:"session_id,omitempty"`
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, kind, msg string) {
	writeJSON(w, code, apiError{Error: msg, Code: kind})
}

func writeFieldErrors(w http.ResponseWriter, fields map[string]string) {
	msg := "invalid input"
	for k, v := range fields {
		msg = k + ": " + v
		break
	}
	writeJSON(w, http.StatusBadRequest, apiError{Error: msg, Code: "invalid", Fields: fields})
}

// decode reads a JSON body (max 1 MiB) into v.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	body := http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid_json", "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

// storeError maps store errors to responses.
func (a *API) storeError(w http.ResponseWriter, err error, what string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", what+" not found")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, "conflict", what+" already exists")
	case errors.Is(err, context.Canceled):
	default:
		a.log.Error("request failed", "what", what, "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func (a *API) audit(r *http.Request, c *reqCtx, action, target string, data map[string]any) {
	e := store.AuditEntry{Action: action, Target: target, IP: c.ip, Data: data}
	if c.user != nil {
		e.ActorID, e.ActorName = c.user.ID, c.user.Username
	}
	if err := a.st.Audit(context.WithoutCancel(r.Context()), e); err != nil {
		a.log.Warn("audit write failed", "action", action, "err", err)
	}
}

// ---- rate limiting (login, setup) ----

// limiter caps attempts per key (client IP) in a sliding window. Every attempt
// takes a slot up front, which bounds the password-hashing work a burst can
// cause; a successful login gives its slot back (refund), so only failures
// count and many users behind one address can still sign in.

type limiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

func newLimiter(max int, window time.Duration) *limiter {
	return &limiter{max: max, window: window, hits: map[string][]time.Time{}}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	h := l.hits[key]
	i := 0
	for i < len(h) && now.Sub(h[i]) > l.window {
		i++
	}
	h = h[i:]
	if len(h) >= l.max {
		l.hits[key] = h
		return false
	}
	l.hits[key] = append(h, now)
	if len(l.hits) > 50000 {
		l.hits = map[string][]time.Time{}
	}
	return true
}

// refund gives back the most recent slot taken for key.
func (l *limiter) refund(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h := l.hits[key]; len(h) > 0 {
		l.hits[key] = h[:len(h)-1]
	}
}
