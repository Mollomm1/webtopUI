// Package runtime drives session containers on the local Docker host
// (the in-process "local agent" of PLAN §5.1).
package runtime

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"webtopui/internal/docker"
)

// Container labels (PLAN §6.2).
const (
	LabelManaged     = "webtopui.managed"
	LabelInstance    = "webtopui.instance"
	LabelKind        = "webtopui.kind" // session | network | profile
	LabelSessionID   = "webtopui.session_id"
	LabelUserID      = "webtopui.user_id"
	LabelWorkspaceID = "webtopui.workspace_id"
	LabelPolicyHash  = "webtopui.policy_hash"
)

// SessionPort is where Selkies serves HTTP and WebSocket inside the container.
const SessionPort = 3000

// ErrNotRunning means the container exited.
var ErrNotRunning = errors.New("container is not running")

type Options struct {
	InstanceID      string
	ContainerPrefix string
	Pool            netip.Prefix
	SubnetBits      int
	SelfContainer   string // manager's own container, "" = detect

	// HostID names the Docker host (store.LocalHostID for the manager's own).
	HostID string
	// Remote is set for a host reached through an agent: SelfContainer is
	// then the agent's container (as the agent reported it, "" when the
	// agent runs on the host) and is not detected locally.
	Remote bool
	// Dial opens connections to session containers (nil = the local network
	// stack); remote hosts dial through the agent tunnel.
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

type Driver struct {
	dc   *docker.Client
	opts Options
	log  *slog.Logger
	self string // manager container ID when running in Docker
	mu   sync.Mutex
	http *http.Client

	infoMu     sync.Mutex
	runtimes   map[string]bool // OCI runtimes Docker has (HasRuntime)
	runtimesAt time.Time
}

func New(ctx context.Context, dc *docker.Client, opts Options, log *slog.Logger) (*Driver, error) {
	if opts.Dial == nil {
		var nd net.Dialer
		opts.Dial = nd.DialContext
	}
	if opts.HostID == "" && !opts.Remote {
		opts.HostID = "local"
	}
	d := &Driver{dc: dc, opts: opts, log: log}
	d.http = &http.Client{Timeout: 3 * time.Second, Transport: d.NewTransport()}
	if opts.Remote {
		d.self = opts.SelfContainer
		return d, nil
	}
	self, err := d.detectSelf(ctx)
	if err != nil {
		return nil, err
	}
	d.self = self
	if self != "" {
		log.Info("manager runs in a container; it will join each session network", "container", short(self))
	} else {
		log.Info("manager runs on the host; session networks are reached through the host bridge")
	}
	return d, nil
}

// HostID names the Docker host this driver drives.
func (d *Driver) HostID() string { return d.opts.HostID }

// Remote reports whether the host is reached through an agent.
func (d *Driver) Remote() bool { return d.opts.Remote }

// DialContext opens a connection to an address on the host's networks
// (a session container), through the agent tunnel for remote hosts.
func (d *Driver) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.opts.Dial(ctx, network, addr)
}

// NewTransport is an HTTP transport to session containers of the host.
func (d *Driver) NewTransport() *http.Transport {
	return &http.Transport{Proxy: nil, DialContext: d.opts.Dial, MaxIdleConnsPerHost: 4,
		IdleConnTimeout: 90 * time.Second, ForceAttemptHTTP2: false}
}

