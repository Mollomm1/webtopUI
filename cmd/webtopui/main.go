// Command webtopui is the webtopUI manager: API, gateway, session lifecycle
// and the embedded dashboard, in one binary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"webtopui/internal/api"
	"webtopui/internal/auth"
	"webtopui/internal/catalog"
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

	dc, err := docker.New(ctx, cfg.Docker.Host)
	if err != nil {
		return err
	}
	if info, err := dc.Info(ctx); err == nil {
		log.Info("docker connected", "version", info.ServerVersion, "api", dc.APIVersion(), "os", info.OperatingSystem,
			"cpus", info.NCPU, "memory_gib", info.MemTotal>>30)
	}
	rt, err := runtime.New(ctx, dc, runtime.Options{
		InstanceID:      cfg.Docker.InstanceID,
		ContainerPrefix: cfg.Docker.ContainerPrefix,
		Pool:            cfg.SessionPool,
		SubnetBits:      cfg.Docker.SessionSubnetBits,
		SelfContainer:   cfg.Docker.SelfContainer,
	}, log)
	if err != nil {
		return err
	}
	reg, err := catalog.Builtin()
	if err != nil {
		return err
	}

	mgr := sessions.NewManager(cfg, st, rt, keys, log)
	gw := gateway.New(cfg, mgr, st, keys, log)
	mgr.SetStreams(gw)
	recs := recordings.New(st, keys, cfg.DataDir)
	mgr.SetRecordings(recs)
	var eg *egress.Service
	if cfg.Egress.Listen != "" {
		// Sessions never reach other sessions or the manager's own networks
		// (the database), even when an admin allows a wider private range.
		blocked := []netip.Prefix{cfg.SessionPool}
		if own, err := rt.SelfSubnets(ctx); err != nil {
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
		mgr.SetEgress(eg)
	}
	fwd := siem.New(st, keys, log)
	fwd.SetHost(cfg.Public.Hostname())
	a := api.New(api.Deps{Config: cfg, Store: st, Manager: mgr, Gateway: gw, Registry: reg, Keys: keys, Egress: eg,
		SIEM: fwd, Recs: recs, Log: log, Version: version})
	if err := bootstrap(ctx, cfg, st, a, log); err != nil {
		return err
	}
	if eg != nil {
		if err := eg.Start(ctx); err != nil {
			return fmt.Errorf("egress proxy: %w", err)
		}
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
		webhookSrv = &http.Server{Addr: cfg.WebhookListen, Handler: mgr.WebhookHandler(), ReadHeaderTimeout: 10 * time.Second,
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
	if eg != nil {
		eg.Shutdown(sctx)
	}
	return nil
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
