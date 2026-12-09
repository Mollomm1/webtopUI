// Package gateway proxies browser traffic to session containers (PLAN §5.3).
//
// Subdomain mode: each session is its own origin, <id>.<session_domain>. The
// dashboard hands the browser a one-time ticket URL; the gateway swaps the
// ticket for a host-only cookie on the session origin. Path mode: sessions
// live under /s/<id>/ on the dashboard origin and use the dashboard login.
//
// Path mode: sessions live under /s/<id>/ on the dashboard origin and use the
// same ticket flow with a cookie scoped to that path.
//
// Who may open a session is decided when the ticket is issued (owner, a
// share participant, an admin shadow); the desk cookie carries that access.
// Each request re-checks it: the dashboard login behind it (when there is
// one) must still exist and a participant must not be revoked or expired.
// Sessions run in Selkies secure mode: after connecting, the page opens with
// the participant's own Selkies token (#token=), which decides viewer or
// controller inside the desktop. The gateway injects the container's
// basic-auth header (users never see it) unless the client presents its
// token, strips webtopUI cookies, proxies HTTP and WebSocket, counts open
// streams for the reaper, and watches controller streams for user input
// (idle disconnect).
package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/config"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

// ConnectPath is the ticket-exchange endpoint on session origins.
const ConnectPath = "/_webtopui/connect"

const (
	ticketTTL     = 60 * time.Second
	deskCookieTTL = 12 * time.Hour
)

// Store is the part of the store the gateway needs.
type Store interface {
	AuthSessionValid(ctx context.Context, id string) (bool, error)
	ParticipantActive(ctx context.Context, id string) (bool, error)
}

// Owner is the participant id of a session's owner.
const Owner = "owner"

// Access describes who a connect ticket admits.
type Access struct {
	UserID        string // "" for guests of a link share
	LoginID       string // dashboard login to re-check ("" = none: API-issued or guest)
	ParticipantID string // Owner or a session_participants id
	Token         string // Selkies token of the participant ("" for pre-Phase-2 sessions)
	Controller    bool   // may send input (counts for idle tracking)
}

// Targets resolves a ready session to its container (sessions.Manager).
type Targets interface {
	Target(ctx context.Context, sessionID string) (*sessions.Target, error)
}

// Zones are the optional zone gateways of Targets (sessions.Manager): a
// session placed in a zone with its own public URL or session domain is
// served from there (any replica serves any session).
type Zones interface {
	// ConnectOrigin is the absolute origin of a session's connect link
	// ("" = the manager's own).
	ConnectOrigin(ctx context.Context, sessionID string) string
	// SessionDomains are the zones' session domains (subdomain mode).
	SessionDomains(ctx context.Context) []string
}

// Tickets keeps connect tickets where every replica can redeem them
// (*store.Store); without it tickets live in this process.
type Tickets interface {
	PutTicket(ctx context.Context, hash []byte, sessionID string, access any, expires time.Time) error
	TakeTicket(ctx context.Context, hash []byte) (sessionID string, access []byte, err error)
	SetIdleCut(ctx context.Context, id string, ms int64) error
}

// Bus fans stream changes out to the other replicas.
type Bus interface {
	Publish(kind, id string, data any)
}

type Gateway struct {
	cfg     *config.Config
	targets Targets
	tracker *sessions.Tracker
	st      Store
	keys    *auth.Keys
	log     *slog.Logger

	proxy *httputil.ReverseProxy

	db  Tickets
	bus Bus

	mu      sync.Mutex
	tickets map[string]ticket
	logins  map[string]loginCheck
	parts   map[string]loginCheck
	idleCut map[string]int64     // session id → unix ms of the last idle disconnect
	streams map[*stream]struct{} // open WebSocket streams, closed when their access ends
}

type stream struct {
	sessionID, userID, loginID, participantID string
	cancel                                    context.CancelFunc
}

type ticket struct {
	sessionID string
	access    Access
	expires   time.Time
}

type loginCheck struct {
	ok bool
	at time.Time
}

type ctxKey int

const targetKey ctxKey = 0

func New(cfg *config.Config, mgr *sessions.Manager, st Store, keys *auth.Keys, log *slog.Logger) *Gateway {
	return newGateway(cfg, mgr, mgr.Tracker, st, keys, log)
}

