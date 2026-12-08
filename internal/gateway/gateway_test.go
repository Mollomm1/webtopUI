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
}

func (f *fakeLogins) AuthSessionValid(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.valid[id], nil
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
	logins := &fakeLogins{valid: map[string]bool{"login-alice": true, "login-bob": true}}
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

// connect redeems a fresh ticket for (sid, user, login) and returns the desk cookie.
func (e *env) connect(t *testing.T, sid, user, login string) *http.Cookie {
	t.Helper()
	u, err := url.Parse(e.g.IssueTicket(sid, user, login))
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != sid+".webtop.test" || u.Path != ConnectPath {
		t.Fatalf("ticket URL %s", u)
	}
	w := e.do(sid, u.RequestURI())
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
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
	u, _ := url.Parse(e.g.IssueTicket(sidA, "alice", "login-alice"))

	// Presented on another session's origin: refused, and burned.
	if w := e.do(sidB, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("ticket on wrong origin: %d", w.Code)
	}
	if w := e.do(sidA, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("burned ticket accepted: %d", w.Code)
	}

	u, _ = url.Parse(e.g.IssueTicket(sidA, "alice", "login-alice"))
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
	if got := e.g.IssueTicket(sidA, "alice", "login-alice"); got != "/s/"+sidA+"/" {
		t.Fatalf("path-mode connect URL = %q", got)
	}
	r := httptest.NewRequest(http.MethodGet, "http://webtop.test/s/"+sidA+"/", nil)
	w := httptest.NewRecorder()
	e.g.ServePath(w, r, sidA, "alice", "login-alice")
	if w.Code != http.StatusOK {
		t.Fatalf("path proxy: %d", w.Code)
	}
	if got := w.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != "app=1; Path=/s/"+sidA+"/" {
		t.Errorf("Set-Cookie = %q", got)
	}
	w = httptest.NewRecorder()
	e.g.ServePath(w, httptest.NewRequest(http.MethodGet, "http://webtop.test/s/"+sidA+"/", nil), sidA, "bob", "login-bob")
	if w.Code != http.StatusNotFound {
		t.Errorf("non-owner in path mode: %d", w.Code)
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

	first, second := dial("login-alice"), dial("login-alice-2")
	if !alive(first) || !alive(second) || e.g.tracker.Count(sidA) != 2 {
		t.Fatalf("streams not established (count %d)", e.g.tracker.Count(sidA))
	}
	e.g.ForgetLogin("login-alice")
	if alive(first) {
		t.Error("stream of the ended login still open")
	}
	if !alive(second) {
		t.Error("stream of another login was closed")
	}
	e.g.ForgetUser("alice", "")
	if alive(second) {
		t.Error("ForgetUser left a stream open")
	}
}
