package autoscale

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// pveTag marks the VMs webtopUI created; only those are listed, read
	// and deleted.
	pveTag = "webtopui"
	// pveDescHeader starts the description of a VM webtopUI created; the
	// creation time follows, then one key=value line per label.
	pveDescHeader = "webtopUI autoscaled host, created "
	// smbiosMaxLen is Proxmox's limit on the smbios1 property.
	smbiosMaxLen = 512
)

// proxmox talks to the Proxmox VE API of one node.
type proxmox struct {
	hc       *http.Client
	base     string // https://host:8006/api2/json
	auth     string // PVEAPIToken=user@realm!name=secret
	node     string
	template int
	full     bool
	storage  string
	pool     string
	cores    int
	memoryMB int
	poll     time.Duration // longest pause between two task polls
	now      func() time.Time
}

func newProxmox(s settings, hc *http.Client) (*proxmox, error) {
	c, err := tlsClient(hc, s.str("ca_cert"), s.bool("insecure_skip_verify"))
	if err != nil {
		return nil, fmt.Errorf("proxmox: %w", err)
	}
	base := strings.TrimSuffix(strings.TrimRight(s.str("url"), "/"), "/api2/json")
	return &proxmox{hc: c, base: base + "/api2/json",
		auth: "PVEAPIToken=" + s.str("token_id") + "=" + s.secret("token_secret"),
		node: s.str("node"), template: s.int("template_vmid"), full: s.bool("full_clone"),
		storage: s.str("storage"), pool: s.str("pool"), cores: s.int("cores"), memoryMB: s.int("memory_mb"),
		poll: 2 * time.Second, now: time.Now}, nil
}

func (p *proxmox) Kind() string { return KindProxmox }

func (p *proxmox) nodePath() string { return "/nodes/" + url.PathEscape(p.node) }

func (p *proxmox) vmPath(vmid int) string { return p.nodePath() + "/qemu/" + strconv.Itoa(vmid) }

// Create clones the template into a new VM, sets its SMBIOS serial to the
// boot payload (which BootScript reads), its tags, its description (the
// labels, for List) and its size, then starts it. A VM that fails after the
// clone is destroyed again.
func (p *proxmox) Create(ctx context.Context, req HostRequest) (*Instance, error) {
	if err := checkHostName(req.Name); err != nil {
		return nil, err
	}
	created := p.now().UTC().Truncate(time.Second)
	desc, err := pveDescription(req.Labels, created)
	if err != nil {
		return nil, err
	}
	conf := url.Values{"tags": {pveTags(req.Labels)}, "description": {desc}}
	if req.Boot != "" {
		v, err := smbios1(req.Boot)
		if err != nil {
			return nil, err
		}
		conf.Set("smbios1", v)
	}
	if p.cores > 0 {
		conf.Set("cores", strconv.Itoa(p.cores))
	}
	if p.memoryMB > 0 {
		conf.Set("memory", strconv.Itoa(p.memoryMB))
	}

	var vmid int
	var task string
	for attempt := 1; ; attempt++ {
		id, err := p.nextID(ctx)
		if err != nil {
			return nil, err
		}
		task, err = p.clone(ctx, id, req.Name)
		if err == nil {
			vmid = id
			break
		}
		// Another client took the same free ID first: take the next one.
		if attempt < 3 && strings.Contains(err.Error(), "already exists") {
			continue
		}
		return nil, err
	}
	if err := p.setup(ctx, vmid, task, conf); err != nil {
		// Remove the VM again, once a clone still running (ctx expired)
		// has released its lock.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		_ = p.wait(cctx, task)
		if derr := p.destroy(cctx, vmid); derr != nil {
			return nil, fmt.Errorf("%w (and removing VM %d failed: %v)", err, vmid, derr)
		}
		return nil, err
	}
	labels := make(map[string]string, len(req.Labels))
	for k, v := range req.Labels {
		labels[k] = v
	}
	return &Instance{ID: strconv.Itoa(vmid), Name: req.Name, Status: "running", Labels: labels, CreatedAt: created}, nil
}

