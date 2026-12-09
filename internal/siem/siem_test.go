package siem

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"webtopui/internal/store"
)

func TestValidateConfig(t *testing.T) {
	ok := []struct {
		kind string
		in   map[string]any
		want map[string]any
	}{
		{KindSyslog, map[string]any{"address": " siem.example.com:514 "},
			map[string]any{"address": "siem.example.com:514", "protocol": "udp", "tls_skip_verify": false}},
		{KindSyslog, map[string]any{"address": "[::1]:6514", "protocol": "TLS", "tls_skip_verify": true, "url": "ignored"},
			map[string]any{"address": "[::1]:6514", "protocol": "tls", "tls_skip_verify": true}},
		{KindSplunkHEC, map[string]any{"url": "https://splunk:8088", "index": "sec"},
			map[string]any{"url": "https://splunk:8088", "index": "sec", "source": "", "sourcetype": "", "tls_skip_verify": false}},
		{KindHTTP, map[string]any{"url": "http://collector/in?x=1", "auth": "hmac"},
			map[string]any{"url": "http://collector/in?x=1", "auth": "hmac", "tls_skip_verify": false}},
		{KindHTTP, map[string]any{"url": "https://collector/in"},
			map[string]any{"url": "https://collector/in", "auth": "none", "tls_skip_verify": false}},
	}
	for _, c := range ok {
		got, err := ValidateConfig(c.kind, c.in)
		if err != nil {
			t.Errorf("%s %v: %v", c.kind, c.in, err)
			continue
		}
		gb, _ := json.Marshal(got)
		wb, _ := json.Marshal(c.want)
		if string(gb) != string(wb) {
			t.Errorf("%s %v = %s, want %s", c.kind, c.in, gb, wb)
		}
	}
	bad := []struct {
		kind string
		in   map[string]any
		msg  string
	}{
		{KindSyslog, map[string]any{"address": "nohost"}, "address"},
		{KindSyslog, map[string]any{"address": "h:0"}, "port"},
		{KindSyslog, map[string]any{"address": "h:514", "protocol": "relp"}, "protocol"},
		{KindSplunkHEC, map[string]any{"url": "splunk:8088"}, "url"},
		{KindSplunkHEC, map[string]any{"url": "https://u:p@splunk:8088"}, "credentials"},
		{KindHTTP, map[string]any{"url": "https://x", "auth": "basic"}, "auth"},
		{KindHTTP, map[string]any{"url": "https://x", "headers": map[string]any{}}, "unknown field"},
		{KindHTTP, map[string]any{"url": "https://x", "tls_skip_verify": "yes"}, "invalid config"},
		{"kafka", map[string]any{}, "kind"},
	}
	for _, c := range bad {
		if _, err := ValidateConfig(c.kind, c.in); err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s %v: err %v, want %q", c.kind, c.in, err, c.msg)
		}
	}
	if !NeedsSecret(KindSplunkHEC, nil) || !NeedsSecret(KindHTTP, map[string]any{"auth": "bearer"}) ||
		NeedsSecret(KindHTTP, map[string]any{"auth": "none"}) || NeedsSecret(KindSyslog, nil) {
		t.Error("NeedsSecret")
	}
}

func TestHECEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"https://splunk:8088":                          "https://splunk:8088/services/collector/event",
		"https://splunk:8088/":                         "https://splunk:8088/services/collector/event",
		"https://proxy/splunk":                         "https://proxy/splunk/services/collector/event",
		"https://splunk:8088/services/collector":       "https://splunk:8088/services/collector",
		"https://splunk:8088/services/collector/event": "https://splunk:8088/services/collector/event",
	} {
		if got, _ := hecEndpoint(in); got != want {
			t.Errorf("hecEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}

func sampleEvent() Event {
	id := "6f1c0000-0000-0000-0000-000000000001"
	return Event{Type: "audit", ID: 812, Time: time.Date(2026, 12, 9, 10, 4, 5, 123456000, time.UTC), Host: "wt-1",
		Action: "auth.login_failed", Actor: Actor{ID: &id, Name: "alice"}, Target: "alice", IP: "203.0.113.7",
		Data: map[string]any{"reason": "bad password"}}
}

func TestToEvent(t *testing.T) {
	actor := "u1"
	e := toEvent(&store.LogRecord{Stream: "audit", ID: 5, TS: time.Unix(100, 0), ActorID: &actor, ActorName: "bob",
		Action: "session.terminate", Target: "sess1", IP: "10.0.0.1", Data: map[string]any{"owner": "x"}}, "h")
	if e.SessionID != "sess1" || e.Type != "audit" || e.Actor.Name != "bob" || e.Time.Location() != time.UTC {
		t.Errorf("audit event = %+v", e)
	}
	e = toEvent(&store.LogRecord{Stream: "session_event", ID: 6, TS: time.Unix(100, 0), ActorName: "system",
		Action: "started", Target: "s2", SessionID: "s2", Data: map[string]any{"ip": "10.1.1.1"}}, "h")
	if e.SessionID != "s2" || e.IP != "10.1.1.1" || e.Actor.ID != nil {
		t.Errorf("session event = %+v", e)
	}
	b, _ := json.Marshal(e)
	want := `{"type":"session_event","id":6,"time":"1970-01-01T00:01:40Z","host":"h","action":"started",` +
		`"actor":{"id":null,"name":"system"},"target":"s2","ip":"10.1.1.1","session_id":"s2","data":{"ip":"10.1.1.1"}}`
	if string(b) != want {
		t.Errorf("json = %s", b)
	}
}

func TestPriority(t *testing.T) {
	cases := []struct {
		typ, action string
		fac, sev    int
	}{
		{"audit", "auth.login_failed", 4, 4},
		{"audit", "auth.login", 4, 5},
		{"audit", "api_key.create", 4, 5},
		{"audit", "user.password_reset", 4, 5},
		{"audit", "workspace.create", 13, 6},
		{"audit", "workspace.delete", 13, 5},
		{"audit", "session.exec", 13, 5},
		{"audit", "session.create", 13, 6},
		{"audit", "siem_sink.update", 13, 5},
		{"session_event", "started", 1, 6},
		{"session_event", "error", 1, 4},
		{"session_event", "web.blocked", 1, 4},
	}
	for _, c := range cases {
		f, s := priority(Event{Type: c.typ, Action: c.action})
		if f != c.fac || s != c.sev {
			t.Errorf("%s %s = %d.%d, want %d.%d", c.typ, c.action, f, s, c.fac, c.sev)
		}
	}
}

var rfc5424 = regexp.MustCompile(`^<(\d+)>1 (\S+) (\S+) webtopui (\d+) (\S+) - (\{.*)$`)

func TestSyslogFormat(t *testing.T) {
	s := newSyslogSender(Config{Address: "x:514", Protocol: "udp"}, "wt 1", 42)
	m := string(s.format(sampleEvent(), maxUDPMessage))
	g := rfc5424.FindStringSubmatch(m)
	if g == nil {
		t.Fatalf("not RFC 5424: %q", m)
	}
	if g[1] != "36" || g[2] != "2026-12-09T10:04:05.123456Z" || g[3] != "wt_1" || g[4] != "42" || g[5] != "auth.login_failed" {
		t.Errorf("header = %q", g[:6])
	}
	var e Event
	if err := json.Unmarshal([]byte(g[6]), &e); err != nil || e.ID != 812 || e.Data["reason"] != "bad password" {
		t.Errorf("body = %s (%v)", g[6], err)
	}

	big := sampleEvent()
	big.Data = map[string]any{"blob": strings.Repeat("x", 20000)}
	big.Action = strings.Repeat("a", 50)
	m2 := s.format(big, maxUDPMessage)
	if len(m2) > maxUDPMessage {
		t.Errorf("message of %d bytes", len(m2))
	}
	g = rfc5424.FindStringSubmatch(string(m2))
	if g == nil || len(g[5]) != 32 {
		t.Fatalf("truncated message: %q", m2[:200])
	}
	if err := json.Unmarshal([]byte(g[6]), &e); err != nil || e.Data["_truncated"] != true {
		t.Errorf("truncated body = %s (%v)", g[6], err)
	}
}

func TestContiguous(t *testing.T) {
	rec := func(id int64, age time.Duration) *store.LogRecord { return &store.LogRecord{ID: id, Age: age} }
	old, young := time.Minute, time.Second
	ids := func(rs []*store.LogRecord) (out []int64) {
		for _, r := range rs {
			out = append(out, r.ID)
		}
		return out
	}
	cases := []struct {
		cursor int64
		rows   []*store.LogRecord
		want   int
	}{
		{10, []*store.LogRecord{rec(11, young), rec(12, young)}, 2},
		{10, []*store.LogRecord{rec(11, young), rec(13, young), rec(14, young)}, 1}, // 12 may still commit
		{10, []*store.LogRecord{rec(12, young)}, 0},
		{10, []*store.LogRecord{rec(11, old), rec(13, old), rec(14, young)}, 3}, // an old gap is permanent
		{10, []*store.LogRecord{rec(12, old), rec(13, young), rec(15, young)}, 2},
	}
	for _, c := range cases {
		if got := contiguous(c.cursor, c.rows, gapGrace); len(got) != c.want {
			t.Errorf("contiguous(%d, %v) = %v, want %d rows", c.cursor, ids(c.rows), ids(got), c.want)
		}
	}
}

func TestMerge(t *testing.T) {
	t0 := time.Unix(1000, 0)
	a := []*store.LogRecord{{Stream: "audit", ID: 1, TS: t0}, {Stream: "audit", ID: 2, TS: t0.Add(2 * time.Second)}}
	e := []*store.LogRecord{{Stream: "session_event", ID: 7, TS: t0.Add(time.Second)}, {Stream: "session_event", ID: 8, TS: t0}}
	var got []string
	for _, r := range mergeRecords(a, e) {
		got = append(got, r.Stream[:1]+strconv.FormatInt(r.ID, 10))
	}
	if strings.Join(got, ",") != "a1,s8,s7,a2" {
		t.Errorf("merge = %v", got)
	}
}

func TestBackoff(t *testing.T) {
	want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	for i, w := range want {
		if got := backoff(i + 1); got != w {
			t.Errorf("backoff(%d) = %v, want %v", i+1, got, w)
		}
	}
	if backoff(30) != maxBackoff || backoff(9) != maxBackoff {
		t.Errorf("backoff cap: %v %v", backoff(9), backoff(30))
	}
}

func TestHECSender(t *testing.T) {
	var mu sync.Mutex
	var reqs []*http.Request
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		reqs, bodies = append(reqs, r), append(bodies, string(b))
		mu.Unlock()
		if r.Header.Get("Authorization") != "Splunk tok" {
			w.WriteHeader(401)
			io.WriteString(w, `{"text":"Invalid token","code":4}`)
			return
		}
		io.WriteString(w, `{"text":"Success","code":0}`)
	}))
	defer srv.Close()
	s, err := newHECSender(Config{URL: srv.URL, Index: "sec"}, "tok", "wt-1")
	if err != nil {
		t.Fatal(err)
	}
	e2 := sampleEvent()
	e2.ID = 813
	if err := s.send(context.Background(), []Event{sampleEvent(), e2}); err != nil {
		t.Fatal(err)
	}
	if reqs[0].URL.Path != "/services/collector/event" {
		t.Errorf("path = %s", reqs[0].URL.Path)
	}
	lines := strings.Split(bodies[0], "\n")
	if len(lines) != 2 {
		t.Fatalf("body = %q", bodies[0])
	}
	var he struct {
		Time       json.Number `json:"time"`
		Host       string      `json:"host"`
		Source     string      `json:"source"`
		Sourcetype string      `json:"sourcetype"`
		Index      string      `json:"index"`
		Event      Event       `json:"event"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &he); err != nil {
		t.Fatal(err)
	}
	if he.Time != "1796810645.123" || he.Host != "wt-1" || he.Source != "webtopui" || he.Sourcetype != "webtopui:audit" ||
		he.Index != "sec" || he.Event.ID != 813 {
		t.Errorf("hec event = %+v", he)
	}
	s.token = "bad"
	err = s.send(context.Background(), []Event{sampleEvent()})
	if err == nil || !strings.Contains(err.Error(), "HTTP 401: Invalid token (code 4)") {
		t.Errorf("err = %v", err)
	}
}

func TestHTTPSender(t *testing.T) {
	var got http.Header
	var body []byte
	status := 204
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, body = r.Header.Clone(), must(io.ReadAll(r.Body))
		w.WriteHeader(status)
	}))
	defer srv.Close()
	evs := []Event{sampleEvent(), sampleEvent()}

	s := newHTTPSender(Config{URL: srv.URL + "/hook", Auth: "hmac"}, "k3y")
	if err := s.send(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha256.New, []byte("k3y"))
	m.Write(body)
	if got.Get("X-Webtopui-Signature") != "sha256="+hex.EncodeToString(m.Sum(nil)) || got.Get("X-Webtopui-Timestamp") == "" {
		t.Errorf("hmac headers = %v", got)
	}
	var arr []Event
	if err := json.Unmarshal(body, &arr); err != nil || len(arr) != 2 {
		t.Errorf("body = %s", body)
	}
	if got.Get("Authorization") != "" {
		t.Error("hmac sends no Authorization")
	}

	s = newHTTPSender(Config{URL: srv.URL, Auth: "bearer"}, "t0k")
	if err := s.send(context.Background(), evs[:1]); err != nil || got.Get("Authorization") != "Bearer t0k" {
		t.Errorf("bearer: %v %v", err, got)
	}
	status = 302
	if err := s.send(context.Background(), evs[:1]); err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Errorf("redirect: %v", err)
	}
	status = 500
	if err := s.send(context.Background(), evs[:1]); err == nil {
		t.Error("500 accepted")
	}
}

func TestChunks(t *testing.T) {
	item := make([]byte, 300*1024)
	c := chunks([][]byte{item, item, item, item, []byte("x")}, 1)
	if len(c) != 2 || len(c[0]) != 2 || len(c[1]) != 3 {
		var sizes []int
		for _, x := range c {
			sizes = append(sizes, len(x))
		}
		t.Errorf("chunks = %v", sizes)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func selfSigned(t *testing.T) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "localhost"},
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// readFrames reads octet-counted syslog frames (RFC 6587).
func readFrames(t *testing.T, c net.Conn, n int) []string {
	br := bufio.NewReader(c)
	var out []string
	for range n {
		l, err := br.ReadString(' ')
		if err != nil {
			t.Fatalf("frame length: %v", err)
		}
		size, _ := strconv.Atoi(strings.TrimSpace(l))
		b := make([]byte, size)
		if _, err := io.ReadFull(br, b); err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

func TestSyslogTransports(t *testing.T) {
	evs := []Event{sampleEvent(), sampleEvent()}
	evs[1].ID, evs[1].Action = 813, "session.create"

	// UDP
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	s := newSyslogSender(Config{Address: pc.LocalAddr().String(), Protocol: "udp"}, "wt", 1)
	if err := s.send(context.Background(), evs); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 65536)
	for i := range 2 {
		pc.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, _, err := pc.ReadFrom(buf)
		if err != nil || !rfc5424.Match(buf[:n]) {
			t.Fatalf("udp datagram %d: %q %v", i, buf[:n], err)
		}
	}

	// TCP and TLS
	cert := selfSigned(t)
	for _, proto := range []string{"tcp", "tls"} {
		var ln net.Listener
		if proto == "tls" {
			ln, err = tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
		} else {
			ln, err = net.Listen("tcp", "127.0.0.1:0")
		}
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan []string, 1)
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			got <- readFrames(t, c, 2)
		}()
		s := newSyslogSender(Config{Address: ln.Addr().String(), Protocol: proto, TLSSkipVerify: true}, "wt", 1)
		if err := s.send(context.Background(), evs); err != nil {
			t.Fatalf("%s: %v", proto, err)
		}
		select {
		case frames := <-got:
			if !rfc5424.MatchString(frames[0]) || !strings.Contains(frames[1], " session.create - {") {
				t.Errorf("%s frames = %q", proto, frames)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: nothing received", proto)
		}
		ln.Close()
	}

	// TLS with verification against a self-signed certificate fails.
	ln, _ := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	s = newSyslogSender(Config{Address: ln.Addr().String(), Protocol: "tls"}, "wt", 1)
	if err := s.send(context.Background(), evs); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("unverified TLS: %v", err)
	}
	// Nothing listening on TCP.
	s = newSyslogSender(Config{Address: "127.0.0.1:1", Protocol: "tcp"}, "wt", 1)
	if err := s.send(context.Background(), evs); err == nil {
		t.Error("tcp to a closed port succeeded")
	}
}
