// Package gateways runs egress gateways: gluetun VPN client containers that
// webtopUI supervises, and upstream HTTP/HTTPS/SOCKS5 proxies. The egress
// proxy sends a session's connections through its gateway's Dialer. See
// docs/adr/0019-egress-gateways.md.
package gateways

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// DefaultGluetunImage is used when Config.GluetunImage is empty.
const DefaultGluetunImage = "qmcgaw/gluetun:v3.41.3"

// Config of the supervisor.
type Config struct {
	GluetunImage string // default image of gluetun gateways
	// ProxyHealthTarget is the host:port proxy gateways are asked to
	// connect to by health checks (default cloudflare.com:443).
	ProxyHealthTarget string
	// PublicIPURLs answer the caller's address as text; proxy gateways
	// learn their public address from the first that works.
	PublicIPURLs []string
}

// Dialer opens connections through a gateway.
type Dialer interface {
	// DialContext connects to addr (host:port; host may be a name, resolved
	// on the far side of the gateway) through the gateway.
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// Store is what the supervisor needs from the database (*store.Store).
type Store interface {
	ListEgressGateways(ctx context.Context) ([]*store.EgressGateway, error)
	GetEgressGateway(ctx context.Context, id string) (*store.EgressGateway, error)
	SetEgressGatewayHealth(ctx context.Context, id string, h store.EgressGatewayHealth) error
}

// Errors of Ensure, Dialer and Restart.
var (
	ErrNotFound     = errors.New("egress gateway not found")
	ErrDisabled     = errors.New("egress gateway is disabled")
	ErrNotReady     = errors.New("egress gateway is not ready")
	ErrNotContainer = errors.New("only gluetun gateways have a container")
	ErrNoDocker     = errors.New("Docker is not available to run gluetun gateways")
)

// Timings.
const (
	reconcileEvery    = 30 * time.Second
	gluetunCheckEvery = 30 * time.Second
	proxyCheckEvery   = 60 * time.Second
	startingCheck     = 5 * time.Second  // check period while a gateway is starting
	ensureWait        = 60 * time.Second // Ensure waits this long for a healthy gateway
	startGrace        = 2 * time.Minute  // a gluetun not healthy this long after start is unhealthy
	publicIPEvery     = 10 * time.Minute // proxy gateways: public address refresh
)

// Supervisor keeps gluetun containers running and reports gateway health.
type Supervisor struct {
	cfg  Config
	st   Store
	rt   *runtime.Driver
	keys *auth.Keys
	log  *slog.Logger

	mu      sync.Mutex
	gws     map[string]*gateway
	pending map[string]bool // ids to reconcile; "" = all
	kick    chan struct{}
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// gateway is the supervisor's view of one gateway. op serializes Docker
// work and checks of the gateway; the other fields are guarded by
// Supervisor.mu.
type gateway struct {
	op sync.Mutex

	id, name, kind string
	enabled        bool
	hash           string // config the dialer was built from
	dialer         Dialer
	dns            string // gluetun DNS server, "" = none

	// gluetun
	containerID string
	networkID   string
	ip          string
	subnet      netip.Prefix
	startedAt   time.Time
	apiKey      string
	recreate    bool // Restart asked for a new container

	health      store.EgressGatewayHealth
	saved       store.EgressGatewayHealth // last written to the store
	nextCheck   time.Time
	checking    bool
	publicIPAt  time.Time
	everHealthy bool // since the container started
}

func New(cfg Config, st *store.Store, rt *runtime.Driver, keys *auth.Keys, log *slog.Logger) *Supervisor {
	var s Store
	if st != nil {
		s = st
	}
	return NewWithStore(cfg, s, rt, keys, log)
}

// NewWithStore is New with any Store (tests).
func NewWithStore(cfg Config, st Store, rt *runtime.Driver, keys *auth.Keys, log *slog.Logger) *Supervisor {
	if cfg.GluetunImage == "" {
		cfg.GluetunImage = DefaultGluetunImage
	}
	if cfg.ProxyHealthTarget == "" {
		cfg.ProxyHealthTarget = "cloudflare.com:443"
	}
	if cfg.PublicIPURLs == nil {
		cfg.PublicIPURLs = []string{"https://api.ipify.org", "https://ifconfig.co/ip", "https://ipinfo.io/ip"}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Supervisor{cfg: cfg, st: st, rt: rt, keys: keys, log: log.With("component", "egress-gateways"),
		gws: map[string]*gateway{}, pending: map[string]bool{}, kick: make(chan struct{}, 1)}
}

// Start runs the reconcile and health loops until ctx ends.
func (s *Supervisor) Start(ctx context.Context) {
	if s.st == nil {
		return
	}
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return
	}
	ctx, s.cancel = context.WithCancel(ctx)
	s.pending[""] = true
	s.mu.Unlock()
	s.signal()
	s.wg.Add(2)
	go s.reconcileLoop(ctx)
	go s.healthLoop(ctx)
}

// Shutdown stops the loops (gateway containers keep running).
func (s *Supervisor) Shutdown(ctx context.Context) {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Changed asks for an immediate reconcile of one gateway (after an API
// create, update, delete or restart).
func (s *Supervisor) Changed(id string) {
	s.mu.Lock()
	s.pending[id] = true
	s.mu.Unlock()
	s.signal()
}

func (s *Supervisor) signal() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Supervisor) reconcileLoop(ctx context.Context) {
	defer s.wg.Done()
	t := time.NewTicker(reconcileEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reconcileAll(ctx)
			continue
		case <-s.kick:
		}
		s.mu.Lock()
		ids := s.pending
		s.pending = map[string]bool{}
		s.mu.Unlock()
		if ids[""] {
			s.reconcileAll(ctx)
			continue
		}
		for id := range ids {
			s.reconcileID(ctx, id)
		}
	}
}

func (s *Supervisor) healthLoop(ctx context.Context) {
	defer s.wg.Done()
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		now := time.Now()
		var due []string
		s.mu.Lock()
		for id, g := range s.gws {
			if g.enabled && !g.checking && !now.Before(g.nextCheck) {
				g.checking = true
				due = append(due, id)
			}
		}
		s.mu.Unlock()
		for _, id := range due {
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				_, _ = s.check(cctx, id)
				cancel()
				s.mu.Lock()
				if g := s.gws[id]; g != nil {
					g.checking = false
				}
				s.mu.Unlock()
			}()
		}
	}
}

