package gateways

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"webtopui/internal/docker"
	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// Labels of gateway containers and networks (besides the runtime's
// managed/instance/kind labels, with kind "egress").
const (
	KindEgress      = "egress"
	LabelGatewayID  = "webtopui.egress_gateway_id"
	LabelConfigHash = "webtopui.config_hash"
)

// Ports gluetun listens on inside its container.
const (
	ProxyPort   = 8888 // HTTP proxy (CONNECT and plain HTTP)
	ControlPort = 8000 // control server (public IP, VPN status)
	DNSPort     = 53   // DNS server (DNS over TLS through the tunnel)
)

// authFile is the control server's role file, written into the container
// before it starts.
const authFile = "/etc/webtopui/gluetun-auth.toml"

// proxyUser is the user name of gluetun's HTTP proxy.
const proxyUser = "webtopui"

// specVersion changes when webtopUI changes what it runs, so containers of
// an older version are recreated.
const specVersion = "1"

// gluetunSpec is what a gluetun gateway's container runs.
type gluetunSpec struct {
	image    string
	env      []string // KEY=VALUE, sorted
	authTOML []byte
	hash     string
	dns      bool
	pass     string // HTTP proxy password
	apiKey   string // control server API key
}

// derive returns a stable secret for gateway id (HMAC with the master key),
// so the proxy password and control server key need not be stored.
func (s *Supervisor) derive(purpose, id string) string {
	sig := s.keys.Sign("egress-gateway/"+purpose, id)
	return sig[strings.LastIndexByte(sig, '.')+1:]
}

// gluetunEnv is the container environment: the admin's variables, the
// secret ones, and what webtopUI needs (which validation keeps admins from
// setting).
func gluetunEnv(env, secret map[string]string, proxyPass string) map[string]string {
	out := map[string]string{
		// Release notes and update checks are noise in a managed container.
		"VERSION_INFORMATION": "off",
	}
	for k, v := range env {
		out[k] = v
	}
	for k, v := range secret {
		out[k] = v
	}
	for k, v := range map[string]string{
		"HTTPPROXY":                   "on",
		"HTTPPROXY_LISTENING_ADDRESS": ":" + strconv.Itoa(ProxyPort),
		"HTTPPROXY_USER":              proxyUser,
		"HTTPPROXY_PASSWORD":          proxyPass,
		// No Via / X-Forwarded-For with the session's address on plain HTTP.
		"HTTPPROXY_STEALTH":                        "on",
		"HTTPPROXY_LOG":                            "off",
		"HTTP_CONTROL_SERVER_ADDRESS":              ":" + strconv.Itoa(ControlPort),
		"HTTP_CONTROL_SERVER_AUTH_CONFIG_FILEPATH": authFile,
		"HTTP_CONTROL_SERVER_LOG":                  "off",
		// The firewall is what keeps traffic from leaving outside the tunnel.
		"FIREWALL_ENABLED_DISABLING_IT_SHOOTS_YOU_IN_YOUR_FOOT": "on",
		"SHADOWSOCKS":           "off",
		"PPROF_ENABLED":         "no",
		"HEALTH_SERVER_ADDRESS": "127.0.0.1:9999",
	} {
		out[k] = v
	}
	return out
}

// controlAuthTOML lets the API key read the VPN status and public address;
// every other control route (stopping the VPN, …) is refused.
func controlAuthTOML(apiKey string) []byte {
	return []byte(`# Written by webtopUI.
[[roles]]
name = "webtopui"
routes = ["GET /v1/publicip/ip", "GET /v1/vpn/status"]
auth = "apikey"
apikey = "` + apiKey + `"
`)
}

func isOff(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "no", "false", "0", "disable", "disabled":
		return true
	}
	return false
}

