package autoscale

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const pveAuth = "PVEAPIToken=root@pam!webtopui=s3cret-uuid"

type fakeVM struct {
	name, status, tags, desc, smbios1, cores, memory string
	template                                         bool
}

type fakeTask struct {
	polls int // "running" answers left
	exit  string
}

// fakePVE is a small Proxmox VE API for node "pve". Tasks answer "running"
// twice before they stop; their effect is applied when they are created.
type fakePVE struct {
	t        *testing.T
	mu       sync.Mutex
	vms      map[int]*fakeVM
	tasks    map[string]*fakeTask
	seq      int
	log      []string              // "METHOD path" of every request
	forms    map[string]url.Values // last form per "METHOD path"
	fail     map[string]string     // task type → exit status
	takenID  int                   // nextid answers this once (another client's ID)
	taskPoll int                   // "running" answers per task
	slow     map[string]int        // task type → "running" answers, instead of taskPoll
}

func newFakePVE(t *testing.T) *fakePVE {
	return &fakePVE{t: t, taskPoll: 2, forms: map[string]url.Values{}, tasks: map[string]*fakeTask{}, fail: map[string]string{},
		slow: map[string]int{},
		vms: map[int]*fakeVM{
			100:  {name: "someone-elses", status: "running", tags: "prod"},
			9000: {name: "webtopui-template", status: "stopped", tags: "webtopui", template: true},
		}}
}

// pveFail answers with Proxmox's style of error: the message is the HTTP
// reason phrase, which net/http cannot set, so write the answer by hand.
func pveFail(w http.ResponseWriter, code int, reason string, errs map[string]string) {
	body, _ := json.Marshal(map[string]any{"data": nil, "errors": errs})
	if errs == nil {
		body = []byte(`{"data":null}`)
	}
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		panic(err)
	}
	defer conn.Close()
	fmt.Fprintf(buf, "HTTP/1.1 %d %s\r\nContent-Type: application/json;charset=UTF-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		code, reason, len(body), body)
	_ = buf.Flush()
}

func pveData(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json;charset=UTF-8")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": v})
}

func (f *fakePVE) task(typ string, vmid int) string {
	f.seq++
	upid := fmt.Sprintf("UPID:pve:%08X:0000ABCD:6571F00D:%s:%d:root@pam!webtopui:", f.seq, typ, vmid)
	exit := "OK"
	if e, ok := f.fail[typ]; ok {
		exit = e
	}
	polls := f.taskPoll
	if n, ok := f.slow[typ]; ok {
		polls = n
	}
	f.tasks[upid] = &fakeTask{polls: polls, exit: exit}
	return upid
}

func (f *fakePVE) nextFree() int {
	for id := 100; ; id++ {
		if _, ok := f.vms[id]; !ok {
			return id
		}
	}
}

func (f *fakePVE) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != pveAuth {
		pveFail(w, http.StatusUnauthorized, "authentication failure", nil)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api2/json")
	key := r.Method + " " + path
	f.log = append(f.log, key)
	if r.Method == http.MethodPost {
		if ct := r.Header.Get("Content-Type"); ct != "application/x-www-form-urlencoded" {
			pveFail(w, http.StatusBadRequest, "want a form, got "+ct, nil)
			return
		}
		if err := r.ParseForm(); err != nil {
			pveFail(w, http.StatusBadRequest, err.Error(), nil)
			return
		}
		f.forms[key] = r.PostForm
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case key == "GET /cluster/nextid":
		id := f.nextFree()
		if f.takenID != 0 {
			id, f.takenID = f.takenID, 0
		}
		pveData(w, strconv.Itoa(id))
	case key == "GET /nodes/pve/qemu":
		var list []map[string]any
		for id, vm := range f.vms {
			e := map[string]any{"vmid": id, "name": vm.name, "status": vm.status, "tags": vm.tags, "cpus": 2}
			if vm.template {
				e["template"] = 1
			}
			list = append(list, e)
		}
		pveData(w, list)
	case len(parts) == 5 && parts[2] == "tasks" && parts[4] == "status" && r.Method == http.MethodGet:
		tk, ok := f.tasks[parts[3]]
		if !ok || parts[1] != "pve" {
			pveFail(w, http.StatusInternalServerError, "no such task", nil)
			return
		}
		if tk.polls > 0 {
			tk.polls--
			pveData(w, map[string]any{"status": "running", "upid": parts[3]})
			return
		}
		pveData(w, map[string]any{"status": "stopped", "exitstatus": tk.exit, "upid": parts[3]})
	case len(parts) >= 4 && parts[0] == "nodes" && parts[1] == "pve" && parts[2] == "qemu":
		f.vmRoute(w, r, parts[3], strings.Join(parts[4:], "/"))
	default:
		pveFail(w, http.StatusNotImplemented, "Method '"+key+"' not implemented", nil)
	}
}

