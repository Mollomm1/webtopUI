package siem

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"webtopui/internal/auth"
	"webtopui/internal/store"
)

// Sink kinds.
const (
	KindSyslog    = "syslog"
	KindSplunkHEC = "splunk_hec"
	KindHTTP      = "http"
)

// secretAD is the associated data the sink secrets are sealed with.
var secretAD = []byte("siem-sink")

// SealSecret encrypts a sink secret for siem_sinks.secret_enc.
func SealSecret(keys *auth.Keys, secret string) []byte {
	return keys.Seal([]byte(secret), secretAD)
}

func openSecret(keys *auth.Keys, s *store.SIEMSink) (string, error) {
	if s.SecretEnc == nil {
		return "", nil
	}
	b, err := keys.Open(s.SecretEnc, secretAD)
	if err != nil {
		return "", fmt.Errorf("cannot decrypt the sink secret (was the server key changed?): %w", err)
	}
	return string(b), nil
}

// Config is a sink's config object (api/openapi.yaml SiemSinkConfig). Which
// fields apply depends on the kind.
type Config struct {
	// syslog
	Address  string `json:"address"`  // host:port
	Protocol string `json:"protocol"` // udp | tcp | tls
	// splunk_hec and http
	URL string `json:"url"`
	// splunk_hec
	Index      string `json:"index"`
	Source     string `json:"source"`
	Sourcetype string `json:"sourcetype"`
	// http: none | bearer | hmac
	Auth string `json:"auth"`
	// tls (syslog), https (splunk_hec, http)
	TLSSkipVerify bool `json:"tls_skip_verify"`
}

// Defaults for Splunk HEC fields left empty.
const (
	DefaultSource     = "webtopui"
	DefaultSourcetype = "webtopui:audit"
)

func parseConfig(m map[string]any) (Config, error) {
	var c Config
	b, err := json.Marshal(m)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, err
	}
	return c, nil
}

// ValidateConfig checks a config object for kind and returns it normalized:
// trimmed, with defaults filled in and only the fields of that kind.
func ValidateConfig(kind string, in map[string]any) (map[string]any, error) {
	c, err := parseConfig(in)
	if err != nil {
		return nil, fmt.Errorf("invalid config: %v", strings.TrimPrefix(err.Error(), "json: "))
	}
	switch kind {
	case KindSyslog:
		c.Address = strings.TrimSpace(c.Address)
		host, port, err := net.SplitHostPort(c.Address)
		if err != nil || host == "" {
			return nil, fmt.Errorf("address: must be host:port")
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("address: invalid port")
		}
		c.Protocol = strings.ToLower(strings.TrimSpace(c.Protocol))
		if c.Protocol == "" {
			c.Protocol = "udp"
		}
		if c.Protocol != "udp" && c.Protocol != "tcp" && c.Protocol != "tls" {
			return nil, fmt.Errorf("protocol: must be udp, tcp or tls")
		}
		return map[string]any{"address": c.Address, "protocol": c.Protocol,
			"tls_skip_verify": c.TLSSkipVerify && c.Protocol == "tls"}, nil
	case KindSplunkHEC:
		u, err := checkURL(c.URL)
		if err != nil {
			return nil, err
		}
		return map[string]any{"url": u, "index": strings.TrimSpace(c.Index), "source": strings.TrimSpace(c.Source),
			"sourcetype": strings.TrimSpace(c.Sourcetype), "tls_skip_verify": c.TLSSkipVerify}, nil
	case KindHTTP:
		u, err := checkURL(c.URL)
		if err != nil {
			return nil, err
		}
		c.Auth = strings.ToLower(strings.TrimSpace(c.Auth))
		if c.Auth == "" {
			c.Auth = "none"
		}
		if c.Auth != "none" && c.Auth != "bearer" && c.Auth != "hmac" {
			return nil, fmt.Errorf("auth: must be none, bearer or hmac")
		}
		return map[string]any{"url": u, "auth": c.Auth, "tls_skip_verify": c.TLSSkipVerify}, nil
	}
	return nil, fmt.Errorf("kind: must be syslog, splunk_hec or http")
}

func checkURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("url: must be an http:// or https:// URL")
	}
	if u.User != nil {
		return "", fmt.Errorf("url: put credentials in the secret, not the URL")
	}
	if u.Fragment != "" {
		return "", fmt.Errorf("url: must not have a #fragment")
	}
	return u.String(), nil
}

// NeedsSecret tells whether a sink of kind with config cfg cannot work
// without a secret: the Splunk HEC token, or the HTTP bearer token or HMAC key.
func NeedsSecret(kind string, cfg map[string]any) bool {
	switch kind {
	case KindSplunkHEC:
		return true
	case KindHTTP:
		a, _ := cfg["auth"].(string)
		return a == "bearer" || a == "hmac"
	}
	return false
}

// hecEndpoint returns the HEC event endpoint for a configured URL: the
// server URL gets /services/collector/event appended, a URL that already
// names a collector endpoint is used as it is.
func hecEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	p := strings.TrimRight(u.Path, "/")
	if !strings.Contains(p, "/services/collector") {
		u.Path = p + "/services/collector/event"
		u.RawPath = ""
	}
	return u.String(), nil
}
