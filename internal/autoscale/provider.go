// Package autoscale grows and shrinks the pool of Docker hosts of a zone
// (PLAN §4.5). A Provider creates and deletes virtual machines that boot
// into a running webtopui-agent; the boot payload (manager endpoint and join
// token) reaches them as cloud-init user data (Hetzner) or in the SMBIOS
// serial number (Proxmox, read by BootScript). Plan is the pure decision
// function: given the hosts of a zone, how many to create and which to
// delete.
//
// This package does no scheduling and keeps no state: the caller runs the
// loop, stores provider configurations and maps agents to instances.
package autoscale

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Provider creates and deletes Docker hosts that run the webtopUI agent.
type Provider interface {
	// Kind is the provider kind ("hetzner", "proxmox").
	Kind() string
	// Create creates and starts a host. It returns once the provider has
	// accepted it; the agent comes online later.
	Create(ctx context.Context, req HostRequest) (*Instance, error)
	// Delete removes a host. Deleting an instance that is already gone is
	// not an error.
	Delete(ctx context.Context, id string) error
	// Get returns a host, or ErrNotFound when it is gone.
	Get(ctx context.Context, id string) (*Instance, error)
	// List returns the hosts that carry all of labels.
	List(ctx context.Context, labels map[string]string) ([]Instance, error)
}

// ErrNotFound is returned by Provider.Get for an instance that does not
// exist (any more).
var ErrNotFound = errors.New("instance not found")

// HostRequest describes a host to create.
type HostRequest struct {
	Name     string            // DNS-safe host name, e.g. "webtopui-eu-3f2a1c"
	UserData string            // cloud-init user data (providers that support it)
	Boot     string            // compact boot payload for providers without cloud-init user data (Proxmox SMBIOS), see BootPayload
	Labels   map[string]string // provider labels/tags, e.g. webtopui-autoscale=<config id>
}

