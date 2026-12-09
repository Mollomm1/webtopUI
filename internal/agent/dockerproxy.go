package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The Docker proxy forwards the manager's Engine API calls to the local
// daemon, but only those webtopUI makes (ADR 0024): a compromised manager
// replica must not get root on the host through the agent. It refuses
// privileged containers, host namespaces, binds outside the allowed roots,
// devices and capabilities other than what sessions, storage sidecars and
// VPN gateways need, and every operation on containers, networks and
// volumes webtopUI does not manage (the agent's own container included).

// Labels the proxy trusts (see internal/runtime and internal/storage).
const (
	labelManaged = "webtopui.managed"
	labelKind    = "webtopui.kind"
)

type policy struct {
	// bindRoots are host directories binds may come from (storage root,
	// configured bind roots).
	bindRoots []string
	// self is the agent's own container (never touched).
	self string
}

type dockerProxy struct {
	rp  *httputil.ReverseProxy
	hc  *http.Client // to the daemon, for ownership checks
	pol func() policy

	mu    sync.Mutex
	owned map[string]ownedEntry
}

type ownedEntry struct {
	ok bool
	at time.Time
}

func newDockerProxy(dial func(ctx context.Context) (net.Conn, error), pol func() policy) *dockerProxy {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) },
		MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second, DisableCompression: true}
	p := &dockerProxy{hc: &http.Client{Transport: tr, Timeout: 30 * time.Second}, pol: pol, owned: map[string]ownedEntry{}}
	p.rp = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "docker"
			pr.Out.Host = "docker"
		},
		Transport:     tr,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if r.Context().Err() == nil {
				http.Error(w, "docker: "+err.Error(), http.StatusBadGateway)
			}
		},
	}
	return p
}

var versionRe = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)

type rule struct {
	method string
	re     *regexp.Regexp
	check  func(p *dockerProxy, r *http.Request, m []string) error
}

func re(s string) *regexp.Regexp { return regexp.MustCompile("^" + s + "$") }

const idRe = `([A-Za-z0-9][A-Za-z0-9_.-]*)`

var rules = []rule{
	{"GET", re(`/_ping`), nil},
	{"HEAD", re(`/_ping`), nil},
	{"GET", re(`/version`), nil},
	{"GET", re(`/info`), nil},
	// images
	{"GET", re(`/images/json`), nil},
	{"POST", re(`/images/create`), nil},
	{"GET", re(`/images/(.+)/json`), nil},
	{"GET", re(`/distribution/(.+)/json`), nil},
	{"POST", re(`/images/(.+)/tag`), nil},
	{"POST", re(`/images/(.+)/push`), nil},
	{"DELETE", re(`/images/(.+)`), nil},
	{"POST", re(`/commit`), checkCommit},
	// containers
	{"GET", re(`/containers/json`), nil},
	{"POST", re(`/containers/create`), checkCreate},
	{"GET", re(`/containers/` + idRe + `/json`), checkContainer},
	{"GET", re(`/containers/` + idRe + `/logs`), checkContainer},
	{"POST", re(`/containers/` + idRe + `/(start|stop|restart|kill|pause|unpause|wait)`), checkContainer},
	{"DELETE", re(`/containers/` + idRe), checkContainer},
	{"GET", re(`/containers/` + idRe + `/archive`), checkContainer},
	{"HEAD", re(`/containers/` + idRe + `/archive`), checkContainer},
	{"PUT", re(`/containers/` + idRe + `/archive`), checkContainer},
	{"POST", re(`/containers/` + idRe + `/exec`), checkExec},
	{"POST", re(`/exec/` + idRe + `/start`), nil},
	{"GET", re(`/exec/` + idRe + `/json`), nil},
	// networks
	{"GET", re(`/networks`), nil},
	{"GET", re(`/networks/` + idRe), nil},
	{"POST", re(`/networks/create`), checkNetworkCreate},
	{"POST", re(`/networks/` + idRe + `/(connect|disconnect)`), checkNetworkConnect},
	{"DELETE", re(`/networks/` + idRe), checkNetwork},
	// volumes
	{"GET", re(`/volumes`), nil},
	{"POST", re(`/volumes/create`), checkVolumeCreate},
	{"DELETE", re(`/volumes/` + idRe), checkVolume},
}

