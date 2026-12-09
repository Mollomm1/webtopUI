// Package cluster turns several Docker hosts into one pool (ADR 0024–0030):
// the cluster CA and agent enrollment, the agent endpoint and its reverse
// tunnels, the host registry the session manager places sessions with,
// manager replicas with leader election and a message bus, image
// pre-pull, host metrics and autoscaling.
package cluster

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"webtopui/internal/agentproto"
	"webtopui/internal/auth"
	"webtopui/internal/docker"
	"webtopui/internal/hoststats"
	"webtopui/internal/pki"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
	"webtopui/internal/tunnel"
)

// ErrHostOffline means a host's agent has no tunnel to this replica.
var ErrHostOffline = errors.New("host is offline")

// Intervals.
const (
	heartbeatEvery  = 15 * time.Second
	hostOfflineSecs = 60 // a host whose last heartbeat is older is offline
	replicaEvery    = 5 * time.Second
	replicaMaxAge   = 30 * time.Second
)

// Options configure the cluster part of a manager replica.
type Options struct {
	ReplicaID string
	Hostname  string
	Version   string
	// AgentListen is the agent endpoint (":8444"); "" disables agents.
	AgentListen string
	// AgentAdvertise is the host:port agents dial to reach this replica
	// ("" = hostname and the listen port).
	AgentAdvertise string
	// LocalHostID names the manager's own Docker host (store.LocalHostID).
	LocalHostID   string
	LocalHostName string
	// Zone is the name or id of the replica's zone ("" = none).
	Zone string
	// Runtime is the template of remote hosts' drivers (instance id,
	// container prefix, session pool).
	Runtime runtime.Options
	// Relay are the ports agents open for session traffic.
	Relay     agentproto.Relay
	BindRoots []string
	// StorageRoot is where storage mounts are made on the local Docker
	// host (agents report their own).
	StorageRoot string
}

// Relays are the manager services agents relay session traffic to.
type Relays interface {
	// RelayProxy serves one egress proxy connection of a session container.
	RelayProxy(conn net.Conn, hostID string)
	// RelayWebhook serves one audit webhook connection.
	RelayWebhook(conn net.Conn, hostID string)
	// RelayDNS answers one DNS query.
	RelayDNS(ctx context.Context, hostID string, src net.Addr, msg []byte) ([]byte, error)
}

