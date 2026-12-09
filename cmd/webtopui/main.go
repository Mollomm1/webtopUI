// Command webtopui is the webtopUI manager: API, gateway, session lifecycle
// and the embedded dashboard, in one binary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"webtopui/internal/agent"
	"webtopui/internal/agentproto"
	"webtopui/internal/api"
	"webtopui/internal/auth"
	"webtopui/internal/catalog"
	"webtopui/internal/cluster"
	"webtopui/internal/config"
	"webtopui/internal/db"
	"webtopui/internal/docker"
	"webtopui/internal/egress"
	"webtopui/internal/gateway"
	"webtopui/internal/recordings"
	"webtopui/internal/runtime"
	"webtopui/internal/server"
	"webtopui/internal/sessions"
	"webtopui/internal/siem"
	"webtopui/internal/store"
	"webtopui/web"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	// "webtopui agent" (or a binary named webtopui-agent) runs the Docker
	// host agent (ADR 0024); autoscaled hosts start the image this way.
	if filepath.Base(os.Args[0]) == "webtopui-agent" {
		os.Exit(agent.Main(version, os.Args[1:]))
	}
	if len(os.Args) > 1 && (os.Args[1] == "agent" || os.Args[1] == "webtopui-agent") {
		os.Exit(agent.Main(version, os.Args[2:]))
	}
	configPath := flag.String("config", envOr("WEBTOPUI_CONFIG", "/etc/webtopui/config.yaml"), "config file (optional)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	healthcheck := flag.Bool("healthcheck", false, "probe /healthz of a running manager and exit (for container health checks)")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *healthcheck {
		os.Exit(runHealthcheck())
	}
	if err := run(*configPath); err != nil {
		fmt.Fprintln(os.Stderr, "webtopui:", err)
		os.Exit(1)
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func newLogger(c config.LogConfig) *slog.Logger {
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(c.Level))
	opts := &slog.HandlerOptions{Level: lvl}
	if c.Format == "json" {
		return slog.New(slog.NewJSONHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, opts))
}

