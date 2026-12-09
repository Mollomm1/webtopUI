// Package tunnel carries manager ↔ agent traffic over connections the agent
// dials (ADR 0024). An agent opens a TLS connection to a manager replica,
// upgrades it from HTTP/1.1, and then serves HTTP/2 on it while the manager
// is the client: the manager sends Docker Engine API requests and opens
// full-duplex streams ("dial") to session containers through it, so it never
// needs a route into the agent's network. The agent's own requests (heartbeats,
// relayed session connections) use ordinary HTTPS to the manager.
//
// Streams are HTTP/2 requests whose request body and response body flow at
// the same time; OpenStream and AcceptStream turn them into net.Conns.
package tunnel

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var discardLog = log.New(io.Discard, "", 0)

// Protocol is the Upgrade token of a reverse tunnel.
const Protocol = "webtopui-tunnel/1"

// UpgradePath is where agents ask for a reverse tunnel.
const UpgradePath = "/agent/v1/tunnel"

// HTTP/2 tuning shared by both ends: large frames and windows so one stream
// can carry a desktop's video without waiting on flow control.
func http2Config() *http.HTTP2Config {
	return &http.HTTP2Config{
		MaxConcurrentStreams:          4096,
		MaxReadFrameSize:              1 << 20,
		MaxReceiveBufferPerConnection: 4<<20 - 1,
		MaxReceiveBufferPerStream:     4<<20 - 1,
		SendPingTimeout:               15 * time.Second,
		PingTimeout:                   10 * time.Second,
	}
}

func h2cOnly() *http.Protocols {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	return p
}

// plainConn hides a *tls.Conn's type so net/http treats the connection as
// cleartext and speaks HTTP/2 with prior knowledge on it (TLS is already
// done). It also serves bytes buffered while reading the upgrade response.
type plainConn struct {
	net.Conn
	r      io.Reader
	once   sync.Once
	closed chan struct{}
}

func newPlainConn(c net.Conn, r io.Reader) *plainConn {
	if r == nil {
		r = c
	}
	return &plainConn{Conn: c, r: r, closed: make(chan struct{})}
}

func (c *plainConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func (c *plainConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() { close(c.closed) })
	return err
}

// Client is the manager's end of a reverse tunnel: an HTTP/2 client over a
// connection the agent dialed.
type Client struct {
	Peer string // agent id
	cc   *http.ClientConn
	tr   *http.Transport
	conn *plainConn
	hc   *http.Client
}

// NewClient starts the HTTP/2 client side on conn (already upgraded; r holds
// any bytes read past the upgrade response, or nil).
func NewClient(conn net.Conn, r io.Reader, peer string) (*Client, error) {
	_ = conn.SetDeadline(time.Time{})
	pc := newPlainConn(conn, r)
	var used sync.Once
	tr := &http.Transport{
		Protocols: h2cOnly(),
		HTTP2:     http2Config(),
		Proxy:     nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			var c net.Conn
			used.Do(func() { c = pc })
			if c == nil {
				return nil, errors.New("tunnel: connection already in use")
			}
			return c, nil
		},
		DisableCompression: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cc, err := tr.NewClientConn(ctx, "http", "agent.tunnel:80")
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("tunnel: start HTTP/2: %w", err)
	}
	c := &Client{Peer: peer, cc: cc, tr: tr, conn: pc}
	c.hc = &http.Client{Transport: c}
	return c, nil
}

// RoundTrip sends one request through the tunnel. URLs may name any host;
// the agent ignores it.
func (c *Client) RoundTrip(req *http.Request) (*http.Response, error) {
	return c.cc.RoundTrip(req)
}

// HTTPClient is an http.Client whose requests go through the tunnel.
func (c *Client) HTTPClient() *http.Client { return c.hc }

// Done is closed when the tunnel's connection ends.
func (c *Client) Done() <-chan struct{} { return c.conn.closed }

// Err reports why the client connection can no longer be used (nil while it can).
func (c *Client) Err() error { return c.cc.Err() }

