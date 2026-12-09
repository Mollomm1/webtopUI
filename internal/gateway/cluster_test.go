package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"webtopui/internal/config"
	"webtopui/internal/store"
)

// fakeTicketDB is the shared connect_tickets table of a cluster.
type fakeTicketDB struct {
	mu      sync.Mutex
	tickets map[string]struct {
		sid    string
		access []byte
		exp    time.Time
	}
	idle map[string]int64
}

func newTicketDB() *fakeTicketDB {
	return &fakeTicketDB{tickets: map[string]struct {
		sid    string
		access []byte
		exp    time.Time
	}{}, idle: map[string]int64{}}
}

func (f *fakeTicketDB) PutTicket(_ context.Context, hash []byte, sid string, access any, exp time.Time) error {
	b, _ := json.Marshal(access)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tickets[string(hash)] = struct {
		sid    string
		access []byte
		exp    time.Time
	}{sid, b, exp}
	return nil
}

func (f *fakeTicketDB) TakeTicket(_ context.Context, hash []byte) (string, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.tickets[string(hash)]
	delete(f.tickets, string(hash))
	if !ok || time.Now().After(t.exp) {
		return "", nil, store.ErrNotFound
	}
	return t.sid, t.access, nil
}

func (f *fakeTicketDB) SetIdleCut(_ context.Context, id string, ms int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.idle[id] = ms
	return nil
}

type fakeBus struct {
	mu  sync.Mutex
	got []string
}

func (b *fakeBus) Publish(kind, id string, data any) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.got = append(b.got, kind+" "+id+" "+data.(string))
}

func TestTicketsWorkOnAnyReplica(t *testing.T) {
	db := newTicketDB()
	e1, e2 := newEnv(t, config.RoutingSubdomain), newEnv(t, config.RoutingSubdomain)
	e1.g.SetTickets(db)
	e2.g.SetTickets(db)

	u, err := url.Parse(e1.g.IssueTicket(sidA, owner("alice", "login-alice")))
	if err != nil {
		t.Fatal(err)
	}
	if len(db.tickets) != 1 || len(e1.g.tickets) != 0 {
		t.Fatalf("ticket not stored in the database (db %d, memory %d)", len(db.tickets), len(e1.g.tickets))
	}
	for k := range db.tickets {
		if strings.Contains(k, u.Query().Get("t")) {
			t.Fatal("the database holds the ticket itself, not its hash")
		}
	}
	// Redeemed by another replica.
	w := e2.do(sidA, u.RequestURI())
	if w.Code != http.StatusSeeOther {
		t.Fatalf("redeem on another replica: %d %s", w.Code, w.Body)
	}
	var desk *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == e2.g.DeskCookieName() {
			desk = c
		}
	}
	if desk == nil {
		t.Fatal("no desk cookie")
	}
	// Single use, on every replica.
	if w := e1.do(sidA, u.RequestURI()); w.Code != http.StatusUnauthorized {
		t.Fatalf("second redeem: %d", w.Code)
	}
	// The desk cookie works on the first replica too (shared signing key).
	if w := e1.do(sidA, "/", desk); w.Code != http.StatusOK {
		t.Fatalf("desk cookie on another replica: %d", w.Code)
	}
	// A ticket of one session does not open another.
	u, _ = url.Parse(e1.g.IssueTicket(sidA, owner("alice", "login-alice")))
	q := u.Query().Get("t")
	r := e2.do(sidB, ConnectPath+"?t="+url.QueryEscape(q))
	if r.Code != http.StatusUnauthorized {
		t.Fatalf("ticket used for another session: %d", r.Code)
	}
}

func TestIdleCutSharedThroughTarget(t *testing.T) {
	db := newTicketDB()
	e := newEnv(t, config.RoutingSubdomain)
	e.g.SetTickets(db)
	desk := e.connect(t, sidA, "alice", "login-alice")
	time.Sleep(2 * time.Millisecond)
	e.g.IdleCut(sidA)
	if db.idle[sidA] == 0 {
		t.Fatal("idle cut not stored for the other replicas")
	}
	// Another replica learns the cut from the session (sessions.idle_cut_ms).
	other := newEnv(t, config.RoutingSubdomain)
	tg := other.g.targets.(fakeTargets)[sidA]
	tg.IdleCutMs = db.idle[sidA]
	ws := func(g *Gateway) int {
		r, _ := http.NewRequest(http.MethodGet, "http://"+sidA+".webtop.test/websocket", nil)
		r.Header.Set("Upgrade", "websocket")
		r.Header.Set("Connection", "Upgrade")
		r.AddCookie(desk)
		w := httptest.NewRecorder()
		g.ServeSubdomain(w, r, sidA)
		return w.Code
	}
	if code := ws(other.g); code != http.StatusForbidden {
		t.Fatalf("stream with a cookie from before the idle cut: %d", code)
	}
	tg.IdleCutMs = 0
}

