package egress

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/miekg/dns"
)

const dnsTimeout = 4 * time.Second

// startDNS opens the DNS server (UDP and TCP) on cfg.DNSListen.
func (s *Service) startDNS() error {
	if len(s.dnsUpstream) == 0 {
		s.dnsUpstream = systemResolvers("/etc/resolv.conf")
	}
	pc, err := net.ListenPacket("udp", s.cfg.DNSListen)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", pc.LocalAddr().String())
	if err != nil {
		_ = pc.Close()
		return err
	}
	h := dns.HandlerFunc(s.serveDNS)
	udp := &dns.Server{PacketConn: pc, Handler: h, ReadTimeout: dnsTimeout, WriteTimeout: dnsTimeout}
	tcp := &dns.Server{Listener: ln, Handler: h, ReadTimeout: dnsTimeout, WriteTimeout: dnsTimeout,
		IdleTimeout: func() time.Duration { return 10 * time.Second }, MaxTCPQueries: 256}
	s.dnsSrv = []*dns.Server{udp, tcp}
	for _, srv := range s.dnsSrv {
		srv := srv
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			if err := srv.ActivateAndServe(); err != nil && s.ctx.Err() == nil {
				s.log.Error("egress DNS server stopped", "err", err)
			}
		}()
	}
	s.dnsOn.Store(true)
	return nil
}

// DNSAddr is the UDP address of the DNS server ("" when it does not run).
func (s *Service) DNSAddr() string {
	if !s.dnsOn.Load() || len(s.dnsSrv) == 0 || s.dnsSrv[0].PacketConn == nil {
		return ""
	}
	return s.dnsSrv[0].PacketConn.LocalAddr().String()
}

// systemResolvers reads the manager's resolvers (inside Docker: 127.0.0.11,
// Docker's embedded DNS, which the manager can use).
func systemResolvers(path string) []string {
	cc, err := dns.ClientConfigFromFile(path)
	if err != nil || len(cc.Servers) == 0 {
		return []string{"127.0.0.1:53"}
	}
	out := make([]string, 0, len(cc.Servers))
	for _, srv := range cc.Servers {
		out = append(out, net.JoinHostPort(srv, cc.Port))
	}
	return out
}

// serveDNS answers registered sessions only. Names blocked by the session's
// filter policy get NXDOMAIN, SafeSearch hosts a CNAME to the safe host,
// AAAA (session networks are IPv4) and HTTPS/SVCB (which could announce
// Encrypted Client Hello) an empty answer; the rest is forwarded to the
// gateway's DNS server or, for direct sessions, the manager's resolvers.
// Gateway sessions whose gateway has no DNS server get SERVFAIL rather than
// leaking their lookups to the host's resolvers.
func (s *Service) serveDNS(w dns.ResponseWriter, req *dns.Msg) { s.answer(w, req, LocalHost) }

// RelayDNS answers a DNS query a webtopUI agent relayed from a session on
// another Docker host (src is the session's address).
func (s *Service) RelayDNS(hostID string, src net.Addr, msg []byte) ([]byte, error) {
	if !s.dnsOn.Load() {
		return nil, errors.New("the egress DNS server is off")
	}
	req := new(dns.Msg)
	if err := req.Unpack(msg); err != nil {
		return nil, err
	}
	w := &relayDNSWriter{remote: src}
	s.answer(w, req, hostID)
	if w.out == nil {
		return nil, errors.New("no answer")
	}
	return w.out.Pack()
}

// relayDNSWriter captures the answer to a relayed query. src is a
// *net.UDPAddr for queries the session sent over UDP (answers are
// truncated to fit), a *net.TCPAddr otherwise.
type relayDNSWriter struct {
	remote net.Addr
	out    *dns.Msg
}

func (w *relayDNSWriter) LocalAddr() net.Addr       { return &net.TCPAddr{} }
func (w *relayDNSWriter) RemoteAddr() net.Addr      { return w.remote }
func (w *relayDNSWriter) WriteMsg(m *dns.Msg) error { w.out = m; return nil }
func (w *relayDNSWriter) Write(b []byte) (int, error) {
	m := new(dns.Msg)
	if err := m.Unpack(b); err != nil {
		return 0, err
	}
	w.out = m
	return len(b), nil
}
func (w *relayDNSWriter) Close() error        { return nil }
func (w *relayDNSWriter) TsigStatus() error   { return nil }
func (w *relayDNSWriter) TsigTimersOnly(bool) {}
func (w *relayDNSWriter) Hijack()             {}

