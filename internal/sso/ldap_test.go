package sso

import (
	"context"
	"errors"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	ber "github.com/go-asn1-ber/asn1-ber"
	"github.com/go-ldap/ldap/v3"
)

const (
	testBaseDN    = "dc=example,dc=org"
	testServiceDN = "cn=svc,dc=example,dc=org"
	testServicePW = "svc-pw"
)

// fakeEntry is a directory entry of fakeLDAP.
type fakeEntry struct {
	dn       string
	password string
	attrs    map[string][]string
}

// fakeLDAP is a minimal in-process LDAP server: simple bind, search with
// equality matching on the uid in the filter, unbind. Like real servers, a
// bind with a DN and an empty password succeeds as an unauthenticated bind.
type fakeLDAP struct {
	t       *testing.T
	ln      net.Listener
	entries []fakeEntry

	mu      sync.Mutex
	conns   []net.Conn
	binds   []string // DNs of successful binds
	filters []string // filters of searches, as the server decoded them
}

func newFakeLDAP(t *testing.T, entries ...fakeEntry) *fakeLDAP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeLDAP{t: t, ln: ln, entries: entries}
	go f.serve()
	t.Cleanup(func() {
		ln.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, c := range f.conns {
			c.Close()
		}
	})
	return f
}

func (f *fakeLDAP) url() string { return "ldap://" + f.ln.Addr().String() }

func (f *fakeLDAP) config() LDAPConfig {
	return LDAPConfig{
		URL:          f.url(),
		BindDN:       testServiceDN,
		BindPassword: testServicePW,
		BaseDN:       testBaseDN,
		Timeout:      5 * time.Second,
	}
}

func (f *fakeLDAP) stats() (conns int, binds, filters []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.conns), append([]string(nil), f.binds...), append([]string(nil), f.filters...)
}

func (f *fakeLDAP) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns = append(f.conns, c)
		f.mu.Unlock()
		go f.handle(c)
	}
}

func (f *fakeLDAP) handle(c net.Conn) {
	defer c.Close()
	for {
		p, err := ber.ReadPacket(c)
		if err != nil || len(p.Children) < 2 {
			return
		}
		id, _ := p.Children[0].Value.(int64)
		op := p.Children[1]
		var replies []*ber.Packet
		switch op.Tag {
		case ldap.ApplicationBindRequest:
			replies = append(replies, f.bind(id, op))
		case ldap.ApplicationSearchRequest:
			replies = f.search(id, op)
		case ldap.ApplicationUnbindRequest:
			return
		default:
			replies = append(replies, ldapResult(id, ber.Tag(op.Tag+1), ldap.LDAPResultUnwillingToPerform, "unsupported"))
		}
		for _, r := range replies {
			if _, err := c.Write(r.Bytes()); err != nil {
				return
			}
		}
	}
}

func (f *fakeLDAP) bind(id int64, op *ber.Packet) *ber.Packet {
	dn := ber.DecodeString(op.Children[1].Data.Bytes())
	password := ber.DecodeString(op.Children[2].Data.Bytes())
	ok := password == "" || // unauthenticated bind (RFC 4513 5.1.2)
		(dn == testServiceDN && password == testServicePW)
	for _, e := range f.entries {
		if e.dn == dn && e.password == password {
			ok = true
		}
	}
	if !ok {
		return ldapResult(id, ldap.ApplicationBindResponse, ldap.LDAPResultInvalidCredentials, "invalid credentials")
	}
	f.mu.Lock()
	f.binds = append(f.binds, dn)
	f.mu.Unlock()
	return ldapResult(id, ldap.ApplicationBindResponse, ldap.LDAPResultSuccess, "")
}