// state returns the gateway's entry, creating it.
func (s *Supervisor) state(id string) *gateway {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.gws[id]
	if g == nil {
		g = &gateway{id: id}
		s.gws[id] = g
	}
	return g
}

func (s *Supervisor) reconcileAll(ctx context.Context) {
	gs, err := s.st.ListEgressGateways(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("list egress gateways", "err", err)
		}
		return
	}
	want := map[string]*store.EgressGateway{}
	for _, g := range gs {
		want[g.ID] = g
	}
	s.mu.Lock()
	for id := range s.gws {
		if want[id] == nil {
			delete(s.gws, id)
		}
	}
	s.mu.Unlock()
	if s.rt != nil {
		s.removeOrphans(ctx, want)
	}
	for _, g := range gs {
		s.reconcile(ctx, g)
	}
}

func (s *Supervisor) reconcileID(ctx context.Context, id string) {
	g, err := s.st.GetEgressGateway(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.mu.Lock()
		delete(s.gws, id)
		s.mu.Unlock()
		if s.rt != nil {
			if err := s.removeGluetun(ctx, id); err != nil {
				s.log.Warn("remove gateway container", "gateway", id, "err", err)
			}
		}
		return
	}
	if err != nil {
		s.log.Warn("load egress gateway", "gateway", id, "err", err)
		return
	}
	s.reconcile(ctx, g)
}

// reconcile brings one gateway to its configuration: dialer built, gluetun
// container (re)created and running, or everything removed when disabled.
func (s *Supervisor) reconcile(ctx context.Context, g *store.EgressGateway) {
	st := s.state(g.ID)
	st.op.Lock()
	defer st.op.Unlock()
	s.reconcileLocked(ctx, st, g)
}

func (s *Supervisor) reconcileLocked(ctx context.Context, st *gateway, g *store.EgressGateway) {
	s.mu.Lock()
	st.name, st.kind, st.enabled = g.Name, g.Kind, g.Enabled
	s.mu.Unlock()
	if !g.Enabled {
		if g.Kind == store.EgressGluetun && s.rt != nil {
			if err := s.removeGluetun(ctx, g.ID); err != nil {
				s.log.Warn("remove disabled gateway container", "gateway", g.Name, "err", err)
			}
		}
		s.mu.Lock()
		st.dialer, st.dns, st.hash, st.containerID, st.networkID, st.ip = nil, "", "", "", "", ""
		s.mu.Unlock()
		s.setHealth(ctx, st, store.EgressGatewayHealth{Status: store.EgressStatusDisabled}, false)
		return
	}
	switch g.Kind {
	case store.EgressProxy:
		s.reconcileProxy(ctx, st, g)
	case store.EgressGluetun:
		s.reconcileGluetun(ctx, st, g)
	default:
		s.setHealth(ctx, st, store.EgressGatewayHealth{Status: store.EgressStatusError,
			Message: fmt.Sprintf("unknown gateway kind %q", g.Kind)}, false)
	}
}

