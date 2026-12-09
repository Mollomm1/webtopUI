package egress

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"webtopui/internal/store"
)

func TestNormalizeHost(t *testing.T) {
	for in, want := range map[string]string{
		"Example.COM":      "example.com",
		"example.com.":     "example.com",
		"bücher.de":        "xn--bcher-kva.de",
		"BÜCHER.de":        "xn--bcher-kva.de",
		"[::1]":            "::1",
		"10.1.2.3":         "10.1.2.3",
		"::ffff:10.1.2.3":  "10.1.2.3",
		"my_site.blog.com": "my_site.blog.com",
		"intranet":         "intranet",
	} {
		got, err := NormalizeHost(in)
		if err != nil || got != want {
			t.Errorf("NormalizeHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "a..b", "-a.com", "a-.com", "exa mple.com", "a/b", "fe80::1%eth0",
		string(make([]byte, 300))} {
		if got, err := NormalizeHost(bad); err == nil {
			t.Errorf("NormalizeHost(%q) = %q, want an error", bad, got)
		}
	}
}

func TestNormalizeRule(t *testing.T) {
	for in, want := range map[string]string{
		"example.com":                       "example.com",
		"  *.Example.com ":                  "example.com",
		".example.com":                      "example.com",
		"https://www.Example.com:8443/docs": "www.example.com/docs",
		"http://example.com/":               "example.com",
		"example.com/a/b?x=1#frag":          "example.com/a/b",
		"example.com/docs*":                 "example.com/docs",
		"user:pw@example.com":               "example.com",
		"example.com:443":                   "example.com",
		"[2001:db8::1]:443":                 "2001:db8::1",
		"2001:db8::1":                       "2001:db8::1",
		"münchen.de/Path":                   "xn--mnchen-3ya.de/Path",
		"10.0.0.1":                          "10.0.0.1",
	} {
		got, err := NormalizeRule(in, true)
		if err != nil || got != want {
			t.Errorf("NormalizeRule(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"*", "ex*ample.com", "a.*.com", "", "exa mple.com", "example.com/a b"} {
		if got, err := NormalizeRule(bad, true); err == nil {
			t.Errorf("NormalizeRule(%q) = %q, want an error", bad, got)
		}
	}
	if _, err := NormalizeRule("example.com/docs", false); err == nil {
		t.Error("a path must be refused where paths are not allowed")
	}
	got, err := NormalizeRules([]string{"a.com", "", "A.com", "*.a.com", "b.com/x"}, true)
	if err != nil || !reflect.DeepEqual(got, []string{"a.com", "b.com/x"}) {
		t.Errorf("NormalizeRules = %v, %v", got, err)
	}
	if _, err := NormalizeRules([]string{"ok.com", "bad host"}, true); err == nil || err.Error() == "" {
		t.Error("NormalizeRules must name the bad entry")
	}
}

func TestNormalizeNetworks(t *testing.T) {
	got, err := NormalizeNetworks([]string{"10.1.2.3/16", "192.168.1.5", " fd00::1/8 ", "10.1.0.0/16"})
	want := []string{"10.1.0.0/16", "192.168.1.5/32", "fd00::/8"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("NormalizeNetworks = %v, %v; want %v", got, err, want)
	}
	if _, err := NormalizeNetworks([]string{"10.0.0.0/33"}); err == nil {
		t.Error("bad CIDR accepted")
	}
	if _, err := NormalizeNetworks([]string{"intranet"}); err == nil {
		t.Error("name accepted as CIDR")
	}
}

func TestNormalizeCategoryDomain(t *testing.T) {
	for in, want := range map[string]string{
		"Example.com":        "example.com",
		"example.com\r":      "example.com",
		"*.example.com":      "example.com",
		"example.com # note": "example.com",
		"1.2.3.4":            "1.2.3.4",
		"bücher.de":          "xn--bcher-kva.de",
	} {
		got, ok := NormalizeCategoryDomain(in)
		if !ok || got != want {
			t.Errorf("NormalizeCategoryDomain(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, skip := range []string{"", "  ", "# comment", "bad..host", "a b"} {
		if got, ok := NormalizeCategoryDomain(skip); ok && skip != "a b" {
			t.Errorf("NormalizeCategoryDomain(%q) = %q, want skipped", skip, got)
		}
	}
}

func TestSuffixes(t *testing.T) {
	if got := suffixes("a.b.example.com"); !reflect.DeepEqual(got, []string{"a.b.example.com", "b.example.com", "example.com", "com"}) {
		t.Errorf("suffixes = %v", got)
	}
	if got := suffixes("10.0.0.1"); !reflect.DeepEqual(got, []string{"10.0.0.1"}) {
		t.Errorf("suffixes(ip) = %v", got)
	}
}

// fakeCategories is a CategoryLookup over a fixed table.
func fakeCategories(table map[string][]string) CategoryLookup {
	return func(_ context.Context, domains []string) (map[string][]string, error) {
		out := map[string][]string{}
		for _, d := range domains {
			if c, ok := table[d]; ok {
				out[d] = c
			}
		}
		return out, nil
	}
}

func TestDecide(t *testing.T) {
	ctx := context.Background()
	cats := fakeCategories(map[string][]string{
		"casino.example":  {"gambling"},
		"games.example":   {"games", "gambling"},
		"news.example":    {"press"},
		"allowed.example": {"gambling"},
	})
	p := Compile(&store.WebFilter{
		DefaultAction: "allow",
		AllowDomains:  []string{"allowed.example", "docs.blocked.example", "wiki.example/public"},
		DenyDomains:   []string{"blocked.example", "wiki.example", "10.9.8.7", "site.example/private"},
		Categories:    []string{"gambling"},
	})
	cases := []struct {
		host, path string
		pathKnown  bool
		action     string
		reason     string
		rule       string
	}{
		{"allowed.example", "/", true, "allow", ReasonAllowList, "allowed.example"},           // allow wins over category
		{"www.allowed.example", "/", true, "allow", ReasonAllowList, "allowed.example"},       // subdomain
		{"blocked.example", "/", true, "deny", ReasonDenyList, "blocked.example"},             // deny
		{"a.blocked.example", "/", true, "deny", ReasonDenyList, "blocked.example"},           // deny subdomain
		{"docs.blocked.example", "/", true, "allow", ReasonAllowList, "docs.blocked.example"}, // allow beats deny
		{"notblocked.example", "/", true, "allow", ReasonDefault, ""},                         // no suffix confusion
		{"casino.example", "/", true, "deny", ReasonCategory, "gambling"},
		{"www.casino.example", "/", true, "deny", ReasonCategory, "gambling"}, // parent domain category
		{"news.example", "/", true, "allow", ReasonDefault, ""},
		{"wiki.example", "/public/x", true, "allow", ReasonAllowList, "wiki.example/public"},
		{"wiki.example", "/other", true, "deny", ReasonDenyList, "wiki.example"},
		{"wiki.example", "", false, "deny", ReasonDenyList, "wiki.example"}, // path unknown: path rules skipped
		{"site.example", "/private/a", true, "deny", ReasonDenyList, "site.example/private"},
		{"site.example", "", false, "allow", ReasonDefault, ""},
		{"10.9.8.7", "/", true, "deny", ReasonDenyList, "10.9.8.7"},
		{"10.9.8.8", "/", true, "allow", ReasonDefault, ""},
	}
	for _, c := range cases {
		d := p.Decide(ctx, c.host, c.path, c.pathKnown, cats, false)
		if d.Action != c.action || d.Reason != c.reason || d.Rule != c.rule {
			t.Errorf("%s%s (known %v) = %s/%s/%q; want %s/%s/%q", c.host, c.path, c.pathKnown,
				d.Action, d.Reason, d.Rule, c.action, c.reason, c.rule)
		}
	}
	d := p.Decide(ctx, "games.example", "/", true, cats, false)
	if !reflect.DeepEqual(d.Categories, []string{"gambling", "games"}) {
		t.Errorf("categories = %v", d.Categories)
	}

	deny := Compile(&store.WebFilter{DefaultAction: "deny", AllowDomains: []string{"ok.example", "part.example/yes"}})
	if d := deny.Decide(ctx, "other.example", "/", true, cats, false); d.Action != "deny" || d.Reason != ReasonDefault {
		t.Errorf("default deny: %+v", d)
	}
	if d := deny.Decide(ctx, "sub.ok.example", "/", true, cats, false); d.Action != "allow" {
		t.Errorf("allow under default deny: %+v", d)
	}
	if d := deny.Decide(ctx, "part.example", "/yes/1", true, cats, false); d.Action != "allow" {
		t.Errorf("path allow under default deny: %+v", d)
	}
	if d := deny.Decide(ctx, "part.example", "", false, cats, false); d.Action != "deny" {
		t.Errorf("a path rule must not allow a whole host when the path is unknown: %+v", d)
	}
	if _, blocked := deny.BlocksHost(ctx, "part.example", cats); blocked {
		t.Error("DNS must not block a host that has an allowed path")
	}
	if _, blocked := deny.BlocksHost(ctx, "other.example", cats); !blocked {
		t.Error("DNS must block a host default deny blocks")
	}
	if _, blocked := p.BlocksHost(ctx, "site.example", cats); blocked {
		t.Error("a path deny rule must not block the host in DNS")
	}

	// IP literals: no category lookups.
	called := false
	spy := func(context.Context, []string) (map[string][]string, error) { called = true; return nil, nil }
	if d := p.Decide(ctx, "1.2.3.4", "/", true, spy, true); d.Action != "allow" || called {
		t.Errorf("IP: %+v, lookup called %v", d, called)
	}

	// Failed category lookups block when the policy blocks categories.
	failing := func(context.Context, []string) (map[string][]string, error) { return nil, errors.New("db down") }
	if d := p.Decide(ctx, "anything.example", "/", true, failing, false); d.Action != "deny" || d.Reason != ReasonCategory {
		t.Errorf("fail closed: %+v", d)
	}
	if d := p.Decide(ctx, "allowed.example", "/", true, failing, false); d.Action != "allow" {
		t.Errorf("allow list still applies when lookups fail: %+v", d)
	}
	noCats := Compile(&store.WebFilter{DefaultAction: "allow"})
	called = false
	if d := noCats.Decide(ctx, "x.example", "/", true, spy, false); d.Action != "allow" || called {
		t.Errorf("no category lookup needed: %+v %v", d, called)
	}

	// Safe search host is reported.
	ss := Compile(&store.WebFilter{DefaultAction: "allow", SafeSearch: true})
	if d := ss.Decide(ctx, "www.google.co.uk", "/search", true, nil, false); d.SafeSearchHost == nil ||
		*d.SafeSearchHost != "forcesafesearch.google.com" {
		t.Errorf("safe search: %+v", d)
	}
	if d := p.Decide(ctx, "www.google.com", "/", true, cats, false); d.SafeSearchHost != nil {
		t.Errorf("no safe search without the setting: %+v", d)
	}
}

func TestBypass(t *testing.T) {
	p := Compile(&store.WebFilter{TLSBypassDomains: []string{"bank.example"}})
	if !p.Bypass("www.bank.example") || !p.Bypass("bank.example") || p.Bypass("notbank.example") {
		t.Error("bypass matching")
	}
}

func TestParseTarget(t *testing.T) {
	for in, want := range map[string][2]string{
		"example.com":                      {"example.com", "/"},
		"https://WWW.Example.com:8443/a?b": {"www.example.com", "/a"},
		"example.com/docs":                 {"example.com", "/docs"},
		"http://[::1]/x":                   {"::1", "/x"},
	} {
		h, p, err := ParseTarget(in)
		if err != nil || h != want[0] || p != want[1] {
			t.Errorf("ParseTarget(%q) = %q %q %v", in, h, p, err)
		}
	}
	for _, bad := range []string{"", "http://", "exa mple.com"} {
		if _, _, err := ParseTarget(bad); err == nil {
			t.Errorf("ParseTarget(%q) accepted", bad)
		}
	}
}

func TestTestPolicy(t *testing.T) {
	f := &store.WebFilter{DefaultAction: "allow", Categories: []string{}}
	d, err := TestPolicy(context.Background(), f, "https://news.example/x", fakeCategories(map[string][]string{"news.example": {"press"}}))
	if err != nil || d.Action != "allow" || !reflect.DeepEqual(d.Categories, []string{"press"}) {
		t.Errorf("TestPolicy = %+v, %v (categories are reported even when not blocked)", d, err)
	}
}