func (s *Supervisor) gluetunSpec(g *store.EgressGateway) (*gluetunSpec, error) {
	if s.keys == nil {
		return nil, errors.New("no secret keys")
	}
	secret, err := OpenSecretEnv(s.keys, g.ID, g.SecretEnc)
	if err != nil {
		return nil, err
	}
	sp := &gluetunSpec{image: g.Config.Image, pass: s.derive("proxy", g.ID), apiKey: s.derive("control", g.ID)}
	if sp.image == "" {
		sp.image = s.cfg.GluetunImage
	}
	env := gluetunEnv(g.Config.Env, secret, sp.pass)
	for _, k := range sortedKeys(env) {
		sp.env = append(sp.env, k+"="+env[k])
	}
	// gluetun ≤ v3.40 calls its DNS server DOT, later versions DNS_SERVER.
	sp.dns = !isOff(env["DOT"]) && !isOff(env["DNS_SERVER"])
	sp.authTOML = controlAuthTOML(sp.apiKey)

	h := sha256.New()
	_ = json.NewEncoder(h).Encode([]any{specVersion, sp.image, sp.env, string(sp.authTOML)})
	// Keyed, so the label does not let anyone test guesses of a secret.
	sp.hash = s.derive("config", hex.EncodeToString(h.Sum(nil)))[:32]
	return sp, nil
}

func shortID(id string) string {
	x := strings.ReplaceAll(id, "-", "")
	if len(x) > 12 {
		x = x[:12]
	}
	return x
}

func (s *Supervisor) containerName(id string) string {
	return s.rt.ContainerName("egress-" + shortID(id))
}
func (s *Supervisor) networkName(id string) string {
	return s.rt.ContainerName("egress-net-" + shortID(id))
}

func (s *Supervisor) labels(id string) map[string]string {
	l := s.rt.ManagedFilter(KindEgress)
	l[LabelGatewayID] = id
	return l
}

func (s *Supervisor) reconcileGluetun(ctx context.Context, st *gateway, g *store.EgressGateway) {
	fail := func(status, msg string) {
		s.mu.Lock()
		st.dialer, st.dns = nil, ""
		s.mu.Unlock()
		s.setHealth(ctx, st, store.EgressGatewayHealth{Status: status, Message: msg}, false)
	}
	if s.rt == nil {
		fail(store.EgressStatusError, ErrNoDocker.Error())
		return
	}
	sp, err := s.gluetunSpec(g)
	if err != nil {
		fail(store.EgressStatusError, err.Error())
		return
	}
	s.mu.Lock()
	recreate := st.recreate
	s.mu.Unlock()
	info, err := s.ensureGluetun(ctx, g, sp, recreate)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("egress gateway container", "gateway", g.Name, "err", err)
			fail(store.EgressStatusError, err.Error())
		}
		return
	}
	var deny []netip.Prefix
	if info.subnet.IsValid() {
		deny = append(deny, info.subnet)
	}
	d := &guardDialer{deny: deny, next: &connectDialer{
		proxyAddr: net.JoinHostPort(info.ip, strconv.Itoa(ProxyPort)), user: proxyUser, pass: sp.pass}}
	s.mu.Lock()
	if st.containerID != info.containerID {
		st.everHealthy = false
		st.nextCheck = time.Time{}
	}
	st.recreate = false
	st.hash, st.containerID, st.networkID, st.ip, st.subnet = sp.hash, info.containerID, info.networkID, info.ip, info.subnet
	st.startedAt, st.apiKey, st.dialer = info.startedAt, sp.apiKey, d
	st.dns = ""
	if sp.dns {
		st.dns = net.JoinHostPort(info.ip, strconv.Itoa(DNSPort))
	}
	cur := st.health.Status
	s.mu.Unlock()
	if info.created || cur == "" || cur == store.EgressStatusUnknown || cur == store.EgressStatusDisabled ||
		cur == store.EgressStatusError {
		s.setHealth(ctx, st, store.EgressGatewayHealth{Status: store.EgressStatusStarting, Message: "connecting"}, false)
	}
}

