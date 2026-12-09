// Package config loads the manager configuration from a YAML file and
// WEBTOPUI_* environment variables (environment wins).
package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Routing modes for session traffic (PLAN §5.3).
const (
	RoutingSubdomain = "subdomain"
	RoutingPath      = "path"
)

// TLS modes.
const (
	TLSOff    = "off"    // plain HTTP, usually behind an external TLS proxy
	TLSManual = "manual" // certificate and key files
	TLSACME   = "acme"   // built-in ACME (Let's Encrypt)
	// TLSSelfSigned generates a local CA and a certificate for the dashboard
	// host and the session wildcard; users trust the CA once (/ca.crt).
	TLSSelfSigned = "selfsigned"
)

type Config struct {
	// Listen is the address of the main HTTP(S) listener.
	Listen string `yaml:"listen" env:"WEBTOPUI_LISTEN"`
	// PublicURL is the dashboard origin users type in, e.g. https://webtop.example.com.
	PublicURL string `yaml:"public_url" env:"WEBTOPUI_PUBLIC_URL"`
	// DataDir holds the generated secret key and ACME state.
	DataDir     string `yaml:"data_dir" env:"WEBTOPUI_DATA_DIR"`
	DatabaseURL string `yaml:"database_url" env:"WEBTOPUI_DATABASE_URL"`
	// SecretKey signs cookies and encrypts session secrets. Generated into
	// DataDir/secret.key when empty.
	SecretKey string `yaml:"secret_key" env:"WEBTOPUI_SECRET_KEY"`
	// TrustedProxies are CIDRs whose X-Forwarded-For / -Proto headers are honored.
	TrustedProxies []string `yaml:"trusted_proxies" env:"WEBTOPUI_TRUSTED_PROXIES"`
	// WebhookListen is the plain-HTTP listener session containers post
	// Selkies audit events to. It is only reached from session networks and
	// every request carries a per-session token. Empty disables desktop audit events.
	WebhookListen string `yaml:"webhook_listen" env:"WEBTOPUI_WEBHOOK_LISTEN"`

	Routing   RoutingConfig   `yaml:"routing"`
	TLS       TLSConfig       `yaml:"tls"`
	Docker    DockerConfig    `yaml:"docker"`
	Bootstrap BootstrapConfig `yaml:"bootstrap"`
	Log       LogConfig       `yaml:"log"`
	Security  SecurityConfig  `yaml:"security"`
	Egress    EgressConfig    `yaml:"egress"`
	Usage     UsageConfig     `yaml:"usage"`
	Metrics   MetricsConfig   `yaml:"metrics"`
	Cluster   ClusterConfig   `yaml:"cluster"`

	// Derived, filled by Validate.
	Public        *url.URL       `yaml:"-"`
	TrustedPrefix []netip.Prefix `yaml:"-"`
	SessionPool   netip.Prefix   `yaml:"-"`
	LoginLifetime time.Duration  `yaml:"-"`
	LoginIdle     time.Duration  `yaml:"-"`
	UsageLoc      *time.Location `yaml:"-"`
	EgressAllowed []netip.Prefix `yaml:"-"`
}

// EgressConfig is the filtering proxy and DNS resolver that sessions with a
// web filter or an egress gateway use as their only way out (ADR 0018).
type EgressConfig struct {
	// Listen is the HTTP proxy listener, reached by sessions at the
	// manager's address on their own network. Empty disables web filtering
	// and egress gateways (sessions that need them do not start).
	Listen string `yaml:"listen" env:"WEBTOPUI_EGRESS_LISTEN"`
	// DNSListen is the filtering DNS resolver (UDP and TCP). Empty disables it.
	DNSListen string `yaml:"dns_listen" env:"WEBTOPUI_EGRESS_DNS_LISTEN"`
	// AllowedNetworks are private address ranges every filtered session may
	// reach through the proxy (intranet sites). Filter policies can add more.
	AllowedNetworks []string `yaml:"allowed_networks" env:"WEBTOPUI_EGRESS_ALLOWED_NETWORKS"`
	// GluetunImage runs VPN gateways.
	GluetunImage string `yaml:"gluetun_image" env:"WEBTOPUI_GLUETUN_IMAGE"`
}

