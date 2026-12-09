package siem

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Message size limits. RFC 5426 only guarantees 480-2048 octets over UDP,
// but common receivers (rsyslog, syslog-ng, SIEM collectors) take 8 KiB;
// a larger event loses its data object first (see fitEvent).
const (
	maxUDPMessage    = 8 * 1024
	maxStreamMessage = 64 * 1024
	appName          = "webtopui"
)

type syslogSender struct {
	protocol string // udp | tcp | tls
	address  string
	tls      *tls.Config
	host     string
	procID   string
}

func newSyslogSender(c Config, host string, procID int) *syslogSender {
	s := &syslogSender{protocol: c.Protocol, address: c.Address, host: host, procID: strconv.Itoa(procID)}
	if s.protocol == "" {
		s.protocol = "udp"
	}
	if s.protocol == "tls" {
		h, _, _ := net.SplitHostPort(c.Address)
		s.tls = &tls.Config{ServerName: h, InsecureSkipVerify: c.TLSSkipVerify, MinVersion: tls.VersionTLS12} //nolint:gosec // opt-in for testing
	}
	return s
}

func (s *syslogSender) close() {}

// send writes one message per event: one datagram each over UDP, octet-
// counted frames (RFC 6587 §3.4.1) over TCP and TLS (RFC 5425). The
// connection is opened per batch. Syslog has no acknowledgements: a batch
// counts as delivered once the kernel accepted it.
func (s *syslogSender) send(ctx context.Context, evs []Event) error {
	d := net.Dialer{Timeout: 10 * time.Second}
	var conn net.Conn
	var err error
	if s.protocol == "tls" {
		td := tls.Dialer{NetDialer: &d, Config: s.tls}
		conn, err = td.DialContext(ctx, "tcp", s.address)
	} else {
		conn, err = d.DialContext(ctx, s.protocol, s.address)
	}
	if err != nil {
		return fmt.Errorf("syslog %s %s: %w", s.protocol, s.address, err)
	}
	defer conn.Close()
	deadline := time.Now().Add(30 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetWriteDeadline(deadline)
	if s.protocol == "udp" {
		for _, e := range evs {
			if _, err := conn.Write(s.format(e, maxUDPMessage)); err != nil {
				return fmt.Errorf("syslog udp %s: %w", s.address, err)
			}
		}
		return nil
	}
	w := bufio.NewWriterSize(conn, 64*1024)
	for _, e := range evs {
		m := s.format(e, maxStreamMessage)
		w.WriteString(strconv.Itoa(len(m)))
		w.WriteByte(' ')
		if _, err := w.Write(m); err != nil {
			return fmt.Errorf("syslog %s %s: %w", s.protocol, s.address, err)
		}
	}
	if err := w.Flush(); err != nil {
		return fmt.Errorf("syslog %s %s: %w", s.protocol, s.address, err)
	}
	return nil
}

// format renders an RFC 5424 message, at most max bytes:
//
//	<PRI>1 TIMESTAMP HOSTNAME webtopui PROCID MSGID - {event JSON}
//
// MSGID is the action (session events: the event type), there is no
// structured data, and MSG is the event as JSON (UTF-8, no BOM).
func (s *syslogSender) format(e Event, max int) []byte {
	fac, sev := priority(e)
	hdr := fmt.Sprintf("<%d>1 %s %s %s %s %s - ", fac*8+sev, e.Time.UTC().Format("2006-01-02T15:04:05.000000Z07:00"),
		headerField(s.host, 255), appName, headerField(s.procID, 128), headerField(e.Action, 32))
	body := fitEvent(e, max-len(hdr))
	return append([]byte(hdr), body...)
}

// headerField makes a syslog header field: printable US-ASCII without
// spaces, at most n characters, "-" when empty.
func headerField(v string, n int) string {
	var b strings.Builder
	for _, r := range v {
		if b.Len() >= n {
			break
		}
		if r > 32 && r < 127 {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "-"
	}
	return b.String()
}

// fitEvent encodes e in at most max bytes: an event that is too long first
// loses its data object (replaced by {"_truncated": true, "_size": n}),
// and if that is not enough, the JSON is cut.
func fitEvent(e Event, max int) []byte {
	b := marshalEvent(e)
	if len(b) <= max {
		return b
	}
	size := len(b)
	e.Data = map[string]any{"_truncated": true, "_size": size}
	b, _ = json.Marshal(e)
	if len(b) > max && max > 0 {
		b = b[:max]
	}
	return b
}
