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
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Proxy limits.
const (
	readHeaderTimeout = 30 * time.Second
	idleTimeout       = 2 * time.Minute  // keep-alive between requests
	tunnelIdle        = 10 * time.Minute // CONNECT tunnels without traffic either way
	helloTimeout      = 15 * time.Second // first bytes of a tunnel / TLS handshake
	dialTimeout       = 15 * time.Second
	maxHeaderBytes    = 64 << 10
)

var discardLog = log.New(io.Discard, "", 0)

type ctxKey struct{}

func (s *Service) startProxy() error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	s.proxyLn = ln
	s.proxySrv = &http.Server{
		Handler:           http.HandlerFunc(s.serveProxy),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          discardLog,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if tc, ok := c.(*trackedConn); ok {
				return context.WithValue(ctx, ctxKey{}, tc.sess)
			}
			return ctx
		},
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		if err := s.proxySrv.Serve(&guardListener{Listener: ln, svc: s}); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.log.Error("egress proxy stopped", "err", err)
		}
	}()
	s.relayLn = newChanListener(ln.Addr())
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		_ = s.proxySrv.Serve(s.relayLn)
	}()
	return nil
}

// RelayProxy serves a proxy connection a webtopUI agent relayed from a
// session on another Docker host; conn.RemoteAddr is the session's address.
func (s *Service) RelayProxy(conn net.Conn, hostID string) {
	if s.relayLn == nil {
		_ = conn.Close()
		return
	}
	ap, _ := netip.ParseAddrPort(conn.RemoteAddr().String())
	sess := s.sessionAt(hostID, ap.Addr())
	if sess == nil {
		reject(conn, http.StatusForbidden, "this address may not use the webtopUI egress proxy")
		return
	}
	tc := &trackedConn{Conn: conn, sess: sess}
	if !sess.track(tc) {
		reject(conn, http.StatusServiceUnavailable, "too many connections")
		return
	}
	if !s.relayLn.deliver(tc) {
		_ = tc.Close()
	}
}

// chanListener hands relayed connections to an http.Server.
type chanListener struct {
	addr net.Addr
	ch   chan net.Conn
	done chan struct{}
	once sync.Once
}

func newChanListener(addr net.Addr) *chanListener {
	return &chanListener{addr: addr, ch: make(chan net.Conn), done: make(chan struct{})}
}

func (l *chanListener) deliver(c net.Conn) bool {
	select {
	case l.ch <- c:
		return true
	case <-l.done:
		return false
	}
}

func (l *chanListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *chanListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *chanListener) Addr() net.Addr { return l.addr }

// guardListener only hands registered sessions' connections to the HTTP
// server, at most maxConnsPerSession at a time per session. Others get a
// 403 (or 503) and are closed.
type guardListener struct {
	net.Listener
	svc *Service
}

func (l *guardListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ap, _ := netip.ParseAddrPort(c.RemoteAddr().String())
		sess := l.svc.sessionByAddr(ap.Addr())
		if sess == nil {
			go reject(c, http.StatusForbidden, "this address may not use the webtopUI egress proxy")
			continue
		}
		tc := &trackedConn{Conn: c, sess: sess}
		if !sess.track(tc) {
			go reject(c, http.StatusServiceUnavailable, "too many connections")
			continue
		}
		return tc, nil
	}
}

// reject answers the first request of c with code and closes it.
func reject(c net.Conn, code int, msg string) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := http.ReadRequest(bufio.NewReader(io.LimitReader(c, maxHeaderBytes))); err != nil {
		return
	}
	fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, http.StatusText(code), len(msg)+1, msg+"\n")
}

// trackedConn counts against its session's connection limit until closed.
type trackedConn struct {
	net.Conn
	sess *session
	once sync.Once
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { c.sess.untrack(c) })
	return c.Conn.Close()
}

func sessionFrom(ctx context.Context) *session {
	s, _ := ctx.Value(ctxKey{}).(*session)
	return s
}