// DefaultGluetunImage runs VPN gateways unless egress.gluetun_image says otherwise.
const DefaultGluetunImage = "qmcgaw/gluetun:v3.41.3"

// UsageConfig controls usage accounting.
type UsageConfig struct {
	// Timezone sets where usage days, weeks and months begin.
	Timezone string `yaml:"timezone" env:"WEBTOPUI_USAGE_TIMEZONE"`
}

// MetricsConfig protects the Prometheus endpoint.
type MetricsConfig struct {
	// Token, when set, lets Prometheus scrape /metrics with
	// "Authorization: Bearer <token>". API keys with metrics.view work too.
	Token string `yaml:"token" env:"WEBTOPUI_METRICS_TOKEN"`
}

type RoutingConfig struct {
	// Mode is "subdomain" (default, one origin per session) or "path".
	Mode string `yaml:"mode" env:"WEBTOPUI_ROUTING_MODE"`
	// SessionDomain: sessions are served at <id>.<SessionDomain>. Defaults to
	// the public URL host, so sessions become <id>.webtop.example.com.
	SessionDomain string `yaml:"session_domain" env:"WEBTOPUI_SESSION_DOMAIN"`
}

type TLSConfig struct {
	Mode     string `yaml:"mode" env:"WEBTOPUI_TLS_MODE"`
	CertFile string `yaml:"cert_file" env:"WEBTOPUI_TLS_CERT_FILE"`
	KeyFile  string `yaml:"key_file" env:"WEBTOPUI_TLS_KEY_FILE"`
	// HTTPListen serves ACME HTTP-01 challenges and redirects to HTTPS. Empty disables it.
	HTTPListen string     `yaml:"http_listen" env:"WEBTOPUI_TLS_HTTP_LISTEN"`
	ACME       ACMEConfig `yaml:"acme"`
}

type ACMEConfig struct {
	Email string `yaml:"email" env:"WEBTOPUI_ACME_EMAIL"`
	// CA directory URL; empty = Let's Encrypt production.
	CA string `yaml:"ca" env:"WEBTOPUI_ACME_CA"`
	// DNSProvider enables DNS-01, required for the wildcard session certificate
	// in subdomain mode. Supported: cloudflare.
	DNSProvider string `yaml:"dns_provider" env:"WEBTOPUI_ACME_DNS_PROVIDER"`
	// DNSAPIToken is the provider credential (Cloudflare: API token with Zone.DNS edit).
	DNSAPIToken string `yaml:"dns_api_token" env:"WEBTOPUI_ACME_DNS_API_TOKEN"`
}

type DockerConfig struct {
	// Host is the Docker Engine API endpoint (unix:///var/run/docker.sock or tcp://host:2375).
	Host string `yaml:"host" env:"WEBTOPUI_DOCKER_HOST"`
	// SessionNetworkPool is carved into one small bridge network per session.
	SessionNetworkPool string `yaml:"session_network_pool" env:"WEBTOPUI_SESSION_NETWORK_POOL"`
	// SessionSubnetBits is the prefix length of each per-session network.
	SessionSubnetBits int `yaml:"session_subnet_bits" env:"WEBTOPUI_SESSION_SUBNET_BITS"`
	// SelfContainer is the manager's own container name or ID when it runs in
	// Docker, so it can join session networks. Auto-detected when empty.
	SelfContainer string `yaml:"self_container" env:"WEBTOPUI_SELF_CONTAINER"`
	// InstanceID separates two installs that share one Docker host.
	InstanceID string `yaml:"instance_id" env:"WEBTOPUI_INSTANCE_ID"`
	// ContainerPrefix names session containers <prefix>-<session id>.
	ContainerPrefix string `yaml:"container_prefix" env:"WEBTOPUI_CONTAINER_PREFIX"`
	// ImageCheckInterval is how often installed images are checked for updates (0 = never).
	ImageCheckInterval time.Duration `yaml:"image_check_interval" env:"WEBTOPUI_IMAGE_CHECK_INTERVAL"`
	// BindMountRoots are the host directories volume mappings may bind-mount
	// from (with templates such as /srv/home/{username}). Empty disables bind mappings.
	BindMountRoots []string `yaml:"bind_mount_roots" env:"WEBTOPUI_BIND_MOUNT_ROOTS"`
}

