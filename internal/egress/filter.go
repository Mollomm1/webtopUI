package egress

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/net/idna"

	"webtopui/internal/store"
)

// Filter decisions.
const (
	ActionAllow = "allow"
	ActionDeny  = "deny"
)

// Reasons name the part of a policy that decided.
const (
	ReasonAllowList = "allow_list"
	ReasonDenyList  = "deny_list"
	ReasonCategory  = "category"
	ReasonDefault   = "default"
)

// CategoryNameRe is the shape of a web category name.
var CategoryNameRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// ---- normalization ----

var errHost = errors.New("not a valid domain or IP address")

var idnaProfile = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.StrictDomainName(false))

// NormalizeHost returns the canonical form of a host name or IP literal:
// lowercase, punycode, no trailing dot; IPv6 without brackets.
func NormalizeHost(h string) (string, error) {
	h = strings.TrimSuffix(strings.TrimSpace(h), ".")
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if h == "" {
		return "", errHost
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if ip.Zone() != "" {
			return "", errHost
		}
		return ip.Unmap().String(), nil
	}
	if !isASCII(h) {
		a, err := idnaProfile.ToASCII(h)
		if err != nil {
			return "", errHost
		}
		h = a
	}
	h = strings.ToLower(h)
	if !validASCIIHost(h) {
		return "", errHost
	}
	return h, nil
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// validASCIIHost accepts letters, digits, '-' and '_' in labels of 1-63
// characters, at most 253 in all. Labels may not start or end with '-'.
func validASCIIHost(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	start := 0
	for i := 0; i <= len(h); i++ {
		if i < len(h) && h[i] != '.' {
			c := h[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c >= 'A' && c <= 'Z') {
				return false
			}
			continue
		}
		n := i - start
		if n == 0 || n > 63 || h[start] == '-' || h[i-1] == '-' {
			return false
		}
		start = i + 1
	}
	return true
}

// NormalizeRule turns what an admin typed into a domain rule: a host (which
// matches itself and its subdomains), optionally followed by a path prefix.
// It accepts URLs ("https://Example.com:8443/docs?x" → "example.com/docs"),
// "*.example.com" and ".example.com" (both → "example.com"), IDNs
// (→ punycode) and IP addresses (which match only themselves). With
// allowPath false a path is an error.
func NormalizeRule(s string, allowPath bool) (string, error) {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	host, path := s, ""
	if i := strings.IndexByte(s, '/'); i >= 0 {
		host, path = s[:i], s[i:]
	}
	if i := strings.LastIndexByte(host, '@'); i >= 0 {
		host = host[i+1:]
	}
	host = strings.TrimPrefix(host, "*.")
	switch {
	case strings.HasPrefix(host, "["): // [v6] or [v6]:port
		if i := strings.IndexByte(host, ']'); i > 0 {
			host = host[1:i]
		}
	case strings.Count(host, ":") == 1: // host:port (more colons: a bare IPv6 address)
		host, _, _ = strings.Cut(host, ":")
	}
	host = strings.TrimPrefix(host, ".")
	if strings.Contains(host, "*") {
		return "", fmt.Errorf("wildcards are only allowed as a leading \"*.\"")
	}
	h, err := NormalizeHost(host)
	if err != nil {
		return "", err
	}
	path = strings.TrimRight(path, "*")
	if path == "/" {
		path = ""
	}
	if path != "" {
		if !allowPath {
			return "", fmt.Errorf("must be a domain without a path")
		}
		if strings.ContainsAny(path, " \t\r\n") {
			return "", fmt.Errorf("the path may not contain spaces")
		}
		if u, err := url.Parse(path); err != nil || u.Path == "" {
			return "", fmt.Errorf("invalid path")
		}
	}
	return h + path, nil
}

// NormalizeRules normalizes and de-duplicates rules (keeping order). The
// error names the first bad entry.
func NormalizeRules(in []string, allowPath bool) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		if strings.TrimSpace(s) == "" {
			continue
		}
		r, err := NormalizeRule(s, allowPath)
		if err != nil {
			return nil, fmt.Errorf("%q: %v", s, err)
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// NormalizeNetworks parses CIDRs (a bare address is a /32 or /128).
func NormalizeNetworks(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return nil, fmt.Errorf("%q: not a CIDR such as 10.1.0.0/16", s)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()).Masked()
		if p.Addr().Is4() && p.Bits() > 32 {
			p = netip.PrefixFrom(p.Addr(), 32)
		}
		if !seen[p.String()] {
			seen[p.String()] = true
			out = append(out, p.String())
		}
	}
	return out, nil
}

