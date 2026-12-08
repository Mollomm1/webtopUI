// Package runtime drives session containers on the local Docker host
// (the in-process "local agent" of PLAN §5.1).
package runtime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"os"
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
	d := &Driver{dc: dc, opts: opts, log: log, http: &http.Client{Timeout: 3 * time.Second}}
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
	return d.opts.ContainerPrefix + "-profile-" + strings.ReplaceAll(userID, "-", "") + "-" + strings.ReplaceAll(workspaceID, "-", "")
}

// CreateNetwork creates the session's private bridge network and joins the manager to it.
func (d *Driver) CreateNetwork(ctx context.Context, sessionID string) (string, error) {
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
			Name:   d.networkName(sessionID),
			Driver: "bridge",
			Labels: labels,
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
			if err := d.dc.NetworkConnectNoGateway(ctx, id, d.self); err != nil {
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

	stop := 10
	name := d.ContainerName(s.SessionID)
	cfg := docker.ContainerConfig{Image: s.Image, Hostname: "webtop", Env: env, Labels: labels, StopTimeout: &stop}
	id, err := d.create(ctx, name, cfg, hc, networkID)
	if err != nil {
		return nil, fmt.Errorf("create container: %w", s.Graphics.explain(err))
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
		if id, err = d.create(ctx, name, cfg, hc, networkID); err != nil {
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
	return d.dc.NetworkConnectNoGateway(ctx, networkID, d.self)
}
