package egress

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"webtopui/internal/store"
)

// TestInternet checks the proxy against real sites: SafeSearch hosts serve
// the original certificates, inspection verifies real upstreams. Skipped
// unless WEBTOPUI_TEST_INTERNET=1.
func TestInternet(t *testing.T) {
	if os.Getenv("WEBTOPUI_TEST_INTERNET") != "1" {
		t.Skip("WEBTOPUI_TEST_INTERNET is not 1")
	}
	db := &fakeDB{filters: map[string]*store.WebFilter{
		"safe":    {ID: "safe", DefaultAction: "allow", SafeSearch: true},
		"inspect": {ID: "inspect", DefaultAction: "allow", InspectTLS: true, DenyDomains: []string{"example.com/blocked"}},
	}}
	s := New(Config{Listen: "127.0.0.1:0"}, nil, nil, nil, nil)
	s.db, s.gws = db, &fakeGW{}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	pu, _ := url.Parse("http://" + s.ProxyAddr())
	client := func(roots *x509.CertPool) *http.Client {
		return &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}, Transport: &http.Transport{Proxy: http.ProxyURL(pu), TLSClientConfig: &tls.Config{RootCAs: roots}}}
	}
	reg := func(filter string) {
		s.Register(Registration{SessionID: "s", Addr: netip.MustParseAddr("127.0.0.1"), FilterID: filter})
	}

	reg("safe")
	for _, u := range []string{"https://www.google.com/search?q=test", "https://www.youtube.com/", "https://www.bing.com/",
		"https://duckduckgo.com/"} {
		resp, err := client(nil).Get(u)
		if err != nil {
			t.Errorf("%s through the safe host: %v", u, err)
			continue
		}
		resp.Body.Close()
		t.Logf("%s → %s (certificate %s)", u, resp.Status, resp.TLS.PeerCertificates[0].Subject.CommonName)
	}

	reg("inspect")
	pemBytes, _ := s.CACertificate()
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pemBytes)
	resp, err := client(pool).Get("https://example.com/")
	if err != nil {
		t.Fatalf("inspected example.com: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), "Example Domain") ||
		resp.TLS.PeerCertificates[0].Issuer.CommonName != "webtopUI egress inspection CA" {
		t.Errorf("inspected example.com: %s %q", resp.Status, b[:min(len(b), 80)])
	}
	resp, err = client(pool).Get("https://example.com/blocked/page")
	if err != nil || resp.StatusCode != 403 {
		t.Errorf("path rule over HTTPS: %v %v", resp, err)
	}
	if resp != nil {
		resp.Body.Close()
	}
	resp, err = client(pool).Get("https://expired.badssl.com/")
	if err != nil || resp.StatusCode != 502 {
		t.Errorf("expired upstream certificate: %v %v", resp, err)
	}
	if resp != nil {
		resp.Body.Close()
	}
}
