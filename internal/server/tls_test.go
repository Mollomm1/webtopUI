package server

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestRedirectHTTPS(t *testing.T) {
	for _, tc := range []struct{ port, host, want string }{
		{"", "webtop.lan", "https://webtop.lan/s/x?a=1"},
		{"443", "webtop.lan:80", "https://webtop.lan/s/x?a=1"},
		{"8443", "abcdefghijklmnop.webtop.lan:8080", "https://abcdefghijklmnop.webtop.lan:8443/s/x?a=1"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "http://"+tc.host+"/s/x?a=1", nil)
		redirectHTTPS(tc.port).ServeHTTP(w, r)
		if w.Code != http.StatusPermanentRedirect || w.Header().Get("Location") != tc.want {
			t.Errorf("port %q host %q: %d %q, want %q", tc.port, tc.host, w.Code, w.Header().Get("Location"), tc.want)
		}
	}
}

func TestZapToSlog(t *testing.T) {
	var buf bytes.Buffer
	zl := zapToSlog(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	zl.Named("obtain").With(zap.String("identifier", "x.example")).Info("certificate obtained", zap.Int("count", 1))
	zl.Debug("hidden")
	out := buf.String()
	for _, want := range []string{"level=INFO", `msg="certificate obtained"`, "logger=obtain", "count=1", "identifier=x.example"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	if strings.Contains(out, "hidden") {
		t.Errorf("debug message logged at info level: %q", out)
	}
}

func TestCertReloader(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	write := func(cn string, mtime time.Time) {
		key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{cn}}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		kder, _ := x509.MarshalECPrivateKey(key)
		os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
		os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600)
		os.Chtimes(certFile, mtime, mtime)
	}
	cn := func(r *certReloader) string {
		c, _ := r.get(nil)
		leaf, _ := x509.ParseCertificate(c.Certificate[0])
		return leaf.Subject.CommonName
	}

	write("old.example", time.Now().Add(-time.Hour))
	r := &certReloader{cert: certFile, key: keyFile, log: slog.New(slog.DiscardHandler)}
	if err := r.load(); err != nil {
		t.Fatal(err)
	}
	if got := cn(r); got != "old.example" {
		t.Fatalf("serving %q", got)
	}

	write("new.example", time.Now())
	if got := cn(r); got != "old.example" {
		t.Errorf("reloaded before the check interval: %q", got)
	}
	r.checked = time.Now().Add(-2 * time.Minute)
	if got := cn(r); got != "new.example" {
		t.Errorf("not reloaded after a change: %q", got)
	}

	os.WriteFile(certFile, []byte("broken"), 0o600)
	later := time.Now().Add(time.Second)
	os.Chtimes(certFile, later, later)
	r.checked = time.Time{}
	if got := cn(r); got != "new.example" {
		t.Errorf("a broken file must keep the old certificate, serving %q", got)
	}
}
