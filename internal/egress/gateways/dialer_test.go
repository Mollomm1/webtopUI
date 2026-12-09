package gateways

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// echoServer answers each connection with "hello <first line>\n".
func echoServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				io.WriteString(c, "hello "+line)
			}()
		}
	}()
	return ln.Addr().String()
}

// fakeConnectProxy is an HTTP CONNECT proxy that sends every tunnel to
// backend (names are never resolved) and records what was asked.
type fakeConnectProxy struct {
	user, pass string
	backend    string
	refuse     map[string]int // target -> status
	greeting   string         // bytes sent right after the 200 response
	okHeaders  string         // extra header lines of the 200 response
	mu         sync.Mutex
	targets    []string
}

func (p *fakeConnectProxy) serve(t *testing.T, ln net.Listener) string {
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.handle(c)
		}
	}()
	return ln.Addr().String()
}

func (p *fakeConnectProxy) handle(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, req.Host)
	p.mu.Unlock()
	if req.Method != http.MethodConnect {
		io.WriteString(c, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
		return
	}
	if p.user != "" {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(p.user+":"+p.pass))
		if req.Header.Get("Proxy-Authorization") != want {
			io.WriteString(c, "HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic\r\n\r\n")
			return
		}
	}
	if code := p.refuse[req.Host]; code != 0 {
		io.WriteString(c, "HTTP/1.1 "+strconv.Itoa(code)+" "+http.StatusText(code)+"\r\nContent-Length: 0\r\n\r\n")
		return
	}
	up, err := net.Dial("tcp", p.backend)
	if err != nil {
		io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer up.Close()
	io.WriteString(c, "HTTP/1.1 200 Connection established\r\n"+p.okHeaders+"\r\n"+p.greeting)
	go io.Copy(up, br)
	io.Copy(c, up)
}

func roundTrip(t *testing.T, c net.Conn, msg string) string {
	t.Helper()
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, msg+"\n"); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(c)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func listen(t *testing.T) net.Listener {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func TestConnectDialer(t *testing.T) {
	p := &fakeConnectProxy{user: "u", pass: "p:w", backend: echoServer(t),
		refuse: map[string]int{"blocked.example:443": 403}}
	addr := p.serve(t, listen(t))
	ctx := context.Background()

	d, err := NewProxyDialer("http://"+addr, "u", "p:w")
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.DialContext(ctx, "tcp", "far-side.invalid:80")
	if err != nil {
		t.Fatal(err)
	}
	if got := roundTrip(t, c, "one"); got != "hello one\n" {
		t.Fatalf("tunnel answered %q", got)
	}
	if p.targets[0] != "far-side.invalid:80" {
		t.Fatalf("proxy was asked for %q; names must reach the proxy unresolved", p.targets[0])
	}

	_, err = d.DialContext(ctx, "tcp", "blocked.example:443")
	var te *TargetError
	if !errors.As(err, &te) || !strings.Contains(te.Reason, "403") {
		t.Fatalf("refused target: got %v, want a TargetError with 403", err)
	}

	bad, _ := NewProxyDialer("http://"+addr, "u", "wrong")
	_, err = bad.DialContext(ctx, "tcp", "far-side.invalid:443")
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("wrong password: got %v, want an AuthError", err)
	}

	if _, err := d.DialContext(ctx, "udp", "far-side.invalid:443"); err == nil {
		t.Fatal("udp must be refused")
	}
}

// Bytes a proxy sends right after its 200 (a server speaking first) must not
// be lost in the response reader's buffer.
func TestConnectDialerBufferedBytes(t *testing.T) {
	p := &fakeConnectProxy{backend: echoServer(t), greeting: "early\n"}
	addr := p.serve(t, listen(t))
	d, _ := NewProxyDialer("http://"+addr, "", "")
	c, err := d.DialContext(context.Background(), "tcp", "x.invalid:25")
	if err != nil {
		t.Fatal(err)
	}
	if got := roundTrip(t, c, "two"); got != "early\nhello two\n" {
		t.Fatalf("got %q", got)
	}
}

