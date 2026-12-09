// Package egress controls what session traffic may reach and where it
// leaves the host: an HTTP(S) forward proxy and a DNS server that apply web
// filter policies, and egress gateways (gluetun VPN containers or upstream
// proxies) the proxy chains through. See
// docs/adr/0018-egress-proxy-and-web-filtering.md.
package egress

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"

	"webtopui/internal/auth"
	"webtopui/internal/egress/gateways"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Config is the egress part of the manager configuration.
type Config struct {
	Listen          string         // proxy listener, e.g. ":3128" ("" = disabled)
	DNSListen       string         // DNS listener (UDP and TCP), e.g. ":53" ("" = disabled)
	AllowedNetworks []netip.Prefix // private ranges sessions may reach (WEBTOPUI_EGRESS_ALLOWED_NETWORKS)
	Blocked         []netip.Prefix // never reachable through the proxy (session pool, …)
	DataDir         string         // inspection CA lives under DataDir/egress
	GluetunImage    string
}

// EventFunc records a session event (blocked requests, …).
type EventFunc func(sessionID, typ string, data map[string]any)

// Limits.
const (
	maxConnsPerSession = 512
	policyReload       = 30 * time.Second
	blockedEventEvery  = time.Minute
	allowedEventEvery  = 5 * time.Minute
	maxEventsPerMinute = 120 // per session, over all hosts
	catCacheSize       = 50000
	catCacheTTL        = 5 * time.Minute
)

// gatewayAPI is what the proxy needs from the gateway supervisor (tests
// replace it).
type gatewayAPI interface {
	Start(ctx context.Context)
	Shutdown(ctx context.Context)
	Ensure(ctx context.Context, id string) error
	Dialer(id string) (gateways.Dialer, error)
	DNSServer(id string) string
}

// backend is the part of the store the service uses (tests replace it).
type backend interface {
	ListWebFilters(ctx context.Context) ([]*store.WebFilter, error)
	GetWebFilter(ctx context.Context, id string) (*store.WebFilter, error)
	CategoriesOf(ctx context.Context, domains []string) (map[string][]string, error)
	ReplaceListCategories(ctx context.Context, only []string, info map[string]store.CategoryInfo,
		next func() (store.CategoryRow, bool, error)) (*store.ImportResult, error)
}

