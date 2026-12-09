package agent

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeDocker answers inspections from fixed objects and records what the
// proxy forwards.
type fakeDocker struct {
	containers map[string]map[string]string // id → labels
	networks   map[string]map[string]string
	volumes    map[string]map[string]string
	forwarded  []string
	lastBody   string
}

func (d *fakeDocker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if i := strings.Index(path[1:], "/"); strings.HasPrefix(path, "/v1.") && i > 0 {
		path = path[i+1:]
	}
	if r.Method == http.MethodGet {
		parts := strings.Split(strings.Trim(path, "/"), "/")
		switch {
		case len(parts) == 3 && parts[0] == "containers" && parts[2] == "json":
			if l, ok := d.containers[parts[1]]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"Id": parts[1], "Config": map[string]any{"Labels": l}})
				return
			}
			http.NotFound(w, r)
			return
		case len(parts) == 2 && parts[0] == "networks":
			if l, ok := d.networks[parts[1]]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"Id": parts[1], "Labels": l})
				return
			}
			http.NotFound(w, r)
			return
		case len(parts) == 2 && parts[0] == "volumes":
			if l, ok := d.volumes[parts[1]]; ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"Name": parts[1], "Labels": l})
				return
			}
			http.NotFound(w, r)
			return
		}
	}
	b, _ := io.ReadAll(r.Body)
	d.lastBody = string(b)
	d.forwarded = append(d.forwarded, r.Method+" "+r.URL.Path)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{}`))
}

func newTestProxy(t *testing.T) (*dockerProxy, *fakeDocker) {
	t.Helper()
	managed := map[string]string{labelManaged: "true"}
	d := &fakeDocker{
		containers: map[string]map[string]string{"sess1": managed, "foreign": {}, "agentself0000": managed},
		networks:   map[string]map[string]string{"sessnet": managed, "othernet": {}},
		volumes:    map[string]map[string]string{"profile": managed, "data": {}},
	}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	dial := func(ctx context.Context) (net.Conn, error) { return (&net.Dialer{}).DialContext(ctx, "tcp", addr) }
	p := newDockerProxy(dial, func() policy {
		return policy{bindRoots: []string{"/run/webtopui/storage", "/srv/shared"}, self: "agentself0000"}
	})
	return p, d
}

func call(p *dockerProxy, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/v1/docker"+path, strings.NewReader(body))
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func create(labels map[string]string, hc map[string]any) string {
	b, _ := json.Marshal(map[string]any{"Image": "x", "Labels": labels, "HostConfig": hc})
	return string(b)
}

func TestDockerProxyAllowlist(t *testing.T) {
	p, d := newTestProxy(t)
	session := map[string]string{labelManaged: "true", labelKind: "session"}
	storage := map[string]string{labelManaged: "true", labelKind: "storage"}
	tests := []struct {
		name, method, path, body string
		allowed                  bool
	}{
		{"ping", "GET", "/v1.44/_ping", "", true},
		{"info", "GET", "/info", "", true},
		{"pull", "POST", "/v1.44/images/create?fromImage=x", "", true},
		{"swarm", "POST", "/v1.44/swarm/init", "{}", false},
		{"plugins", "POST", "/plugins/pull", "{}", false},
		{"traversal", "GET", "/containers/../info", "", false},
		{"create unlabeled", "POST", "/containers/create", create(nil, nil), false},
		{"create session", "POST", "/containers/create", create(session, map[string]any{
			"Mounts": []map[string]string{{"Type": "volume", "Source": "profile", "Target": "/config"},
				{"Type": "bind", "Source": "/run/webtopui/storage/s1/m1", "Target": "/config/Drive"}},
			"Devices":     []map[string]string{{"PathOnHost": "/dev/dri/renderD128"}},
			"SecurityOpt": []string{"no-new-privileges:true"},
			"Sysctls":     map[string]string{"net.ipv6.conf.all.disable_ipv6": "1"},
		}), true},
		{"privileged", "POST", "/containers/create", create(session, map[string]any{"Privileged": true}), false},
		{"host network", "POST", "/containers/create", create(session, map[string]any{"NetworkMode": "host"}), false},
		{"pid of another container", "POST", "/containers/create", create(session, map[string]any{"PidMode": "container:x"}), false},
		{"bind outside roots", "POST", "/containers/create", create(session, map[string]any{"Binds": []string{"/etc:/host-etc"}}), false},
		{"bind docker socket", "POST", "/containers/create", create(session, map[string]any{
			"Binds": []string{"/var/run/docker.sock:/var/run/docker.sock"}}), false},
		{"bind escaping a root", "POST", "/containers/create", create(session, map[string]any{
			"Binds": []string{"/run/webtopui/storage/../../../etc:/x"}}), false},
		{"bind a root lookalike", "POST", "/containers/create", create(session, map[string]any{
			"Binds": []string{"/run/webtopui/storage-evil:/x"}}), false},
		{"named volume bind", "POST", "/containers/create", create(session, map[string]any{"Binds": []string{"profile:/config"}}), true},
		{"session SYS_ADMIN", "POST", "/containers/create", create(session, map[string]any{"CapAdd": []string{"SYS_ADMIN"}}), false},
		{"session fuse", "POST", "/containers/create", create(session, map[string]any{
			"Devices": []map[string]string{{"PathOnHost": "/dev/fuse"}}}), false},
		{"session apparmor unconfined", "POST", "/containers/create", create(session, map[string]any{
			"SecurityOpt": []string{"apparmor=unconfined"}}), false},
		{"storage sidecar", "POST", "/containers/create", create(storage, map[string]any{
			"CapAdd": []string{"SYS_ADMIN"}, "Devices": []map[string]string{{"PathOnHost": "/dev/fuse"}},
			"SecurityOpt": []string{"apparmor=unconfined"},
			"Binds":       []string{"/run/webtopui/storage/s1:/mnt/storage:rshared"}}), true},
		{"kernel sysctl", "POST", "/containers/create", create(session, map[string]any{
			"Sysctls": map[string]string{"kernel.shmmax": "1"}}), false},
		{"cgroup parent", "POST", "/containers/create", create(session, map[string]any{"CgroupParent": "/x"}), false},
		{"start managed", "POST", "/v1.44/containers/sess1/start", "", true},
		{"start foreign", "POST", "/v1.44/containers/foreign/start", "", false},
		{"remove the agent", "DELETE", "/containers/agentself0000", "", false},
		{"stop the agent by short id", "POST", "/containers/agentself/stop", "", false},
		{"archive managed", "PUT", "/containers/sess1/archive?path=/", "tar", true},
		{"exec managed", "POST", "/containers/sess1/exec", `{"Cmd":["ls"]}`, true},
		{"exec privileged", "POST", "/containers/sess1/exec", `{"Cmd":["ls"],"Privileged":true}`, false},
		{"exec foreign", "POST", "/containers/foreign/exec", `{"Cmd":["ls"]}`, false},
		{"commit managed", "POST", "/commit?container=sess1&repo=x", "{}", true},
		{"commit foreign", "POST", "/commit?container=foreign&repo=x", "{}", false},
		{"network create", "POST", "/networks/create", `{"Name":"n","Driver":"bridge","Labels":{"webtopui.managed":"true"}}`, true},
		{"network create macvlan", "POST", "/networks/create", `{"Name":"n","Driver":"macvlan","Labels":{"webtopui.managed":"true"}}`, false},
		{"network create unlabeled", "POST", "/networks/create", `{"Name":"n"}`, false},
		{"network delete foreign", "DELETE", "/networks/othernet", "", false},
		{"connect managed container", "POST", "/networks/othernet/connect", `{"Container":"sess1"}`, true},
		{"connect foreign container", "POST", "/networks/sessnet/connect", `{"Container":"foreign"}`, false},
		{"agent joins session network", "POST", "/networks/sessnet/connect", `{"Container":"agentself0000"}`, true},
		{"agent joins foreign network", "POST", "/networks/othernet/connect", `{"Container":"agentself0000"}`, false},
		{"volume create", "POST", "/volumes/create", `{"Name":"v","Labels":{"webtopui.managed":"true"}}`, true},
		{"volume create with driver opts", "POST", "/volumes/create",
			`{"Name":"v","Labels":{"webtopui.managed":"true"},"DriverOpts":{"type":"nfs","device":":/x"}}`, false},
		{"volume delete managed", "DELETE", "/volumes/profile", "", true},
		{"volume delete foreign", "DELETE", "/volumes/data", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			n := len(d.forwarded)
			w := call(p, tt.method, tt.path, tt.body)
			forwarded := len(d.forwarded) > n
			if tt.allowed && (w.Code != http.StatusOK || !forwarded) {
				t.Fatalf("refused (%d): %s", w.Code, w.Body)
			}
			if !tt.allowed && (w.Code != http.StatusForbidden || forwarded) {
				t.Fatalf("allowed (%d, forwarded %v)", w.Code, forwarded)
			}
			if tt.allowed && tt.body != "" && d.lastBody != tt.body {
				t.Fatalf("daemon received body %q, want %q", d.lastBody, tt.body)
			}
		})
	}
}

func TestDockerProxyStripsPrefix(t *testing.T) {
	p, d := newTestProxy(t)
	if w := call(p, "POST", "/v1.44/containers/sess1/stop?t=10", ""); w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if got := d.forwarded[len(d.forwarded)-1]; got != "POST /v1.44/containers/sess1/stop" {
		t.Errorf("forwarded %q", got)
	}
}

// A check on an object that does not exist answers 404 like Docker (not
// 403), so "remove if present" calls from the manager succeed; nothing is
// forwarded.
func TestDockerProxyMissingObjectIs404(t *testing.T) {
	p, d := newTestProxy(t)
	for _, c := range []struct{ method, path, body string }{
		{"DELETE", "/volumes/gone", ""},
		{"DELETE", "/containers/gone?force=1", ""},
		{"POST", "/containers/gone/stop", ""},
		{"POST", "/containers/gone/start", ""},
		{"DELETE", "/networks/gone", ""},
		{"POST", "/networks/sessnet/connect", `{"Container":"gone"}`},
	} {
		n := len(d.forwarded)
		w := call(p, c.method, c.path, c.body)
		if w.Code != http.StatusNotFound || len(d.forwarded) > n {
			t.Errorf("%s %s: %d (forwarded %v), want 404", c.method, c.path, w.Code, len(d.forwarded) > n)
		}
		var body struct{ Message string }
		if json.Unmarshal(w.Body.Bytes(), &body) != nil || !strings.HasPrefix(body.Message, "No such ") {
			t.Errorf("%s %s: body %s", c.method, c.path, w.Body)
		}
	}
}
