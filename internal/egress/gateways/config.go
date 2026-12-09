package gateways

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

// ---- environment of gluetun gateways ----

var envKeyRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// reservedPrefixes are gluetun variables webtopUI sets itself or that would
// weaken the gateway: its HTTP proxy and control server, the firewall that
// keeps traffic inside the tunnel, and extra listeners.
var reservedPrefixes = []string{"HTTPPROXY", "HTTP_CONTROL_SERVER", "FIREWALL", "SHADOWSOCKS", "PPROF", "HEALTH_SERVER_ADDRESS"}

// ReservedEnvKey reports whether an admin may not set variable k.
func ReservedEnvKey(k string) bool {
	if k == "FIREWALL_DEBUG" {
		return false
	}
	for _, p := range reservedPrefixes {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	return false
}

var sensitiveParts = []string{"PASSWORD", "PASSPHRASE", "PRIVATE_KEY", "PRESHARED_KEY", "TOKEN", "SECRET"}

// SensitiveEnvKey reports whether variable k holds a credential (it belongs
// in secret_env, which is sealed and never returned).
func SensitiveEnvKey(k string) bool {
	if strings.HasSuffix(k, "_SECRETFILE") { // a path inside the container
		return false
	}
	if k == "OPENVPN_KEY" || k == "OPENVPN_ENCRYPTED_KEY" || k == "OPENVPN_USER" {
		return true
	}
	for _, p := range sensitiveParts {
		if strings.Contains(k, p) {
			return true
		}
	}
	return false
}

// Limits of admin-provided environment.
const (
	maxEnvVars    = 100
	maxEnvValue   = 16 << 10
	maxEnvTotal   = 64 << 10
	maxImageRef   = 255
	maxProxyCreds = 255
)

// ValidateEnv checks env (secret: the secret_env set) and returns a message
// or "".
func ValidateEnv(env map[string]string, secret bool) string {
	if len(env) > maxEnvVars {
		return fmt.Sprintf("at most %d variables", maxEnvVars)
	}
	total := 0
	for _, k := range sortedKeys(env) {
		v := env[k]
		switch {
		case !envKeyRe.MatchString(k):
			return fmt.Sprintf("%s: names are upper case letters, digits and _ (starting with a letter)", k)
		case ReservedEnvKey(k):
			return fmt.Sprintf("%s: set by webtopUI, cannot be changed", k)
		case !secret && SensitiveEnvKey(k):
			return fmt.Sprintf("%s: looks like a credential; send it in secret_env", k)
		case strings.ContainsRune(v, 0):
			return fmt.Sprintf("%s: contains a NUL character", k)
		case len(v) > maxEnvValue:
			return fmt.Sprintf("%s: longer than %d bytes", k, maxEnvValue)
		}
		total += len(k) + len(v)
	}
	if total > maxEnvTotal {
		return fmt.Sprintf("larger than %d bytes in total", maxEnvTotal)
	}
	return ""
}

// MergeSecretEnv applies a secret_env input to the stored set: the input
// replaces the set, and a key sent with an empty value keeps its stored
// value (an error when there is none).
func MergeSecretEnv(stored, in map[string]string) (map[string]string, string) {
	out := make(map[string]string, len(in))
	for _, k := range sortedKeys(in) {
		v := in[k]
		if v == "" {
			old, ok := stored[k]
			if !ok {
				return nil, k + ": a value is required (empty keeps a stored value, and none is stored)"
			}
			v = old
		}
		out[k] = v
	}
	return out, ""
}

// imageRe is a loose Docker image reference check (the daemon has the last word).
var imageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:@-]*[a-z0-9]$`)

// ValidImage reports whether ref looks like an image reference ("" is valid: the default).
func ValidImage(ref string) bool {
	if ref == "" {
		return true
	}
	return len(ref) <= maxImageRef && imageRe.MatchString(strings.ToLower(ref)) && !strings.Contains(ref, "..") &&
		!strings.ContainsAny(ref, " \t")
}

// ---- upstream proxies ----

var defaultProxyPorts = map[string]string{"http": "80", "https": "443", "socks5": "1080"}

// NormalizeProxyURL validates an upstream proxy URL and returns it as
// scheme://host:port (socks5h is accepted as socks5; names are always
// resolved by the proxy).
func NormalizeProxyURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("not a URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "socks5h" {
		scheme = "socks5"
	}
	if _, ok := defaultProxyPorts[scheme]; !ok {
		return "", fmt.Errorf("must start with http://, https:// or socks5://")
	}
	if u.User != nil {
		return "", fmt.Errorf("must not contain credentials; use proxy_username and proxy_password")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("must be scheme://host:port without a path")
	}
	host := u.Hostname()
	if host == "" {
		return "", fmt.Errorf("has no host")
	}
	if strings.ContainsAny(host, " \t%") {
		return "", fmt.Errorf("bad host")
	}
	port := u.Port()
	if port == "" {
		if strings.HasSuffix(u.Host, ":") {
			return "", fmt.Errorf("bad port")
		}
		port = defaultProxyPorts[scheme]
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("bad port")
	}
	return scheme + "://" + net.JoinHostPort(strings.ToLower(host), port), nil
}

// ValidProxyCredential checks a proxy username or password.
func ValidProxyCredential(s string) bool {
	return len(s) <= maxProxyCreds && !strings.ContainsAny(s, "\x00\r\n")
}

// ---- secrets (column secret_enc) ----

// SealSecretEnv seals the secret env of gluetun gateway id (nil when empty).
func SealSecretEnv(k *auth.Keys, id string, env map[string]string) []byte {
	if len(env) == 0 {
		return nil
	}
	b, _ := json.Marshal(env)
	return k.Seal(b, store.EgressSecretAD(id))
}

// OpenSecretEnv opens what SealSecretEnv sealed.
func OpenSecretEnv(k *auth.Keys, id string, sealed []byte) (map[string]string, error) {
	out := map[string]string{}
	if len(sealed) == 0 {
		return out, nil
	}
	b, err := k.Open(sealed, store.EgressSecretAD(id))
	if err != nil {
		return nil, fmt.Errorf("open gateway secrets: %w", err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, fmt.Errorf("gateway secrets: %w", err)
	}
	return out, nil
}

// SealPassword seals the password of proxy gateway id (nil when empty).
func SealPassword(k *auth.Keys, id, password string) []byte {
	if password == "" {
		return nil
	}
	return k.Seal([]byte(password), store.EgressSecretAD(id))
}

// OpenPassword opens what SealPassword sealed.
func OpenPassword(k *auth.Keys, id string, sealed []byte) (string, error) {
	if len(sealed) == 0 {
		return "", nil
	}
	b, err := k.Open(sealed, store.EgressSecretAD(id))
	if err != nil {
		return "", fmt.Errorf("open proxy password: %w", err)
	}
	return string(b), nil
}

func sortedKeys(m map[string]string) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}