// resolver resolves upstream host names for direct sessions.
type resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Service is the egress proxy, DNS server and gateway supervisor.
type Service struct {
	cfg    Config
	st     *store.Store
	rt     *runtime.Driver
	keys   *auth.Keys
	log    *slog.Logger
	events EventFunc
	gw     *gateways.Supervisor

	gws      gatewayAPI
	db       backend
	resolver resolver
	guard    netGuard
	// upstreamRoots verifies upstream servers of inspected HTTPS (nil = system roots).
	upstreamRoots *x509.CertPool
	dnsUpstream   []string // the manager's resolvers (ip:port)
	cats          *catCache
	lookup        CategoryLookup
	rate          *eventLimiter

	caMu sync.Mutex
	ca   *authority

	mu     sync.RWMutex
	byAddr map[addrKey]*session
	byID   map[string]*session
	// resolve finds sessions registered by another replica (HA).
	resolve func(ctx context.Context, hostID string, addr netip.Addr) (*Registration, error)
	misses  map[addrKey]time.Time
	relayLn *chanListener

	polMu    sync.RWMutex
	policies map[string]*Policy
	reload   chan struct{}

	proxyLn  net.Listener
	proxySrv *http.Server
	dnsSrv   []*dns.Server
	dnsOn    atomic.Bool

	imp importer

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func New(cfg Config, st *store.Store, rt *runtime.Driver, keys *auth.Keys, log *slog.Logger) *Service {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{cfg: cfg, st: st, rt: rt, keys: keys, log: log, events: func(string, string, map[string]any) {},
		gw:       gateways.New(gateways.Config{GluetunImage: cfg.GluetunImage}, st, rt, keys, log),
		resolver: net.DefaultResolver,
		guard:    netGuard{blocked: cfg.Blocked, allowed: cfg.AllowedNetworks},
		cats:     newCatCache(catCacheSize, catCacheTTL),
		rate:     newEventLimiter(),
		byAddr:   map[addrKey]*session{},
		misses:   map[addrKey]time.Time{},
		byID:     map[string]*session{},
		policies: map[string]*Policy{},
		reload:   make(chan struct{}, 1),
		ctx:      ctx, cancel: cancel,
	}
	s.gws = s.gw
	if st != nil {
		s.db = st
	}
	s.lookup = s.cats.lookup(func(ctx context.Context, domains []string) (map[string][]string, error) {
		if s.db == nil {
			return map[string][]string{}, nil
		}
		return s.db.CategoriesOf(ctx, domains)
	})
	return s
}

// Gateways is the egress gateway supervisor (the API handlers use it).
func (s *Service) Gateways() *gateways.Supervisor { return s.gw }

// SetEventSink sets where session events go (call before Start).
func (s *Service) SetEventSink(fn EventFunc) {
	if fn == nil {
		fn = func(string, string, map[string]any) {}
	}
	s.events = fn
}

// Start opens the proxy and DNS listeners and starts the gateway supervisor.
// The proxy failing to listen is an error; the DNS server failing (port 53
// needs root or CAP_NET_BIND_SERVICE) only disables it.
func (s *Service) Start(ctx context.Context) error {
	if s.cfg.Listen != "" {
		if err := s.startProxy(); err != nil {
			return fmt.Errorf("egress proxy: %w", err)
		}
		s.log.Info("egress proxy listening", "addr", s.proxyLn.Addr().String())
	}
	if s.cfg.DNSListen != "" && s.cfg.Listen != "" {
		if err := s.startDNS(); err != nil {
			s.log.Warn("egress DNS server disabled", "addr", s.cfg.DNSListen, "err", err)
		} else {
			s.log.Info("egress DNS server listening", "addr", s.cfg.DNSListen, "upstream", s.dnsUpstream)
		}
	}
	if s.gws != nil {
		s.gws.Start(ctx)
	}
	s.wg.Add(1)
	go s.reloadLoop()
	return nil
}

// Shutdown closes the listeners.
func (s *Service) Shutdown(ctx context.Context) {
	s.cancel()
	if s.proxySrv != nil {
		_ = s.proxySrv.Shutdown(ctx)
	}
	for _, d := range s.dnsSrv {
		_ = d.ShutdownContext(ctx)
	}
	s.mu.Lock()
	for _, sess := range s.byID {
		sess.close()
	}
	s.mu.Unlock()
	if s.gws != nil {
		s.gws.Shutdown(ctx)
	}
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// ProxyAddr is the address the proxy listens on ("" when it does not).
func (s *Service) ProxyAddr() string {
	if s.proxyLn == nil {
		return ""
	}
	return s.proxyLn.Addr().String()
}

// DNSEnabled reports whether the DNS server runs.
func (s *Service) DNSEnabled() bool { return s.dnsOn.Load() }

// ---- registrations ----

// LocalHost is the host id of sessions on the manager's own Docker host.
const LocalHost = "local"

// addrKey is a session address on a Docker host (hosts reuse addresses).
type addrKey struct {
	host string
	addr netip.Addr
}

func keyOf(host string, a netip.Addr) addrKey {
	if host == "" {
		host = LocalHost
	}
	return addrKey{host: host, addr: a.Unmap()}
}

// Registration ties a session's source address to its policies.
type Registration struct {
	SessionID string
	UserID    string
	Username  string
	// HostID is the session's Docker host ("" = the local one).
	HostID    string
	Addr      netip.Addr
	FilterID  string
	GatewayID string
}

// session is a registered session and its proxy state.
type session struct {
	Registration
	svc *Service
	tr  *http.Transport

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
}

// Register lets a session's address use the proxy and DNS server. A
// registration replaces earlier ones of the same session or address.
func (s *Service) Register(r Registration) {
	r.Addr = r.Addr.Unmap()
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.byID[r.SessionID]; old != nil {
		if old.Registration == r {
			return
		}
		s.drop(old)
	}
	if old := s.byAddr[keyOf(r.HostID, r.Addr)]; old != nil {
		s.drop(old)
	}
	sess := &session{Registration: r, svc: s, conns: map[net.Conn]struct{}{}}
	sess.tr = s.newTransport(sess)
	s.byID[r.SessionID] = sess
	s.byAddr[keyOf(r.HostID, r.Addr)] = sess
	delete(s.misses, keyOf(r.HostID, r.Addr))
}

// Unregister forgets a session and closes its connections.
func (s *Service) Unregister(sessionID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.byID[sessionID]; old != nil {
		s.drop(old)
	}
}

func (s *Service) drop(old *session) {
	delete(s.byID, old.SessionID)
	if k := keyOf(old.HostID, old.Addr); s.byAddr[k] == old {
		delete(s.byAddr, k)
	}
	old.close()
}

// SetResolver lets the service find sessions it was not told about (they
// were launched by another manager replica): fn returns nil when the
// address is no controlled session.
func (s *Service) SetResolver(fn func(ctx context.Context, hostID string, addr netip.Addr) (*Registration, error)) {
	s.resolve = fn
}

// missTTL caches unknown addresses so a session without a filter cannot
// make every proxy connection hit the database.
const missTTL = 10 * time.Second

func (s *Service) sessionByAddr(a netip.Addr) *session { return s.sessionAt(LocalHost, a) }

// sessionAt returns the registered session at an address of a host.
func (s *Service) sessionAt(host string, a netip.Addr) *session {
	k := keyOf(host, a)
	s.mu.RLock()
	sess := s.byAddr[k]
	miss, missed := s.misses[k]
	s.mu.RUnlock()
	if sess != nil || s.resolve == nil || (missed && time.Since(miss) < missTTL) {
		return sess
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	r, err := s.resolve(ctx, k.host, k.addr)
	if err != nil || r == nil {
		s.mu.Lock()
		if len(s.misses) > 4096 {
			s.misses = map[addrKey]time.Time{}
		}
		s.misses[k] = time.Now()
		s.mu.Unlock()
		return nil
	}
	r.HostID, r.Addr = k.host, k.addr
	s.Register(*r)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.byAddr[k]
}

func (ss *session) track(c net.Conn) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.closed || len(ss.conns) >= maxConnsPerSession {
		return false
	}
	ss.conns[c] = struct{}{}
	return true
}

func (ss *session) untrack(c net.Conn) {
	ss.mu.Lock()
	delete(ss.conns, c)
	ss.mu.Unlock()
}

func (ss *session) isClosed() bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.closed
}

func (ss *session) close() {
	ss.mu.Lock()
	ss.closed = true
	conns := ss.conns
	ss.conns = map[net.Conn]struct{}{}
	ss.mu.Unlock()
	for c := range conns {
		_ = c.Close()
	}
	ss.tr.CloseIdleConnections()
}

// ---- policies ----

// Invalidate drops cached policies and categories after a change (the API
// calls it); running sessions apply the change to their next requests.
func (s *Service) Invalidate() {
	s.cats.purge()
	select {
	case s.reload <- struct{}{}:
	default:
	}
}

func (s *Service) reloadLoop() {
	defer s.wg.Done()
	t := time.NewTicker(policyReload)
	defer t.Stop()
	s.loadPolicies()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		case <-s.reload:
		}
		s.loadPolicies()
	}
}