func (p *dockerProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/v1/docker")
	if m := versionRe.FindStringSubmatch(rest); m != nil {
		rest = m[1]
	}
	if strings.Contains(rest, "/../") || strings.HasSuffix(rest, "/..") {
		http.Error(w, "refused", http.StatusForbidden)
		return
	}
	for _, ru := range rules {
		if ru.method != r.Method {
			continue
		}
		m := ru.re.FindStringSubmatch(rest)
		if m == nil {
			continue
		}
		if ru.check != nil {
			if err := ru.check(p, r, m); err != nil {
				var nf noSuchObject
				if errors.As(err, &nf) {
					// Like Docker: callers tell "gone" from "refused".
					writeDockerError(w, http.StatusNotFound, nf.Error())
					return
				}
				writeDockerError(w, http.StatusForbidden, "webtopui-agent: "+err.Error())
				return
			}
		}
		r.URL.Path = strings.TrimPrefix(r.URL.Path, "/v1/docker")
		r.URL.RawPath = ""
		p.rp.ServeHTTP(w, r)
		return
	}
	writeDockerError(w, http.StatusForbidden, fmt.Sprintf("webtopui-agent: %s %s is not allowed", r.Method, rest))
}

func writeDockerError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": msg})
}

// readBody reads (and restores) a JSON request body.
func readBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		return err
	}
	r.Body = io.NopCloser(bytes.NewReader(b))
	r.ContentLength = int64(len(b))
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

// ---- ownership ----

// noSuchObject is a check on an object that does not exist: the proxy
// answers 404 as Docker would, so "remove if present" calls work.
type noSuchObject struct{ kind, id string }

func (e noSuchObject) Error() string { return fmt.Sprintf("No such %s: %s", e.kind, e.id) }

// owns returns nil when the object carries the webtopUI label (and is not
// the agent itself), noSuchObject when it does not exist, else an error.
func (p *dockerProxy) owns(ctx context.Context, kind, id string) error {
	ok, err := p.managed(ctx, kind, id)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s %s is not managed by webtopUI", kind, id)
	}
	return nil
}

func (p *dockerProxy) managed(ctx context.Context, kind, id string) (bool, error) {
	key := kind + "/" + id
	p.mu.Lock()
	e, ok := p.owned[key]
	p.mu.Unlock()
	if ok && time.Since(e.at) < 30*time.Second {
		return e.ok, nil
	}
	pol := p.pol()
	if kind == "container" && pol.self != "" && strings.HasPrefix(pol.self, id) {
		return false, nil // the agent itself, by id or id prefix
	}
	inspect := func(path string, v any) error {
		err := p.get(ctx, path, v)
		if errors.Is(err, errDockerNotFound) {
			return noSuchObject{kind, id}
		}
		return err
	}
	var labels map[string]string
	var objID string
	switch kind {
	case "container":
		var c struct {
			ID     string `json:"Id"`
			Config struct {
				Labels map[string]string `json:"Labels"`
			} `json:"Config"`
		}
		if err := inspect("/containers/"+url.PathEscape(id)+"/json", &c); err != nil {
			return false, err
		}
		labels, objID = c.Config.Labels, c.ID
	case "network":
		var n struct {
			ID     string            `json:"Id"`
			Labels map[string]string `json:"Labels"`
		}
		if err := inspect("/networks/"+url.PathEscape(id), &n); err != nil {
			return false, err
		}
		labels, objID = n.Labels, n.ID
	case "volume":
		var v struct {
			Name   string            `json:"Name"`
			Labels map[string]string `json:"Labels"`
		}
		if err := inspect("/volumes/"+url.PathEscape(id), &v); err != nil {
			return false, err
		}
		labels, objID = v.Labels, v.Name
	}
	res := labels[labelManaged] == "true" && !(kind == "container" && pol.self != "" && strings.HasPrefix(objID, pol.self))
	if kind == "container" && pol.self != "" && (objID == pol.self || strings.HasPrefix(pol.self, id)) {
		res = false
	}
	p.mu.Lock()
	if len(p.owned) > 4096 {
		p.owned = map[string]ownedEntry{}
	}
	p.owned[key] = ownedEntry{ok: res, at: time.Now()}
	p.mu.Unlock()
	return res, nil
}