// NormalizeCategoryDomain normalizes one line of a category list; ok is
// false for comments, blank lines and entries that are not hosts.
func NormalizeCategoryDomain(line string) (string, bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", false
	}
	if i := strings.IndexAny(line, " \t#"); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(line, "*."), "."), ".")
	if isASCII(line) && validASCIIHost(line) {
		// Fast path for the millions of lines of an import.
		if hasUpper(line) {
			line = strings.ToLower(line)
		}
		return line, true
	}
	h, err := NormalizeHost(line)
	return h, err == nil
}

func hasUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			return true
		}
	}
	return false
}

// ---- compiled policies ----

// ruleSet indexes domain rules by host. Paths ("" = the whole host) are
// sorted longest first.
type ruleSet map[string][]string

func newRuleSet(rules []string) ruleSet {
	rs := ruleSet{}
	for _, r := range rules {
		host, path := r, ""
		if i := strings.IndexByte(r, '/'); i >= 0 {
			host, path = r[:i], r[i:]
		}
		rs[host] = append(rs[host], path)
	}
	for h := range rs {
		sort.Slice(rs[h], func(i, j int) bool { return len(rs[h][i]) > len(rs[h][j]) })
	}
	return rs
}

// suffixes returns host and its parent domains, most specific first. An IP
// address is only itself.
func suffixes(host string) []string {
	if _, err := netip.ParseAddr(host); err == nil {
		return []string{host}
	}
	out := []string{host}
	for i := 0; i < len(host); i++ {
		if host[i] == '.' && i+1 < len(host) {
			out = append(out, host[i+1:])
		}
	}
	return out
}

// match returns the most specific rule matching host (and path, when
// pathKnown; path rules never match otherwise).
func (rs ruleSet) match(host, path string, pathKnown bool) (string, bool) {
	if len(rs) == 0 {
		return "", false
	}
	for _, s := range suffixes(host) {
		for _, p := range rs[s] {
			if p == "" {
				return s, true
			}
			if pathKnown && strings.HasPrefix(path, p) {
				return s + p, true
			}
		}
	}
	return "", false
}

// hasPathRule reports whether a path rule covers host.
func (rs ruleSet) hasPathRule(host string) bool {
	for _, s := range suffixes(host) {
		for _, p := range rs[s] {
			if p != "" {
				return true
			}
		}
	}
	return false
}

// Policy is a compiled web filter policy.
type Policy struct {
	ID           string
	Name         string
	DefaultDeny  bool
	SafeSearch   bool
	InspectTLS   bool
	LogAllowed   bool
	BlockMessage string
	Categories   []string // blocked, sorted
	Networks     []netip.Prefix

	allow, deny, bypass ruleSet
	blocked             map[string]bool
	src                 *store.WebFilter
}

// Compile prepares f for matching. Rules are expected normalized (the API
// stores them so); anything unparsable is ignored.
func Compile(f *store.WebFilter) *Policy {
	p := &Policy{ID: f.ID, Name: f.Name, DefaultDeny: f.DefaultAction == ActionDeny, SafeSearch: f.SafeSearch,
		InspectTLS: f.InspectTLS, LogAllowed: f.LogAllowed, BlockMessage: f.BlockMessage,
		allow: newRuleSet(f.AllowDomains), deny: newRuleSet(f.DenyDomains), bypass: newRuleSet(f.TLSBypassDomains),
		blocked: map[string]bool{}, src: f}
	for _, c := range f.Categories {
		if !p.blocked[c] {
			p.blocked[c] = true
			p.Categories = append(p.Categories, c)
		}
	}
	sort.Strings(p.Categories)
	for _, n := range f.AllowedNetworks {
		if pr, err := netip.ParsePrefix(n); err == nil {
			p.Networks = append(p.Networks, pr.Masked())
		}
	}
	return p
}

