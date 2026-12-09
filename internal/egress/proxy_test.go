package egress

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"webtopui/internal/egress/gateways"
	"webtopui/internal/store"
)

// ---- fakes ----

type fakeDB struct {
	mu      sync.Mutex
	filters map[string]*store.WebFilter
	cats    map[string][]string
	rows    []store.CategoryRow
	only    []string
}

func (f *fakeDB) ListWebFilters(context.Context) ([]*store.WebFilter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*store.WebFilter
	for _, x := range f.filters {
		c := *x
		out = append(out, &c)
	}
	return out, nil
}

func (f *fakeDB) GetWebFilter(_ context.Context, id string) (*store.WebFilter, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.filters[id]
	if !ok {
		return nil, store.ErrNotFound
	}
	c := *x
	return &c, nil
}

func (f *fakeDB) setFilter(w *store.WebFilter) {
	f.mu.Lock()
	f.filters[w.ID] = w
	f.mu.Unlock()
}

func (f *fakeDB) CategoriesOf(_ context.Context, domains []string) (map[string][]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]string{}
	for _, d := range domains {
		if c, ok := f.cats[d]; ok {
			out[d] = c
		}
	}
	return out, nil
}

func (f *fakeDB) ReplaceListCategories(_ context.Context, only []string, _ map[string]store.CategoryInfo,
	next func() (store.CategoryRow, bool, error)) (*store.ImportResult, error) {
	seen := map[string]bool{}
	var rows []store.CategoryRow
	for {
		r, ok, err := next()
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		rows = append(rows, r)
		seen[r.Category] = true
	}
	f.mu.Lock()
	f.rows, f.only = rows, only
	f.mu.Unlock()
	return &store.ImportResult{Categories: len(seen), Domains: int64(len(rows))}, nil
}

type fakeResolver map[string][]netip.Addr

func (r fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := r[host]; ok {
		return a, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

type fakeGW struct {
	mu        sync.Mutex
	dialed    []string
	ensureErr error
	dns       string
	to        string // where connections really go
}

func (g *fakeGW) Start(context.Context)    {}
func (g *fakeGW) Shutdown(context.Context) {}
func (g *fakeGW) Ensure(context.Context, string) error {
	return g.ensureErr
}
func (g *fakeGW) DNSServer(string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dns
}
func (g *fakeGW) Dialer(id string) (gateways.Dialer, error) {
	if id != "gw1" {
		return nil, errors.New("no such gateway")
	}
	return g, nil
}
func (g *fakeGW) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	g.mu.Lock()
	g.dialed = append(g.dialed, addr)
	g.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, g.to)
}
func (g *fakeGW) last() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.dialed) == 0 {
		return ""
	}
	return g.dialed[len(g.dialed)-1]
}

type event struct {
	session, typ string
	data         map[string]any
}

type sink struct {
	mu sync.Mutex
	ev []event
}

func (s *sink) add(id, typ string, data map[string]any) {
	s.mu.Lock()
	s.ev = append(s.ev, event{id, typ, data})
	s.mu.Unlock()
}

func (s *sink) wait(t *testing.T, typ, host string) event {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, e := range s.ev {
			if e.typ == typ && e.data["host"] == host {
				s.mu.Unlock()
				return e
			}
		}
		s.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s event for %s", typ, host)
	return event{}
}

func (s *sink) count(typ, host string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.ev {
		if e.typ == typ && e.data["host"] == host {
			n++
		}
	}
	return n
}

// ---- harness ----

