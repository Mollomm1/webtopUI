package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/config"
	"webtopui/internal/db"
	"webtopui/internal/egress/gateways"
	"webtopui/internal/rbac"
	"webtopui/internal/store"
)

// gatewayAPI needs WEBTOPUI_TEST_DATABASE_URL (a throwaway database).
func gatewayAPI(t *testing.T) (*API, *store.Store, *auth.Keys) {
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
	for _, q := range []string{`delete from sessions where workspace_name like 'egw-api%'`, `delete from egress_gateways`,
		`delete from system_settings where key='egress_gateway'`, `delete from groups where name like 'egw-api%'`} {
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	b := make([]byte, 32)
	rand.Read(b)
	keys, err := auth.NewKeys(b)
	if err != nil {
		t.Fatal(err)
	}
	st := store.New(pool)
	return New(Deps{Config: config.Default(), Store: st, Keys: keys}), st, keys
}

func gwCall(t *testing.T, fn handler, method string, body any, id string) *httptest.ResponseRecorder {
	t.Helper()
	var rd *bytes.Reader
	if s, ok := body.(string); ok {
		rd = bytes.NewReader([]byte(s))
	} else {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, "/", rd)
	if id != "" {
		r.SetPathValue("id", id)
	}
	w := httptest.NewRecorder()
	fn(w, r, &reqCtx{perms: rbac.NewSet(rbac.NetworkManage), ip: "192.0.2.1"})
	return w
}

func gwDecode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return v
}