func (s *Service) serveProxy(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if sess == nil || sess.isClosed() {
		w.Header().Set("Connection", "close")
		http.Error(w, "this address may not use the webtopUI egress proxy", http.StatusForbidden)
		return
	}
	switch {
	case r.Method == http.MethodConnect:
		s.serveConnect(w, r, sess)
	case r.URL.Host != "" && (r.URL.Scheme == "http" || r.URL.Scheme == "https"):
		s.serveHTTP(w, r, sess)
	default:
		http.Error(w, "this is the webtopUI egress proxy: send absolute-form requests or CONNECT", http.StatusBadRequest)
	}
}

// splitTarget returns the normalized host and the port of an authority.
func splitTarget(authority, defPort string) (string, string, error) {
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		host, port = authority, defPort
	}
	if port == "" {
		port = defPort
	}
	if n, err := netip.ParseAddrPort("0.0.0.0:" + port); err != nil || n.Port() == 0 {
		return "", "", errors.New("bad port")
	}
	h, err := NormalizeHost(host)
	if err != nil {
		return "", "", err
	}
	return h, port, nil
}

// requestURL is what events record of a request: no query string.
func requestURL(scheme, authority, path string) string {
	if path == "" {
		path = "/"
	}
	return scheme + "://" + authority + path
}

// serveHTTP forwards an absolute-form request (plain HTTP).
func (s *Service) serveHTTP(w http.ResponseWriter, r *http.Request, sess *session) {
	def := "80"
	if r.URL.Scheme == "https" {
		def = "443"
	}
	host, _, err := splitTarget(r.URL.Host, def)
	if err != nil {
		http.Error(w, "bad request target", http.StatusBadRequest)
		return
	}
	p := s.policyOf(r.Context(), sess)
	url := requestURL(r.URL.Scheme, r.URL.Host, r.URL.Path)
	if p != nil {
		d := s.decide(r.Context(), p, host, r.URL.EscapedPath(), true)
		if !d.Allowed() {
			s.blocked(sess, d, url)
			blockPage(w, p, d)
			return
		}
		s.allowed(sess, p, d, url)
	}
	r.Host = ""
	s.reverseProxy(sess).ServeHTTP(w, r)
}

// reverseProxy forwards requests through the session's transport. It
// removes hop-by-hop headers and adds no X-Forwarded-For or Via.
func (s *Service) reverseProxy(sess *session) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.Host = ""
			pr.Out.Header.Del("Proxy-Authorization")
		},
		Transport:     sess.tr,
		FlushInterval: -1,
		ErrorLog:      discardLog,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s.upstreamError(w, r, sess, err)
		},
	}
}

func (s *Service) newTransport(sess *session) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			return s.dialUpstream(ctx, sess, s.policyOf(ctx, sess), addr)
		},
		TLSClientConfig:        &tls.Config{RootCAs: s.upstreamRoots, MinVersion: tls.VersionTLS12},
		TLSNextProto:           map[string]func(string, *tls.Conn) http.RoundTripper{}, // HTTP/1.1 only
		DisableCompression:     true,
		MaxIdleConnsPerHost:    8,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    dialTimeout,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 1 << 20,
	}
}

// gatewayError wraps a failure of the session's egress gateway.
type gatewayError struct{ err error }

func (e *gatewayError) Error() string { return "egress gateway: " + e.err.Error() }
func (e *gatewayError) Unwrap() error { return e.err }