type harness struct {
	t        *testing.T
	svc      *Service
	db       *fakeDB
	gw       *fakeGW
	ev       *sink
	upCA     *authority
	upPool   *x509.CertPool
	httpSrv  *httptest.Server
	tlsSrv   *httptest.Server
	httpPort string
	tlsPort  string
	seen     chan *http.Request
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, db: &fakeDB{filters: map[string]*store.WebFilter{}, cats: map[string][]string{}},
		ev: &sink{}, seen: make(chan *http.Request, 100)}
	var err error
	if h.upCA, err = loadAuthority(""); err != nil {
		t.Fatal(err)
	}
	h.upPool = x509.NewCertPool()
	h.upPool.AddCert(h.upCA.cert)

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, b, err := c.Read(r.Context())
			if err != nil {
				return
			}
			_ = c.Write(r.Context(), typ, append([]byte("echo:"), b...))
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		select {
		case h.seen <- r.Clone(context.Background()):
		default:
		}
		fmt.Fprintf(w, "upstream %s %s", r.Host, r.URL.Path)
	})
	h.httpSrv = httptest.NewServer(mux)
	t.Cleanup(h.httpSrv.Close)
	h.tlsSrv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/ws") {
			r.URL.Path = "/ws"
		}
		mux.ServeHTTP(w, r)
	}))
	h.tlsSrv.TLS = &tls.Config{GetCertificate: func(hi *tls.ClientHelloInfo) (*tls.Certificate, error) {
		name := hi.ServerName
		if name == "" {
			name = "127.0.0.1"
		}
		return h.upCA.leaf(name)
	}}
	h.tlsSrv.StartTLS()
	t.Cleanup(h.tlsSrv.Close)
	_, h.httpPort, _ = net.SplitHostPort(h.httpSrv.Listener.Addr().String())
	_, h.tlsPort, _ = net.SplitHostPort(h.tlsSrv.Listener.Addr().String())

	lo := []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	h.gw = &fakeGW{to: h.httpSrv.Listener.Addr().String()}
	s := New(Config{Listen: "127.0.0.1:0"}, nil, nil, nil, nil)
	s.db = h.db
	s.gws = h.gw
	s.resolver = fakeResolver{
		"allowed.test": lo, "blocked.test": lo, "cat.test": lo, "other.test": lo, "bypass.test": lo,
		"forcesafesearch.google.com": lo,
		"private.test":               {netip.MustParseAddr("10.0.0.5")},
		"mixed.test":                 {netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("192.168.1.1")},
	}
	s.guard.loopback = true
	s.upstreamRoots = h.upPool
	s.SetEventSink(h.ev.add)
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.Shutdown(ctx)
	})
	h.svc = s
	return h
}

func (h *harness) filter(f store.WebFilter) {
	if f.ID == "" {
		f.ID = "f1"
	}
	if f.DefaultAction == "" {
		f.DefaultAction = "allow"
	}
	f.Name = "test"
	h.db.setFilter(&f)
	h.svc.Invalidate()
	// Wait for the reload so that the cached copy is current.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		h.svc.polMu.RLock()
		p := h.svc.policies[f.ID]
		h.svc.polMu.RUnlock()
		if p != nil && p.src.DefaultAction == f.DefaultAction && len(p.src.AllowDomains) == len(f.AllowDomains) &&
			len(p.src.DenyDomains) == len(f.DenyDomains) && p.InspectTLS == f.InspectTLS && p.SafeSearch == f.SafeSearch &&
			len(p.src.TLSBypassDomains) == len(f.TLSBypassDomains) && len(p.Categories) == len(f.Categories) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("policy not reloaded")
}

func (h *harness) register(filterID, gatewayID string) {
	h.svc.Register(Registration{SessionID: "s1", Username: "alice", Addr: netip.MustParseAddr("127.0.0.1"),
		FilterID: filterID, GatewayID: gatewayID})
}

// client goes through the proxy from source address src ("" = 127.0.0.1),
// trusting roots.
func (h *harness) client(src string, roots ...*x509.CertPool) *http.Client {
	pu, _ := url.Parse("http://" + h.svc.ProxyAddr())
	pool := x509.NewCertPool()
	for _, r := range roots {
		if r != nil {
			pool = r
		}
	}
	d := &net.Dialer{Timeout: 5 * time.Second}
	if src != "" {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(src)}
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyURL(pu), DialContext: d.DialContext,
		TLSClientConfig: &tls.Config{RootCAs: pool}, DisableKeepAlives: true,
	}}
}

func (h *harness) inspectionPool() *x509.CertPool {
	pemBytes, err := h.svc.CACertificate()
	if err != nil {
		h.t.Fatal(err)
	}
	p := x509.NewCertPool()
	p.AppendCertsFromPEM(pemBytes)
	return p
}

func get(t *testing.T, c *http.Client, u string, hdr ...string) (int, string, *http.Response) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, u, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		return 0, err.Error(), nil
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp
}

// ---- tests ----

