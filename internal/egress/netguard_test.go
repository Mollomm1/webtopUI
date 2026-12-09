package egress

import (
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func TestSafeSearchHost(t *testing.T) {
	for in, want := range map[string]string{
		"www.google.com":             "forcesafesearch.google.com",
		"google.com":                 "forcesafesearch.google.com",
		"www.google.co.uk":           "forcesafesearch.google.com",
		"www.google.com.br":          "forcesafesearch.google.com",
		"google.de":                  "forcesafesearch.google.com",
		"mail.google.com":            "",
		"forcesafesearch.google.com": "",
		"www.youtube.com":            "restrict.youtube.com",
		"m.youtube.com":              "restrict.youtube.com",
		"youtubei.googleapis.com":    "restrict.youtube.com",
		"www.bing.com":               "strict.bing.com",
		"duckduckgo.com":             "safe.duckduckgo.com",
		"example.com":                "",
		"notgoogle.com":              "",
	} {
		if got := SafeSearchHost(in); got != want {
			t.Errorf("SafeSearchHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNetGuard(t *testing.T) {
	g := netGuard{
		blocked: prefixes("172.30.0.0/16"),
		allowed: prefixes("10.20.0.0/16"),
	}
	extra := prefixes("192.168.5.0/24")
	ok := []string{"1.1.1.1", "8.8.8.8", "2606:4700::1111", "10.20.3.4", "192.168.5.9", "::ffff:1.1.1.1",
		"64:ff9b::808:808"}
	bad := map[string]string{
		"127.0.0.1":        "loopback",
		"::1":              "loopback",
		"::ffff:127.0.0.1": "loopback",
		"0.0.0.0":          "unspecified",
		"::":               "unspecified",
		"169.254.169.254":  "link-local",
		"fe80::1":          "link-local",
		"224.0.0.1":        "multicast",
		"ff02::1":          "multicast",
		"255.255.255.255":  "broadcast",
		"10.0.0.1":         "private network",
		"172.16.0.1":       "private network",
		"192.168.1.1":      "private network",
		"100.64.0.1":       "private network",
		"fd00::1":          "private network",
		"172.30.1.1":       "blocked network",
		"240.0.0.1":        "reserved",
		"64:ff9b::a00:1":   "private network", // NAT64 of 10.0.0.1
		"64:ff9b::7f00:1":  "loopback",        // NAT64 of 127.0.0.1
		"64:ff9b:1::1":     "reserved",
		"0.1.2.3":          "reserved",
	}
	for _, s := range ok {
		if err := g.check(netip.MustParseAddr(s), extra); err != nil {
			t.Errorf("%s refused: %v", s, err)
		}
	}
	for s, why := range bad {
		err := g.check(netip.MustParseAddr(s), extra)
		var fe *ForbiddenError
		if !errors.As(err, &fe) || fe.Why != why {
			t.Errorf("%s: %v, want %q", s, err, why)
		}
	}
	// Special-use ranges are refused unless an allowed network names them.
	if err := g.check(netip.MustParseAddr("198.18.77.2"), extra); err == nil {
		t.Error("198.18.77.2 (benchmarking) allowed by default")
	}
	g3 := netGuard{allowed: prefixes("198.18.77.0/24")}
	if err := g3.check(netip.MustParseAddr("198.18.77.2"), nil); err != nil {
		t.Errorf("allowed special-use range refused: %v", err)
	}
	if err := g3.check(netip.MustParseAddr("198.18.78.2"), nil); err == nil {
		t.Error("special-use address outside the allowed range accepted")
	}
	if err := (&netGuard{allowed: prefixes("240.0.0.0/4")}).check(netip.MustParseAddr("240.0.0.1"), nil); err == nil {
		t.Error("reserved 240/4 must stay refused")
	}
	// Blocked wins over allowed networks.
	g2 := netGuard{blocked: prefixes("10.20.1.0/24"), allowed: prefixes("10.20.0.0/16")}
	if g2.check(netip.MustParseAddr("10.20.1.5"), nil) == nil {
		t.Error("blocked network must win over allowed networks")
	}
}

func TestEventLimiter(t *testing.T) {
	l := newEventLimiter()
	now := time.Unix(1000, 0)
	l.now = func() time.Time { return now }
	if !l.allow("s1", "b", "a.com", time.Minute) || l.allow("s1", "b", "a.com", time.Minute) {
		t.Fatal("per host limit")
	}
	if !l.allow("s1", "b", "b.com", time.Minute) || !l.allow("s2", "b", "a.com", time.Minute) {
		t.Fatal("other hosts and sessions are independent")
	}
	now = now.Add(61 * time.Second)
	if !l.allow("s1", "b", "a.com", time.Minute) {
		t.Fatal("allowed again after the interval")
	}
	n := 0
	for i := 0; i < 500; i++ {
		if l.allow("s3", "b", string(rune('a'+i%26))+".x"+string(rune(i)), time.Minute) {
			n++
		}
	}
	if n != maxEventsPerMinute {
		t.Fatalf("per session cap: %d events, want %d", n, maxEventsPerMinute)
	}
}

func TestCatCache(t *testing.T) {
	c := newCatCache(3, time.Minute)
	now := time.Unix(0, 0)
	c.now = func() time.Time { return now }
	calls := 0
	look := c.lookup(func(_ context.Context, d []string) (map[string][]string, error) {
		calls++
		out := map[string][]string{}
		for _, x := range d {
			if x == "bad.com" {
				out[x] = []string{"malware"}
			}
		}
		return out, nil
	})
	ctx := context.Background()
	m, _ := look(ctx, []string{"bad.com", "com"})
	if calls != 1 || len(m["bad.com"]) != 1 {
		t.Fatalf("first lookup: %v calls %d", m, calls)
	}
	m, _ = look(ctx, []string{"bad.com", "com"})
	if calls != 1 || len(m["bad.com"]) != 1 {
		t.Fatalf("cached lookup (negative results too): %v calls %d", m, calls)
	}
	now = now.Add(2 * time.Minute)
	look(ctx, []string{"bad.com"})
	if calls != 2 {
		t.Fatal("expired entries are fetched again")
	}
	look(ctx, []string{"a", "b", "c", "d"})
	if c.len() != 3 {
		t.Fatalf("LRU bound: %d entries", c.len())
	}
	c.purge()
	if c.len() != 0 {
		t.Fatal("purge")
	}
}
