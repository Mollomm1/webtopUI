package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"webtopui/internal/auth"
	"webtopui/internal/config"
	"webtopui/internal/sessions"
	"webtopui/internal/store"
)

const (
	sidA = "aaaaaaaaaaaaaaaa"
	sidB = "bbbbbbbbbbbbbbbb"
)

type fakeTargets map[string]*sessions.Target

func (f fakeTargets) Target(_ context.Context, id string) (*sessions.Target, error) {
	if t, ok := f[id]; ok {
		return t, nil
	}
	return nil, store.ErrNotFound
}

type fakeLogins struct {
	mu    sync.Mutex
	valid map[string]bool
	parts map[string]bool
}

func (f *fakeLogins) AuthSessionValid(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.valid[id], nil
}

func (f *fakeLogins) ParticipantActive(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.parts[id], nil
}

// upstream records what the gateway forwards and answers like a desktop.
type upstream struct {
	srv  *httptest.Server
	mu   sync.Mutex
	last *http.Request
}

func newUpstream(t *testing.T) *upstream {
	u := &upstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.last = r.Clone(context.Background())
		u.mu.Unlock()
		w.Header().Add("Set-Cookie", "app=1; Path=/; Domain=webtop.test")
		w.Header().Add("Set-Cookie", "webtopui_session=evil; Path=/")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		io.WriteString(w, "desktop")
	}))
	t.Cleanup(u.srv.Close)
	return u
}

func (u *upstream) lastRequest() *http.Request {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.last
}

type env struct {
	g      *Gateway
	up     *upstream
	logins *fakeLogins
	cfg    *config.Config
}

func newEnv(t *testing.T, mode string) *env {
	t.Helper()
	cfg := config.Default()
	cfg.DatabaseURL = "postgres://unused"
	cfg.PublicURL = "http://webtop.test"
	cfg.Routing.Mode = mode
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	keys, err := auth.NewKeys([]byte(strings.Repeat("k", 32)))
	if err != nil {
		t.Fatal(err)
	}
	up := newUpstream(t)
	addr := strings.TrimPrefix(up.srv.URL, "http://")
	targets := fakeTargets{
		sidA: {SessionID: sidA, UserID: "alice", Addr: addr, AuthHeader: "Basic c2VjcmV0"},
		sidB: {SessionID: sidB, UserID: "bob", Addr: addr, AuthHeader: "Basic b3RoZXI="},
	}
	logins := &fakeLogins{valid: map[string]bool{"login-alice": true, "login-bob": true},
		parts: map[string]bool{"share-bob": true}}
	g := newGateway(cfg, targets, sessions.NewTracker(), logins, keys, slog.New(slog.NewTextHandler(io.Discard, nil)))
	return &env{g: g, up: up, logins: logins, cfg: cfg}
}

// do sends a request to a session origin through the gateway.
func (e *env) do(sid, path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://"+sid+".webtop.test"+path, nil)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	e.g.ServeSubdomain(w, r, sid)
	return w
}

func owner(user, login string) Access {
	return Access{UserID: user, LoginID: login, ParticipantID: Owner, Controller: true}
}

// connect redeems a fresh ticket for (sid, user, login) as the owner and returns the desk cookie.
func (e *env) connect(t *testing.T, sid, user, login string) *http.Cookie {
	t.Helper()
	return e.connectAs(t, sid, owner(user, login))
}

func (e *env) connectAs(t *testing.T, sid string, a Access) *http.Cookie {
	t.Helper()
	u, err := url.Parse(e.g.IssueTicket(sid, a))
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != sid+".webtop.test" || u.Path != ConnectPath {
		t.Fatalf("ticket URL %s", u)
	}
	w := e.do(sid, u.RequestURI())
	want := "/"
	if a.Token != "" {
		want = "/#token=" + url.QueryEscape(a.Token)
	}
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
		t.Fatalf("connect: %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == e.g.DeskCookieName() {
			if !c.HttpOnly || c.Domain != "" || c.Path != "/" {
				t.Errorf("desk cookie attributes: %+v", c)
			}
			return c
		}
	}
	t.Fatal("no desk cookie")
	return nil
}

