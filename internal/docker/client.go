// Package docker is a small Docker Engine API client covering what webtopUI
// needs (images, containers, networks, volumes). It talks HTTP over the unix
// socket or TCP and negotiates the API version with the daemon.
package docker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxAPIVersion is the newest Engine API version this client is written for.
// 1.48 (Docker 28) adds endpoint gateway priorities; see NetworkConnectNoGateway.
const maxAPIVersion = "1.48"

type Client struct {
	http    *http.Client
	base    string // scheme://host
	version string // negotiated, e.g. "1.47"
}

// APIError is a non-2xx response from the daemon.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("docker: %d: %s", e.Status, e.Message) }

// IsNotFound reports whether err is a 404 from the daemon.
func IsNotFound(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusNotFound
}

// IsConflict reports whether err is a 409 from the daemon.
func IsConflict(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusConflict
}

// New connects to host ("unix:///var/run/docker.sock" or "tcp://h:2375") and negotiates the API version.
func New(ctx context.Context, host string) (*Client, error) {
	u, err := url.Parse(host)
	if err != nil {
		return nil, fmt.Errorf("docker host %q: %w", host, err)
	}
	tr := &http.Transport{MaxIdleConnsPerHost: 16, IdleConnTimeout: 90 * time.Second}
	c := &Client{http: &http.Client{Transport: tr}}
	switch u.Scheme {
	case "unix":
		sock := u.Path
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}
		c.base = "http://docker"
	case "tcp", "http":
		c.base = "http://" + u.Host
	default:
		return nil, fmt.Errorf("docker host %q: unsupported scheme (use unix:// or tcp://)", host)
	}
	if err := c.negotiate(ctx); err != nil {
		return nil, fmt.Errorf("docker: cannot reach daemon at %s: %w", host, err)
	}
	return c, nil
}

// NewWithDial makes a client whose connections come from dial, for a daemon
// reached through an agent tunnel. Every request opens a new stream, so
// the transport keeps no idle connections.
func NewWithDial(ctx context.Context, dial func(ctx context.Context) (net.Conn, error)) (*Client, error) {
	tr := &http.Transport{
		DialContext:       func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		DisableKeepAlives: true,
	}
	c := &Client{http: &http.Client{Transport: tr}, base: "http://docker"}
	if err := c.negotiate(ctx); err != nil {
		return nil, fmt.Errorf("docker: cannot reach remote daemon: %w", err)
	}
	return c, nil
}

// NewWithTransport makes a client that sends requests through rt (already
// versioned paths are not assumed; the API version is negotiated).
func NewWithTransport(ctx context.Context, rt http.RoundTripper, base string) (*Client, error) {
	c := &Client{http: &http.Client{Transport: rt}, base: base}
	if err := c.negotiate(ctx); err != nil {
		return nil, fmt.Errorf("docker: cannot reach remote daemon: %w", err)
	}
	return c, nil
}

func (c *Client) negotiate(ctx context.Context) error {
	var v struct {
		APIVersion    string `json:"ApiVersion"`
		MinAPIVersion string `json:"MinAPIVersion"`
		Version       string `json:"Version"`
	}
	if err := c.do(ctx, http.MethodGet, "/version", nil, nil, &v); err != nil {
		return err
	}
	c.version = maxAPIVersion
	if versionLess(v.APIVersion, maxAPIVersion) {
		c.version = v.APIVersion
	}
	if versionLess(c.version, "1.41") {
		return fmt.Errorf("docker: API %s is too old (need Docker 20.10+)", c.version)
	}
	return nil
}

func versionLess(a, b string) bool {
	pa, pb := strings.SplitN(a, ".", 2), strings.SplitN(b, ".", 2)
	if len(pa) != 2 || len(pb) != 2 {
		return a < b
	}
	ma, _ := strconv.Atoi(pa[0])
	mb, _ := strconv.Atoi(pb[0])
	if ma != mb {
		return ma < mb
	}
	na, _ := strconv.Atoi(pa[1])
	nb, _ := strconv.Atoi(pb[1])
	return na < nb
}