// ClusterConfig is the scale-out part of a manager replica (ADR 0024).
type ClusterConfig struct {
	// AgentListen is the TLS endpoint agents connect to (enrollment,
	// heartbeats, the tunnel). Empty disables agents.
	AgentListen string `yaml:"agent_listen" env:"WEBTOPUI_CLUSTER_LISTEN"`
	// AgentAdvertise is the host:port agents dial to reach this replica.
	// Defaults to the host name of the public URL and the listen port.
	AgentAdvertise string `yaml:"agent_advertise" env:"WEBTOPUI_CLUSTER_ADVERTISE"`
	// ReplicaID names this replica ("" = generated and kept in the data dir).
	ReplicaID string `yaml:"replica_id" env:"WEBTOPUI_REPLICA_ID"`
	// Zone is the name or ID of the zone this replica prefers after the
	// user's choice and the zone policy ("" = no preference).
	Zone string `yaml:"zone" env:"WEBTOPUI_ZONE"`
	// LocalDocker runs sessions on the manager's own Docker host too. Turn
	// it off on replicas that should only manage agents.
	LocalDocker bool `yaml:"local_docker" env:"WEBTOPUI_LOCAL_DOCKER"`
	// LocalHostName is the name of the local Docker host in the host list.
	LocalHostName string `yaml:"local_host_name" env:"WEBTOPUI_LOCAL_HOST_NAME"`
	// StorageRoot is where storage mounts appear on the local Docker host;
	// it must be on a shared mount (/run is on systemd hosts).
	StorageRoot string `yaml:"storage_root" env:"WEBTOPUI_STORAGE_ROOT"`
	// AgentImage is the image join commands and autoscaled hosts run the
	// agent from; agents must be able to pull it (or have it already).
	AgentImage string `yaml:"agent_image" env:"WEBTOPUI_AGENT_IMAGE"`
}

type BootstrapConfig struct {
	// When both are set and no user exists, this admin is created at start.
	AdminUsername string `yaml:"admin_username" env:"WEBTOPUI_ADMIN_USERNAME"`
	AdminPassword string `yaml:"admin_password" env:"WEBTOPUI_ADMIN_PASSWORD"`
}

type LogConfig struct {
	Level  string `yaml:"level" env:"WEBTOPUI_LOG_LEVEL"`   // debug|info|warn|error
	Format string `yaml:"format" env:"WEBTOPUI_LOG_FORMAT"` // text|json
}

type SecurityConfig struct {
	PasswordMinLength int `yaml:"password_min_length" env:"WEBTOPUI_PASSWORD_MIN_LENGTH"`
	// LockoutThreshold failed logins lock the account for LockoutDuration (0 disables).
	LockoutThreshold int           `yaml:"lockout_threshold" env:"WEBTOPUI_LOCKOUT_THRESHOLD"`
	LockoutDuration  time.Duration `yaml:"lockout_duration" env:"WEBTOPUI_LOCKOUT_DURATION"`
	// LoginLifetime is the absolute lifetime of a dashboard login.
	LoginLifetimeStr string `yaml:"login_lifetime" env:"WEBTOPUI_LOGIN_LIFETIME"`
	// LoginIdleTimeout ends a dashboard login unused for this long.
	LoginIdleStr string `yaml:"login_idle_timeout" env:"WEBTOPUI_LOGIN_IDLE_TIMEOUT"`
}