var errDockerNotFound = errors.New("not found")

func (p *dockerProxy) get(ctx context.Context, path string, v any) error {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker"+path, nil)
	resp, err := p.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return errDockerNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("inspect: status %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

func checkContainer(p *dockerProxy, r *http.Request, m []string) error {
	return p.owns(r.Context(), "container", m[1])
}

func checkNetwork(p *dockerProxy, r *http.Request, m []string) error {
	return p.owns(r.Context(), "network", m[1])
}

func checkVolume(p *dockerProxy, r *http.Request, m []string) error {
	return p.owns(r.Context(), "volume", m[1])
}

func checkExec(p *dockerProxy, r *http.Request, m []string) error {
	if err := checkContainer(p, r, m); err != nil {
		return err
	}
	var body struct {
		Privileged bool `json:"Privileged"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if body.Privileged {
		return fmt.Errorf("privileged exec is not allowed")
	}
	return nil
}

func checkCommit(p *dockerProxy, r *http.Request, _ []string) error {
	return p.owns(r.Context(), "container", r.URL.Query().Get("container"))
}

func checkNetworkConnect(p *dockerProxy, r *http.Request, m []string) error {
	var body struct {
		Container string `json:"Container"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	pol := p.pol()
	if pol.self != "" && (body.Container == pol.self || strings.HasPrefix(pol.self, body.Container) && len(body.Container) >= 12) {
		// The agent joins session networks to relay their traffic.
		if ok, err := p.managed(r.Context(), "network", m[1]); err != nil || !ok {
			if err != nil {
				return err
			}
			return fmt.Errorf("the agent only joins networks managed by webtopUI")
		}
		return nil
	}
	return p.owns(r.Context(), "container", body.Container)
}

func checkNetworkCreate(_ *dockerProxy, r *http.Request, _ []string) error {
	var body struct {
		Driver string            `json:"Driver"`
		Labels map[string]string `json:"Labels"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if body.Labels[labelManaged] != "true" {
		return fmt.Errorf("networks must carry the %s label", labelManaged)
	}
	if body.Driver != "" && body.Driver != "bridge" {
		return fmt.Errorf("only bridge networks may be created")
	}
	return nil
}

func checkVolumeCreate(_ *dockerProxy, r *http.Request, _ []string) error {
	var body struct {
		Driver     string            `json:"Driver"`
		DriverOpts map[string]string `json:"DriverOpts"`
		Labels     map[string]string `json:"Labels"`
	}
	if err := readBody(r, &body); err != nil {
		return err
	}
	if body.Labels[labelManaged] != "true" {
		return fmt.Errorf("volumes must carry the %s label", labelManaged)
	}
	if (body.Driver != "" && body.Driver != "local") || len(body.DriverOpts) > 0 {
		return fmt.Errorf("only plain local volumes may be created")
	}
	return nil
}

// createBody is the part of POST /containers/create the policy looks at.
type createBody struct {
	Labels     map[string]string `json:"Labels"`
	HostConfig struct {
		Privileged        bool              `json:"Privileged"`
		NetworkMode       string            `json:"NetworkMode"`
		PidMode           string            `json:"PidMode"`
		IpcMode           string            `json:"IpcMode"`
		UTSMode           string            `json:"UTSMode"`
		UsernsMode        string            `json:"UsernsMode"`
		CgroupnsMode      string            `json:"CgroupnsMode"`
		CgroupParent      string            `json:"CgroupParent"`
		Binds             []string          `json:"Binds"`
		VolumesFrom       []string          `json:"VolumesFrom"`
		CapAdd            []string          `json:"CapAdd"`
		SecurityOpt       []string          `json:"SecurityOpt"`
		Sysctls           map[string]string `json:"Sysctls"`
		DeviceCgroupRules []string          `json:"DeviceCgroupRules"`
		Devices           []struct {
			PathOnHost string `json:"PathOnHost"`
		} `json:"Devices"`
		Mounts []struct {
			Type   string `json:"Type"`
			Source string `json:"Source"`
			Target string `json:"Target"`
		} `json:"Mounts"`
	} `json:"HostConfig"`
}

func checkCreate(p *dockerProxy, r *http.Request, _ []string) error {
	var b createBody
	if err := readBody(r, &b); err != nil {
		return err
	}
	return p.pol().checkCreate(&b)
}

func (pol policy) checkCreate(b *createBody) error {
	if b.Labels[labelManaged] != "true" {
		return fmt.Errorf("containers must carry the %s label", labelManaged)
	}
	kind := b.Labels[labelKind]
	hc := b.HostConfig
	if hc.Privileged {
		return fmt.Errorf("privileged containers are not allowed")
	}
	for name, v := range map[string]string{"network": hc.NetworkMode, "pid": hc.PidMode, "ipc": hc.IpcMode,
		"uts": hc.UTSMode, "userns": hc.UsernsMode, "cgroupns": hc.CgroupnsMode} {
		if v == "host" || strings.HasPrefix(v, "container:") {
			return fmt.Errorf("%s mode %q is not allowed", name, v)
		}
	}
	if hc.CgroupParent != "" || len(hc.VolumesFrom) > 0 || len(hc.DeviceCgroupRules) > 0 {
		return fmt.Errorf("cgroup parents, device cgroup rules and volumes-from are not allowed")
	}
	for _, bind := range hc.Binds {
		src, _, _ := strings.Cut(bind, ":")
		if strings.HasPrefix(src, "/") {
			if err := pol.checkBindSource(src); err != nil {
				return err
			}
		}
	}
	for _, m := range hc.Mounts {
		switch m.Type {
		case "bind":
			if err := pol.checkBindSource(m.Source); err != nil {
				return err
			}
		case "volume", "tmpfs", "":
		default:
			return fmt.Errorf("mount type %q is not allowed", m.Type)
		}
	}
	for _, d := range hc.Devices {
		if !deviceAllowed(kind, d.PathOnHost) {
			return fmt.Errorf("device %s is not allowed", d.PathOnHost)
		}
	}
	for _, c := range hc.CapAdd {
		c = strings.TrimPrefix(strings.ToUpper(c), "CAP_")
		switch {
		case kind == "storage" && c == "SYS_ADMIN", kind == "egress" && c == "NET_ADMIN":
		default:
			return fmt.Errorf("capability %s is not allowed", c)
		}
	}
	for _, o := range hc.SecurityOpt {
		switch {
		case strings.HasPrefix(o, "no-new-privileges"):
		case kind == "storage" && o == "apparmor=unconfined":
		default:
			return fmt.Errorf("security option %q is not allowed", o)
		}
	}
	for k := range hc.Sysctls {
		if !strings.HasPrefix(k, "net.") {
			return fmt.Errorf("sysctl %s is not allowed", k)
		}
	}
	return nil
}

func (pol policy) checkBindSource(src string) error {
	clean := path.Clean(src)
	if clean != src && clean+"/" != src {
		return fmt.Errorf("bind source %q is not a clean path", src)
	}
	if strings.Contains(clean, "docker.sock") || strings.HasPrefix(clean, "/run/docker") || strings.HasPrefix(clean, "/var/run/docker") {
		return fmt.Errorf("the Docker socket may not be bound")
	}
	for _, root := range pol.bindRoots {
		if root != "" && root != "/" && (clean == root || strings.HasPrefix(clean, strings.TrimSuffix(root, "/")+"/")) {
			return nil
		}
	}
	return fmt.Errorf("bind source %s is outside the allowed directories", src)
}

func deviceAllowed(kind, dev string) bool {
	switch {
	case strings.HasPrefix(dev, "/dev/dri/"):
		return true
	case strings.HasPrefix(dev, "/dev/nvidia"):
		return true
	case dev == "/dev/fuse":
		return kind == "storage"
	case dev == "/dev/net/tun":
		return kind == "egress"
	}
	return false
}
