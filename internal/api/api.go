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
	"webtopui/internal/cluster"
	"webtopui/internal/config"
	"webtopui/internal/egress"
	"webtopui/internal/gateway"
	"webtopui/internal/rbac"
	"webtopui/internal/recordings"
	"webtopui/internal/sessions"
	"webtopui/internal/siem"
	"webtopui/internal/store"
)

type API struct {
	cfg      *config.Config
	st       *store.Store
	mgr      *sessions.Manager
	gw       *gateway.Gateway
	reg      *catalog.Registry
	keys     *auth.Keys
	egress   *egress.Service
	siem     *siem.Forwarder
	recs     *recordings.Store
	cl       *cluster.Cluster
	log      *slog.Logger
	pwPolicy auth.PasswordPolicy
	version  string
	limiter  *limiter
	mfaLimit *limiter
	hc       *http.Client

	setupMu    sync.Mutex
	setupToken string

	keyMu      sync.Mutex
	keyTouched map[string]time.Time

	ssoMu    sync.Mutex
	ssoCache map[string]*ssoClient

	gwMu      sync.Mutex
	gwNames   map[string]string
	gwNamesAt time.Time
}

type Deps struct {
	Config   *config.Config
	Store    *store.Store
	Manager  *sessions.Manager
	Gateway  *gateway.Gateway
	Registry *catalog.Registry
	Keys     *auth.Keys
	Egress   *egress.Service
	SIEM     *siem.Forwarder
	Recs     *recordings.Store
	Cluster  *cluster.Cluster
	Log      *slog.Logger
	Version  string
}