func newGateway(cfg *config.Config, targets Targets, tracker *sessions.Tracker, st Store, keys *auth.Keys, log *slog.Logger) *Gateway {
	g := &Gateway{cfg: cfg, targets: targets, tracker: tracker, st: st, keys: keys, log: log,
		tickets: map[string]ticket{}, logins: map[string]loginCheck{}, parts: map[string]loginCheck{},
		idleCut: map[string]int64{}, streams: map[*stream]struct{}{}}
	g.proxy = &httputil.ReverseProxy{
		Rewrite:        g.rewrite,
		ModifyResponse: g.modifyResponse,
		ErrorHandler:   g.proxyError,
		FlushInterval:  -1,
		Transport: &http.Transport{
			Proxy:                 nil, // never send session traffic through an env proxy
			DialContext:           g.dial,
			MaxIdleConns:          256,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			DisableCompression:    true,
		},
	}
	return g
}

// SetTickets stores connect tickets and idle cuts in the database, so a
// link issued by one replica works on all (set once at start).
func (g *Gateway) SetTickets(t Tickets) { g.db = t }

// SetBus fans stream disconnects out to the other replicas (set once at start).
func (g *Gateway) SetBus(b Bus) { g.bus = b }

// pseudoHost names a session's upstream in the proxy's connection pool:
// session addresses repeat across Docker hosts, session ids do not.
const pseudoHost = ".session.webtopui"

// dial connects to a session container, through its host's agent tunnel
// when it runs on another Docker host.
func (g *Gateway) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	id, ok := strings.CutSuffix(host, pseudoHost)
	if !ok {
		return nil, fmt.Errorf("gateway: unexpected upstream %q", addr)
	}
	t, err := g.targets.Target(ctx, id)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if t.Dial != nil {
		return t.Dial(dctx, network, t.Addr)
	}
	return (&net.Dialer{KeepAlive: 30 * time.Second}).DialContext(dctx, network, t.Addr)
}

// DeskCookieName is the session-origin cookie. Path mode scopes it to the
// session's path, which __Host- cookies cannot have.
func (g *Gateway) DeskCookieName() string {
	switch {
	case g.cfg.Routing.Mode == config.RoutingPath && g.cfg.Secure():
		return "__Secure-webtopui_desk"
	case g.cfg.Secure():
		return "__Host-webtopui_desk"
	}
	return "webtopui_desk"
}

// sessionBase is the URL path where a session's desktop lives.
func (g *Gateway) sessionBase(sessionID string) string {
	if g.cfg.Routing.Mode == config.RoutingPath {
		return config.SessionPathPrefix(sessionID)
	}
	return "/"
}

// IssueTicket returns a one-time connect URL for a ready session. In
// subdomain mode it is absolute (the session origin); in path mode relative.
func (g *Gateway) IssueTicket(sessionID string, a Access) string {
	tok := auth.RandomToken(32)
	now := time.Now()
	stored := false
	if g.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := g.db.PutTicket(ctx, ticketHash(tok), sessionID, a, now.Add(ticketTTL))
		cancel()
		if err != nil {
			g.log.Warn("gateway: store connect ticket; keeping it in memory", "err", err)
		}
		stored = err == nil
	}
	if !stored {
		g.mu.Lock()
		for k, t := range g.tickets {
			if now.After(t.expires) {
				delete(g.tickets, k)
			}
		}
		g.tickets[tok] = ticket{sessionID: sessionID, access: a, expires: now.Add(ticketTTL)}
		g.mu.Unlock()
	}
	origin := ""
	if z, ok := g.targets.(Zones); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		origin = z.ConnectOrigin(ctx, sessionID)
		cancel()
	}
	if g.cfg.Routing.Mode == config.RoutingPath {
		return origin + config.SessionPathPrefix(sessionID) + strings.TrimPrefix(ConnectPath, "/") + "?t=" + tok
	}
	if origin == "" {
		origin = g.cfg.SessionOrigin(sessionID)
	}
	return origin + ConnectPath + "?t=" + tok
}

func ticketHash(tok string) []byte {
	h := sha256.Sum256([]byte("webtopui-ticket:" + tok))
	return h[:]
}