func (p *proxmox) nextID(ctx context.Context) (int, error) {
	var id pveInt
	if err := p.call(ctx, http.MethodGet, "/cluster/nextid", nil, &id); err != nil {
		return 0, err
	}
	if id < 100 {
		return 0, fmt.Errorf("proxmox: GET /cluster/nextid: unexpected answer %d", id)
	}
	return int(id), nil
}

func (p *proxmox) clone(ctx context.Context, vmid int, name string) (string, error) {
	f := url.Values{"newid": {strconv.Itoa(vmid)}, "name": {name}, "full": {"0"}}
	if p.full {
		f.Set("full", "1")
		if p.storage != "" {
			f.Set("storage", p.storage)
		}
	}
	if p.pool != "" {
		f.Set("pool", p.pool)
	}
	var task string
	err := p.call(ctx, http.MethodPost, p.vmPath(p.template)+"/clone", f, &task)
	return task, err
}

// setup waits for the clone, then configures and starts the VM.
func (p *proxmox) setup(ctx context.Context, vmid int, cloneTask string, conf url.Values) error {
	if err := p.wait(ctx, cloneTask); err != nil {
		return fmt.Errorf("proxmox: clone template %d to VM %d: %w", p.template, vmid, err)
	}
	var task string
	if err := p.call(ctx, http.MethodPost, p.vmPath(vmid)+"/config", conf, &task); err != nil {
		return err
	}
	if err := p.wait(ctx, task); err != nil {
		return fmt.Errorf("proxmox: configure VM %d: %w", vmid, err)
	}
	task = ""
	if err := p.call(ctx, http.MethodPost, p.vmPath(vmid)+"/status/start", nil, &task); err != nil {
		return err
	}
	if err := p.wait(ctx, task); err != nil {
		return fmt.Errorf("proxmox: start VM %d: %w", vmid, err)
	}
	return nil
}

// Delete stops and destroys a VM (with its disks and its jobs). A missing
// VM, or one that is not a webtopUI host (its ID was reused), means the
// instance is gone: that is not an error.
func (p *proxmox) Delete(ctx context.Context, id string) error {
	vmid, err := parseVMID(id)
	if err != nil {
		return err
	}
	c, err := p.config(ctx, vmid)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !p.owned(vmid, c) {
		return nil
	}
	return p.destroy(ctx, vmid)
}

func (p *proxmox) destroy(ctx context.Context, vmid int) error {
	var task string
	if err := p.call(ctx, http.MethodPost, p.vmPath(vmid)+"/status/stop", nil, &task); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		// Otherwise go on: stopping a stopped VM is fine, and a VM that
		// really failed to stop makes the destroy below fail.
	} else {
		_ = p.wait(ctx, task)
	}
	task = ""
	q := url.Values{"purge": {"1"}, "destroy-unreferenced-disks": {"1"}}
	if err := p.call(ctx, http.MethodDelete, p.vmPath(vmid), q, &task); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if err := p.wait(ctx, task); err != nil {
		if isMissing(err.Error()) {
			return nil
		}
		return fmt.Errorf("proxmox: destroy VM %d: %w", vmid, err)
	}
	return nil
}

// Get returns a webtopUI VM (ErrNotFound when it is missing or is not a
// webtopUI host). The IP comes from the QEMU guest agent, when it runs.
func (p *proxmox) Get(ctx context.Context, id string) (*Instance, error) {
	vmid, err := parseVMID(id)
	if err != nil {
		return nil, err
	}
	c, err := p.config(ctx, vmid)
	if err != nil {
		return nil, err
	}
	if !p.owned(vmid, c) {
		return nil, ErrNotFound
	}
	var st struct {
		Status string `json:"status"`
	}
	if err := p.call(ctx, http.MethodGet, p.vmPath(vmid)+"/status/current", nil, &st); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	labels, created := parseDescription(c.Description)
	in := &Instance{ID: strconv.Itoa(vmid), Name: c.Name, Status: st.Status, Labels: labels, CreatedAt: created}
	if st.Status == "running" {
		in.IP = p.guestIP(ctx, vmid)
	}
	return in, nil
}

