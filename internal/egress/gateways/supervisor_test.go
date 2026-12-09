package gateways

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"webtopui/internal/store"
)

// memStore is an in-memory Store.
type memStore struct {
	mu     sync.Mutex
	gws    map[string]*store.EgressGateway
	health map[string][]store.EgressGatewayHealth
}

func newMemStore(gs ...*store.EgressGateway) *memStore {
	m := &memStore{gws: map[string]*store.EgressGateway{}, health: map[string][]store.EgressGatewayHealth{}}
	for _, g := range gs {
		m.gws[g.ID] = g
	}
	return m
}

func (m *memStore) ListEgressGateways(ctx context.Context) ([]*store.EgressGateway, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*store.EgressGateway
	for _, g := range m.gws {
		c := *g
		out = append(out, &c)
	}
	return out, nil
}

func (m *memStore) GetEgressGateway(ctx context.Context, id string) (*store.EgressGateway, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g := m.gws[id]
	if g == nil {
		return nil, store.ErrNotFound
	}
	c := *g
	return &c, nil
}

func (m *memStore) SetEgressGatewayHealth(ctx context.Context, id string, h store.EgressGatewayHealth) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.health[id] = append(m.health[id], h)
	if g := m.gws[id]; g != nil {
		g.Status, g.StatusMessage, g.PublicIP = h.Status, h.Message, h.PublicIP
	}
	return nil
}

func (m *memStore) last(id string) store.EgressGatewayHealth {
	m.mu.Lock()
	defer m.mu.Unlock()
	hs := m.health[id]
	if len(hs) == 0 {
		return store.EgressGatewayHealth{}
	}
	return hs[len(hs)-1]
}

func (m *memStore) update(id string, fn func(g *store.EgressGateway)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fn(m.gws[id])
}

// ipEcho answers GET with a fixed address (an IP echo service seen through
// the proxy).
func ipEcho(t *testing.T, ip string) string {
	ln := listen(t)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, ip+"\n")
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func TestSupervisorProxyGateway(t *testing.T) {
	keys := testKeys(t)
	backend := ipEcho(t, "198.51.100.23")
	p := &fakeConnectProxy{user: "u", pass: "pw", backend: backend}
	addr := p.serve(t, listen(t))

	id := "6f1b8a4e-0000-4000-8000-0000000000aa"
	g := &store.EgressGateway{ID: id, Name: "corp", Kind: store.EgressProxy, Enabled: true,
		Config: store.EgressGatewayConfig{URL: "http://" + addr, Username: "u"}, SecretEnc: SealPassword(keys, id, "pw")}
	st := newMemStore(g)
	s := NewWithStore(Config{ProxyHealthTarget: "health.invalid:443", PublicIPURLs: []string{"http://ip.invalid/"}},
		st, nil, keys, nil)
	ctx := context.Background()

	if _, err := s.Dialer(id); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Dialer before load: %v", err)
	}
	if err := s.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	h := st.last(id)
	if h.Status != store.EgressStatusHealthy || h.PublicIP != "198.51.100.23" || h.CheckedAt.IsZero() {
		t.Fatalf("health %+v", h)
	}
	d, err := s.Dialer(id)
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.DialContext(ctx, "tcp", "anything.invalid:80")
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if s.DNSServer(id) != "" {
		t.Fatal("a proxy gateway has no DNS server")
	}

	// Check (the API's "check now") runs a fresh check.
	h, err = s.Check(ctx, id)
	if err != nil || h.Status != store.EgressStatusHealthy || h.PublicIP != "198.51.100.23" {
		t.Fatalf("Check: %+v, %v", h, err)
	}
	if _, err := s.Check(ctx, "6f1b8a4e-0000-4000-8000-0000000000ff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Check of a missing gateway: %v", err)
	}
	if err := s.Restart(ctx, id); !errors.Is(err, ErrNotContainer) {
		t.Fatalf("Restart of a proxy: %v", err)
	}

	// Wrong password: the proxy refuses, Ensure fails closed.
	st.update(id, func(g *store.EgressGateway) { g.SecretEnc = SealPassword(keys, id, "bad") })
	if err := s.Ensure(ctx, id); err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("Ensure with a wrong password: %v", err)
	}
	if h := st.last(id); h.Status != store.EgressStatusUnhealthy {
		t.Fatalf("health %+v", h)
	}

	// A refused test destination still counts as a working proxy.
	st.update(id, func(g *store.EgressGateway) { g.SecretEnc = SealPassword(keys, id, "pw") })
	p.refuse = map[string]int{"health.invalid:443": 403}
	if err := s.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure with a refused test target: %v", err)
	}

	// Disabled: Ensure and Dialer refuse.
	st.update(id, func(g *store.EgressGateway) { g.Enabled = false })
	if err := s.Ensure(ctx, id); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Ensure of a disabled gateway: %v", err)
	}
	s.reconcileID(ctx, id)
	if _, err := s.Dialer(id); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Dialer of a disabled gateway: %v", err)
	}
	if h := st.last(id); h.Status != store.EgressStatusDisabled {
		t.Fatalf("health %+v", h)
	}

	// Proxy gone: unhealthy.
	st.update(id, func(g *store.EgressGateway) { g.Enabled = true; g.Config.URL = "http://" + closedAddr(t) })
	if err := s.Ensure(ctx, id); err == nil {
		t.Fatal("Ensure of an unreachable proxy succeeded")
	}

	// Deleted: forgotten.
	st.mu.Lock()
	delete(st.gws, id)
	st.mu.Unlock()
	s.reconcileID(ctx, id)
	if _, err := s.Dialer(id); !errors.Is(err, ErrNotReady) {
		t.Fatalf("Dialer of a deleted gateway: %v", err)
	}
	if err := s.Ensure(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Ensure of a deleted gateway: %v", err)
	}
}