// dialUpstream connects to addr (host:port) for a session. With safe search
// the safe host is dialed instead. Direct sessions resolve the name here,
// refuse it when any address is forbidden, and dial a checked address (no
// second resolution, so no DNS rebinding). Gateway sessions hand the name
// to the gateway (which resolves it on the far side); IP literals are still
// checked.
func (s *Service) dialUpstream(ctx context.Context, sess *session, p *Policy, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	target := strings.ToLower(host)
	var extra []netip.Prefix
	if p != nil {
		extra = p.Networks
		if p.SafeSearch {
			if ss := SafeSearchHost(target); ss != "" {
				target = ss
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	ip, ipErr := netip.ParseAddr(strings.Trim(target, "[]"))
	if sess.GatewayID != "" {
		if ipErr == nil {
			if err := s.guard.check(ip, extra); err != nil {
				return nil, err
			}
		}
		if s.gws == nil {
			return nil, &gatewayError{errors.New("not available")}
		}
		d, err := s.gws.Dialer(sess.GatewayID)
		if err != nil {
			return nil, &gatewayError{err}
		}
		c, err := d.DialContext(ctx, "tcp", net.JoinHostPort(target, port))
		if err != nil {
			return nil, &gatewayError{err}
		}
		return c, nil
	}
	var ips []netip.Addr
	if ipErr == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = s.resolver.LookupNetIP(ctx, "ip", target)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("no address for %s", target)
		}
	}
	for _, a := range ips {
		if err := s.guard.check(a, extra); err != nil {
			return nil, err
		}
	}
	// IPv4 first: session hosts rarely have IPv6 routes.
	sort.SliceStable(ips, func(i, j int) bool { return ips[i].Unmap().Is4() && !ips[j].Unmap().Is4() })
	pn, _ := netip.ParseAddrPort("0.0.0.0:" + port)
	var d net.Dialer
	d.KeepAlive = 30 * time.Second
	var last error
	for _, a := range ips {
		c, err := d.DialContext(ctx, "tcp", netip.AddrPortFrom(a.Unmap(), pn.Port()).String())
		if err == nil {
			return c, nil
		}
		last = err
	}
	return nil, last
}

func (s *Service) upstreamError(w http.ResponseWriter, r *http.Request, sess *session, err error) {
	var fe *ForbiddenError
	var ge *gatewayError
	var ve *tls.CertificateVerificationError
	var ue x509.UnknownAuthorityError
	var he x509.HostnameError
	var ce x509.CertificateInvalidError
	switch {
	case errors.As(err, &fe):
		errorPage(w, http.StatusForbidden, "This address is not reachable", r.URL.Host,
			"Sessions may not connect to "+fe.Addr.String()+" ("+fe.Why+").")
	case errors.As(err, &ve), errors.As(err, &ue), errors.As(err, &he), errors.As(err, &ce):
		errorPage(w, http.StatusBadGateway, "The site's certificate is not valid", r.URL.Host,
			"The connection was stopped because the certificate of "+r.URL.Hostname()+" could not be verified: "+err.Error())
	case errors.As(err, &ge):
		errorPage(w, http.StatusBadGateway, "The egress gateway is not available", r.URL.Host, ge.Error())
	case errors.Is(err, context.Canceled):
		// The client went away.
	case errors.Is(err, context.DeadlineExceeded):
		errorPage(w, http.StatusGatewayTimeout, "The site did not answer in time", r.URL.Host, err.Error())
	default:
		errorPage(w, http.StatusBadGateway, "The site could not be reached", r.URL.Host, err.Error())
	}
	s.log.Debug("egress: upstream error", "session", sess.SessionID, "host", r.URL.Host, "err", err)
}

// ---- CONNECT ----

func (s *Service) serveConnect(w http.ResponseWriter, r *http.Request, sess *session) {
	host, port, err := splitTarget(r.Host, "443")
	if err != nil {
		http.Error(w, "bad CONNECT target", http.StatusBadRequest)
		return
	}
	p := s.policyOf(r.Context(), sess)
	if p != nil && p.InspectTLS && !p.Bypass(host) {
		ca, err := s.authority()
		if err != nil {
			s.log.Error("egress: inspection CA unavailable", "err", err)
			http.Error(w, "HTTPS inspection is unavailable", http.StatusServiceUnavailable)
			return
		}
		s.inspect(w, sess, ca, host, port)
		return
	}
	if p != nil {
		d := s.decide(r.Context(), p, host, "", false)
		if !d.Allowed() {
			s.blocked(sess, d, "")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprintf(w, "%s is blocked by the web filter (%s)\n", host, reasonText(d))
			return
		}
		s.allowed(sess, p, d, "")
	}
	up, err := s.dialUpstream(r.Context(), sess, p, net.JoinHostPort(host, port))
	if err != nil {
		code := http.StatusBadGateway
		var fe *ForbiddenError
		if errors.As(err, &fe) {
			code = http.StatusForbidden
		} else if errors.Is(err, context.DeadlineExceeded) {
			code = http.StatusGatewayTimeout
		}
		http.Error(w, err.Error(), code)
		return
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		_ = up.Close()
		return
	}
	defer conn.Close()
	defer up.Close()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	// The first bytes must be a TLS ClientHello (whose server name is
	// filtered too when it differs from the CONNECT host) or an HTTP
	// request; other protocols do not leave.
	_ = conn.SetReadDeadline(time.Now().Add(helloTimeout))
	first, err := brw.Reader.Peek(1)
	if err != nil {
		return
	}
	var src io.Reader = brw.Reader
	switch {
	case first[0] == 0x16:
		sni, consumed := readClientHello(brw.Reader)
		if sni != "" && p != nil {
			if h, err := NormalizeHost(sni); err == nil && h != host {
				if d := s.decide(r.Context(), p, h, "", false); !d.Allowed() {
					s.blocked(sess, d, "")
					return
				}
			}
		}
		src = io.MultiReader(bytes.NewReader(consumed), brw.Reader)
	case looksLikeHTTP(brw.Reader):
	default:
		s.log.Debug("egress: refused a tunnel that is neither TLS nor HTTP", "session", sess.SessionID, "host", host)
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	pipe(conn, src, up, tunnelIdle)
}

func looksLikeHTTP(r *bufio.Reader) bool {
	b, _ := r.Peek(8)
	for _, m := range []string{"GET ", "POST ", "HEAD ", "PUT ", "DELETE ", "OPTIONS ", "PATCH "} {
		if bytes.HasPrefix(b, []byte(m)) {
			return true
		}
	}
	return false
}

var errHelloSeen = errors.New("client hello seen")

// readClientHello reads a TLS ClientHello from r and returns its server name
// and the bytes it consumed (to be replayed upstream).
func readClientHello(r io.Reader) (string, []byte) {
	var buf bytes.Buffer
	var sni string
	conn := &helloConn{r: io.TeeReader(io.LimitReader(r, 64<<10), &buf)}
	_ = tls.Server(conn, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		sni = h.ServerName
		return nil, errHelloSeen
	}}).Handshake()
	return sni, buf.Bytes()
}

