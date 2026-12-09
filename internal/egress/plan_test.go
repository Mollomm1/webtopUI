package egress

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

func files(p *Plan) map[string]runtime.File {
	m := map[string]runtime.File{}
	for _, f := range p.Files {
		m[f.Path] = f
	}
	return m
}

func TestBuildPlanNoFilter(t *testing.T) {
	p := BuildPlan("172.20.0.2:3128", nil, nil, nil)
	for _, k := range []string{"http_proxy", "https_proxy", "HTTP_PROXY", "HTTPS_PROXY"} {
		if p.Env[k] != "http://172.20.0.2:3128" {
			t.Errorf("%s = %q", k, p.Env[k])
		}
	}
	if p.Env["no_proxy"] != "localhost,127.0.0.1,::1" || p.Env["NO_PROXY"] != p.Env["no_proxy"] {
		t.Errorf("no_proxy = %q", p.Env["no_proxy"])
	}
	fs := files(p)
	for _, d := range ChromiumPolicyDirs {
		f, ok := fs[d+"/webtopui-egress.json"]
		if !ok || f.Mode != 0o644 || f.UID != 0 {
			t.Fatalf("missing %s", d)
		}
		var m map[string]any
		if err := json.Unmarshal(f.Content, &m); err != nil {
			t.Fatal(err)
		}
		ps := m["ProxySettings"].(map[string]any)
		if ps["ProxyMode"] != "fixed_servers" || ps["ProxyServer"] != "http://172.20.0.2:3128" ||
			m["QuicAllowed"] != false || m["DnsOverHttpsMode"] != "off" {
			t.Errorf("chromium policy: %v", m)
		}
		if _, ok := m["URLBlocklist"]; ok {
			t.Error("no URL lists without a filter")
		}
	}
	var ff struct{ Policies map[string]any }
	if err := json.Unmarshal(fs[FirefoxPolicyPath].Content, &ff); err != nil {
		t.Fatal(err)
	}
	px := ff.Policies["Proxy"].(map[string]any)
	if px["Mode"] != "manual" || px["Locked"] != true || px["HTTPProxy"] != "172.20.0.2:3128" ||
		ff.Policies["DNSOverHTTPS"].(map[string]any)["Enabled"] != false {
		t.Errorf("firefox policy: %v", ff.Policies)
	}
	if !bytes.Equal(fs[FirefoxPolicyCopy].Content, fs[FirefoxPolicyPath].Content) || fs[FirefoxInitScript].Mode != 0o755 {
		t.Error("firefox merge files")
	}
	if _, ok := fs[CAPath]; ok {
		t.Error("CA without inspection")
	}
}

func TestBuildPlanFilter(t *testing.T) {
	ca, err := loadAuthority("")
	if err != nil {
		t.Fatal(err)
	}
	pol := Compile(&store.WebFilter{DefaultAction: "deny", AllowDomains: []string{"example.com", "docs.example.org/guide", "10.1.2.3"},
		SafeSearch: true, InspectTLS: true})
	p := BuildPlan("[fd00::1]:3128", pol, ca.DER(), ca.certPEM)
	fs := files(p)
	var m map[string]any
	_ = json.Unmarshal(fs["/etc/chromium/policies/managed/webtopui-egress.json"].Content, &m)
	if !reflect.DeepEqual(m["URLBlocklist"], []any{"*"}) ||
		!reflect.DeepEqual(m["URLAllowlist"], []any{"about:blank", "chrome://*", "example.com", "docs.example.org/guide", "10.1.2.3"}) ||
		m["ForceGoogleSafeSearch"] != true || m["ForceYouTubeRestrict"] != float64(2) {
		t.Errorf("chromium: %v", m)
	}
	if got := m["CACertificates"].([]any)[0]; got != base64.StdEncoding.EncodeToString(ca.DER()) {
		t.Error("CACertificates")
	}
	var ff struct{ Policies map[string]any }
	_ = json.Unmarshal(fs[FirefoxPolicyPath].Content, &ff)
	wf := ff.Policies["WebsiteFilter"].(map[string]any)
	if !reflect.DeepEqual(wf["Block"], []any{"<all_urls>"}) || !reflect.DeepEqual(wf["Exceptions"], []any{
		"*://example.com/*", "*://*.example.com/*", "*://docs.example.org/guide*", "*://*.docs.example.org/guide*", "*://10.1.2.3/*"}) {
		t.Errorf("firefox filter: %v", wf)
	}
	if c := ff.Policies["Certificates"].(map[string]any); !reflect.DeepEqual(c["Install"], []any{CAPath}) || c["ImportEnterpriseRoots"] != true {
		t.Errorf("firefox certificates: %v", c)
	}
	if ff.Policies["Proxy"].(map[string]any)["HTTPProxy"] != "[fd00::1]:3128" {
		t.Error("IPv6 proxy host")
	}
	if f := fs[CAPath]; !bytes.Equal(f.Content, ca.certPEM) || f.Mode != 0o644 {
		t.Error("CA file")
	}
	if f := fs[CAInitScript]; f.Mode != 0o755 || f.UID != 0 || !strings.Contains(string(f.Content), "update-ca-certificates") {
		t.Error("CA script")
	}
	if p.Env["NODE_EXTRA_CA_CERTS"] != CAPath {
		t.Error("NODE_EXTRA_CA_CERTS")
	}

	allow := Compile(&store.WebFilter{DefaultAction: "allow", DenyDomains: []string{"bad.example", "x.example/p"},
		AllowDomains: []string{"ok.bad.example"}})
	fs = files(BuildPlan("h:1", allow, nil, nil))
	m = nil
	_ = json.Unmarshal(fs["/etc/opt/chrome/policies/managed/webtopui-egress.json"].Content, &m)
	if !reflect.DeepEqual(m["URLBlocklist"], []any{"bad.example", "x.example/p"}) || !reflect.DeepEqual(m["URLAllowlist"], []any{"ok.bad.example"}) {
		t.Errorf("default allow lists: %v", m)
	}
	if _, ok := m["ForceGoogleSafeSearch"]; ok {
		t.Error("safe search off")
	}
}

