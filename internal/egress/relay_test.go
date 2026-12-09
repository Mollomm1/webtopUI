package egress

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRegistrationsPerHost(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil)
	a := netip.MustParseAddr("172.18.0.2")
	s.Register(Registration{SessionID: "remote", HostID: "h-a", Addr: a})
	s.Register(Registration{SessionID: "local", Addr: a})
	if got := s.sessionAt("h-a", a); got == nil || got.SessionID != "remote" {
		t.Fatalf("h-a: %+v", got)
	}
	if got := s.sessionAt(LocalHost, a); got == nil || got.SessionID != "local" {
		t.Fatalf("local: %+v", got)
	}
	if got := s.sessionByAddr(netip.MustParseAddr("::ffff:172.18.0.2")); got == nil || got.SessionID != "local" {
		t.Fatalf("v4-mapped local: %+v", got)
	}
	if s.sessionAt("h-b", a) != nil {
		t.Fatal("another host's address matched")
	}
	// The same address registered again on a host replaces the old session there only.
	s.Register(Registration{SessionID: "remote2", HostID: "h-a", Addr: a})
	if s.sessionAt("h-a", a).SessionID != "remote2" || s.sessionAt(LocalHost, a).SessionID != "local" {
		t.Fatal("re-registration leaked across hosts")
	}
	s.Unregister("remote2")
	if s.sessionAt("h-a", a) != nil {
		t.Fatal("unregistered session still found")
	}
}

func TestResolverAndMissCache(t *testing.T) {
	s := New(Config{}, nil, nil, nil, nil)
	var calls atomic.Int32
	known := netip.MustParseAddr("10.1.0.5")
	s.SetResolver(func(_ context.Context, host string, addr netip.Addr) (*Registration, error) {
		calls.Add(1)
		if host == "h-x" && addr == known {
			return &Registration{SessionID: "s-other-replica", FilterID: "f1"}, nil
		}
		return nil, nil
	})
	sess := s.sessionAt("h-x", known)
	if sess == nil || sess.SessionID != "s-other-replica" || sess.HostID != "h-x" || sess.Addr != known {
		t.Fatalf("resolved %+v", sess)
	}
	if s.sessionAt("h-x", known) != sess || calls.Load() != 1 {
		t.Fatalf("resolved session not kept (%d resolver calls)", calls.Load())
	}
	unknown := netip.MustParseAddr("10.1.0.6")
	for i := 0; i < 5; i++ {
		if s.sessionAt("h-x", unknown) != nil {
			t.Fatal("unknown address resolved")
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("misses are not cached: %d resolver calls", calls.Load())
	}
	// A registration clears the cached miss at once.
	s.Register(Registration{SessionID: "late", HostID: "h-x", Addr: unknown})
	if got := s.sessionAt("h-x", unknown); got == nil || got.SessionID != "late" {
		t.Fatalf("after Register: %+v", got)
	}
}

// remoteConn is one end of a pipe that claims to come from a session address.
type remoteConn struct {
	net.Conn
	remote net.Addr
}

func (c remoteConn) RemoteAddr() net.Addr { return c.remote }

func relay(t *testing.T, h *harness, host, src, request string) string {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	ap := netip.MustParseAddrPort(src)
	go h.svc.RelayProxy(remoteConn{Conn: server, remote: net.TCPAddrFromAddrPort(ap)}, host)
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	go func() { _, _ = io.WriteString(client, request) }()
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.Status + " " + string(b)
}

func TestRelayProxy(t *testing.T) {
	h := newHarness(t)
	h.svc.Register(Registration{SessionID: "far", HostID: "h-far", Addr: netip.MustParseAddr("172.20.0.9")})
	req := "GET http://allowed.test:" + h.httpPort + "/hello HTTP/1.1\r\nHost: allowed.test:" + h.httpPort +
		"\r\nConnection: close\r\n\r\n"
	if got := relay(t, h, "h-far", "172.20.0.9:40000", req); !strings.HasPrefix(got, "200") ||
		!strings.Contains(got, "upstream allowed.test") {
		t.Fatalf("relayed request: %q", got)
	}
	// The same address on another host is not that session.
	if got := relay(t, h, "h-other", "172.20.0.9:40000", req); !strings.HasPrefix(got, "403") {
		t.Fatalf("other host: %q", got)
	}
	// Relayed sessions keep the address checks of direct ones.
	priv := "GET http://private.test:" + h.httpPort + "/ HTTP/1.1\r\nHost: private.test\r\nConnection: close\r\n\r\n"
	if got := relay(t, h, "h-far", "172.20.0.9:40001", priv); !strings.HasPrefix(got, "403") {
		t.Fatalf("private address through the relay: %q", got)
	}
}