func (s *Service) loadPolicies() {
	if s.db == nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
	defer cancel()
	fs, err := s.db.ListWebFilters(ctx)
	if err != nil {
		if s.ctx.Err() == nil {
			s.log.Warn("egress: load web filter policies", "err", err)
		}
		return
	}
	m := make(map[string]*Policy, len(fs))
	for _, f := range fs {
		m[f.ID] = Compile(f)
	}
	s.polMu.Lock()
	s.policies = m
	s.polMu.Unlock()
	// Upstream connections may have been checked against networks the
	// policies no longer allow.
	s.mu.RLock()
	for _, sess := range s.byID {
		sess.tr.CloseIdleConnections()
	}
	s.mu.RUnlock()
}

// denyAll stands in for a policy that cannot be loaded (fail closed).
var denyAll = Compile(&store.WebFilter{Name: "(unavailable)", DefaultAction: ActionDeny,
	BlockMessage: "The web filter policy of this session is unavailable."})

// policyOf is the policy of a session: nil without filtering, denyAll when
// it cannot be loaded.
func (s *Service) policyOf(ctx context.Context, sess *session) *Policy {
	if sess.FilterID == "" {
		return nil
	}
	s.polMu.RLock()
	p := s.policies[sess.FilterID]
	s.polMu.RUnlock()
	if p != nil {
		return p
	}
	if s.db == nil {
		return denyAll
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	f, err := s.db.GetWebFilter(ctx, sess.FilterID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			s.log.Warn("egress: load web filter policy", "id", sess.FilterID, "err", err)
		}
		return denyAll
	}
	p = Compile(f)
	s.polMu.Lock()
	s.policies[f.ID] = p
	s.polMu.Unlock()
	return p
}