func run(configPath string) error {
	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}
	log := newLogger(cfg.Log)
	log.Info("starting webtopUI", "version", version, "public_url", cfg.PublicOrigin(), "routing", cfg.Routing.Mode,
		"tls", cfg.TLS.Mode, "ui_embedded", web.Embedded)
	if cfg.Routing.Mode == config.RoutingSubdomain {
		log.Info("sessions are served on their own origins", "pattern", cfg.SessionOrigin("<id>"))
	} else {
		log.Warn("path routing: sessions share the dashboard origin (reduced isolation, see docs/install.md)")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	master, err := auth.LoadOrCreateSecret(cfg.SecretKey, cfg.DataDir)
	if err != nil {
		return err
	}
	keys, err := auth.NewKeys(master)
	if err != nil {
		return err
	}

	pool, err := db.Open(ctx, cfg.DatabaseURL, 60*time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()
	st := store.New(pool)

	rtOpts := runtime.Options{
		InstanceID:      cfg.Docker.InstanceID,
		ContainerPrefix: cfg.Docker.ContainerPrefix,
		Pool:            cfg.SessionPool,
		SubnetBits:      cfg.Docker.SessionSubnetBits,
		HostID:          store.LocalHostID,
	}
	// The manager's own Docker host runs sessions unless turned off (a
	// replica that only manages agents).
	var rt *runtime.Driver
	if cfg.Cluster.LocalDocker {
		dc, err := docker.New(ctx, cfg.Docker.Host)
		if err != nil {
			return err
		}
		if info, err := dc.Info(ctx); err == nil {
			log.Info("docker connected", "version", info.ServerVersion, "api", dc.APIVersion(), "os", info.OperatingSystem,
				"cpus", info.NCPU, "memory_gib", info.MemTotal>>30)
		}
		lo := rtOpts
		lo.SelfContainer = cfg.Docker.SelfContainer
		if rt, err = runtime.New(ctx, dc, lo, log); err != nil {
			return err
		}
	} else {
		log.Info("the local Docker host is off: sessions run on agents only")
	}
	reg, err := catalog.Builtin()
	if err != nil {
		return err
	}

	replicaID, err := loadReplicaID(cfg)
	if err != nil {
		return err
	}
	hostname, _ := os.Hostname()
	localName := cfg.Cluster.LocalHostName
	if localName == "" {
		localName = hostname
	}
	cl, err := cluster.New(ctx, cluster.Options{
		ReplicaID:      replicaID,
		Hostname:       hostname,
		Version:        version,
		AgentListen:    cfg.Cluster.AgentListen,
		AgentAdvertise: agentAdvertise(cfg),
		LocalHostID:    store.LocalHostID,
		LocalHostName:  localName,
		Zone:           cfg.Cluster.Zone,
		Runtime:        rtOpts,
		Relay: agentproto.Relay{Proxy: portOf(cfg.Egress.Listen), DNS: portOf(cfg.Egress.DNSListen),
			Webhook: portOf(cfg.WebhookListen)},
		BindRoots:   cfg.Docker.BindMountRoots,
		StorageRoot: cfg.Cluster.StorageRoot,
	}, st, keys, rt, log)
	if err != nil {
		return fmt.Errorf("cluster: %w", err)
	}

	mgr := sessions.NewManager(cfg, st, rt, keys, log)
	mgr.SetCluster(cl)
	gw := gateway.New(cfg, mgr, st, keys, log)
	gw.SetTickets(st)
	gw.SetBus(busAdapter{cl.Bus()})
	cl.Bus().Handle("gateway", func(m cluster.Message) {
		var op string
		_ = json.Unmarshal(m.Data, &op)
		gw.OnBus(m.ID, op)
	})
	mgr.SetStreams(gw)
	recs := recordings.New(st, keys, cfg.DataDir)
	mgr.SetRecordings(recs)
	var eg *egress.Service
	if cfg.Egress.Listen != "" {
		// Sessions never reach other sessions or the manager's own networks
		// (the database), even when an admin allows a wider private range.
		blocked := []netip.Prefix{cfg.SessionPool}
		if rt == nil {
			// Nothing to learn about the manager's own networks.
		} else if own, err := rt.SelfSubnets(ctx); err != nil {
			log.Warn("egress: cannot list the manager's networks", "err", err)
		} else {
			blocked = append(blocked, own...)
		}
		eg = egress.New(egress.Config{
			Listen:          cfg.Egress.Listen,
			DNSListen:       cfg.Egress.DNSListen,
			AllowedNetworks: cfg.EgressAllowed,
			Blocked:         blocked,
			DataDir:         cfg.DataDir,
			GluetunImage:    cfg.Egress.GluetunImage,
		}, st, rt, keys, log)
		eg.SetEventSink(mgr.SystemEvent)
		eg.SetResolver(mgr.EgressSession)
		mgr.SetEgress(eg)
	}
	webhook := mgr.WebhookHandler()
	cl.SetRelays(&relays{eg: eg, webhook: webhook, log: log})
	cl.EnablePrepull(10 * time.Minute)
	cl.EnableMetrics()
	if cfg.Cluster.AgentImage != "" {
		cluster.AgentImage = cfg.Cluster.AgentImage
	}
	cl.EnableAutoscale(time.Minute)
	fwd := siem.New(st, keys, log)
	fwd.SetHost(cfg.Public.Hostname())
	fwd.SetActive(cl.IsLeader)
	a := api.New(api.Deps{Config: cfg, Store: st, Manager: mgr, Gateway: gw, Registry: reg, Keys: keys, Egress: eg,
		SIEM: fwd, Recs: recs, Cluster: cl, Log: log, Version: version})
	if err := bootstrap(ctx, cfg, st, a, log); err != nil {
		return err
	}
	if eg != nil {
		if err := eg.Start(ctx); err != nil {
			return fmt.Errorf("egress proxy: %w", err)
		}
	}
	if err := cl.Start(ctx); err != nil {
		return err
	}
	if err := mgr.Start(ctx); err != nil {
		return err
	}
	go fwd.Start(ctx)

	srv := server.New(cfg, a, gw, st, web.FS(), log)
	tlsSetup, err := server.SetupTLS(ctx, cfg, log)
	if err != nil {
		return err
	}
	if tlsSetup != nil {
		srv.SetCA(tlsSetup.CAPEM)
	}
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelDebug),
	}
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	errc := make(chan error, 2)
	go func() {
		if tlsSetup != nil {
			httpSrv.TLSConfig = tlsSetup.Config
			log.Info("listening (HTTPS)", "addr", ln.Addr().String())
			errc <- httpSrv.ServeTLS(ln, "", "")
		} else {
			log.Info("listening (HTTP)", "addr", ln.Addr().String())
			errc <- httpSrv.Serve(ln)
		}
	}()
	// Desktop audit events (clipboard, file transfer) arrive from session
	// containers on a separate plain-HTTP listener; each session signs its
	// own requests with a token only it holds.
	var webhookSrv *http.Server
	if cfg.WebhookListen != "" {
		webhookSrv = &http.Server{Addr: cfg.WebhookListen, Handler: webhook, ReadHeaderTimeout: 10 * time.Second,
			MaxHeaderBytes: 16 << 10}
		go func() {
			log.Info("listening (session audit webhook)", "addr", cfg.WebhookListen)
			errc <- webhookSrv.ListenAndServe()
		}()
	}
	var redirectSrv *http.Server
	if tlsSetup != nil && cfg.TLS.HTTPListen != "" {
		redirectSrv = &http.Server{Addr: cfg.TLS.HTTPListen, Handler: tlsSetup.HTTPHandler, ReadHeaderTimeout: 10 * time.Second}
		go func() {
			log.Info("listening (HTTP redirect / ACME)", "addr", cfg.TLS.HTTPListen)
			errc <- redirectSrv.ListenAndServe()
		}()
	}

	select {
	case <-ctx.Done():
	case err := <-errc:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
		}
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(sctx)
	if redirectSrv != nil {
		_ = redirectSrv.Shutdown(sctx)
	}
	if webhookSrv != nil {
		_ = webhookSrv.Shutdown(sctx)
	}
	mgr.Shutdown(sctx)
	cl.Shutdown(sctx)
	if eg != nil {
		eg.Shutdown(sctx)
	}
	return nil
}