// Instance is a host as the provider reports it.
type Instance struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Status    string            `json:"status"`       // provider-specific (Hetzner: initializing, running, off, …; Proxmox: running, stopped)
	IP        string            `json:"ip,omitempty"` // public IPv4, else a private one; Proxmox needs the guest agent
	Labels    map[string]string `json:"labels,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
}

// APIError is an error answer from a provider's API.
type APIError struct {
	Provider   string // "hetzner" or "proxmox"
	Op         string // method and path, e.g. "POST /servers"
	StatusCode int
	Code       string // the provider's error code, when it sends one
	Message    string
	notFound   bool
}

func (e *APIError) Error() string {
	s := e.Provider + ": " + e.Op + ": "
	if e.Code != "" {
		s += e.Code + ": "
	}
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	return s + msg + " (HTTP " + strconv.Itoa(e.StatusCode) + ")"
}

// Is makes errors.Is(err, ErrNotFound) true when the answer says the
// addressed instance does not exist.
func (e *APIError) Is(target error) bool { return target == ErrNotFound && e.notFound }

// Provider kinds.
const (
	KindHetzner = "hetzner"
	KindProxmox = "proxmox"
)

// Field types.
const (
	FieldString   = "string"
	FieldInt      = "int"
	FieldBool     = "bool"
	FieldPassword = "password"
	FieldTextarea = "textarea"
	FieldSelect   = "select"
	FieldList     = "list" // comma-separated list of strings
)

// Field is one setting of a provider configuration, as the admin UI renders
// it. Secret fields travel in the secrets map (never in the configuration)
// and are not returned by the API once stored.
type Field struct {
	Key      string   `json:"key"`
	Label    string   `json:"label"`
	Help     string   `json:"help,omitempty"`
	Type     string   `json:"type"`
	Required bool     `json:"required"`
	Secret   bool     `json:"secret"`
	Default  any      `json:"default,omitempty"`
	Options  []string `json:"options,omitempty"`
}

// KindDef describes a provider kind and its settings.
type KindDef struct {
	Kind        string  `json:"kind"`
	Label       string  `json:"label"`
	Description string  `json:"description"`
	Fields      []Field `json:"fields"`
}

// Kinds is the catalog of provider kinds.
var Kinds = []KindDef{
	{
		Kind: KindHetzner, Label: "Hetzner Cloud",
		Description: "Servers in a Hetzner Cloud project, set up with cloud-init.",
		Fields: []Field{
			{Key: "token", Label: "API token", Type: FieldPassword, Required: true, Secret: true,
				Help: "A project API token with Read & Write permission (Security → API tokens)."},
			{Key: "server_type", Label: "Server type", Type: FieldString, Required: true,
				Help: "For example cx32, cpx41 or ccx23."},
			{Key: "image", Label: "Image", Type: FieldString, Required: true, Default: "ubuntu-24.04",
				Help: "Image name or ID. Docker is installed at first boot when the image lacks it."},
			{Key: "location", Label: "Location", Type: FieldString, Required: true,
				Help: "For example fsn1, nbg1, hel1, ash or hil."},
			{Key: "ssh_keys", Label: "SSH keys", Type: FieldList,
				Help: "Names or IDs of SSH keys of the project, comma-separated."},
			{Key: "networks", Label: "Networks", Type: FieldList,
				Help: "IDs of private networks to attach, comma-separated."},
			{Key: "firewalls", Label: "Firewalls", Type: FieldList,
				Help: "IDs of firewalls to apply, comma-separated."},
			{Key: "api_url", Label: "API URL", Type: FieldString,
				Help: "Leave empty for " + hetznerAPI + "."},
		},
	},
	{
		Kind: KindProxmox, Label: "Proxmox VE",
		Description: "Virtual machines cloned from a template on a Proxmox VE node. The template needs Docker and the webtopUI boot script.",
		Fields: []Field{
			{Key: "url", Label: "URL", Type: FieldString, Required: true,
				Help: "https://pve.example.com:8006"},
			{Key: "token_id", Label: "API token ID", Type: FieldString, Required: true,
				Help: "user@realm!name. It needs VM.Clone, VM.Allocate, VM.Config.*, VM.PowerMgmt and VM.Audit, and Datastore.AllocateSpace on the target storage."},
			{Key: "token_secret", Label: "API token secret", Type: FieldPassword, Required: true, Secret: true},
			{Key: "node", Label: "Node", Type: FieldString, Required: true,
				Help: "Node that runs the new VMs (the template must be on it)."},
			{Key: "template_vmid", Label: "Template VM ID", Type: FieldInt, Required: true,
				Help: "A VM template with Docker and the webtopUI boot script installed."},
			{Key: "full_clone", Label: "Full clone", Type: FieldBool, Default: true,
				Help: "Copy the disks. Linked clones are faster but depend on the template."},
			{Key: "storage", Label: "Storage", Type: FieldString,
				Help: "Target storage for full clones (empty = the template's)."},
			{Key: "pool", Label: "Resource pool", Type: FieldString},
			{Key: "cores", Label: "CPU cores", Type: FieldInt, Help: "Empty = the template's."},
			{Key: "memory_mb", Label: "Memory (MiB)", Type: FieldInt, Help: "Empty = the template's."},
			{Key: "insecure_skip_verify", Label: "Skip TLS verification", Type: FieldBool, Default: false,
				Help: "Accept any certificate. Prefer pasting the CA certificate below."},
			{Key: "ca_cert", Label: "CA certificate", Type: FieldTextarea,
				Help: "PEM certificate(s) to trust for the API, e.g. the cluster's /etc/pve/pve-root-ca.pem."},
		},
	},
}

// LookupKind returns the catalog entry of kind.
func LookupKind(kind string) (*KindDef, bool) {
	for i := range Kinds {
		if Kinds[i].Kind == kind {
			return &Kinds[i], true
		}
	}
	return nil, false
}

// maxValueLen bounds a setting (a textarea may hold a CA bundle).
const (
	maxValueLen    = 4096
	maxTextareaLen = 64 << 10
)

// Validate checks a provider configuration: config holds the non-secret
// fields (string, number or bool JSON values; a list is a comma-separated
// string or an array of strings), secrets the secret ones. With keepSecrets
// (an update), a secret absent from secrets keeps its stored value and is
// not checked; a present empty one clears it. The result maps field keys (or
// "kind") to messages; it is empty when the configuration is valid.
func Validate(kind string, config map[string]any, secrets map[string]string, keepSecrets bool) map[string]string {
	k, ok := LookupKind(kind)
	if !ok {
		return map[string]string{"kind": fmt.Sprintf("unknown provider kind %q", kind)}
	}
	errs := validateFields(k.Fields, config, secrets, keepSecrets)
	s := settings{kind: k, cfg: config, sec: secrets}
	switch kind {
	case KindHetzner:
		checkURL(errs, s, "api_url")
		for _, key := range []string{"networks", "firewalls"} {
			if errs[key] != "" {
				continue
			}
			for _, item := range s.list(key) {
				if n, err := strconv.ParseInt(item, 10, 64); err != nil || n <= 0 {
					errs[key] = fmt.Sprintf("%q is not an ID (a positive number)", item)
					break
				}
			}
		}
	case KindProxmox:
		checkURL(errs, s, "url")
		checkPattern(errs, s, "token_id", pveTokenIDRe, "must look like user@realm!name")
		checkPattern(errs, s, "node", pveNodeRe, "must be a node name")
		checkPattern(errs, s, "storage", pveIDRe, "must be a storage ID")
		checkPattern(errs, s, "pool", pveIDRe, "must be a pool ID")
		checkRange(errs, s, "template_vmid", 100, 999999999)
		checkRange(errs, s, "cores", 1, 512)
		checkRange(errs, s, "memory_mb", 16, 64<<20)
		if pemText := s.str("ca_cert"); pemText != "" && errs["ca_cert"] == "" {
			if _, err := certPool(pemText); err != nil {
				errs["ca_cert"] = err.Error()
			}
		}
	}
	return errs
}

var (
	pveTokenIDRe = regexp.MustCompile(`^[^\s@!:=]+@[A-Za-z][A-Za-z0-9._-]*![A-Za-z][A-Za-z0-9._-]*$`)
	pveNodeRe    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
	pveIDRe      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

func validateFields(fields []Field, cfg map[string]any, secrets map[string]string, keepSecrets bool) map[string]string {
	errs := map[string]string{}
	byKey := map[string]*Field{}
	for i := range fields {
		byKey[fields[i].Key] = &fields[i]
	}
	for key := range cfg {
		if f, ok := byKey[key]; !ok {
			errs[key] = "unknown field"
		} else if f.Secret {
			errs[key] = "is a secret; send it with the secrets"
		}
	}
	for key := range secrets {
		if f, ok := byKey[key]; !ok {
			errs[key] = "unknown field"
		} else if !f.Secret {
			errs[key] = "is not a secret; send it with the settings"
		}
	}
	for _, f := range fields {
		if errs[f.Key] != "" {
			continue
		}
		var v any
		present := false
		if f.Secret {
			var sv string
			sv, present = secrets[f.Key]
			if keepSecrets && !present {
				continue
			}
			v = sv
		} else {
			v, present = cfg[f.Key]
		}
		if !present || isEmpty(v) {
			if f.Required && f.Default == nil {
				errs[f.Key] = "is required"
			}
			continue
		}
		if msg := checkValue(f, v); msg != "" {
			errs[f.Key] = msg
		}
	}
	return errs
}

func isEmpty(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return x == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	}
	return false
}

func checkValue(f Field, v any) string {
	switch f.Type {
	case FieldInt:
		if _, ok := intValue(v); !ok {
			return "must be a whole number"
		}
		return ""
	case FieldBool:
		if _, ok := boolValue(v); !ok {
			return "must be true or false"
		}
		return ""
	case FieldList:
		items, ok := listValue(v)
		if !ok {
			return "must be a comma-separated list"
		}
		for _, it := range items {
			if msg := checkText(it, false); msg != "" {
				return msg
			}
		}
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return "must be a string"
	}
	if (len(s) > maxValueLen && f.Type != FieldTextarea) || len(s) > maxTextareaLen {
		return "is too long"
	}
	if msg := checkText(s, f.Type == FieldTextarea); msg != "" {
		return msg
	}
	if f.Type != FieldPassword && f.Type != FieldTextarea && strings.TrimSpace(s) != s {
		return "must not start or end with spaces"
	}
	if f.Type == FieldSelect {
		for _, o := range f.Options {
			if s == o {
				return ""
			}
		}
		return "must be one of " + strings.Join(f.Options, ", ")
	}
	return ""
}

func checkText(s string, multiline bool) string {
	if !utf8.ValidString(s) {
		return "must be valid UTF-8"
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			if multiline && (r == '\n' || r == '\r' || r == '\t') {
				continue
			}
			return "must not contain control characters or line breaks"
		}
	}
	return ""
}

func checkURL(errs map[string]string, s settings, key string) {
	v := s.str(key)
	if v == "" || errs[key] != "" {
		return
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		errs[key] = "must be an http(s)://host[:port][/path] URL"
	}
}

func checkPattern(errs map[string]string, s settings, key string, re *regexp.Regexp, msg string) {
	if v := s.str(key); v != "" && errs[key] == "" && !re.MatchString(v) {
		errs[key] = msg
	}
}

func checkRange(errs map[string]string, s settings, key string, lo, hi int64) {
	if errs[key] != "" || isEmpty(s.value(key)) {
		return
	}
	if n, _ := intValue(s.value(key)); n < lo || n > hi {
		errs[key] = fmt.Sprintf("must be between %d and %d", lo, hi)
	}
}

// settings reads a configuration, falling back to the fields' defaults.
type settings struct {
	kind *KindDef
	cfg  map[string]any
	sec  map[string]string
}

func (s settings) value(key string) any {
	if v, ok := s.cfg[key]; ok && !isEmpty(v) {
		return v
	}
	for _, f := range s.kind.Fields {
		if f.Key == key {
			return f.Default
		}
	}
	return nil
}

func (s settings) str(key string) string {
	v, _ := s.value(key).(string)
	return v
}

func (s settings) int(key string) int {
	n, _ := intValue(s.value(key))
	return int(n)
}

func (s settings) bool(key string) bool {
	b, _ := boolValue(s.value(key))
	return b
}

func (s settings) list(key string) []string {
	l, _ := listValue(s.value(key))
	return l
}

func (s settings) secret(key string) string { return s.sec[key] }

func intValue(v any) (int64, bool) {
	switch x := v.(type) {
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return int64(x), true
		}
	case int:
		return int64(x), true
	case int64:
		return x, true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n, err == nil
	}
	return 0, false
}

func boolValue(v any) (bool, bool) {
	switch x := v.(type) {
	case bool:
		return x, true
	case string:
		switch x {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return false, false
}

func listValue(v any) ([]string, bool) {
	var raw []string
	switch x := v.(type) {
	case nil:
		return nil, true
	case string:
		raw = strings.Split(x, ",")
	case []string:
		raw = x
	case []any:
		for _, it := range x {
			s, ok := it.(string)
			if !ok {
				if n, isNum := intValue(it); isNum {
					s = strconv.FormatInt(n, 10)
				} else {
					return nil, false
				}
			}
			raw = append(raw, s)
		}
	default:
		return nil, false
	}
	var out []string
	for _, s := range raw {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out, true
}

// New builds a provider from a validated configuration (see Validate). hc
// may be nil: providers then use a client with a 30 s timeout that does not
// follow redirects.
func New(kind string, config map[string]any, secrets map[string]string, hc *http.Client) (Provider, error) {
	if errs := Validate(kind, config, secrets, false); len(errs) > 0 {
		keys := make([]string, 0, len(errs))
		for k := range errs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		msgs := make([]string, len(keys))
		for i, k := range keys {
			msgs[i] = k + " " + errs[k]
		}
		return nil, fmt.Errorf("autoscale: invalid %s configuration: %s", kind, strings.Join(msgs, "; "))
	}
	k, _ := LookupKind(kind)
	s := settings{kind: k, cfg: config, sec: secrets}
	switch kind {
	case KindHetzner:
		return newHetzner(s, hc), nil
	case KindProxmox:
		return newProxmox(s, hc)
	}
	return nil, fmt.Errorf("autoscale: unknown provider kind %q", kind)
}

const userAgent = "webtopui-autoscale/1"

// maxAnswer bounds a provider answer read into memory.
const maxAnswer = 16 << 20

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 30 * time.Second,
		// A redirect would resend the credentials elsewhere: report it.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// tlsClient returns hc (or the default client) with a transport that trusts
// caPEM and/or skips verification.
func tlsClient(hc *http.Client, caPEM string, insecure bool) (*http.Client, error) {
	if hc == nil {
		hc = defaultHTTPClient()
	}
	if caPEM == "" && !insecure {
		return hc, nil
	}
	var base *http.Transport
	switch t := hc.Transport.(type) {
	case nil:
		base = http.DefaultTransport.(*http.Transport)
	case *http.Transport:
		base = t
	default:
		return nil, errors.New("the HTTP client's transport cannot take TLS settings")
	}
	tr := base.Clone()
	tc := &tls.Config{MinVersion: tls.VersionTLS12}
	if tr.TLSClientConfig != nil {
		tc = tr.TLSClientConfig.Clone()
	}
	if caPEM != "" {
		pool, err := certPool(caPEM)
		if err != nil {
			return nil, err
		}
		tc.RootCAs = pool
	}
	tc.InsecureSkipVerify = insecure //nolint:gosec // opt-in, for self-signed lab clusters
	tr.TLSClientConfig = tc
	c := *hc
	c.Transport = tr
	return &c, nil
}

// certPool returns the system roots plus the certificates of pemText.
func certPool(pemText string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	n := 0
	rest := []byte(pemText)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type != "CERTIFICATE" {
			continue
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			return nil, fmt.Errorf("has an invalid certificate: %v", err)
		}
		pool.AddCert(c)
		n++
	}
	if n == 0 {
		return nil, errors.New("must hold at least one PEM certificate")
	}
	return pool, nil
}

var hostNameRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func checkHostName(name string) error {
	if !hostNameRe.MatchString(name) {
		return fmt.Errorf("autoscale: invalid host name %q: want letters, digits and dashes (1-63)", name)
	}
	return nil
}

// hasLabels reports whether have carries every label of want.
func hasLabels(have, want map[string]string) bool {
	for k, v := range want {
		if hv, ok := have[k]; !ok || hv != v {
			return false
		}
	}
	return true
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// trimMessage shortens an error text taken from an answer body.
func trimMessage(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = s[:300] + "…"
	}
	return s
}