// Close ends the tunnel.
func (c *Client) Close() error {
	err := c.cc.Close()
	_ = c.conn.Close()
	return err
}

// Dial opens a TCP connection on the agent's host (to a session container)
// through the tunnel.
func (c *Client) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	q := url.Values{"network": {network}, "addr": {addr}}
	return OpenStream(ctx, c, "http://agent.tunnel/v1/dial?"+q.Encode(), nil,
		Addr{Net: "tunnel", Host: "manager"}, Addr{Net: "tunnel", Host: c.Peer, Addr: addr})
}

// Serve runs the agent's end of a reverse tunnel: an HTTP/2 server for h on
// conn. It returns when the connection ends or ctx is done.
func Serve(ctx context.Context, conn net.Conn, r io.Reader, h http.Handler) error {
	_ = conn.SetDeadline(time.Time{})
	pc := newPlainConn(conn, r)
	srv := &http.Server{
		Handler:           h,
		Protocols:         h2cOnly(),
		HTTP2:             http2Config(),
		ReadHeaderTimeout: 30 * time.Second,
		ErrorLog:          discardLog,
	}
	ln := &oneConnListener{c: pc, done: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
		case <-pc.closed:
		}
		_ = ln.Close()
		_ = pc.Close()
	}()
	err := srv.Serve(ln)
	if errors.Is(err, net.ErrClosed) || errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	<-pc.closed
	_ = srv.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

type oneConnListener struct {
	mu   sync.Mutex
	c    net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.c
	l.c = nil
	l.mu.Unlock()
	if c != nil {
		return c, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *oneConnListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *oneConnListener) Addr() net.Addr { return Addr{Net: "tunnel", Host: "agent"} }

// ---- upgrade handshake ----

// Upgrade turns an agent's tunnel request into the manager's tunnel client.
// The request must be HTTP/1.1 with "Upgrade: webtopui-tunnel/1".
func Upgrade(w http.ResponseWriter, r *http.Request, peer string) (*Client, error) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), Protocol) || r.ProtoMajor != 1 {
		http.Error(w, "expected Upgrade: "+Protocol, http.StatusUpgradeRequired)
		return nil, errors.New("tunnel: not an upgrade request")
	}
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, fmt.Errorf("tunnel: hijack: %w", err)
	}
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	if _, err := io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+Protocol+"\r\n\r\n"); err != nil {
		_ = conn.Close()
		return nil, err
	}
	var r0 io.Reader = conn
	if brw != nil && brw.Reader.Buffered() > 0 {
		r0 = io.MultiReader(io.LimitReader(brw.Reader, int64(brw.Reader.Buffered())), conn)
	}
	return NewClient(conn, r0, peer)
}

// DialUpgrade sends the tunnel request on conn (an established TLS
// connection to the manager, negotiated as HTTP/1.1) and returns the reader
// to serve the tunnel from. header carries extra request headers.
func DialUpgrade(ctx context.Context, conn net.Conn, host string, header http.Header) (io.Reader, error) {
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://"+host+UpgradePath, nil)
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", Protocol)
	if err := req.Write(conn); err != nil {
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, &StatusError{Code: resp.StatusCode, Message: strings.TrimSpace(string(b))}
	}
	_ = conn.SetDeadline(time.Time{})
	return br, nil
}

// StatusError is a refused stream or upgrade.
type StatusError struct {
	Code    int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("tunnel: %d %s", e.Code, http.StatusText(e.Code))
	}
	return fmt.Sprintf("tunnel: %d: %s", e.Code, e.Message)
}

// ---- full-duplex streams ----

