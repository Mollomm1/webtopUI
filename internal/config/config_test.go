package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadFileThenEnv(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	os.WriteFile(file, []byte(`
public_url: https://desk.example.com
database_url: postgres://file
routing:
  mode: path
tls:
  mode: selfsigned
docker:
  image_check_interval: 2h
security:
  lockout_duration: 30m
`), 0o600)
	secret := filepath.Join(dir, "secret")
	os.WriteFile(secret, []byte(strings.Repeat("s", 40)+"\n"), 0o600)

	t.Setenv("WEBTOPUI_DATABASE_URL", "postgres://env")
	t.Setenv("WEBTOPUI_TRUSTED_PROXIES", " 10.0.0.0/8, 192.168.1.1 ,")
	t.Setenv("WEBTOPUI_SECRET_KEY_FILE", secret)
	t.Setenv("WEBTOPUI_LOCKOUT_THRESHOLD", "7")

	c, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabaseURL != "postgres://env" {
		t.Errorf("env must override the file: %q", c.DatabaseURL)
	}
	if c.Routing.Mode != RoutingPath || c.TLS.Mode != TLSSelfSigned || !c.Secure() {
		t.Errorf("file values not applied: %+v %+v", c.Routing, c.TLS)
	}
	if c.SecretKey != strings.Repeat("s", 40) {
		t.Errorf("_FILE secret = %q", c.SecretKey)
	}
	if len(c.TrustedPrefix) != 2 || c.TrustedPrefix[1].String() != "192.168.1.1/32" {
		t.Errorf("trusted proxies = %v", c.TrustedPrefix)
	}
	if c.Docker.ImageCheckInterval != 2*time.Hour || c.Security.LockoutDuration != 30*time.Minute ||
		c.Security.LockoutThreshold != 7 {
		t.Errorf("durations/ints: %v %v %d", c.Docker.ImageCheckInterval, c.Security.LockoutDuration,
			c.Security.LockoutThreshold)
	}
}

func TestMissingFileIsFine(t *testing.T) {
	t.Setenv("WEBTOPUI_DATABASE_URL", "postgres://env")
	if _, err := Load(filepath.Join(t.TempDir(), "absent.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejects(t *testing.T) {
	for name, tc := range map[string]struct {
		mut  func(*Config)
		want string
	}{
		"relative url":     {func(c *Config) { c.PublicURL = "webtop.lan" }, "public_url"},
		"url with path":    {func(c *Config) { c.PublicURL = "https://x.lan/webtop" }, "path"},
		"bad routing":      {func(c *Config) { c.Routing.Mode = "dns" }, "routing.mode"},
		"domain with port": {func(c *Config) { c.Routing.SessionDomain = "x.lan:443" }, "without a port"},
		"tls on http url":  {func(c *Config) { c.TLS.Mode = TLSSelfSigned }, "https://"},
		"manual no files":  {func(c *Config) { c.PublicURL = "https://x.lan"; c.TLS.Mode = TLSManual }, "cert_file"},
		"acme wildcard": {func(c *Config) {
			c.PublicURL = "https://x.lan"
			c.TLS.Mode = TLSACME
		}, "dns_provider"},
		"acme provider": {func(c *Config) {
			c.PublicURL = "https://x.lan"
			c.TLS.Mode = TLSACME
			c.TLS.ACME.DNSProvider = "route53"
		}, "not supported"},
		"no database":     {func(c *Config) { c.DatabaseURL = "" }, "database_url"},
		"bad proxy":       {func(c *Config) { c.TrustedProxies = []string{"lan"} }, "trusted_proxies"},
		"ipv6 pool":       {func(c *Config) { c.Docker.SessionNetworkPool = "fd00::/64" }, "IPv4"},
		"subnet too big":  {func(c *Config) { c.Docker.SessionSubnetBits = 12 }, "session_subnet_bits"},
		"bad instance id": {func(c *Config) { c.Docker.InstanceID = "Prod_1" }, "instance_id"},
		"half bootstrap":  {func(c *Config) { c.Bootstrap.AdminUsername = "admin" }, "set together"},
		"short passwords": {func(c *Config) { c.Security.PasswordMinLength = 6 }, "password_min_length"},
		"bad webhook":     {func(c *Config) { c.WebhookListen = "8082" }, "webhook_listen"},
		"webhook on http": {func(c *Config) { c.TLS.HTTPListen = ":8082" }, "same port"},
		"webhook on main": {func(c *Config) { c.WebhookListen = ":8080" }, "same port"},
		"bind root /":     {func(c *Config) { c.Docker.BindMountRoots = []string{"/"} }, "bind_mount_roots"},
		"bind relative":   {func(c *Config) { c.Docker.BindMountRoots = []string{"srv"} }, "bind_mount_roots"},
	} {
		t.Run(name, func(t *testing.T) {
			c := Default()
			c.DatabaseURL = "postgres://x"
			tc.mut(c)
			err := c.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want an error mentioning %q", err, tc.want)
			}
		})
	}
}

func TestOrigins(t *testing.T) {
	c := Default()
	c.DatabaseURL = "postgres://x"
	c.PublicURL = "https://Webtop.Example.com:8443/"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := c.PublicOrigin(); got != "https://Webtop.Example.com:8443" {
		t.Errorf("PublicOrigin = %q", got)
	}
	if c.Routing.SessionDomain != "webtop.example.com" {
		t.Errorf("SessionDomain = %q", c.Routing.SessionDomain)
	}
	if got := c.SessionOrigin("abcdefghijklmnop"); got != "https://abcdefghijklmnop.webtop.example.com:8443" {
		t.Errorf("SessionOrigin = %q", got)
	}
	c.Routing.Mode = RoutingPath
	if got := c.SessionOrigin("abcdefghijklmnop"); got != c.PublicOrigin() {
		t.Errorf("path-mode SessionOrigin = %q", got)
	}
}