func TestTicketExchangeAndProxy(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	desk := e.connect(t, sidA, "alice", "login-alice")

	w := e.do(sidA, "/index.html", desk, &http.Cookie{Name: "webtopui_session", Value: "dashboard-secret"},
		&http.Cookie{Name: "app", Value: "keep"})
	if w.Code != http.StatusOK || w.Body.String() != "desktop" {
		t.Fatalf("proxy: %d %q", w.Code, w.Body.String())
	}
	got := e.up.lastRequest()
	if got.Header.Get("Authorization") != "Basic c2VjcmV0" {
		t.Errorf("Authorization not injected: %q", got.Header.Get("Authorization"))
	}
	if c := got.Header.Get("Cookie"); c != "app=keep" {
		t.Errorf("forwarded cookies = %q, want only the app cookie", c)
	}
	if got.Host != sidA+".webtop.test" {
		t.Errorf("Host = %q, want the session origin", got.Host)
	}

	h := w.Header()
	if csp := h.Get("Content-Security-Policy"); csp != "frame-ancestors 'self' http://webtop.test" {
		t.Errorf("CSP = %q", csp)
	}
	if h.Get("X-Frame-Options") != "" || h.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("container framing/CORS headers leaked: %v", h)
	}
	setCookies := h.Values("Set-Cookie")
	if len(setCookies) != 1 || strings.Contains(strings.ToLower(setCookies[0]), "domain") ||
		!strings.HasPrefix(setCookies[0], "app=1") {
		t.Errorf("Set-Cookie = %q, want only a host-only app cookie", setCookies)
	}
}

func TestTicketIsSingleUseAndSessionBound(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	u, _ := url.Parse(e.g.IssueTicket(sidA, owner("alice", "login-alice")))

	// Presented on another session's origin: refused, and burned.
	if w := e.do(sidB, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("ticket on wrong origin: %d", w.Code)
	}
	if w := e.do(sidA, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("burned ticket accepted: %d", w.Code)
	}

	u, _ = url.Parse(e.g.IssueTicket(sidA, owner("alice", "login-alice")))
	if w := e.do(sidA, u.RequestURI()); w.Code != http.StatusSeeOther {
		t.Fatalf("first use: %d", w.Code)
	}
	if w := e.do(sidA, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("replay accepted: %d", w.Code)
	}
	if w := e.do(sidA, ConnectPath+"?t=forged"); w.Code != http.StatusUnauthorized {
		t.Fatalf("forged ticket accepted: %d", w.Code)
	}
}

func TestDeskCookieChecks(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	desk := e.connect(t, sidA, "alice", "login-alice")

	if w := e.do(sidA, "/"); w.Code != http.StatusUnauthorized {
		t.Errorf("no cookie: %d", w.Code)
	}
	// A cookie for session A does not open session B.
	if w := e.do(sidB, "/", &http.Cookie{Name: desk.Name, Value: desk.Value}); w.Code != http.StatusUnauthorized {
		t.Errorf("cookie replayed on another session: %d", w.Code)
	}
	tampered := *desk
	tampered.Value = strings.Replace(desk.Value, sidA, sidB, 1)
	if w := e.do(sidB, "/", &tampered); w.Code != http.StatusUnauthorized {
		t.Errorf("tampered cookie: %d", w.Code)
	}
	// A ticket issued to bob for alice's session is useless: the owner check fails.
	bobDesk := e.connect(t, sidA, "bob", "login-bob")
	if w := e.do(sidA, "/", bobDesk); w.Code != http.StatusNotFound {
		t.Errorf("non-owner: %d", w.Code)
	}
	// Logging out cuts desktop access.
	e.logins.mu.Lock()
	e.logins.valid["login-alice"] = false
	e.logins.mu.Unlock()
	e.g.ForgetLogin("login-alice")
	if w := e.do(sidA, "/", desk); w.Code != http.StatusUnauthorized {
		t.Errorf("after logout: %d", w.Code)
	}
}