func New(d Deps) *API {
	return &API{
		cfg: d.Config, st: d.Store, mgr: d.Manager, gw: d.Gateway, reg: d.Registry, keys: d.Keys, egress: d.Egress, siem: d.SIEM, recs: d.Recs, cl: d.Cluster, log: d.Log, version: d.Version,
		pwPolicy:   auth.PasswordPolicy{MinLength: d.Config.Security.PasswordMinLength},
		limiter:    newLimiter(20, time.Minute),
		mfaLimit:   newLimiter(10, 5*time.Minute),
		hc:         &http.Client{Timeout: 15 * time.Second},
		keyTouched: map[string]time.Time{},
		ssoCache:   map[string]*ssoClient{},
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
	perm := a.perm

	h("GET /api/v1/info", a.getInfo)
	h("GET /api/v1/branding", a.getBranding)
	h("GET /api/v1/openapi.yaml", a.openAPIYAML)
	h("GET /api/v1/openapi.json", a.openAPIJSON)
	h("POST /api/v1/setup", a.public(a.completeSetup))
	h("POST /api/v1/auth/login", a.public(a.login))
	h("POST /api/v1/auth/mfa", a.public(a.loginMFA))
	h("POST /api/v1/auth/logout", a.authed(a.logout))
	h("GET /api/v1/auth/me", a.authed(a.me))
	h("POST /api/v1/auth/password", a.authed(a.changePassword))

	// SSO browser endpoints (redirects, not JSON).
	h("GET /api/v1/auth/sso/{slug}/start", a.ssoStart)
	h("GET /api/v1/auth/sso/{slug}/callback", a.ssoCallback)
	h("POST /api/v1/auth/sso/{slug}/acs", a.ssoACS)
	h("GET /api/v1/auth/sso/{slug}/complete", a.ssoComplete)
	h("GET /api/v1/auth/sso/{slug}/metadata", a.ssoMetadata)
	h("GET /api/v1/auth/sso/{slug}/slo", a.ssoSLO)
	h("POST /api/v1/auth/sso/{slug}/slo", a.ssoSLO)
	h("POST /api/v1/auth/sso/{slug}/backchannel-logout", a.ssoBackchannel)

	h("GET /api/v1/account/mfa", a.authed(a.getMFA))
	h("POST /api/v1/account/mfa/totp/setup", a.authed(a.totpSetup))
	h("POST /api/v1/account/mfa/totp/enable", a.authed(a.totpEnable))
	h("POST /api/v1/account/mfa/totp/disable", a.authed(a.totpDisable))
	h("POST /api/v1/account/mfa/webauthn/register/begin", a.authed(a.webauthnBegin))
	h("POST /api/v1/account/mfa/webauthn/register/finish", a.authed(a.webauthnFinish))
	h("DELETE /api/v1/account/mfa/webauthn/{id}", a.authed(a.webauthnDelete))
	h("POST /api/v1/account/mfa/recovery-codes", a.authed(a.newRecoveryCodes))

	h("GET /api/v1/catalog", a.user(a.listCatalog))
	h("GET /api/v1/sessions", a.principal(a.listMySessions))
	h("POST /api/v1/sessions", a.principal(a.createSession))
	h("GET /api/v1/sessions/shared", a.user(a.listSharedSessions))
	h("GET /api/v1/sessions/{id}", a.principal(a.getSession))
	h("DELETE /api/v1/sessions/{id}", a.principal(a.deleteSession))
	h("POST /api/v1/sessions/{id}/connect", a.principal(a.connectSession))
	h("POST /api/v1/sessions/{id}/keepalive", a.principal(a.keepaliveSession))
	h("POST /api/v1/sessions/{id}/stop", a.principal(a.stopSession))
	h("POST /api/v1/sessions/{id}/start", a.principal(a.startSession))
	h("POST /api/v1/sessions/{id}/pause", a.principal(a.pauseSession))
	h("POST /api/v1/sessions/{id}/resume", a.principal(a.resumeSession))
	h("GET /api/v1/sessions/{id}/shares", a.principal(a.listShares))
	h("POST /api/v1/sessions/{id}/shares", a.principal(a.createShare))
	h("DELETE /api/v1/sessions/{id}/shares/{share_id}", a.principal(a.revokeShare))
	h("GET /api/v1/sessions/{id}/events", a.principal(a.listSessionEvents))
	h("POST /api/v1/sessions/{id}/exec", perm(rbac.SessionsExec, a.execSession))
	h("POST /api/v1/shares/redeem", a.public(a.redeemShare))
	h("GET /api/v1/profiles", a.user(a.listMyProfiles))
	h("DELETE /api/v1/profiles/{workspace_id}", a.user(a.resetMyProfile))

	h("GET /api/v1/admin/permissions", a.anyPerm(a.listPermissions, rbac.GroupsView, rbac.RolesManage))
	h("GET /api/v1/admin/roles", a.anyPerm(a.listRoles, rbac.GroupsView, rbac.RolesManage))
	h("POST /api/v1/admin/roles", perm(rbac.RolesManage, a.createRole))
	h("GET /api/v1/admin/roles/{id}", a.anyPerm(a.getRole, rbac.GroupsView, rbac.RolesManage))
	h("PATCH /api/v1/admin/roles/{id}", perm(rbac.RolesManage, a.updateRole))
	h("DELETE /api/v1/admin/roles/{id}", perm(rbac.RolesManage, a.deleteRole))
	h("GET /api/v1/admin/api-keys", perm(rbac.APIKeysManage, a.listAPIKeys))
	h("POST /api/v1/admin/api-keys", perm(rbac.APIKeysManage, a.createAPIKey))
	h("DELETE /api/v1/admin/api-keys/{id}", perm(rbac.APIKeysManage, a.revokeAPIKey))
	h("GET /api/v1/admin/auth-providers", perm(rbac.AuthManage, a.listProviders))
	h("POST /api/v1/admin/auth-providers", perm(rbac.AuthManage, a.createProvider))
	h("GET /api/v1/admin/auth-providers/{id}", perm(rbac.AuthManage, a.getProvider))
	h("PATCH /api/v1/admin/auth-providers/{id}", perm(rbac.AuthManage, a.updateProvider))
	h("DELETE /api/v1/admin/auth-providers/{id}", perm(rbac.AuthManage, a.deleteProvider))
	h("POST /api/v1/admin/auth-providers/{id}/test", perm(rbac.AuthManage, a.testProvider))

	h("GET /api/v1/admin/policy-definitions", a.anyPerm(a.listPolicyDefinitions, rbac.SettingsView, rbac.GroupsView, rbac.WorkspacesView))
	h("GET /api/v1/admin/settings", perm(rbac.SettingsView, a.getSystemSettings))
	h("PUT /api/v1/admin/settings", perm(rbac.SettingsManage, a.putSystemSettings))
	h("PUT /api/v1/admin/branding", perm(rbac.SettingsManage, a.putBranding))
	h("GET /api/v1/admin/mappings", perm(rbac.SettingsView, a.listMappings))
	h("POST /api/v1/admin/mappings", perm(rbac.SettingsManage, a.createMapping))
	h("PATCH /api/v1/admin/mappings/{id}", perm(rbac.SettingsManage, a.updateMapping))
	h("DELETE /api/v1/admin/mappings/{id}", perm(rbac.SettingsManage, a.deleteMapping))
	h("GET /api/v1/admin/audit", perm(rbac.AuditView, a.listAudit))
	h("GET /api/v1/admin/stats", perm(rbac.DashboardView, a.getStats))

	h("GET /api/v1/admin/users", perm(rbac.UsersView, a.listUsers))
	h("POST /api/v1/admin/users", perm(rbac.UsersManage, a.createUser))
	h("GET /api/v1/admin/users/{id}", perm(rbac.UsersView, a.getUser))
	h("PATCH /api/v1/admin/users/{id}", perm(rbac.UsersManage, a.updateUser))
	h("DELETE /api/v1/admin/users/{id}", perm(rbac.UsersManage, a.deleteUser))
	h("POST /api/v1/admin/users/{id}/password", perm(rbac.UsersManage, a.resetUserPassword))
	h("POST /api/v1/admin/users/{id}/unlock", perm(rbac.UsersManage, a.unlockUser))
	h("POST /api/v1/admin/users/{id}/mfa/reset", perm(rbac.UsersManage, a.resetUserMFA))
	h("GET /api/v1/admin/profiles", perm(rbac.UsersManage, a.listProfiles))
	h("DELETE /api/v1/admin/profiles/{user_id}/{workspace_id}", perm(rbac.UsersManage, a.resetProfile))
	h("GET /api/v1/admin/groups", perm(rbac.GroupsView, a.listGroups))
	h("POST /api/v1/admin/groups", perm(rbac.GroupsManage, a.createGroup))
	h("GET /api/v1/admin/groups/{id}", perm(rbac.GroupsView, a.getGroup))
	h("PATCH /api/v1/admin/groups/{id}", perm(rbac.GroupsManage, a.updateGroup))
	h("DELETE /api/v1/admin/groups/{id}", perm(rbac.GroupsManage, a.deleteGroup))
	h("GET /api/v1/admin/registry", perm(rbac.WorkspacesView, a.listRegistry))
	h("POST /api/v1/admin/registry/{id}/install", perm(rbac.WorkspacesManage, a.installRegistryEntry))
	h("GET /api/v1/admin/docker-networks", perm(rbac.WorkspacesManage, a.listDockerNetworks))
	h("GET /api/v1/admin/workspaces", perm(rbac.WorkspacesView, a.listWorkspaces))
	h("POST /api/v1/admin/workspaces", perm(rbac.WorkspacesManage, a.createWorkspace))
	h("GET /api/v1/admin/workspaces/{id}", perm(rbac.WorkspacesView, a.getWorkspace))
	h("PATCH /api/v1/admin/workspaces/{id}", perm(rbac.WorkspacesManage, a.updateWorkspace))
	h("DELETE /api/v1/admin/workspaces/{id}", perm(rbac.WorkspacesManage, a.deleteWorkspace))
	h("POST /api/v1/admin/workspaces/{id}/pull", perm(rbac.WorkspacesManage, a.pullWorkspace))
	h("POST /api/v1/admin/workspaces/{id}/check-update", perm(rbac.WorkspacesManage, a.checkWorkspaceUpdate))
	h("GET /api/v1/admin/sessions", perm(rbac.SessionsView, a.listAllSessions))
	h("GET /api/v1/admin/sessions/history", perm(rbac.SessionsView, a.sessionHistory))
	h("GET /api/v1/admin/sessions/{id}", perm(rbac.SessionsView, a.adminSessionDetail))
	h("DELETE /api/v1/admin/sessions/{id}", perm(rbac.SessionsManage, a.terminateSession))
	h("POST /api/v1/admin/sessions/{id}/shadow", a.user(a.shadowSession))
	h("DELETE /api/v1/admin/sessions/{id}/participants/{pid}", a.principal(a.removeParticipant))

	a.registerSecurity(mux)
	a.registerNetwork(mux)
	a.registerEgressGateways(mux)
	a.registerSIEM(mux)
	a.registerCluster(mux)

	h("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "no such API endpoint")
	})
}