func TestProxyPlainHTTP(t *testing.T) {
	h := newHarness(t)
	h.filter(store.WebFilter{DenyDomains: []string{"blocked.test", "allowed.test/private"},
		Categories: []string{"gambling"}, BlockMessage: "Ask IT <help@example.com>", LogAllowed: true})
	h.db.cats["cat.test"] = []string{"gambling"}
	h.register("f1", "")
	c := h.client("")

	code, body, _ := get(t, c, "http://allowed.test:"+h.httpPort+"/hello", "X-Test", "1",
		"Proxy-Authorization", "Basic eA==", "Connection", "X-Hop", "X-Hop", "secret")
	if code != 200 || body != "upstream allowed.test:"+h.httpPort+" /hello" {
		t.Fatalf("allowed: %d %q", code, body)
	}
	r := <-h.seen
	if r.Header.Get("X-Test") != "1" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("X-Hop") != "" ||
		r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Via") != "" {
		t.Errorf("upstream headers: %v", r.Header)
	}
	h.ev.wait(t, "web.allowed", "allowed.test")

	code, body, resp := get(t, c, "http://www.blocked.test:"+h.httpPort+"/")
	if code != 403 || !strings.Contains(body, "This site is blocked") || !strings.Contains(body, "Ask IT &lt;help@example.com&gt;") ||
		resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("blocked: %d %q", code, body)
	}
	e := h.ev.wait(t, "web.blocked", "www.blocked.test")
	if e.data["reason"] != ReasonDenyList || e.data["rule"] != "blocked.test" || e.data["url"] != "http://www.blocked.test:"+h.httpPort+"/" {
		t.Errorf("event: %+v", e)
	}
	// Rate limited: a second block within a minute records nothing.
	get(t, c, "http://www.blocked.test:"+h.httpPort+"/again")
	time.Sleep(50 * time.Millisecond)
	if n := h.ev.count("web.blocked", "www.blocked.test"); n != 1 {
		t.Errorf("%d blocked events, want 1", n)
	}

	if code, body, _ := get(t, c, "http://allowed.test:"+h.httpPort+"/private/x"); code != 403 {
		t.Errorf("path rule: %d %q", code, body)
	}
	if code, body, _ := get(t, c, "http://cat.test:"+h.httpPort+"/"); code != 403 || !strings.Contains(body, "gambling") {
		t.Errorf("category: %d %q", code, body)
	}
	if code, body, _ := get(t, c, "http://private.test:"+h.httpPort+"/"); code != 403 || !strings.Contains(body, "private network") {
		t.Errorf("private address: %d %q", code, body)
	}
	if code, body, _ := get(t, c, "http://mixed.test:"+h.httpPort+"/"); code != 403 {
		t.Errorf("a name with any private address must be refused: %d %q", code, body)
	}
	if code, _, _ := get(t, c, "http://nxdomain.test:"+h.httpPort+"/"); code != 502 {
		t.Errorf("unresolvable: %d", code)
	}

	// The filter's allowed networks open a private range.
	h.filter(store.WebFilter{AllowedNetworks: []string{"10.0.0.0/24"}})
	quick := h.client("")
	quick.Timeout = 500 * time.Millisecond
	if code, body, _ := get(t, quick, "http://private.test:"+h.httpPort+"/"); code == 403 || strings.Contains(body, "private network") {
		t.Errorf("allowed network (the dial is attempted and times out): %d %q", code, body)
	}

	// Origin-form requests are not proxied.
	resp2, err := http.Get("http://" + h.svc.ProxyAddr() + "/")
	if err != nil || resp2.StatusCode != 400 {
		t.Errorf("origin-form: %v %v", resp2, err)
	}
	if resp2 != nil {
		resp2.Body.Close()
	}
}

func TestProxyUnknownSource(t *testing.T) {
	h := newHarness(t)
	h.register("", "")
	code, body, _ := get(t, h.client("127.0.0.2"), "http://allowed.test:"+h.httpPort+"/")
	if code != 403 || !strings.Contains(body, "may not use") {
		t.Fatalf("unknown source: %d %q", code, body)
	}
	// Registered without filtering: allowed, still with address checks.
	code, _, _ = get(t, h.client(""), "http://allowed.test:"+h.httpPort+"/")
	if code != 200 {
		t.Fatalf("unfiltered session: %d", code)
	}
	if code, _, _ := get(t, h.client(""), "http://private.test:"+h.httpPort+"/"); code != 403 {
		t.Errorf("unfiltered session reaching a private address: %d", code)
	}
	h.svc.Unregister("s1")
	if code, _, _ := get(t, h.client(""), "http://allowed.test:"+h.httpPort+"/"); code != 403 {
		t.Errorf("after Unregister: %d", code)
	}
}