func (g *Gateway) redeem(ctx context.Context, tok, sessionID string) (ticket, bool) {
	g.mu.Lock()
	t, ok := g.tickets[tok]
	if ok {
		delete(g.tickets, tok) // single use, even when it does not match
	}
	g.mu.Unlock()
	if !ok && g.db != nil && tok != "" {
		sid, raw, err := g.db.TakeTicket(ctx, ticketHash(tok))
		if err != nil {
			return ticket{}, false
		}
		var a Access
		if json.Unmarshal(raw, &a) != nil {
			return ticket{}, false
		}
		t, ok = ticket{sessionID: sid, access: a, expires: time.Now().Add(time.Second)}, true
	}
	if !ok || time.Now().After(t.expires) || t.sessionID != sessionID {
		return ticket{}, false
	}
	return t, true
}

// SessionIDFromHost returns the session id when host is a session origin (subdomain mode).
func (g *Gateway) SessionIDFromHost(host string) (string, bool) {
	if g.cfg.Routing.Mode != config.RoutingSubdomain {
		return "", false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	domains := []string{g.cfg.Routing.SessionDomain}
	if z, ok := g.targets.(Zones); ok {
		domains = append(domains, z.SessionDomains(context.Background())...)
	}
	for _, d := range domains {
		if id, ok := strings.CutSuffix(host, "."+d); ok && ValidSessionID(id) {
			return id, true
		}
	}
	return "", false
}

// ValidSessionID checks the id format (16 lowercase base32 characters).
func ValidSessionID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '2' && r <= '7') {
			return false
		}
	}
	return true
}

// ServeSubdomain handles every request to a session origin.
func (g *Gateway) ServeSubdomain(w http.ResponseWriter, r *http.Request, sessionID string) {
	g.serve(w, r, sessionID, "/")
}

// ServePath handles /s/<id>/... in path mode.
func (g *Gateway) ServePath(w http.ResponseWriter, r *http.Request, sessionID string) {
	g.serve(w, r, sessionID, config.SessionPathPrefix(sessionID))
}

func (g *Gateway) serve(w http.ResponseWriter, r *http.Request, sessionID, base string) {
	if r.URL.Path == base+strings.TrimPrefix(ConnectPath, "/") {
		g.connect(w, r, sessionID, base)
		return
	}
	if managerOnlyPath(r.URL.EscapedPath(), base) || managerOnlyPath(r.URL.Path, base) {
		g.deny(w, r, http.StatusForbidden, "This endpoint is not available through the gateway.")
		return
	}
	c, err := r.Cookie(g.DeskCookieName())
	if err != nil {
		g.deny(w, r, http.StatusUnauthorized, "Open this desktop from the webtopUI dashboard.")
		return
	}
	a, iat, ok := g.verifyDeskCookie(c.Value, sessionID)
	if !ok || (a.LoginID != "" && !g.loginValid(r.Context(), a.LoginID)) {
		g.deny(w, r, http.StatusUnauthorized, "Your access to this desktop has expired. Open it again from the dashboard.")
		return
	}
	if a.ParticipantID != Owner && !g.participantValid(r.Context(), a.ParticipantID) {
		g.deny(w, r, http.StatusForbidden, "This shared desktop is no longer available to you: the share was revoked or has expired.")
		return
	}
	g.serveTarget(w, r, sessionID, a, iat)
}

func (g *Gateway) serveTarget(w http.ResponseWriter, r *http.Request, sessionID string, a Access, iat int64) {
	t, err := g.targets.Target(r.Context(), sessionID)
	if err != nil || (a.ParticipantID == Owner && t.UserID != a.UserID) {
		switch {
		case errors.Is(err, sessions.ErrNotReady):
			g.deny(w, r, http.StatusServiceUnavailable, "This desktop is not running.")
		case errors.Is(err, sessions.ErrHostUnreachable):
			g.deny(w, r, http.StatusServiceUnavailable, "The server running this desktop is unreachable. "+
				"The desktop comes back when the server reconnects, or you can end it from the dashboard.")
		case err == nil || errors.Is(err, store.ErrNotFound):
			g.deny(w, r, http.StatusNotFound, "Desktop not found.")
		default:
			g.log.Warn("gateway: resolve session", "session", sessionID, "err", err)
			g.deny(w, r, http.StatusBadGateway, "Desktop unavailable.")
		}
		return
	}
	g.mu.Lock()
	cut := g.idleCut[sessionID]
	g.mu.Unlock()
	if t.IdleCutMs > cut {
		cut = t.IdleCutMs
	}
	if cut != 0 && iat <= cut && isUpgrade(r) {
		g.deny(w, r, http.StatusForbidden, "Disconnected after inactivity. Reconnect from the dashboard.")
		return
	}
	ctx := context.WithValue(r.Context(), targetKey, t)
	if isUpgrade(r) {
		g.tracker.Open(sessionID)
		defer g.tracker.Close(sessionID)
		// Cancelling the request context makes the reverse proxy close both
		// ends of the WebSocket: that is how logout, revocation, stop and
		// idle disconnect end open streams.
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		st := &stream{sessionID: sessionID, userID: a.UserID, loginID: a.LoginID, participantID: a.ParticipantID, cancel: cancel}
		g.mu.Lock()
		g.streams[st] = struct{}{}
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			delete(g.streams, st)
			g.mu.Unlock()
			cancel()
		}()
		if a.Controller {
			w = &inspectWriter{ResponseWriter: w, onInput: throttle(time.Second, func() { g.tracker.Input(sessionID) })}
		}
	} else {
		g.tracker.Touch(sessionID)
	}
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

func isUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

func (g *Gateway) connect(w http.ResponseWriter, r *http.Request, sessionID, base string) {
	t, ok := g.redeem(r.Context(), r.URL.Query().Get("t"), sessionID)
	if !ok {
		g.deny(w, r, http.StatusUnauthorized, "This link has expired or was already used. Open the desktop again from the dashboard.")
		return
	}
	now := time.Now()
	exp := now.Add(deskCookieTTL)
	a := t.access
	ctl := "v"
	if a.Controller {
		ctl = "c"
	}
	val := strings.Join([]string{t.sessionID, a.UserID, a.LoginID, a.ParticipantID, ctl,
		strconv.FormatInt(now.UnixMilli(), 10), strconv.FormatInt(exp.Unix(), 10)}, "|")
	http.SetCookie(w, &http.Cookie{
		Name:     g.DeskCookieName(),
		Value:    g.keys.Sign("desk", val),
		Path:     base,
		Expires:  exp,
		HttpOnly: true,
		Secure:   g.cfg.Secure(),
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	dest := base
	if a.Token != "" {
		// The fragment never reaches a server; the Selkies client reads it.
		dest += "#token=" + url.QueryEscape(a.Token)
	}
	http.Redirect(w, r, dest, http.StatusSeeOther)
}

func (g *Gateway) verifyDeskCookie(v, sessionID string) (Access, int64, bool) {
	raw, ok := g.keys.Verify("desk", v)
	if !ok {
		return Access{}, 0, false
	}
	p := strings.Split(raw, "|")
	if len(p) != 7 || p[0] != sessionID || p[3] == "" {
		return Access{}, 0, false
	}
	iat, err1 := strconv.ParseInt(p[5], 10, 64)
	exp, err2 := strconv.ParseInt(p[6], 10, 64)
	if err1 != nil || err2 != nil || time.Now().Unix() > exp {
		return Access{}, 0, false
	}
	return Access{UserID: p[1], LoginID: p[2], ParticipantID: p[3], Controller: p[4] == "c"}, iat, true
}

// participantValid checks (cached 5 s) that a share or shadow is still active.
func (g *Gateway) participantValid(ctx context.Context, id string) bool {
	g.mu.Lock()
	c, ok := g.parts[id]
	g.mu.Unlock()
	if ok && time.Since(c.at) < 5*time.Second {
		return c.ok
	}
	valid, err := g.st.ParticipantActive(ctx, id)
	if err != nil {
		return false
	}
	g.mu.Lock()
	if len(g.parts) > 10000 {
		g.parts = map[string]loginCheck{}
	}
	g.parts[id] = loginCheck{ok: valid, at: time.Now()}
	g.mu.Unlock()
	return valid
}

// DisconnectSession closes every open stream of a session (stop, pause,
// delete, idle disconnect), on every replica.
func (g *Gateway) DisconnectSession(sessionID string) {
	g.publish("disconnect_session", sessionID)
	g.disconnectSession(sessionID)
}

func (g *Gateway) disconnectSession(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for st := range g.streams {
		if st.sessionID == sessionID {
			st.cancel()
		}
	}
}

// DisconnectParticipant closes a revoked participant's streams and forgets
// its cached check, so its next request is refused.
func (g *Gateway) DisconnectParticipant(id string) {
	g.publish("disconnect_participant", id)
	g.disconnectParticipant(id)
}

func (g *Gateway) disconnectParticipant(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.parts[id] = loginCheck{ok: false, at: time.Now()}
	for st := range g.streams {
		if st.participantID == id {
			st.cancel()
		}
	}
}

// IdleCut refuses new streams opened with desk cookies issued up to now, so
// a client cannot reconnect on its own after an idle disconnect; opening the
// desktop again from the dashboard issues a fresh cookie.
func (g *Gateway) IdleCut(sessionID string) {
	now := time.Now().UnixMilli()
	g.mu.Lock()
	g.idleCut[sessionID] = now
	g.mu.Unlock()
	if g.db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := g.db.SetIdleCut(ctx, sessionID, now); err != nil {
			g.log.Warn("gateway: store idle cut", "session", sessionID, "err", err)
		}
		cancel()
	}
}

// loginValid checks (cached 10 s) that the dashboard login behind a desk
// cookie still exists, so logging out or disabling a user cuts desktop access.
func (g *Gateway) loginValid(ctx context.Context, loginID string) bool {
	g.mu.Lock()
	c, ok := g.logins[loginID]
	g.mu.Unlock()
	if ok && time.Since(c.at) < 10*time.Second {
		return c.ok
	}
	valid, err := g.st.AuthSessionValid(ctx, loginID)
	if err != nil {
		return false
	}
	g.mu.Lock()
	if len(g.logins) > 10000 {
		g.logins = map[string]loginCheck{}
	}
	g.logins[loginID] = loginCheck{ok: valid, at: time.Now()}
	g.mu.Unlock()
	return valid
}

// ForgetLogin is called after a dashboard login ends (logout): it drops the
// cached login check and closes the desktop streams opened under that login.
func (g *Gateway) ForgetLogin(loginID string) {
	g.publish("forget_login", loginID)
	g.forgetLogin(loginID)
}

func (g *Gateway) forgetLogin(loginID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.logins, loginID)
	for st := range g.streams {
		if st.loginID == loginID {
			st.cancel()
		}
	}
}

