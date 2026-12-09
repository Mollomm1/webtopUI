// Package agent is webtopui-agent: it runs on a Docker host, enrolls with
// a join token, keeps a reverse tunnel to every manager replica and lets
// them drive the host's Docker daemon (through an allowlist) and reach its
// session containers. It relays the sessions' egress proxy, DNS and audit
// webhook traffic to the manager and reports the host's capacity in
// heartbeats (ADR 0024).
package agent

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"webtopui/internal/agentproto"
	"webtopui/internal/docker"
	"webtopui/internal/hoststats"
	"webtopui/internal/pki"
	"webtopui/internal/runtime"
	"webtopui/internal/tunnel"
)

// Config configures the agent (environment WEBTOPUI_AGENT_*).
type Config struct {
	// Manager is a manager replica's agent endpoint, host:port.
	Manager string
	// JoinToken enrolls the agent the first time (wtj1.…).
	JoinToken string
	// Name is the host's name in the admin console (default: hostname).
	Name string
	// StateDir keeps the agent's identity (key, certificate, CA).
	StateDir   string
	DockerHost string
	// InstanceID is the cloud instance id (autoscaling).
	InstanceID string
	// StorageRoot is the host directory storage mounts are made under; it
	// must be on a shared mount (default /run/webtopui/storage).
	StorageRoot string
	// SelfContainer is the agent's own container ("" = detect).
	SelfContainer string
	Version       string
}

// ConfigFromEnv reads the agent configuration from the environment.
func ConfigFromEnv(version string) Config {
	c := Config{
		Manager:       os.Getenv("WEBTOPUI_AGENT_MANAGER"),
		JoinToken:     os.Getenv("WEBTOPUI_AGENT_JOIN_TOKEN"),
		Name:          os.Getenv("WEBTOPUI_AGENT_NAME"),
		StateDir:      os.Getenv("WEBTOPUI_AGENT_STATE_DIR"),
		DockerHost:    os.Getenv("WEBTOPUI_AGENT_DOCKER_HOST"),
		InstanceID:    os.Getenv("WEBTOPUI_AGENT_INSTANCE_ID"),
		StorageRoot:   os.Getenv("WEBTOPUI_AGENT_STORAGE_ROOT"),
		SelfContainer: os.Getenv("WEBTOPUI_AGENT_SELF_CONTAINER"),
		Version:       version,
	}
	if c.StateDir == "" {
		c.StateDir = "/data"
	}
	if c.DockerHost == "" {
		c.DockerHost = "unix:///var/run/docker.sock"
	}
	if c.StorageRoot == "" {
		c.StorageRoot = "/run/webtopui/storage"
	}
	if c.Name == "" {
		c.Name, _ = os.Hostname()
	}
	return c
}

// Agent is a running agent.
type Agent struct {
	cfg   Config
	log   *slog.Logger
	dc    *docker.Client
	stats *hoststats.Collector
	self  string

	hostID string
	key    []byte
	tlsMu  sync.RWMutex
	cert   tls.Certificate
	roots  *x509.CertPool

	confMu  sync.RWMutex
	conf    agentproto.Config
	confSet chan struct{}

	tunMu   sync.Mutex
	tunnels map[string]*tunnelState // replica addr → state

	proxy *dockerProxy
	relay *relays
	h2    *http.Client
}

type tunnelState struct {
	id     string
	cancel context.CancelFunc
	up     bool
}

// New prepares an agent: it connects to Docker and loads or creates its identity.
func New(ctx context.Context, cfg Config, log *slog.Logger) (*Agent, error) {
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		return nil, err
	}
	dc, err := docker.New(ctx, cfg.DockerHost)
	if err != nil {
		return nil, err
	}
	a := &Agent{cfg: cfg, log: log, dc: dc, stats: hoststats.New(dc), tunnels: map[string]*tunnelState{},
		confSet: make(chan struct{})}
	a.self = cfg.SelfContainer
	if a.self == "" {
		drv, err := runtime.New(ctx, dc, runtime.Options{}, slog.New(slog.DiscardHandler))
		if err != nil {
			return nil, err
		}
		a.self = drv.Self()
	}
	a.proxy = newDockerProxy(func(ctx context.Context) (net.Conn, error) {
		return dialDocker(ctx, cfg.DockerHost)
	}, a.policy)
	a.relay = &relays{a: a}
	if err := a.loadIdentity(); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if err := a.enroll(ctx); err != nil {
			return nil, err
		}
	}
	return a, nil
}

