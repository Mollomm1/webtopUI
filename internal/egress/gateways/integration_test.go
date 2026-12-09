//go:build integration

// The gluetun supervisor against a real WireGuard server: run through
// test/egress-vpn/run.sh, which starts the server and an echo service that
// only the tunnel reaches, then calls this test with:
//
//	EGRESS_VPN_ENV     gateway variables (KEY=VALUE lines)
//	EGRESS_VPN_EXPECT  EGRESS_VPN_ECHO_URL and EGRESS_VPN_EXPECT_IP
//	EGRESS_VPN_INSTANCE           instance id for container labels
//	EGRESS_VPN_GLUETUN_IMAGE      gluetun image
package gateways

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"webtopui/internal/docker"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

func readEnvFile(t *testing.T, path string) map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(strings.TrimSpace(sc.Text()), "="); ok && k != "" && !strings.HasPrefix(k, "#") {
			out[k] = v
		}
	}
	return out
}

func TestGluetunGateway(t *testing.T) {
	envPath, expectPath := os.Getenv("EGRESS_VPN_ENV"), os.Getenv("EGRESS_VPN_EXPECT")
	if envPath == "" || expectPath == "" {
		t.Skip("run through test/egress-vpn/run.sh")
	}
	all := readEnvFile(t, envPath)
	expect := readEnvFile(t, expectPath)
	echoURL, wantIP := expect["EGRESS_VPN_ECHO_URL"], expect["EGRESS_VPN_EXPECT_IP"]
	instance := os.Getenv("EGRESS_VPN_INSTANCE")
	if instance == "" {
		instance = "p3test-vpn"
	}

	// Split like an admin would: credentials go to secret_env (the API
	// refuses them in env).
	env, secret := map[string]string{}, map[string]string{}
	for k, v := range all {
		if SensitiveEnvKey(k) {
			secret[k] = v
		} else {
			env[k] = v
		}
	}
	if msg := ValidateEnv(env, false); msg != "" {
		t.Fatalf("env: %s", msg)
	}
	if msg := ValidateEnv(secret, true); msg != "" {
		t.Fatalf("secret_env: %s", msg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dc, err := docker.New(ctx, "unix:///var/run/docker.sock")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(ctx, dc, runtime.Options{InstanceID: instance, ContainerPrefix: instance + "-go",
		Pool: netip.MustParsePrefix("10.250.0.0/16"), SubnetBits: 28}, log)
	if err != nil {
		t.Fatal(err)
	}
	keys := testKeys(t)
	var b [16]byte
	rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	gw := &store.EgressGateway{ID: id, Name: "p3test VPN", Kind: store.EgressGluetun, Enabled: true,
		Config: store.EgressGatewayConfig{Image: os.Getenv("EGRESS_VPN_GLUETUN_IMAGE"), Env: maps.Clone(env),
			SecretEnvKeys: sortedKeys(secret)},
		SecretEnc: SealSecretEnv(keys, id, secret)}
	st := newMemStore(gw)
	sup := NewWithStore(Config{}, st, rt, keys, log)
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Minute)
		defer ccancel()
		if err := sup.removeGluetun(cctx, id); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	containerID := func() string {
		cs, err := dc.ContainerList(ctx, sup.labels(id))
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) != 1 {
			t.Fatalf("%d gateway containers, want 1", len(cs))
		}
		return cs[0].ID
	}

	// ---- Ensure creates the network and container and waits for the VPN.
	start := time.Now()
	if err := sup.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Logf("gateway healthy %s after Ensure", time.Since(start).Round(time.Second))
	h := st.last(id)
	if h.Status != store.EgressStatusHealthy {
		t.Fatalf("status %+v", h)
	}
	t.Logf("public address seen by the control server: %q", h.PublicIP)

	first := containerID()
	c, err := dc.ContainerInspect(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != "/"+instance+"-go-egress-"+shortID(id) {
		t.Errorf("container name %s", c.Name)
	}
	for k, v := range map[string]string{runtime.LabelManaged: "true", runtime.LabelInstance: instance,
		runtime.LabelKind: KindEgress, LabelGatewayID: id} {
		if c.Config.Labels[k] != v {
			t.Errorf("label %s=%q, want %q", k, c.Config.Labels[k], v)
		}
	}
	if c.Config.Labels[LabelConfigHash] == "" {
		t.Error("no config hash label")
	}
	if len(c.HostConfig.PortBindings) != 0 || len(c.NetworkSettings.Ports["8888/tcp"]) != 0 {
		t.Errorf("gateway ports are published on the host: %v", c.NetworkSettings.Ports)
	}

	// ---- The dialer reaches the far side, which sees the VPN server.
	d, err := sup.Dialer(id)
	if err != nil {
		t.Fatal(err)
	}
	get := func(url string) (string, error) {
		hc := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{DialContext: d.DialContext}}
		resp, err := hc.Get(url)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return strings.TrimSpace(string(b)), nil
	}
	start = time.Now()
	got, err := get(echoURL)
	if err != nil {
		t.Fatalf("GET %s through the gateway: %v", echoURL, err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("GET through the gateway took %s", took)
	}
	if got != wantIP {
		t.Fatalf("echo server saw %q, want the VPN server's far-side address %q", got, wantIP)
	}
	t.Logf("echo server saw %s through the gateway (VPN server's far side)", got)

	direct := &http.Client{Timeout: 3 * time.Second}
	if resp, err := direct.Get(echoURL); err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.TrimSpace(string(b)) == wantIP {
			t.Fatal("the host reaches the echo server as the VPN server: the test proves nothing")
		}
	}

	// Names are resolved on the far side (gluetun's DNS through the tunnel).
	if got, err := get("https://api.ipify.org"); err == nil {
		t.Logf("public address through the gateway: %s", got)
	} else {
		t.Logf("no internet behind the test VPN (%v); skipping the name check", err)
	}

	// Forbidden destinations never reach gluetun.
	for _, target := range []string{"127.0.0.1:8000", "localhost:9999"} {
		if _, err := d.DialContext(ctx, "tcp", target); !errors.Is(err, ErrForbiddenTarget) {
			t.Errorf("%s: got %v, want ErrForbiddenTarget", target, err)
		}
	}
	sup.mu.Lock()
	ip, subnet, apiKey, dns := sup.gws[id].ip, sup.gws[id].subnet, sup.gws[id].apiKey, sup.gws[id].dns
	sup.mu.Unlock()
	if _, err := d.DialContext(ctx, "tcp", net.JoinHostPort(ip, "8000")); !errors.Is(err, ErrForbiddenTarget) {
		t.Errorf("gateway network %s: got %v, want ErrForbiddenTarget", subnet, err)
	}

	// The control server only answers webtopUI's key.
	ctl := func(key string) int {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(ip, "8000")+"/v1/vpn/status", nil)
		if key != "" {
			req.Header.Set("X-API-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := ctl(""); code != http.StatusUnauthorized {
		t.Errorf("control server without key: %d, want 401", code)
	}
	if code := ctl(apiKey); code != http.StatusOK {
		t.Errorf("control server with key: %d, want 200", code)
	}

	// gluetun's DNS server is reachable from the manager.
	if dns == "" || sup.DNSServer(id) != dns {
		t.Fatalf("DNSServer = %q", sup.DNSServer(id))
	}
	r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var nd net.Dialer
		return nd.DialContext(ctx, "udp", dns)
	}}
	rctx, rcancel := context.WithTimeout(ctx, 10*time.Second)
	if addrs, err := r.LookupHost(rctx, "example.com"); err == nil {
		t.Logf("DNS through the gateway: example.com = %v", addrs)
	} else {
		t.Logf("DNS through the gateway failed (no internet behind the test VPN?): %v", err)
	}
	rcancel()

	// ---- A new supervisor (manager restart) adopts the running container.
	sup2 := NewWithStore(Config{}, st, rt, keys, log)
	sup2.reconcileAll(ctx)
	if got := containerID(); got != first {
		t.Fatalf("restart recreated the container (%s -> %s)", first[:12], got[:12])
	}
	if err := sup2.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure after adoption: %v", err)
	}

	// ---- A configuration change recreates it.
	st.update(id, func(g *store.EgressGateway) { g.Config.Env["LOG_LEVEL"] = "debug" })
	if err := sup2.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure after a change: %v", err)
	}
	second := containerID()
	if second == first {
		t.Fatal("configuration change did not recreate the container")
	}

	// ---- Restart recreates it too.
	if err := sup2.Restart(ctx, id); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		cs, _ := dc.ContainerList(ctx, sup2.labels(id))
		if len(cs) == 1 && cs[0].ID != second && cs[0].State == "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Restart did not recreate the container")
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err := sup2.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure after restart: %v", err)
	}
	d2, _ := sup2.Dialer(id)
	d = d2
	if got, err := get(echoURL); err != nil || got != wantIP {
		t.Fatalf("after restart: %q, %v", got, err)
	}

	// ---- A bad configuration fails closed with a message.
	st.update(id, func(g *store.EgressGateway) { g.Config.Env["WIREGUARD_ENDPOINT_PORT"] = "1" })
	short, scancel := context.WithTimeout(ctx, 20*time.Second)
	err = sup2.Ensure(short, id)
	scancel()
	if err == nil {
		t.Fatal("Ensure succeeded with a wrong endpoint")
	}
	t.Logf("wrong endpoint: %v", err)
	st.update(id, func(g *store.EgressGateway) { g.Config.Env["WIREGUARD_ENDPOINT_PORT"] = env["WIREGUARD_ENDPOINT_PORT"] })

	// ---- Disabled: container and network go away, Ensure refuses.
	st.update(id, func(g *store.EgressGateway) { g.Enabled = false })
	sup2.reconcileID(ctx, id)
	if cs, _ := dc.ContainerList(ctx, sup2.labels(id)); len(cs) != 0 {
		t.Fatalf("disabled gateway still has %d containers", len(cs))
	}
	if ns, _ := dc.NetworkList(ctx, sup2.labels(id)); len(ns) != 0 {
		t.Fatalf("disabled gateway still has %d networks", len(ns))
	}
	if err := sup2.Ensure(ctx, id); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Ensure of a disabled gateway: %v", err)
	}
	if _, err := sup2.Dialer(id); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Dialer of a disabled gateway: %v", err)
	}

	// ---- Deleted (after re-enabling): the reconcile loop removes everything.
	st.update(id, func(g *store.EgressGateway) { g.Enabled = true })
	if err := sup2.Ensure(ctx, id); err != nil {
		t.Fatalf("Ensure after re-enabling: %v", err)
	}
	st.mu.Lock()
	delete(st.gws, id)
	st.mu.Unlock()
	lctx, lcancel := context.WithCancel(ctx)
	sup2.Start(lctx)
	deadline = time.Now().Add(time.Minute)
	for {
		cs, _ := dc.ContainerList(ctx, sup2.labels(id))
		ns, _ := dc.NetworkList(ctx, sup2.labels(id))
		if len(cs) == 0 && len(ns) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("deleted gateway's container or network remains")
		}
		time.Sleep(500 * time.Millisecond)
	}
	lcancel()
	sctx, s2 := context.WithTimeout(context.Background(), 5*time.Second)
	sup2.Shutdown(sctx)
	s2()
}
