//go:build integration

package store_test

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"webtopui/internal/db"
	"webtopui/internal/store"
)

// TestUsageAndRecordingsIntegration runs usage accounting, reports and the
// recordings table against a real PostgreSQL migrated with the app's
// migrations. It is skipped unless WEBTOPUI_TEST_DATABASE_URL is set; use a
// throwaway database:
//
//	docker run -d --name store-pg -e POSTGRES_PASSWORD=x -p 127.0.0.1:5440:5432 postgres:18-alpine
//	WEBTOPUI_TEST_DATABASE_URL=postgres://postgres:x@127.0.0.1:5440/postgres \
//	  go test -tags integration -run Integration -v ./internal/store/
func TestUsageAndRecordingsIntegration(t *testing.T) {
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

	var u1, u2, g string
	must(pool.QueryRow(ctx, `insert into users (username, password_hash) values ($1, 'x') returning id`, "a-"+tag).Scan(&u1))
	must(pool.QueryRow(ctx, `insert into users (username, password_hash) values ($1, 'x') returning id`, "b-"+tag).Scan(&u2))
	must(pool.QueryRow(ctx, `insert into groups (name) values ($1) returning id::text`, "g-"+tag).Scan(&g))
	_, err = pool.Exec(ctx, `insert into group_members (group_id, user_id) values ($1, $2), ($1, $3)`, g, u1, u2)
	must(err)

	launch := func(id, user string) {
		t.Helper()
		s := &store.Session{ID: id, UserID: user, WorkspaceName: "ws-" + tag, State: "starting", Image: "img-" + tag,
			AuthUser: "abc", AuthSecretEnc: []byte("x"), MasterTokenEnc: []byte("x"), OwnerTokenEnc: []byte("x"), Runtime: "runsc", Recording: true, UsagePool: g}
		must(st.CreateSession(ctx, s, 0, false))
		ok, err := st.MarkReady(ctx, id)
		must(err)
		if !ok {
			t.Fatal("not ready")
		}
	}
	s1, s2 := "s1"+tag, "s2"+tag
	launch(s1, u1)
	launch(s2, u2)
	got, err := st.GetSession(ctx, s1)
	must(err)
	if got.Runtime != "runsc" || !got.Recording || got.UsagePool != g {
		t.Fatalf("session fields = %q %v %q", got.Runtime, got.Recording, got.UsagePool)
	}
	// Backdate: s1 ran 2 h, s2 30 min.
	_, err = pool.Exec(ctx, `update session_usage set started_at = now() - interval '2 hours' where session_id=$1`, s1)
	must(err)
	_, err = pool.Exec(ctx, `update session_usage set started_at = now() - interval '30 minutes' where session_id=$1`, s2)
	must(err)

	now := time.Now()
	used, err := st.UsedSeconds(ctx, store.UsagePool{UserID: u1}, []time.Time{now.Add(-time.Hour), now.Add(-3 * time.Hour)})
	must(err)
	if !near(used[0], 3600) || !near(used[1], 7200) {
		t.Errorf("user used = %v", used)
	}
	used, err = st.UsedSeconds(ctx, store.UsagePool{UserID: u1, GroupID: g}, []time.Time{now.Add(-3 * time.Hour)})
	must(err)
	if !near(used[0], 9000) {
		t.Errorf("group used = %v", used)
	}

	// A pool without spans has used nothing (not "since 1970").
	var g2 string
	must(pool.QueryRow(ctx, `insert into groups (name) values ($1) returning id::text`, "g2-"+tag).Scan(&g2))
	used, err = st.UsedSeconds(ctx, store.UsagePool{UserID: u1, GroupID: g2}, []time.Time{now.Add(-time.Hour), time.Unix(0, 0)})
	must(err)
	if used[0] != 0 || used[1] != 0 {
		t.Errorf("empty pool used = %v", used)
	}
	var u3 string
	must(pool.QueryRow(ctx, `insert into users (username, password_hash) values ($1, 'x') returning id`, "c-"+tag).Scan(&u3))
	used, err = st.UsedSeconds(ctx, store.UsagePool{UserID: u3}, []time.Time{time.Unix(0, 0)})
	must(err)
	if used[0] != 0 {
		t.Errorf("new user used = %v", used)
	}

	// Pausing closes the span, resuming opens a new one.
	ok, err := st.SetPaused(ctx, s1, true)
	must(err)
	if !ok {
		t.Fatal("pause")
	}
	var open int
	must(pool.QueryRow(ctx, `select count(*) from session_usage where session_id=$1 and ended_at is null`, s1).Scan(&open))
	if open != 0 {
		t.Errorf("open spans after pause = %d", open)
	}
	_, err = st.SetPaused(ctx, s1, false)
	must(err)
	var spans int
	must(pool.QueryRow(ctx, `select count(*) from session_usage where session_id=$1`, s1).Scan(&spans))
	if spans != 2 {
		t.Errorf("spans after resume = %d", spans)
	}
	must(st.SyncAllUsage(ctx))

	paris, err := time.LoadLocation("Europe/Paris")
	must(err)
	from, to := now.Add(-24*time.Hour), now.Add(time.Hour)
	totals := map[string]int64{}
	for _, by := range []string{"user", "workspace", "image", "group", "day"} {
		rows, err := st.UsageReport(ctx, from, to, by, paris)
		if err != nil {
			t.Fatalf("report %s: %v", by, err)
		}
		for _, r := range rows {
			totals[by] += r.Seconds
		}
		if len(rows) == 0 {
			t.Errorf("report %s is empty", by)
		}
	}
	// Other tests may share the database: compare only what is ours.
	rows, err := st.UsageReport(ctx, from, to, "image", paris)
	must(err)
	for _, r := range rows {
		if r.Key == "img-"+tag && (!near(r.Seconds, 9000) || r.Sessions != 2 || r.Users != 2) {
			t.Errorf("image row = %+v", r)
		}
	}
	if totals["day"] != totals["user"] || totals["workspace"] != totals["user"] {
		t.Errorf("totals differ: %v", totals)
	}
	sp, err := st.UsageSpans(ctx, from, to, 1000)
	must(err)
	if len(sp) < 3 {
		t.Errorf("spans = %d", len(sp))
	}

	// Recordings: sequence numbers, lifecycle, filters, expiry.
	r1 := &store.Recording{SessionID: s1, UserID: &u1, Username: "a-" + tag, WorkspaceName: "ws-" + tag, Storage: "local"}
	r2 := *r1
	must(st.CreateRecording(ctx, r1))
	must(st.CreateRecording(ctx, &r2))
	if r1.Seq != 1 || r2.Seq != 2 {
		t.Errorf("seq = %d, %d", r1.Seq, r2.Seq)
	}
	openRecs, err := st.OpenRecordings(ctx)
	must(err)
	if countOf(openRecs, s1) != 2 {
		t.Errorf("open recordings = %d", countOf(openRecs, s1))
	}
	must(st.FinishRecording(ctx, r1.ID, store.RecordingStats{EndedAt: now, DurationMS: 5000, Frames: 50, SizeBytes: 10, Width: 1280, Height: 720}))
	past := now.Add(-time.Minute)
	must(st.RecordingStored(ctx, r1.ID, "local", "k/"+tag+".mp4", 1234, &past))
	must(st.RecordingFailed(ctx, r2.ID, "boom"))
	rec, err := st.GetRecording(ctx, r1.ID)
	must(err)
	if rec.Status != store.RecAvailable || rec.SizeBytes != 1234 || rec.Width != 1280 || rec.ObjectKey != "k/"+tag+".mp4" {
		t.Errorf("stored = %+v", rec)
	}
	exp, err := st.ExpiredRecordings(ctx, now, 100)
	must(err)
	if countOf(exp, s1) != 1 {
		t.Errorf("expired = %d", countOf(exp, s1))
	}
	list, total, err := st.ListRecordings(ctx, store.RecordingFilter{SessionID: s1, Limit: 10})
	must(err)
	if total != 2 || len(list) != 2 {
		t.Errorf("list = %d/%d", len(list), total)
	}
	list, total, err = st.ListRecordings(ctx, store.RecordingFilter{UserID: u1, Status: store.RecFailed, Query: "a-" + tag,
		From: &from, To: &to, Limit: 10})
	must(err)
	if total != 1 || list[0].ID != r2.ID {
		t.Errorf("filtered list = %d", total)
	}
	must(st.MarkRecordingDeleted(ctx, r1.ID))
	exp, err = st.ExpiredRecordings(ctx, now, 100)
	must(err)
	if countOf(exp, s1) != 0 {
		t.Errorf("deleted recording still expires")
	}

	m, err := st.Metrics(ctx)
	must(err)
	if m.SessionsByState["ready"] < 2 || m.Users < 2 || m.UsageSeconds < 9000 || m.RecordingsByState["failed"] < 1 {
		t.Errorf("metrics = %+v", m)
	}

	// Leave no running session (or open span) for the next test run.
	defer func() { _ = st.MarkTerminated(context.Background(), s1, "test") }()
	must(st.MarkTerminated(ctx, s2, "test"))
	must(pool.QueryRow(ctx, `select count(*) from session_usage where session_id=$1 and ended_at is null`, s2).Scan(&open))
	if open != 0 {
		t.Errorf("terminated session has an open span")
	}
}

func near(v, want int64) bool { return v >= want-5 && v <= want+5 }

func countOf(rs []*store.Recording, session string) int {
	n := 0
	for _, r := range rs {
		if r.SessionID == session {
			n++
		}
	}
	return n
}