func short(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

// Self returns the manager's container ID ("" when on the host).
func (d *Driver) Self() string { return d.self }

// Docker exposes the client.
func (d *Driver) Docker() *docker.Client { return d.dc }

var containerIDRe = regexp.MustCompile(`/containers/([0-9a-f]{64})/`)

func (d *Driver) detectSelf(ctx context.Context) (string, error) {
	if d.opts.SelfContainer != "" {
		c, err := d.dc.ContainerInspect(ctx, d.opts.SelfContainer)
		if err != nil {
			return "", fmt.Errorf("docker.self_container %q: %w", d.opts.SelfContainer, err)
		}
		return c.ID, nil
	}
	if _, err := os.Stat("/.dockerenv"); err != nil {
		return "", nil
	}
	// /proc/self/mountinfo carries /var/lib/docker/containers/<id>/hostname etc.
	if f, err := os.Open("/proc/self/mountinfo"); err == nil {
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if m := containerIDRe.FindStringSubmatch(sc.Text()); m != nil {
				if c, err := d.dc.ContainerInspect(ctx, m[1]); err == nil {
					return c.ID, nil
				}
			}
		}
	}
	if h, err := os.Hostname(); err == nil {
		if c, err := d.dc.ContainerInspect(ctx, h); err == nil {
			return c.ID, nil
		}
	}
	return "", errors.New("running in a container but could not find its ID; set docker.self_container (WEBTOPUI_SELF_CONTAINER)")
}

func (d *Driver) baseLabels(kind string) map[string]string {
	return map[string]string{LabelManaged: "true", LabelInstance: d.opts.InstanceID, LabelKind: kind}
}

// Labels are the labels of a new managed object of kind.
func (d *Driver) Labels(kind string) map[string]string { return d.baseLabels(kind) }

// ManagedFilter selects this instance's objects of kind ("" = any kind).
func (d *Driver) ManagedFilter(kind string) map[string]string {
	m := map[string]string{LabelManaged: "true", LabelInstance: d.opts.InstanceID}
	if kind != "" {
		m[LabelKind] = kind
	}
	return m
}

// Spec describes one session container.
type Spec struct {
	SessionID   string
	UserID      string
	WorkspaceID string
	Image       string // reference to run (pinned)
	Env         map[string]string
	CPUCores    float64
	MemoryMB    int
	ShmMB       int
	PidsLimit   int
	// ProfileVolume is mounted at /config when set (persistent profile).
	ProfileVolume string
	// NoNewPrivileges blocks setuid elevation (used when sudo is not allowed).
	NoNewPrivileges bool
	// Graphics adds GPU devices. Its environment (Graphics.Env) belongs in Env.
	Graphics   Graphics
	PolicyHash string

	// Mounts are extra volume and bind mounts (validated volume mappings).
	Mounts []docker.Mount
	// Files are written into the container before it starts.
	Files []File
	// Networks are existing Docker networks the session joins besides its own.
	Networks []string
	// Run options from the workspace's validated run override.
	Hostname   string
	DNS        []string
	DNSSearch  []string
	ExtraHosts []string
	Tmpfs      map[string]string
	// Runtime is the OCI runtime ("" = Docker default).
	Runtime string
	// BeforeStart runs after the container is created and its Files are
	// written, before it starts (restoring a roaming profile into /config).
	BeforeStart func(ctx context.Context, dc *docker.Client, containerID string) error
}

// File is one file written into a container before it starts.
type File struct {
	Path     string
	Content  []byte
	Mode     int64
	UID, GID int
}

// Instance is a created session container.
type Instance struct {
	ContainerID string
	NetworkID   string
	IP          string
}

// ContainerName is the Docker name of a session container.
func (d *Driver) ContainerName(sessionID string) string {
	return d.opts.ContainerPrefix + "-" + sessionID
}

func (d *Driver) networkName(sessionID string) string {
	return d.opts.ContainerPrefix + "-net-" + sessionID
}

// ProfileVolumeName is the per-user, per-workspace /config volume.
func (d *Driver) ProfileVolumeName(userID, workspaceID string) string {
	return ProfileVolume(d.opts.ContainerPrefix, userID, workspaceID)
}

// ProfileVolume is the name of a profile volume for a container prefix.
func ProfileVolume(prefix, userID, workspaceID string) string {
	return prefix + "-profile-" + strings.ReplaceAll(userID, "-", "") + "-" + strings.ReplaceAll(workspaceID, "-", "")
}