// Cluster is the cluster state of one manager replica.
type Cluster struct {
	opts Options
	st   *store.Store
	keys *auth.Keys
	log  *slog.Logger

	ca    *pki.CA
	caPEM []byte
	cert  atomic.Pointer[tls.Certificate]

	local      *runtime.Driver
	localStats *hoststats.Collector

	mu     sync.RWMutex
	agents map[string]*agentConn

	relays Relays
	zoneID *string

	leader     atomic.Bool
	leaderFns  []leaderLoop
	bus        *Bus
	onAgentUp  []func(hostID string)
	sched      atomic.Pointer[SchedulerSettings]
	autoscaler *autoscaler
	prepull    *prepuller

	hostsMu  sync.Mutex
	hostRows []*store.Host
	hostsAt  time.Time

	ln  net.Listener
	srv *http.Server

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type agentConn struct {
	hostID string
	client *tunnel.Client
	driver *runtime.Driver
	info   agentproto.Info
	since  time.Time
}

type leaderLoop struct {
	name  string
	every time.Duration
	fn    func(ctx context.Context)
}

// New prepares the cluster: it loads (or creates) the CA and registers the
// local Docker host when local is set.
func New(ctx context.Context, opts Options, st *store.Store, keys *auth.Keys, local *runtime.Driver, log *slog.Logger) (*Cluster, error) {
	if opts.LocalHostID == "" {
		opts.LocalHostID = store.LocalHostID
	}
	cctx, cancel := context.WithCancel(context.Background())
	c := &Cluster{opts: opts, st: st, keys: keys, log: log, local: local, agents: map[string]*agentConn{},
		ctx: cctx, cancel: cancel}
	c.bus = newBus(st, opts.ReplicaID, log)
	if err := c.loadCA(ctx); err != nil {
		cancel()
		return nil, fmt.Errorf("cluster CA: %w", err)
	}
	if local != nil {
		c.localStats = hoststats.New(local.Docker())
		name := opts.LocalHostName
		if name == "" {
			name = "local"
		}
		if _, err := st.EnsureLocalHost(ctx, opts.LocalHostID, name); err != nil {
			cancel()
			return nil, fmt.Errorf("register local host: %w", err)
		}
	}
	if opts.Zone != "" {
		zs, err := st.ListZones(ctx)
		if err != nil {
			cancel()
			return nil, err
		}
		for _, z := range zs {
			if z.ID == opts.Zone || strings.EqualFold(z.Name, opts.Zone) {
				id := z.ID
				c.zoneID = &id
			}
		}
		if c.zoneID == nil {
			log.Warn("replica zone not found; serving without a zone", "zone", opts.Zone)
		}
	}
	c.sched.Store(&SchedulerSettings{Strategy: StrategySpread})
	return c, nil
}

func (c *Cluster) loadCA(ctx context.Context) error {
	certPEM, keyEnc, err := c.st.ClusterCA(ctx)
	if errors.Is(err, store.ErrNotFound) {
		ca, keyPEM, err := pki.NewCA("webtopUI cluster " + c.opts.Runtime.InstanceID)
		if err != nil {
			return err
		}
		certPEM, keyEnc, err = c.st.InitClusterCA(ctx, string(ca.PEM), c.keys.Seal(keyPEM, []byte("cluster-ca")))
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	keyPEM, err := c.keys.Open(keyEnc, []byte("cluster-ca"))
	if err != nil {
		return fmt.Errorf("open CA key (was the secret key changed?): %w", err)
	}
	ca, err := pki.LoadCA([]byte(certPEM), keyPEM)
	if err != nil {
		return err
	}
	c.ca, c.caPEM = ca, []byte(certPEM)
	return nil
}

// SetRelays connects the services agents relay to (before Start).
func (c *Cluster) SetRelays(r Relays) { c.relays = r }

// ReplicaID is this replica's id.
func (c *Cluster) ReplicaID() string { return c.opts.ReplicaID }

// LocalHostID is the id of the manager's own Docker host.
func (c *Cluster) LocalHostID() string { return c.opts.LocalHostID }

// Local is the manager's own Docker host driver (nil without one).
func (c *Cluster) Local() *runtime.Driver { return c.local }

// ZoneID is the replica's zone (nil = none).
func (c *Cluster) ZoneID() *string { return c.zoneID }

// CAFingerprint is what join tokens pin.
func (c *Cluster) CAFingerprint() string { return c.ca.Fingerprint() }

// CAPEM is the cluster CA certificate.
func (c *Cluster) CAPEM() []byte { return c.caPEM }

// Bus is the replica message bus.
func (c *Cluster) Bus() *Bus { return c.bus }

// IsLeader reports whether this replica runs the leader-only loops.
func (c *Cluster) IsLeader() bool { return c.leader.Load() }

// OnLeader registers a loop that runs every interval while this replica
// is the leader (register before Start).
func (c *Cluster) OnLeader(name string, every time.Duration, fn func(ctx context.Context)) {
	c.leaderFns = append(c.leaderFns, leaderLoop{name: name, every: every, fn: fn})
}

// OnAgentUp registers a callback run when an agent's tunnel comes up.
func (c *Cluster) OnAgentUp(fn func(hostID string)) { c.onAgentUp = append(c.onAgentUp, fn) }

// Driver returns the driver of a host.
func (c *Cluster) Driver(hostID string) (*runtime.Driver, error) {
	if hostID == "" || hostID == c.opts.LocalHostID {
		if c.local == nil {
			return nil, fmt.Errorf("%w: this replica drives no local Docker host", ErrHostOffline)
		}
		return c.local, nil
	}
	c.mu.RLock()
	a := c.agents[hostID]
	c.mu.RUnlock()
	if a == nil {
		return nil, fmt.Errorf("%w (%s)", ErrHostOffline, hostID)
	}
	return a.driver, nil
}

// Drivers returns every reachable host's driver by host id.
func (c *Cluster) Drivers() map[string]*runtime.Driver {
	out := map[string]*runtime.Driver{}
	if c.local != nil {
		out[c.opts.LocalHostID] = c.local
	}
	c.mu.RLock()
	for id, a := range c.agents {
		out[id] = a.driver
	}
	c.mu.RUnlock()
	return out
}

// Connected reports whether a host is reachable from this replica.
func (c *Cluster) Connected(hostID string) bool {
	_, err := c.Driver(hostID)
	return err == nil
}

// Start opens the agent endpoint and starts the background loops.
func (c *Cluster) Start(ctx context.Context) error {
	if s, err := c.loadScheduler(ctx); err == nil {
		c.sched.Store(s)
	}
	if c.opts.AgentListen != "" {
		if err := c.listen(); err != nil {
			return fmt.Errorf("agent endpoint: %w", err)
		}
	}
	c.bus.start(c.ctx, &c.wg)
	c.bus.Handle(msgScheduler, func(Message) {
		if s, err := c.loadScheduler(c.ctx); err == nil {
			c.sched.Store(s)
		}
	})
	c.bus.Handle(msgHostsChanged, func(Message) { c.invalidateHosts() })
	c.bus.Handle(MsgResync, func(Message) {
		if s, err := c.loadScheduler(c.ctx); err == nil {
			c.sched.Store(s)
		}
		c.invalidateHosts()
	})
	c.bus.Handle(msgRevoke, func(m Message) { c.dropAgent(m.ID, "certificate revoked") })
	c.goLoop(replicaEvery, c.replicaHeartbeat)
	if c.local != nil {
		c.goLoop(heartbeatEvery, c.localHeartbeat)
		c.localHeartbeat(ctx)
	}
	c.wg.Add(1)
	go c.leaderElection()
	return nil
}

// Shutdown stops the loops, closes tunnels and removes the replica row.
func (c *Cluster) Shutdown(ctx context.Context) {
	c.cancel()
	if c.srv != nil {
		_ = c.srv.Shutdown(ctx)
	}
	c.mu.Lock()
	for _, a := range c.agents {
		_ = a.client.Close()
	}
	c.agents = map[string]*agentConn{}
	c.mu.Unlock()
	done := make(chan struct{})
	go func() { c.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	_ = c.st.RemoveReplica(context.WithoutCancel(ctx), c.opts.ReplicaID)
}

func (c *Cluster) goLoop(every time.Duration, fn func(ctx context.Context)) {
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-t.C:
				ctx, cancel := context.WithTimeout(c.ctx, every+30*time.Second)
				fn(ctx)
				cancel()
			}
		}
	}()
}