// ---- request context ----

// reqCtx is the caller of a request: a dashboard login (user + login) or an
// API key (key, no user), with the permissions it holds.
type reqCtx struct {
	user  *store.User
	login *store.AuthSession
	key   *store.APIKey
	perms rbac.Set
	ip    string
}

func (c *reqCtx) can(p string) bool { return c.perms.Has(p) }

// actor names the caller in session events.
func (c *reqCtx) actor() sessions.Actor {
	switch {
	case c.user != nil:
		return sessions.Actor{ID: c.user.ID, Name: c.user.Username}
	case c.key != nil:
		return sessions.Actor{Name: "api-key:" + c.key.Name}
	}
	return sessions.System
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
		fn(w, r, &reqCtx{ip: a.ClientIP(r), perms: rbac.Set{}})
	}
}

// authed requires a dashboard login; mutating requests also need the CSRF
// header. It is what /auth/* and /account/* use: they stay reachable while
// the password must be changed or a second factor enrolled.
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
		perms, err := a.st.UserPermissions(r.Context(), u)
		if err != nil {
			a.storeError(w, err, "permissions")
			return
		}
		fn(w, r, &reqCtx{user: u, login: login, perms: perms, ip: a.ClientIP(r)})
	}
}

// user is authed + no pending password change or second-factor enrollment.
func (a *API) user(fn handler) http.HandlerFunc {
	return a.authed(func(w http.ResponseWriter, r *http.Request, c *reqCtx) {
		if c.user.MustChangePassword {
			writeError(w, http.StatusForbidden, "must_change_password", "change your password first")
			return
		}
		if c.login.MFAEnrollRequired {
			writeError(w, http.StatusForbidden, "mfa_enroll_required", "set up two-factor authentication first")
			return
		}
		fn(w, r, c)
	})
}