func TestSessionIDFromHost(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	for host, want := range map[string]string{
		sidA + ".webtop.test":          sidA,
		sidA + ".webtop.test:8443":     sidA,
		"AAAAAAAAAAAAAAAA.webtop.test": sidA,
		sidA + ".webtop.test.":         sidA,
		"webtop.test":                  "",
		"x." + sidA + ".webtop.test":   "",
		sidA + ".evil.test":            "",
		"aaaaaaaaaaaaaaa1.webtop.test": "",
	} {
		got, ok := e.g.SessionIDFromHost(host)
		if got != want || ok != (want != "") {
			t.Errorf("SessionIDFromHost(%q) = %q, %v; want %q", host, got, ok, want)
		}
	}
	p := newEnv(t, config.RoutingPath)
	if _, ok := p.g.SessionIDFromHost(sidA + ".webtop.test"); ok {
		t.Error("path mode must not route by host")
	}
}

func TestPathModeScopesCookies(t *testing.T) {
	e := newEnv(t, config.RoutingPath)
	base := "/s/" + sidA + "/"
	ticket := e.g.IssueTicket(sidA, Access{UserID: "alice", LoginID: "login-alice", ParticipantID: Owner, Token: "tok"})
	if !strings.HasPrefix(ticket, base+"_webtopui/connect?t=") {
		t.Fatalf("path-mode connect URL = %q", ticket)
	}
	serve := func(path string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://webtop.test"+path, nil)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		e.g.ServePath(w, r, sidA)
		return w
	}
	if w := serve(base); w.Code != http.StatusUnauthorized {
		t.Fatalf("path mode without a desk cookie: %d", w.Code)
	}
	w := serve(ticket)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != base+"#token=tok" {
		t.Fatalf("path connect: %d %q", w.Code, w.Header().Get("Location"))
	}
	var desk *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == e.g.DeskCookieName() {
			desk = c
		}
	}
	if desk == nil || desk.Path != base {
		t.Fatalf("desk cookie %+v, want path %s", desk, base)
	}
	w = serve(base, desk)
	if w.Code != http.StatusOK {
		t.Fatalf("path proxy: %d", w.Code)
	}
	if got := w.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != "app=1; Path=/s/"+sidA+"/" {
		t.Errorf("Set-Cookie = %q", got)
	}
	// Bob owning a cookie for alice's session as "owner" is refused.
	bob := e.g.IssueTicket(sidA, owner("bob", "login-bob"))
	w = serve(bob)
	for _, c := range w.Result().Cookies() {
		if c.Name == e.g.DeskCookieName() {
			desk = c
		}
	}
	if w := serve(base, desk); w.Code != http.StatusNotFound {
		t.Errorf("non-owner in path mode: %d", w.Code)
	}
}

// TestSharesAndRevocation: a participant connects with its own Selkies
// token; revoking it closes access at once.
func TestSharesAndRevocation(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	share := Access{UserID: "bob", LoginID: "login-bob", ParticipantID: "share-bob", Token: "bob tok", Controller: false}
	desk := e.connectAs(t, sidA, share)
	if w := e.do(sidA, "/", desk); w.Code != http.StatusOK {
		t.Fatalf("participant: %d", w.Code)
	}
	e.logins.mu.Lock()
	e.logins.parts["share-bob"] = false
	e.logins.mu.Unlock()
	e.g.DisconnectParticipant("share-bob")
	if w := e.do(sidA, "/", desk); w.Code != http.StatusForbidden {
		t.Errorf("revoked participant: %d", w.Code)
	}
	// A guest link (no login) is checked only against its participant.
	e.logins.mu.Lock()
	e.logins.parts["guest"] = true
	e.logins.mu.Unlock()
	guest := e.connectAs(t, sidA, Access{ParticipantID: "guest", Token: "g"})
	if w := e.do(sidA, "/", guest); w.Code != http.StatusOK {
		t.Errorf("guest: %d", w.Code)
	}
	// Logging out everywhere does not touch guests, and a forged
	// participant id in the cookie is impossible (signed).
	e.g.ForgetUser("alice", "")
	if w := e.do(sidA, "/", guest); w.Code != http.StatusOK {
		t.Errorf("guest after owner logout: %d", w.Code)
	}
}