func TestMatchPatterns(t *testing.T) {
	got := matchPatterns([]string{"a.com", "b.com/x", "1.2.3.4", "2001:db8::1/p"})
	want := []string{"*://a.com/*", "*://*.a.com/*", "*://b.com/x*", "*://*.b.com/x*", "*://1.2.3.4/*", "*://[2001:db8::1]/p*"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("matchPatterns = %v", got)
	}
	long := make([]string, 1500)
	if len(capList(long)) != maxBrowserRules {
		t.Error("capList")
	}
}

func TestPlan(t *testing.T) {
	db := &fakeDB{filters: map[string]*store.WebFilter{"f1": {ID: "f1", DefaultAction: "allow", InspectTLS: true}}}
	gw := &fakeGW{}
	s := New(Config{Listen: "127.0.0.1:0", DataDir: t.TempDir()}, nil, nil, nil, nil)
	s.db, s.gws = db, gw
	ctx := context.Background()
	if _, err := s.Plan(ctx, LaunchSpec{ProxyHost: "x"}); !errors.Is(err, ErrDisabled) {
		t.Fatalf("Plan before Start: %v", err)
	}
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(ctx)
	_, port, _ := strings.Cut(s.ProxyAddr(), ":")

	p, err := s.Plan(ctx, LaunchSpec{SessionID: "s", FilterID: "f1", ProxyHost: "172.20.0.2"})
	if err != nil || p.Env["http_proxy"] != "http://172.20.0.2:"+port || p.DNS != nil {
		t.Fatalf("Plan: %+v %v", p, err)
	}
	if _, ok := files(p)[CAPath]; !ok {
		t.Error("inspection CA missing")
	}
	if _, err := s.Plan(ctx, LaunchSpec{SessionID: "s", FilterID: "nope", ProxyHost: "172.20.0.2"}); err == nil ||
		!strings.Contains(err.Error(), "no longer exists") {
		t.Errorf("missing filter: %v", err)
	}
	gw.ensureErr = errors.New("VPN down")
	if _, err := s.Plan(ctx, LaunchSpec{SessionID: "s", GatewayID: "gw1", ProxyHost: "172.20.0.2"}); err == nil ||
		!strings.Contains(err.Error(), "VPN down") {
		t.Errorf("gateway failure must fail the launch: %v", err)
	}
	if _, err := s.Plan(ctx, LaunchSpec{SessionID: "s", FilterID: "f1"}); err == nil {
		t.Error("no proxy host")
	}

	// The CA persists across restarts.
	pem1, _ := s.CACertificate()
	s2 := New(Config{DataDir: s.cfg.DataDir}, nil, nil, nil, nil)
	pem2, err := s2.CACertificate()
	if err != nil || !bytes.Equal(pem1, pem2) {
		t.Fatal("CA not persisted")
	}
}

// ---- category archives ----