func TestStreamChangesFanOut(t *testing.T) {
	bus := &fakeBus{}
	e := newEnv(t, config.RoutingSubdomain)
	e.g.SetBus(bus)
	e.g.DisconnectSession(sidA)
	e.g.DisconnectParticipant("share-1")
	e.g.ForgetLogin("login-alice")
	e.g.ForgetUser("alice", "login-keep")
	want := []string{"gateway " + sidA + " disconnect_session", "gateway share-1 disconnect_participant",
		"gateway login-alice forget_login", "gateway alice|login-keep forget_user"}
	if strings.Join(bus.got, ";") != strings.Join(want, ";") {
		t.Fatalf("published %q, want %q", bus.got, want)
	}

	// Another replica applies them.
	other := newEnv(t, config.RoutingSubdomain)
	other.g.logins["login-alice"] = loginCheck{ok: true, at: time.Now()}
	other.g.OnBus("login-alice", "forget_login")
	if _, ok := other.g.logins["login-alice"]; ok {
		t.Error("forget_login not applied")
	}
	other.g.OnBus("share-1", "disconnect_participant")
	if c, ok := other.g.parts["share-1"]; !ok || c.ok {
		t.Error("disconnect_participant not applied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &stream{sessionID: sidA, userID: "alice", loginID: "login-x", cancel: cancel}
	other.g.streams[st] = struct{}{}
	other.g.OnBus("alice|login-keep", "forget_user")
	if ctx.Err() == nil {
		t.Error("forget_user did not close the user's stream")
	}
}

// zoneTargets adds a zone gateway to fakeTargets.
type zoneTargets struct {
	fakeTargets
}

func (z zoneTargets) ConnectOrigin(_ context.Context, sid string) string {
	if sid == sidA {
		return "https://" + sid + ".eu.webtop.test"
	}
	return ""
}

func (z zoneTargets) SessionDomains(context.Context) []string { return []string{"eu.webtop.test"} }

func TestZoneOrigins(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	e.g.targets = zoneTargets{e.g.targets.(fakeTargets)}
	u := e.g.IssueTicket(sidA, owner("alice", "login-alice"))
	if !strings.HasPrefix(u, "https://"+sidA+".eu.webtop.test"+ConnectPath+"?t=") {
		t.Errorf("zone session ticket URL %q", u)
	}
	if u := e.g.IssueTicket(sidB, owner("bob", "login-bob")); !strings.HasPrefix(u, "http://"+sidB+".webtop.test") {
		t.Errorf("default zone ticket URL %q", u)
	}
	for host, want := range map[string]string{
		sidA + ".eu.webtop.test":       sidA,
		sidA + ".webtop.test:443":      sidA,
		sidA + ".us.webtop.test":       "",
		"x" + sidA + ".eu.webtop.test": "",
	} {
		got, ok := e.g.SessionIDFromHost(host)
		if got != want || ok != (want != "") {
			t.Errorf("SessionIDFromHost(%q) = %q %v", host, got, ok)
		}
	}
}

func TestDialThroughTarget(t *testing.T) {
	e := newEnv(t, config.RoutingSubdomain)
	var dialed string
	e.g.targets.(fakeTargets)[sidB].Dial = func(_ context.Context, network, addr string) (net.Conn, error) {
		dialed = network + " " + addr
		return nil, errors.New("tunnel down")
	}
	_, err := e.g.dial(context.Background(), "tcp", sidB+pseudoHost+":80")
	if err == nil || dialed != "tcp "+e.g.targets.(fakeTargets)[sidB].Addr {
		t.Fatalf("dial through the agent: %v (dialed %q)", err, dialed)
	}
	if _, err := e.g.dial(context.Background(), "tcp", "10.0.0.5:3000"); err == nil {
		t.Fatal("dialed an address that is not a session pseudo host")
	}
	if _, err := e.g.dial(context.Background(), "tcp", "cccccccccccccccc"+pseudoHost+":80"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unknown session: %v", err)
	}
	// The proxy pools connections by session, never by container address:
	// a request through the gateway reaches the upstream via the pseudo host.
	desk := e.connect(t, sidA, "alice", "login-alice")
	if w := e.do(sidA, "/", desk); w.Code != http.StatusOK {
		t.Fatalf("proxied request: %d", w.Code)
	}
}
