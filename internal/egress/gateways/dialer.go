package gateways

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

// handshakeTimeout bounds connecting to a proxy and its CONNECT or SOCKS
// handshake when ctx has no earlier deadline.
const handshakeTimeout = 15 * time.Second

// ErrForbiddenTarget is returned for destinations a gateway must never be
// asked for: loopback, link-local, multicast and unspecified addresses,
// "localhost", and the gateway's own Docker network (where gluetun's control
// server and the manager live).
var ErrForbiddenTarget = errors.New("destination not allowed through an egress gateway")

// TargetError means the proxy was reached and authenticated, but refused or
// failed to connect to the destination (HTTP 403/502…, SOCKS host
// unreachable…). Other dial errors mean the proxy itself is unusable.
type TargetError struct {
	Addr   string
	Reason string
}

func (e *TargetError) Error() string {
	return fmt.Sprintf("proxy could not connect to %s: %s", e.Addr, e.Reason)
}

// AuthError means the proxy refused the credentials.
type AuthError struct{ Reason string }

func (e *AuthError) Error() string { return "proxy authentication failed: " + e.Reason }

var aLongTimeAgo = time.Unix(1, 0)

// handshake runs fn on conn with a deadline, aborting when ctx ends.
func handshake(ctx context.Context, conn net.Conn, fn func() error) error {
	dl := time.Now().Add(handshakeTimeout)
	if d, ok := ctx.Deadline(); ok && d.Before(dl) {
		dl = d
	}
	_ = conn.SetDeadline(dl)
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(aLongTimeAgo) })
	err := fn()
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return err
	}
	return conn.SetDeadline(time.Time{})
}

func splitTarget(network, addr string) (host string, port int, err error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return "", 0, fmt.Errorf("egress gateway: network %q not supported (TCP only)", network)
	}
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, fmt.Errorf("egress gateway: bad address %q: %w", addr, err)
	}
	n, err := strconv.Atoi(p)
	if err != nil || n < 1 || n > 65535 {
		return "", 0, fmt.Errorf("egress gateway: bad port in %q", addr)
	}
	if h == "" {
		return "", 0, fmt.Errorf("egress gateway: no host in %q", addr)
	}
	return h, n, nil
}

// ---- destination guard ----

// guardDialer refuses forbidden destinations before asking next.
type guardDialer struct {
	next Dialer
	deny []netip.Prefix
}

func (g *guardDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, err := splitTarget(network, addr)
	if err != nil {
		return nil, err
	}
	if forbiddenHost(host, g.deny) {
		return nil, fmt.Errorf("%w: %s", ErrForbiddenTarget, addr)
	}
	return g.next.DialContext(ctx, network, addr)
}

func forbiddenHost(host string, deny []netip.Prefix) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.WithZone("").Unmap()
		if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() || ip.IsMulticast() {
			return true
		}
		for _, p := range deny {
			if p.Contains(ip) {
				return true
			}
		}
		return false
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	return name == "" || name == "localhost" || strings.HasSuffix(name, ".localhost")
}

// ---- HTTP CONNECT ----

// connectDialer tunnels through an HTTP or HTTPS proxy with CONNECT. The
// destination is sent as given (a name is resolved by the proxy).
type connectDialer struct {
	proxyAddr  string // host:port
	useTLS     bool   // https:// proxy
	serverName string
	user, pass string
	tlsConfig  *tls.Config // tests
	forward    net.Dialer
}

func (d *connectDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if _, _, err := splitTarget(network, addr); err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	conn, err := d.forward.DialContext(dctx, "tcp", d.proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("connect to proxy %s: %w", d.proxyAddr, err)
	}
	if d.useTLS {
		cfg := d.tlsConfig
		if cfg == nil {
			cfg = &tls.Config{ServerName: d.serverName, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}}
		}
		tc := tls.Client(conn, cfg)
		if err := tc.HandshakeContext(dctx); err != nil {
			conn.Close()
			return nil, fmt.Errorf("TLS to proxy %s: %w", d.proxyAddr, err)
		}
		conn = tc
	}
	var out net.Conn = conn
	err = handshake(ctx, conn, func() error {
		var b strings.Builder
		fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\nUser-Agent: webtopUI\r\n", addr, addr)
		if d.user != "" || d.pass != "" {
			cred := base64.StdEncoding.EncodeToString([]byte(d.user + ":" + d.pass))
			fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", cred)
		}
		b.WriteString("\r\n")
		if _, err := io.WriteString(conn, b.String()); err != nil {
			return fmt.Errorf("proxy %s: %w", d.proxyAddr, err)
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
		if err != nil {
			return fmt.Errorf("proxy %s: bad CONNECT response: %w", d.proxyAddr, err)
		}
		// The body is not read or closed: after a 2xx everything is tunnel
		// data, and a client must ignore Content-Length and
		// Transfer-Encoding there (RFC 9110 9.3.6). gluetun answers
		// "Transfer-Encoding: chunked" (Go's server default), and draining
		// that "body" would eat the tunnel.
		switch {
		case resp.StatusCode == http.StatusProxyAuthRequired:
			return &AuthError{Reason: resp.Status}
		case resp.StatusCode < 200 || resp.StatusCode > 299:
			return &TargetError{Addr: addr, Reason: resp.Status}
		}
		if br.Buffered() > 0 {
			out = &bufferedConn{Conn: conn, r: br}
		}
		return nil
	})
	if err != nil {
		conn.Close()
		return nil, err
	}
	return out, nil
}