// loadReplicaID returns the configured replica id, else one kept in the data dir.
func loadReplicaID(cfg *config.Config) (string, error) {
	if cfg.Cluster.ReplicaID != "" {
		return cfg.Cluster.ReplicaID, nil
	}
	p := filepath.Join(cfg.DataDir, "replica_id")
	if b, err := os.ReadFile(p); err == nil {
		if id := strings.TrimSpace(string(b)); id != "" {
			return id, nil
		}
	}
	id := "r-" + strings.ToLower(auth.RandomID(8))
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(id+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", p, err)
	}
	return id, nil
}

// agentAdvertise is where agents reach this replica: the configured
// address, else the public URL's host name and the agent port.
func agentAdvertise(cfg *config.Config) string {
	if cfg.Cluster.AgentAdvertise != "" || cfg.Cluster.AgentListen == "" {
		return cfg.Cluster.AgentAdvertise
	}
	_, port, _ := net.SplitHostPort(cfg.Cluster.AgentListen)
	return net.JoinHostPort(cfg.Public.Hostname(), port)
}

func portOf(addr string) int {
	if addr == "" {
		return 0
	}
	_, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)
	return n
}

// busAdapter publishes gateway stream changes on the cluster bus.
type busAdapter struct{ b *cluster.Bus }

func (a busAdapter) Publish(kind, id string, data any) {
	raw, _ := json.Marshal(data)
	a.b.Publish(cluster.Message{Kind: kind, ID: id, Data: raw})
}

// relays serve session traffic agents relay from other Docker hosts.
type relays struct {
	eg      *egress.Service
	webhook http.Handler
	log     *slog.Logger
}

func (r *relays) RelayProxy(conn net.Conn, hostID string) {
	if r.eg == nil {
		_ = conn.Close()
		return
	}
	r.eg.RelayProxy(conn, hostID)
}

func (r *relays) RelayWebhook(conn net.Conn, hostID string) {
	srv := &http.Server{Handler: r.webhook, ReadHeaderTimeout: 10 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: slog.NewLogLogger(r.log.Handler(), slog.LevelDebug)}
	_ = srv.Serve(&oneConn{c: conn, done: make(chan struct{})})
}

func (r *relays) RelayDNS(ctx context.Context, hostID string, src net.Addr, msg []byte) ([]byte, error) {
	if r.eg == nil {
		return nil, errors.New("egress is off")
	}
	return r.eg.RelayDNS(hostID, src, msg)
}

// oneConn is a listener of one connection that ends after it closes.
type oneConn struct {
	c    net.Conn
	done chan struct{}
	used bool
}

func (l *oneConn) Accept() (net.Conn, error) {
	if !l.used {
		l.used = true
		return &closeNotify{Conn: l.c, done: l.done}, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *oneConn) Close() error   { return nil }
func (l *oneConn) Addr() net.Addr { return l.c.LocalAddr() }

type closeNotify struct {
	net.Conn
	done chan struct{}
	once bool
}

func (c *closeNotify) Close() error {
	if !c.once {
		c.once = true
		close(c.done)
	}
	return c.Conn.Close()
}

// bootstrap creates the first admin from config, or arms the setup token.
func bootstrap(ctx context.Context, cfg *config.Config, st *store.Store, a *api.API, log *slog.Logger) error {
	n, err := st.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if cfg.Bootstrap.AdminUsername != "" {
		hash, err := auth.HashPassword(cfg.Bootstrap.AdminPassword)
		if err != nil {
			return err
		}
		if _, err := st.CreateFirstAdmin(ctx, cfg.Bootstrap.AdminUsername, hash); err != nil && !errors.Is(err, store.ErrConflict) {
			return fmt.Errorf("bootstrap admin: %w", err)
		}
		log.Info("created the first admin from configuration", "username", cfg.Bootstrap.AdminUsername)
		return nil
	}
	tok := auth.RandomToken(18)
	a.SetSetupToken(tok)
	bar := strings.Repeat("─", 64)
	fmt.Fprintf(os.Stderr, "\n%s\n  webtopUI first-run setup\n  Open %s and enter this setup token:\n\n      %s\n\n%s\n\n",
		bar, cfg.PublicOrigin(), tok, bar)
	return nil
}

func runHealthcheck() int {
	if os.Getenv("WEBTOPUI_AGENT_MANAGER") != "" {
		// The image runs as a host agent: no HTTP port, check its heartbeats.
		return agent.Healthcheck()
	}
	addr := envOr("WEBTOPUI_LISTEN", ":8080")
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	scheme := "http"
	if m := os.Getenv("WEBTOPUI_TLS_MODE"); m != "" && m != "off" {
		scheme = "https"
	}
	client := &http.Client{Timeout: 3 * time.Second}
	if scheme == "https" {
		client.Transport = &http.Transport{TLSClientConfig: insecureLocal()}
	}
	resp, err := client.Get(scheme + "://" + addr + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