// ForgetUser is called after a user's logins were ended (disabled, deleted,
// password changed or reset): it closes their desktop streams except those of
// keepLoginID ("" = all) and drops every cached login check.
func (g *Gateway) ForgetUser(userID, keepLoginID string) {
	g.publish("forget_user", userID+"|"+keepLoginID)
	g.forgetUser(userID, keepLoginID)
}

func (g *Gateway) forgetUser(userID, keepLoginID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.logins = map[string]loginCheck{}
	for st := range g.streams {
		if st.userID == userID && st.loginID != "" && (keepLoginID == "" || st.loginID != keepLoginID) {
			st.cancel()
		}
	}
}

func (g *Gateway) publish(op, id string) {
	if g.bus != nil {
		g.bus.Publish("gateway", id, op)
	}
}

// OnBus applies a stream change published by another replica.
func (g *Gateway) OnBus(id string, op string) {
	switch op {
	case "disconnect_session":
		g.disconnectSession(id)
	case "disconnect_participant":
		g.disconnectParticipant(id)
	case "forget_login":
		g.forgetLogin(id)
	case "forget_user":
		u, keep, _ := strings.Cut(id, "|")
		g.forgetUser(u, keep)
	}
}

// ourCookies are never forwarded to containers.
func (g *Gateway) isOurCookie(name string) bool {
	switch name {
	case "webtopui_session", "__Host-webtopui_session", "webtopui_desk", "__Host-webtopui_desk",
		"__Secure-webtopui_desk", "webtopui_sso", "__Host-webtopui_sso":
		return true
	}
	return false
}