func TestSupervisorLoops(t *testing.T) {
	keys := testKeys(t)
	p := &fakeConnectProxy{backend: ipEcho(t, "198.51.100.9")}
	addr := p.serve(t, listen(t))
	id := "6f1b8a4e-0000-4000-8000-0000000000bb"
	st := newMemStore(&store.EgressGateway{ID: id, Name: "p", Kind: store.EgressProxy, Enabled: true,
		Config: store.EgressGatewayConfig{URL: "http://" + addr}})
	s := NewWithStore(Config{ProxyHealthTarget: "h.invalid:443", PublicIPURLs: []string{"http://ip.invalid/"}},
		st, nil, keys, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	deadline := time.Now().Add(10 * time.Second)
	for st.last(id).Status != store.EgressStatusHealthy {
		if time.Now().After(deadline) {
			t.Fatalf("not healthy: %+v", st.last(id))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := s.Dialer(id); err != nil {
		t.Fatal(err)
	}
	st.update(id, func(g *store.EgressGateway) { g.Enabled = false })
	s.Changed(id)
	for st.last(id).Status != store.EgressStatusDisabled {
		if time.Now().After(deadline) {
			t.Fatalf("not disabled: %+v", st.last(id))
		}
		time.Sleep(50 * time.Millisecond)
	}
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	s.Shutdown(sctx)
	if sctx.Err() != nil {
		t.Fatal("Shutdown did not return")
	}
}

func TestGluetunWithoutDocker(t *testing.T) {
	keys := testKeys(t)
	id := "6f1b8a4e-0000-4000-8000-0000000000cc"
	st := newMemStore(&store.EgressGateway{ID: id, Name: "vpn", Kind: store.EgressGluetun, Enabled: true,
		Config: store.EgressGatewayConfig{Env: map[string]string{"VPN_SERVICE_PROVIDER": "custom"}}})
	s := NewWithStore(Config{}, st, nil, keys, nil)
	err := s.Ensure(context.Background(), id)
	if err == nil || !strings.Contains(err.Error(), "Docker") {
		t.Fatalf("Ensure without Docker: %v", err)
	}
	if h := st.last(id); h.Status != store.EgressStatusError {
		t.Fatalf("health %+v", h)
	}
	if err := s.Restart(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Dialer(id); err == nil {
		t.Fatal("a gateway without a container has no dialer")
	}
}

func closedAddr(t *testing.T) string {
	ln := listen(t)
	a := ln.Addr().String()
	ln.Close()
	return a
}