func TestEgressGatewayEndpoints(t *testing.T) {
	a, st, keys := gatewayAPI(t)
	ctx := context.Background()
	a.Register(http.NewServeMux()) // route patterns do not conflict

	var group string
	if err := st.Pool().QueryRow(ctx, `insert into groups (name) values ('egw-api-staff') returning id`).Scan(&group); err != nil {
		t.Fatal(err)
	}

	// ---- validation
	w := gwCall(t, a.createEgressGateway, "POST", map[string]any{"name": "x"}, "")
	if w.Code != 400 || gwDecode[apiError](t, w).Fields["kind"] == "" {
		t.Fatalf("no kind: %d %s", w.Code, w.Body)
	}
	w = gwCall(t, a.createEgressGateway, "POST", map[string]any{
		"name": "", "kind": "gluetun", "env": map[string]string{"HTTPPROXY": "off"},
		"secret_env": map[string]string{"bad key": "x"}, "image": "bad image", "proxy_url": "http://p:1",
		"group_ids": []string{"00000000-0000-4000-8000-000000000000"},
	}, "")
	e := gwDecode[apiError](t, w)
	for _, k := range []string{"name", "env", "secret_env", "image", "proxy_url", "group_ids"} {
		if e.Fields[k] == "" {
			t.Errorf("no field error for %s: %v", k, e.Fields)
		}
	}
	for env, want := range map[string]string{
		`{"WIREGUARD_PRIVATE_KEY":"k","VPN_SERVICE_PROVIDER":"custom"}`:              "secret_env",
		`{"VPN_TYPE":"wireguard"}`:                                                   "VPN_SERVICE_PROVIDER",
		`{"FIREWALL_OUTBOUND_SUBNETS":"10.0.0.0/8","VPN_SERVICE_PROVIDER":"custom"}`: "set by webtopUI",
	} {
		w := gwCall(t, a.createEgressGateway, "POST", `{"name":"x","kind":"gluetun","env":`+env+`}`, "")
		if w.Code != 400 || !strings.Contains(gwDecode[apiError](t, w).Fields["env"], want) {
			t.Errorf("env %s: %d %s", env, w.Code, w.Body)
		}
	}
	if w := gwCall(t, a.createEgressGateway, "POST", `{"name":"x","kind":"gluetun","bogus":1}`, ""); w.Code != 400 {
		t.Errorf("unknown field: %d", w.Code)
	}

	// ---- gluetun gateway
	w = gwCall(t, a.createEgressGateway, "POST", map[string]any{
		"name": " Sweden VPN ", "kind": "gluetun", "user_selectable": true, "group_ids": []string{group, group},
		"env":        map[string]string{"VPN_SERVICE_PROVIDER": "custom", "VPN_TYPE": "wireguard"},
		"secret_env": map[string]string{"WIREGUARD_PRIVATE_KEY": "PRIVATE-1", "WIREGUARD_PRESHARED_KEY": "PSK-1"},
	}, "")
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "PRIVATE-1") || strings.Contains(w.Body.String(), "PSK-1") {
		t.Fatalf("secret values in the response: %s", w.Body)
	}
	vpn := gwDecode[egressGatewayJSON](t, w)
	if vpn.Name != "Sweden VPN" || !vpn.Enabled || !vpn.UserSelectable || !reflect.DeepEqual(vpn.GroupIDs, []string{group}) ||
		!reflect.DeepEqual(vpn.SecretEnvKeys, []string{"WIREGUARD_PRESHARED_KEY", "WIREGUARD_PRIVATE_KEY"}) ||
		vpn.Env["VPN_TYPE"] != "wireguard" || vpn.Status != "unknown" || vpn.ProxyURL != "" || vpn.CheckedAt != nil {
		t.Fatalf("created %+v", vpn)
	}
	var raw map[string]any
	json.Unmarshal(w.Body.Bytes(), &raw)
	for _, k := range []string{"id", "name", "description", "kind", "enabled", "user_selectable", "group_ids", "env",
		"secret_env_keys", "image", "proxy_url", "proxy_username", "proxy_password_set", "status", "status_message",
		"public_ip", "checked_at", "sessions_running", "created_at", "updated_at"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("response lacks %s", k)
		}
	}
	secret := func(id string) map[string]string {
		g, err := st.GetEgressGateway(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		m, err := gateways.OpenSecretEnv(keys, id, g.SecretEnc)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if s := secret(vpn.ID); s["WIREGUARD_PRIVATE_KEY"] != "PRIVATE-1" {
		t.Fatalf("stored secrets %v", s)
	}
	if w := gwCall(t, a.createEgressGateway, "POST", map[string]any{"name": "sweden vpn", "kind": "proxy",
		"proxy_url": "http://p:1"}, ""); w.Code != 409 {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}

	// PATCH: empty value keeps, missing keys go, env change kept.
	w = gwCall(t, a.updateEgressGateway, "PATCH", map[string]any{
		"secret_env": map[string]string{"WIREGUARD_PRIVATE_KEY": ""},
		"env":        map[string]string{"VPN_SERVICE_PROVIDER": "custom", "VPN_TYPE": "wireguard", "SERVER_COUNTRIES": "Sweden"},
	}, vpn.ID)
	if w.Code != 200 {
		t.Fatalf("update: %d %s", w.Code, w.Body)
	}
	if s := secret(vpn.ID); !reflect.DeepEqual(s, map[string]string{"WIREGUARD_PRIVATE_KEY": "PRIVATE-1"}) {
		t.Fatalf("secrets after merge %v", s)
	}
	up := gwDecode[egressGatewayJSON](t, w)
	if up.Env["SERVER_COUNTRIES"] != "Sweden" || !reflect.DeepEqual(up.SecretEnvKeys, []string{"WIREGUARD_PRIVATE_KEY"}) {
		t.Fatalf("updated %+v", up)
	}
	// Leaving secret_env out keeps everything.
	if w := gwCall(t, a.updateEgressGateway, "PATCH", `{"description":"d"}`, vpn.ID); w.Code != 200 ||
		secret(vpn.ID)["WIREGUARD_PRIVATE_KEY"] != "PRIVATE-1" {
		t.Fatalf("update without secrets: %d %s", w.Code, w.Body)
	}
	for body, field := range map[string]string{
		`{"kind":"proxy"}`:                                        "kind",
		`{"secret_env":{"NEW_SECRET":""}}`:                        "secret_env",
		`{"secret_env":{"VPN_TYPE":"x"}}`:                         "secret_env", // also in env
		`{"proxy_password":"x"}`:                                  "proxy_password",
		`{"env":{"VPN_SERVICE_PROVIDER":"custom","A":"x\u0000"}}`: "env",
	} {
		w := gwCall(t, a.updateEgressGateway, "PATCH", body, vpn.ID)
		if w.Code != 400 || gwDecode[apiError](t, w).Fields[field] == "" {
			t.Errorf("PATCH %s: %d %s", body, w.Code, w.Body)
		}
	}
	if w := gwCall(t, a.updateEgressGateway, "PATCH", `{}`, "00000000-0000-4000-8000-000000000000"); w.Code != 404 {
		t.Errorf("update missing: %d", w.Code)
	}

	// ---- proxy gateway
	w = gwCall(t, a.createEgressGateway, "POST", map[string]any{"name": "Corp", "kind": "proxy",
		"proxy_url": "http://u:p@proxy:3128"}, "")
	if w.Code != 400 || !strings.Contains(gwDecode[apiError](t, w).Fields["proxy_url"], "credentials") {
		t.Fatalf("URL with credentials: %d %s", w.Code, w.Body)
	}
	w = gwCall(t, a.createEgressGateway, "POST", map[string]any{"name": "Corp", "kind": "proxy",
		"proxy_url": "SOCKS5h://Proxy.Example", "proxy_username": "svc", "proxy_password": "pw", "env": map[string]string{}}, "")
	if w.Code != 201 {
		t.Fatalf("create proxy: %d %s", w.Code, w.Body)
	}
	px := gwDecode[egressGatewayJSON](t, w)
	if px.ProxyURL != "socks5://proxy.example:1080" || px.ProxyUsername != "svc" || !px.ProxyPasswordSet ||
		len(px.Env) != 0 || len(px.SecretEnvKeys) != 0 {
		t.Fatalf("proxy %+v", px)
	}
	pw := func() string {
		g, _ := st.GetEgressGateway(ctx, px.ID)
		p, err := gateways.OpenPassword(keys, px.ID, g.SecretEnc)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if w := gwCall(t, a.updateEgressGateway, "PATCH", `{"proxy_url":"https://proxy.example:8443"}`, px.ID); w.Code != 200 || pw() != "pw" {
		t.Fatalf("password must survive a PATCH without it: %d %q", w.Code, pw())
	}
	if w := gwCall(t, a.updateEgressGateway, "PATCH", `{"proxy_password":null}`, px.ID); w.Code != 200 ||
		gwDecode[egressGatewayJSON](t, w).ProxyPasswordSet || pw() != "" {
		t.Fatalf("null clears the password: %d %s", w.Code, w.Body)
	}
	if w := gwCall(t, a.updateEgressGateway, "PATCH", `{"image":"x/y"}`, px.ID); w.Code != 400 {
		t.Fatalf("image on a proxy: %d", w.Code)
	}

	// ---- list, get, check, restart (no supervisor: egress is off)
	w = gwCall(t, a.listEgressGateways, "GET", nil, "")
	if l := gwDecode[[]egressGatewayJSON](t, w); len(l) != 2 || l[0].Name != "Corp" {
		t.Fatalf("list %+v", l)
	}
	if w := gwCall(t, a.getEgressGateway, "GET", nil, "nope"); w.Code != 404 {
		t.Fatalf("get bad id: %d", w.Code)
	}
	if w := gwCall(t, a.checkEgressGateway, "POST", nil, vpn.ID); w.Code != 200 {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}
	if w := gwCall(t, a.restartEgressGateway, "POST", nil, px.ID); w.Code != 400 {
		t.Fatalf("restart proxy: %d %s", w.Code, w.Body)
	}
	if w := gwCall(t, a.restartEgressGateway, "POST", nil, vpn.ID); w.Code != 503 {
		t.Fatalf("restart without supervisor: %d %s", w.Code, w.Body)
	}

	// ---- delete
	if _, err := st.Pool().Exec(ctx, `insert into system_settings (key, value) values ('egress_gateway', to_jsonb($1::text))`, vpn.ID); err != nil {
		t.Fatal(err)
	}
	w = gwCall(t, a.deleteEgressGateway, "DELETE", nil, vpn.ID)
	if w.Code != 409 || gwDecode[apiError](t, w).Code != "in_use" || !strings.Contains(w.Body.String(), "system settings") {
		t.Fatalf("delete in use: %d %s", w.Code, w.Body)
	}
	st.Pool().Exec(ctx, `delete from system_settings where key='egress_gateway'`)
	if w := gwCall(t, a.deleteEgressGateway, "DELETE", nil, vpn.ID); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := gwCall(t, a.getEgressGateway, "GET", nil, vpn.ID); w.Code != 404 {
		t.Fatalf("get deleted: %d", w.Code)
	}
	var audits int
	st.Pool().QueryRow(ctx, `select count(*) from audit_log where action like 'egress_gateway.%' and ts > now() - interval '1 minute'`).Scan(&audits)
	if audits < 5 {
		t.Errorf("%d audit entries", audits)
	}
	st.Pool().Exec(ctx, `delete from egress_gateways`)
	st.Pool().Exec(ctx, `delete from groups where name like 'egw-api%'`)
}