// OpenStream starts a full-duplex POST on rt and returns it as a net.Conn
// once the far side answered 200. ctx bounds only the opening; the stream
// lives until Close.
func OpenStream(ctx context.Context, rt http.RoundTripper, rawURL string, hdr http.Header, local, remote net.Addr) (net.Conn, error) {
	pr, pw := io.Pipe()
	sctx, cancel := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(sctx, http.MethodPost, rawURL, &eofSignal{r: pr, eof: make(chan struct{})})
	if err != nil {
		cancel()
		return nil, err
	}
	body := req.Body.(*eofSignal)
	req.ContentLength = -1
	for k, v := range hdr {
		req.Header[k] = v
	}
	type result struct {
		resp *http.Response
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		resp, err := rt.RoundTrip(req)
		ch <- result{resp, err}
	}()
	var res result
	select {
	case res = <-ch:
	case <-ctx.Done():
		cancel()
		_ = pw.CloseWithError(ctx.Err())
		go func() {
			if r := <-ch; r.resp != nil {
				r.resp.Body.Close()
			}
		}()
		return nil, ctx.Err()
	}
	if res.err != nil {
		cancel()
		_ = pw.Close()
		return nil, res.err
	}
	if res.resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.resp.Body, 4096))
		res.resp.Body.Close()
		cancel()
		_ = pw.Close()
		return nil, &StatusError{Code: res.resp.StatusCode, Message: strings.TrimSpace(string(b))}
	}
	closeFn := func() {
		_ = pw.Close()
		// Let the transport send what was written (and END_STREAM) before
		// the stream is reset.
		select {
		case <-body.eof:
		case <-time.After(2 * time.Second):
		}
		cancel()
	}
	c := newStreamConn(res.resp.Body, pw, closeFn, local, remote)
	c.closeWrite = pw.Close
	return c, nil
}

// eofSignal closes eof once the transport has read everything we wrote.
type eofSignal struct {
	r    *io.PipeReader
	eof  chan struct{}
	once sync.Once
}

func (e *eofSignal) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil {
		e.once.Do(func() { close(e.eof) })
	}
	return n, err
}

// Close is called by the transport when it stops sending (the far side
// answered early or reset the stream); it unblocks our writes.
func (e *eofSignal) Close() error {
	e.once.Do(func() { close(e.eof) })
	return e.r.Close()
}

// AcceptStream answers a full-duplex request with 200 and returns it as a
// net.Conn. The handler must not return before done is closed (the conn
// was closed by either side).
func AcceptStream(w http.ResponseWriter, r *http.Request, local, remote net.Addr) (conn net.Conn, done <-chan struct{}) {
	rc := http.NewResponseController(w)
	_ = rc.EnableFullDuplex()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	ch := make(chan struct{})
	var once sync.Once
	fw := &flushWriter{w: w, rc: rc}
	// done must not fire while a Write is still using w: the handler
	// returns on done, and the server then reuses the response writer. A
	// write in progress (perhaps blocked on flow control) is aborted with a
	// past deadline, which resets the stream; otherwise it ends cleanly.
	closeFn := func() {
		once.Do(func() {
			if !fw.mu.TryLock() {
				_ = rc.SetWriteDeadline(time.Now())
				fw.mu.Lock()
			}
			fw.closed = true
			fw.mu.Unlock()
			close(ch)
		})
	}
	c := newStreamConn(r.Body, fw, closeFn, local, remote)
	go func() {
		select {
		case <-r.Context().Done():
			_ = c.Close()
		case <-ch:
		}
	}()
	return c, ch
}

type flushWriter struct {
	mu     sync.Mutex
	w      io.Writer
	rc     *http.ResponseController
	closed bool // the stream ended: w belongs to the server again
}

func (f *flushWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return 0, net.ErrClosed
	}
	n, err := f.w.Write(p)
	if err == nil {
		err = f.rc.Flush()
	}
	return n, err
}

// Join copies a and b into each other until either side ends, then closes
// both. It returns the bytes copied a→b and b→a.
func Join(a, b net.Conn) (ab, ba int64) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn, n *int64) {
		defer wg.Done()
		*n, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	go cp(b, a, &ab)
	go cp(a, b, &ba)
	wg.Wait()
	_ = a.Close()
	_ = b.Close()
	return ab, ba
}
