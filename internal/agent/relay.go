package agent

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"webtopui/internal/agentproto"
	"webtopui/internal/tunnel"
)

// relays accept session containers' egress proxy, DNS and audit webhook
// traffic on the agent's address in each session network and carry it to
// a manager replica, which applies the session's policy as if the
// container had connected to it directly (the source address goes along).
type relays struct {
	a      *Agent
	mu     sync.Mutex
	cancel context.CancelFunc
	lns    []io.Closer
	wg     sync.WaitGroup
}

func (r *relays) start(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rctx, cancel := context.WithCancel(ctx)
	r.cancel = cancel
	c := r.a.config().Relay
	if c.Proxy > 0 {
		r.listenTCP(rctx, c.Proxy, "proxy")
	}
	if c.Webhook > 0 {
		r.listenTCP(rctx, c.Webhook, "webhook")
	}
	if c.DNS > 0 {
		r.listenDNS(rctx, c.DNS)
	}
}

func (r *relays) stop() {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	for _, l := range r.lns {
		_ = l.Close()
	}
	r.lns = nil
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *relays) restart(ctx context.Context) {
	r.stop()
	r.start(ctx)
}

// fromSession reports whether addr is a session container.
func (r *relays) fromSession(addr net.Addr) (netip.AddrPort, bool) {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return ap, false
	}
	pool, err := netip.ParsePrefix(r.a.config().SessionPool)
	return ap, err == nil && pool.Contains(ap.Addr().Unmap())
}

func (r *relays) listenTCP(ctx context.Context, port int, kind string) {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		r.a.log.Warn("relay listener", "kind", kind, "port", port, "err", err)
		return
	}
	r.lns = append(r.lns, ln)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			src, ok := r.fromSession(c.RemoteAddr())
			if !ok {
				_ = c.Close()
				continue
			}
			go r.relayConn(ctx, c, src, kind)
		}
	}()
}

func (r *relays) relayConn(ctx context.Context, c net.Conn, src netip.AddrPort, kind string) {
	hdr := http.Header{}
	hdr.Set(agentproto.HeaderSource, src.String())
	var up net.Conn
	var err error
	for _, addr := range r.a.replicaAddrs() {
		octx, cancel := context.WithTimeout(ctx, 10*time.Second)
		up, err = tunnel.OpenStream(octx, r.a.h2.Transport, "https://"+addr+agentproto.PathRelay+kind, hdr,
			c.LocalAddr(), c.RemoteAddr())
		cancel()
		if err == nil {
			break
		}
	}
	if err != nil {
		r.a.log.Debug("relay: no replica took the connection", "kind", kind, "src", src, "err", err)
		_ = c.Close()
		return
	}
	tunnel.Join(c, up)
}

func (r *relays) listenDNS(ctx context.Context, port int) {
	pc, err := net.ListenPacket("udp", ":"+strconv.Itoa(port))
	if err != nil {
		r.a.log.Warn("relay listener", "kind", "dns", "port", port, "err", err)
		return
	}
	r.lns = append(r.lns, pc)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		buf := make([]byte, 65535)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			src, ok := r.fromSession(from)
			if !ok {
				continue
			}
			msg := append([]byte(nil), buf[:n]...)
			go func() {
				if out, err := r.dnsQuery(ctx, src, msg, "udp"); err == nil {
					_, _ = pc.WriteTo(out, from)
				}
			}()
		}
	}()
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return
	}
	r.lns = append(r.lns, ln)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			src, ok := r.fromSession(c.RemoteAddr())
			if !ok {
				_ = c.Close()
				continue
			}
			go r.dnsTCP(ctx, c, src)
		}
	}()
}

func (r *relays) dnsTCP(ctx context.Context, c net.Conn, src netip.AddrPort) {
	defer c.Close()
	for i := 0; i < 64; i++ {
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		var l uint16
		if err := binary.Read(c, binary.BigEndian, &l); err != nil {
			return
		}
		msg := make([]byte, l)
		if _, err := io.ReadFull(c, msg); err != nil {
			return
		}
		out, err := r.dnsQuery(ctx, src, msg, "tcp")
		if err != nil {
			return
		}
		var b bytes.Buffer
		_ = binary.Write(&b, binary.BigEndian, uint16(len(out)))
		b.Write(out)
		if _, err := c.Write(b.Bytes()); err != nil {
			return
		}
	}
}

func (r *relays) dnsQuery(ctx context.Context, src netip.AddrPort, msg []byte, transport string) ([]byte, error) {
	var lastErr error = errors.New("no replica")
	for _, addr := range r.a.replicaAddrs() {
		qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		req, _ := http.NewRequestWithContext(qctx, http.MethodPost, "https://"+addr+agentproto.PathRelay+"dns?transport="+transport,
			bytes.NewReader(msg))
		req.Header.Set(agentproto.HeaderSource, src.String())
		req.Header.Set("Content-Type", "application/dns-message")
		resp, err := r.a.h2.Do(req)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		out, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
		resp.Body.Close()
		cancel()
		if resp.StatusCode != http.StatusOK || err != nil {
			lastErr = errors.New(resp.Status)
			continue
		}
		return out, nil
	}
	return nil, lastErr
}
