//go:build integration

package store_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"webtopui/internal/db"
	"webtopui/internal/store"
)

// TestScaleOutIntegration exercises the Phase 4 tables (zones, hosts, join
// tokens, replicas, connect tickets, staging, roaming profiles, storage
// mappings, autoscaling) against a real PostgreSQL; see
// TestUsageAndRecordingsIntegration for how to run it.
func TestScaleOutIntegration(t *testing.T) {
	dbURL := os.Getenv("WEBTOPUI_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("WEBTOPUI_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, dbURL, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	st := store.New(pool)
	tag := strconv.FormatInt(time.Now().UnixNano(), 36)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	str := func(s string) *string { return &s }

	// ---- zones ----
	def, err := st.DefaultZone(ctx)
	must(err)
	eu, err := st.SaveZone(ctx, &store.Zone{Name: "eu-" + tag, ImagePrepull: "all", WorkspaceIDs: []string{}})
	must(err)
	us, err := st.SaveZone(ctx, &store.Zone{Name: "us-" + tag, ImagePrepull: "none"})
	must(err)
	if eu.IsDefault || !def.IsDefault {
		t.Fatal("default zone")
	}
	if _, err := st.SaveZone(ctx, &store.Zone{Name: "eu-" + tag, ImagePrepull: "all"}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate zone name: %v", err)
	}
	if err := st.DeleteZone(ctx, def.ID); !errors.Is(err, store.ErrZoneInUse) {
		t.Fatalf("delete the default zone: %v", err)
	}

	// ---- workspace and users ----
	ws, err := st.CreateWorkspace(ctx, store.WorkspacePatch{Name: str("ws-" + tag), Image: str("img-" + tag)})
	must(err)
	digest := "sha256:" + tag
	must(st.SetImageStatus(ctx, ws.ID, "ready", nil, nil))
	_, err = pool.Exec(ctx, `update workspaces set image_digest=$2 where id=$1`, ws.ID, digest)
	must(err)
	eu.ImagePrepull, eu.WorkspaceIDs = "selected", []string{ws.ID}
	eu, err = st.SaveZone(ctx, eu)
	must(err)
	if len(eu.WorkspaceIDs) != 1 || eu.WorkspaceIDs[0] != ws.ID {
		t.Fatalf("pinned images %v", eu.WorkspaceIDs)
	}
	var u1, u2 string
	must(pool.QueryRow(ctx, `insert into users (username, password_hash) values ($1, 'x') returning id`, "a-"+tag).Scan(&u1))
	must(pool.QueryRow(ctx, `insert into users (username, password_hash) values ($1, 'x') returning id`, "b-"+tag).Scan(&u2))

	// ---- hosts ----
	hA, hB := "h-a"+tag, "h-b"+tag
	must(st.CreateAgentHost(ctx, &store.Host{ID: hA, Name: "a-" + tag, ZoneID: eu.ID, Labels: map[string]string{"ssd": "yes"}}))
	must(st.CreateAgentHost(ctx, &store.Host{ID: hB, Name: "b-" + tag, ZoneID: us.ID, Labels: map[string]string{}}))
	if err := st.CreateAgentHost(ctx, &store.Host{ID: "h-c" + tag, Name: "a-" + tag, ZoneID: eu.ID}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("duplicate host name: %v", err)
	}
	must(st.HostHeartbeat(ctx, hA, map[string]any{"cpus": 8}, "0.6.0", "10.0.0.1:5000"))
	h, err := st.GetHost(ctx, hA)
	must(err)
	if h.ZoneName != eu.Name || h.Labels["ssd"] != "yes" || h.Version != "0.6.0" || h.LastSeenAt == nil ||
		!bytes.Contains(h.Status, []byte(`"cpus"`)) || h.State != store.HostActive {
		t.Fatalf("host %+v", h)
	}
	draining := store.HostDraining
	h, err = st.UpdateHost(ctx, hA, store.HostPatch{State: &draining, Labels: &map[string]string{"ssd": "no"}})
	must(err)
	if h.State != store.HostDraining || h.Labels["ssd"] != "no" || h.Name != "a-"+tag {
		t.Fatalf("patched host %+v", h)
	}
	active := store.HostActive
	_, err = st.UpdateHost(ctx, hA, store.HostPatch{State: &active})
	must(err)
	if err := st.DeleteZone(ctx, eu.ID); !errors.Is(err, store.ErrZoneInUse) {
		t.Fatalf("delete a zone with hosts: %v", err)
	}

	// ---- join tokens ----
	uses := 1
	jt := &store.JoinToken{ID: "jt" + tag, SecretHash: []byte("hash"), ZoneID: eu.ID, Labels: map[string]string{"x": "1"},
		UsesLeft: &uses, ExpiresAt: time.Now().Add(time.Hour), CreatedBy: "test"}
	must(st.CreateJoinToken(ctx, jt))
	if _, err := st.UseJoinToken(ctx, jt.ID, func(h []byte) bool { return string(h) == "wrong" }); !errors.Is(err, store.ErrTokenInvalid) {
		t.Fatalf("wrong secret: %v", err)
	}
	got, err := st.UseJoinToken(ctx, jt.ID, func(h []byte) bool { return string(h) == "hash" })
	must(err)
	if got.ZoneID != eu.ID || got.Labels["x"] != "1" {
		t.Fatalf("token %+v", got)
	}
	if _, err := st.UseJoinToken(ctx, jt.ID, func([]byte) bool { return true }); !errors.Is(err, store.ErrTokenInvalid) {
		t.Fatalf("used-up token: %v", err)
	}
	expired := &store.JoinToken{ID: "jx" + tag, SecretHash: []byte("h"), ZoneID: eu.ID, ExpiresAt: time.Now().Add(-time.Minute)}
	must(st.CreateJoinToken(ctx, expired))
	if _, err := st.UseJoinToken(ctx, expired.ID, func([]byte) bool { return true }); !errors.Is(err, store.ErrTokenInvalid) {
		t.Fatalf("expired token: %v", err)
	}

	// ---- replicas ----
	must(st.ReplicaHeartbeat(ctx, &store.Replica{ID: "r1" + tag, Hostname: "m1", Version: "v", Leader: true}))
	must(st.ReplicaHeartbeat(ctx, &store.Replica{ID: "r2" + tag, Hostname: "m2", Version: "v"}))
	reps, err := st.ListReplicas(ctx, time.Minute)
	must(err)
	n := 0
	for _, r := range reps {
		if r.ID == "r1"+tag || r.ID == "r2"+tag {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("replicas %+v", reps)
	}
	// r1 died as leader; r2 took the lock: r1's stale claim goes away.
	must(st.ReplicaHeartbeat(ctx, &store.Replica{ID: "r2" + tag, Hostname: "m2", Version: "v", Leader: true}))
	reps, err = st.ListReplicas(ctx, time.Minute)
	must(err)
	for _, r := range reps {
		if r.Leader != (r.ID == "r2"+tag) {
			t.Fatalf("leader claims after a takeover: %+v", reps)
		}
	}
	must(st.RemoveReplica(ctx, "r2"+tag))

	// ---- sessions on hosts, loads, tickets ----
	newSession := func(id, user, host string) *store.Session {
		s := &store.Session{ID: id, UserID: user, WorkspaceID: &ws.ID, WorkspaceName: ws.Name, State: "starting",
			Image: ws.Image, AuthUser: "abc", AuthSecretEnc: []byte("x"), MasterTokenEnc: []byte("x"),
			OwnerTokenEnc: []byte("x"), HostID: host, ZoneID: &eu.ID}
		must(st.CreateSession(ctx, s, 0, false))
		return s
	}
	sid := "s1" + tag
	// Leave no running session behind: the usage tests sum every session.
	defer func() {
		for _, id := range []string{sid, "st1" + tag, "st2" + tag, "st3" + tag} {
			_ = st.MarkTerminated(context.Background(), id, "test")
		}
	}()
	newSession(sid, u1, hA)
	loads, err := st.HostLoads(ctx)
	must(err)
	if l := loads[hA]; l == nil || l.Sessions != 1 || l.Workspace[ws.ID] != 1 {
		t.Fatalf("load %+v", loads[hA])
	}
	if err := st.DeleteHost(ctx, hA); !errors.Is(err, store.ErrHostInUse) {
		t.Fatalf("delete a busy host: %v", err)
	}
	hs, err := st.HostSessions(ctx, hA)
	must(err)
	if len(hs) != 1 || hs[0].ID != sid || hs[0].HostID != hA {
		t.Fatalf("host sessions %+v", hs)
	}
	must(st.PutTicket(ctx, []byte("t1"+tag), sid, map[string]string{"user_id": u1}, time.Now().Add(time.Minute)))
	gotSID, access, err := st.TakeTicket(ctx, []byte("t1"+tag))
	must(err)
	if gotSID != sid || !bytes.Contains(access, []byte(u1)) {
		t.Fatalf("ticket %q %s", gotSID, access)
	}
	if _, _, err := st.TakeTicket(ctx, []byte("t1"+tag)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second take: %v", err)
	}
	must(st.SetIdleCut(ctx, sid, 1000))
	must(st.SetIdleCut(ctx, sid, 500)) // never goes back
	var cut int64
	must(pool.QueryRow(ctx, `select idle_cut_ms from sessions where id=$1`, sid).Scan(&cut))
	if cut != 1000 {
		t.Fatalf("idle cut %d", cut)
	}
	must(st.SetStreamPresence(ctx, "r1"+tag, map[string]int{sid: 2}, map[string]time.Time{sid: time.Now()}))
	streams, inputs, err := st.RemoteStreams(ctx, "r-other", time.Minute)
	must(err)
	if streams[sid] != 2 || inputs[sid].IsZero() {
		t.Fatalf("remote streams %v %v", streams, inputs)
	}
	if mine, _, _ := st.RemoteStreams(ctx, "r1"+tag, time.Minute); mine[sid] != 0 {
		t.Fatal("a replica counts its own streams as remote")
	}

	// ---- staging ----
	cfg, err := st.SaveStagingConfig(ctx, &store.StagingConfig{WorkspaceID: ws.ID, ZoneID: &us.ID, Sessions: 2, Enabled: true})
	must(err)
	if cfg.WorkspaceName != ws.Name {
		t.Fatalf("staging config %+v", cfg)
	}
	stage := func(id, host string, zone *string, fp string) {
		s := &store.Session{ID: id, WorkspaceID: &ws.ID, WorkspaceName: ws.Name, Image: ws.Image, AuthUser: "abc",
			AuthSecretEnc: []byte("x"), MasterTokenEnc: []byte("x"), OwnerTokenEnc: []byte("x"), HostID: host,
			ZoneID: zone, StagingConfigID: &cfg.ID, StagingFingerprint: fp}
		must(st.CreateStagedSession(ctx, s))
	}
	stage("st1"+tag, hB, &us.ID, "fp1")
	stage("st2"+tag, hB, &us.ID, "fp1")
	stage("st3"+tag, hA, &eu.ID, "fp1")
	ok, err := st.MarkStaged(ctx, "st1"+tag)
	must(err)
	if !ok {
		t.Fatal("MarkStaged")
	}
	_, _ = st.MarkStaged(ctx, "st3"+tag)
	counts, err := st.StagedCounts(ctx)
	must(err)
	if counts[cfg.ID] != [2]int{1, 2} {
		t.Fatalf("staged counts %v", counts[cfg.ID])
	}
	live, err := st.ListLiveSessions(ctx)
	must(err)
	for _, s := range live {
		if s.UserID == "" {
			t.Fatal("staged sessions listed as user sessions")
		}
	}
	claim := &store.Session{UserID: u2, LaunchIP: "192.0.2.1", ResolvedPolicy: map[string]any{"watermark": true}, KeepaliveSeconds: 60}
	if _, err := st.ClaimStaged(ctx, ws.ID, "other-fp", nil, claim, 0); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("claim with another fingerprint: %v", err)
	}
	c, err := st.ClaimStaged(ctx, ws.ID, "fp1", []string{eu.ID, us.ID}, claim, 0)
	must(err)
	if c.ID != "st3"+tag || c.UserID != u2 || c.State != "starting" || c.KeepaliveSeconds != 60 || c.ResolvedPolicy["watermark"] != true {
		t.Fatalf("claimed %+v (want the staged session of the first preferred zone)", c)
	}
	c, err = st.ClaimStaged(ctx, ws.ID, "fp1", nil, claim, 0)
	must(err)
	if c.ID != "st1"+tag {
		t.Fatalf("claimed %s, want st1 (st2 is still staging)", c.ID)
	}
	if _, err := st.ClaimStaged(ctx, ws.ID, "fp1", nil, claim, 1); !errors.Is(err, store.ErrLimit) {
		t.Fatalf("claim beyond the session limit: %v", err)
	}

	// ---- roaming profiles ----
	must(st.TouchProfile(ctx, u1, ws.ID, store.ProfileStorageS3, hA))
	must(st.SetProfileSyncing(ctx, u1, ws.ID))
	p, err := st.GetProfile(ctx, u1, ws.ID)
	must(err)
	if p.Status != "syncing" || p.Version != 0 || p.HostID != hA {
		t.Fatalf("profile %+v", p)
	}
	must(st.ProfileSynced(ctx, &store.Profile{UserID: u1, WorkspaceID: ws.ID, HostID: hB, ObjectKey: "profiles/k",
		SizeBytes: 42, Version: 1, SHA256: "abc"}))
	must(st.ProfileError(ctx, u1, ws.ID, "", "upload failed"))
	p, err = st.GetProfile(ctx, u1, ws.ID)
	must(err)
	if p.Version != 1 || p.HostID != hB || p.Status != "error" || p.Error != "upload failed" || p.SyncedAt == nil {
		t.Fatalf("profile after error %+v", p)
	}
	must(st.ProfileError(ctx, u1, ws.ID, hA, "too large"))
	if p, _ = st.GetProfile(ctx, u1, ws.ID); p.HostID != hA {
		t.Fatalf("an error with a host must move the profile there: %+v", p)
	}

	// ---- storage providers and mappings ----
	prov, err := st.SaveStorageProvider(ctx, &store.StorageProvider{Name: "s3-" + tag, Kind: "s3", Enabled: true,
		Config: map[string]string{"endpoint": "http://x"}, UserMappable: true})
	must(err)
	var g string
	must(pool.QueryRow(ctx, `insert into groups (name) values ($1) returning id::text`, "g-"+tag).Scan(&g))
	_, err = pool.Exec(ctx, `insert into group_members (group_id, user_id) values ($1, $2)`, g, u1)
	must(err)
	for _, m := range []*store.StorageMapping{
		{ProviderID: prov.ID, Scope: "user", ScopeID: u1, Name: "mine", Target: "/config/Mine", Enabled: true},
		{ProviderID: prov.ID, Scope: "group", ScopeID: g, Name: "team", Target: "/config/Team", Enabled: true},
		{ProviderID: prov.ID, Scope: "workspace", ScopeID: ws.ID, Name: "ws", Target: "/config/WS", Enabled: true},
		{ProviderID: prov.ID, Scope: "user", ScopeID: u2, Name: "theirs", Target: "/config/Theirs", Enabled: true},
		{ProviderID: prov.ID, Scope: "user", ScopeID: u1, Name: "off", Target: "/config/Off", Enabled: false},
	} {
		_, err := st.SaveStorageMapping(ctx, m)
		must(err)
	}
	maps, err := st.StorageMappingsFor(ctx, u1, ws.ID)
	must(err)
	names := map[string]bool{}
	for _, m := range maps {
		names[m.Name] = true
	}
	if len(maps) != 3 || !names["mine"] || !names["team"] || !names["ws"] {
		t.Fatalf("mappings of the user's session: %v", names)
	}
	if n, _ := st.CountUserStorageMappings(ctx, u1); n != 2 {
		t.Fatalf("user mapping count %d", n)
	}
	must(st.PutOAuthFlow(ctx, []byte("state"+tag), maps[0].ID, u1, []byte("v"), "/account", time.Now().Add(time.Minute)))
	mid, uid, verifier, back, err := st.TakeOAuthFlow(ctx, []byte("state"+tag))
	must(err)
	if mid != maps[0].ID || uid != u1 || string(verifier) != "v" || back != "/account" {
		t.Fatal("oauth flow round trip")
	}
	if _, _, _, _, err := st.TakeOAuthFlow(ctx, []byte("state"+tag)); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("oauth flow reused: %v", err)
	}
	prov.Enabled = false
	_, err = st.SaveStorageProvider(ctx, prov)
	must(err)
	if maps, _ = st.StorageMappingsFor(ctx, u1, ws.ID); len(maps) != 0 {
		t.Fatal("mappings of a disabled provider are mounted")
	}
	must(st.DeleteStorageProvider(ctx, prov.ID))
	if n, _ := st.CountUserStorageMappings(ctx, u1); n != 0 {
		t.Fatal("deleting a provider must delete its mappings")
	}

	// ---- autoscaling ----
	ap, err := st.SaveAutoscaleProvider(ctx, &store.AutoscaleProvider{Name: "hz-" + tag, Kind: "hetzner",
		Config: map[string]any{"server_type": "cx32"}})
	must(err)
	ac, err := st.SaveAutoscaleConfig(ctx, &store.AutoscaleConfig{Name: "as-" + tag, ZoneID: us.ID, ProviderID: ap.ID,
		MaxHosts: 3, SlotsPerHost: 10, ScaleDownDelaySeconds: 600, BootTimeoutSeconds: 600,
		HostLabels: map[string]string{"auto": "yes"}})
	must(err)
	if err := st.DeleteAutoscaleProvider(ctx, ap.ID); !errors.Is(err, store.ErrProviderInUse) {
		t.Fatalf("delete a provider in use: %v", err)
	}
	must(st.SetAutoscaleAction(ctx, ac.ID, "create 1 host", ""))
	ac, err = st.GetAutoscaleConfig(ctx, ac.ID)
	must(err)
	if ac.LastAction != "create 1 host" || ac.LastActionAt == nil || ac.HostLabels["auto"] != "yes" {
		t.Fatalf("autoscale config %+v", ac)
	}
	must(st.DeleteAutoscaleConfig(ctx, ac.ID))
	must(st.DeleteAutoscaleProvider(ctx, ap.ID))

	// ---- host deletion ends its staged sessions ----
	_, err = pool.Exec(ctx, `update sessions set state='terminated' where user_id is not null and host_id=$1`, hB)
	must(err)
	must(st.DeleteHost(ctx, hB))
	var state string
	must(pool.QueryRow(ctx, `select state from sessions where id=$1`, "st2"+tag).Scan(&state))
	if state != "terminated" {
		t.Fatalf("staged session of a deleted host: %s", state)
	}
	if _, err := st.GetHost(ctx, hB); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted host: %v", err)
	}
}
