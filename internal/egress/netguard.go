package egress

import (
	"fmt"
	"net/netip"
	"regexp"
)

// ---- safe search ----

var googleSearchRe = regexp.MustCompile(`^(www\.)?google\.([a-z]{2,3}|co\.[a-z]{2}|com\.[a-z]{2})$`)

var safeHosts = map[string]string{
	"www.youtube.com":          "restrict.youtube.com",
	"youtube.com":              "restrict.youtube.com",
	"m.youtube.com":            "restrict.youtube.com",
	"youtubei.googleapis.com":  "restrict.youtube.com",
	"youtube.googleapis.com":   "restrict.youtube.com",
	"www.youtube-nocookie.com": "restrict.youtube.com",
	"www.bing.com":             "strict.bing.com",
	"bing.com":                 "strict.bing.com",
	"duckduckgo.com":           "safe.duckduckgo.com",
	"www.duckduckgo.com":       "safe.duckduckgo.com",
	"start.duckduckgo.com":     "safe.duckduckgo.com",
}

// SafeSearchHost is the host that forces SafeSearch (or YouTube's restricted
// mode) for host, or "". The safe hosts serve the original sites'
// certificates, so connections to them still verify.
func SafeSearchHost(host string) string {
	if s, ok := safeHosts[host]; ok {
		return s
	}
	if googleSearchRe.MatchString(host) {
		return "forcesafesearch.google.com"
	}
	return ""
}

// ---- address checks ----

var (
	privateNets = prefixes("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "fc00::/7")
	// Never reachable: unspecified "this network", reserved and broadcast,
	// local-use NAT64 and deprecated site-local ranges.
	reservedNets = prefixes("0.0.0.0/8", "240.0.0.0/4", "64:ff9b:1::/48", "fec0::/10")
	// Special-use ranges (IETF protocol assignments, benchmarking,
	// documentation) refused unless an allowed network names them: labs and
	// some VPNs use them.
	specialNets = prefixes("192.0.0.0/24", "198.18.0.0/15", "2001:db8::/32")
	nat64       = netip.MustParsePrefix("64:ff9b::/96")
)

func prefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

func inAny(a netip.Addr, ps []netip.Prefix) bool {
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// netGuard decides which upstream addresses the proxy may connect to.
type netGuard struct {
	blocked []netip.Prefix // never (session pool, manager networks, ...)
	allowed []netip.Prefix // private ranges every session may reach
	// loopback lets tests reach httptest servers.
	loopback bool
}

// ForbiddenError is a refused upstream address.
type ForbiddenError struct {
	Addr netip.Addr
	Why  string
}

func (e *ForbiddenError) Error() string {
	return fmt.Sprintf("connections to %s are not allowed (%s)", e.Addr, e.Why)
}

// check refuses loopback, link-local, multicast, unspecified, reserved and
// blocked addresses, and private (RFC 1918, CGNAT, ULA) and special-use ones
// unless an allowed network (the guard's or extra, from the filter policy)
// has them.
func (g *netGuard) check(a netip.Addr, extra []netip.Prefix) error {
	a = a.Unmap()
	if nat64.Contains(a) {
		// Well-known NAT64 prefix: judge the embedded IPv4 address.
		b := a.As16()
		a = netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	}
	why := ""
	switch {
	case !a.IsValid():
		why = "invalid"
	case a.IsLoopback():
		if g.loopback {
			return nil
		}
		why = "loopback"
	case a.IsUnspecified():
		why = "unspecified"
	case a.IsMulticast():
		why = "multicast"
	case a.IsLinkLocalUnicast():
		why = "link-local"
	case a == netip.AddrFrom4([4]byte{255, 255, 255, 255}):
		why = "broadcast"
	case inAny(a, g.blocked):
		why = "blocked network"
	case inAny(a, reservedNets):
		why = "reserved"
	case inAny(a, specialNets) && !inAny(a, g.allowed) && !inAny(a, extra):
		why = "reserved"
	case inAny(a, privateNets) && !inAny(a, g.allowed) && !inAny(a, extra):
		why = "private network"
	}
	if why == "" {
		return nil
	}
	return &ForbiddenError{Addr: a, Why: why}
}
