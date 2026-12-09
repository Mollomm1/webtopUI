package egress

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/miekg/dns"

	"webtopui/internal/store"
)

// fakeDNS answers every A query with ip.
func fakeDNS(t *testing.T, ip string) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &dns.Server{PacketConn: pc, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, r *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(r)
		q := r.Question[0]
		if q.Qtype == dns.TypeA {
			a := ip
			if q.Name == "forcesafesearch.google.com." {
				a = "216.239.38.120"
			}
			m.Answer = append(m.Answer, &dns.A{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
				A: net.ParseIP(a)})
		}
		_ = w.WriteMsg(m)
	})}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return pc.LocalAddr().String()
}

func query(t *testing.T, server, src, network, name string, qtype uint16) *dns.Msg {
	t.Helper()
	c := &dns.Client{Net: network, Timeout: 3 * time.Second}
	if src != "" {
		if network == "tcp" {
			c.Dialer = &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(src)}}
		} else {
			c.Dialer = &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.ParseIP(src)}}
		}
	}
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), qtype)
	r, _, err := c.Exchange(m, server)
	if err != nil {
		t.Fatalf("query %s: %v", name, err)
	}
	return r
}

func TestDNS(t *testing.T) {
	db := &fakeDB{filters: map[string]*store.WebFilter{
		"f1": {ID: "f1", Name: "f", DefaultAction: "allow", DenyDomains: []string{"blocked.test"}, Categories: []string{"malware"},
			AllowDomains: []string{"partly.blocked.test/ok"}, SafeSearch: true},
	}, cats: map[string][]string{"evil.test": {"malware"}}}
	gw := &fakeGW{}
	s := New(Config{Listen: "127.0.0.1:0", DNSListen: "127.0.0.1:0"}, nil, nil, nil, nil)
	s.db, s.gws = db, gw
	s.dnsUpstream = []string{fakeDNS(t, "1.2.3.4")}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	addr := s.DNSAddr()
	if addr == "" || !s.DNSEnabled() {
		t.Fatal("DNS server not running")
	}
	s.Register(Registration{SessionID: "s1", Addr: netip.MustParseAddr("127.0.0.1"), FilterID: "f1"})

	r := query(t, addr, "", "udp", "allowed.test", dns.TypeA)
	if r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "1.2.3.4" {
		t.Fatalf("forwarded A: %v", r)
	}
	if r := query(t, addr, "", "tcp", "allowed.test", dns.TypeA); len(r.Answer) != 1 {
		t.Fatalf("TCP: %v", r)
	}
	for _, name := range []string{"blocked.test", "www.blocked.test", "evil.test", "x.evil.test"} {
		if r := query(t, addr, "", "udp", name, dns.TypeA); r.Rcode != dns.RcodeNameError {
			t.Errorf("%s: rcode %s, want NXDOMAIN", name, dns.RcodeToString[r.Rcode])
		}
	}
	if r := query(t, addr, "", "udp", "partly.blocked.test", dns.TypeA); r.Rcode != dns.RcodeSuccess {
		t.Errorf("a host with an allowed path must resolve: %v", r)
	}
	for _, qt := range []uint16{dns.TypeAAAA, dns.TypeHTTPS} {
		if r := query(t, addr, "", "udp", "allowed.test", qt); r.Rcode != dns.RcodeSuccess || len(r.Answer) != 0 {
			t.Errorf("type %d: %v", qt, r)
		}
	}
	r = query(t, addr, "", "udp", "www.google.com", dns.TypeA)
	if len(r.Answer) != 2 || r.Answer[0].(*dns.CNAME).Target != "forcesafesearch.google.com." ||
		r.Answer[1].(*dns.A).A.String() != "216.239.38.120" {
		t.Fatalf("safe search: %v", r)
	}
	if r := query(t, addr, "127.0.0.2", "udp", "allowed.test", dns.TypeA); r.Rcode != dns.RcodeRefused {
		t.Errorf("unknown source: %s", dns.RcodeToString[r.Rcode])
	}
	if r := query(t, addr, "127.0.0.2", "tcp", "allowed.test", dns.TypeA); r.Rcode != dns.RcodeRefused {
		t.Errorf("unknown source over TCP: %s", dns.RcodeToString[r.Rcode])
	}

	// Gateway sessions: the gateway's DNS server, or SERVFAIL (no leak).
	s.Register(Registration{SessionID: "s1", Addr: netip.MustParseAddr("127.0.0.1"), GatewayID: "gw1"})
	if r := query(t, addr, "", "udp", "allowed.test", dns.TypeA); r.Rcode != dns.RcodeServerFailure {
		t.Errorf("gateway without DNS: %s", dns.RcodeToString[r.Rcode])
	}
	gw.mu.Lock()
	gw.dns = fakeDNS(t, "5.6.7.8")
	gw.mu.Unlock()
	if r := query(t, addr, "", "udp", "allowed.test", dns.TypeA); len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "5.6.7.8" {
		t.Errorf("gateway DNS: %v", r)
	}
}

func TestDNSBindFailure(t *testing.T) {
	ln, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	s := New(Config{Listen: "127.0.0.1:0", DNSListen: ln.LocalAddr().String()}, nil, nil, nil, nil)
	s.gws = &fakeGW{}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("a DNS bind failure must not stop the service: %v", err)
	}
	defer s.Shutdown(context.Background())
	if s.DNSEnabled() {
		t.Fatal("DNS reported running")
	}
	p, err := s.Plan(context.Background(), LaunchSpec{SessionID: "s", ProxyHost: "172.20.0.2"})
	if err != nil || p.DNS != nil {
		t.Fatalf("Plan without DNS: %+v %v", p, err)
	}
}

func TestSystemResolvers(t *testing.T) {
	if got := systemResolvers("/nonexistent"); len(got) != 1 {
		t.Errorf("fallback: %v", got)
	}
}
