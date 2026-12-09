package store

import (
	"context"
	"errors"
	"os"
	"reflect"
	"testing"
	"time"

	"webtopui/internal/db"
)

// testStore connects to WEBTOPUI_TEST_DATABASE_URL (a throwaway database:
// tests delete rows) and applies the migrations; without it the test is
// skipped:
//
//	docker run -d --name pg -e POSTGRES_PASSWORD=x -p 127.0.0.1:5439:5432 postgres:17-alpine
//	WEBTOPUI_TEST_DATABASE_URL=postgres://postgres:x@127.0.0.1:5439/postgres?sslmode=disable go test ./internal/store/
func testStore(t *testing.T) *Store {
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
	return New(pool)
}

func TestWebFilters(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	for _, q := range []string{`delete from sessions`, `delete from web_filter_policies`, `delete from system_settings where key='web_filter'`,
		`delete from groups where name like 'wf-test%'`, `delete from workspaces where name like 'wf-test%'`, `delete from users where username='wf-test'`} {
		if _, err := s.pool.Exec(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	f, err := s.CreateWebFilter(ctx, &WebFilter{Name: "Kids", DefaultAction: "deny", AllowDomains: []string{"example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	if f.ID == "" || f.DenyDomains == nil || f.Categories == nil || !reflect.DeepEqual(f.AllowDomains, []string{"example.com"}) {
		t.Fatalf("created %+v", f)
	}
	if _, err := s.CreateWebFilter(ctx, &WebFilter{Name: "KIDS", DefaultAction: "allow"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate name: %v", err)
	}
	f.SafeSearch, f.Categories = true, []string{"adult"}
	g, err := s.UpdateWebFilter(ctx, f)
	if err != nil || !g.SafeSearch || !reflect.DeepEqual(g.Categories, []string{"adult"}) || !g.UpdatedAt.After(f.CreatedAt.Add(-time.Second)) {
		t.Fatalf("update: %+v %v", g, err)
	}
	if _, err := s.UpdateWebFilter(ctx, &WebFilter{ID: "00000000-0000-0000-0000-000000000000", Name: "x", DefaultAction: "allow"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing: %v", err)
	}
	if _, err := s.GetWebFilter(ctx, "not-a-uuid"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad id: %v", err)
	}
	list, err := s.ListWebFilters(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}

	inUse := func() bool {
		t.Helper()
		u, err := s.WebFilterInUse(ctx, f.ID)
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	if inUse() {
		t.Fatal("unused filter reported in use")
	}
	steps := []struct{ use, undo string }{
		{`insert into system_settings (key, value) values ('web_filter', to_jsonb($1::text))`, `delete from system_settings where key='web_filter'`},
		{`insert into groups (name, settings) values ('wf-test', jsonb_build_object('web_filter', $1::text))`, `delete from groups where name='wf-test'`},
		{`insert into workspaces (name, image, settings) values ('wf-test', 'x', jsonb_build_object('web_filter', $1::text))`, `delete from workspaces where name='wf-test'`},
	}
	for _, st := range steps {
		if _, err := s.pool.Exec(ctx, st.use, f.ID); err != nil {
			t.Fatal(err)
		}
		if !inUse() {
			t.Fatalf("not in use after %s", st.use)
		}
		if _, err := s.pool.Exec(ctx, st.undo); err != nil {
			t.Fatal(err)
		}
	}
	var uid string
	if err := s.pool.QueryRow(ctx, `insert into users (username, password_hash) values ('wf-test', '') returning id`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `insert into sessions (id, user_id, workspace_name, state, image, auth_user, auth_secret_enc,
		resolved_policy, web_filter_id) values ('wf-sess', $1, 'w', 'ready', 'x', 'u', '\x00', '{}', $2)`, uid, f.ID); err != nil {
		t.Fatal(err)
	}
	if !inUse() {
		t.Fatal("a running session uses it")
	}
	if _, err := s.pool.Exec(ctx, `update sessions set state='terminated' where id='wf-sess'`); err != nil {
		t.Fatal(err)
	}
	if inUse() {
		t.Fatal("terminated sessions do not count")
	}
	if err := s.DeleteWebFilter(ctx, f.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWebFilter(ctx, f.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
	_, _ = s.pool.Exec(ctx, `delete from users where id=$1`, uid)
}

func TestWebCategories(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	if _, err := s.pool.Exec(ctx, `delete from web_categories`); err != nil {
		t.Fatal(err)
	}
	c, err := s.PutCustomWebCategory(ctx, &WebCategory{Name: "work", Label: "Work"}, []string{"a.example", "b.example"})
	if err != nil || c.Source != CategoryCustom || c.DomainCount != 2 || c.Label != "Work" {
		t.Fatalf("put: %+v %v", c, err)
	}
	if c, err = s.PutCustomWebCategory(ctx, &WebCategory{Name: "work", Label: "Work 2"}, []string{"c.example"}); err != nil || c.DomainCount != 1 {
		t.Fatalf("replace: %+v %v", c, err)
	}

	rows := []CategoryRow{{"x.example", "adult"}, {"y.example", "adult"}, {"x.example", "adult"}, {"g.example", "games"},
		{"w.example", "work"}}
	i := 0
	next := func() (CategoryRow, bool, error) {
		if i >= len(rows) {
			return CategoryRow{}, false, nil
		}
		i++
		return rows[i-1], true, nil
	}
	res, err := s.ReplaceListCategories(ctx, nil, map[string]CategoryInfo{"adult": {Label: "Adult content"}}, next)
	if err != nil {
		t.Fatal(err)
	}
	if res.Categories != 2 || res.Domains != 3 || !reflect.DeepEqual(res.Skipped, []string{"work"}) {
		t.Fatalf("import: %+v", res)
	}
	cats, err := s.ListWebCategories(ctx)
	if err != nil || len(cats) != 3 {
		t.Fatalf("list: %v %v", cats, err)
	}
	adult, domains, err := s.GetWebCategory(ctx, "adult", "", 10)
	if err != nil || adult.Label != "Adult content" || adult.Source != CategoryList || adult.DomainCount != 2 ||
		!reflect.DeepEqual(domains, []string{"x.example", "y.example"}) {
		t.Fatalf("get: %+v %v %v", adult, domains, err)
	}
	if _, d, _ := s.GetWebCategory(ctx, "adult", "Y.EX", 10); !reflect.DeepEqual(d, []string{"y.example"}) {
		t.Fatalf("q filter: %v", d)
	}
	if _, d, _ := s.GetWebCategory(ctx, "work", "", 10); !reflect.DeepEqual(d, []string{"c.example"}) {
		t.Fatalf("custom category kept: %v", d)
	}
	if _, err := s.PutCustomWebCategory(ctx, &WebCategory{Name: "adult"}, nil); !errors.Is(err, ErrListCategory) {
		t.Fatalf("editing a list category: %v", err)
	}
	m, err := s.CategoriesOf(ctx, []string{"x.example", "c.example", "nope.example"})
	if err != nil || !reflect.DeepEqual(m, map[string][]string{"x.example": {"adult"}, "c.example": {"work"}}) {
		t.Fatalf("CategoriesOf: %v %v", m, err)
	}
	missing, err := s.MissingWebCategories(ctx, []string{"adult", "zzz", "work"})
	if err != nil || !reflect.DeepEqual(missing, []string{"zzz"}) {
		t.Fatalf("missing: %v %v", missing, err)
	}

	// A partial import replaces only the named categories.
	rows, i = []CategoryRow{{"z.example", "games"}}, 0
	if res, err = s.ReplaceListCategories(ctx, []string{"games"}, nil, next); err != nil || res.Categories != 1 {
		t.Fatalf("partial: %+v %v", res, err)
	}
	if _, d, _ := s.GetWebCategory(ctx, "adult", "", 10); len(d) != 2 {
		t.Fatal("partial import touched another category")
	}
	if _, d, _ := s.GetWebCategory(ctx, "games", "", 10); !reflect.DeepEqual(d, []string{"z.example"}) {
		t.Fatalf("games: %v", d)
	}
	// A full import drops list categories missing from it.
	rows, i = []CategoryRow{{"q.example", "malware"}}, 0
	if _, err = s.ReplaceListCategories(ctx, nil, nil, next); err != nil {
		t.Fatal(err)
	}
	cats, _ = s.ListWebCategories(ctx)
	var names []string
	for _, c := range cats {
		names = append(names, c.Name)
	}
	if !reflect.DeepEqual(names, []string{"malware", "work"}) {
		t.Fatalf("after full import: %v", names)
	}
	// A failing source rolls everything back.
	rows, i = []CategoryRow{{"r.example", "phishing"}}, 0
	boom := func() (CategoryRow, bool, error) {
		if i == 0 {
			i++
			return rows[0], true, nil
		}
		return CategoryRow{}, false, errors.New("broken archive")
	}
	if _, err = s.ReplaceListCategories(ctx, nil, nil, boom); err == nil {
		t.Fatal("error not reported")
	}
	if _, _, err := s.GetWebCategory(ctx, "malware", "", 1); err != nil {
		t.Fatal("a failed import must not change anything")
	}
	if err := s.DeleteWebCategory(ctx, "work"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteWebCategory(ctx, "work"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
}