func (f *fakePVE) vmRoute(w http.ResponseWriter, r *http.Request, idText, rest string) {
	id, _ := strconv.Atoi(idText)
	vm, ok := f.vms[id]
	if !ok {
		pveFail(w, http.StatusInternalServerError, fmt.Sprintf("Configuration file 'nodes/pve/qemu-server/%d.conf' does not exist", id), nil)
		return
	}
	switch r.Method + " " + rest {
	case "POST clone":
		newID, _ := strconv.Atoi(r.PostForm.Get("newid"))
		if _, taken := f.vms[newID]; taken {
			pveFail(w, http.StatusInternalServerError, fmt.Sprintf("unable to create VM %d: config file already exists", newID), nil)
			return
		}
		if !vm.template {
			pveFail(w, http.StatusInternalServerError, "not a template", nil)
			return
		}
		upid := f.task("qmclone", newID)
		if f.fail["qmclone"] == "" {
			f.vms[newID] = &fakeVM{name: r.PostForm.Get("name"), status: "stopped", tags: vm.tags, desc: vm.desc}
		}
		pveData(w, upid)
	case "POST config":
		if v := r.PostForm.Get("smbios1"); v != "" {
			vm.smbios1 = v
		}
		vm.tags, vm.desc = r.PostForm.Get("tags"), r.PostForm.Get("description")
		vm.cores, vm.memory = r.PostForm.Get("cores"), r.PostForm.Get("memory")
		pveData(w, f.task("qmconfig", id))
	case "POST status/start":
		vm.status = "running"
		pveData(w, f.task("qmstart", id))
	case "POST status/stop":
		vm.status = "stopped"
		pveData(w, f.task("qmstop", id))
	case "DELETE ":
		if q := r.URL.Query(); q.Get("purge") != "1" || q.Get("destroy-unreferenced-disks") != "1" {
			pveFail(w, http.StatusBadRequest, "want purge and destroy-unreferenced-disks", nil)
			return
		}
		if vm.status == "running" {
			f.fail["qmdestroy"] = "VM is running"
		} else {
			delete(f.vms, id)
		}
		upid := f.task("qmdestroy", id)
		delete(f.fail, "qmdestroy")
		pveData(w, upid)
	case "GET config":
		c := map[string]any{"name": vm.name, "tags": vm.tags, "description": vm.desc, "smbios1": vm.smbios1,
			"digest": "abc"}
		if vm.template {
			c["template"] = 1
		}
		pveData(w, c)
	case "GET status/current":
		pveData(w, map[string]any{"vmid": id, "name": vm.name, "status": vm.status, "qmpstatus": vm.status})
	case "GET agent/network-get-interfaces":
		if vm.status != "running" {
			pveFail(w, http.StatusInternalServerError, "QEMU guest agent is not running", nil)
			return
		}
		pveData(w, map[string]any{"result": []any{
			map[string]any{"name": "lo", "ip-addresses": []any{map[string]any{"ip-address-type": "ipv4", "ip-address": "127.0.0.1"}}},
			map[string]any{"name": "docker0", "ip-addresses": []any{map[string]any{"ip-address-type": "ipv4", "ip-address": "172.17.0.1"}}},
			map[string]any{"name": "ens18", "ip-addresses": []any{
				map[string]any{"ip-address-type": "ipv6", "ip-address": "fe80::1"},
				map[string]any{"ip-address-type": "ipv4", "ip-address": "192.168.1.50"}}},
		}})
	default:
		pveFail(w, http.StatusNotImplemented, "Method not implemented", nil)
	}
}

func pveTestConfig(u string) map[string]any {
	return map[string]any{"url": u, "token_id": "root@pam!webtopui", "node": "pve", "template_vmid": float64(9000),
		"storage": "local-lvm", "pool": "webtop", "cores": float64(4), "memory_mb": "8192"}
}

