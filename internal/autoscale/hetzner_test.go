package autoscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeHetzner is a small Hetzner Cloud API: servers in memory, label
// selectors of the form k=v,k2=v2, pages of pageSize servers.
type fakeHetzner struct {
	t        *testing.T
	mu       sync.Mutex
	servers  map[int64]map[string]any
	nextID   int64
	pageSize int
	creates  []map[string]any // decoded POST /servers bodies
	pages    []string         // query strings of GET /servers
}

func newFakeHetzner(t *testing.T) (*fakeHetzner, *httptest.Server) {
	f := &fakeHetzner{t: t, servers: map[int64]map[string]any{}, nextID: 100, pageSize: 2}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	return f, ts
}

func hzErr(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": msg, "details": map[string]any{}}})
}

func hzJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeHetzner) add(name string, labels map[string]string, publicIP, privateIP string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	l := map[string]any{}
	for k, v := range labels {
		l[k] = v
	}
	s := map[string]any{"id": f.nextID, "name": name, "status": "running", "created": "2026-12-01T10:00:00+00:00",
		"labels": l, "public_net": map[string]any{"ipv4": nil}, "private_net": []any{}}
	if publicIP != "" {
		s["public_net"] = map[string]any{"ipv4": map[string]any{"ip": publicIP, "blocked": false}}
	}
	if privateIP != "" {
		s["private_net"] = []any{map[string]any{"network": 4711, "ip": privateIP}}
	}
	f.servers[f.nextID] = s
	return f.nextID
}