func tarGz(t *testing.T, entries []tar.Header, bodies map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		h := h
		body := bodies[h.Name]
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(body))
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte(body))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func ut1Archive(t *testing.T) []byte {
	return tarGz(t, []tar.Header{
		{Name: "blacklists/", Typeflag: tar.TypeDir},
		{Name: "blacklists/adult/", Typeflag: tar.TypeDir},
		{Name: "blacklists/adult/domains", Typeflag: tar.TypeReg},
		{Name: "blacklists/adult/urls", Typeflag: tar.TypeReg},
		{Name: "blacklists/adult/usage", Typeflag: tar.TypeReg},
		{Name: "blacklists/porn", Typeflag: tar.TypeSymlink, Linkname: "adult"},
		{Name: "blacklists/games/domains", Typeflag: tar.TypeReg},
		{Name: "blacklists/games/x/domains", Typeflag: tar.TypeReg},
		{Name: "blacklists/Bad Name/domains", Typeflag: tar.TypeReg},
		{Name: "blacklists/link/domains", Typeflag: tar.TypeSymlink, Linkname: "../adult/domains"},
		{Name: "README", Typeflag: tar.TypeReg},
	}, map[string]string{
		"blacklists/adult/domains":    "a.com\r\nB.com\n# comment\n\nbücher.de\n1.2.3.4\nbad..x\n*.c.com\n",
		"blacklists/adult/urls":       "a.com/x\n",
		"blacklists/adult/usage":      "black\n",
		"blacklists/games/domains":    "g.com\n",
		"blacklists/games/x/domains":  "deep.com\n",
		"blacklists/Bad Name/domains": "z.com\n",
		"README":                      "hi",
	})
}

func readAll(t *testing.T, ar *archiveReader) []store.CategoryRow {
	t.Helper()
	var out []store.CategoryRow
	for {
		r, ok, err := ar.Next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return out
		}
		out = append(out, r)
	}
}

func TestArchiveReader(t *testing.T) {
	ar, err := newArchiveReader(bytes.NewReader(ut1Archive(t)), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := readAll(t, ar)
	want := []store.CategoryRow{{Domain: "a.com", Category: "adult"}, {Domain: "b.com", Category: "adult"}, {Domain: "xn--bcher-kva.de", Category: "adult"},
		{Domain: "1.2.3.4", Category: "adult"}, {Domain: "c.com", Category: "adult"}, {Domain: "g.com", Category: "games"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows = %v", got)
	}
	ar, _ = newArchiveReader(bytes.NewReader(ut1Archive(t)), []string{"games"})
	if got := readAll(t, ar); !reflect.DeepEqual(got, []store.CategoryRow{{Domain: "g.com", Category: "games"}}) {
		t.Errorf("only: %v", got)
	}
	if _, err := newArchiveReader(strings.NewReader("not gzip"), nil); err == nil {
		t.Error("not gzip accepted")
	}
	empty := tarGz(t, []tar.Header{{Name: "x/readme", Typeflag: tar.TypeReg}}, nil)
	ar, _ = newArchiveReader(bytes.NewReader(empty), nil)
	if _, _, err := ar.Next(); err == nil {
		t.Error("an archive without categories must fail")
	}
}

func TestImport(t *testing.T) {
	archive := ut1Archive(t)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.tar.gz" {
			<-release
		}
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(archive)
	}))
	defer srv.Close()
	db := &fakeDB{filters: map[string]*store.WebFilter{}}
	s := New(Config{DataDir: t.TempDir()}, nil, nil, nil, nil)
	s.db, s.gws = db, &fakeGW{}
	defer s.Shutdown(context.Background())

	if st := s.ImportStatus(); st.State != ImportIdle {
		t.Fatalf("initial state %q", st.State)
	}
	if _, err := s.StartImport("ftp://x/y", nil); err == nil {
		t.Error("ftp URL accepted")
	}
	st, err := s.StartImport(srv.URL+"/slow.tar.gz", []string{"adult"})
	if err != nil || st.State != ImportRunning || st.StartedAt == nil {
		t.Fatalf("start: %+v %v", st, err)
	}
	if _, err := s.StartImport(srv.URL+"/x.tar.gz", nil); !errors.Is(err, ErrImportRunning) {
		t.Fatalf("second import: %v", err)
	}
	close(release)
	st = waitImport(t, s)
	if st.State != ImportDone || st.Categories != 1 || st.Domains != 5 || st.FinishedAt == nil {
		t.Fatalf("done: %+v", st)
	}
	if !reflect.DeepEqual(db.only, []string{"adult"}) || len(db.rows) != 5 {
		t.Errorf("rows %v only %v", db.rows, db.only)
	}
	if _, err := s.StartImport(srv.URL+"/missing", nil); err != nil {
		t.Fatal(err)
	}
	if st := waitImport(t, s); st.State != ImportFailed || !strings.Contains(st.Error, "404") {
		t.Fatalf("failed import: %+v", st)
	}
}

func waitImport(t *testing.T, s *Service) ImportStatus {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st := s.ImportStatus(); st.State != ImportRunning {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("import still running")
	return ImportStatus{}
}
