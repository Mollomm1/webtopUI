// Package gateway proxies browser traffic to session containers (PLAN §5.3).
//
// Subdomain mode: each session is its own origin, <id>.<session_domain>. The
// dashboard hands the browser a one-time ticket URL; the gateway swaps the
// ticket for a host-only cookie on the session origin. Path mode: sessions
// live under /s/<id>/ on the dashboard origin and use the dashboard login.
//
// In both modes the gateway checks that the caller owns the session, injects
// the container's basic-auth header (users never see it), strips webtopUI
// cookies, proxies HTTP and WebSocket, and counts open streams for the reaper.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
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
}

// Targets resolves a ready session to its container (sessions.Manager).
type Targets interface {
	Target(ctx context.Context, sessionID string) (*sessions.Target, error)
}

type Gateway struct {
	cfg     *config.Config
	targets Targets
	tracker *sessions.Tracker
	st      Store
	keys    *auth.Keys
	log     *slog.Logger

	proxy *httputil.ReverseProxy

	mu      sync.Mutex
	tickets map[string]ticket
	logins  map[string]loginCheck
	streams map[*stream]struct{} // open WebSocket streams, closed when their login ends
}

type stream struct {
	userID, loginID string
	cancel          context.CancelFunc
}

type ticket struct {
	sessionID, userID, loginID string
	expires                    time.Time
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
		tickets: map[string]ticket{}, logins: map[string]loginCheck{}, streams: map[*stream]struct{}{}}
	g.proxy = &httputil.ReverseProxy{
		Rewrite:        g.rewrite,
		ModifyResponse: g.modifyResponse,
		ErrorHandler:   g.proxyError,
		FlushInterval:  -1,
		Transport: &http.Transport{
			Proxy:                 nil, // never send session traffic through an env proxy
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			MaxIdleConns:          256,
			MaxIdleConnsPerHost:   16,
			IdleConnTimeout:       90 * time.Second,
			ResponseHeaderTimeout: 60 * time.Second,
			DisableCompression:    true,
		},
	}
	return g
}

// DeskCookieName is the session-origin cookie.
func (g *Gateway) DeskCookieName() string {
	if g.cfg.Secure() {
		return "__Host-webtopui_desk"
	}
	return "webtopui_desk"
}

// IssueTicket returns a one-time connect URL for a ready session.
func (g *Gateway) IssueTicket(sessionID, userID, loginID string) string {
	if g.cfg.Routing.Mode == config.RoutingPath {
		return config.SessionPathPrefix(sessionID)
	}
	tok := auth.RandomToken(32)
	now := time.Now()
	g.mu.Lock()
	for k, t := range g.tickets {
		if now.After(t.expires) {
			delete(g.tickets, k)
		}
	}
	g.tickets[tok] = ticket{sessionID: sessionID, userID: userID, loginID: loginID, expires: now.Add(ticketTTL)}
	g.mu.Unlock()
	return g.cfg.SessionOrigin(sessionID) + ConnectPath + "?t=" + tok
}