// localHeartbeat records the local Docker host's status.
func (c *Cluster) localHeartbeat(ctx context.Context) {
	s := c.localStats.Collect(ctx)
	if err := c.st.HostHeartbeat(ctx, c.opts.LocalHostID, s, c.opts.Version, ""); err != nil {
		c.log.Debug("local host heartbeat", "err", err)
	}
}

// InvalidateImages makes the next status of a host list images again.
func (c *Cluster) InvalidateImages(hostID string) {
	if (hostID == "" || hostID == c.opts.LocalHostID) && c.localStats != nil {
		c.localStats.InvalidateImages()
	}
}

// ---- host view ----

// Host is a Docker host as the scheduler and the admin console see it.
type Host struct {
	*store.Host
	Stats hoststats.Status `json:"stats"`
	// Online: heartbeat within hostOfflineSecs; Connected: reachable from this replica.
	Online    bool `json:"online"`
	Connected bool `json:"connected"`
}

// Online reports whether a host sent a heartbeat recently (and is not revoked).
func Online(r *store.Host) bool {
	return r.LastSeenAt != nil && time.Since(*r.LastSeenAt) < hostOfflineSecs*time.Second && !r.Revoked
}

// Hosts lists every host (cached a few seconds).
func (c *Cluster) Hosts(ctx context.Context) ([]*Host, error) {
	rows, err := c.hostRowsCached(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*Host, 0, len(rows))
	for _, r := range rows {
		h := &Host{Host: r}
		if len(r.Status) > 0 {
			_ = json.Unmarshal(r.Status, &h.Stats)
		}
		h.Online = Online(r)
		h.Connected = c.Connected(r.ID)
		out = append(out, h)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Kind == "local" && out[j].Kind != "local" })
	return out, nil
}

func (c *Cluster) hostRowsCached(ctx context.Context) ([]*store.Host, error) {
	c.hostsMu.Lock()
	defer c.hostsMu.Unlock()
	if c.hostRows != nil && time.Since(c.hostsAt) < 3*time.Second {
		return c.hostRows, nil
	}
	rows, err := c.st.ListHosts(ctx)
	if err != nil {
		return nil, err
	}
	c.hostRows, c.hostsAt = rows, time.Now()
	return rows, nil
}

func (c *Cluster) invalidateHosts() {
	c.hostsMu.Lock()
	c.hostRows = nil
	c.hostsMu.Unlock()
}

// HostsChanged tells every replica that host settings changed.
func (c *Cluster) HostsChanged() {
	c.invalidateHosts()
	c.bus.Publish(Message{Kind: msgHostsChanged})
}

// RevokeHost revokes an agent and closes its tunnels on every replica.
func (c *Cluster) RevokeHost(ctx context.Context, id string) error {
	if err := c.st.RevokeHost(ctx, id); err != nil {
		return err
	}
	c.dropAgent(id, "certificate revoked")
	c.bus.Publish(Message{Kind: msgRevoke, ID: id})
	c.HostsChanged()
	return nil
}

func (c *Cluster) dropAgent(id, why string) {
	c.mu.Lock()
	a := c.agents[id]
	delete(c.agents, id)
	c.mu.Unlock()
	if a != nil {
		c.log.Info("agent tunnel closed", "host", id, "reason", why)
		_ = a.client.Close()
	}
}

// ---- agents ----