// List returns the webtopUI VMs of the node that carry all of labels. It
// leaves IP empty (one guest-agent call per VM would be slow); Get fills it.
func (p *proxmox) List(ctx context.Context, labels map[string]string) ([]Instance, error) {
	var vms []struct {
		VMID     pveInt  `json:"vmid"`
		Name     string  `json:"name"`
		Status   string  `json:"status"`
		Tags     string  `json:"tags"`
		Template pveBool `json:"template"`
	}
	if err := p.call(ctx, http.MethodGet, p.nodePath()+"/qemu", nil, &vms); err != nil {
		return nil, err
	}
	sort.Slice(vms, func(i, j int) bool { return vms[i].VMID < vms[j].VMID })
	var list []Instance
	for _, vm := range vms {
		vmid := int(vm.VMID)
		if bool(vm.Template) || vmid == p.template || !hasTag(vm.Tags, pveTag) {
			continue
		}
		c, err := p.config(ctx, vmid)
		if errors.Is(err, ErrNotFound) {
			continue // deleted meanwhile
		}
		if err != nil {
			return nil, err
		}
		if !p.owned(vmid, c) {
			continue
		}
		l, created := parseDescription(c.Description)
		if !hasLabels(l, labels) {
			continue
		}
		name := c.Name
		if name == "" {
			name = vm.Name
		}
		list = append(list, Instance{ID: strconv.Itoa(vmid), Name: name, Status: vm.Status, Labels: l, CreatedAt: created})
	}
	return list, nil
}

type pveConfig struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Tags        string  `json:"tags"`
	Template    pveBool `json:"template"`
}

func (p *proxmox) config(ctx context.Context, vmid int) (pveConfig, error) {
	var c pveConfig
	err := p.call(ctx, http.MethodGet, p.vmPath(vmid)+"/config", nil, &c)
	if errors.Is(err, ErrNotFound) {
		return c, ErrNotFound
	}
	return c, err
}

// owned reports whether a VM is a webtopUI host (never the template).
func (p *proxmox) owned(vmid int, c pveConfig) bool {
	return vmid != p.template && !bool(c.Template) && hasTag(c.Tags, pveTag)
}

// guestIP asks the QEMU guest agent for the VM's first IPv4 address outside
// loopback, link-local and container interfaces ("" when unknown).
func (p *proxmox) guestIP(ctx context.Context, vmid int) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out struct {
		Result []struct {
			Name string `json:"name"`
			IPs  []struct {
				Type string `json:"ip-address-type"`
				Addr string `json:"ip-address"`
			} `json:"ip-addresses"`
		} `json:"result"`
	}
	if p.call(ctx, http.MethodGet, p.vmPath(vmid)+"/agent/network-get-interfaces", nil, &out) != nil {
		return ""
	}
	for _, ifc := range out.Result {
		if ifc.Name == "lo" || hasAnyPrefix(ifc.Name, "docker", "br-", "veth", "virbr", "cni", "flannel", "cali") {
			continue
		}
		for _, a := range ifc.IPs {
			ip := net.ParseIP(a.Addr)
			if a.Type != "ipv4" || ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			return a.Addr
		}
	}
	return ""
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// wait polls a task until it stops, and fails unless it ended OK (or with
// warnings only). It tolerates two failed polls in a row.
func (p *proxmox) wait(ctx context.Context, upid string) error {
	if upid == "" {
		return nil // the call ran synchronously
	}
	node := p.node
	parts := strings.Split(upid, ":")
	if len(parts) > 2 && parts[0] == "UPID" && parts[1] != "" {
		node = parts[1]
	}
	name := upid
	if len(parts) > 6 {
		name = strings.TrimSpace(parts[5] + " " + parts[6])
	}
	path := "/nodes/" + url.PathEscape(node) + "/tasks/" + url.PathEscape(upid) + "/status"
	delay := min(200*time.Millisecond, p.poll)
	fails := 0
	for {
		var st struct {
			Status     string `json:"status"`
			ExitStatus string `json:"exitstatus"`
		}
		err := p.call(ctx, http.MethodGet, path, nil, &st)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return fmt.Errorf("task %s: %w", name, ctx.Err())
			}
			if fails++; fails >= 3 {
				return fmt.Errorf("task %s: %w", name, err)
			}
		case st.Status == "stopped":
			if st.ExitStatus == "OK" || strings.HasPrefix(st.ExitStatus, "WARNINGS") {
				return nil
			}
			return fmt.Errorf("task %s failed: %s", name, trimMessage(st.ExitStatus))
		default:
			fails = 0
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("task %s: %w", name, ctx.Err())
		case <-time.After(delay):
		}
		delay = min(delay*2, p.poll)
	}
}