// principal accepts an API key (Authorization: Bearer wtui_...) or a user login.
func (a *API) principal(fn handler) http.HandlerFunc {
	cookie := a.user(fn)
	return func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Get("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			cookie(w, r)
			return
		}
		ip := a.ClientIP(r)
		tok := strings.TrimPrefix(h, "Bearer ")
		if !a.limiter.allow("apikey:" + ip) {
			writeError(w, http.StatusTooManyRequests, "rate_limited", "too many failed API key attempts; wait a minute")
			return
		}
		k, err := a.st.APIKeyByHash(r.Context(), auth.HashToken(tok))
		now := time.Now()
		if !auth.LooksLikeAPIKey(tok) || err != nil || k.RevokedAt != nil || (k.ExpiresAt != nil && k.ExpiresAt.Before(now)) {
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				a.storeError(w, err, "api key")
				return
			}
			writeError(w, http.StatusUnauthorized, "invalid_api_key", "invalid, revoked or expired API key")
			return
		}
		a.limiter.refund("apikey:" + ip)
		a.keyMu.Lock()
		touch := now.Sub(a.keyTouched[k.ID]) > time.Minute
		if touch {
			a.keyTouched[k.ID] = now
		}
		a.keyMu.Unlock()
		if touch {
			_ = a.st.TouchAPIKey(r.Context(), k.ID, ip)
		}
		fn(w, r, &reqCtx{key: k, perms: rbac.NewSet(k.Permissions...), ip: ip})
	}
}

// perm is principal + permission p.
func (a *API) perm(p string, fn handler) http.HandlerFunc {
	return a.principal(func(w http.ResponseWriter, r *http.Request, c *reqCtx) {
		if !c.can(p) {
			writeError(w, http.StatusForbidden, "forbidden", "missing permission "+p)
			return
		}
		fn(w, r, c)
	})
}

// anyPerm is perm for endpoints that several permissions unlock, such as the
// policy definitions every policy editor needs.
func (a *API) anyPerm(fn handler, perms ...string) http.HandlerFunc {
	return a.principal(func(w http.ResponseWriter, r *http.Request, c *reqCtx) {
		for _, p := range perms {
			if c.can(p) {
				fn(w, r, c)
				return
			}
		}
		writeError(w, http.StatusForbidden, "forbidden", "missing permission "+strings.Join(perms, " or "))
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
	MFA       *mfaChallenge     `json:"mfa,omitempty"`
	// Rejections says why each Docker host refused a session (code no_host).
	Rejections []cluster.Rejection `json:"rejections,omitempty"`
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
	} else if c.key != nil {
		e.ActorName = "api-key:" + c.key.Name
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
