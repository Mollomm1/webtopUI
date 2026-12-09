//go:build integration

package siem

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/db"
	"webtopui/internal/store"
)

// TestForwarderIntegration runs the forwarder against a real PostgreSQL
// (migrated with the app's migrations) and local receivers. It is skipped
// unless WEBTOPUI_TEST_DATABASE_URL is set; use a throwaway database:
//
//	docker run -d --name siem-pg -e POSTGRES_PASSWORD=x -p 127.0.0.1:5439:5432 postgres:18-alpine
//	WEBTOPUI_TEST_DATABASE_URL=postgres://postgres:x@127.0.0.1:5439/postgres \
//	  go test -tags integration -run ForwarderIntegration -v ./internal/siem/
func TestForwarderIntegration(t *testing.T) {
	dbURL := os.Getenv("WEBTOPUI_TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("WEBTOPUI_TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, dbURL, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	keys, _ := auth.NewKeys([]byte(strings.Repeat("k", 32)))
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tag := strconv.FormatInt(time.Now().UnixNano(), 36)

	audit := func(action string) {
		t.Helper()
		if err := st.Audit(ctx, store.AuditEntry{ActorName: "it-" + tag, Action: action, Target: "t", IP: "192.0.2.1",
			Data: map[string]any{"tag": tag}}); err != nil {
			t.Fatal(err)
		}
	}
	var userID string
	if err := pool.QueryRow(ctx, `insert into users (username, password_hash) values ($1, 'x') returning id`,
		"siem-"+tag).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	sessID := "s" + tag
	if _, err := pool.Exec(ctx, `insert into sessions (id, user_id, workspace_name, state, image, auth_user,
		auth_secret_enc, resolved_policy) values ($1,$2,'ws','ready','img','u','\x00','{}')`, sessID, userID); err != nil {
		t.Fatal(err)
	}
	event := func(typ string) {
		t.Helper()
		if err := st.AddEvent(ctx, store.SessionEvent{SessionID: sessID, Type: typ, ActorName: "system",
			Data: map[string]any{"tag": tag}}); err != nil {
			t.Fatal(err)
		}
	}

	// ---- receivers ----
	type httpRecv struct {
		mu     sync.Mutex
		evs    []Event
		reqs   int
		maxReq int
		status int
	}
	hr := &httpRecv{status: 200}
	hsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hr.mu.Lock()
		defer hr.mu.Unlock()
		hr.reqs++
		if hr.status != 200 {
			w.WriteHeader(hr.status)
			io.WriteString(w, "collector down")
			return
		}
		var evs []Event
		if err := json.NewDecoder(r.Body).Decode(&evs); err != nil {
			w.WriteHeader(400)
			return
		}
		hr.maxReq = max(hr.maxReq, len(evs))
		hr.evs = append(hr.evs, evs...)
	}))
	defer hsrv.Close()
	httpEvents := func() []Event {
		hr.mu.Lock()
		defer hr.mu.Unlock()
		return append([]Event(nil), hr.evs...)
	}

	var hecMu sync.Mutex
	var hecLines []string
	hecSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/services/collector/event" || r.Header.Get("Authorization") != "Splunk hec-token" {
			w.WriteHeader(403)
			io.WriteString(w, `{"text":"Invalid authorization","code":3}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		hecMu.Lock()
		hecLines = append(hecLines, strings.Split(string(b), "\n")...)
		hecMu.Unlock()
		io.WriteString(w, `{"text":"Success","code":0}`)
	}))
	defer hecSrv.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var sysMu sync.Mutex
	var sysFrames []string
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					l, err := br.ReadString(' ')
					if err != nil {
						return
					}
					n, _ := strconv.Atoi(strings.TrimSpace(l))
					b := make([]byte, n)
					if _, err := io.ReadFull(br, b); err != nil {
						return
					}
					sysMu.Lock()
					sysFrames = append(sysFrames, string(b))
					sysMu.Unlock()
				}
			}()
		}
	}()

	// Entries written before a sink exists are not sent to it.
	audit("before.create")

	mk := func(name, kind string, cfg map[string]any, secret string, events bool) *store.SIEMSink {
		t.Helper()
		norm, err := ValidateConfig(kind, cfg)
		if err != nil {
			t.Fatal(err)
		}
		s := &store.SIEMSink{Name: name + "-" + tag, Kind: kind, Enabled: true, Config: norm, IncludeSessionEvents: events}
		if secret != "" {
			s.SecretEnc = SealSecret(keys, secret)
		}
		s, err = st.CreateSIEMSink(ctx, s)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	hs := mk("http", KindHTTP, map[string]any{"url": hsrv.URL, "auth": "bearer"}, "b-token", true)
	hec := mk("hec", KindSplunkHEC, map[string]any{"url": hecSrv.URL, "index": "main"}, "hec-token", false)
	sys := mk("syslog", KindSyslog, map[string]any{"address": ln.Addr().String(), "protocol": "tcp"}, "", true)
	defer func() {
		for _, s := range []*store.SIEMSink{hs, hec, sys} {
			_ = st.DeleteSIEMSink(context.Background(), s.ID)
		}
		_, _ = pool.Exec(context.Background(), `delete from users where id=$1`, userID)
	}()
	if hs.Pending != 0 {
		t.Errorf("new sink pending = %d", hs.Pending)
	}

	// Test events.
	f := New(st, keys, log)
	f.SetHost("it-host")
	for _, s := range []*store.SIEMSink{hs, hec, sys} {
		if took, err := f.Test(ctx, s); err != nil {
			t.Fatalf("Test(%s): %v", s.Kind, err)
		} else {
			t.Logf("Test(%s) ok in %v", s.Kind, took)
		}
	}
	waitFor := func(what string, d time.Duration, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(d)
		for !cond() {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	waitFor("test events", 3*time.Second, func() bool {
		hr.mu.Lock()
		defer hr.mu.Unlock()
		return len(hr.evs) == 1 && hr.evs[0].Type == "test"
	})
	hr.mu.Lock()
	hr.evs = nil
	hr.mu.Unlock()
	hecMu.Lock()
	hecLines = nil
	hecMu.Unlock()
	sysMu.Lock()
	sysFrames = nil
	sysMu.Unlock()

	fctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { f.Start(fctx); close(done) }()
	defer func() { stop(); <-done }()

	// ---- normal delivery ----
	audit("it.one")
	event("started")
	audit("it.two")
	event("stopped")
	audit("auth.login_failed")
	f.Kick()
	waitFor("5 events over http", 5*time.Second, func() bool { return len(httpEvents()) >= 5 })
	evs := httpEvents()
	var got []string
	for _, e := range evs {
		got = append(got, e.Type[:1]+":"+e.Action)
		if e.Data["tag"] != tag || e.Host != "it-host" {
			t.Errorf("event = %+v", e)
		}
	}
	if strings.Join(got, " ") != "a:it.one s:started a:it.two s:stopped a:auth.login_failed" {
		t.Errorf("http events = %v", got)
	}
	if evs[1].SessionID != sessID || evs[1].Target != sessID {
		t.Errorf("session event = %+v", evs[1])
	}
	waitFor("hec: 3 audit entries", 5*time.Second, func() bool {
		hecMu.Lock()
		defer hecMu.Unlock()
		return len(hecLines) >= 3
	})
	waitFor("syslog: 5 frames", 5*time.Second, func() bool {
		sysMu.Lock()
		defer sysMu.Unlock()
		return len(sysFrames) >= 5
	})
	sysMu.Lock()
	if !strings.HasPrefix(sysFrames[4], "<36>1 ") || !strings.Contains(sysFrames[4], " it-host webtopui ") ||
		!strings.Contains(sysFrames[4], " auth.login_failed - {") {
		t.Errorf("syslog frame = %q", sysFrames[4])
	}
	sysMu.Unlock()
	time.Sleep(300 * time.Millisecond) // let the cursor writes land
	s, _ := st.GetSIEMSink(ctx, hs.ID)
	ah, eh, _ := st.LogHeads(ctx)
	if s.AuditCursor != ah || s.EventCursor != eh || s.SentTotal != 5 || s.LastSuccessAt == nil || s.Pending != 0 {
		t.Errorf("after delivery: cursors %d/%d (heads %d/%d) sent %d pending %d", s.AuditCursor, s.EventCursor, ah, eh,
			s.SentTotal, s.Pending)
	}
	s, _ = st.GetSIEMSink(ctx, hec.ID)
	if s.SentTotal != 3 || s.EventCursor != hec.EventCursor {
		t.Errorf("hec sink: sent %d, event cursor %d (was %d)", s.SentTotal, s.EventCursor, hec.EventCursor)
	}

	// ---- failure: cursors stay, backoff, recovery ----
	hr.mu.Lock()
	hr.status, hr.reqs = 503, 0
	hr.mu.Unlock()
	audit("it.while_down.1")
	audit("it.while_down.2")
	f.Kick()
	waitFor("last_error", 5*time.Second, func() bool {
		s, _ := st.GetSIEMSink(ctx, hs.ID)
		return s.LastError != "" && s.LastErrorAt != nil
	})
	time.Sleep(7 * time.Second) // backoff 2 s, 4 s, 8 s: at most 3 attempts in ~7 s
	hr.mu.Lock()
	attempts := hr.reqs
	hr.status = 200
	hr.mu.Unlock()
	s, _ = st.GetSIEMSink(ctx, hs.ID)
	t.Logf("while down: %d attempts in ~7 s, last_error %q, pending %d", attempts, s.LastError, s.Pending)
	if attempts < 2 || attempts > 4 {
		t.Errorf("attempts while down = %d, want 2-4 (exponential backoff)", attempts)
	}
	if !strings.Contains(s.LastError, "HTTP 503: collector down") || s.AuditCursor != ah || s.Pending != 2 {
		t.Errorf("failed sink: error %q cursor %d (want %d) pending %d", s.LastError, s.AuditCursor, ah, s.Pending)
	}
	waitFor("recovery after backoff", 15*time.Second, func() bool { return len(httpEvents()) >= 7 })
	evs = httpEvents()
	if evs[5].Action != "it.while_down.1" || evs[6].Action != "it.while_down.2" {
		t.Errorf("after recovery: %s %s", evs[5].Action, evs[6].Action)
	}

	// ---- an uncommitted lower id holds back later rows ----
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `insert into audit_log (actor_name, action, data) values ('it', 'it.slow_tx', $1)`,
		map[string]any{"tag": tag}); err != nil {
		t.Fatal(err)
	}
	audit("it.after_slow_tx")
	f.Kick()
	time.Sleep(3 * time.Second)
	if n := len(httpEvents()); n != 7 {
		t.Errorf("a row behind an open transaction was sent (%d events)", n)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	f.Kick()
	waitFor("rows after the commit", 5*time.Second, func() bool { return len(httpEvents()) >= 9 })
	evs = httpEvents()
	if evs[7].Action != "it.slow_tx" || evs[8].Action != "it.after_slow_tx" {
		t.Errorf("order after the commit: %s %s", evs[7].Action, evs[8].Action)
	}

	// ---- a rolled-back id is skipped after the grace period ----
	tx, _ = pool.Begin(ctx)
	_, _ = tx.Exec(ctx, `insert into audit_log (actor_name, action) values ('it', 'it.rolled_back')`)
	_ = tx.Rollback(ctx)
	audit("it.after_rollback")
	f.Kick()
	waitFor("row after a permanent gap", gapGrace+6*time.Second, func() bool { return len(httpEvents()) >= 10 })
	if e := httpEvents()[9]; e.Action != "it.after_rollback" {
		t.Errorf("after the gap: %s", e.Action)
	}

	// ---- large backlog: batches of at most 500 ----
	if _, err := pool.Exec(ctx, `insert into audit_log (actor_name, action, data)
		select 'it', 'it.bulk', jsonb_build_object('n', n, 'tag', $1::text) from generate_series(1, 1200) n`, tag); err != nil {
		t.Fatal(err)
	}
	f.Kick()
	waitFor("1200 bulk rows", 20*time.Second, func() bool { return len(httpEvents()) >= 1210 })
	evs = httpEvents()
	seen := map[int64]bool{}
	for _, e := range evs[10:] {
		if seen[e.ID] {
			t.Errorf("duplicate id %d", e.ID)
		}
		seen[e.ID] = true
	}
	hr.mu.Lock()
	if hr.maxReq > batchSize {
		t.Errorf("a request carried %d events", hr.maxReq)
	}
	hr.mu.Unlock()

	// ---- disabled sinks pause; turning session events on starts from now ----
	s, _ = st.GetSIEMSink(ctx, hec.ID)
	s.Enabled = false
	if _, err := st.UpdateSIEMSink(ctx, s); err != nil {
		t.Fatal(err)
	}
	hecMu.Lock()
	before := len(hecLines)
	hecMu.Unlock()
	audit("it.while_disabled")
	event("paused")
	f.Kick()
	time.Sleep(1500 * time.Millisecond)
	hecMu.Lock()
	if len(hecLines) != before {
		t.Errorf("a disabled sink received events")
	}
	hecMu.Unlock()
	s.Enabled, s.IncludeSessionEvents = true, true
	s, err = st.UpdateSIEMSink(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	_, eh, _ = st.LogHeads(ctx)
	if s.EventCursor != eh {
		t.Errorf("enabling session events: cursor %d, want the head %d", s.EventCursor, eh)
	}
	f.Kick()
	waitFor("hec catches up", 5*time.Second, func() bool {
		hecMu.Lock()
		defer hecMu.Unlock()
		return len(hecLines) == before+1
	})
	hecMu.Lock()
	if !strings.Contains(hecLines[before], `"action":"it.while_disabled"`) {
		t.Errorf("hec after re-enabling: %s", hecLines[before])
	}
	hecMu.Unlock()

	// ---- a deleted sink is dropped ----
	if err := st.DeleteSIEMSink(ctx, sys.ID); err != nil {
		t.Fatal(err)
	}
	sysMu.Lock()
	nsys := len(sysFrames)
	sysMu.Unlock()
	audit("it.after_delete")
	f.Kick()
	waitFor("http gets the last row", 5*time.Second, func() bool {
		evs := httpEvents()
		return evs[len(evs)-1].Action == "it.after_delete"
	})
	time.Sleep(500 * time.Millisecond)
	sysMu.Lock()
	if len(sysFrames) != nsys {
		t.Errorf("a deleted sink still receives events")
	}
	sysMu.Unlock()
	list, _ := st.ListSIEMSinks(ctx)
	for _, x := range list {
		t.Logf("sink %s: sent %d pending %d cursors %d/%d last_error %q", x.Name, x.SentTotal, x.Pending, x.AuditCursor,
			x.EventCursor, x.LastError)
	}
}