// bufferedConn reads what the CONNECT response reader already buffered first.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// ---- SOCKS5 (RFC 1928, username/password RFC 1929) ----

// socks5Dialer connects through a SOCKS5 proxy. Names are sent to the proxy
// (address type DOMAINNAME), so they are resolved on its side.
type socks5Dialer struct {
	proxyAddr  string
	user, pass string
	forward    net.Dialer
}

var socksReplies = map[byte]string{
	1: "general SOCKS server failure",
	2: "connection not allowed by ruleset",
	3: "network unreachable",
	4: "host unreachable",
	5: "connection refused",
	6: "TTL expired",
	7: "command not supported",
	8: "address type not supported",
}

func (d *socks5Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := splitTarget(network, addr)
	if err != nil {
		return nil, err
	}
	dctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	conn, err := d.forward.DialContext(dctx, "tcp", d.proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("connect to SOCKS5 proxy %s: %w", d.proxyAddr, err)
	}
	err = handshake(ctx, conn, func() error { return d.negotiate(conn, addr, host, port) })
	if err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func (d *socks5Dialer) negotiate(conn net.Conn, addr, host string, port int) error {
	fail := func(err error) error { return fmt.Errorf("SOCKS5 proxy %s: %w", d.proxyAddr, err) }
	methods := []byte{0x00}
	if d.user != "" || d.pass != "" {
		methods = []byte{0x02}
	}
	if _, err := conn.Write(append([]byte{0x05, byte(len(methods))}, methods...)); err != nil {
		return fail(err)
	}
	var rep [2]byte
	if _, err := io.ReadFull(conn, rep[:]); err != nil {
		return fail(err)
	}
	if rep[0] != 0x05 {
		return fail(errors.New("not a SOCKS5 server"))
	}
	switch rep[1] {
	case 0x00:
	case 0x02:
		if len(d.user) > 255 || len(d.pass) > 255 {
			return fail(errors.New("username or password longer than 255 bytes"))
		}
		msg := []byte{0x01, byte(len(d.user))}
		msg = append(msg, d.user...)
		msg = append(msg, byte(len(d.pass)))
		msg = append(msg, d.pass...)
		if _, err := conn.Write(msg); err != nil {
			return fail(err)
		}
		if _, err := io.ReadFull(conn, rep[:]); err != nil {
			return fail(err)
		}
		if rep[1] != 0x00 {
			return &AuthError{Reason: "SOCKS5 username/password rejected"}
		}
	case 0xff:
		if d.user == "" && d.pass == "" {
			return &AuthError{Reason: "the SOCKS5 proxy requires a username and password"}
		}
		return &AuthError{Reason: "the SOCKS5 proxy accepts no username/password authentication"}
	default:
		return fail(fmt.Errorf("unexpected authentication method %d", rep[1]))
	}

	req := []byte{0x05, 0x01, 0x00}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		if ip.Is4() || ip.Is4In6() {
			b := ip.Unmap().As4()
			req = append(append(req, 0x01), b[:]...)
		} else {
			b := ip.As16()
			req = append(append(req, 0x04), b[:]...)
		}
	} else {
		if len(host) > 255 {
			return fail(errors.New("host name longer than 255 bytes"))
		}
		req = append(append(req, 0x03, byte(len(host))), host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fail(err)
	}
	if hdr[0] != 0x05 {
		return fail(errors.New("bad reply version"))
	}
	if hdr[1] != 0x00 {
		reason, ok := socksReplies[hdr[1]]
		if !ok {
			reason = fmt.Sprintf("reply code %d", hdr[1])
		}
		return &TargetError{Addr: addr, Reason: reason}
	}
	var skip int
	switch hdr[3] {
	case 0x01:
		skip = 4
	case 0x04:
		skip = 16
	case 0x03:
		var l [1]byte
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return fail(err)
		}
		skip = int(l[0])
	default:
		return fail(fmt.Errorf("bad bound address type %d", hdr[3]))
	}
	if _, err := io.CopyN(io.Discard, conn, int64(skip+2)); err != nil {
		return fail(err)
	}
	return nil
}