// CreateNetwork creates the session's private bridge network and joins the
// manager to it. An internal network has no route out of the host.
func (d *Driver) CreateNetwork(ctx context.Context, sessionID string, internal bool) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	nets, err := d.dc.NetworkList(ctx, nil)
	if err != nil {
		return "", err
	}
	var used []netip.Prefix
	for _, n := range nets {
		for _, c := range n.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil {
				used = append(used, p.Masked())
			}
		}
	}
	labels := d.baseLabels("network")
	labels[LabelSessionID] = sessionID
	for attempt := 0; attempt < 8; attempt++ {
		subnet, ok := nextFreeSubnet(d.opts.Pool, d.opts.SubnetBits, used)
		if !ok {
			return "", fmt.Errorf("session network pool %s is exhausted", d.opts.Pool)
		}
		id, err := d.dc.NetworkCreate(ctx, docker.NetworkCreate{
			Name:     d.networkName(sessionID),
			Driver:   "bridge",
			Internal: internal,
			Labels:   labels,
			Options: map[string]string{
				// Only the session and the manager are on this network; the
				// manager must reach the session, so ICC stays on here.
				// Sessions are isolated from each other by being on
				// different networks (Docker drops inter-bridge traffic).
				"com.docker.network.bridge.enable_icc":           "true",
				"com.docker.network.bridge.enable_ip_masquerade": "true",
			},
			IPAM: &docker.IPAM{Driver: "default", Config: []docker.IPAMConfig{{Subnet: subnet.String()}}},
		})
		if err != nil {
			if strings.Contains(err.Error(), "overlap") {
				used = append(used, subnet)
				continue
			}
			if docker.IsConflict(err) {
				// Left over from a crashed launch: reuse it.
				n, ierr := d.dc.NetworkInspect(ctx, d.networkName(sessionID))
				if ierr != nil {
					return "", err
				}
				id = n.ID
			} else {
				return "", fmt.Errorf("create session network: %w", err)
			}
		}
		if d.self != "" {
			if err := d.join(ctx, id, subnet); err != nil {
				_ = d.dc.NetworkRemove(ctx, id)
				return "", fmt.Errorf("join manager to session network: %w", err)
			}
		}
		return id, nil
	}
	return "", errors.New("could not allocate a session subnet")
}

// nextFreeSubnet returns the first /bits subnet of pool that overlaps nothing in used.
func nextFreeSubnet(pool netip.Prefix, bits int, used []netip.Prefix) (netip.Prefix, bool) {
	size := uint32(1) << (32 - bits)
	base := pool.Masked().Addr().As4()
	start := uint32(base[0])<<24 | uint32(base[1])<<16 | uint32(base[2])<<8 | uint32(base[3])
	count := uint32(1) << (bits - pool.Bits())
	sort.Slice(used, func(i, j int) bool { return used[i].Addr().Less(used[j].Addr()) })
	for i := uint32(0); i < count; i++ {
		a := start + i*size
		cand := netip.PrefixFrom(netip.AddrFrom4([4]byte{byte(a >> 24), byte(a >> 16), byte(a >> 8), byte(a)}), bits)
		free := true
		for _, u := range used {
			if u.Overlaps(cand) {
				free = false
				break
			}
		}
		if free {
			return cand, true
		}
	}
	return netip.Prefix{}, false
}