// TestSecureModeHeaders: in secure mode a client's own bearer token passes
// through, the master token header never does, and compression is not
// negotiated (S6 input inspection).
func TestSecureModeHeaders(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	tg := e.g.targets.(fakeTargets)
	tg[sidA].Secure = true
	desk := e.connect(t, sidA, "alice", "login-alice")
	send := func(h map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "http://"+sidA+".webtop.test/api/x", nil)
		r.AddCookie(desk)
		for k, v := range h {
			r.Header.Set(k, v)
		}
		e.g.ServeSubdomain(httptest.NewRecorder(), r, sidA)
		return e.up.lastRequest()
	}
	got := send(map[string]string{"Authorization": "Bearer participant", "Selkies-Authorization": "Bearer master",
		"Sec-WebSocket-Extensions": "permessage-deflate"})
	if got.Header.Get("Authorization") != "Bearer participant" {
		t.Errorf("client bearer not kept: %q", got.Header.Get("Authorization"))
	}
	if got.Header.Get("Selkies-Authorization") != "" || got.Header.Get("Sec-WebSocket-Extensions") != "" {
		t.Errorf("headers leaked: %v", got.Header)
	}
	if got = send(map[string]string{"Authorization": "Basic Zm9vOmJhcg=="}); got.Header.Get("Authorization") != "Basic c2VjcmV0" {
		t.Errorf("basic auth not replaced: %q", got.Header.Get("Authorization"))
	}
	tg[sidA].Secure = false
	if got = send(map[string]string{"Authorization": "Bearer participant"}); got.Header.Get("Authorization") != "Basic c2VjcmV0" {
		t.Errorf("non-secure session must always get basic auth: %q", got.Header.Get("Authorization"))
	}
}

func TestScopeCookie(t *testing.T) {
	for _, tc := range []struct{ in, prefix, want string }{
		{"a=1; Path=/; Domain=example.com; HttpOnly", "", "a=1; Path=/; HttpOnly"},
		{"a=1", "/s/x/", "a=1; Path=/s/x/"},
		{"a=1; Path=/sub", "/s/x/", "a=1; Path=/sub"},
		{"a=1; path=/; secure", "/s/x/", "a=1; Path=/s/x/; secure"},
		{"a=domain; Max-Age=5", "", "a=domain; Max-Age=5"},
	} {
		if got := scopeCookie(tc.in, tc.prefix); got != tc.want {
			t.Errorf("scopeCookie(%q, %q) = %q, want %q", tc.in, tc.prefix, got, tc.want)
		}
	}
}

// TestLogoutClosesStreams: ending a dashboard login closes the desktop
// WebSockets opened under it, and only those.
func TestLogoutClosesStreams(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, msg)
		}
	}))
	t.Cleanup(ws.Close)
	addr := strings.TrimPrefix(ws.URL, "http://")
	e.g.targets = fakeTargets{sidA: {SessionID: sidA, UserID: "alice", Addr: addr, AuthHeader: "Basic eA=="}}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.g.ServeSubdomain(w, r, sidA)
	}))
	t.Cleanup(gw.Close)

	e.logins.valid["login-alice-2"] = true
	dial := func(login string) *websocket.Conn {
		desk := e.connect(t, sidA, "alice", login)
		h := http.Header{}
		h.Set("Cookie", desk.Name+"="+desk.Value)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(gw.URL, "http")+"/websockets",
			&websocket.DialOptions{HTTPHeader: h, Host: sidA + ".webtop.test"})
		if err != nil {
			t.Fatalf("dial through gateway: %v", err)
		}
		t.Cleanup(func() { c.CloseNow() })
		return c
	}
	alive := func(c *websocket.Conn) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := c.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
			return false
		}
		_, msg, err := c.Read(ctx)
		return err == nil && string(msg) == "ping"
	}
	// The proxy closes a cancelled stream asynchronously: a message sent
	// right after the cancel may still make the round trip.
	closes := func(c *websocket.Conn) bool {
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			if !alive(c) {
				return true
			}
			time.Sleep(20 * time.Millisecond)
		}
		return false
	}

	first, second := dial("login-alice"), dial("login-alice-2")
	if !alive(first) || !alive(second) || e.g.tracker.Count(sidA) != 2 {
		t.Fatalf("streams not established (count %d)", e.g.tracker.Count(sidA))
	}
	e.g.ForgetLogin("login-alice")
	if !closes(first) {
		t.Error("stream of the ended login still open")
	}
	if !alive(second) {
		t.Error("stream of another login was closed")
	}
	e.g.ForgetUser("alice", "")
	if !closes(second) {
		t.Error("ForgetUser left a stream open")
	}
}

