package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"webtopui/internal/store"
)

func TestConcurrency(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	spans := []store.Span{
		{Start: at(0), End: at(60)},   // whole first hour
		{Start: at(30), End: at(90)},  // second half of hour 1, first half of hour 2
		{Start: at(60), End: at(120)}, // starts when the first ends
		{Start: at(70), End: at(70)},  // empty: ignored
	}
	hour := func(t time.Time) time.Time { return t.Add(time.Hour) }
	pts := concurrency(spans, at(0), at(180), hour)
	if len(pts) != 3 {
		t.Fatalf("points = %+v", pts)
	}
	want := []concurrencyPoint{{T: at(0), Peak: 2, Avg: 1.5}, {T: at(60), Peak: 2, Avg: 1.5}, {T: at(120), Peak: 0, Avg: 0}}
	for i, w := range want {
		if pts[i] != w {
			t.Errorf("point %d = %+v, want %+v", i, pts[i], w)
		}
	}
	// A partial last bucket.
	if pts := concurrency(spans, at(0), at(90), hour); len(pts) != 2 || pts[1].Avg != 2 {
		t.Errorf("partial = %+v", pts)
	}
}

func TestWriteCSVFormulaGuard(t *testing.T) {
	rec := httptest.NewRecorder()
	writeCSV(rec, "x.csv", [][]string{{"name", "hours"}, {"=cmd|' /C calc'!A0", "-1.5"}, {"@SUM(A1)", "+3"}})
	body := rec.Body.String()
	if !strings.Contains(body, "'=cmd") || !strings.Contains(body, "'@SUM") {
		t.Errorf("formulas not neutralized: %q", body)
	}
	if !strings.Contains(body, ",-1.5\n") || !strings.Contains(body, ",+3\n") {
		t.Errorf("numbers changed: %q", body)
	}
	if rec.Header().Get("Content-Type") != "text/csv; charset=utf-8" {
		t.Error("content type")
	}
}