// APIVersion is the negotiated Engine API version.
func (c *Client) APIVersion() string { return c.version }

func (c *Client) path(p string) string {
	if c.version == "" {
		return p
	}
	return "/v" + c.version + p
}

func (c *Client) request(ctx context.Context, method, p string, q url.Values, body any) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(b)
	}
	u := c.base + c.path(p)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode != http.StatusNotModified {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &m) != nil || m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		return nil, &APIError{Status: resp.StatusCode, Message: m.Message}
	}
	return resp, nil
}

func (c *Client) do(ctx context.Context, method, p string, q url.Values, body, out any) error {
	resp, err := c.request(ctx, method, p, q, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func labelFilter(labels map[string]string) url.Values {
	var l []string
	for k, v := range labels {
		if v == "" {
			l = append(l, k)
		} else {
			l = append(l, k+"="+v)
		}
	}
	f, _ := json.Marshal(map[string][]string{"label": l})
	return url.Values{"filters": {string(f)}}
}

// ---- system ----

type Info struct {
	ServerVersion   string `json:"ServerVersion"`
	OperatingSystem string `json:"OperatingSystem"`
	Architecture    string `json:"Architecture"`
	NCPU            int    `json:"NCPU"`
	MemTotal        int64  `json:"MemTotal"`
	Name            string `json:"Name"`
	// ContainersRunning counts running containers.
	ContainersRunning int `json:"ContainersRunning"`
	// Runtimes are the OCI runtimes registered with the daemon, by name
	// ("runc", and "nvidia" once the NVIDIA Container Toolkit configured it).
	Runtimes map[string]json.RawMessage `json:"Runtimes"`
}

func (c *Client) Info(ctx context.Context) (*Info, error) {
	var i Info
	return &i, c.do(ctx, http.MethodGet, "/info", nil, nil, &i)
}

// ---- images ----

type Image struct {
	ID           string   `json:"Id"`
	RepoTags     []string `json:"RepoTags"`
	RepoDigests  []string `json:"RepoDigests"`
	Architecture string   `json:"Architecture"`
	Config       struct {
		Labels       map[string]string   `json:"Labels"`
		Env          []string            `json:"Env"`
		Cmd          []string            `json:"Cmd"`
		Entrypoint   []string            `json:"Entrypoint"`
		User         string              `json:"User"`
		WorkingDir   string              `json:"WorkingDir"`
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
	} `json:"Config"`
}

// ImageSummary is one entry of the image list.
type ImageSummary struct {
	ID          string   `json:"Id"`
	RepoTags    []string `json:"RepoTags"`
	RepoDigests []string `json:"RepoDigests"`
	Size        int64    `json:"Size"`
}

// ImageList lists the images present on the daemon.
func (c *Client) ImageList(ctx context.Context) ([]ImageSummary, error) {
	var out []ImageSummary
	return out, c.do(ctx, http.MethodGet, "/images/json", nil, nil, &out)
}

func (c *Client) ImageInspect(ctx context.Context, ref string) (*Image, error) {
	var img Image
	return &img, c.do(ctx, http.MethodGet, "/images/"+url.PathEscape(ref)+"/json", nil, nil, &img)
}

// PullEvent is one line of the pull progress stream.
type PullEvent struct {
	ID             string `json:"id"`
	Status         string `json:"status"`
	ProgressDetail struct {
		Current int64 `json:"current"`
		Total   int64 `json:"total"`
	} `json:"progressDetail"`
	Error string `json:"error"`
}

// ImagePull pulls ref, calling fn for every progress event.
func (c *Client) ImagePull(ctx context.Context, ref string, fn func(PullEvent)) error {
	repo, tag := SplitRef(ref)
	q := url.Values{"fromImage": {repo}}
	if tag != "" {
		q.Set("tag", tag)
	}
	resp, err := c.request(ctx, http.MethodPost, "/images/create", q, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		var ev PullEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			return fmt.Errorf("pull %s: %s", ref, ev.Error)
		}
		if fn != nil {
			fn(ev)
		}
	}
	return sc.Err()
}

// SplitRef splits "registry/repo:tag" or "repo@sha256:..." into repository and tag/digest.
func SplitRef(ref string) (repo, tag string) {
	if i := strings.Index(ref, "@"); i >= 0 {
		return ref[:i], ref[i+1:]
	}
	slash := strings.LastIndex(ref, "/")
	if i := strings.LastIndex(ref, ":"); i > slash {
		return ref[:i], ref[i+1:]
	}
	return ref, "latest"
}

// DistributionDigest asks the daemon for the registry's current manifest
// digest of ref (the daemon handles registry auth).
func (c *Client) DistributionDigest(ctx context.Context, ref string) (string, error) {
	var d struct {
		Descriptor struct {
			Digest string `json:"digest"`
		} `json:"Descriptor"`
	}
	if err := c.do(ctx, http.MethodGet, "/distribution/"+ref+"/json", nil, nil, &d); err != nil {
		return "", err
	}
	return d.Descriptor.Digest, nil
}

// ---- containers ----

type ContainerConfig struct {
	Image        string              `json:"Image"`
	Hostname     string              `json:"Hostname,omitempty"`
	User         string              `json:"User,omitempty"`
	Env          []string            `json:"Env,omitempty"`
	Cmd          []string            `json:"Cmd,omitempty"`
	Entrypoint   []string            `json:"Entrypoint,omitempty"`
	WorkingDir   string              `json:"WorkingDir,omitempty"`
	Labels       map[string]string   `json:"Labels,omitempty"`
	ExposedPorts map[string]struct{} `json:"ExposedPorts,omitempty"`
	StopTimeout  *int                `json:"StopTimeout,omitempty"`
}

type Mount struct {
	Type        string       `json:"Type"` // volume | bind | tmpfs
	Source      string       `json:"Source,omitempty"`
	Target      string       `json:"Target"`
	ReadOnly    bool         `json:"ReadOnly,omitempty"`
	BindOptions *BindOptions `json:"BindOptions,omitempty"`
}

// BindOptions of a bind mount. CreateMountpoint creates a missing host directory (API 1.42+).
type BindOptions struct {
	CreateMountpoint bool `json:"CreateMountpoint,omitempty"`
	// Propagation is the bind's mount propagation (rprivate by default;
	// rshared for the rclone sidecar's mount point, rslave for the session).
	Propagation string `json:"Propagation,omitempty"`
}

type HostConfig struct {
	NanoCPUs       int64             `json:"NanoCpus,omitempty"`
	Memory         int64             `json:"Memory,omitempty"`
	MemorySwap     int64             `json:"MemorySwap,omitempty"`
	PidsLimit      *int64            `json:"PidsLimit,omitempty"`
	ShmSize        int64             `json:"ShmSize,omitempty"`
	Mounts         []Mount           `json:"Mounts,omitempty"`
	NetworkMode    string            `json:"NetworkMode,omitempty"`
	RestartPolicy  map[string]string `json:"RestartPolicy,omitempty"`
	SecurityOpt    []string          `json:"SecurityOpt,omitempty"`
	CapAdd         []string          `json:"CapAdd,omitempty"`
	CapDrop        []string          `json:"CapDrop,omitempty"`
	Sysctls        map[string]string `json:"Sysctls,omitempty"`
	Privileged     bool              `json:"Privileged"`
	PublishAll     bool              `json:"PublishAllPorts"`
	PortBindings   map[string]any    `json:"PortBindings"`
	LogConfig      *LogConfig        `json:"LogConfig,omitempty"`
	Init           *bool             `json:"Init,omitempty"`
	ReadonlyRootfs bool              `json:"ReadonlyRootfs,omitempty"`
	// Devices are host device nodes made available in the container (--device).
	Devices []DeviceMapping `json:"Devices,omitempty"`
	// DeviceRequests ask a device driver for devices (--gpus).
	DeviceRequests []DeviceRequest `json:"DeviceRequests,omitempty"`
	// Runtime is the OCI runtime ("" = the daemon's default).
	Runtime string `json:"Runtime,omitempty"`

	DNS        []string          `json:"Dns,omitempty"`
	DNSSearch  []string          `json:"DnsSearch,omitempty"`
	ExtraHosts []string          `json:"ExtraHosts,omitempty"`
	Tmpfs      map[string]string `json:"Tmpfs,omitempty"`
}

// DeviceMapping is one --device entry.
type DeviceMapping struct {
	PathOnHost        string `json:"PathOnHost"`
	PathInContainer   string `json:"PathInContainer"`
	CgroupPermissions string `json:"CgroupPermissions"`
}

// DeviceRequest is one --gpus entry. Count -1 means every device; DeviceIDs
// and Count are mutually exclusive.
type DeviceRequest struct {
	Driver       string     `json:"Driver,omitempty"`
	Count        int        `json:"Count,omitempty"`
	DeviceIDs    []string   `json:"DeviceIDs,omitempty"`
	Capabilities [][]string `json:"Capabilities"`
}

type LogConfig struct {
	Type   string            `json:"Type"`
	Config map[string]string `json:"Config,omitempty"`
}

type EndpointSettings struct {
	IPAMConfig *struct {
		IPv4Address string `json:"IPv4Address,omitempty"`
	} `json:"IPAMConfig,omitempty"`
	Aliases []string `json:"Aliases,omitempty"`
}

type createBody struct {
	ContainerConfig
	HostConfig       HostConfig `json:"HostConfig"`
	NetworkingConfig struct {
		EndpointsConfig map[string]EndpointSettings `json:"EndpointsConfig,omitempty"`
	} `json:"NetworkingConfig"`
}

// ContainerCreate creates a container named name attached to network.
func (c *Client) ContainerCreate(ctx context.Context, name string, cfg ContainerConfig, hc HostConfig, network string) (string, error) {
	body := createBody{ContainerConfig: cfg, HostConfig: hc}
	if network != "" {
		body.HostConfig.NetworkMode = network
		body.NetworkingConfig.EndpointsConfig = map[string]EndpointSettings{network: {}}
	}
	if body.HostConfig.PortBindings == nil {
		body.HostConfig.PortBindings = map[string]any{}
	}
	var out struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, http.MethodPost, "/containers/create", url.Values{"name": {name}}, body, &out)
	return out.ID, err
}

