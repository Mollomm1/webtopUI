package store

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"webtopui/internal/db"
)

// egressTestStore connects to WEBTOPUI_TEST_DATABASE_URL (a throwaway
// database: the test deletes rows) and applies the migrations.
func egressTestStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("WEBTOPUI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WEBTOPUI_TEST_DATABASE_URL is not set")
	}
	pool, err := db.Open(context.Background(), url, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool)
}

func TestEgressGateways(t *testing.T) {
	s := egressTestStore(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.pool.Exec(ctx, q, args...); err != nil {
			t.Fatal(q, err)
		}
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var x string
		if err := s.pool.QueryRow(ctx, q, args...).Scan(&x); err != nil {
			t.Fatal(q, err)
		}
		return x
	}
	exec(`delete from sessions where workspace_name like 'egw-test%'`)
	exec(`delete from egress_gateways`)
	exec(`delete from system_settings where key='egress_gateway'`)
	exec(`delete from groups where name like 'egw-test%'`)
	exec(`delete from workspaces where name like 'egw-test%'`)
	exec(`delete from users where username like 'egw-test%'`)

	alice := one(`insert into users (username, password_hash) values ('egw-test-alice', 'x') returning id`)
	bob := one(`insert into users (username, password_hash) values ('egw-test-bob', 'x') returning id`)
	staff := one(`insert into groups (name) values ('egw-test-staff') returning id`)
	other := one(`insert into groups (name) values ('egw-test-other') returning id`)
	exec(`insert into group_members (group_id, user_id) values ($1, $2)`, staff, alice)

	vpn, err := s.CreateEgressGateway(ctx, &EgressGateway{ID: "6f1b8a4e-0000-4000-8000-0000000000e1", Name: "Sweden VPN",
		Kind: EgressGluetun, Enabled: true, UserSelectable: true, GroupIDs: []string{staff},
		Config:    EgressGatewayConfig{Env: map[string]string{"VPN_SERVICE_PROVIDER": "mullvad"}, SecretEnvKeys: []string{"WIREGUARD_PRIVATE_KEY"}},
		SecretEnc: []byte("sealed")})
	if err != nil {
		t.Fatal(err)
	}
	if vpn.ID != "6f1b8a4e-0000-4000-8000-0000000000e1" || vpn.Status != EgressStatusUnknown || vpn.CheckedAt != nil ||
		!reflect.DeepEqual(vpn.GroupIDs, []string{staff}) || vpn.Config.Env["VPN_SERVICE_PROVIDER"] != "mullvad" ||
		string(vpn.SecretEnc) != "sealed" || vpn.SessionsRunning != 0 {
		t.Fatalf("created %+v", vpn)
	}
	proxy, err := s.CreateEgressGateway(ctx, &EgressGateway{Name: "Corp proxy", Kind: EgressProxy, Enabled: true,
		UserSelectable: true, Config: EgressGatewayConfig{URL: "http://proxy:3128", Username: "u"}})
	if err != nil || proxy.ID == "" || proxy.Config.Env == nil || proxy.Config.SecretEnvKeys == nil || proxy.GroupIDs == nil {
		t.Fatalf("created %+v, %v", proxy, err)
	}
	if _, err := s.CreateEgressGateway(ctx, &EgressGateway{Name: "SWEDEN vpn", Kind: EgressProxy}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}
	if _, err := s.CreateEgressGateway(ctx, &EgressGateway{Name: "x", Kind: EgressProxy,
		GroupIDs: []string{"00000000-0000-4000-8000-000000000000"}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown group: %v", err)
	}

	unknown, err := s.UnknownEgressGroupIDs(ctx, []string{staff, "00000000-0000-4000-8000-000000000000", "not-a-uuid"})
	if err != nil || !reflect.DeepEqual(unknown, []string{"00000000-0000-4000-8000-000000000000", "not-a-uuid"}) {
		t.Fatalf("unknown groups %v, %v", unknown, err)
	}

	// Picking at launch: enabled, user-selectable and assigned to one of the user's groups.
	sel, err := s.SelectableEgressGateways(ctx, alice)
	if err != nil || len(sel) != 1 || sel[0].ID != vpn.ID {
		t.Fatalf("alice can pick %+v, %v", sel, err)
	}
	if sel, _ := s.SelectableEgressGateways(ctx, bob); len(sel) != 0 {
		t.Fatalf("bob can pick %+v", sel)
	}

	// Update: groups replaced, health columns untouched.
	before := vpn.UpdatedAt
	vpn.Name, vpn.UserSelectable, vpn.GroupIDs = "Sweden", false, []string{other, staff}
	vpn.Config.Env["SERVER_COUNTRIES"] = "Sweden"
	if err := s.SetEgressGatewayHealth(ctx, vpn.ID, EgressGatewayHealth{Status: EgressStatusHealthy,
		PublicIP: "198.51.100.1", CheckedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	up, err := s.UpdateEgressGateway(ctx, vpn)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(vpn.GroupIDs)
	if up.Name != "Sweden" || up.UserSelectable || !reflect.DeepEqual(up.GroupIDs, vpn.GroupIDs) ||
		up.Config.Env["SERVER_COUNTRIES"] != "Sweden" || up.Status != EgressStatusHealthy ||
		up.PublicIP != "198.51.100.1" || up.CheckedAt == nil || up.UpdatedAt.Before(before) {
		t.Fatalf("updated %+v", up)
	}
	if sel, _ := s.SelectableEgressGateways(ctx, alice); len(sel) != 0 {
		t.Fatalf("not user-selectable any more, alice can still pick %+v", sel)
	}
	if _, err := s.UpdateEgressGateway(ctx, &EgressGateway{ID: "00000000-0000-4000-8000-000000000000", Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	proxy.Name = "sweden"
	if _, err := s.UpdateEgressGateway(ctx, proxy); !errors.Is(err, ErrConflict) {
		t.Fatalf("rename onto another name: %v", err)
	}

	// Health: a long message is cut, checked_at kept when not given.
	if err := s.SetEgressGatewayHealth(ctx, vpn.ID, EgressGatewayHealth{Status: EgressStatusUnhealthy,
		Message: strings.Repeat("é", 800)}); err != nil {
		t.Fatal(err)
	}
	g, _ := s.GetEgressGateway(ctx, vpn.ID)
	if g.Status != EgressStatusUnhealthy || len(g.StatusMessage) > 1000 || g.CheckedAt == nil || g.PublicIP != "" {
		t.Fatalf("health %+v", g)
	}

	// Names.
	if n, err := s.EgressGatewayName(ctx, vpn.ID); err != nil || n != "Sweden" {
		t.Fatalf("name %q, %v", n, err)
	}
	if _, err := s.EgressGatewayName(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("name of a bad id: %v", err)
	}
	if _, err := s.GetEgressGateway(ctx, "00000000-0000-4000-8000-000000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	names, err := s.EgressGatewayNames(ctx)
	if err != nil || names[vpn.ID] != "Sweden" || names[proxy.ID] != "Corp proxy" {
		t.Fatalf("names %v, %v", names, err)
	}
	all, err := s.ListEgressGateways(ctx)
	if err != nil || len(all) != 2 || all[0].Name != "Corp proxy" {
		t.Fatalf("list %+v, %v", all, err)
	}

	// References.
	refs := func() []string {
		t.Helper()
		r, err := s.EgressGatewayReferences(ctx, vpn.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := refs(); len(r) != 0 {
		t.Fatalf("unused gateway referenced by %v", r)
	}
	exec(`insert into system_settings (key, value) values ('egress_gateway', to_jsonb($1::text))`, vpn.ID)
	exec(`update groups set settings = jsonb_build_object('egress_gateway', $1::text) where id = $2`, vpn.ID, staff)
	ws := one(`insert into workspaces (name, image, settings) values ('egw-test-ws', 'img', jsonb_build_object('egress_gateway', $1::text)) returning id`, vpn.ID)
	insertSession := func(id, state string) {
		exec(`insert into sessions (id, user_id, workspace_id, workspace_name, state, image, auth_user, auth_secret_enc,
			resolved_policy, egress_gateway_id) values ($1, $2, $3, 'egw-test-ws', $4, 'img', 'u', 'x', '{}', $5)`,
			id, alice, ws, state, vpn.ID)
	}
	insertSession("egwtest1", "ready")
	insertSession("egwtest2", "stopped")
	insertSession("egwtest3", "terminated")
	want := []string{"the system settings", `group "egw-test-staff"`, `workspace "egw-test-ws"`, "2 sessions"}
	if r := refs(); !reflect.DeepEqual(r, want) {
		t.Fatalf("references %v, want %v", r, want)
	}
	if inUse, err := s.EgressGatewayInUse(ctx, vpn.ID); err != nil || !inUse {
		t.Fatalf("in use: %v, %v", inUse, err)
	}
	if g, _ := s.GetEgressGateway(ctx, vpn.ID); g.SessionsRunning != 2 {
		t.Fatalf("sessions_running %d", g.SessionsRunning)
	}
	if inUse, _ := s.EgressGatewayInUse(ctx, proxy.ID); inUse {
		t.Fatal("proxy reported in use")
	}

	if err := s.DeleteEgressGateway(ctx, proxy.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEgressGateway(ctx, proxy.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	exec(`delete from sessions where workspace_name like 'egw-test%'`)
	exec(`delete from system_settings where key='egress_gateway'`)
	exec(`delete from workspaces where name like 'egw-test%'`)
	if err := s.DeleteEgressGateway(ctx, vpn.ID); err != nil {
		t.Fatal(err)
	}
	if n := one(`select count(*)::text from egress_gateway_groups`); n != "0" {
		t.Fatalf("%s group rows left", n)
	}
	exec(`delete from groups where name like 'egw-test%'`)
	exec(`delete from users where username like 'egw-test%'`)
}