// Source is the policy as stored.
func (p *Policy) Source() *store.WebFilter { return p.src }

// Bypass reports whether HTTPS to host is never decrypted.
func (p *Policy) Bypass(host string) bool {
	_, ok := p.bypass.match(host, "", false)
	return ok
}

// Decision is what a policy decides for a host (and path).
type Decision struct {
	Host           string   `json:"host"`
	Action         string   `json:"action"`
	Reason         string   `json:"reason"`
	Rule           string   `json:"rule"`
	Categories     []string `json:"categories"`
	SafeSearchHost *string  `json:"safe_search_host"`
}

// Allowed reports whether the request may go out.
func (d *Decision) Allowed() bool { return d.Action == ActionAllow }

// CategoryLookup returns the categories of domains (exact matches).
type CategoryLookup func(ctx context.Context, domains []string) (map[string][]string, error)

// Decide applies p to host (normalized) and path. Path rules apply only
// when pathKnown (plain HTTP and decrypted HTTPS). Order: allow list (wins),
// deny list, blocked categories (host and its parent domains), default
// action. IP addresses only match rules naming them. Categories are looked
// up when the policy blocks some, or always with allCategories (to report
// them); a failed lookup blocks the request when the policy blocks
// categories (fail closed).
func (p *Policy) Decide(ctx context.Context, host, path string, pathKnown bool, lookup CategoryLookup,
	allCategories bool) Decision {
	d := Decision{Host: host, Categories: []string{}}
	if p.SafeSearch {
		if s := SafeSearchHost(host); s != "" {
			d.SafeSearchHost = &s
		}
	}
	_, isIP := netip.ParseAddr(host)
	isName := isIP != nil
	var lookupErr error
	if isName && lookup != nil && (len(p.blocked) > 0 || allCategories) {
		m, err := lookup(ctx, suffixes(host))
		if err != nil {
			lookupErr = err
		}
		seen := map[string]bool{}
		for _, s := range suffixes(host) {
			for _, c := range m[s] {
				if !seen[c] {
					seen[c] = true
					d.Categories = append(d.Categories, c)
				}
			}
		}
		sort.Strings(d.Categories)
	}
	if r, ok := p.allow.match(host, path, pathKnown); ok {
		d.Action, d.Reason, d.Rule = ActionAllow, ReasonAllowList, r
		return d
	}
	if r, ok := p.deny.match(host, path, pathKnown); ok {
		d.Action, d.Reason, d.Rule = ActionDeny, ReasonDenyList, r
		return d
	}
	if isName && len(p.blocked) > 0 {
		if lookupErr != nil {
			d.Action, d.Reason, d.Rule = ActionDeny, ReasonCategory, "unavailable"
			return d
		}
		for _, c := range d.Categories {
			if p.blocked[c] {
				d.Action, d.Reason, d.Rule = ActionDeny, ReasonCategory, c
				return d
			}
		}
	}
	d.Action, d.Reason = ActionAllow, ReasonDefault
	if p.DefaultDeny {
		d.Action = ActionDeny
	}
	return d
}

// BlocksHost reports whether p blocks every request to host, whatever the
// path (the DNS server answers NXDOMAIN then). A host with an allow rule
// for some path is not blocked.
func (p *Policy) BlocksHost(ctx context.Context, host string, lookup CategoryLookup) (Decision, bool) {
	d := p.Decide(ctx, host, "", false, lookup, false)
	return d, !d.Allowed() && !p.allow.hasPathRule(host)
}

// ParseTarget splits what the test endpoint gets (a URL or a bare domain,
// maybe with a path) into a normalized host and a path.
func ParseTarget(s string) (host, path string, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", errors.New("empty")
	}
	raw := s
	if !strings.Contains(s, "://") {
		raw = "http://" + s
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "", errors.New("not a URL or domain")
	}
	host, err = NormalizeHost(u.Hostname())
	if err != nil {
		return "", "", err
	}
	path = u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return host, path, nil
}