func dialDocker(ctx context.Context, host string) (net.Conn, error) {
	var d net.Dialer
	if s, ok := strings.CutPrefix(host, "unix://"); ok {
		return d.DialContext(ctx, "unix", s)
	}
	h := strings.TrimPrefix(strings.TrimPrefix(host, "tcp://"), "http://")
	return d.DialContext(ctx, "tcp", h)
}

func (a *Agent) policy() policy {
	a.confMu.RLock()
	defer a.confMu.RUnlock()
	return policy{bindRoots: append([]string{a.cfg.StorageRoot}, a.conf.BindRoots...), self: a.self}
}

// ---- identity ----

func (a *Agent) path(name string) string { return filepath.Join(a.cfg.StateDir, name) }

func (a *Agent) loadIdentity() error {
	id, err := os.ReadFile(a.path("host_id"))
	if err != nil {
		return err
	}
	key, err := os.ReadFile(a.path("key.pem"))
	if err != nil {
		return err
	}
	certPEM, err := os.ReadFile(a.path("cert.pem"))
	if err != nil {
		return err
	}
	caPEM, err := os.ReadFile(a.path("ca.pem"))
	if err != nil {
		return err
	}
	if err := a.setIdentity(strings.TrimSpace(string(id)), key, certPEM, caPEM); err != nil {
		return err
	}
	if b, err := os.ReadFile(a.path("config.json")); err == nil {
		var c agentproto.Config
		if json.Unmarshal(b, &c) == nil {
			a.setConfig(c)
		}
	}
	return nil
}

func (a *Agent) setIdentity(hostID string, key, certPEM, caPEM []byte) error {
	cert, err := tls.X509KeyPair(certPEM, key)
	if err != nil {
		return fmt.Errorf("agent identity: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return errors.New("agent identity: bad CA certificate")
	}
	a.tlsMu.Lock()
	a.hostID, a.key, a.cert, a.roots = hostID, key, cert, roots
	a.tlsMu.Unlock()
	a.h2 = &http.Client{Timeout: 30 * time.Second, Transport: a.newH2Transport()}
	return nil
}

func (a *Agent) tlsConfig(protos []string) *tls.Config {
	a.tlsMu.RLock()
	defer a.tlsMu.RUnlock()
	cfg := pki.ManagerTLS(a.cert, a.roots, protos)
	// Renewal swaps the certificate under live transports.
	cfg.Certificates = nil
	cfg.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		a.tlsMu.RLock()
		defer a.tlsMu.RUnlock()
		c := a.cert
		return &c, nil
	}
	return cfg
}

func (a *Agent) newH2Transport() *http.Transport {
	tr := &http.Transport{TLSClientConfig: a.tlsConfig([]string{"h2"}), ForceAttemptHTTP2: true,
		MaxIdleConnsPerHost: 4, IdleConnTimeout: 90 * time.Second, Proxy: nil}
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetHTTP2(true)
	return tr
}

// enroll trades the join token for a certificate. The manager's chain is
// checked against the CA fingerprint in the token.
func (a *Agent) enroll(ctx context.Context) error {
	if a.cfg.JoinToken == "" || a.cfg.Manager == "" {
		return errors.New("not enrolled: set WEBTOPUI_AGENT_MANAGER and WEBTOPUI_AGENT_JOIN_TOKEN")
	}
	tok, err := pki.ParseJoinToken(a.cfg.JoinToken)
	if err != nil {
		return err
	}
	key, csr, err := pki.NewKeyAndCSR(a.cfg.Name)
	if err != nil {
		return err
	}
	tr := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // checked against the pinned CA below
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			_, err := pki.VerifyPinned(raw, tok.CAFingerprint)
			return err
		},
	}}
	hc := &http.Client{Transport: tr, Timeout: 60 * time.Second}
	body, _ := json.Marshal(agentproto.EnrollRequest{TokenID: tok.ID, Secret: tok.Secret, Name: a.cfg.Name,
		CSR: string(csr), InstanceID: a.cfg.InstanceID, Status: a.stats.Collect(ctx), Version: a.cfg.Version})
	var resp agentproto.EnrollResponse
	if err := postJSON(ctx, hc, "https://"+a.cfg.Manager+agentproto.PathEnroll, body, &resp); err != nil {
		return fmt.Errorf("enroll: %w", err)
	}
	for name, data := range map[string][]byte{"key.pem": key, "cert.pem": []byte(resp.Cert), "ca.pem": []byte(resp.CA),
		"host_id": []byte(resp.HostID + "\n")} {
		if err := writeFile(a.path(name), data); err != nil {
			return err
		}
	}
	if err := a.setIdentity(resp.HostID, key, []byte(resp.Cert), []byte(resp.CA)); err != nil {
		return err
	}
	a.setConfig(resp.Config)
	a.log.Info("enrolled", "host", resp.HostID, "manager", a.cfg.Manager)
	return nil
}