// gluetun's proxy (a Go net/http server) answers CONNECT with
// "Transfer-Encoding: chunked"; that must not be taken for a body.
func TestConnectDialerChunkedOK(t *testing.T) {
	p := &fakeConnectProxy{backend: echoServer(t), okHeaders: "Transfer-Encoding: chunked\r\nDate: x\r\n"}
	addr := p.serve(t, listen(t))
	d, _ := NewProxyDialer("http://"+addr, "", "")
	start := time.Now()
	c, err := d.DialContext(context.Background(), "tcp", "x.invalid:443")
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("dial took %s: the CONNECT response body was read", time.Since(start))
	}
	if got := roundTrip(t, c, "five"); got != "hello five\n" {
		t.Fatalf("got %q", got)
	}
}

func TestConnectDialerTLSProxy(t *testing.T) {
	p := &fakeConnectProxy{user: "u", pass: "p", backend: echoServer(t)}
	srv := httptest.NewUnstartedServer(nil) // only for its TLS certificate
	srv.StartTLS()
	cert := srv.TLS.Certificates[0]
	srv.Close()
	ln := tls.NewListener(listen(t), &tls.Config{Certificates: []tls.Certificate{cert}})
	addr := p.serve(t, ln)

	d := &connectDialer{proxyAddr: addr, useTLS: true, user: "u", pass: "p",
		tlsConfig: &tls.Config{InsecureSkipVerify: true}}
	c, err := d.DialContext(context.Background(), "tcp", "secure.invalid:443")
	if err != nil {
		t.Fatal(err)
	}
	if got := roundTrip(t, c, "three"); got != "hello three\n" {
		t.Fatalf("got %q", got)
	}
}

func TestConnectDialerContext(t *testing.T) {
	ln := listen(t)
	defer ln.Close()
	go func() { // accepts and never answers
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	d, _ := NewProxyDialer("http://"+ln.Addr().String(), "", "")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := d.DialContext(ctx, "tcp", "slow.invalid:443"); err == nil {
		t.Fatal("expected an error")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("dial did not stop with its context")
	}
}

// fakeSOCKS5 is a SOCKS5 server that sends every CONNECT to backend.
type fakeSOCKS5 struct {
	user, pass string
	backend    string
	reply      byte // non-zero: refuse with this reply code
	mu         sync.Mutex
	atyp       byte
	host       string
	port       int
}

func (s *fakeSOCKS5) serve(t *testing.T) string {
	ln := listen(t)
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(c)
		}
	}()
	return ln.Addr().String()
}