// attach registers an agent's tunnel: it builds a Docker client and a
// session driver that work through it.
func (c *Cluster) attach(ctx context.Context, hostID string, client *tunnel.Client) error {
	hc := client.HTTPClient()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://agent.tunnel"+agentproto.PathInfo, nil)
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("agent info: %w", err)
	}
	var info agentproto.Info
	err = json.NewDecoder(resp.Body).Decode(&info)
	resp.Body.Close()
	if err != nil {
		return fmt.Errorf("agent info: %w", err)
	}
	if info.HostID != "" && info.HostID != hostID {
		return fmt.Errorf("agent reports host %q, certificate says %q", info.HostID, hostID)
	}
	dc, err := docker.NewWithTransport(ctx, client, "http://agent.tunnel"+agentproto.PathDocker)
	if err != nil {
		return err
	}
	opts := c.opts.Runtime
	opts.HostID = hostID
	opts.Remote = true
	opts.SelfContainer = info.SelfContainer
	opts.Dial = client.Dial
	drv, err := runtime.New(ctx, dc, opts, c.log.With("host", hostID))
	if err != nil {
		return err
	}
	a := &agentConn{hostID: hostID, client: client, driver: drv, info: info, since: time.Now()}
	c.mu.Lock()
	old := c.agents[hostID]
	c.agents[hostID] = a
	c.mu.Unlock()
	if old != nil {
		_ = old.client.Close()
	}
	c.log.Info("agent connected", "host", hostID, "peer", client.Peer, "version", info.Version)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		select {
		case <-client.Done():
		case <-c.ctx.Done():
			return
		}
		c.mu.Lock()
		if c.agents[hostID] == a {
			delete(c.agents, hostID)
		}
		c.mu.Unlock()
		c.log.Warn("agent disconnected", "host", hostID, "err", client.Err())
	}()
	for _, fn := range c.onAgentUp {
		go fn(hostID)
	}
	return nil
}

// StorageRoot is the directory storage mounts are made under on a host
// ("" when the host is not connected).
func (c *Cluster) StorageRoot(hostID string) string {
	if hostID == c.opts.LocalHostID && c.local != nil {
		return c.opts.StorageRoot
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if a := c.agents[hostID]; a != nil {
		return a.info.StorageRoot
	}
	return ""
}

// serverCert returns this replica's agent endpoint certificate, renewing it
// when less than a third of its lifetime is left.
func (c *Cluster) serverCert() (*tls.Certificate, error) {
	if cur := c.cert.Load(); cur != nil && cur.Leaf != nil && time.Until(cur.Leaf.NotAfter) > pki.ManagerLifetime/3 {
		return cur, nil
	}
	var dns []string
	var ips []net.IP
	add := func(h string) {
		if h == "" {
			return
		}
		if ip := net.ParseIP(h); ip != nil {
			ips = append(ips, ip)
		} else {
			dns = append(dns, h)
		}
	}
	add(c.opts.Hostname)
	if h, _, err := net.SplitHostPort(c.opts.AgentAdvertise); err == nil {
		add(h)
	}
	cert, err := c.ca.ServerCertificate(c.opts.ReplicaID, dns, ips)
	if err != nil {
		return nil, err
	}
	c.cert.Store(&cert)
	return &cert, nil
}

// TLSConfig is the agent endpoint's TLS configuration.
func (c *Cluster) TLSConfig() *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS13,
		GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return c.serverCert()
		},
		ClientAuth: tls.VerifyClientCertIfGiven,
		ClientCAs:  c.ca.Pool(),
		NextProtos: []string{"h2", "http/1.1"},
	}
}

func (c *Cluster) listen() error {
	if _, err := c.serverCert(); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", c.opts.AgentListen)
	if err != nil {
		return err
	}
	c.ln = tls.NewListener(ln, c.TLSConfig())
	c.srv = &http.Server{
		Handler:           c.handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(c.log.Handler(), slog.LevelDebug),
		Protocols:         new(http.Protocols),
	}
	c.srv.Protocols.SetHTTP1(true)
	c.srv.Protocols.SetHTTP2(true)
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		if err := c.srv.Serve(c.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			c.log.Error("agent endpoint stopped", "err", err)
		}
	}()
	c.log.Info("agent endpoint listening", "addr", ln.Addr().String(), "advertise", c.advertise(), "replica", c.opts.ReplicaID)
	return nil
}

// advertise is the address agents use for this replica.
func (c *Cluster) advertise() string {
	if c.opts.AgentAdvertise != "" {
		return c.opts.AgentAdvertise
	}
	if c.opts.AgentListen == "" {
		return ""
	}
	_, port, _ := net.SplitHostPort(c.opts.AgentListen)
	if c.ln != nil {
		_, port, _ = net.SplitHostPort(c.ln.Addr().String())
	}
	return net.JoinHostPort(c.opts.Hostname, port)
}

// AgentAddr is the address agents use for this replica ("" = no endpoint).
func (c *Cluster) AgentAddr() string { return c.advertise() }
