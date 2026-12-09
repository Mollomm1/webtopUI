package egress

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"

	"webtopui/internal/runtime"
	"webtopui/internal/store"
)

// LaunchSpec describes a session being launched with egress control.
type LaunchSpec struct {
	SessionID string
	FilterID  string // web filter policy ("" = none)
	GatewayID string // egress gateway ("" = direct)
	ProxyHost string // the manager's address on the session network
}

// Plan is what a session container needs to use the proxy.
type Plan struct {
	Env   map[string]string // http_proxy & co
	DNS   []string          // container DNS servers
	Files []runtime.File    // browser policies, inspection CA, init scripts
}

// Paths written into sessions.
const (
	CAPath            = "/usr/local/share/ca-certificates/webtopui-egress.crt"
	CAInitScript      = "/custom-cont-init.d/50-webtopui-egress-ca"
	FirefoxInitScript = "/custom-cont-init.d/50-webtopui-egress-firefox"
	FirefoxPolicyCopy = "/etc/webtopui/egress/firefox-policies.json"
	FirefoxPolicyPath = "/etc/firefox/policies/policies.json"
	chromiumPolicy    = "webtopui-egress.json"
	// Browsers ignore list entries beyond this; the proxy enforces the rest.
	maxBrowserRules = 1000
)

// ChromiumPolicyDirs are the managed policy directories of Chromium-family
// browsers on Linux.
var ChromiumPolicyDirs = []string{
	"/etc/chromium/policies/managed",
	"/etc/chromium-browser/policies/managed",
	"/etc/opt/chrome/policies/managed",
	"/etc/brave/policies/managed",
	"/etc/opt/edge/policies/managed",
}

// ErrDisabled means the proxy is not configured (egress.listen is empty).
var ErrDisabled = errors.New("web filtering and egress gateways are disabled (WEBTOPUI_EGRESS_LISTEN is empty)")

// Plan prepares a launch. It fails when the filter or gateway is missing or
// the gateway cannot be brought up (fail closed).
func (s *Service) Plan(ctx context.Context, ls LaunchSpec) (*Plan, error) {
	if s.proxyLn == nil {
		return nil, ErrDisabled
	}
	if ls.ProxyHost == "" {
		return nil, errors.New("egress: the manager has no address on the session network")
	}
	var p *Policy
	if ls.FilterID != "" {
		if s.db == nil {
			return nil, errors.New("egress: no database")
		}
		f, err := s.db.GetWebFilter(ctx, ls.FilterID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, fmt.Errorf("the web filter policy of this session (%s) no longer exists", ls.FilterID)
		}
		if err != nil {
			return nil, fmt.Errorf("load the web filter policy: %w", err)
		}
		p = Compile(f)
		s.polMu.Lock()
		s.policies[f.ID] = p
		s.polMu.Unlock()
	}
	if ls.GatewayID != "" {
		if s.gws == nil {
			return nil, errors.New("the egress gateway is not available")
		}
		if err := s.gws.Ensure(ctx, ls.GatewayID); err != nil {
			return nil, fmt.Errorf("the egress gateway is not available, so the session cannot start: %w", err)
		}
	}
	_, port, _ := net.SplitHostPort(s.proxyLn.Addr().String())
	hostport := net.JoinHostPort(ls.ProxyHost, port)
	var caDER, caPEM []byte
	if p != nil && p.InspectTLS {
		ca, err := s.authority()
		if err != nil {
			return nil, fmt.Errorf("HTTPS inspection CA: %w", err)
		}
		caDER, caPEM = ca.DER(), ca.certPEM
	}
	plan := BuildPlan(hostport, p, caDER, caPEM)
	if s.dnsOn.Load() {
		plan.DNS = []string{ls.ProxyHost}
	}
	return plan, nil
}