func (f *fakeHetzner) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer hz-token" {
		hzErr(w, http.StatusUnauthorized, "unauthorized", "unable to authenticate")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v1")
	switch {
	case r.Method == http.MethodPost && path == "/servers":
		if r.Header.Get("Content-Type") != "application/json" {
			hzErr(w, http.StatusBadRequest, "invalid_input", "want JSON")
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			hzErr(w, http.StatusBadRequest, "json_error", err.Error())
			return
		}
		for _, s := range f.servers {
			if s["name"] == body["name"] {
				hzErr(w, http.StatusConflict, "uniqueness_error", "server name is already used")
				return
			}
		}
		f.creates = append(f.creates, body)
		f.nextID++
		s := map[string]any{"id": f.nextID, "name": body["name"], "status": "initializing",
			"created": time.Now().UTC().Format(time.RFC3339), "labels": body["labels"],
			"public_net":  map[string]any{"ipv4": map[string]any{"ip": "203.0.113." + strconv.FormatInt(f.nextID%250, 10)}},
			"private_net": []any{}}
		f.servers[f.nextID] = s
		hzJSON(w, http.StatusCreated, map[string]any{"server": s, "action": map[string]any{"id": 1, "command": "create_server"},
			"next_actions": []any{}, "root_password": nil})
	case r.Method == http.MethodGet && path == "/servers":
		f.pages = append(f.pages, r.URL.RawQuery)
		want := map[string]string{}
		if sel := r.URL.Query().Get("label_selector"); sel != "" {
			for _, term := range strings.Split(sel, ",") {
				k, v, _ := strings.Cut(term, "=")
				want[k] = v
			}
		}
		var ids []int64
		for id, s := range f.servers {
			labels := map[string]string{}
			for k, v := range s["labels"].(map[string]any) {
				labels[k] = v.(string)
			}
			if hasLabels(labels, want) {
				ids = append(ids, id)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 1 {
			page = 1
		}
		var servers []any
		for i := (page - 1) * f.pageSize; i < len(ids) && i < page*f.pageSize; i++ {
			servers = append(servers, f.servers[ids[i]])
		}
		var next any
		if page*f.pageSize < len(ids) {
			next = page + 1
		}
		hzJSON(w, http.StatusOK, map[string]any{"servers": servers, "meta": map[string]any{"pagination": map[string]any{
			"page": page, "per_page": f.pageSize, "previous_page": nil, "next_page": next, "total_entries": len(ids)}}})
	case strings.HasPrefix(path, "/servers/"):
		id, _ := strconv.ParseInt(strings.TrimPrefix(path, "/servers/"), 10, 64)
		s, ok := f.servers[id]
		if !ok {
			hzErr(w, http.StatusNotFound, "not_found", fmt.Sprintf("server with ID '%d' not found", id))
			return
		}
		switch r.Method {
		case http.MethodGet:
			hzJSON(w, http.StatusOK, map[string]any{"server": s})
		case http.MethodDelete:
			delete(f.servers, id)
			hzJSON(w, http.StatusOK, map[string]any{"action": map[string]any{"id": 2, "command": "delete_server"}})
		default:
			hzErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
		}
	default:
		hzErr(w, http.StatusNotFound, "not_found", "no route")
	}
}

func hetznerConfig(apiURL string) map[string]any {
	return map[string]any{"server_type": "cx32", "location": "fsn1", "ssh_keys": "deploy key, 123",
		"networks": "42", "firewalls": []any{"7", float64(8)}, "api_url": apiURL + "/v1"}
}

func newTestHetzner(t *testing.T, apiURL string) Provider {
	t.Helper()
	p, err := New(KindHetzner, hetznerConfig(apiURL), map[string]string{"token": "hz-token"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind() != KindHetzner {
		t.Fatalf("Kind = %s", p.Kind())
	}
	return p
}

func TestHetznerCreate(t *testing.T) {
	f, ts := newFakeHetzner(t)
	p := newTestHetzner(t, ts.URL)
	ud := UserData(BootPayload{Manager: "https://m", Token: "t"})
	in, err := p.Create(context.Background(), HostRequest{Name: "webtopui-eu-3f2a1c", UserData: ud, Boot: "ignored",
		Labels: map[string]string{"webtopui-autoscale": "cfg-1", "zone": "EU west/1 ", "webtopui.example.com/role": "host"}})
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != "101" || in.Name != "webtopui-eu-3f2a1c" || in.Status != "initializing" || in.IP != "203.0.113.101" ||
		in.CreatedAt.IsZero() {
		t.Errorf("instance = %+v", in)
	}
	if len(f.creates) != 1 {
		t.Fatalf("%d creates", len(f.creates))
	}
	body := f.creates[0]
	want := map[string]any{
		"name": "webtopui-eu-3f2a1c", "server_type": "cx32", "image": "ubuntu-24.04", "location": "fsn1",
		"ssh_keys": []any{"deploy key", float64(123)}, "networks": []any{float64(42)},
		"firewalls": []any{map[string]any{"firewall": float64(7)}, map[string]any{"firewall": float64(8)}},
		"user_data": ud, "start_after_create": true,
		"labels": map[string]any{"webtopui-autoscale": "cfg-1", "zone": "EU-west-1", "webtopui.example.com/role": "host"},
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("create body:\n got %v\nwant %v", body, want)
	}

	// Hetzner errors become readable *APIErrors.
	_, err = p.Create(context.Background(), HostRequest{Name: "webtopui-eu-3f2a1c"})
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != http.StatusConflict || ae.Code != "uniqueness_error" ||
		err.Error() != "hetzner: POST /servers: uniqueness_error: server name is already used (HTTP 409)" {
		t.Errorf("duplicate create: %v", err)
	}
	for name, req := range map[string]HostRequest{
		"bad name":      {Name: "web_top"},
		"bad label key": {Name: "ok", Labels: map[string]string{"-bad": "x"}},
		"reserved key":  {Name: "ok", Labels: map[string]string{"hetzner.cloud/x": "x"}},
		"user data":     {Name: "ok", UserData: strings.Repeat("x", hetznerMaxUserData+1)},
	} {
		if _, err := p.Create(context.Background(), req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(f.creates) != 1 {
		t.Errorf("invalid requests reached the API: %d creates", len(f.creates))
	}
}

func TestHetznerLabelValue(t *testing.T) {
	for in, want := range map[string]string{
		"cfg-1":                                 "cfg-1",
		"EU west/1 ":                            "EU-west-1",
		"-_.x.-_":                               "x",
		"é":                                     "",
		"":                                      "",
		strings.Repeat("a", 62) + "-b":          strings.Repeat("a", 62),
		"0123e4567-e89b-12d3-a456-426614174000": "0123e4567-e89b-12d3-a456-426614174000",
	} {
		got := hetznerLabelValue(in)
		if got != want {
			t.Errorf("hetznerLabelValue(%q) = %q, want %q", in, got, want)
		}
		if !hzLabelRe.MatchString(got) {
			t.Errorf("hetznerLabelValue(%q) = %q is not a valid value", in, got)
		}
	}
}

func TestHetznerGetDelete(t *testing.T) {
	f, ts := newFakeHetzner(t)
	p := newTestHetzner(t, ts.URL)
	ctx := context.Background()
	pub := f.add("a", map[string]string{"k": "v"}, "198.51.100.7", "10.0.0.2")
	priv := f.add("b", nil, "", "10.0.0.3")

	in, err := p.Get(ctx, strconv.FormatInt(pub, 10))
	if err != nil {
		t.Fatal(err)
	}
	if in.Name != "a" || in.Status != "running" || in.IP != "198.51.100.7" || in.Labels["k"] != "v" ||
		!in.CreatedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("Get = %+v", in)
	}
	if in, err := p.Get(ctx, strconv.FormatInt(priv, 10)); err != nil || in.IP != "10.0.0.3" {
		t.Errorf("private IP fallback: %+v, %v", in, err)
	}
	if _, err := p.Get(ctx, "999"); err != ErrNotFound {
		t.Errorf("Get missing: %v", err)
	}
	if _, err := p.Get(ctx, "../x"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get with a bad id: %v", err)
	}

	id := strconv.FormatInt(pub, 10)
	if err := p.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.servers[pub]; ok {
		t.Error("server not deleted")
	}
	if err := p.Delete(ctx, id); err != nil {
		t.Errorf("deleting a gone server: %v", err)
	}
	if err := p.Delete(ctx, "1/../2"); err == nil {
		t.Error("bad id accepted")
	}
}

// A 404 without Hetzner's not_found code (a proxy, a wrong API URL) must not
// pass for a deleted server.
func TestHetznerDeleteWrongURL(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	defer ts.Close()
	p := newTestHetzner(t, ts.URL)
	if err := p.Delete(context.Background(), "5"); err == nil {
		t.Error("Delete against a plain 404 succeeded")
	}
	if _, err := p.Get(context.Background(), "5"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get against a plain 404: %v", err)
	}
}

func TestHetznerList(t *testing.T) {
	f, ts := newFakeHetzner(t)
	p := newTestHetzner(t, ts.URL)
	want := map[string]bool{}
	for i := range 5 {
		labels := map[string]string{"webtopui-autoscale": "cfg-1", "zone": "eu"}
		if i == 2 {
			labels["webtopui-autoscale"] = "cfg-2"
		}
		id := f.add(fmt.Sprintf("h%d", i), labels, "", "")
		if i != 2 {
			want[strconv.FormatInt(id, 10)] = true
		}
	}
	list, err := p.List(context.Background(), map[string]string{"zone": "eu", "webtopui-autoscale": "cfg-1"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, in := range list {
		got[in.ID] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("List = %v, want %v", got, want)
	}
	if len(f.pages) != 2 ||
		f.pages[0] != "label_selector=webtopui-autoscale%3Dcfg-1%2Czone%3Deu&page=1&per_page=50" ||
		!strings.Contains(f.pages[1], "page=2") {
		t.Errorf("pages requested: %q", f.pages)
	}
	all, err := p.List(context.Background(), nil)
	if err != nil || len(all) != 5 {
		t.Errorf("List(nil) = %d, %v", len(all), err)
	}
}

func TestHetznerAuthError(t *testing.T) {
	_, ts := newFakeHetzner(t)
	p, err := New(KindHetzner, hetznerConfig(ts.URL), map[string]string{"token": "wrong"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.List(context.Background(), nil)
	if err == nil || !strings.Contains(err.Error(), "unable to authenticate") || !strings.Contains(err.Error(), "HTTP 401") ||
		strings.Contains(err.Error(), "wrong") {
		t.Errorf("auth error: %v", err)
	}
}