func (s *Supervisor) reconcileProxy(ctx context.Context, st *gateway, g *store.EgressGateway) {
	d, hash, err := s.proxyDialer(g)
	if err != nil {
		s.mu.Lock()
		st.dialer, st.hash = nil, ""
		s.mu.Unlock()
		s.setHealth(ctx, st, store.EgressGatewayHealth{Status: store.EgressStatusError, Message: err.Error()}, false)
		return
	}
	s.mu.Lock()
	changed := st.hash != hash
	st.dialer, st.hash, st.dns = d, hash, ""
	if changed {
		st.nextCheck = time.Time{} // check the new configuration now
		st.publicIPAt = time.Time{}
		st.health.CheckedAt = time.Time{}
	}
	healthy := st.health.Status == store.EgressStatusHealthy
	s.mu.Unlock()
	if changed && !healthy {
		s.setHealth(ctx, st, store.EgressGatewayHealth{Status: store.EgressStatusStarting, Message: "checking the proxy"}, false)
	}
}

// setHealth records h (and writes it to the store when something changed or
// a check ran).
func (s *Supervisor) setHealth(ctx context.Context, st *gateway, h store.EgressGatewayHealth, checked bool) {
	s.mu.Lock()
	if h.PublicIP == "" && h.Status != store.EgressStatusDisabled {
		h.PublicIP = st.health.PublicIP
	}
	st.health = h
	write := checked || st.saved.Status != h.Status || st.saved.Message != h.Message || st.saved.PublicIP != h.PublicIP
	if write {
		st.saved = h
	}
	id := st.id
	s.mu.Unlock()
	if !write {
		return
	}
	if err := s.st.SetEgressGatewayHealth(context.WithoutCancel(ctx), id, h); err != nil {
		s.log.Warn("save egress gateway status", "gateway", id, "err", err)
	}
}

// Ensure makes sure the gateway is enabled and connected, starting its
// container if needed. Launches fail closed when it returns an error.
func (s *Supervisor) Ensure(ctx context.Context, id string) error {
	if s.st == nil {
		return ErrNotReady
	}
	g, err := s.st.GetEgressGateway(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if !g.Enabled {
		return fmt.Errorf("%w: %s", ErrDisabled, g.Name)
	}
	s.reconcile(ctx, g)
	if g.Kind == store.EgressProxy {
		// A proxy checked healthy recently, with this configuration
		// (reconcile forgets the check time when it changes), is used as is.
		st := s.state(id)
		s.mu.Lock()
		fresh := st.health.Status == store.EgressStatusHealthy && st.dialer != nil &&
			time.Since(st.health.CheckedAt) < proxyCheckEvery
		s.mu.Unlock()
		if fresh {
			return nil
		}
	}

	wait, cancel := context.WithTimeout(ctx, ensureWait)
	defer cancel()
	for {
		h, err := s.check(wait, id)
		if err == nil && h.Status == store.EgressStatusHealthy {
			return nil
		}
		msg := h.Message
		if err != nil {
			msg = err.Error()
		}
		// A proxy answers at once, and a gluetun container that cannot
		// run will not get better by waiting.
		if g.Kind == store.EgressProxy || h.Status == store.EgressStatusError || h.Status == store.EgressStatusDisabled {
			return fmt.Errorf("egress gateway %q is %s: %s", g.Name, h.Status, msg)
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return fmt.Errorf("egress gateway %q is not connected (%s: %s): %w", g.Name, h.Status, msg, ctx.Err())
			}
			return fmt.Errorf("egress gateway %q did not connect within %s (%s: %s)", g.Name, ensureWait, h.Status, msg)
		case <-time.After(time.Second):
		}
	}
}