func (s *Service) answer(w dns.ResponseWriter, req *dns.Msg, hostID string) {
	m := new(dns.Msg)
	m.SetReply(req)
	m.RecursionAvailable = true
	reply := func(code int) {
		m.Rcode = code
		_ = w.WriteMsg(m)
	}
	ap, _ := netip.ParseAddrPort(w.RemoteAddr().String())
	sess := s.sessionAt(hostID, ap.Addr())
	if sess == nil {
		m.RecursionAvailable = false
		reply(dns.RcodeRefused)
		return
	}
	if req.Opcode != dns.OpcodeQuery || len(req.Question) != 1 {
		reply(dns.RcodeNotImplemented)
		return
	}
	q := req.Question[0]
	ctx, cancel := context.WithTimeout(context.Background(), 2*dnsTimeout)
	defer cancel()
	name := strings.TrimSuffix(strings.ToLower(q.Name), ".")
	host, hostErr := NormalizeHost(name)
	p := s.policyOf(ctx, sess)
	if p != nil && hostErr == nil && q.Qclass == dns.ClassINET {
		if _, blocked := p.BlocksHost(ctx, host, s.lookup); blocked {
			reply(dns.RcodeNameError)
			return
		}
		if safe := SafeSearchHost(host); p.SafeSearch && safe != "" {
			m.Answer = append(m.Answer, &dns.CNAME{Hdr: dns.RR_Header{Name: q.Name, Rrtype: dns.TypeCNAME,
				Class: dns.ClassINET, Ttl: 300}, Target: dns.Fqdn(safe)})
			if q.Qtype == dns.TypeA {
				sub := new(dns.Msg)
				sub.SetQuestion(dns.Fqdn(safe), dns.TypeA)
				if resp, err := s.forward(ctx, sess, sub); err == nil {
					for _, rr := range resp.Answer {
						if rr.Header().Rrtype == dns.TypeA || rr.Header().Rrtype == dns.TypeCNAME {
							m.Answer = append(m.Answer, rr)
						}
					}
				}
			}
			reply(dns.RcodeSuccess)
			return
		}
	}
	switch q.Qtype {
	case dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB:
		reply(dns.RcodeSuccess)
		return
	}
	_, isTCP := w.RemoteAddr().(*net.TCPAddr)
	resp, err := s.forward(ctx, sess, req)
	if err != nil {
		s.log.Debug("egress DNS: forward failed", "session", sess.SessionID, "name", name, "err", err)
		reply(dns.RcodeServerFailure)
		return
	}
	resp.Id = req.Id
	if !isTCP {
		size := dns.MinMsgSize
		if o := req.IsEdns0(); o != nil && int(o.UDPSize()) > size {
			size = int(o.UDPSize())
		}
		resp.Truncate(size)
	}
	_ = w.WriteMsg(resp)
}

var errNoDNS = errors.New("the egress gateway has no DNS server")

// forward sends req to the session's upstream resolvers (UDP, then TCP
// when the answer is truncated).
func (s *Service) forward(ctx context.Context, sess *session, req *dns.Msg) (*dns.Msg, error) {
	servers := s.dnsUpstream
	if sess.GatewayID != "" {
		srv := ""
		if s.gws != nil {
			srv = s.gws.DNSServer(sess.GatewayID)
		}
		if srv == "" {
			return nil, errNoDNS
		}
		servers = []string{srv}
	}
	out := req.Copy()
	out.Id = dns.Id()
	var last error = errors.New("no upstream resolver")
	for _, srv := range servers {
		c := &dns.Client{Net: "udp", Timeout: dnsTimeout, UDPSize: dns.DefaultMsgSize}
		resp, _, err := c.ExchangeContext(ctx, out, srv)
		if err == nil && resp.Truncated {
			c.Net = "tcp"
			resp, _, err = c.ExchangeContext(ctx, out, srv)
		}
		if err == nil {
			return resp, nil
		}
		last = err
	}
	return nil, last
}