func (s *fakeSOCKS5) handle(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(r, hdr); err != nil {
		return
	}
	methods := make([]byte, hdr[1])
	io.ReadFull(r, methods)
	want := byte(0x00)
	if s.user != "" {
		want = 0x02
	}
	if !strings.ContainsRune(string(methods), rune(want)) {
		c.Write([]byte{5, 0xff})
		return
	}
	c.Write([]byte{5, want})
	if want == 0x02 {
		v := make([]byte, 2)
		io.ReadFull(r, v)
		u := make([]byte, v[1])
		io.ReadFull(r, u)
		l := make([]byte, 1)
		io.ReadFull(r, l)
		p := make([]byte, l[0])
		io.ReadFull(r, p)
		if string(u) != s.user || string(p) != s.pass {
			c.Write([]byte{1, 1})
			return
		}
		c.Write([]byte{1, 0})
	}
	req := make([]byte, 4)
	if _, err := io.ReadFull(r, req); err != nil {
		return
	}
	var host string
	switch req[3] {
	case 1:
		b := make([]byte, 4)
		io.ReadFull(r, b)
		host = net.IP(b).String()
	case 4:
		b := make([]byte, 16)
		io.ReadFull(r, b)
		host = net.IP(b).String()
	case 3:
		l := make([]byte, 1)
		io.ReadFull(r, l)
		b := make([]byte, l[0])
		io.ReadFull(r, b)
		host = string(b)
	}
	pb := make([]byte, 2)
	io.ReadFull(r, pb)
	s.mu.Lock()
	s.atyp, s.host, s.port = req[3], host, int(binary.BigEndian.Uint16(pb))
	s.mu.Unlock()
	if s.reply != 0 {
		c.Write([]byte{5, s.reply, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	up, err := net.Dial("tcp", s.backend)
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	defer up.Close()
	// Bound address as a domain name, to exercise its parsing.
	c.Write(append([]byte{5, 0, 0, 3, 4}, []byte("bind\x04\x38")...))
	go io.Copy(up, r)
	io.Copy(c, up)
}

func TestSOCKS5Dialer(t *testing.T) {
	s := &fakeSOCKS5{user: "alice", pass: "s3cret", backend: echoServer(t)}
	addr := s.serve(t)
	d, err := NewProxyDialer("socks5://"+addr, "alice", "s3cret")
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.DialContext(context.Background(), "tcp", "far-side.invalid:8080")
	if err != nil {
		t.Fatal(err)
	}
	if got := roundTrip(t, c, "four"); got != "hello four\n" {
		t.Fatalf("got %q", got)
	}
	if s.atyp != 3 || s.host != "far-side.invalid" || s.port != 8080 {
		t.Fatalf("server got atyp %d %s:%d; names must be sent as DOMAINNAME", s.atyp, s.host, s.port)
	}

	c, err = d.DialContext(context.Background(), "tcp", "203.0.113.7:443")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if s.atyp != 1 || s.host != "203.0.113.7" {
		t.Fatalf("IPv4 literal sent as atyp %d %s", s.atyp, s.host)
	}

	bad, _ := NewProxyDialer("socks5h://"+addr, "alice", "nope")
	var ae *AuthError
	if _, err := bad.DialContext(context.Background(), "tcp", "x.invalid:1"); !errors.As(err, &ae) {
		t.Fatalf("wrong password: got %v", err)
	}
	none, _ := NewProxyDialer("socks5://"+addr, "", "")
	if _, err := none.DialContext(context.Background(), "tcp", "x.invalid:1"); !errors.As(err, &ae) {
		t.Fatalf("no credentials: got %v", err)
	}

	s.reply = 4
	var te *TargetError
	if _, err := d.DialContext(context.Background(), "tcp", "down.invalid:80"); !errors.As(err, &te) ||
		te.Reason != "host unreachable" {
		t.Fatalf("refused CONNECT: got %v", err)
	}
}

func TestGuard(t *testing.T) {
	p := &fakeConnectProxy{backend: echoServer(t)}
	addr := p.serve(t, listen(t))
	d, _ := NewProxyDialer("http://"+addr, "", "")
	for _, target := range []string{"127.0.0.1:8000", "[::1]:80", "localhost:9999", "LOCALHOST.:80", "a.localhost:1",
		"0.0.0.0:80", "169.254.169.254:80", "[fe80::1%25eth0]:80", "224.0.0.1:80", "[::ffff:127.0.0.1]:80"} {
		if _, err := d.DialContext(context.Background(), "tcp", target); !errors.Is(err, ErrForbiddenTarget) {
			t.Errorf("%s: got %v, want ErrForbiddenTarget", target, err)
		}
	}
	if len(p.targets) != 0 {
		t.Fatalf("forbidden targets reached the proxy: %v", p.targets)
	}
	g := &guardDialer{next: d, deny: mustPrefixes("172.31.0.0/16")}
	if _, err := g.DialContext(context.Background(), "tcp", "172.31.0.3:3000"); !errors.Is(err, ErrForbiddenTarget) {
		t.Fatalf("gateway subnet: got %v", err)
	}
	c, err := g.DialContext(context.Background(), "tcp", "10.1.2.3:80")
	if err != nil {
		t.Fatalf("private address on the far side must stay reachable: %v", err)
	}
	c.Close()
}