func TestProxyConnect(t *testing.T) {
	h := newHarness(t)
	h.filter(store.WebFilter{DenyDomains: []string{"blocked.test"}})
	h.register("f1", "")
	c := h.client("", h.upPool)

	code, body, resp := get(t, c, "https://allowed.test:"+h.tlsPort+"/x")
	if code != 200 || body != "upstream allowed.test:"+h.tlsPort+" /x" {
		t.Fatalf("tunnel: %d %q", code, body)
	}
	if !bytes.Equal(resp.TLS.PeerCertificates[0].AuthorityKeyId, h.upCA.cert.SubjectKeyId) {
		t.Error("an uninspected tunnel must show the origin's certificate")
	}
	if code, body, _ := get(t, c, "https://blocked.test:"+h.tlsPort+"/"); code != 0 || !strings.Contains(body, "Forbidden") {
		t.Fatalf("blocked CONNECT: %d %q", code, body)
	}
	h.ev.wait(t, "web.blocked", "blocked.test")

	// A ClientHello naming a blocked host inside an allowed tunnel.
	conn := h.connect(t, "allowed.test:"+h.tlsPort)
	tc := tls.Client(conn, &tls.Config{ServerName: "blocked.test", RootCAs: h.upPool})
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err == nil {
		t.Fatal("SNI of a blocked host must end the tunnel")
	}
	conn.Close()

	// Neither TLS nor HTTP: refused.
	conn = h.connect(t, "allowed.test:"+h.httpPort)
	fmt.Fprintf(conn, "SSH-2.0-OpenSSH_9.0\r\n")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := conn.Read(make([]byte, 10)); err == nil {
		t.Fatalf("non-web tunnel got %d bytes", n)
	}
	conn.Close()

	// Plain HTTP inside a tunnel (ws:// through proxies) passes.
	conn = h.connect(t, "allowed.test:"+h.httpPort)
	fmt.Fprintf(conn, "GET /t HTTP/1.1\r\nHost: allowed.test\r\nConnection: close\r\n\r\n")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp3, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil || resp3.StatusCode != 200 {
		t.Fatalf("HTTP in tunnel: %v %v", resp3, err)
	}
	conn.Close()

	// Unregister closes open tunnels.
	conn = h.connect(t, "allowed.test:"+h.httpPort)
	h.svc.Unregister("s1")
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Read(make([]byte, 1)); err == nil {
		t.Fatal("tunnel survived Unregister")
	}
}

// connect opens a CONNECT tunnel through the proxy.
func (h *harness) connect(t *testing.T, target string) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", h.svc.ProxyAddr())
	if err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("CONNECT %s: %v %v", target, resp, err)
	}
	if br.Buffered() > 0 {
		t.Fatal("unexpected bytes after 200")
	}
	return conn
}