// TestIdleInputAndCut: controller streams report input (not other
// messages, not viewers); an idle cut closes streams and refuses the old
// desk cookie, while a fresh connect works.
func TestIdleInputAndCut(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	ws := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, msg, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, msg)
		}
	}))
	t.Cleanup(ws.Close)
	addr := strings.TrimPrefix(ws.URL, "http://")
	e.g.targets = fakeTargets{sidA: {SessionID: sidA, UserID: "alice", Addr: addr, AuthHeader: "Basic eA==", Secure: true}}
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.g.ServeSubdomain(w, r, sidA) }))
	t.Cleanup(gw.Close)
	dial := func(desk *http.Cookie) (*websocket.Conn, error) {
		h := http.Header{}
		h.Set("Cookie", desk.Name+"="+desk.Value)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(gw.URL, "http")+"/websockets",
			&websocket.DialOptions{HTTPHeader: h, Host: sidA + ".webtop.test"})
		if err == nil {
			t.Cleanup(func() { c.CloseNow() })
		}
		return c, err
	}
	echo := func(c *websocket.Conn, msg string) bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := c.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			return false
		}
		_, got, err := c.Read(ctx)
		return err == nil && string(got) == msg
	}

	ctl := e.connect(t, sidA, "alice", "login-alice")
	c, err := dial(ctl)
	if err != nil {
		t.Fatal(err)
	}
	opened := e.g.tracker.LastInput(sidA)
	time.Sleep(20 * time.Millisecond)
	if !echo(c, "_stats_video,{}") || !e.g.tracker.LastInput(sidA).Equal(opened) {
		t.Fatal("a non-input message counted as input")
	}
	if !echo(c, "m,10,20,0,0") || !e.g.tracker.LastInput(sidA).After(opened) {
		t.Fatal("pointer input not seen")
	}

	e.logins.mu.Lock()
	e.logins.parts["viewer"] = true
	e.logins.mu.Unlock()
	view := e.connectAs(t, sidA, Access{UserID: "bob", LoginID: "login-bob", ParticipantID: "viewer", Token: "v"})
	v, err := dial(view)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(1100 * time.Millisecond) // past the input throttle
	before := e.g.tracker.LastInput(sidA)
	if !echo(v, "kd,65") || !e.g.tracker.LastInput(sidA).Equal(before) {
		t.Fatal("viewer input counted")
	}

	e.g.IdleCut(sidA)
	e.g.DisconnectSession(sidA)
	if echo(c, "kd,65") || echo(v, "kd,65") {
		t.Fatal("streams survived the idle disconnect")
	}
	if _, err := dial(ctl); err == nil {
		t.Fatal("old desk cookie reconnected after the idle cut")
	}
	fresh := e.connect(t, sidA, "alice", "login-alice")
	if c2, err := dial(fresh); err != nil || !echo(c2, "m,1,1,0,0") {
		t.Fatalf("fresh connect after the cut: %v", err)
	}
}
