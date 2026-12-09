package runtime

import (
	"net/netip"
	"testing"
)

func TestNextFreeSubnet(t *testing.T) {
	pool := netip.MustParsePrefix("10.213.0.0/16")
	used := []netip.Prefix{
		netip.MustParsePrefix("10.213.0.0/28"),
		netip.MustParsePrefix("10.213.0.32/27"), // covers .32-.63
		netip.MustParsePrefix("172.17.0.0/16"),
	}
	got, ok := nextFreeSubnet(pool, 28, used)
	if !ok || got.String() != "10.213.0.16/28" {
		t.Fatalf("got %v %v", got, ok)
	}
	used = append(used, got)
	got, _ = nextFreeSubnet(pool, 28, used)
	if got.String() != "10.213.0.64/28" {
		t.Fatalf("got %v", got)
	}
	// A pool fully covered by an existing network is exhausted.
	if _, ok := nextFreeSubnet(netip.MustParsePrefix("10.9.0.0/24"), 28, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}); ok {
		t.Fatal("expected exhaustion")
	}
}

func TestNormalizeRepo(t *testing.T) {
	for _, r := range []string{"postgres", "library/postgres", "docker.io/library/postgres", "index.docker.io/library/postgres"} {
		if normalizeRepo(r) != "postgres" {
			t.Errorf("%s -> %s", r, normalizeRepo(r))
		}
	}
	if normalizeRepo("lscr.io/linuxserver/webtop") != "lscr.io/linuxserver/webtop" {
		t.Error("lscr changed")
	}
}

func TestManagerIP(t *testing.T) {
	for in, want := range map[string]string{
		"10.213.0.0/28":  "10.213.0.14",
		"10.213.0.16/28": "10.213.0.30",
		"10.213.4.0/24":  "10.213.4.254",
		"10.213.0.8/29":  "10.213.0.14",
	} {
		got, ok := ManagerIP(netip.MustParsePrefix(in))
		if !ok || got.String() != want {
			t.Errorf("ManagerIP(%s) = %v %v, want %s", in, got, ok, want)
		}
	}
	if _, ok := ManagerIP(netip.MustParsePrefix("10.0.0.0/30")); ok {
		t.Error("a /30 has no room for a fixed manager address")
	}
}