func (c *Client) ContainerStart(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/start", nil, nil, nil)
}

func (c *Client) ContainerStop(ctx context.Context, id string, timeout time.Duration) error {
	q := url.Values{"t": {strconv.Itoa(int(timeout.Seconds()))}}
	err := c.do(ctx, http.MethodPost, "/containers/"+id+"/stop", q, nil, nil)
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusNotModified {
		return nil
	}
	return err
}

// ContainerRemove force-removes a container and its anonymous volumes. A missing container is not an error.
func (c *Client) ContainerRemove(ctx context.Context, id string) error {
	err := c.do(ctx, http.MethodDelete, "/containers/"+id, url.Values{"force": {"1"}, "v": {"1"}}, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	var ae *APIError
	if errors.As(err, &ae) && ae.Status == http.StatusConflict && strings.Contains(ae.Message, "already in progress") {
		return nil
	}
	return err
}

type ContainerState struct {
	Status     string `json:"Status"` // created|running|paused|restarting|removing|exited|dead
	Running    bool   `json:"Running"`
	ExitCode   int    `json:"ExitCode"`
	Error      string `json:"Error"`
	OOMKilled  bool   `json:"OOMKilled"`
	StartedAt  string `json:"StartedAt"`
	FinishedAt string `json:"FinishedAt"`
}

type ContainerJSON struct {
	ID     string         `json:"Id"`
	Name   string         `json:"Name"`
	Image  string         `json:"Image"`
	State  ContainerState `json:"State"`
	Config struct {
		Labels   map[string]string `json:"Labels"`
		Hostname string            `json:"Hostname"`
		Env      []string          `json:"Env"`
	} `json:"Config"`
	HostConfig struct {
		PortBindings    map[string][]struct{ HostIP, HostPort string } `json:"PortBindings"`
		PublishAllPorts bool                                           `json:"PublishAllPorts"`
		NetworkMode     string                                         `json:"NetworkMode"`
	} `json:"HostConfig"`
	NetworkSettings struct {
		Networks map[string]struct {
			NetworkID string `json:"NetworkID"`
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
		Ports map[string][]struct{ HostIP, HostPort string } `json:"Ports"`
	} `json:"NetworkSettings"`
}

func (c *Client) ContainerInspect(ctx context.Context, id string) (*ContainerJSON, error) {
	var cj ContainerJSON
	return &cj, c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, nil, &cj)
}

type ContainerSummary struct {
	ID     string            `json:"Id"`
	Names  []string          `json:"Names"`
	Image  string            `json:"Image"`
	State  string            `json:"State"`
	Labels map[string]string `json:"Labels"`
	Ports  []struct {
		PublicPort int    `json:"PublicPort"`
		IP         string `json:"IP"`
	} `json:"Ports"`
}

// ContainerList lists all containers (running or not) carrying labels.
func (c *Client) ContainerList(ctx context.Context, labels map[string]string) ([]ContainerSummary, error) {
	q := labelFilter(labels)
	q.Set("all", "1")
	var out []ContainerSummary
	return out, c.do(ctx, http.MethodGet, "/containers/json", q, nil, &out)
}

// ---- networks ----

type NetworkCreate struct {
	Name       string            `json:"Name"`
	Driver     string            `json:"Driver"`
	Internal   bool              `json:"Internal"`
	Attachable bool              `json:"Attachable"`
	Labels     map[string]string `json:"Labels,omitempty"`
	Options    map[string]string `json:"Options,omitempty"`
	IPAM       *IPAM             `json:"IPAM,omitempty"`
}

type IPAM struct {
	Driver string       `json:"Driver"`
	Config []IPAMConfig `json:"Config"`
}

type IPAMConfig struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway,omitempty"`
}