// call sends a request (params form-encoded in the body of a POST or PUT,
// in the query string otherwise) and decodes the "data" member of a 2xx
// answer into out (when not nil).
func (p *proxmox) call(ctx context.Context, method, path string, params url.Values, out any) error {
	op := method + " " + path
	u := p.base + path
	var body io.Reader
	form := method == http.MethodPost || method == http.MethodPut
	if form {
		body = strings.NewReader(params.Encode())
	} else if len(params) > 0 {
		u += "?" + params.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return fmt.Errorf("proxmox: %s: %w", op, err)
	}
	req.Header.Set("Authorization", p.auth)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if form {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := p.hc.Do(req)
	if err != nil {
		return fmt.Errorf("proxmox: %s: %w", op, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return fmt.Errorf("proxmox: %s: read the answer: %w", op, err)
	}
	if resp.StatusCode/100 != 2 {
		return pveError(op, resp, data)
	}
	if out == nil {
		return nil
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("proxmox: %s: decode the answer: %w", op, err)
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return nil
	}
	if err := json.Unmarshal(env.Data, out); err != nil {
		return fmt.Errorf("proxmox: %s: decode the answer: %w", op, err)
	}
	return nil
}

// pveError builds an *APIError. Proxmox puts the message in the HTTP reason
// phrase ("500 Configuration file '…' does not exist"), parameter errors in
// the body's "errors" object and, on newer versions, a "message".
func pveError(op string, resp *http.Response, data []byte) *APIError {
	e := &APIError{Provider: KindProxmox, Op: op, StatusCode: resp.StatusCode}
	var msgs []string
	reason := strings.TrimSpace(strings.TrimPrefix(resp.Status, strconv.Itoa(resp.StatusCode)))
	if reason != "" && reason != http.StatusText(resp.StatusCode) {
		msgs = append(msgs, reason)
	}
	var x struct {
		Message string         `json:"message"`
		Errors  map[string]any `json:"errors"`
	}
	if json.Unmarshal(data, &x) == nil {
		if m := strings.TrimSpace(x.Message); m != "" && m != reason {
			msgs = append(msgs, m)
		}
		for _, k := range sortedKeys(x.Errors) {
			msgs = append(msgs, k+": "+strings.TrimSpace(fmt.Sprint(x.Errors[k])))
		}
	}
	if resp.StatusCode/100 == 3 {
		msgs = append(msgs, "redirect to "+resp.Header.Get("Location")+" (use the final URL)")
	}
	e.Message = trimMessage(strings.Join(msgs, "; "))
	// Only an explicit "does not exist" counts: a bare 404 may come from a
	// proxy in front of a misconfigured URL, and Delete must not call that
	// gone.
	e.notFound = isMissing(e.Message)
	return e
}

func isMissing(msg string) bool {
	m := strings.ToLower(msg)
	return strings.Contains(m, "does not exist") || strings.Contains(m, "no such vm") ||
		strings.Contains(m, "unable to find configuration file")
}

func parseVMID(id string) (int, error) {
	n, err := strconv.Atoi(id)
	if err != nil || n < 100 || n > 999999999 || strconv.Itoa(n) != id {
		return 0, fmt.Errorf("proxmox: invalid VM id %q", id)
	}
	return n, nil
}

// pveInt decodes a number that Proxmox sends as a JSON number or string.
type pveInt int

func (n *pveInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("not a number: %s", b)
	}
	*n = pveInt(v)
	return nil
}

// pveBool decodes a Proxmox flag (0/1, as a number or string).
type pveBool bool

func (f *pveBool) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	*f = s == "1" || s == "true"
	return nil
}

