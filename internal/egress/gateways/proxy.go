package gateways

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"webtopui/internal/store"
)

// NewProxyDialer returns a dialer through an upstream proxy (rawURL as
// NormalizeProxyURL accepts it). Destinations are passed to the proxy as
// given: names are resolved on its side, never locally.
func NewProxyDialer(rawURL, username, password string) (Dialer, error) {
	norm, err := NormalizeProxyURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("proxy URL %w", err)
	}
	u, _ := url.Parse(norm)
	var d Dialer
	switch u.Scheme {
	case "http", "https":
		d = &connectDialer{proxyAddr: u.Host, useTLS: u.Scheme == "https", serverName: u.Hostname(),
			user: username, pass: password}
	case "socks5":
		d = &socks5Dialer{proxyAddr: u.Host, user: username, pass: password}
	}
	return &guardDialer{next: d}, nil
}

func (s *Supervisor) proxyDialer(g *store.EgressGateway) (Dialer, string, error) {
	if s.keys == nil {
		return nil, "", errors.New("no secret keys")
	}
	pw, err := OpenPassword(s.keys, g.ID, g.SecretEnc)
	if err != nil {
		return nil, "", err
	}
	d, err := NewProxyDialer(g.Config.URL, g.Config.Username, pw)
	if err != nil {
		return nil, "", err
	}
	h := sha256.Sum256([]byte(g.Config.URL + "\x00" + g.Config.Username + "\x00" + pw))
	return d, hex.EncodeToString(h[:]), nil
}

func (s *Supervisor) checkProxy(ctx context.Context, st *gateway) store.EgressGatewayHealth {
	s.mu.Lock()
	d, cur, ipAt := st.dialer, st.health, st.publicIPAt
	s.mu.Unlock()
	if d == nil {
		if cur.Status == "" || cur.Status == store.EgressStatusUnknown {
			cur = store.EgressGatewayHealth{Status: store.EgressStatusError, Message: "not configured"}
		}
		return cur
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := d.DialContext(cctx, "tcp", s.cfg.ProxyHealthTarget)
	var te *TargetError
	switch {
	case errors.As(err, &te):
		// The proxy answers and accepts the credentials, so sessions can
		// use it; it just would not reach the test destination.
		return store.EgressGatewayHealth{Status: store.EgressStatusHealthy,
			Message: fmt.Sprintf("proxy is up, but the test connection failed: %s", te.Error())}
	case err != nil:
		return store.EgressGatewayHealth{Status: store.EgressStatusUnhealthy, Message: err.Error()}
	}
	conn.Close()
	h := store.EgressGatewayHealth{Status: store.EgressStatusHealthy}
	if time.Since(ipAt) >= publicIPEvery {
		if ip := s.publicIPVia(ctx, d); ip != "" {
			h.PublicIP = ip
			s.mu.Lock()
			st.publicIPAt = time.Now()
			s.mu.Unlock()
		}
	}
	return h
}

// publicIPVia asks the IP echo services, through d, for the gateway's
// public address ("" when none answers).
func (s *Supervisor) publicIPVia(ctx context.Context, d Dialer) string {
	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         d.DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		DisableKeepAlives:   true,
	}
	defer tr.CloseIdleConnections()
	hc := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	for _, u := range s.cfg.PublicIPURLs {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "webtopUI")
		req.Header.Set("Accept", "text/plain")
		resp, err := hc.Do(req)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		if a, err := netip.ParseAddr(strings.TrimSpace(string(b))); err == nil {
			return a.String()
		}
	}
	return ""
}