func (s *Service) decide(ctx context.Context, p *Policy, host, path string, pathKnown bool) Decision {
	return p.Decide(ctx, host, path, pathKnown, s.lookup, false)
}

// Test is what policy f decides for target (a URL or a bare domain), with
// the categories of the host (the test endpoint of the API).
func (s *Service) Test(ctx context.Context, f *store.WebFilter, target string) (Decision, error) {
	return TestPolicy(ctx, f, target, s.lookup)
}

// TestPolicy is Service.Test without the category cache.
func TestPolicy(ctx context.Context, f *store.WebFilter, target string, lookup CategoryLookup) (Decision, error) {
	host, path, err := ParseTarget(target)
	if err != nil {
		return Decision{}, err
	}
	return Compile(f).Decide(ctx, host, path, true, lookup, true), nil
}

// ---- inspection CA ----

func (s *Service) authority() (*authority, error) {
	s.caMu.Lock()
	defer s.caMu.Unlock()
	if s.ca != nil {
		return s.ca, nil
	}
	dir := ""
	if s.cfg.DataDir != "" {
		dir = filepath.Join(s.cfg.DataDir, "egress")
	}
	ca, err := loadAuthority(dir)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		s.log.Warn("egress: no data directory; the HTTPS inspection CA is not persisted")
	}
	s.ca = ca
	return ca, nil
}

// CACertificate is the inspection CA certificate (PEM), created on first use.
func (s *Service) CACertificate() ([]byte, error) {
	ca, err := s.authority()
	if err != nil {
		return nil, err
	}
	return ca.certPEM, nil
}

// ---- events ----

// eventLimiter rate-limits session events per (session, host), and per
// session overall.
type eventLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
	win  map[string]*window
	now  func() time.Time
}

type window struct {
	start time.Time
	n     int
}

func newEventLimiter() *eventLimiter {
	return &eventLimiter{last: map[string]time.Time{}, win: map[string]*window{}, now: time.Now}
}

func (l *eventLimiter) allow(sessionID, kind, host string, every time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	key := sessionID + "\x00" + kind + "\x00" + host
	if t, ok := l.last[key]; ok && now.Sub(t) < every {
		return false
	}
	w := l.win[sessionID]
	if w == nil || now.Sub(w.start) >= time.Minute {
		w = &window{start: now}
		l.win[sessionID] = w
	}
	if w.n >= maxEventsPerMinute {
		return false
	}
	w.n++
	l.last[key] = now
	if len(l.last) > 20000 {
		for k, t := range l.last {
			if now.Sub(t) > allowedEventEvery {
				delete(l.last, k)
			}
		}
		for k, w := range l.win {
			if now.Sub(w.start) > time.Minute {
				delete(l.win, k)
			}
		}
	}
	return true
}

func (s *Service) blocked(sess *session, d Decision, url string) {
	if !s.rate.allow(sess.SessionID, "b", d.Host, blockedEventEvery) {
		return
	}
	data := map[string]any{"host": d.Host, "reason": d.Reason, "rule": d.Rule, "categories": d.Categories}
	if url != "" {
		data["url"] = url
	}
	s.emit(sess.SessionID, "web.blocked", data)
}

func (s *Service) allowed(sess *session, p *Policy, d Decision, url string) {
	if p == nil || !p.LogAllowed || !s.rate.allow(sess.SessionID, "a", d.Host, allowedEventEvery) {
		return
	}
	data := map[string]any{"host": d.Host}
	if url != "" {
		data["url"] = url
	}
	s.emit(sess.SessionID, "web.allowed", data)
}

func (s *Service) emit(sessionID, typ string, data map[string]any) {
	fn := s.events
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		fn(sessionID, typ, data)
	}()
}