// helloConn is a read-only net.Conn for readClientHello.
type helloConn struct{ r io.Reader }

func (c *helloConn) Read(b []byte) (int, error)         { return c.r.Read(b) }
func (c *helloConn) Write(b []byte) (int, error)        { return len(b), nil }
func (c *helloConn) Close() error                       { return nil }
func (c *helloConn) LocalAddr() net.Addr                { return &net.TCPAddr{} }
func (c *helloConn) RemoteAddr() net.Addr               { return &net.TCPAddr{} }
func (c *helloConn) SetDeadline(t time.Time) error      { return nil }
func (c *helloConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *helloConn) SetWriteDeadline(t time.Time) error { return nil }

// pipe copies between client (reading from src, which starts with bytes
// already read from client) and up until either side closes or nothing
// moves in either direction for idle.
func pipe(client net.Conn, src io.Reader, up net.Conn, idle time.Duration) {
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	cp := func(dst net.Conn, src io.Reader, deadline func(time.Time) error) {
		buf := make([]byte, 32<<10)
		for {
			_ = deadline(time.Now().Add(idle))
			n, err := src.Read(buf)
			if n > 0 {
				last.Store(time.Now().UnixNano())
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < idle {
					continue // the other direction is busy
				}
				return
			}
		}
	}
	done := make(chan struct{}, 2)
	go func() {
		cp(up, src, client.SetReadDeadline)
		closeWrite(up)
		done <- struct{}{}
	}()
	go func() {
		cp(client, up, up.SetReadDeadline)
		closeWrite(client)
		done <- struct{}{}
	}()
	<-done
	// Give the other direction a moment to drain after a half-close.
	select {
	case <-done:
	case <-time.After(30 * time.Second):
	}
}