// BuildPlan is the environment and files of a session that goes out
// through the proxy at hostport, filtered by p (nil = no filtering), with
// the inspection CA when p inspects HTTPS.
func BuildPlan(hostport string, p *Policy, caDER, caPEM []byte) *Plan {
	proxyURL := "http://" + hostport
	noProxy := "localhost,127.0.0.1,::1"
	plan := &Plan{Env: map[string]string{
		"http_proxy": proxyURL, "https_proxy": proxyURL, "HTTP_PROXY": proxyURL, "HTTPS_PROXY": proxyURL,
		"no_proxy": noProxy, "NO_PROXY": noProxy,
	}}
	inspect := p != nil && p.InspectTLS && len(caDER) > 0

	chromium, _ := json.MarshalIndent(chromiumPolicies(proxyURL, p, caDER, inspect), "", "  ")
	for _, d := range ChromiumPolicyDirs {
		plan.Files = append(plan.Files, runtime.File{Path: d + "/" + chromiumPolicy, Content: chromium, Mode: 0o644})
	}
	firefox, _ := json.MarshalIndent(map[string]any{"policies": firefoxPolicies(hostport, p, inspect)}, "", "  ")
	plan.Files = append(plan.Files,
		runtime.File{Path: FirefoxPolicyPath, Content: firefox, Mode: 0o644},
		runtime.File{Path: FirefoxPolicyCopy, Content: firefox, Mode: 0o644},
		runtime.File{Path: FirefoxInitScript, Content: []byte(firefoxScript), Mode: 0o755})
	if inspect {
		plan.Files = append(plan.Files,
			runtime.File{Path: CAPath, Content: caPEM, Mode: 0o644},
			runtime.File{Path: CAInitScript, Content: []byte(caScript), Mode: 0o755})
		plan.Env["NODE_EXTRA_CA_CERTS"] = CAPath
	}
	return plan
}

func chromiumPolicies(proxyURL string, p *Policy, caDER []byte, inspect bool) map[string]any {
	m := map[string]any{
		"ProxySettings": map[string]any{
			"ProxyMode":       "fixed_servers",
			"ProxyServer":     proxyURL,
			"ProxyBypassList": "localhost;127.0.0.1;[::1]",
		},
		"QuicAllowed":      false,
		"DnsOverHttpsMode": "off",
	}
	if p == nil {
		return m
	}
	src := p.Source()
	block, allow := []string{}, []string{}
	if p.DefaultDeny {
		block = append(block, "*")
		allow = append(allow, "about:blank", "chrome://*")
	} else {
		block = append(block, src.DenyDomains...)
	}
	allow = append(allow, src.AllowDomains...)
	if len(block) > 0 {
		m["URLBlocklist"] = capList(block)
	}
	if len(allow) > 0 {
		m["URLAllowlist"] = capList(allow)
	}
	if p.SafeSearch {
		m["ForceGoogleSafeSearch"] = true
		m["ForceYouTubeRestrict"] = 2 // strict, as restrict.youtube.com
	}
	if inspect {
		m["CACertificates"] = []string{base64.StdEncoding.EncodeToString(caDER)}
	}
	return m
}

func firefoxPolicies(hostport string, p *Policy, inspect bool) map[string]any {
	m := map[string]any{
		"Proxy": map[string]any{
			"Mode":                        "manual",
			"Locked":                      true,
			"HTTPProxy":                   hostport,
			"UseHTTPProxyForAllProtocols": true,
			"Passthrough":                 "localhost, 127.0.0.1, ::1",
		},
		"DNSOverHTTPS": map[string]any{"Enabled": false, "Locked": true},
	}
	if p == nil {
		return m
	}
	src := p.Source()
	wf := map[string]any{}
	if p.DefaultDeny {
		wf["Block"] = []string{"<all_urls>"}
	} else if len(src.DenyDomains) > 0 {
		wf["Block"] = capList(matchPatterns(src.DenyDomains))
	}
	if len(src.AllowDomains) > 0 {
		wf["Exceptions"] = capList(matchPatterns(src.AllowDomains))
	}
	if len(wf) > 0 {
		m["WebsiteFilter"] = wf
	}
	if inspect {
		m["Certificates"] = map[string]any{"ImportEnterpriseRoots": true, "Install": []string{CAPath}}
	}
	return m
}