// Default returns the built-in defaults.
func Default() *Config {
	return &Config{
		Listen:        ":8080",
		WebhookListen: ":8082",
		PublicURL:     "http://localhost:8080",
		DataDir:       "/data",
		Routing:       RoutingConfig{Mode: RoutingSubdomain},
		TLS:           TLSConfig{Mode: TLSOff},
		Docker: DockerConfig{
			Host:               "unix:///var/run/docker.sock",
			SessionNetworkPool: "10.213.0.0/16",
			SessionSubnetBits:  28,
			InstanceID:         "default",
			ContainerPrefix:    "webtopui",
			ImageCheckInterval: 6 * time.Hour,
		},
		Log: LogConfig{Level: "info", Format: "text"},
		Egress: EgressConfig{
			Listen:       ":3128",
			DNSListen:    ":53",
			GluetunImage: DefaultGluetunImage,
		},
		Usage: UsageConfig{Timezone: "UTC"},
		Cluster: ClusterConfig{
			AgentListen: ":8444",
			LocalDocker: true,
			StorageRoot: "/run/webtopui/storage",
			AgentImage:  "webtopui:latest",
		},
		Security: SecurityConfig{
			PasswordMinLength: 10,
			LockoutThreshold:  5,
			LockoutDuration:   15 * time.Minute,
			LoginLifetimeStr:  "168h",
			LoginIdleStr:      "24h",
		},
	}
}

// Load reads path (optional; "" skips the file) then applies the environment.
func Load(path string) (*Config, error) {
	cfg := Default()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("read config: %w", err)
			}
		} else if err := yaml.Unmarshal(b, cfg); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	if err := applyEnv(reflect.ValueOf(cfg).Elem(), os.LookupEnv); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// applyEnv walks struct fields tagged `env:"NAME"` and sets them from lookup.
func applyEnv(v reflect.Value, lookup func(string) (string, bool)) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		fv := v.Field(i)
		if !f.IsExported() {
			continue
		}
		if f.Type.Kind() == reflect.Struct && f.Tag.Get("env") == "" {
			if err := applyEnv(fv, lookup); err != nil {
				return err
			}
			continue
		}
		name := f.Tag.Get("env")
		if name == "" {
			continue
		}
		raw, ok := lookup(name)
		if !ok {
			// Docker-secrets style: NAME_FILE points to a file holding the value.
			p, okf := lookup(name + "_FILE")
			if !okf {
				continue
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return fmt.Errorf("%s_FILE: %w", name, err)
			}
			raw = strings.TrimRight(string(b), "\r\n")
		}
		if err := setField(fv, raw); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	return nil
}

func setField(fv reflect.Value, raw string) error {
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Int:
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return err
		}
		fv.SetInt(int64(n))
	case reflect.Int64:
		if fv.Type() == reflect.TypeOf(time.Duration(0)) {
			d, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil {
				return err
			}
			fv.SetInt(int64(d))
			return nil
		}
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			return err
		}
		fv.SetInt(n)
	case reflect.Bool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case reflect.Slice:
		if fv.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported slice type")
		}
		var out []string
		for _, s := range strings.Split(raw, ",") {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
		fv.Set(reflect.ValueOf(out))
	default:
		return fmt.Errorf("unsupported kind %s", fv.Kind())
	}
	return nil
}