type containerInfo struct {
	containerID, networkID, ip string
	subnet                     netip.Prefix
	startedAt                  time.Time
	created                    bool
}

// ensureGluetun makes the gateway's network and an up-to-date running
// container exist, adopting what a previous manager left.
func (s *Supervisor) ensureGluetun(ctx context.Context, g *store.EgressGateway, sp *gluetunSpec, recreate bool) (*containerInfo, error) {
	dc := s.rt.Docker()
	info := &containerInfo{}
	var err error
	if info.networkID, info.subnet, err = s.ensureNetwork(ctx, g.ID); err != nil {
		return nil, err
	}
	cs, err := dc.ContainerList(ctx, s.labels(g.ID))
	if err != nil {
		return nil, fmt.Errorf("list containers: %w", err)
	}
	var cur *docker.ContainerSummary
	for i := range cs {
		c := &cs[i]
		if cur == nil && !recreate && c.Labels[LabelConfigHash] == sp.hash {
			cur = c
			continue
		}
		s.log.Info("removing egress gateway container", "gateway", g.Name, "container", c.ID[:12],
			"reason", map[bool]string{true: "restart", false: "configuration changed"}[recreate])
		if err := dc.ContainerRemove(ctx, c.ID); err != nil {
			return nil, fmt.Errorf("remove old container: %w", err)
		}
	}
	if cur == nil {
		id, err := s.createGluetun(ctx, g, sp, info.networkID)
		if err != nil {
			return nil, err
		}
		info.containerID, info.created = id, true
	} else {
		info.containerID = cur.ID
		switch cur.State {
		case "paused":
			if err := dc.ContainerUnpause(ctx, cur.ID); err != nil {
				return nil, fmt.Errorf("unpause container: %w", err)
			}
		case "created", "exited", "dead":
			if err := dc.ContainerStart(ctx, cur.ID); err != nil && !notModified(err) {
				return nil, fmt.Errorf("start container: %w", explainStart(err))
			}
		}
	}
	c, err := dc.ContainerInspect(ctx, info.containerID)
	if err != nil {
		return nil, fmt.Errorf("inspect container: %w", err)
	}
	for _, n := range c.NetworkSettings.Networks {
		if n.NetworkID == info.networkID {
			info.ip = n.IPAddress
		}
	}
	if info.ip == "" {
		return nil, errors.New("the gluetun container has no address on its network")
	}
	info.startedAt, _ = time.Parse(time.RFC3339Nano, c.State.StartedAt)
	return info, nil
}

func notModified(err error) bool {
	var ae *docker.APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotModified
}

func explainStart(err error) error {
	if strings.Contains(err.Error(), "/dev/net/tun") {
		return fmt.Errorf("%w (the Docker host needs the tun device /dev/net/tun)", err)
	}
	return err
}

// ensureNetwork returns the gateway's bridge network (creating it) with the
// manager attached when it runs in a container.
func (s *Supervisor) ensureNetwork(ctx context.Context, id string) (string, netip.Prefix, error) {
	dc := s.rt.Docker()
	ns, err := dc.NetworkList(ctx, s.labels(id))
	if err != nil {
		return "", netip.Prefix{}, fmt.Errorf("list networks: %w", err)
	}
	var netID string
	if len(ns) > 0 {
		netID = ns[0].ID
	} else {
		netID, err = dc.NetworkCreate(ctx, docker.NetworkCreate{
			Name: s.networkName(id), Driver: "bridge", Labels: s.labels(id),
			Options: map[string]string{
				// Only gluetun and the manager are on it.
				"com.docker.network.bridge.enable_icc":           "true",
				"com.docker.network.bridge.enable_ip_masquerade": "true",
			},
		})
		if docker.IsConflict(err) {
			n, ierr := dc.NetworkInspect(ctx, s.networkName(id))
			if ierr != nil || n.Labels[LabelGatewayID] != id {
				return "", netip.Prefix{}, fmt.Errorf("network %s exists and is not this gateway's", s.networkName(id))
			}
			netID, err = n.ID, nil
		}
		if err != nil {
			return "", netip.Prefix{}, fmt.Errorf("create network: %w", err)
		}
	}
	if self := s.rt.Self(); self != "" {
		if err := dc.NetworkConnectNoGateway(ctx, netID, self); err != nil {
			return "", netip.Prefix{}, fmt.Errorf("join the manager to the gateway network: %w", err)
		}
	}
	var subnet netip.Prefix
	if n, err := dc.NetworkInspect(ctx, netID); err == nil {
		for _, c := range n.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil && p.Addr().Is4() {
				subnet = p.Masked()
				break
			}
		}
	}
	return netID, subnet, nil
}