// matchPatterns turns domain rules into WebExtension match patterns: a host
// rule covers the host and its subdomains, a path rule the path prefix.
func matchPatterns(rules []string) []string {
	var out []string
	for _, r := range rules {
		host, path, _ := strings.Cut(r, "/")
		path = "/" + path + "*"
		if ip, err := netip.ParseAddr(host); err == nil {
			if ip.Is6() {
				host = "[" + host + "]"
			}
			out = append(out, "*://"+host+path)
			continue
		}
		out = append(out, "*://"+host+path, "*://*."+host+path)
	}
	return out
}

func capList(l []string) []string {
	if len(l) > maxBrowserRules {
		return l[:maxBrowserRules]
	}
	return l
}

// caScript makes the system trust the inspection CA at container start
// (LinuxServer images run /custom-cont-init.d scripts as root).
const caScript = `#!/bin/bash
# Written by webtopUI (ADR 0018): trust the HTTPS inspection CA.
crt=` + CAPath + `
if command -v update-ca-certificates >/dev/null 2>&1; then
    update-ca-certificates >/dev/null 2>&1 || echo "[webtopui] update-ca-certificates failed"
elif command -v update-ca-trust >/dev/null 2>&1; then
    install -D -m 0644 "$crt" /etc/pki/ca-trust/source/anchors/webtopui-egress.crt && update-ca-trust extract
elif command -v trust >/dev/null 2>&1; then
    trust anchor --store "$crt"
else
    echo "[webtopui] no CA trust tool; only browsers trust the inspection CA"
fi
exit 0
`

// firefoxScript merges the egress policies into the policies.json of every
// Firefox installation (distribution directories, and the system-wide file
// for builds that read /etc/<name>/policies), keeping the policies the
// image ships: ours win on conflicts. Firefox reads a single policies.json,
// and /etc/firefox/policies/policies.json (written statically, for images
// without init scripts) takes precedence over distribution/, so the image's
// own distribution policies are merged into it as well.
const firefoxScript = `#!/bin/bash
# Written by webtopUI (ADR 0018): merge the egress policies into Firefox's.
ours=` + FirefoxPolicyCopy + `
[ -s "$ours" ] || exit 0
dists=()
for d in /usr/lib/firefox*/distribution /usr/lib64/firefox*/distribution /opt/firefox*/distribution; do
    [ -d "$d" ] && dists+=("$d")
done
merge() { # merge <target> <inputs...>: deep-merge the policies of the inputs (later ones win)
    t=$1; shift
    mkdir -p "$(dirname "$t")"
    if command -v jq >/dev/null 2>&1 &&
        jq -s 'reduce .[] as $x ({}; . * ($x.policies // {})) | {policies: .}' "$@" > "$t.webtopui" 2>/dev/null; then
        mv "$t.webtopui" "$t"
    else
        rm -f "$t.webtopui"
        cp "$ours" "$t"
    fi
    chmod 0644 "$t"
}
images=()
for d in "${dists[@]}"; do
    [ -s "$d/policies.json" ] && images+=("$d/policies.json")
done
for etc in /etc/firefox /etc/firefox-esr; do
    if [ "$etc" = /etc/firefox ] || [ -d "$etc" ]; then
        t=$etc/policies/policies.json
        cur=()
        [ -s "$t" ] && cur=("$t")
        merge "$t" "${images[@]}" "${cur[@]}" "$ours"
    fi
done
for d in "${dists[@]}"; do
    if [ -s "$d/policies.json" ]; then
        merge "$d/policies.json" "$d/policies.json" "$ours"
    else
        merge "$d/policies.json" "$ours"
    fi
done
exit 0
`