// Validate checks values and fills derived fields.
func (c *Config) Validate() error {
	u, err := url.Parse(strings.TrimRight(c.PublicURL, "/"))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("public_url must be an absolute http(s) URL, got %q", c.PublicURL)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("public_url must not have a path (serve webtopUI at the root of its host)")
	}
	u.Path = ""
	c.Public = u

	switch c.Routing.Mode {
	case RoutingSubdomain:
		if c.Routing.SessionDomain == "" {
			c.Routing.SessionDomain = u.Hostname()
		}
		c.Routing.SessionDomain = strings.ToLower(strings.Trim(c.Routing.SessionDomain, "."))
		if _, _, err := net.SplitHostPort(c.Routing.SessionDomain); err == nil {
			return fmt.Errorf("routing.session_domain must be a bare domain without a port")
		}
	case RoutingPath:
	default:
		return fmt.Errorf("routing.mode must be %q or %q", RoutingSubdomain, RoutingPath)
	}

	switch c.TLS.Mode {
	case TLSOff:
	case TLSManual:
		if c.TLS.CertFile == "" || c.TLS.KeyFile == "" {
			return fmt.Errorf("tls.mode=manual needs tls.cert_file and tls.key_file")
		}
	case TLSSelfSigned:
	case TLSACME:
		if c.Routing.Mode == RoutingSubdomain && c.TLS.ACME.DNSProvider == "" {
			return fmt.Errorf("tls.mode=acme with subdomain routing needs tls.acme.dns_provider (wildcard certificates need DNS-01)")
		}
		if c.TLS.ACME.DNSProvider != "" && c.TLS.ACME.DNSProvider != "cloudflare" {
			return fmt.Errorf("tls.acme.dns_provider %q is not supported (supported: cloudflare)", c.TLS.ACME.DNSProvider)
		}
	default:
		return fmt.Errorf("tls.mode must be off, selfsigned, manual or acme")
	}
	if c.TLS.Mode != TLSOff && u.Scheme != "https" {
		return fmt.Errorf("public_url must be https:// when tls.mode is %s", c.TLS.Mode)
	}

	if c.DatabaseURL == "" {
		return fmt.Errorf("database_url (WEBTOPUI_DATABASE_URL) is required")
	}

	c.TrustedPrefix = nil
	for _, s := range c.TrustedProxies {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, err2 := netip.ParseAddr(s)
			if err2 != nil {
				return fmt.Errorf("trusted_proxies: %q is not a CIDR or IP", s)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		c.TrustedPrefix = append(c.TrustedPrefix, p.Masked())
	}

	pool, err := netip.ParsePrefix(c.Docker.SessionNetworkPool)
	if err != nil || !pool.Addr().Is4() {
		return fmt.Errorf("docker.session_network_pool must be an IPv4 CIDR, got %q", c.Docker.SessionNetworkPool)
	}
	if c.Docker.SessionSubnetBits < pool.Bits() || c.Docker.SessionSubnetBits > 29 {
		return fmt.Errorf("docker.session_subnet_bits must be between %d and 29", pool.Bits())
	}
	c.SessionPool = pool.Masked()
	if !validName(c.Docker.InstanceID) || !validName(c.Docker.ContainerPrefix) {
		return fmt.Errorf("docker.instance_id and docker.container_prefix may only contain a-z, 0-9 and -")
	}

	if c.Security.PasswordMinLength < 8 {
		return fmt.Errorf("security.password_min_length must be at least 8")
	}
	if c.LoginLifetime, err = time.ParseDuration(c.Security.LoginLifetimeStr); err != nil || c.LoginLifetime <= 0 {
		return fmt.Errorf("security.login_lifetime: invalid duration %q", c.Security.LoginLifetimeStr)
	}
	if c.LoginIdle, err = time.ParseDuration(c.Security.LoginIdleStr); err != nil || c.LoginIdle <= 0 {
		return fmt.Errorf("security.login_idle_timeout: invalid duration %q", c.Security.LoginIdleStr)
	}
	if c.WebhookListen != "" {
		if _, p, err := net.SplitHostPort(c.WebhookListen); err != nil || p == "" {
			return fmt.Errorf("webhook_listen must be host:port or :port, got %q", c.WebhookListen)
		}
		// The listeners share the manager's network namespace.
		port := func(addr string) string { _, p, _ := net.SplitHostPort(addr); return p }
		if wp := port(c.WebhookListen); wp == port(c.Listen) || (c.TLS.HTTPListen != "" && wp == port(c.TLS.HTTPListen)) {
			return fmt.Errorf("webhook_listen %q uses the same port as listen or tls.http_listen", c.WebhookListen)
		}
	}
	if c.Cluster.AgentListen != "" {
		if _, p, err := net.SplitHostPort(c.Cluster.AgentListen); err != nil || p == "" {
			return fmt.Errorf("cluster.agent_listen must be host:port or :port, got %q", c.Cluster.AgentListen)
		}
	}
	if c.Cluster.AgentAdvertise != "" {
		if h, p, err := net.SplitHostPort(c.Cluster.AgentAdvertise); err != nil || h == "" || p == "" {
			return fmt.Errorf("cluster.agent_advertise must be host:port, got %q", c.Cluster.AgentAdvertise)
		}
	}
	if c.Cluster.ReplicaID != "" && !validName(c.Cluster.ReplicaID) {
		return fmt.Errorf("cluster.replica_id may only contain a-z, 0-9 and -")
	}
	if r := c.Cluster.StorageRoot; !strings.HasPrefix(r, "/") || strings.Count(strings.TrimSuffix(r, "/"), "/") < 2 {
		return fmt.Errorf("cluster.storage_root must be an absolute directory at least two levels deep, got %q", r)
	}
	for _, r := range c.Docker.BindMountRoots {
		if !strings.HasPrefix(r, "/") || r == "/" {
			return fmt.Errorf("docker.bind_mount_roots: %q must be an absolute directory other than /", r)
		}
	}
	ports := map[string]string{}
	port := func(addr string) string { _, p, _ := net.SplitHostPort(addr); return p }
	for name, addr := range map[string]string{"listen": c.Listen, "tls.http_listen": c.TLS.HTTPListen,
		"webhook_listen": c.WebhookListen, "egress.listen": c.Egress.Listen, "cluster.agent_listen": c.Cluster.AgentListen} {
		if addr == "" {
			continue
		}
		p := port(addr)
		if other, dup := ports[p]; dup {
			return fmt.Errorf("%s and %s use the same port %s", name, other, p)
		}
		ports[p] = name
	}
	for name, addr := range map[string]string{"egress.listen": c.Egress.Listen, "egress.dns_listen": c.Egress.DNSListen} {
		if addr == "" {
			continue
		}
		if _, p, err := net.SplitHostPort(addr); err != nil || p == "" {
			return fmt.Errorf("%s must be host:port or :port, got %q", name, addr)
		}
	}
	c.EgressAllowed = nil
	for _, s := range c.Egress.AllowedNetworks {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return fmt.Errorf("egress.allowed_networks: %q is not a CIDR", s)
		}
		c.EgressAllowed = append(c.EgressAllowed, p.Masked())
	}
	if c.Egress.GluetunImage == "" { // compose passes unset variables as ""
		c.Egress.GluetunImage = DefaultGluetunImage
	}
	if c.Usage.Timezone == "" {
		c.Usage.Timezone = "UTC"
	}
	if c.UsageLoc, err = time.LoadLocation(c.Usage.Timezone); err != nil {
		return fmt.Errorf("usage.timezone: %v", err)
	}
	if c.Metrics.Token != "" && len(c.Metrics.Token) < 16 {
		return fmt.Errorf("metrics.token must be at least 16 characters")
	}
	if (c.Bootstrap.AdminUsername == "") != (c.Bootstrap.AdminPassword == "") {
		return fmt.Errorf("bootstrap.admin_username and bootstrap.admin_password must be set together")
	}
	return nil
}