func (f *fakeLDAP) search(id int64, op *ber.Packet) []*ber.Packet {
	base := ber.DecodeString(op.Children[0].Data.Bytes())
	scope, _ := op.Children[1].Value.(int64)
	sizeLimit, _ := op.Children[3].Value.(int64)
	filter, err := ldap.DecompileFilter(op.Children[6])
	if err != nil {
		return []*ber.Packet{ldapResult(id, ldap.ApplicationSearchResultDone, ldap.LDAPResultProtocolError, err.Error())}
	}
	f.mu.Lock()
	f.filters = append(f.filters, filter)
	f.mu.Unlock()

	if !strings.HasSuffix(base, testBaseDN) {
		return []*ber.Packet{ldapResult(id, ldap.ApplicationSearchResultDone, ldap.LDAPResultNoSuchObject, "no such object")}
	}
	var matches []fakeEntry
	if scope == ldap.ScopeBaseObject {
		matches = append(matches, fakeEntry{dn: base})
	} else {
		for _, e := range f.entries {
			for _, uid := range e.attrs["uid"] {
				if strings.Contains(filter, "(uid="+ldap.EscapeFilter(uid)+")") {
					matches = append(matches, e)
				}
			}
		}
	}
	var out []*ber.Packet
	for i, e := range matches {
		if sizeLimit > 0 && int64(i) >= sizeLimit {
			return append(out, ldapResult(id, ldap.ApplicationSearchResultDone, ldap.LDAPResultSizeLimitExceeded, ""))
		}
		out = append(out, searchEntry(id, e))
	}
	return append(out, ldapResult(id, ldap.ApplicationSearchResultDone, ldap.LDAPResultSuccess, ""))
}

func ldapMessage(id int64, op *ber.Packet) *ber.Packet {
	p := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "LDAP Response")
	p.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagInteger, id, "MessageID"))
	p.AppendChild(op)
	return p
}

func ldapResult(id int64, tag ber.Tag, code uint16, diag string) *ber.Packet {
	op := ber.Encode(ber.ClassApplication, ber.TypeConstructed, tag, nil, "Result")
	op.AppendChild(ber.NewInteger(ber.ClassUniversal, ber.TypePrimitive, ber.TagEnumerated, int64(code), "resultCode"))
	op.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, "", "matchedDN"))
	op.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, diag, "diagnosticMessage"))
	return ldapMessage(id, op)
}

func searchEntry(id int64, e fakeEntry) *ber.Packet {
	op := ber.Encode(ber.ClassApplication, ber.TypeConstructed, ldap.ApplicationSearchResultEntry, nil, "Entry")
	op.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, e.dn, "objectName"))
	attrs := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "attributes")
	for name, values := range e.attrs {
		attr := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSequence, nil, "attribute")
		attr.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, name, "type"))
		set := ber.Encode(ber.ClassUniversal, ber.TypeConstructed, ber.TagSet, nil, "values")
		for _, v := range values {
			set.AppendChild(ber.NewString(ber.ClassUniversal, ber.TypePrimitive, ber.TagOctetString, v, "value"))
		}
		attr.AppendChild(set)
		attrs.AppendChild(attr)
	}
	op.AppendChild(attrs)
	return ldapMessage(id, op)
}

var (
	jdoe = fakeEntry{
		dn:       "uid=jdoe,ou=people,dc=example,dc=org",
		password: "correct horse",
		attrs: map[string][]string{
			"uid":        {"jdoe"},
			"mail":       {"jdoe@example.org"},
			"cn":         {"John Doe"},
			"memberOf":   {"cn=admins,ou=groups,dc=example,dc=org", "cn=users,ou=groups,dc=example,dc=org"},
			"entryUUID":  {"5C4F7A1E-0D3B-4D3B-9C1B-1A2B3C4D5E6F"},
			"department": {"R&D"},
			"telephone":  {"1", "2"},
		},
	}
	adUser = fakeEntry{
		dn:       "CN=Ann Admin,OU=Staff,DC=example,DC=org",
		password: "pw",
		attrs: map[string][]string{
			"uid":        {"ann"},
			"objectGUID": {"\x01\x02\xab\xcd"},
		},
	}
	plainUser = fakeEntry{
		dn:       "UID=Plain,OU=People,DC=example,DC=org",
		password: "pw",
		attrs:    map[string][]string{"uid": {"plain"}},
	}
)