func (s *Supervisor) createGluetun(ctx context.Context, g *store.EgressGateway, sp *gluetunSpec, networkID string) (string, error) {
	dc := s.rt.Docker()
	if _, err := dc.ImageInspect(ctx, sp.image); err != nil {
		if !docker.IsNotFound(err) {
			return "", fmt.Errorf("inspect image %s: %w", sp.image, err)
		}
		s.log.Info("pulling gluetun image", "image", sp.image)
		if err := dc.ImagePull(ctx, sp.image, nil); err != nil {
			return "", fmt.Errorf("pull %s: %w", sp.image, err)
		}
	}
	labels := s.labels(g.ID)
	labels[LabelConfigHash] = sp.hash
	stop := 10
	cfg := docker.ContainerConfig{Image: sp.image, Hostname: "egress-" + shortID(g.ID), Env: sp.env, Labels: labels,
		StopTimeout: &stop}
	hc := docker.HostConfig{
		CapAdd:        []string{"NET_ADMIN"},
		Devices:       []docker.DeviceMapping{{PathOnHost: "/dev/net/tun", PathInContainer: "/dev/net/tun", CgroupPermissions: "rwm"}},
		RestartPolicy: map[string]string{"Name": "unless-stopped"},
		LogConfig:     &docker.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "2"}},
	}
	name := s.containerName(g.ID)
	id, err := dc.ContainerCreate(ctx, name, cfg, hc, networkID)
	if docker.IsConflict(err) {
		// A container of that name survived without our labels matching
		// (crash between create and label checks): replace it if it is ours.
		c, ierr := dc.ContainerInspect(ctx, name)
		if ierr != nil || c.Config.Labels[runtime.LabelManaged] != "true" || c.Config.Labels[LabelGatewayID] != g.ID {
			return "", fmt.Errorf("a container named %s exists and is not this gateway's", name)
		}
		_ = dc.ContainerRemove(ctx, c.ID)
		id, err = dc.ContainerCreate(ctx, name, cfg, hc, networkID)
	}
	if err != nil {
		return "", fmt.Errorf("create container: %w", err)
	}
	tarball, err := tarFile(authFile, sp.authTOML)
	if err == nil {
		err = dc.CopyToContainer(ctx, id, "/", tarball)
	}
	if err != nil {
		_ = dc.ContainerRemove(ctx, id)
		return "", fmt.Errorf("write control server configuration: %w", err)
	}
	if err := dc.ContainerStart(ctx, id); err != nil {
		_ = dc.ContainerRemove(ctx, id)
		return "", fmt.Errorf("start container: %w", explainStart(err))
	}
	s.log.Info("started egress gateway container", "gateway", g.Name, "container", id[:12], "image", sp.image)
	return id, nil
}

// tarFile is a tar archive of one root-only file and its parent directory.
func tarFile(path string, content []byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	p := strings.TrimPrefix(path, "/")
	dir := p[:strings.LastIndexByte(p, '/')+1]
	now := time.Now()
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir, Mode: 0o700, ModTime: now}); err != nil {
		return nil, err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: 0o600, Size: int64(len(content)), ModTime: now}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(content); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// removeGluetun deletes gateway id's containers and network.
