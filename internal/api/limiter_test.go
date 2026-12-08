package api

import (
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	l := newLimiter(3, time.Minute)
	for i := 0; i < 3; i++ {
		if !l.allow("a") {
			t.Fatalf("attempt %d refused", i+1)
		}
	}
	if l.allow("a") {
		t.Fatal("4th attempt within the window allowed")
	}
	if !l.allow("b") {
		t.Fatal("keys must be independent")
	}
	l.refund("a")
	if !l.allow("a") {
		t.Fatal("a refunded slot must be usable again")
	}
	if l.allow("a") {
		t.Fatal("refund must give back exactly one slot")
	}
	l.refund("unknown") // no-op

	// Successful logins refund their slot: any number of them fit.
	ok := newLimiter(2, time.Minute)
	for i := 0; i < 10; i++ {
		if !ok.allow("ip") {
			t.Fatalf("successful login %d refused", i+1)
		}
		ok.refund("ip")
	}

	// Old attempts leave the window.
	old := newLimiter(1, time.Minute)
	old.hits["x"] = []time.Time{time.Now().Add(-2 * time.Minute)}
	if !old.allow("x") {
		t.Fatal("attempt outside the window still counted")
	}
}