func dupEntries(uid string, n int) []fakeEntry {
	var out []fakeEntry
	for i := range n {
		out = append(out, fakeEntry{dn: "cn=" + uid + string(rune('a'+i)) + ",dc=example,dc=org", password: "pw", attrs: map[string][]string{"uid": {uid}}})
	}
	return out
}

func TestLDAPConfigDefaults(t *testing.T) {
	c := LDAPConfig{}.withDefaults()
	want := LDAPConfig{
		UserFilter:        "(&(objectClass=person)(uid={username}))",
		UsernameAttribute: "uid",
		EmailAttribute:    "mail",
		NameAttribute:     "cn",
		GroupAttribute:    "memberOf",
		Timeout:           10 * time.Second,
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("defaults = %+v\nwant %+v", c, want)
	}
	custom := LDAPConfig{UserFilter: "(sAMAccountName={username})", UsernameAttribute: "sAMAccountName", Timeout: time.Second}.withDefaults()
	if custom.UserFilter != "(sAMAccountName={username})" || custom.UsernameAttribute != "sAMAccountName" || custom.Timeout != time.Second {
		t.Errorf("custom values not kept: %+v", custom)
	}
}

func TestLDAPUserFilterEscaping(t *testing.T) {
	c := LDAPConfig{}.withDefaults()
	tests := map[string]string{
		"jdoe":                `(&(objectClass=person)(uid=jdoe))`,
		"*":                   `(&(objectClass=person)(uid=\2a))`,
		"admin)(uid=*":        `(&(objectClass=person)(uid=admin\29\28uid=\2a))`,
		`a*b(c)d\e` + "\x00f": `(&(objectClass=person)(uid=a\2ab\28c\29d\5ce\00f))`,
		"jörg":                `(&(objectClass=person)(uid=j\c3\b6rg))`,
	}
	for in, want := range tests {
		if got := c.userFilter(in); got != want {
			t.Errorf("userFilter(%q) = %s, want %s", in, got, want)
		}
		if _, err := ldap.CompileFilter(c.userFilter(in)); err != nil {
			t.Errorf("userFilter(%q) does not compile: %v", in, err)
		}
	}
	c = LDAPConfig{UserFilter: "(|(uid={username})(mail={username}))"}.withDefaults()
	if got, want := c.userFilter("x*"), `(|(uid=x\2a)(mail=x\2a))`; got != want {
		t.Errorf("every {username} must be replaced: %s, want %s", got, want)
	}
}

func TestLDAPRejectsEmptyCredentialsBeforeBinding(t *testing.T) {
	f := newFakeLDAP(t, jdoe)
	for _, tc := range []struct{ user, pass string }{{"jdoe", ""}, {"", "x"}, {"  ", "x"}} {
		if _, err := f.config().Authenticate(context.Background(), tc.user, tc.pass); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("Authenticate(%q, %q) = %v, want ErrInvalidCredentials", tc.user, tc.pass, err)
		}
	}
	if conns, _, _ := f.stats(); conns != 0 {
		t.Errorf("%d connections made, want none: an empty password must be refused before any bind", conns)
	}
}

func TestLDAPAuthenticate(t *testing.T) {
	f := newFakeLDAP(t, jdoe, adUser, plainUser)
	cfg := f.config()
	cfg.AttributeMap = map[string]string{"department": "department", "phone": "telephone", "none": "missing"}

	id, err := cfg.Authenticate(context.Background(), "jdoe", "correct horse")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	want := &Identity{
		Subject:     "5c4f7a1e-0d3b-4d3b-9c1b-1a2b3c4d5e6f",
		Username:    "jdoe",
		Email:       "jdoe@example.org",
		DisplayName: "John Doe",
		Groups:      []string{"cn=admins,ou=groups,dc=example,dc=org", "cn=users,ou=groups,dc=example,dc=org"},
		Attributes:  map[string]string{"department": "R&D", "phone": "1,2"},
	}
	if !reflect.DeepEqual(id, want) {
		t.Errorf("identity = %+v\nwant %+v", id, want)
	}
	_, binds, filters := f.stats()
	if wantBinds := []string{testServiceDN, jdoe.dn}; !reflect.DeepEqual(binds, wantBinds) {
		t.Errorf("binds = %q, want %q", binds, wantBinds)
	}
	if len(filters) != 1 || filters[0] != "(&(objectClass=person)(uid=jdoe))" {
		t.Errorf("filters = %q", filters)
	}

	if id, err := cfg.Authenticate(context.Background(), "ann", "pw"); err != nil || id.Subject != "0102abcd" {
		t.Errorf("objectGUID subject: %+v, %v; want hex 0102abcd", id, err)
	}
	if id, err := cfg.Authenticate(context.Background(), "plain", "pw"); err != nil || id.Subject != "uid=plain,ou=people,dc=example,dc=org" {
		t.Errorf("DN subject: %+v, %v; want the lowercased DN", id, err)
	}
}