// CreateContainer creates and starts the session container on networkID.
func (d *Driver) CreateContainer(ctx context.Context, s Spec, networkID string) (*Instance, error) {
	labels := d.baseLabels("session")
	labels[LabelSessionID] = s.SessionID
	labels[LabelUserID] = s.UserID
	labels[LabelWorkspaceID] = s.WorkspaceID
	labels[LabelPolicyHash] = s.PolicyHash

	env := make([]string, 0, len(s.Env))
	keys := make([]string, 0, len(s.Env))
	for k := range s.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+s.Env[k])
	}

	hc := docker.HostConfig{
		NanoCPUs:      int64(s.CPUCores * 1e9),
		Memory:        int64(s.MemoryMB) << 20,
		ShmSize:       int64(s.ShmMB) << 20,
		RestartPolicy: map[string]string{"Name": "no"},
		LogConfig:     &docker.LogConfig{Type: "json-file", Config: map[string]string{"max-size": "10m", "max-file": "2"}},
	}
	if s.MemoryMB > 0 {
		hc.MemorySwap = hc.Memory // no swap beyond the memory limit
	}
	if s.PidsLimit > 0 {
		p := int64(s.PidsLimit)
		hc.PidsLimit = &p
	}
	if s.NoNewPrivileges {
		hc.SecurityOpt = []string{"no-new-privileges=true"}
	}
	hc.Mounts = append(hc.Mounts, s.Mounts...)
	hc.DNS, hc.DNSSearch, hc.ExtraHosts, hc.Tmpfs = s.DNS, s.DNSSearch, s.ExtraHosts, s.Tmpfs
	if s.ProfileVolume != "" {
		vl := d.baseLabels("profile")
		vl[LabelUserID] = s.UserID
		vl[LabelWorkspaceID] = s.WorkspaceID
		if err := d.dc.VolumeCreate(ctx, s.ProfileVolume, vl); err != nil {
			return nil, fmt.Errorf("create profile volume: %w", err)
		}
		hc.Mounts = append(hc.Mounts, docker.Mount{Type: "volume", Source: s.ProfileVolume, Target: "/config"})
	}

	nvidiaRuntime := false
	if s.Graphics.GPU == GPUNvidia {
		if ok, err := d.HasRuntime(ctx, NvidiaRuntime); err == nil {
			nvidiaRuntime = ok
		}
	}
	optional := s.Graphics.Apply(&hc, nvidiaRuntime)
	if s.Runtime != "" {
		hc.Runtime = s.Runtime
	}

	stop := 10
	name := d.ContainerName(s.SessionID)
	hostname := s.Hostname
	if hostname == "" {
		hostname = "webtop"
	}
	cfg := docker.ContainerConfig{Image: s.Image, Hostname: hostname, Env: env, Labels: labels, StopTimeout: &stop}
	id, err := d.create(ctx, name, cfg, hc, networkID)
	if err == nil {
		err = d.prepare(ctx, id, s)
	}
	if err != nil {
		return nil, fmt.Errorf("create container: %w", s.Graphics.explain(err))
	}
	if s.BeforeStart != nil {
		if err := s.BeforeStart(ctx, d.dc, id); err != nil {
			return &Instance{ContainerID: id, NetworkID: networkID}, err
		}
	}
	inst := &Instance{ContainerID: id, NetworkID: networkID}
	err = d.dc.ContainerStart(ctx, id)
	// Docker checks devices only at start. A host without an optional device
	// (see Graphics.Apply) gets the session without it.
	for _, dev := range optional {
		if !missingDevice(err, dev) {
			continue
		}
		d.log.Warn("device not on the Docker host; starting the session without it", "session", s.SessionID, "device", dev)
		_ = d.dc.ContainerRemove(ctx, id)
		hc.Devices = withoutDevice(hc.Devices, dev)
		if id, err = d.create(ctx, name, cfg, hc, networkID); err == nil {
			err = d.prepare(ctx, id, s)
		}
		if err != nil {
			return nil, fmt.Errorf("create container: %w", s.Graphics.explain(err))
		}
		inst.ContainerID = id
		err = d.dc.ContainerStart(ctx, id)
	}
	if err != nil {
		return inst, fmt.Errorf("start container: %w", s.Graphics.explain(err))
	}
	c, err := d.dc.ContainerInspect(ctx, id)
	if err != nil {
		return inst, err
	}
	for _, n := range c.NetworkSettings.Networks {
		if n.NetworkID == networkID {
			inst.IP = n.IPAddress
		}
	}
	if inst.IP == "" {
		return inst, errors.New("container has no address on its session network")
	}
	return inst, nil
}

