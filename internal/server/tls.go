package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/caddyserver/certmagic"
	"github.com/libdns/cloudflare"

	"webtopui/internal/config"
)

// TLSSetup is the TLS config of the main listener and an optional plain-HTTP
// handler (ACME HTTP-01 challenges and redirect to HTTPS).
type TLSSetup struct {
	Config      *tls.Config
	HTTPHandler http.Handler
	// CAPEM is the local CA certificate in selfsigned mode (served at /ca.crt).
	CAPEM []byte
}

// SetupTLS prepares TLS for cfg.TLS.Mode. It returns nil for mode "off".
func SetupTLS(ctx context.Context, cfg *config.Config, log *slog.Logger) (*TLSSetup, error) {
	switch cfg.TLS.Mode {
	case config.TLSOff:
		return nil, nil
	case config.TLSManual:
		r := &certReloader{cert: cfg.TLS.CertFile, key: cfg.TLS.KeyFile, log: log}
		if err := r.load(); err != nil {
			return nil, err
		}
		return &TLSSetup{
			Config:      &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.get, NextProtos: []string{"h2", "http/1.1"}},
			HTTPHandler: redirectHTTPS(cfg.Public.Port()),
		}, nil
	case config.TLSACME:
		return setupACME(ctx, cfg, log)
	case config.TLSSelfSigned:
		hosts := []string{cfg.Public.Hostname()}
		if cfg.Routing.Mode == config.RoutingSubdomain {
			hosts = append(hosts, "*."+cfg.Routing.SessionDomain)
		}
		ss, err := LoadOrCreateSelfSigned(cfg.DataDir, hosts)
		if err != nil {
			return nil, fmt.Errorf("self-signed certificate: %w", err)
		}
		log.Info("serving a certificate from the local webtopUI CA; trust it once by importing /ca.crt", "hosts", hosts)
		return &TLSSetup{
			Config:      &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{ss.Cert}, NextProtos: []string{"h2", "http/1.1"}},
			HTTPHandler: redirectHTTPS(cfg.Public.Port()),
			CAPEM:       ss.CAPEM,
		}, nil
	}
	return nil, fmt.Errorf("unknown tls mode %q", cfg.TLS.Mode)
}

func setupACME(ctx context.Context, cfg *config.Config, log *slog.Logger) (*TLSSetup, error) {
	certmagic.DefaultACME.Agreed = true
	zl := zapToSlog(log.With("component", "acme").Handler())
	certmagic.Default.Logger = zl // also used by the certificate cache NewDefault creates
	magic := certmagic.NewDefault()
	magic.Storage = &certmagic.FileStorage{Path: filepath.Join(cfg.DataDir, "acme")}
	tmpl := certmagic.ACMEIssuer{Email: cfg.TLS.ACME.Email, Agreed: true, Logger: zl}
	if cfg.TLS.ACME.CA != "" {
		tmpl.CA = cfg.TLS.ACME.CA
	}
	domains := []string{cfg.Public.Hostname()}
	if cfg.TLS.ACME.DNSProvider != "" {
		var provider certmagic.DNSProvider
		switch cfg.TLS.ACME.DNSProvider {
		case "cloudflare":
			if cfg.TLS.ACME.DNSAPIToken == "" {
				return nil, errors.New("tls.acme.dns_api_token is required for cloudflare")
			}
			provider = &cloudflare.Provider{APIToken: cfg.TLS.ACME.DNSAPIToken}
		}
		tmpl.DNS01Solver = &certmagic.DNS01Solver{DNSManager: certmagic.DNSManager{DNSProvider: provider}}
	}
	if cfg.Routing.Mode == config.RoutingSubdomain {
		domains = append(domains, "*."+cfg.Routing.SessionDomain)
	}
	if cfg.TLS.HTTPListen == "" {
		// Nothing answers port 80 for us; certmagic would otherwise try to
		// bind it inside the container, where it is not reachable.
		tmpl.DisableHTTPChallenge = true
	}
	issuer := certmagic.NewACMEIssuer(magic, tmpl)
	magic.Issuers = []certmagic.Issuer{issuer}
	log.Info("obtaining certificates via ACME", "domains", domains)
	if tmpl.DNS01Solver != nil {
		// DNS-01 needs no listener: fail fast at start-up on a bad token or zone.
		mctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		if err := magic.ManageSync(mctx, domains); err != nil {
			return nil, fmt.Errorf("acme: %w", err)
		}
	} else if err := magic.ManageAsync(context.WithoutCancel(ctx), domains); err != nil {
		// TLS-ALPN-01 (and HTTP-01) are answered by our own listeners, which
		// start after this returns, so issue in the background.
		return nil, fmt.Errorf("acme: %w", err)
	}
	tc := magic.TLSConfig()
	tc.NextProtos = append([]string{"h2", "http/1.1"}, tc.NextProtos...)
	tc.MinVersion = tls.VersionTLS12
	return &TLSSetup{Config: tc, HTTPHandler: issuer.HTTPChallengeHandler(redirectHTTPS(cfg.Public.Port()))}, nil
}

// redirectHTTPS sends plain-HTTP requests to the same host over HTTPS, on the
// public URL's port (empty: 443).
func redirectHTTPS(port string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if port != "" && port != "443" {
			host = net.JoinHostPort(host, port)
		}
		http.Redirect(w, r, "https://"+host+r.URL.RequestURI(), http.StatusPermanentRedirect)
	})
}

// certReloader serves a certificate from files and reloads it when they change
// (e.g. after a certbot renewal).
type certReloader struct {
	cert, key string
	log       *slog.Logger
	mu        sync.RWMutex
	current   *tls.Certificate
	mtime     time.Time
	checked   time.Time
}

func (c *certReloader) load() error {
	pair, err := tls.LoadX509KeyPair(c.cert, c.key)
	if err != nil {
		return fmt.Errorf("load tls certificate: %w", err)
	}
	st, _ := os.Stat(c.cert)
	c.mu.Lock()
	c.current = &pair
	if st != nil {
		c.mtime = st.ModTime()
	}
	c.mu.Unlock()
	return nil
}

func (c *certReloader) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.RLock()
	cur, checked, mtime := c.current, c.checked, c.mtime
	c.mu.RUnlock()
	if time.Since(checked) > time.Minute {
		c.mu.Lock()
		c.checked = time.Now()
		c.mu.Unlock()
		if st, err := os.Stat(c.cert); err == nil && st.ModTime().After(mtime) {
			if err := c.load(); err != nil {
				c.log.Warn("tls certificate reload failed; keeping the old one", "err", err)
			} else {
				c.log.Info("tls certificate reloaded")
				c.mu.RLock()
				cur = c.current
				c.mu.RUnlock()
			}
		}
	}
	return cur, nil
}