func TestLDAPInvalidCredentials(t *testing.T) {
	entries := append([]fakeEntry{jdoe}, dupEntries("twin", 2)...)
	entries = append(entries, dupEntries("triplet", 3)...)
	f := newFakeLDAP(t, entries...)
	cfg := f.config()
	tests := []struct{ name, user, pass string }{
		{"wrong password", "jdoe", "wrong"},
		{"unknown user", "nobody", "x"},
		{"wildcard injection", "*", "correct horse"},
		{"filter injection", "jdoe)(uid=*", "correct horse"},
		{"two matches", "twin", "pw"},
		{"size limit exceeded", "triplet", "pw"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := cfg.Authenticate(context.Background(), tt.user, tt.pass); !errors.Is(err, ErrInvalidCredentials) {
				t.Errorf("Authenticate = %v, want ErrInvalidCredentials", err)
			}
		})
	}
	_, binds, filters := f.stats()
	for _, b := range binds {
		if b != testServiceDN {
			t.Errorf("bound as %q; only the service account should have bound", b)
		}
	}
	for _, flt := range filters {
		if strings.Contains(flt, "uid=*") {
			t.Errorf("unescaped wildcard reached the server: %s", flt)
		}
	}
}

func TestLDAPServiceAccountAndAnonymous(t *testing.T) {
	f := newFakeLDAP(t, jdoe)

	cfg := f.config()
	cfg.BindPassword = "wrong"
	if _, err := cfg.Authenticate(context.Background(), "jdoe", "correct horse"); err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("bad service password: err = %v, want a configuration error", err)
	}
	cfg.BindPassword = ""
	if err := cfg.Test(context.Background()); err == nil {
		t.Error("bind DN without password accepted (would be an unauthenticated bind)")
	}

	cfg = f.config()
	cfg.BindDN, cfg.BindPassword = "", ""
	if _, err := cfg.Authenticate(context.Background(), "jdoe", "correct horse"); err != nil {
		t.Errorf("anonymous search: %v", err)
	}
}

func TestLDAPTest(t *testing.T) {
	f := newFakeLDAP(t)
	if err := f.config().Test(context.Background()); err != nil {
		t.Errorf("Test: %v", err)
	}
	cfg := f.config()
	cfg.BaseDN = "dc=nowhere"
	if err := cfg.Test(context.Background()); err == nil {
		t.Error("Test accepted a base DN that does not exist")
	}

	for _, u := range []string{"http://x", "ldap://", "ldaps://h:1?x"} {
		cfg := f.config()
		cfg.URL = u
		cfg.StartTLS = strings.HasPrefix(u, "ldaps")
		if err := cfg.Test(context.Background()); err == nil {
			t.Errorf("Test accepted URL %q (StartTLS=%v)", u, cfg.StartTLS)
		}
	}
}

func TestLDAPContextCancel(t *testing.T) {
	// A server that accepts connections but never answers.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	cfg := LDAPConfig{URL: "ldap://" + ln.Addr().String(), BindDN: "cn=x", BindPassword: "y", BaseDN: "dc=x", Timeout: time.Minute}
	start := time.Now()
	if _, err := cfg.Authenticate(ctx, "u", "p"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Authenticate = %v, want context.DeadlineExceeded", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("Authenticate took %v after the context expired", d)
	}
}