// Dialer returns the dialer of a gateway.
func (s *Supervisor) Dialer(id string) (Dialer, error) {
	s.mu.Lock()
	st := s.gws[id]
	var d Dialer
	var enabled bool
	var name, msg string
	if st != nil {
		d, enabled, name, msg = st.dialer, st.enabled, st.name, st.health.Message
	}
	s.mu.Unlock()
	switch {
	case st == nil:
		s.Changed(id) // not loaded yet (manager just started): load it
		return nil, ErrNotReady
	case !enabled:
		return nil, fmt.Errorf("%w: %s", ErrDisabled, name)
	case d == nil:
		if msg == "" {
			return nil, fmt.Errorf("%w: %s", ErrNotReady, name)
		}
		return nil, fmt.Errorf("%w: %s: %s", ErrNotReady, name, msg)
	}
	return d, nil
}

// DNSServer is a DNS server (ip:port) that resolves through the gateway, or
// "" when the gateway has none (names are then resolved by the gateway's
// proxy).
func (s *Supervisor) DNSServer(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.gws[id]; st != nil && st.enabled {
		return st.dns
	}
	return ""
}

// Status returns the last known health of a gateway (ok false when the
// supervisor does not know it yet).
func (s *Supervisor) Status(id string) (store.EgressGatewayHealth, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.gws[id]
	if st == nil {
		return store.EgressGatewayHealth{}, false
	}
	return st.health, true
}

// Check runs a health check now (reconciling the gateway first) and
// returns its result; it is also written to the store.
func (s *Supervisor) Check(ctx context.Context, id string) (store.EgressGatewayHealth, error) {
	if s.st == nil {
		return store.EgressGatewayHealth{}, ErrNotReady
	}
	g, err := s.st.GetEgressGateway(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.EgressGatewayHealth{}, ErrNotFound
	}
	if err != nil {
		return store.EgressGatewayHealth{}, err
	}
	s.reconcile(ctx, g)
	if !g.Enabled {
		h, _ := s.Status(id)
		return h, nil
	}
	if g.Kind == store.EgressProxy {
		st := s.state(id)
		s.mu.Lock()
		st.publicIPAt = time.Time{} // refresh the public address too
		s.mu.Unlock()
	}
	return s.check(ctx, id)
}

// Restart recreates a gluetun gateway's container in the background.
// Sessions using the gateway lose their connections while it reconnects.
func (s *Supervisor) Restart(ctx context.Context, id string) error {
	if s.st == nil {
		return ErrNotReady
	}
	g, err := s.st.GetEgressGateway(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if g.Kind != store.EgressGluetun {
		return ErrNotContainer
	}
	if !g.Enabled {
		return fmt.Errorf("%w: %s", ErrDisabled, g.Name)
	}
	st := s.state(id)
	s.mu.Lock()
	st.recreate = true
	s.mu.Unlock()
	s.setHealth(ctx, st, store.EgressGatewayHealth{Status: store.EgressStatusStarting, Message: "restarting"}, false)
	// Not through Changed: Restart works even when the loops do not run.
	go func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		s.reconcileID(rctx, id)
	}()
	return nil
}

// check runs one health check of gateway id.
func (s *Supervisor) check(ctx context.Context, id string) (store.EgressGatewayHealth, error) {
	s.mu.Lock()
	st := s.gws[id]
	s.mu.Unlock()
	if st == nil {
		return store.EgressGatewayHealth{}, ErrNotReady
	}
	st.op.Lock()
	defer st.op.Unlock()
	s.mu.Lock()
	kind, enabled := st.kind, st.enabled
	s.mu.Unlock()
	if !enabled {
		s.mu.Lock()
		h := st.health
		st.nextCheck = time.Now().Add(reconcileEvery)
		s.mu.Unlock()
		return h, nil
	}
	var h store.EgressGatewayHealth
	var every time.Duration
	switch kind {
	case store.EgressProxy:
		h = s.checkProxy(ctx, st)
		every = proxyCheckEvery
	case store.EgressGluetun:
		h = s.checkGluetun(ctx, st)
		every = gluetunCheckEvery
	default:
		s.mu.Lock()
		h = st.health
		s.mu.Unlock()
		return h, nil
	}
	if ctx.Err() != nil {
		return h, ctx.Err()
	}
	h.CheckedAt = time.Now()
	if h.Status == store.EgressStatusStarting {
		every = startingCheck
	}
	s.mu.Lock()
	st.nextCheck = h.CheckedAt.Add(every)
	s.mu.Unlock()
	s.setHealth(ctx, st, h, true)
	s.mu.Lock()
	h = st.health
	s.mu.Unlock()
	return h, nil
}