func validName(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// Secure reports whether the dashboard is served over HTTPS.
func (c *Config) Secure() bool { return c.Public.Scheme == "https" }

// PublicOrigin is the dashboard origin, e.g. https://webtop.example.com.
func (c *Config) PublicOrigin() string { return c.Public.Scheme + "://" + c.Public.Host }

// SessionHost is the host (with port, if the public URL has one) of a session in subdomain mode.
func (c *Config) SessionHost(sessionID string) string {
	h := sessionID + "." + c.Routing.SessionDomain
	if p := c.Public.Port(); p != "" {
		h = net.JoinHostPort(h, p)
	}
	return h
}

// SessionOrigin is the browser origin of a session.
func (c *Config) SessionOrigin(sessionID string) string {
	if c.Routing.Mode == RoutingPath {
		return c.PublicOrigin()
	}
	return c.Public.Scheme + "://" + c.SessionHost(sessionID)
}

// SessionPathPrefix is the path prefix of a session in path mode.
func SessionPathPrefix(sessionID string) string { return "/s/" + sessionID + "/" }

// EgressPort is the port of the egress proxy ("" when disabled).
func (c *Config) EgressPort() string {
	if c.Egress.Listen == "" {
		return ""
	}
	_, p, _ := net.SplitHostPort(c.Egress.Listen)
	return p
}

// WebhookPort is the port of WebhookListen ("" when disabled).
func (c *Config) WebhookPort() string {
	if c.WebhookListen == "" {
		return ""
	}
	_, p, _ := net.SplitHostPort(c.WebhookListen)
	return p
}