// prepare joins a created container to its extra networks and writes its files.
func (d *Driver) prepare(ctx context.Context, id string, s Spec) error {
	for _, n := range s.Networks {
		if err := d.dc.NetworkConnect(ctx, n, id); err != nil {
			return fmt.Errorf("join network %s: %w", n, err)
		}
	}
	if len(s.Files) > 0 {
		tarball, err := tarFiles(s.Files)
		if err != nil {
			return err
		}
		if err := d.dc.CopyToContainer(ctx, id, "/", tarball); err != nil {
			return fmt.Errorf("write files: %w", err)
		}
	}
	return nil
}

// create creates a container, replacing one of the same name that survived a
// crashed launch.
func (d *Driver) create(ctx context.Context, name string, cfg docker.ContainerConfig, hc docker.HostConfig, networkID string) (string, error) {
	id, err := d.dc.ContainerCreate(ctx, name, cfg, hc, networkID)
	if docker.IsConflict(err) {
		if c, ierr := d.dc.ContainerInspect(ctx, name); ierr == nil {
			_ = d.dc.ContainerRemove(ctx, c.ID)
			id, err = d.dc.ContainerCreate(ctx, name, cfg, hc, networkID)
		}
	}
	return id, err
}

func withoutDevice(devs []docker.DeviceMapping, path string) []docker.DeviceMapping {
	out := make([]docker.DeviceMapping, 0, len(devs))
	for _, d := range devs {
		if d.PathOnHost != path {
			out = append(out, d)
		}
	}
	return out
}

// Remove deletes the container (if any) and the session network.
func (d *Driver) Remove(ctx context.Context, containerID, networkID string) error {
	var errs []error
	if containerID != "" {
		if err := d.dc.ContainerRemove(ctx, containerID); err != nil {
			errs = append(errs, fmt.Errorf("remove container: %w", err))
		}
	}
	if networkID != "" {
		if d.self != "" {
			if err := d.dc.NetworkDisconnect(ctx, networkID, d.self); err != nil {
				errs = append(errs, fmt.Errorf("leave network: %w", err))
			}
		}
		if err := d.dc.NetworkRemove(ctx, networkID); err != nil {
			errs = append(errs, fmt.Errorf("remove network: %w", err))
		}
	}
	return errors.Join(errs...)
}

// RemoveProfile deletes a persistent profile volume.
func (d *Driver) RemoveProfile(ctx context.Context, name string) error {
	return d.dc.VolumeRemove(ctx, name)
}