func writeFile(p string, data []byte) error {
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func postJSON(ctx context.Context, hc *http.Client, url string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if json.Unmarshal(b, &e) == nil && e.Error != "" {
			return fmt.Errorf("%s (HTTP %d)", e.Error, resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (a *Agent) setConfig(c agentproto.Config) {
	a.confMu.Lock()
	first := len(a.conf.Replicas) == 0 && a.conf.SessionPool == ""
	a.conf = c
	a.confMu.Unlock()
	if b, err := json.Marshal(c); err == nil {
		_ = writeFile(a.path("config.json"), b)
	}
	if first {
		select {
		case <-a.confSet:
		default:
			close(a.confSet)
		}
	}
}

func (a *Agent) config() agentproto.Config {
	a.confMu.RLock()
	defer a.confMu.RUnlock()
	return a.conf
}

// HostID is the agent's host id.
func (a *Agent) HostID() string { return a.hostID }

// ---- run ----

// Run serves until ctx ends.
func (a *Agent) Run(ctx context.Context) error {
	if a.cfg.Manager != "" {
		// The configured endpoint stays a fallback when the replica list is empty.
		a.confMu.Lock()
		if len(a.conf.Replicas) == 0 {
			a.conf.Replicas = []agentproto.Replica{{ID: "configured", Addr: a.cfg.Manager}}
		}
		a.confMu.Unlock()
	}
	a.syncTunnels(ctx)
	a.relay.start(ctx)
	t := time.NewTicker(heartbeatInterval(a.config()))
	defer t.Stop()
	a.heartbeat(ctx)
	for {
		select {
		case <-ctx.Done():
			a.relay.stop()
			return nil
		case <-t.C:
			a.heartbeat(ctx)
			t.Reset(heartbeatInterval(a.config()))
		}
	}
}

func heartbeatInterval(c agentproto.Config) time.Duration {
	if c.HeartbeatSeconds >= 5 {
		return time.Duration(c.HeartbeatSeconds) * time.Second
	}
	return 15 * time.Second
}

// heartbeat reports the host's status to one replica and takes the new
// configuration (replica list, relay ports); it renews the certificate when
// asked to.
func (a *Agent) heartbeat(ctx context.Context) {
	hb := agentproto.Heartbeat{Status: a.stats.Collect(ctx), SelfContainer: a.self, Version: a.cfg.Version}
	a.tunMu.Lock()
	for _, t := range a.tunnels {
		if t.up {
			hb.Tunnels = append(hb.Tunnels, t.id)
		}
	}
	a.tunMu.Unlock()
	body, _ := json.Marshal(hb)
	var resp agentproto.HeartbeatResponse
	var err error
	for _, addr := range a.replicaAddrs() {
		hctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err = postJSON(hctx, a.h2, "https://"+addr+agentproto.PathHeartbeat, body, &resp)
		cancel()
		if err == nil {
			break
		}
	}
	if err != nil {
		a.log.Warn("heartbeat failed", "err", err)
		return
	}
	// The container health check reads this file's age (Healthcheck).
	_ = os.WriteFile(a.path(healthFile), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600)
	if len(resp.Config.Replicas) > 0 {
		old := a.config()
		a.setConfig(resp.Config)
		if !sameRelay(old.Relay, resp.Config.Relay) {
			a.relay.restart(ctx)
		}
		a.syncTunnels(ctx)
	}
	if resp.Renew {
		if err := a.renew(ctx); err != nil {
			a.log.Warn("certificate renewal failed", "err", err)
		}
	}
}

func sameRelay(a, b agentproto.Relay) bool { return a == b }

func (a *Agent) replicaAddrs() []string {
	c := a.config()
	out := make([]string, 0, len(c.Replicas)+1)
	a.tunMu.Lock()
	for _, r := range c.Replicas {
		if t := a.tunnels[r.Addr]; t != nil && t.up {
			out = append(out, r.Addr)
		}
	}
	a.tunMu.Unlock()
	for _, r := range c.Replicas {
		out = appendUnique(out, r.Addr)
	}
	if a.cfg.Manager != "" {
		out = appendUnique(out, a.cfg.Manager)
	}
	return out
}

func appendUnique(xs []string, x string) []string {
	for _, v := range xs {
		if v == x {
			return xs
		}
	}
	return append(xs, x)
}

func (a *Agent) renew(ctx context.Context) error {
	csr, err := pki.CSRFor(a.key, a.cfg.Name)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(agentproto.RenewRequest{CSR: string(csr)})
	var resp agentproto.RenewResponse
	var lastErr error
	for _, addr := range a.replicaAddrs() {
		if lastErr = postJSON(ctx, a.h2, "https://"+addr+agentproto.PathRenew, body, &resp); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return lastErr
	}
	if err := writeFile(a.path("cert.pem"), []byte(resp.Cert)); err != nil {
		return err
	}
	caPEM, _ := os.ReadFile(a.path("ca.pem"))
	if err := a.setIdentity(a.hostID, a.key, []byte(resp.Cert), caPEM); err != nil {
		return err
	}
	a.log.Info("certificate renewed", "not_after", resp.NotAfter)
	// Tunnels reconnect with the new certificate.
	a.tunMu.Lock()
	for addr, t := range a.tunnels {
		t.cancel()
		delete(a.tunnels, addr)
	}
	a.tunMu.Unlock()
	a.syncTunnels(ctx)
	return nil
}

// ---- tunnels ----

// syncTunnels keeps one tunnel per replica in the configuration.
func (a *Agent) syncTunnels(ctx context.Context) {
	c := a.config()
	want := map[string]string{}
	for _, r := range c.Replicas {
		want[r.Addr] = r.ID
	}
	a.tunMu.Lock()
	defer a.tunMu.Unlock()
	for addr, t := range a.tunnels {
		if _, ok := want[addr]; !ok {
			t.cancel()
			delete(a.tunnels, addr)
		}
	}
	addrs := make([]string, 0, len(want))
	for addr := range want {
		addrs = append(addrs, addr)
	}
	sort.Strings(addrs)
	for _, addr := range addrs {
		if a.tunnels[addr] != nil {
			continue
		}
		tctx, cancel := context.WithCancel(ctx)
		t := &tunnelState{id: want[addr], cancel: cancel}
		a.tunnels[addr] = t
		go a.keepTunnel(tctx, addr, t)
	}
}

func (a *Agent) keepTunnel(ctx context.Context, addr string, t *tunnelState) {
	backoff := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := a.serveTunnel(ctx, addr, t)
		a.tunMu.Lock()
		t.up = false
		a.tunMu.Unlock()
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		a.log.Warn("tunnel down; reconnecting", "replica", addr, "err", err, "in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff + time.Duration(rand.Int64N(int64(backoff/2)+1))):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (a *Agent) serveTunnel(ctx context.Context, addr string, t *tunnelState) error {
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	d := tls.Dialer{Config: a.tlsConfig([]string{"http/1.1"}), NetDialer: &net.Dialer{KeepAlive: 30 * time.Second}}
	conn, err := d.DialContext(dctx, "tcp", addr)
	if err != nil {
		cancel()
		return err
	}
	hdr := http.Header{}
	hdr.Set(agentproto.HeaderAgentVersion, a.cfg.Version)
	r, err := tunnel.DialUpgrade(dctx, conn, addr, hdr)
	cancel()
	if err != nil {
		_ = conn.Close()
		return err
	}
	a.tunMu.Lock()
	t.up = true
	a.tunMu.Unlock()
	a.log.Info("tunnel up", "replica", addr)
	return tunnel.Serve(ctx, conn, r, a.handler())
}

// handler serves the manager's requests through a tunnel.
func (a *Agent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+agentproto.PathInfo, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(agentproto.Info{HostID: a.hostID, Version: a.cfg.Version,
			SelfContainer: a.self, StorageRoot: a.cfg.StorageRoot})
	})
	mux.Handle(agentproto.PathDocker+"/", a.proxy)
	mux.HandleFunc("POST "+agentproto.PathDial, a.handleDial)
	return mux
}

// handleDial opens a TCP connection to a session container (an address in
// the session pool) and joins it with the request stream.
func (a *Agent) handleDial(w http.ResponseWriter, r *http.Request) {
	network, addr := r.URL.Query().Get("network"), r.URL.Query().Get("addr")
	if network == "" {
		network = "tcp"
	}
	ap, err := netip.ParseAddrPort(addr)
	pool, perr := netip.ParsePrefix(a.config().SessionPool)
	if network != "tcp" || err != nil || perr != nil || !pool.Contains(ap.Addr()) {
		http.Error(w, "only session containers may be dialed", http.StatusForbidden)
		return
	}
	var d net.Dialer
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	up, err := d.DialContext(ctx, "tcp", addr)
	cancel()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	conn, done := tunnel.AcceptStream(w, r, up.LocalAddr(), up.RemoteAddr())
	go tunnel.Join(conn, up)
	<-done
}