func (s *Supervisor) removeGluetun(ctx context.Context, id string) error {
	dc := s.rt.Docker()
	var errs []error
	cs, err := dc.ContainerList(ctx, s.labels(id))
	if err != nil {
		return err
	}
	for _, c := range cs {
		if err := dc.ContainerRemove(ctx, c.ID); err != nil {
			errs = append(errs, err)
		} else {
			s.log.Info("removed egress gateway container", "gateway", id, "container", c.ID[:12])
		}
	}
	ns, err := dc.NetworkList(ctx, s.labels(id))
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, n := range ns {
		errs = append(errs, s.removeNetwork(ctx, n.ID))
	}
	return errors.Join(errs...)
}

func (s *Supervisor) removeNetwork(ctx context.Context, netID string) error {
	dc := s.rt.Docker()
	if self := s.rt.Self(); self != "" {
		if err := dc.NetworkDisconnect(ctx, netID, self); err != nil {
			return fmt.Errorf("leave gateway network: %w", err)
		}
	}
	if err := dc.NetworkRemove(ctx, netID); err != nil {
		return fmt.Errorf("remove gateway network: %w", err)
	}
	return nil
}

// removeOrphans deletes gateway containers and networks of gateways that
// no longer exist, are disabled or are not gluetun gateways.
func (s *Supervisor) removeOrphans(ctx context.Context, want map[string]*store.EgressGateway) {
	keep := func(id string) bool {
		g := want[id]
		return g != nil && g.Enabled && g.Kind == store.EgressGluetun
	}
	dc := s.rt.Docker()
	cs, err := dc.ContainerList(ctx, s.rt.ManagedFilter(KindEgress))
	if err != nil {
		s.log.Warn("list gateway containers", "err", err)
		return
	}
	for _, c := range cs {
		if !keep(c.Labels[LabelGatewayID]) {
			s.log.Info("removing container of a deleted or disabled egress gateway", "container", c.ID[:12])
			if err := dc.ContainerRemove(ctx, c.ID); err != nil {
				s.log.Warn("remove gateway container", "container", c.ID[:12], "err", err)
			}
		}
	}
	ns, err := dc.NetworkList(ctx, s.rt.ManagedFilter(KindEgress))
	if err != nil {
		s.log.Warn("list gateway networks", "err", err)
		return
	}
	for _, n := range ns {
		if !keep(n.Labels[LabelGatewayID]) {
			if err := s.removeNetwork(ctx, n.ID); err != nil {
				s.log.Warn("remove gateway network", "network", n.Name, "err", err)
			}
		}
	}
}

// ---- health ----