func newTestPVE(t *testing.T, cfg map[string]any) (*fakePVE, *proxmox) {
	t.Helper()
	f := newFakePVE(t)
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	c := pveTestConfig(ts.URL + "/")
	for k, v := range cfg {
		c[k] = v
	}
	p, err := New(KindProxmox, c, map[string]string{"token_secret": "s3cret-uuid"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pp := p.(*proxmox)
	pp.poll = time.Millisecond
	return f, pp
}

var uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestProxmoxCreate(t *testing.T) {
	f, p := newTestPVE(t, nil)
	created := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return created.Add(300 * time.Millisecond) }
	boot := BootPayload{Manager: "https://webtop.example.com", Token: "wtj_0123456789abcdef", Image: "webtopui:0.5.0"}.Encode()
	labels := map[string]string{"webtopui-autoscale": "cfg-1", "zone": "EU West"}
	in, err := p.Create(context.Background(), HostRequest{Name: "webtopui-eu-1", Boot: boot, UserData: "ignored", Labels: labels})
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != "101" || in.Name != "webtopui-eu-1" || in.Status != "running" || !in.CreatedAt.Equal(created) ||
		in.Labels["zone"] != "EU West" {
		t.Errorf("instance = %+v", in)
	}

	clone := f.forms["POST /nodes/pve/qemu/9000/clone"]
	if want := (url.Values{"newid": {"101"}, "name": {"webtopui-eu-1"}, "full": {"1"}, "storage": {"local-lvm"},
		"pool": {"webtop"}}); clone.Encode() != want.Encode() {
		t.Errorf("clone form = %v", clone)
	}
	conf := f.forms["POST /nodes/pve/qemu/101/config"]
	if conf.Get("tags") != "webtopui;cfg-1;eu-west" || conf.Get("cores") != "4" || conf.Get("memory") != "8192" {
		t.Errorf("config form = %v", conf)
	}
	if want := "webtopUI autoscaled host, created 2026-12-09T10:00:00Z\nwebtopui-autoscale=cfg-1\nzone=EU West\n"; conf.Get("description") != want {
		t.Errorf("description = %q", conf.Get("description"))
	}
	m := regexp.MustCompile(`^base64=1,serial=([A-Za-z0-9+/=]+),uuid=(.+)$`).FindStringSubmatch(conf.Get("smbios1"))
	if m == nil || !uuidRe.MatchString(m[2]) {
		t.Fatalf("smbios1 = %q", conf.Get("smbios1"))
	}
	serial, _ := base64.StdEncoding.DecodeString(m[1])
	if got, err := DecodeBootPayload(string(serial)); err != nil || string(serial) != boot || got.Token != "wtj_0123456789abcdef" {
		t.Errorf("SMBIOS serial %q does not decode to the boot payload: %v", serial, err)
	}

	// Order, and every task waited for until it stopped.
	var steps []string
	for _, l := range f.log {
		if !strings.Contains(l, "/tasks/") {
			steps = append(steps, l)
		}
	}
	want := []string{"GET /cluster/nextid", "POST /nodes/pve/qemu/9000/clone", "POST /nodes/pve/qemu/101/config",
		"POST /nodes/pve/qemu/101/status/start"}
	if strings.Join(steps, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s", strings.Join(f.log, "\n"))
	}
	for upid, tk := range f.tasks {
		if tk.polls != 0 {
			t.Errorf("task %s not waited for", upid)
		}
	}
	if len(f.tasks) != 3 || len(f.log) != 4+3*3 {
		t.Errorf("%d tasks, %d requests", len(f.tasks), len(f.log))
	}
	if f.vms[101].status != "running" {
		t.Error("VM not started")
	}
}

func TestProxmoxCreateLinkedClone(t *testing.T) {
	f, p := newTestPVE(t, map[string]any{"full_clone": false, "cores": "", "memory_mb": nil})
	if _, err := p.Create(context.Background(), HostRequest{Name: "h1"}); err != nil {
		t.Fatal(err)
	}
	clone := f.forms["POST /nodes/pve/qemu/9000/clone"]
	if clone.Get("full") != "0" || clone.Has("storage") {
		t.Errorf("linked clone form = %v", clone)
	}
	conf := f.forms["POST /nodes/pve/qemu/101/config"]
	if conf.Has("smbios1") || conf.Has("cores") || conf.Has("memory") || conf.Get("tags") != "webtopui" {
		t.Errorf("config form = %v", conf)
	}
}

func TestProxmoxCreateIDRace(t *testing.T) {
	f, p := newTestPVE(t, nil)
	f.takenID = 100 // another client used the ID nextid offered
	in, err := p.Create(context.Background(), HostRequest{Name: "h1"})
	if err != nil {
		t.Fatal(err)
	}
	if in.ID != "101" || f.vms[100].name != "someone-elses" {
		t.Errorf("instance %+v, VM 100 = %+v", in, f.vms[100])
	}
}

func TestProxmoxCreateFailures(t *testing.T) {
	t.Run("start fails: the VM is removed", func(t *testing.T) {
		f, p := newTestPVE(t, nil)
		f.fail["qmstart"] = "start failed: QEMU exited with code 1"
		_, err := p.Create(context.Background(), HostRequest{Name: "h1", Labels: map[string]string{"a": "b"}})
		if err == nil || !strings.Contains(err.Error(), "QEMU exited with code 1") || !strings.Contains(err.Error(), "qmstart 101") {
			t.Errorf("err = %v", err)
		}
		if _, ok := f.vms[101]; ok {
			t.Error("the failed VM was left behind")
		}
	})
	t.Run("clone fails", func(t *testing.T) {
		f, p := newTestPVE(t, nil)
		f.fail["qmclone"] = "clone failed: storage 'local-lvm' is full"
		_, err := p.Create(context.Background(), HostRequest{Name: "h1"})
		if err == nil || !strings.Contains(err.Error(), "is full") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("payload too large for SMBIOS", func(t *testing.T) {
		f, p := newTestPVE(t, nil)
		boot := BootPayload{Manager: "https://m", Token: strings.Repeat("x", 400)}.Encode()
		_, err := p.Create(context.Background(), HostRequest{Name: "h1", Boot: boot})
		if err == nil || !strings.Contains(err.Error(), "SMBIOS") || len(f.log) != 0 {
			t.Errorf("err = %v, requests %v", err, f.log)
		}
	})
	t.Run("invalid label", func(t *testing.T) {
		f, p := newTestPVE(t, nil)
		_, err := p.Create(context.Background(), HostRequest{Name: "h1", Labels: map[string]string{"k": "a\nb=c"}})
		if err == nil || len(f.log) != 0 {
			t.Errorf("err = %v, requests %v", err, f.log)
		}
	})
	t.Run("task timeout", func(t *testing.T) {
		f, p := newTestPVE(t, nil)
		f.slow["qmclone"] = 200 // at least 200 ms with 1 ms polls
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		_, err := p.Create(ctx, HostRequest{Name: "h1"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "qmclone 101") {
			t.Errorf("err = %v", err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.vms[101]; ok {
			t.Error("the VM of the timed-out clone was left behind")
		}
	})
}

func TestProxmoxGetListDelete(t *testing.T) {
	f, p := newTestPVE(t, nil)
	ctx := context.Background()
	var ids []string
	for i, cfgID := range []string{"cfg-1", "cfg-2", "cfg-1"} {
		in, err := p.Create(ctx, HostRequest{Name: fmt.Sprintf("h%d", i), Labels: map[string]string{"webtopui-autoscale": cfgID}})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, in.ID)
	}
	f.vms[150] = &fakeVM{name: "tagged-by-hand", status: "running", tags: "webtopui"} // not ours: no labels
	f.vms[151] = &fakeVM{name: "other", status: "running", tags: "db;cfg-1",
		desc: "webtopUI autoscaled host, created 2026-01-01T00:00:00Z\nwebtopui-autoscale=cfg-1\n"}
	f.vms[102].status = "stopped"

	in, err := p.Get(ctx, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if in.Name != "h0" || in.Status != "running" || in.IP != "192.168.1.50" || in.Labels["webtopui-autoscale"] != "cfg-1" ||
		in.CreatedAt.IsZero() {
		t.Errorf("Get = %+v", in)
	}
	if in, err := p.Get(ctx, ids[1]); err != nil || in.Status != "stopped" || in.IP != "" {
		t.Errorf("Get stopped VM = %+v, %v", in, err)
	}
	for _, id := range []string{"999", "100", "9000"} { // missing, not ours, the template
		if _, err := p.Get(ctx, id); err != ErrNotFound {
			t.Errorf("Get(%s) = %v", id, err)
		}
	}
	if _, err := p.Get(ctx, "abc"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get(abc) = %v", err)
	}

	list, err := p.List(ctx, map[string]string{"webtopui-autoscale": "cfg-1"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, in := range list {
		got = append(got, in.ID+":"+in.Name+":"+in.Status)
	}
	if strings.Join(got, ",") != "101:h0:running,103:h2:running" {
		t.Errorf("List(cfg-1) = %v", got)
	}
	all, err := p.List(ctx, nil)
	if err != nil || len(all) != 4 { // 101-103 and the hand-tagged 150
		t.Errorf("List(nil) = %v, %v", all, err)
	}

	// Delete stops, destroys with purge, and is idempotent.
	f.log = nil
	if err := p.Delete(ctx, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.vms[101]; ok {
		t.Error("VM 101 not destroyed")
	}
	if !contains(f.log, "POST /nodes/pve/qemu/101/status/stop") || !contains(f.log, "DELETE /nodes/pve/qemu/101") {
		t.Errorf("requests: %v", f.log)
	}
	if err := p.Delete(ctx, ids[0]); err != nil {
		t.Errorf("deleting a gone VM: %v", err)
	}
	if err := p.Delete(ctx, ids[1]); err != nil { // already stopped
		t.Errorf("deleting a stopped VM: %v", err)
	}
	// Never someone else's VM, nor the template.
	for _, id := range []string{"100", "9000"} {
		if err := p.Delete(ctx, id); err != nil {
			t.Errorf("Delete(%s) = %v", id, err)
		}
	}
	if _, ok := f.vms[100]; !ok {
		t.Error("a VM that is not ours was destroyed")
	}
	if _, ok := f.vms[9000]; !ok {
		t.Error("the template was destroyed")
	}
	if err := p.Delete(ctx, "42"); err == nil {
		t.Error("Delete(42) accepted")
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestProxmoxErrors(t *testing.T) {
	f := newFakePVE(t)
	ts := httptest.NewServer(f)
	defer ts.Close()
	p, err := New(KindProxmox, pveTestConfig(ts.URL+"/api2/json"), map[string]string{"token_secret": "wrong"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.List(context.Background(), nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.StatusCode != 401 || err.Error() != "proxmox: GET /nodes/pve/qemu: authentication failure (HTTP 401)" {
		t.Errorf("err = %v", err)
	}
	if f.log != nil {
		t.Error("unauthenticated request was served")
	}

	// Parameter errors come in the body.
	e := pveError("POST /x", &http.Response{StatusCode: 400, Status: "400 Parameter verification failed."},
		[]byte(`{"data":null,"errors":{"newid":"VM 101 already exists","name":"invalid format"}}`))
	if e.Error() != "proxmox: POST /x: Parameter verification failed.; name: invalid format; newid: VM 101 already exists (HTTP 400)" {
		t.Errorf("pveError = %v", e)
	}
	// A bare 404 (a proxy, a wrong URL) is not a missing VM.
	if e := pveError("GET /x", &http.Response{StatusCode: 404, Status: "404 Not Found"}, nil); errors.Is(e, ErrNotFound) {
		t.Error("a bare 404 counts as not found")
	}
}

func TestProxmoxTLS(t *testing.T) {
	f := newFakePVE(t)
	ts := httptest.NewTLSServer(f)
	defer ts.Close()
	caPEM := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ts.Certificate().Raw}))
	secrets := map[string]string{"token_secret": "s3cret-uuid"}
	for name, tc := range map[string]struct {
		extra map[string]any
		ok    bool
	}{
		"system roots": {nil, false},
		"ca_cert":      {map[string]any{"ca_cert": caPEM}, true},
		"insecure":     {map[string]any{"insecure_skip_verify": true}, true},
	} {
		c := pveTestConfig(ts.URL)
		for k, v := range tc.extra {
			c[k] = v
		}
		p, err := New(KindProxmox, c, secrets, nil)
		if err != nil {
			t.Fatal(err)
		}
		_, err = p.List(context.Background(), nil)
		var uerr x509.UnknownAuthorityError
		if tc.ok && err != nil || !tc.ok && !errors.As(err, &uerr) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A caller's client keeps its settings and gains the CA.
	hc := &http.Client{Timeout: 5 * time.Second}
	c := pveTestConfig(ts.URL)
	c["ca_cert"] = caPEM
	p, err := New(KindProxmox, c, secrets, hc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.List(context.Background(), nil); err != nil {
		t.Error(err)
	}
	if hc.Transport != nil {
		t.Error("the caller's client was modified")
	}
}

func TestPVETagsAndDescription(t *testing.T) {
	if got := pveTags(map[string]string{"a": "Cfg 1", "b": "-x+y.z", "c": "cfg-1", "d": "", "e": "webtopui"}); got != "webtopui;cfg-1;x+y.z" {
		t.Errorf("pveTags = %q", got)
	}
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	labels := map[string]string{"webtopui-autoscale": "0d7f", "x.y/z": "a=b c"}
	desc, err := pveDescription(labels, created)
	if err != nil {
		t.Fatal(err)
	}
	gotLabels, gotCreated := parseDescription(strings.ReplaceAll(desc, "\n", "\r\n") + "note added by hand\n")
	if !gotCreated.Equal(created) || len(gotLabels) != 2 || gotLabels["x.y/z"] != "a=b c" || gotLabels["webtopui-autoscale"] != "0d7f" {
		t.Errorf("parseDescription = %v, %v", gotLabels, gotCreated)
	}
}