func TestProxyInspection(t *testing.T) {
	h := newHarness(t)
	h.filter(store.WebFilter{DefaultAction: "deny", InspectTLS: true,
		AllowDomains:     []string{"allowed.test/ok", "bypass.test"},
		TLSBypassDomains: []string{"bypass.test"}, BlockMessage: "Not for work"})
	h.register("f1", "")
	insp := h.inspectionPool()
	c := h.client("", insp)

	code, body, resp := get(t, c, "https://allowed.test:"+h.tlsPort+"/ok/1")
	if code != 200 || body != "upstream allowed.test:"+h.tlsPort+" /ok/1" {
		t.Fatalf("inspected allowed path: %d %q", code, body)
	}
	if got := resp.TLS.PeerCertificates[0].Issuer.CommonName; got != "webtopUI egress inspection CA" {
		t.Errorf("issuer %q", got)
	}
	if resp.TLS.NegotiatedProtocol != "http/1.1" && resp.TLS.NegotiatedProtocol != "" {
		t.Errorf("ALPN %q", resp.TLS.NegotiatedProtocol)
	}
	code, body, _ = get(t, c, "https://allowed.test:"+h.tlsPort+"/nope")
	if code != 403 || !strings.Contains(body, "This site is blocked") || !strings.Contains(body, "Not for work") {
		t.Fatalf("inspected blocked path: %d %q", code, body)
	}
	e := h.ev.wait(t, "web.blocked", "allowed.test")
	if e.data["url"] != "https://allowed.test:"+h.tlsPort+"/nope" {
		t.Errorf("event url %v", e.data["url"])
	}
	// A blocked host gets the block page over HTTPS too.
	code, body, _ = get(t, c, "https://other.test:"+h.tlsPort+"/")
	if code != 403 || !strings.Contains(body, "other.test") {
		t.Fatalf("blocked host with inspection: %d %q", code, body)
	}

	// WebSocket through inspection.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, "wss://allowed.test:"+h.tlsPort+"/ok/ws", &websocket.DialOptions{HTTPClient: h.client("", insp)})
	if err != nil {
		t.Fatalf("websocket: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := ws.Read(ctx); err != nil || string(b) != "echo:hi" {
		t.Fatalf("websocket echo: %q %v", b, err)
	}
	ws.Close(websocket.StatusNormalClosure, "")

	// Bypassed hosts are tunneled with the origin certificate.
	code, body, resp = get(t, h.client("", h.upPool), "https://bypass.test:"+h.tlsPort+"/")
	if code != 200 || !bytes.Equal(resp.TLS.PeerCertificates[0].AuthorityKeyId, h.upCA.cert.SubjectKeyId) {
		t.Fatalf("bypass: %d %q", code, body)
	}

	// Upstream certificates are verified.
	h.svc.upstreamRoots = x509.NewCertPool()
	h.svc.Register(Registration{SessionID: "s2", Addr: netip.MustParseAddr("127.0.0.1"), FilterID: "f1"})
	code, body, _ = get(t, c, "https://allowed.test:"+h.tlsPort+"/ok/2")
	if code != 502 || !strings.Contains(body, "certificate") {
		t.Fatalf("untrusted upstream: %d %q", code, body)
	}
}

func TestProxySafeSearch(t *testing.T) {
	h := newHarness(t)
	h.filter(store.WebFilter{SafeSearch: true})
	h.register("f1", "")
	// www.google.com does not resolve here; forcesafesearch.google.com does.
	code, body, _ := get(t, h.client(""), "http://www.google.com:"+h.httpPort+"/search?q=x")
	if code != 200 || body != "upstream www.google.com:"+h.httpPort+" /search" {
		t.Fatalf("safe search: %d %q", code, body)
	}
}

func TestProxyGateway(t *testing.T) {
	h := newHarness(t)
	h.register("", "gw1")
	code, body, _ := get(t, h.client(""), "http://unresolvable.example:"+h.httpPort+"/via")
	if code != 200 || !strings.Contains(body, "/via") {
		t.Fatalf("through gateway: %d %q", code, body)
	}
	if got := h.gw.last(); got != "unresolvable.example:"+h.httpPort {
		t.Errorf("gateway dialed %q (names must reach the gateway unresolved)", got)
	}
	if code, _, _ := get(t, h.client(""), "http://10.1.2.3:"+h.httpPort+"/"); code != 403 {
		t.Errorf("private IP literal through a gateway: %d", code)
	}
	if got := h.gw.last(); got != "unresolvable.example:"+h.httpPort {
		t.Errorf("the gateway was asked for a forbidden address: %q", got)
	}
	h.svc.Register(Registration{SessionID: "s1", Addr: netip.MustParseAddr("127.0.0.1"), GatewayID: "gone"})
	if code, body, _ := get(t, h.client(""), "http://x.example:"+h.httpPort+"/"); code != 502 || !strings.Contains(body, "gateway") {
		t.Errorf("missing gateway: %d %q", code, body)
	}
}

func TestProxyPolicyChanges(t *testing.T) {
	h := newHarness(t)
	h.filter(store.WebFilter{})
	h.register("f1", "")
	c := h.client("")
	if code, _, _ := get(t, c, "http://allowed.test:"+h.httpPort+"/"); code != 200 {
		t.Fatal(code)
	}
	h.filter(store.WebFilter{DenyDomains: []string{"allowed.test"}})
	if code, _, _ := get(t, c, "http://allowed.test:"+h.httpPort+"/"); code != 403 {
		t.Fatalf("after the change: %d", code)
	}
	// A deleted policy fails closed.
	h.db.mu.Lock()
	delete(h.db.filters, "f1")
	h.db.mu.Unlock()
	h.svc.Invalidate()
	deadline := time.Now().Add(2 * time.Second)
	for {
		code, _, _ := get(t, c, "http://other.test:"+h.httpPort+"/")
		if code == 403 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("deleted policy: %d", code)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestSessionConnLimit(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil)
	s.Register(Registration{SessionID: "a", Addr: netip.MustParseAddr("10.0.0.2")})
	sess := s.sessionByAddr(netip.MustParseAddr("10.0.0.2"))
	var conns []net.Conn
	for i := 0; i < maxConnsPerSession; i++ {
		c1, c2 := net.Pipe()
		defer c2.Close()
		if !sess.track(c1) {
			t.Fatalf("refused connection %d", i)
		}
		conns = append(conns, c1)
	}
	c1, c2 := net.Pipe()
	defer c2.Close()
	if sess.track(c1) {
		t.Fatal("connection beyond the limit accepted")
	}
	sess.untrack(conns[0])
	if !sess.track(c1) {
		t.Fatal("a freed slot must be reusable")
	}
	// Re-registering the same session elsewhere replaces it.
	s.Register(Registration{SessionID: "a", Addr: netip.MustParseAddr("10.0.0.3")})
	if s.sessionByAddr(netip.MustParseAddr("10.0.0.2")) != nil || !sess.isClosed() {
		t.Fatal("old registration kept")
	}
}