func (s *Supervisor) checkGluetun(ctx context.Context, st *gateway) store.EgressGatewayHealth {
	s.mu.Lock()
	cid, ip, apiKey, everHealthy, cur := st.containerID, st.ip, st.apiKey, st.everHealthy, st.health
	s.mu.Unlock()
	if s.rt == nil {
		return store.EgressGatewayHealth{Status: store.EgressStatusError, Message: ErrNoDocker.Error()}
	}
	if cid == "" {
		// reconcile could not create it; its error stays.
		if cur.Status == "" || cur.Status == store.EgressStatusUnknown {
			cur = store.EgressGatewayHealth{Status: store.EgressStatusStarting, Message: "creating the container"}
		}
		return cur
	}
	dc := s.rt.Docker()
	c, err := dc.ContainerInspect(ctx, cid)
	if docker.IsNotFound(err) {
		s.Changed(st.id)
		return store.EgressGatewayHealth{Status: store.EgressStatusError, Message: "the gluetun container is gone; recreating it"}
	}
	if err != nil {
		return store.EgressGatewayHealth{Status: store.EgressStatusUnhealthy, Message: "inspect container: " + err.Error()}
	}
	startedAt, _ := time.Parse(time.RFC3339Nano, c.State.StartedAt)
	if !c.State.Running || c.State.Status == "restarting" {
		msg := fmt.Sprintf("the gluetun container is %s (exit code %d)", c.State.Status, c.State.ExitCode)
		if c.State.Error != "" {
			msg += ": " + c.State.Error
		}
		if line := s.lastLogError(ctx, cid); line != "" {
			msg += ": " + line
		}
		return store.EgressGatewayHealth{Status: store.EgressStatusError, Message: msg}
	}
	if c.State.Status == "paused" {
		return store.EgressGatewayHealth{Status: store.EgressStatusUnhealthy, Message: "the gluetun container is paused"}
	}
	dockerHealth, probe, _ := dc.ContainerHealth(ctx, cid)
	vpn, publicIP := s.control(ctx, ip, apiKey)
	proxyUp := dialable(ctx, net.JoinHostPort(ip, strconv.Itoa(ProxyPort)))

	connected := dockerHealth == "healthy" || (dockerHealth == "" && vpn == "running")
	if connected && proxyUp {
		s.mu.Lock()
		st.everHealthy = true
		s.mu.Unlock()
		return store.EgressGatewayHealth{Status: store.EgressStatusHealthy, PublicIP: publicIP}
	}
	var why string
	switch {
	case !connected && lastErrorLine(probe) != "":
		// e.g. "HTTP response status is not OK: 500 ...: dialing: dial tcp4: lookup cloudflare.com: i/o timeout"
		why = "VPN not connected: " + lastErrorLine(probe)
	case !connected && vpn != "" && vpn != "running":
		why = "VPN " + vpn
	case !connected:
		why = "VPN not connected"
	default:
		why = "gluetun's HTTP proxy does not answer"
	}
	if !strings.Contains(why, ": ") {
		if line := s.lastLogError(ctx, cid); line != "" {
			why += " (" + line + ")"
		}
	}
	if !everHealthy && time.Since(startedAt) < startGrace {
		return store.EgressGatewayHealth{Status: store.EgressStatusStarting, Message: why}
	}
	return store.EgressGatewayHealth{Status: store.EgressStatusUnhealthy, Message: why}
}

// control asks gluetun's control server for the VPN status and public
// address (best effort: "" when unknown).
func (s *Supervisor) control(ctx context.Context, ip, apiKey string) (vpn, publicIP string) {
	hc := &http.Client{Timeout: 3 * time.Second}
	get := func(path string, out any) bool {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet,
			"http://"+net.JoinHostPort(ip, strconv.Itoa(ControlPort))+path, nil)
		if err != nil {
			return false
		}
		req.Header.Set("X-API-Key", apiKey)
		resp, err := hc.Do(req)
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(out) == nil
	}
	var st struct {
		Status string `json:"status"`
	}
	if get("/v1/vpn/status", &st) {
		vpn = st.Status
	}
	var pip struct {
		PublicIP string `json:"public_ip"`
	}
	if get("/v1/publicip/ip", &pip) {
		if a, err := netip.ParseAddr(pip.PublicIP); err == nil {
			publicIP = a.String()
		}
	}
	return vpn, publicIP
}

func dialable(ctx context.Context, addr string) bool {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

// lastLogError returns gluetun's most recent ERROR log line (without its
// timestamp), or "".
func (s *Supervisor) lastLogError(ctx context.Context, cid string) string {
	b, err := s.rt.Docker().ContainerLogs(ctx, cid, 200, 256<<10)
	if err != nil {
		return ""
	}
	return lastErrorLine(string(b))
}

func lastErrorLine(logs string) string {
	lines := strings.Split(strings.TrimSpace(logs), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if j := strings.Index(l, "ERROR "); j >= 0 {
			return truncate(strings.TrimSpace(l[j+len("ERROR "):]), 300)
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