func (c *Client) NetworkCreate(ctx context.Context, n NetworkCreate) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := c.do(ctx, http.MethodPost, "/networks/create", nil, n, &out)
	return out.ID, err
}

// NetworkRemove removes a network. A missing network is not an error.
func (c *Client) NetworkRemove(ctx context.Context, id string) error {
	err := c.do(ctx, http.MethodDelete, "/networks/"+id, nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

func (c *Client) NetworkConnect(ctx context.Context, network, container string) error {
	return c.networkConnect(ctx, network, container, nil)
}

// NetworkConnectNoGateway attaches a container to a network without letting
// that network become the container's default gateway. Docker 28+ publishes a
// container's ports only on its gateway network, so a manager that joins a
// session network must not move its gateway there (its published port would
// drop each time a session starts or stops). Older engines have no gateway
// priority and keep their previous behavior.
func (c *Client) NetworkConnectNoGateway(ctx context.Context, network, container string) error {
	if versionLess(c.version, "1.48") {
		return c.networkConnect(ctx, network, container, nil)
	}
	return c.networkConnect(ctx, network, container, map[string]any{"GwPriority": -1000})
}

func (c *Client) networkConnect(ctx context.Context, network, container string, endpoint map[string]any) error {
	body := map[string]any{"Container": container}
	if endpoint != nil {
		body["EndpointConfig"] = endpoint
	}
	err := c.do(ctx, http.MethodPost, "/networks/"+network+"/connect", nil, body, nil)
	var ae *APIError
	if errors.As(err, &ae) && (ae.Status == http.StatusForbidden || ae.Status == http.StatusConflict) &&
		strings.Contains(ae.Message, "already exists") {
		return nil
	}
	return err
}

func (c *Client) NetworkDisconnect(ctx context.Context, network, container string) error {
	err := c.do(ctx, http.MethodPost, "/networks/"+network+"/disconnect", nil, map[string]any{"Container": container, "Force": true}, nil)
	if IsNotFound(err) {
		return nil
	}
	var ae *APIError
	if errors.As(err, &ae) && strings.Contains(ae.Message, "is not connected") {
		return nil
	}
	return err
}

type NetworkSummary struct {
	ID       string            `json:"Id"`
	Name     string            `json:"Name"`
	Driver   string            `json:"Driver"`
	Scope    string            `json:"Scope"`
	Internal bool              `json:"Internal"`
	Labels   map[string]string `json:"Labels"`
	IPAM     struct {
		Config []IPAMConfig `json:"Config"`
	} `json:"IPAM"`
	Containers map[string]struct {
		Name        string `json:"Name"`
		IPv4Address string `json:"IPv4Address"`
	} `json:"Containers"`
	Options map[string]string `json:"Options"`
}

// NetworkList lists networks carrying labels (all networks when labels is nil).
func (c *Client) NetworkList(ctx context.Context, labels map[string]string) ([]NetworkSummary, error) {
	var q url.Values
	if labels != nil {
		q = labelFilter(labels)
	}
	var out []NetworkSummary
	return out, c.do(ctx, http.MethodGet, "/networks", q, nil, &out)
}

func (c *Client) NetworkInspect(ctx context.Context, id string) (*NetworkSummary, error) {
	var n NetworkSummary
	return &n, c.do(ctx, http.MethodGet, "/networks/"+id, nil, nil, &n)
}

// ---- volumes ----

func (c *Client) VolumeCreate(ctx context.Context, name string, labels map[string]string) error {
	return c.do(ctx, http.MethodPost, "/volumes/create", nil, map[string]any{"Name": name, "Labels": labels}, nil)
}

func (c *Client) VolumeRemove(ctx context.Context, name string) error {
	err := c.do(ctx, http.MethodDelete, "/volumes/"+name, nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// VolumeSummary is one entry of VolumeList.
type VolumeSummary struct {
	Name      string            `json:"Name"`
	Labels    map[string]string `json:"Labels"`
	CreatedAt string            `json:"CreatedAt"`
}

// VolumeList lists volumes carrying labels.
func (c *Client) VolumeList(ctx context.Context, labels map[string]string) ([]VolumeSummary, error) {
	var out struct {
		Volumes []VolumeSummary `json:"Volumes"`
	}
	return out.Volumes, c.do(ctx, http.MethodGet, "/volumes", labelFilter(labels), nil, &out)
}

// ---- lifecycle ----

func (c *Client) ContainerPause(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/pause", nil, nil, nil)
}

func (c *Client) ContainerUnpause(ctx context.Context, id string) error {
	return c.do(ctx, http.MethodPost, "/containers/"+id+"/unpause", nil, nil, nil)
}

// ---- files ----

// CopyToContainer extracts a tar archive at dir inside a (created or running) container.
func (c *Client) CopyToContainer(ctx context.Context, id, dir string, tarball []byte) error {
	return c.CopyToContainerReader(ctx, id, dir, bytes.NewReader(tarball))
}

// CopyToContainerReader extracts a tar stream into dir of a container
// (created, running or stopped).
func (c *Client) CopyToContainerReader(ctx context.Context, id, dir string, tarball io.Reader) error {
	u := c.base + c.path("/containers/"+id+"/archive") + "?" + url.Values{"path": {dir}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, tarball)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-tar")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &m) != nil || m.Message == "" {
			m.Message = strings.TrimSpace(string(b))
		}
		return &APIError{Status: resp.StatusCode, Message: m.Message}
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

// ---- exec ----

// ExecResult is the outcome of Exec.
type ExecResult struct {
	ExitCode int
	Output   []byte // stdout and stderr interleaved, truncated to the limit
}

// Exec runs cmd in a running container as user ("" = the image user) and
// waits for it. Output beyond limit bytes is dropped.
func (c *Client) Exec(ctx context.Context, id string, cmd []string, user string, env []string, limit int) (*ExecResult, error) {
	var created struct {
		ID string `json:"Id"`
	}
	body := map[string]any{"AttachStdout": true, "AttachStderr": true, "Tty": false, "Cmd": cmd, "User": user, "Env": env}
	if err := c.do(ctx, http.MethodPost, "/containers/"+id+"/exec", nil, body, &created); err != nil {
		return nil, err
	}
	resp, err := c.request(ctx, http.MethodPost, "/exec/"+created.ID+"/start", nil, map[string]any{"Detach": false, "Tty": false})
	if err != nil {
		return nil, err
	}
	out, err := demux(resp.Body, limit)
	resp.Body.Close()
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var info struct {
		Running  bool `json:"Running"`
		ExitCode int  `json:"ExitCode"`
	}
	for i := 0; i < 50; i++ { // the exit code lands shortly after the stream closes
		if err := c.do(ctx, http.MethodGet, "/exec/"+created.ID+"/json", nil, nil, &info); err != nil {
			return nil, err
		}
		if !info.Running {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return &ExecResult{ExitCode: info.ExitCode, Output: out}, nil
}

// demux reads Docker's multiplexed stdout/stderr stream (8-byte frame headers).
func demux(r io.Reader, limit int) ([]byte, error) {
	var out bytes.Buffer
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return out.Bytes(), nil
			}
			return out.Bytes(), err
		}
		n := int64(hdr[4])<<24 | int64(hdr[5])<<16 | int64(hdr[6])<<8 | int64(hdr[7])
		room := int64(limit - out.Len())
		if room < 0 {
			room = 0
		}
		take := min(n, room)
		if _, err := io.CopyN(&out, r, take); err != nil {
			return out.Bytes(), nil
		}
		if _, err := io.CopyN(io.Discard, r, n-take); err != nil {
			return out.Bytes(), nil
		}
	}
}

// ---- archives, commits and pushes (Phase 3) ----

// CopyFromContainer streams a tar archive of path (a file or directory) out of
// a container, running or stopped. The caller closes the reader.
func (c *Client) CopyFromContainer(ctx context.Context, id, path string) (io.ReadCloser, error) {
	resp, err := c.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/archive", url.Values{"path": {path}}, nil)
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// CommitOptions configure ContainerCommit.
type CommitOptions struct {
	Repo    string // repository, e.g. registry.example.com/team/desktop
	Tag     string
	Comment string
	Author  string
	Pause   bool
	// Config replaces the image config of the new image (Env, Cmd, Labels, …).
	Config *ContainerConfig
}

// ContainerCommit creates an image from a container's changes and returns its ID.
func (c *Client) ContainerCommit(ctx context.Context, id string, o CommitOptions) (string, error) {
	q := url.Values{"container": {id}, "repo": {o.Repo}, "tag": {o.Tag}, "comment": {o.Comment}, "author": {o.Author}}
	if !o.Pause {
		q.Set("pause", "0")
	}
	var out struct {
		ID string `json:"Id"`
	}
	var body any
	if o.Config != nil {
		body = o.Config
	}
	err := c.do(ctx, http.MethodPost, "/commit", q, body, &out)
	return out.ID, err
}

// ImageTag tags an image as repo:tag.
func (c *Client) ImageTag(ctx context.Context, image, repo, tag string) error {
	return c.do(ctx, http.MethodPost, "/images/"+image+"/tag", url.Values{"repo": {repo}, "tag": {tag}}, nil, nil)
}

// ImageRemove removes an image (a missing image is not an error).
func (c *Client) ImageRemove(ctx context.Context, image string) error {
	err := c.do(ctx, http.MethodDelete, "/images/"+image, url.Values{"noprune": {"0"}}, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// RegistryAuth are credentials for a registry push or pull.
type RegistryAuth struct {
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	ServerAddress string `json:"serveraddress,omitempty"`
}

// ImagePush pushes repo:tag and reports progress events; it returns the
// pushed digest when the daemon reports one.
func (c *Client) ImagePush(ctx context.Context, repo, tag string, auth *RegistryAuth, fn func(PullEvent)) (string, error) {
	u := c.base + c.path("/images/"+repo+"/push") + "?" + url.Values{"tag": {tag}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return "", err
	}
	a := RegistryAuth{}
	if auth != nil {
		a = *auth
	}
	b, _ := json.Marshal(a)
	req.Header.Set("X-Registry-Auth", base64.URLEncoding.EncodeToString(b))
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(msg, &m) != nil || m.Message == "" {
			m.Message = strings.TrimSpace(string(msg))
		}
		return "", &APIError{Status: resp.StatusCode, Message: m.Message}
	}
	dec := json.NewDecoder(resp.Body)
	digest := ""
	for {
		var ev struct {
			PullEvent
			Aux struct {
				Digest string `json:"Digest"`
			} `json:"aux"`
		}
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				return digest, nil
			}
			return digest, err
		}
		if ev.Error != "" {
			return digest, errors.New(ev.Error)
		}
		if ev.Aux.Digest != "" {
			digest = ev.Aux.Digest
		}
		if fn != nil {
			fn(ev.PullEvent)
		}
	}
}

// NetworkConnectNoGatewayIP is NetworkConnectNoGateway with a fixed IPv4
// address on the network (which must have a user-defined subnet).
func (c *Client) NetworkConnectNoGatewayIP(ctx context.Context, network, container, ip string) error {
	ep := map[string]any{"IPAMConfig": map[string]string{"IPv4Address": ip}}
	if !versionLess(c.version, "1.48") {
		ep["GwPriority"] = -1000
	}
	return c.networkConnect(ctx, network, container, ep)
}

// ---- egress gateways (health and logs of gluetun containers) ----

// ContainerHealth returns the status of a container's HEALTHCHECK
// (starting, healthy or unhealthy; "" when the image defines none) and the
// output of its last probe.
func (c *Client) ContainerHealth(ctx context.Context, id string) (status, lastOutput string, err error) {
	var cj struct {
		State struct {
			Health *struct {
				Status string `json:"Status"`
				Log    []struct {
					ExitCode int    `json:"ExitCode"`
					Output   string `json:"Output"`
				} `json:"Log"`
			} `json:"Health"`
		} `json:"State"`
	}
	if err := c.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, nil, &cj); err != nil {
		return "", "", err
	}
	h := cj.State.Health
	if h == nil {
		return "", "", nil
	}
	if n := len(h.Log); n > 0 {
		lastOutput = strings.TrimSpace(h.Log[n-1].Output)
	}
	return h.Status, lastOutput, nil
}

// ContainerLogs returns the last tail lines of a container's stdout and
// stderr (containers without a TTY), at most limit bytes.
func (c *Client) ContainerLogs(ctx context.Context, id string, tail, limit int) ([]byte, error) {
	q := url.Values{"stdout": {"1"}, "stderr": {"1"}, "tail": {strconv.Itoa(tail)}}
	resp, err := c.request(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/logs", q, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return demux(resp.Body, limit)
}

// ContainerWait waits for a container to exit and returns its exit code.
func (c *Client) ContainerWait(ctx context.Context, id string) (int, error) {
	var out struct {
		StatusCode int `json:"StatusCode"`
		Error      *struct {
			Message string `json:"Message"`
		} `json:"Error"`
	}
	if err := c.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/wait", nil, nil, &out); err != nil {
		return -1, err
	}
	if out.Error != nil && out.Error.Message != "" {
		return out.StatusCode, errors.New(out.Error.Message)
	}
	return out.StatusCode, nil
}
