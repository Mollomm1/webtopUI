package egress

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"webtopui/internal/db"
	"webtopui/internal/store"
)

// TestImportArchiveIntoDB imports a real category archive into a throwaway
// database and reports the time and table sizes (ADR 0018). Skipped unless
// both are given:
//
//	WEBTOPUI_TEST_DATABASE_URL=postgres://... \
//	WEBTOPUI_TEST_CATEGORY_ARCHIVE=/path/to/blacklists.tar.gz \
//	WEBTOPUI_TEST_CATEGORY_ONLY=adult,gambling (optional) \
//	  go test ./internal/egress/ -run ImportArchiveIntoDB -v -timeout 30m
func TestImportArchiveIntoDB(t *testing.T) {
	url, path := os.Getenv("WEBTOPUI_TEST_DATABASE_URL"), os.Getenv("WEBTOPUI_TEST_CATEGORY_ARCHIVE")
	if url == "" || path == "" {
		t.Skip("WEBTOPUI_TEST_DATABASE_URL and WEBTOPUI_TEST_CATEGORY_ARCHIVE are not set")
	}
	var only []string
	if o := os.Getenv("WEBTOPUI_TEST_CATEGORY_ONLY"); o != "" {
		only = strings.Split(o, ",")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, url, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	st := store.New(pool)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ar, err := newArchiveReader(f, only)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	res, err := st.ReplaceListCategories(ctx, only, categoryInfo, ar.Next)
	if err != nil {
		t.Fatal(err)
	}
	took := time.Since(start)
	var size string
	if err := pool.QueryRow(ctx, `select pg_size_pretty(pg_total_relation_size('web_category_domains'))`).Scan(&size); err != nil {
		t.Fatal(err)
	}
	t.Logf("imported %d categories, %d domains (%d rows read) in %s; web_category_domains: %s",
		res.Categories, res.Domains, ar.n, took.Round(time.Millisecond), size)

	// Lookup speed once imported.
	lookup := st.CategoriesOf
	hosts := []string{"www.example.com", "a.b.c.pornhub.com", "news.ycombinator.com", "facebook.com"}
	start = time.Now()
	const n = 200
	for i := 0; i < n; i++ {
		if _, err := lookup(ctx, suffixes(hosts[i%len(hosts)])); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("uncached lookup: %s per host", (time.Since(start) / n).Round(time.Microsecond))
	m, _ := lookup(ctx, suffixes("www.pornhub.com"))
	t.Logf("categories of www.pornhub.com: %v", m)
}

// TestParseArchive times reading a real archive without a database
// (WEBTOPUI_TEST_CATEGORY_ARCHIVE).
func TestParseArchive(t *testing.T) {
	path := os.Getenv("WEBTOPUI_TEST_CATEGORY_ARCHIVE")
	if path == "" {
		t.Skip("WEBTOPUI_TEST_CATEGORY_ARCHIVE is not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ar, err := newArchiveReader(f, nil)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for {
		_, ok, err := ar.Next()
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
	}
	t.Logf("parsed %d rows of %d categories in %s", ar.n, len(ar.seen), time.Since(start).Round(time.Millisecond))
}
