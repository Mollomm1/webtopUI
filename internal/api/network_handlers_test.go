package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"webtopui/internal/config"
	"webtopui/internal/db"
	"webtopui/internal/egress"
	"webtopui/internal/rbac"
	"webtopui/internal/store"
)

// networkAPI needs WEBTOPUI_TEST_DATABASE_URL (a throwaway database).
func networkAPI(t *testing.T) (*API, *store.Store) {
	t.Helper()
	url := os.Getenv("WEBTOPUI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WEBTOPUI_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, url, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// Test packages run in parallel and share the database: take turns.
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(ctx, `select pg_advisory_lock(1800)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = conn.Exec(context.Background(), `select pg_advisory_unlock(1800)`)
		conn.Release()
	})
	for _, q := range []string{`delete from sessions`, `delete from web_filter_policies`, `delete from web_categories`,
		`delete from system_settings where key='web_filter'`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	st := store.New(pool)
	return New(Deps{Config: config.Default(), Store: st}), st
}

func call(t *testing.T, fn handler, method, target string, body any, path ...string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if s, ok := body.(string); ok {
		rd = bytes.NewReader([]byte(s))
	} else {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, target, rd)
	for i := 0; i+1 < len(path); i += 2 {
		r.SetPathValue(path[i], path[i+1])
	}
	w := httptest.NewRecorder()
	fn(w, r, &reqCtx{perms: rbac.NewSet(rbac.NetworkManage), ip: "192.0.2.1"})
	return w
}

func decodeBody[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

func TestWebFilterEndpoints(t *testing.T) {
	a, st := networkAPI(t)
	ctx := context.Background()

	w := call(t, a.createWebFilter, "POST", "/", map[string]any{
		"allow_domains": []string{"bad host"}, "allowed_networks": []string{"x"}, "categories": []string{"nope"},
		"block_message": strings.Repeat("x", 501), "default_action": "maybe", "tls_bypass_domains": []string{"a.com/path"},
	})
	if w.Code != 400 {
		t.Fatalf("invalid: %d %s", w.Code, w.Body)
	}
	e := decodeBody[apiError](t, w)
	for _, k := range []string{"name", "allow_domains", "allowed_networks", "categories", "block_message", "default_action",
		"tls_bypass_domains"} {
		if e.Fields[k] == "" {
			t.Errorf("no field error for %s: %v", k, e.Fields)
		}
	}
	if w := call(t, a.createWebFilter, "POST", "/", `{"name":"x","bogus":1}`); w.Code != 400 {
		t.Errorf("unknown field: %d", w.Code)
	}

	if _, err := st.PutCustomWebCategory(ctx, &store.WebCategory{Name: "gaming"}, []string{"games.example"}); err != nil {
		t.Fatal(err)
	}
	w = call(t, a.createWebFilter, "POST", "/", map[string]any{
		"name": " Kids ", "default_action": "deny", "allow_domains": []string{"*.Example.COM", "https://docs.example.org:443/guide?x"},
		"deny_domains": []string{"bücher.de"}, "categories": []string{"Gaming"}, "allowed_networks": []string{"10.1.2.3/16"},
		"safe_search": true, "block_message": "Ask IT",
	})
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	f := decodeBody[store.WebFilter](t, w)
	if f.Name != "Kids" || !reflect.DeepEqual(f.AllowDomains, []string{"example.com", "docs.example.org/guide"}) ||
		!reflect.DeepEqual(f.DenyDomains, []string{"xn--bcher-kva.de"}) || !reflect.DeepEqual(f.Categories, []string{"gaming"}) ||
		!reflect.DeepEqual(f.AllowedNetworks, []string{"10.1.0.0/16"}) || !reflect.DeepEqual(f.TLSBypassDomains, []string{}) {
		t.Errorf("created %+v", f)
	}
	if w := call(t, a.createWebFilter, "POST", "/", map[string]any{"name": "KIDS"}); w.Code != 409 {
		t.Errorf("duplicate: %d %s", w.Code, w.Body)
	}

	if w := call(t, a.getWebFilter, "GET", "/", nil, "id", f.ID); w.Code != 200 {
		t.Errorf("get: %d", w.Code)
	}
	if w := call(t, a.getWebFilter, "GET", "/", nil, "id", "00000000-0000-0000-0000-000000000000"); w.Code != 404 {
		t.Errorf("get missing: %d", w.Code)
	}
	if w := call(t, a.listWebFilters, "GET", "/", nil); w.Code != 200 || len(decodeBody[[]store.WebFilter](t, w)) != 1 {
		t.Errorf("list: %d %s", w.Code, w.Body)
	}

	w = call(t, a.updateWebFilter, "PATCH", "/", map[string]any{"inspect_tls": true}, "id", f.ID)
	g := decodeBody[store.WebFilter](t, w)
	if w.Code != 200 || !g.InspectTLS || !g.SafeSearch || g.Name != "Kids" || len(g.AllowDomains) != 2 {
		t.Errorf("patch: %d %+v", w.Code, g)
	}
	// A category that disappeared (an import) may stay on the policy.
	if err := st.DeleteWebCategory(ctx, "gaming"); err != nil {
		t.Fatal(err)
	}
	if w := call(t, a.updateWebFilter, "PATCH", "/", map[string]any{"categories": []string{"gaming"}}, "id", f.ID); w.Code != 200 {
		t.Errorf("kept dangling category: %d %s", w.Code, w.Body)
	}

	w = call(t, a.testWebFilter, "POST", "/", map[string]any{"url": "https://www.google.com/search?q=x"}, "id", f.ID)
	d := decodeBody[egress.Decision](t, w)
	if w.Code != 200 || d.Action != "deny" || d.Reason != "default" || d.SafeSearchHost == nil || *d.SafeSearchHost != "forcesafesearch.google.com" {
		t.Errorf("test: %d %s", w.Code, w.Body)
	}
	w = call(t, a.testWebFilter, "POST", "/", map[string]any{"url": "docs.example.org/guide/intro"}, "id", f.ID)
	if d := decodeBody[egress.Decision](t, w); d.Action != "allow" || d.Rule != "docs.example.org/guide" {
		t.Errorf("test path: %s", w.Body)
	}
	if w := call(t, a.testWebFilter, "POST", "/", map[string]any{"url": "exa mple"}, "id", f.ID); w.Code != 400 {
		t.Errorf("test bad url: %d", w.Code)
	}

	// In use by system settings: 409.
	if _, err := st.Pool().Exec(ctx, `insert into system_settings (key, value) values ('web_filter', to_jsonb($1::text))`, f.ID); err != nil {
		t.Fatal(err)
	}
	if w := call(t, a.deleteWebFilter, "DELETE", "/", nil, "id", f.ID); w.Code != 409 || decodeBody[apiError](t, w).Code != "in_use" {
		t.Errorf("delete in use: %d %s", w.Code, w.Body)
	}
	if _, err := st.Pool().Exec(ctx, `delete from system_settings where key='web_filter'`); err != nil {
		t.Fatal(err)
	}
	if w := call(t, a.deleteWebFilter, "DELETE", "/", nil, "id", f.ID); w.Code != 204 {
		t.Errorf("delete: %d %s", w.Code, w.Body)
	}
	if w := call(t, a.deleteWebFilter, "DELETE", "/", nil, "id", f.ID); w.Code != 404 {
		t.Errorf("delete again: %d", w.Code)
	}
	var n int
	_ = st.Pool().QueryRow(ctx, `select count(*) from audit_log where action like 'web_filter.%' and target=$1`, f.ID).Scan(&n)
	if n != 4 {
		t.Errorf("%d audit entries, want 4 (create, 2 updates, delete)", n)
	}
}

func TestWebCategoryEndpoints(t *testing.T) {
	a, st := networkAPI(t)
	w := call(t, a.putWebCategory, "PUT", "/", map[string]any{"label": "Work", "domains": []string{"A.example", "*.b.example", "a.example"}},
		"name", "work")
	c := decodeBody[store.WebCategory](t, w)
	if w.Code != 200 || c.DomainCount != 2 || c.Source != "custom" || c.Label != "Work" {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if w := call(t, a.putWebCategory, "PUT", "/", map[string]any{"domains": []string{"bad host"}}, "name", "work"); w.Code != 400 {
		t.Errorf("bad domain: %d", w.Code)
	}
	if w := call(t, a.putWebCategory, "PUT", "/", map[string]any{"label": "x"}, "name", "work"); w.Code != 400 {
		t.Errorf("domains required: %d", w.Code)
	}
	if w := call(t, a.putWebCategory, "PUT", "/", map[string]any{"domains": []string{}}, "name", "Bad Name"); w.Code != 400 {
		t.Errorf("bad name: %d", w.Code)
	}
	w = call(t, a.getWebCategory, "GET", "/?q=b.&limit=5", nil, "name", "work")
	type detail struct {
		Category store.WebCategory `json:"category"`
		Domains  []string          `json:"domains"`
	}
	if dt := decodeBody[detail](t, w); w.Code != 200 || !reflect.DeepEqual(dt.Domains, []string{"b.example"}) {
		t.Errorf("get: %d %s", w.Code, w.Body)
	}
	if w := call(t, a.getWebCategory, "GET", "/", nil, "name", "nope"); w.Code != 404 {
		t.Errorf("get missing: %d", w.Code)
	}

	// Imported categories cannot be edited.
	rows := []store.CategoryRow{{Domain: "x.example", Category: "adult"}}
	i := 0
	if _, err := st.ReplaceListCategories(context.Background(), nil, nil, func() (store.CategoryRow, bool, error) {
		if i < len(rows) {
			i++
			return rows[i-1], true, nil
		}
		return store.CategoryRow{}, false, nil
	}); err != nil {
		t.Fatal(err)
	}
	if w := call(t, a.putWebCategory, "PUT", "/", map[string]any{"domains": []string{"y.example"}}, "name", "adult"); w.Code != 409 {
		t.Errorf("edit list category: %d %s", w.Code, w.Body)
	}

	w = call(t, a.listWebCategories, "GET", "/", nil)
	type list struct {
		Categories []store.WebCategory `json:"categories"`
		Import     egress.ImportStatus `json:"import"`
	}
	if l := decodeBody[list](t, w); w.Code != 200 || len(l.Categories) != 2 || l.Import.State != "idle" {
		t.Errorf("list: %d %s", w.Code, w.Body)
	}
	if w := call(t, a.importWebCategories, "POST", "/", map[string]any{"only": []string{"Bad Name"}}); w.Code != 400 {
		t.Errorf("bad only: %d", w.Code)
	}
	if w := call(t, a.importWebCategories, "POST", "/", map[string]any{}); w.Code != 503 {
		t.Errorf("import without the service: %d", w.Code)
	}
	if w := call(t, a.getEgressCA, "GET", "/", nil); w.Code != 503 {
		t.Errorf("CA without the service: %d", w.Code)
	}
	if w := call(t, a.deleteWebCategory, "DELETE", "/", nil, "name", "work"); w.Code != 204 {
		t.Errorf("delete: %d", w.Code)
	}
	if w := call(t, a.deleteWebCategory, "DELETE", "/", nil, "name", "work"); w.Code != 404 {
		t.Errorf("delete again: %d", w.Code)
	}

	// With the service: import conflicts and the CA.
	a.egress = egress.New(egress.Config{DataDir: t.TempDir()}, st, nil, nil, nil)
	defer a.egress.Shutdown(context.Background())
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		http.NotFound(w, r)
	}))
	defer srv.Close()
	defer close(release)
	if w := call(t, a.importWebCategories, "POST", "/", map[string]any{"url": srv.URL + "/a.tar.gz", "only": []string{"adult"}}); w.Code != 202 ||
		decodeBody[egress.ImportStatus](t, w).State != "running" {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	if w := call(t, a.importWebCategories, "POST", "/", map[string]any{}); w.Code != 409 || decodeBody[apiError](t, w).Code != "import_running" {
		t.Errorf("second import: %d %s", w.Code, w.Body)
	}
	if w := call(t, a.importWebCategories, "POST", "/", map[string]any{"url": "file:///etc/passwd"}); w.Code != 409 && w.Code != 400 {
		t.Errorf("file URL: %d", w.Code)
	}
	w = call(t, a.getEgressCA, "GET", "/", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-pem-file" || !strings.HasPrefix(w.Body.String(), "-----BEGIN CERTIFICATE-----") {
		t.Errorf("CA: %d %q", w.Code, w.Body)
	}
}