func (g *Gateway) redeem(tok, sessionID string) (ticket, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	t, ok := g.tickets[tok]
	if !ok {
		return ticket{}, false
	}
	delete(g.tickets, tok) // single use, even when it does not match
	if time.Now().After(t.expires) || t.sessionID != sessionID {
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
	suffix := "." + g.cfg.Routing.SessionDomain
	if !strings.HasSuffix(host, suffix) {
		return "", false
	}
	id := strings.TrimSuffix(host, suffix)
	if !ValidSessionID(id) {
		return "", false
	}
	return id, true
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
	if r.URL.Path == ConnectPath {
		g.connect(w, r, sessionID)
		return
	}
	c, err := r.Cookie(g.DeskCookieName())
	if err != nil {
		g.deny(w, r, http.StatusUnauthorized, "Open this desktop from the webtopUI dashboard.")
		return
	}
	userID, loginID, ok := g.verifyDeskCookie(c.Value, sessionID)
	if !ok || !g.loginValid(r.Context(), loginID) {
		g.deny(w, r, http.StatusUnauthorized, "Your access to this desktop has expired. Open it again from the dashboard.")
		return
	}
	g.serveTarget(w, r, sessionID, userID, loginID)
}

// ServePath handles /s/<id>/... in path mode for an authenticated dashboard user.
func (g *Gateway) ServePath(w http.ResponseWriter, r *http.Request, sessionID, userID, loginID string) {
	g.serveTarget(w, r, sessionID, userID, loginID)
}

func (g *Gateway) serveTarget(w http.ResponseWriter, r *http.Request, sessionID, userID, loginID string) {
	t, err := g.targets.Target(r.Context(), sessionID)
	if err != nil || t.UserID != userID {
		switch {
		case errors.Is(err, sessions.ErrNotReady):
			g.deny(w, r, http.StatusServiceUnavailable, "This desktop is not running.")
		case err == nil || errors.Is(err, store.ErrNotFound):
			g.deny(w, r, http.StatusNotFound, "Desktop not found.")
		default:
			g.log.Warn("gateway: resolve session", "session", sessionID, "err", err)
			g.deny(w, r, http.StatusBadGateway, "Desktop unavailable.")
		}
		return
	}
	ctx := context.WithValue(r.Context(), targetKey, t)
	if isUpgrade(r) {
		g.tracker.Open(sessionID)
		defer g.tracker.Close(sessionID)
		// Cancelling the request context makes the reverse proxy close both
		// ends of the WebSocket: that is how logout ends open streams.
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(ctx)
		st := &stream{userID: userID, loginID: loginID, cancel: cancel}
		g.mu.Lock()
		g.streams[st] = struct{}{}
		g.mu.Unlock()
		defer func() {
			g.mu.Lock()
			delete(g.streams, st)
			g.mu.Unlock()
			cancel()
		}()
	} else {
		g.tracker.Touch(sessionID)
	}
	g.proxy.ServeHTTP(w, r.WithContext(ctx))
}

func isUpgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket") &&
		strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade")
}

func (g *Gateway) connect(w http.ResponseWriter, r *http.Request, sessionID string) {
	t, ok := g.redeem(r.URL.Query().Get("t"), sessionID)
	if !ok {
		g.deny(w, r, http.StatusUnauthorized, "This link has expired or was already used. Open the desktop again from the dashboard.")
		return
	}
	exp := time.Now().Add(deskCookieTTL)
	val := strings.Join([]string{t.sessionID, t.userID, t.loginID, strconv.FormatInt(exp.Unix(), 10)}, "|")
	http.SetCookie(w, &http.Cookie{
		Name:     g.DeskCookieName(),
		Value:    g.keys.Sign("desk", val),
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		Secure:   g.cfg.Secure(),
		SameSite: http.SameSiteLaxMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (g *Gateway) verifyDeskCookie(v, sessionID string) (userID, loginID string, ok bool) {
	raw, ok := g.keys.Verify("desk", v)
	if !ok {
		return "", "", false
	}
	p := strings.Split(raw, "|")
	if len(p) != 4 || p[0] != sessionID {
		return "", "", false
	}
	exp, err := strconv.ParseInt(p[3], 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return "", "", false
	}
	return p[1], p[2], true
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
	g.mu.Lock()
	defer g.mu.Unlock()
	g.logins = map[string]loginCheck{}
	for st := range g.streams {
		if st.userID == userID && (keepLoginID == "" || st.loginID != keepLoginID) {
			st.cancel()
		}
	}
}

// ourCookies are never forwarded to containers.
func (g *Gateway) isOurCookie(name string) bool {
	switch name {
	case "webtopui_session", "__Host-webtopui_session", "webtopui_desk", "__Host-webtopui_desk":
		return true
	}
	return false
}

func (g *Gateway) rewrite(pr *httputil.ProxyRequest) {
	t := pr.In.Context().Value(targetKey).(*sessions.Target)
	pr.Out.URL.Scheme = "http"
	pr.Out.URL.Host = t.Addr
	// Keep the browser's Host so Selkies' same-origin checks see the session origin.
	pr.Out.Host = pr.In.Host
	pr.Out.Header.Set("Authorization", t.AuthHeader)
	pr.Out.Header.Del("Proxy-Authorization")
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