func (g *Gateway) rewrite(pr *httputil.ProxyRequest) {
	t := pr.In.Context().Value(targetKey).(*sessions.Target)
	pr.Out.URL.Scheme = "http"
	_, port, _ := net.SplitHostPort(t.Addr)
	pr.Out.URL.Host = net.JoinHostPort(t.SessionID+pseudoHost, port)
	// Keep the browser's Host so Selkies' same-origin checks see the session origin.
	pr.Out.Host = pr.In.Host
	// Selkies API calls of a secure-mode page carry the participant's own
	// token, which decides its role; everything else gets the container's
	// basic auth (which Selkies treats as a viewer on its API routes).
	if !(t.Secure && strings.HasPrefix(pr.In.Header.Get("Authorization"), "Bearer ")) {
		pr.Out.Header.Set("Authorization", t.AuthHeader)
	}
	pr.Out.Header.Del("Proxy-Authorization")
	pr.Out.Header.Del("Selkies-Authorization") // the master token header is the manager's alone
	// Keep WebSocket frames uncompressed so the gateway can see input (S6).
	pr.Out.Header.Del("Sec-WebSocket-Extensions")
	if cs := pr.In.Cookies(); len(cs) > 0 {
		pr.Out.Header.Del("Cookie")
		var keep []string
		for _, c := range cs {
			if !g.isOurCookie(c.Name) {
				keep = append(keep, c.Name+"="+c.Value)
			}
		}
		if len(keep) > 0 {
			pr.Out.Header.Set("Cookie", strings.Join(keep, "; "))
		}
	}
	pr.SetXForwarded()
	if g.cfg.Secure() {
		pr.Out.Header.Set("X-Forwarded-Proto", "https")
	}
}

func (g *Gateway) modifyResponse(resp *http.Response) error {
	h := resp.Header
	// The gateway, not the container, decides who may frame a desktop.
	h.Set("Content-Security-Policy", "frame-ancestors 'self' "+g.cfg.PublicOrigin())
	h.Del("X-Frame-Options")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "same-origin")
	h.Del("Access-Control-Allow-Origin")
	h.Del("Access-Control-Allow-Credentials")
	cookies := h.Values("Set-Cookie")
	if len(cookies) == 0 {
		return nil
	}
	t := resp.Request.Context().Value(targetKey).(*sessions.Target)
	h.Del("Set-Cookie")
	for _, c := range cookies {
		name, _, _ := strings.Cut(c, "=")
		if g.isOurCookie(strings.TrimSpace(name)) {
			continue // a container never sets webtopUI's cookies
		}
		prefix := ""
		if g.cfg.Routing.Mode == config.RoutingPath {
			// Scope container cookies to the session's path so two desktops
			// in one browser do not overwrite each other's cookies.
			prefix = config.SessionPathPrefix(t.SessionID)
		}
		h.Add("Set-Cookie", scopeCookie(c, prefix))
	}
	return nil
}

// scopeCookie makes a container's Set-Cookie value host-only (no Domain, so
// a desktop cannot plant cookies on the dashboard or on other sessions under
// the same parent domain) and, when prefix is set (path mode), rewrites a
// Path of "/" or no Path to prefix.
func scopeCookie(v, prefix string) string {
	parts := strings.Split(v, ";")
	found := false
	for i, p := range parts {
		if i == 0 {
			continue // name=value
		}
		k, val, _ := strings.Cut(strings.TrimSpace(p), "=")
		if strings.EqualFold(k, "path") {
			found = true
			if prefix != "" && (val == "/" || val == "") {
				parts[i] = " Path=" + prefix
			}
		}
		if strings.EqualFold(k, "domain") {
			parts[i] = "" // host-only
		}
	}
	if !found && prefix != "" {
		parts = append(parts, " Path="+prefix)
	}
	var out []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ";")
}

func (g *Gateway) proxyError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	g.log.Debug("gateway: upstream error", "path", r.URL.Path, "err", err)
	g.deny(w, r, http.StatusBadGateway, "The desktop is not answering. It may still be starting, or it has stopped.")
}

// deny writes a small HTML page for navigations and plain text otherwise.
func (g *Gateway) deny(w http.ResponseWriter, r *http.Request, code int, msg string) {
	w.Header().Set("Cache-Control", "no-store")
	if !strings.Contains(r.Header.Get("Accept"), "text/html") {
		http.Error(w, msg, code)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'self' "+g.cfg.PublicOrigin())
	w.WriteHeader(code)
	fmt.Fprintf(w, `<!doctype html><meta charset="utf-8"><title>webtopUI</title>
<body style="font-family:system-ui,sans-serif;display:grid;place-items:center;min-height:90vh;color:#334">
<div style="text-align:center;max-width:32rem"><h1 style="font-size:1.25rem">%s</h1>
<p><a href="%s/">Back to the dashboard</a></p></div></body>`, html.EscapeString(msg), html.EscapeString(g.cfg.PublicOrigin()))
}