func closeWrite(c net.Conn) {
	type cw interface{ CloseWrite() error }
	if tc, ok := c.(*trackedConn); ok {
		c = tc.Conn
	}
	if x, ok := c.(cw); ok {
		_ = x.CloseWrite()
		return
	}
	_ = c.Close()
}

// ---- TLS inspection ----

// inspect accepts the CONNECT, terminates TLS with a certificate for host
// signed by the inspection CA, and serves the decrypted requests: each one
// is filtered with its path, then forwarded over a new, verified TLS
// connection (or answered with the block page).
func (s *Service) inspect(w http.ResponseWriter, sess *session, ca *authority, host, port string) {
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		_ = conn.Close()
		return
	}
	cert, err := ca.leaf(host)
	if err != nil {
		s.log.Error("egress: leaf certificate", "host", host, "err", err)
		_ = conn.Close()
		return
	}
	tconn := tls.Server(&bufConn{Conn: conn, r: brw.Reader}, &tls.Config{
		Certificates: []tls.Certificate{*cert},
		NextProtos:   []string{"http/1.1"},
		MinVersion:   tls.VersionTLS12,
	})
	_ = conn.SetDeadline(time.Now().Add(helloTimeout))
	if err := tconn.Handshake(); err != nil {
		s.log.Debug("egress: TLS handshake with client failed", "session", sess.SessionID, "host", host, "err", err)
		_ = conn.Close()
		return
	}
	_ = conn.SetDeadline(time.Time{})
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "443" {
		authority = net.JoinHostPort(host, port)
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sess.isClosed() {
				w.Header().Set("Connection", "close")
				http.Error(w, "session unregistered", http.StatusForbidden)
				return
			}
			r.URL.Scheme, r.URL.Host, r.Host = "https", authority, ""
			p := s.policyOf(r.Context(), sess)
			url := requestURL("https", authority, r.URL.Path)
			if p != nil {
				d := s.decide(r.Context(), p, host, r.URL.EscapedPath(), true)
				if !d.Allowed() {
					s.blocked(sess, d, url)
					blockPage(w, p, d)
					return
				}
				s.allowed(sess, p, d, url)
			}
			s.reverseProxy(sess).ServeHTTP(w, r)
		}),
		ReadHeaderTimeout: readHeaderTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          discardLog,
	}
	_ = srv.Serve(newOneConnListener(tconn))
}

// bufConn reads through r (which holds bytes the HTTP server buffered).
type bufConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufConn) Read(b []byte) (int, error) { return c.r.Read(b) }

// oneConnListener serves a single connection and ends when it is closed.
type oneConnListener struct {
	c    net.Conn
	done chan struct{}
	once sync.Once
	mu   sync.Mutex
	used bool
}

func newOneConnListener(c net.Conn) *oneConnListener {
	l := &oneConnListener{done: make(chan struct{})}
	l.c = &notifyConn{Conn: c, l: l}
	return l
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if !l.used {
		l.used = true
		l.mu.Unlock()
		return l.c, nil
	}
	l.mu.Unlock()
	<-l.done
	return nil, net.ErrClosed
}

func (l *oneConnListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return l.c.LocalAddr() }

type notifyConn struct {
	net.Conn
	l *oneConnListener
}

func (c *notifyConn) Close() error {
	err := c.Conn.Close()
	_ = c.l.Close()
	return err
}
