package gateways

import (
	"archive/tar"
	"bytes"
	"crypto/rand"
	"io"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

func mustPrefixes(ss ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, s := range ss {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func testKeys(t *testing.T) *auth.Keys {
	t.Helper()
	b := make([]byte, 32)
	rand.Read(b)
	k, err := auth.NewKeys(b)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestValidateEnv(t *testing.T) {
	ok := map[string]string{"VPN_SERVICE_PROVIDER": "custom", "VPN_TYPE": "wireguard", "SERVER_COUNTRIES": "Sweden",
		"WIREGUARD_PUBLIC_KEY": "abc=", "FIREWALL_DEBUG": "on", "OPENVPN_USER_SECRETFILE": "/run/secrets/u"}
	if msg := ValidateEnv(ok, false); msg != "" {
		t.Fatalf("valid env refused: %s", msg)
	}
	for k, wantInMsg := range map[string]string{
		"vpn_type":                    "upper case",
		"1VPN":                        "upper case",
		"A-B":                         "upper case",
		"HTTPPROXY":                   "set by webtopUI",
		"HTTPPROXY_PASSWORD":          "set by webtopUI",
		"HTTP_CONTROL_SERVER_ADDRESS": "set by webtopUI",
		"FIREWALL_INPUT_PORTS":        "set by webtopUI",
		"FIREWALL_OUTBOUND_SUBNETS":   "set by webtopUI",
		"FIREWALL_ENABLED_DISABLING_IT_SHOOTS_YOU_IN_YOUR_FOOT": "set by webtopUI",
		"SHADOWSOCKS":           "set by webtopUI",
		"PPROF_ENABLED":         "set by webtopUI",
		"HEALTH_SERVER_ADDRESS": "set by webtopUI",
		"WIREGUARD_PRIVATE_KEY": "secret_env",
		"OPENVPN_PASSWORD":      "secret_env",
		"OPENVPN_USER":          "secret_env",
		"PUBLICIP_API_TOKEN":    "secret_env",
	} {
		msg := ValidateEnv(map[string]string{k: "x"}, false)
		if !strings.Contains(msg, wantInMsg) {
			t.Errorf("%s: got %q, want it to mention %q", k, msg, wantInMsg)
		}
	}
	// Credentials are fine in secret_env, reserved names are not.
	if msg := ValidateEnv(map[string]string{"WIREGUARD_PRIVATE_KEY": "k", "OPENVPN_USER": "u"}, true); msg != "" {
		t.Fatalf("secret env refused: %s", msg)
	}
	if msg := ValidateEnv(map[string]string{"HTTPPROXY_PASSWORD": "x"}, true); msg == "" {
		t.Fatal("reserved key accepted in secret_env")
	}
	if msg := ValidateEnv(map[string]string{"A": "x\x00y"}, false); msg == "" {
		t.Fatal("NUL accepted")
	}
}

func TestMergeSecretEnv(t *testing.T) {
	stored := map[string]string{"WIREGUARD_PRIVATE_KEY": "old-key", "OPENVPN_PASSWORD": "old-pw"}
	got, msg := MergeSecretEnv(stored, map[string]string{"WIREGUARD_PRIVATE_KEY": "", "WIREGUARD_PRESHARED_KEY": "psk"})
	if msg != "" {
		t.Fatal(msg)
	}
	want := map[string]string{"WIREGUARD_PRIVATE_KEY": "old-key", "WIREGUARD_PRESHARED_KEY": "psk"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v (empty keeps, missing keys are dropped)", got, want)
	}
	if _, msg := MergeSecretEnv(stored, map[string]string{"NEW_SECRET": ""}); msg == "" {
		t.Fatal("empty value without a stored one accepted")
	}
	if got, _ := MergeSecretEnv(stored, map[string]string{}); len(got) != 0 {
		t.Fatalf("an empty set must clear the secrets, got %v", got)
	}
}

func TestNormalizeProxyURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://Proxy.Example:3128":  "http://proxy.example:3128",
		"http://proxy.example":       "http://proxy.example:80",
		"https://proxy.example/":     "https://proxy.example:443",
		"socks5://10.0.0.1":          "socks5://10.0.0.1:1080",
		"socks5h://10.0.0.1:9050":    "socks5://10.0.0.1:9050",
		" socks5://[2001:db8::1]:1 ": "socks5://[2001:db8::1]:1",
	} {
		got, err := NormalizeProxyURL(in)
		if err != nil || got != want {
			t.Errorf("%q: got %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "proxy.example:3128", "ftp://p:21", "http://u:p@proxy:3128", "http://proxy:0",
		"http://proxy:70000", "http://proxy:3128/path", "http://proxy:3128?x=1", "http://:3128", "socks4://p:1080",
		"http://proxy:"} {
		if got, err := NormalizeProxyURL(in); err == nil {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestValidImage(t *testing.T) {
	for _, s := range []string{"", "qmcgaw/gluetun:v3.40.0", "ghcr.io/qdm12/gluetun:latest",
		"registry.local:5000/vpn/gluetun@sha256:" + strings.Repeat("a", 64)} {
		if !ValidImage(s) {
			t.Errorf("%q refused", s)
		}
	}
	for _, s := range []string{"-x", "a b", "x/", strings.Repeat("a", 300), "a..b"} {
		if ValidImage(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestSecrets(t *testing.T) {
	k := testKeys(t)
	id := "6f1b8a4e-0000-4000-8000-000000000001"
	env := map[string]string{"WIREGUARD_PRIVATE_KEY": "k"}
	sealed := SealSecretEnv(k, id, env)
	got, err := OpenSecretEnv(k, id, sealed)
	if err != nil || !reflect.DeepEqual(got, env) {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := OpenSecretEnv(k, "6f1b8a4e-0000-4000-8000-000000000002", sealed); err == nil {
		t.Fatal("secrets of one gateway opened as another's")
	}
	if SealSecretEnv(k, id, nil) != nil || SealPassword(k, id, "") != nil {
		t.Fatal("empty secrets must store nil")
	}
	pw, err := OpenPassword(k, id, SealPassword(k, id, "pa:ss"))
	if err != nil || pw != "pa:ss" {
		t.Fatalf("got %q, %v", pw, err)
	}
}

func TestGluetunSpec(t *testing.T) {
	s := NewWithStore(Config{}, nil, nil, testKeys(t), nil)
	k := s.keys
	g := &store.EgressGateway{ID: "6f1b8a4e-0000-4000-8000-000000000001", Kind: store.EgressGluetun,
		Config: store.EgressGatewayConfig{Env: map[string]string{"VPN_SERVICE_PROVIDER": "custom", "VPN_TYPE": "wireguard",
			"VERSION_INFORMATION": "on"}}}
	g.SecretEnc = SealSecretEnv(k, g.ID, map[string]string{"WIREGUARD_PRIVATE_KEY": "priv"})
	sp, err := s.gluetunSpec(g)
	if err != nil {
		t.Fatal(err)
	}
	if sp.image != DefaultGluetunImage {
		t.Fatalf("image %q", sp.image)
	}
	env := map[string]string{}
	for _, kv := range sp.env {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for k, v := range map[string]string{
		"VPN_SERVICE_PROVIDER": "custom", "WIREGUARD_PRIVATE_KEY": "priv", "VERSION_INFORMATION": "on",
		"HTTPPROXY": "on", "HTTPPROXY_USER": "webtopui", "HTTPPROXY_PASSWORD": sp.pass, "HTTPPROXY_STEALTH": "on",
		"HTTP_CONTROL_SERVER_AUTH_CONFIG_FILEPATH":              authFile,
		"FIREWALL_ENABLED_DISABLING_IT_SHOOTS_YOU_IN_YOUR_FOOT": "on", "SHADOWSOCKS": "off",
	} {
		if env[k] != v {
			t.Errorf("%s=%q, want %q", k, env[k], v)
		}
	}
	if len(sp.pass) < 32 || len(sp.apiKey) < 32 || sp.pass == sp.apiKey {
		t.Fatal("derived credentials too weak or equal")
	}
	if !strings.Contains(string(sp.authTOML), `apikey = "`+sp.apiKey+`"`) ||
		strings.Contains(string(sp.authTOML), "PUT") {
		t.Fatalf("auth file:\n%s", sp.authTOML)
	}
	if !sp.dns {
		t.Fatal("DNS server is on by default")
	}

	again, _ := s.gluetunSpec(g)
	if again.hash != sp.hash || again.pass != sp.pass {
		t.Fatal("spec is not stable")
	}
	g.Config.Env["SERVER_COUNTRIES"] = "Sweden"
	changed, _ := s.gluetunSpec(g)
	if changed.hash == sp.hash {
		t.Fatal("env change did not change the hash")
	}
	g.SecretEnc = SealSecretEnv(k, g.ID, map[string]string{"WIREGUARD_PRIVATE_KEY": "other"})
	secret, _ := s.gluetunSpec(g)
	if secret.hash == changed.hash {
		t.Fatal("secret change did not change the hash")
	}
	if strings.Contains(secret.hash, "other") {
		t.Fatal("hash leaks the secret")
	}
	g.Config.Env["DOT"] = "off"
	if sp, _ := s.gluetunSpec(g); sp.dns {
		t.Fatal("DOT=off must disable the DNS server")
	}
	g.Config.Env["DOT"], g.Config.Env["DNS_SERVER"] = "on", "off"
	if sp, _ := s.gluetunSpec(g); sp.dns {
		t.Fatal("DNS_SERVER=off must disable the DNS server")
	}
	g.Config.Image = "example.org/gluetun:custom"
	if sp, _ := s.gluetunSpec(g); sp.image != "example.org/gluetun:custom" {
		t.Fatal("gateway image ignored")
	}
}

func TestTarFile(t *testing.T) {
	b, err := tarFile(authFile, []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(b))
	var names []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Typeflag == tar.TypeReg && h.Mode != 0o600 {
			t.Fatalf("file mode %o", h.Mode)
		}
	}
	if !reflect.DeepEqual(names, []string{"etc/webtopui/", "etc/webtopui/gluetun-auth.toml"}) {
		t.Fatalf("entries %v", names)
	}
}

func TestLastErrorLine(t *testing.T) {
	logs := `2026-12-09T11:54:56Z INFO [routing] default route found
2026-12-09T11:54:57Z ERROR [vpn] wireguard: handshake did not complete
2026-12-09T11:54:58Z INFO [healthcheck] unhealthy`
	if got := lastErrorLine(logs); got != "[vpn] wireguard: handshake did not complete" {
		t.Fatalf("got %q", got)
	}
	probe := "2026-12-09T12:17:11Z ERROR HTTP response status is not OK: 500 500 Internal Server Error: dialing: " +
		"dial tcp4: lookup cloudflare.com: i/o timeout\n\n2026-12-09T12:17:11Z INFO Shutdown successful\n"
	if got := lastErrorLine(probe); !strings.HasSuffix(got, "lookup cloudflare.com: i/o timeout") {
		t.Fatalf("probe: got %q", got)
	}
	if lastErrorLine("all good\n") != "" {
		t.Fatal("no error line expected")
	}
	if got := truncate("ééé", 3); got != "é…" {
		t.Fatalf("truncate split a rune: %q", got)
	}
}
