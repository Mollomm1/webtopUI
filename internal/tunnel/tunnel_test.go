package tunnel

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

func testCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// echoAgent is an agent-side handler: /v1/dial echoes, /v1/hello answers.
func echoAgent() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/hello", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "hello "+r.URL.Query().Get("name"))
	})
	mux.HandleFunc("POST /v1/dial", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("addr") == "refused:1" {
			http.Error(w, "nope", http.StatusForbidden)
			return
		}
		c, done := AcceptStream(w, r, Addr{Net: "tunnel"}, Addr{Net: "tunnel"})
		go func() {
			_, _ = io.Copy(c, c)
			_ = c.Close()
		}()
		<-done
	})
	return mux
}

// pair starts a manager-side TLS server that accepts tunnels and an agent
// that dials it, and returns the manager's client.
func pair(t *testing.T) (*Client, func()) {
	t.Helper()
	cert := testCert(t)
	clients := make(chan *Client, 1)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != UpgradePath {
			http.NotFound(w, r)
			return
		}
		c, err := Upgrade(w, r, "agent-1")
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		clients <- c
	}))
	srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, NextProtos: []string{"h2", "http/1.1"}}
	srv.StartTLS()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		conn, err := tls.Dial("tcp", srv.Listener.Addr().String(), &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}})
		if err != nil {
			served <- err
			return
		}
		r, err := DialUpgrade(ctx, conn, "localhost", http.Header{"X-Agent": {"1"}})
		if err != nil {
			served <- err
			return
		}
		served <- Serve(ctx, conn, r, echoAgent())
	}()
	var c *Client
	select {
	case c = <-clients:
	case err := <-served:
		t.Fatalf("agent: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("no tunnel")
	}
	return c, func() {
		cancel()
		_ = c.Close()
		srv.Close()
	}
}

func TestTunnelRequestsAndStreams(t *testing.T) {
	c, stop := pair(t)
	defer stop()

	resp, err := c.HTTPClient().Get("http://ignored/v1/hello?name=bob")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "hello bob" {
		t.Fatalf("got %q", b)
	}

	// Many concurrent echo streams with a large payload each.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			conn, err := c.Dial(context.Background(), "tcp", "10.0.0.1:3000")
			if err != nil {
				t.Errorf("dial: %v", err)
				return
			}
			defer conn.Close()
			payload := bytes.Repeat([]byte{byte(i)}, 3<<20)
			go func() {
				_, _ = conn.Write(payload)
			}()
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(conn, got); err != nil {
				t.Errorf("read: %v", err)
				return
			}
			if sha256.Sum256(got) != sha256.Sum256(payload) {
				t.Errorf("stream %d corrupted", i)
			}
		}(i)
	}
	wg.Wait()

	_, err = c.Dial(context.Background(), "tcp", "refused:1")
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusForbidden {
		t.Fatalf("want 403, got %v", err)
	}
}

func TestTunnelEndsWhenAgentGoes(t *testing.T) {
	c, stop := pair(t)
	stop()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("client did not notice the closed tunnel")
	}
}

func TestStreamConnReadDeadline(t *testing.T) {
	pr, pw := io.Pipe()
	c := newStreamConn(pr, io.Discard, func() {}, nil, nil)
	defer c.Close()
	// A deadline in the past aborts a pending read without losing data.
	errc := make(chan error, 1)
	go func() {
		buf := make([]byte, 4)
		_, err := c.Read(buf)
		errc <- err
	}()
	time.Sleep(50 * time.Millisecond)
	_ = c.SetReadDeadline(time.Now().Add(-time.Second))
	if err := <-errc; !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("want deadline error, got %v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	go func() { _, _ = pw.Write([]byte("data")) }()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "data" {
		t.Fatalf("read after reset: %q %v", buf, err)
	}
	// A future deadline fires.
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	var ne net.Error
	if _, err := c.Read(buf); !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("want timeout, got %v", err)
	}
}

// A relay stream from the agent to a manager handler (the direction session
// connections to the egress proxy take), carried by plain HTTP/2 over TLS.
func TestRelayStreamOverHTTP2(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, done := AcceptStream(w, r, Addr{Net: "tunnel"}, Addr{Net: "tunnel", Addr: r.URL.Query().Get("src")})
		go func() {
			buf := make([]byte, 5)
			if _, err := io.ReadFull(c, buf); err == nil {
				_, _ = c.Write(append([]byte("re:"), buf...))
			}
			_ = c.Close()
		}()
		<-done
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	tr := srv.Client().Transport.(*http.Transport)
	conn, err := OpenStream(context.Background(), tr, srv.URL+"/relay?src=10.1.2.3", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(conn)
	if err != nil || string(b) != "re:hello" {
		t.Fatalf("got %q %v", b, err)
	}
}