// WaitReady polls the Selkies web client at path ("/", or SUBFOLDER in path
// routing mode) with the session credentials until it answers 200, the
// container stops, or ctx ends.
func (d *Driver) WaitReady(ctx context.Context, containerID, ip, path, user, pass string) error {
	url := fmt.Sprintf("http://%s%s", hostPort(ip), path)
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for i := 0; ; i++ {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		req.SetBasicAuth(user, pass)
		resp, err := d.http.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if i%4 == 3 {
			c, err := d.dc.ContainerInspect(ctx, containerID)
			if err != nil {
				return err
			}
			if !c.State.Running {
				msg := fmt.Sprintf("exit code %d", c.State.ExitCode)
				if c.State.OOMKilled {
					msg = "killed: out of memory"
				} else if c.State.Error != "" {
					msg = c.State.Error
				}
				return fmt.Errorf("%w (%s)", ErrNotRunning, msg)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// Target is the session's upstream address for the gateway.
func Target(ip string) string { return hostPort(ip) }

func hostPort(ip string) string {
	if strings.Contains(ip, ":") {
		return fmt.Sprintf("[%s]:%d", ip, SessionPort)
	}
	return fmt.Sprintf("%s:%d", ip, SessionPort)
}

// EnsureJoined makes sure the manager is attached to networkID (after a restart).
func (d *Driver) EnsureJoined(ctx context.Context, networkID string) error {
	if d.self == "" || networkID == "" {
		return nil
	}
	n, err := d.dc.NetworkInspect(ctx, networkID)
	if err != nil {
		return err
	}
	if _, ok := n.Containers[d.self]; ok {
		return nil
	}
	for _, c := range n.IPAM.Config {
		if p, err := netip.ParsePrefix(c.Subnet); err == nil && p.Addr().Is4() {
			return d.join(ctx, networkID, p.Masked())
		}
	}
	return d.dc.NetworkConnectNoGateway(ctx, networkID, d.self)
}

// join attaches the manager to a session network at a fixed address (the
// subnet's last usable one), so the address sessions were given for the
// manager (proxy, DNS, audit webhook) stays valid when a new manager
// container replaces the old one. If that address is taken, Docker picks one.
func (d *Driver) join(ctx context.Context, networkID string, subnet netip.Prefix) error {
	if ip, ok := ManagerIP(subnet); ok {
		err := d.dc.NetworkConnectNoGatewayIP(ctx, networkID, d.self, ip.String())
		if err == nil {
			return nil
		}
		d.log.Debug("fixed manager address unavailable; letting Docker choose", "network", networkID, "err", err)
	}
	return d.dc.NetworkConnectNoGateway(ctx, networkID, d.self)
}

// ManagerIP is the manager's fixed address in a session subnet: the last
// address before the broadcast address.
func ManagerIP(subnet netip.Prefix) (netip.Addr, bool) {
	subnet = subnet.Masked()
	if !subnet.Addr().Is4() || subnet.Bits() > 29 {
		return netip.Addr{}, false
	}
	b := subnet.Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v += (uint32(1) << (32 - subnet.Bits())) - 2
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}), true
}

// tarFiles builds a tar archive of files (paths absolute), creating parent
// directories (0755, root-owned unless they already exist in the image).
func tarFiles(files []File) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	dirs := map[string]bool{}
	now := time.Now()
	for _, f := range files {
		p := strings.TrimPrefix(path.Clean(f.Path), "/")
		parts := strings.Split(p, "/")
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/") + "/"
			if dirs[dir] {
				continue
			}
			dirs[dir] = true
			if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: dir, Mode: 0o755, ModTime: now,
				Uid: f.UID, Gid: f.GID}); err != nil {
				return nil, err
			}
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: f.Mode, Size: int64(len(f.Content)),
			ModTime: now, Uid: f.UID, Gid: f.GID}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.Content); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Stop stops a session container (its filesystem is kept).
func (d *Driver) Stop(ctx context.Context, containerID string) error {
	return d.dc.ContainerStop(ctx, containerID, 10*time.Second)
}

// Start starts a stopped session container and returns its address on networkID.
func (d *Driver) Start(ctx context.Context, containerID, networkID string) (string, error) {
	if err := d.dc.ContainerStart(ctx, containerID); err != nil {
		var ae *docker.APIError
		if !errors.As(err, &ae) || ae.Status != http.StatusNotModified {
			return "", err
		}
	}
	c, err := d.dc.ContainerInspect(ctx, containerID)
	if err != nil {
		return "", err
	}
	for _, n := range c.NetworkSettings.Networks {
		if n.NetworkID == networkID && n.IPAddress != "" {
			return n.IPAddress, nil
		}
	}
	return "", errors.New("container has no address on its session network")
}

// Pause freezes a session container (memory kept).
func (d *Driver) Pause(ctx context.Context, containerID string) error {
	return d.dc.ContainerPause(ctx, containerID)
}

// Unpause resumes a paused session container.
func (d *Driver) Unpause(ctx context.Context, containerID string) error {
	return d.dc.ContainerUnpause(ctx, containerID)
}