// smbios1 builds the smbios1 property that carries the boot payload in the
// serial number (base64-encoded, as base64=1 requires; the guest reads the
// decoded value, i.e. boot itself) with a fresh SMBIOS UUID.
func smbios1(boot string) (string, error) {
	v := "base64=1,serial=" + base64.StdEncoding.EncodeToString([]byte(boot)) + ",uuid=" + randomUUID()
	if len(v) > smbiosMaxLen {
		return "", fmt.Errorf("proxmox: the boot payload does not fit in the SMBIOS serial number "+
			"(%d bytes encoded, the limit is %d): shorten the manager URL, the image name or the extra environment",
			len(v), smbiosMaxLen)
	}
	return v, nil
}

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (Go 1.24+)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// pveTags returns "webtopui;<label values…>" with the values made valid
// Proxmox tags (lower case letters, digits, _ + . -).
func pveTags(labels map[string]string) string {
	tags := []string{pveTag}
	seen := map[string]bool{pveTag: true}
	for _, k := range sortedKeys(labels) {
		if t := pveTagValue(labels[k]); t != "" && !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	return strings.Join(tags, ";")
}

func pveTagValue(v string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(v) {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '+' || r == '.' || r == '-') {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	s := strings.TrimLeft(b.String(), "-+.")
	if len(s) > 64 {
		s = s[:64]
	}
	return s
}

func hasTag(tags, tag string) bool {
	for _, t := range strings.FieldsFunc(tags, func(r rune) bool { return r == ';' || r == ',' || r == ' ' }) {
		if strings.EqualFold(t, tag) {
			return true
		}
	}
	return false
}

var pveLabelKeyRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)

// pveDescription renders the VM description: a header with the creation
// time, then one key=value line per label.
func pveDescription(labels map[string]string, created time.Time) (string, error) {
	var b strings.Builder
	b.WriteString(pveDescHeader + created.Format(time.RFC3339) + "\n")
	for _, k := range sortedKeys(labels) {
		v := labels[k]
		if !pveLabelKeyRe.MatchString(k) {
			return "", fmt.Errorf("proxmox: invalid label key %q", k)
		}
		if !utf8.ValidString(v) || strings.ContainsAny(v, "\r\n\x00") || len(v) > 256 {
			return "", fmt.Errorf("proxmox: invalid value for label %q", k)
		}
		b.WriteString(k + "=" + v + "\n")
	}
	return b.String(), nil
}

// parseDescription reads back what pveDescription wrote.
func parseDescription(desc string) (map[string]string, time.Time) {
	labels := map[string]string{}
	var created time.Time
	for _, line := range strings.Split(desc, "\n") {
		line = strings.TrimRight(line, "\r")
		if rest, ok := strings.CutPrefix(line, pveDescHeader); ok {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(rest)); err == nil {
				created = t
			}
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok && pveLabelKeyRe.MatchString(k) {
			labels[k] = v
		}
	}
	return labels, created
}