// Exec runs a shell command in a session container as root or the desktop
// user ("abc" in LinuxServer images).
func (d *Driver) Exec(ctx context.Context, containerID, command, user string, env []string, limit int) (*docker.ExecResult, error) {
	u := "root"
	if user == "user" {
		u = DesktopUser
	}
	return d.dc.Exec(ctx, containerID, []string{"/bin/sh", "-c", command}, u, env, limit)
}

// DesktopUser is the desktop account of LinuxServer images; DesktopUID its
// default uid/gid (PUID/PGID default 911).
const (
	DesktopUser = "abc"
	DesktopUID  = 911
)

// ManagerAddr is the address at which a session container reaches the
// manager: the manager's address on the session network when it runs in a
// container, else the network's gateway (the host).
func (d *Driver) ManagerAddr(ctx context.Context, networkID string) (string, error) {
	n, err := d.dc.NetworkInspect(ctx, networkID)
	if err != nil {
		return "", err
	}
	if d.self != "" {
		if c, ok := n.Containers[d.self]; ok && c.IPv4Address != "" {
			ip, _, _ := strings.Cut(c.IPv4Address, "/")
			return ip, nil
		}
		return "", errors.New("manager is not attached to the session network")
	}
	for _, c := range n.IPAM.Config {
		if c.Gateway != "" {
			return c.Gateway, nil
		}
		if p, err := netip.ParsePrefix(c.Subnet); err == nil {
			return p.Masked().Addr().Next().String(), nil
		}
	}
	return "", errors.New("session network has no gateway")
}

// Profile is a persistent profile volume.
type Profile struct {
	Volume      string
	UserID      string
	WorkspaceID string
	CreatedAt   string
}

// Profiles lists persistent profile volumes (of one user when userID is set).
func (d *Driver) Profiles(ctx context.Context, userID string) ([]Profile, error) {
	f := d.ManagedFilter("profile")
	if userID != "" {
		f[LabelUserID] = userID
	}
	vs, err := d.dc.VolumeList(ctx, f)
	if err != nil {
		return nil, err
	}
	out := make([]Profile, 0, len(vs))
	for _, v := range vs {
		out = append(out, Profile{Volume: v.Name, UserID: v.Labels[LabelUserID], WorkspaceID: v.Labels[LabelWorkspaceID],
			CreatedAt: v.CreatedAt})
	}
	return out, nil
}

// UserNetworks lists Docker networks a workspace may join: every network
// that is not one of webtopUI's session networks or Docker's host/none.
func (d *Driver) UserNetworks(ctx context.Context) ([]docker.NetworkSummary, error) {
	all, err := d.dc.NetworkList(ctx, nil)
	if err != nil {
		return nil, err
	}
	var out []docker.NetworkSummary
	for _, n := range all {
		if n.Labels[LabelManaged] == "true" || n.Name == "host" || n.Name == "none" || n.Driver == "null" || n.Driver == "host" {
			continue
		}
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SelfSubnets are the subnets of the Docker networks the manager's container
// is on (its compose network with the database, …), so the egress proxy can
// refuse them even when an admin allows a wider private range. Empty when
// the manager does not run in a container.
func (d *Driver) SelfSubnets(ctx context.Context) ([]netip.Prefix, error) {
	if d.self == "" {
		return nil, nil
	}
	cj, err := d.dc.ContainerInspect(ctx, d.self)
	if err != nil {
		return nil, err
	}
	var out []netip.Prefix
	for _, n := range cj.NetworkSettings.Networks {
		if n.NetworkID == "" {
			continue
		}
		ns, err := d.dc.NetworkInspect(ctx, n.NetworkID)
		if err != nil {
			return nil, err
		}
		for _, c := range ns.IPAM.Config {
			if p, err := netip.ParsePrefix(c.Subnet); err == nil {
				out = append(out, p.Masked())
			}
		}
	}
	return out, nil
}
