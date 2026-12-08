package sso

import (
	"bytes"
	"compress/flate"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"encoding/xml"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewjam/saml"
)

const (
	testSPEntityID = "https://webtop.example/saml/metadata"
	testACSURL     = "https://webtop.example/saml/acs"
	testSLOURL     = "https://webtop.example/saml/slo"
)

// testIdP is crewjam's IdentityProvider served in-process, with a fixed
// user session, the SP registered from its metadata, and participant
// tracking so that single logout can be exercised both ways.
type testIdP struct {
	t   *testing.T
	idp *saml.IdentityProvider
	srv *httptest.Server

	mu           sync.Mutex
	spMetadata   *saml.EntityDescriptor
	session      *saml.Session
	participants []saml.SessionParticipant
	invalidated  []string // NameIDs whose IdP session was ended
}

func newTestIdP(t *testing.T) *testIdP {
	t.Helper()
	keyPEM, certPEM, err := GenerateSPKeyPair("Test IdP")
	if err != nil {
		t.Fatal(err)
	}
	key, cert, err := parseKeyPair(keyPEM, certPEM)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(nil)
	base := &url.URL{Scheme: "http", Host: srv.Listener.Addr().String(), Path: "/"}
	now := time.Now()
	ti := &testIdP{
		t:   t,
		srv: srv,
		session: &saml.Session{
			ID:             "idp-session-1",
			CreateTime:     now,
			ExpireTime:     now.Add(time.Hour),
			Index:          "sidx-1",
			NameID:         "persistent-jdoe",
			NameIDFormat:   string(saml.PersistentNameIDFormat),
			UserName:       "jdoe",
			UserEmail:      "jdoe@example.com",
			UserCommonName: "John Doe",
			Groups:         []string{"staff"}, // sent as eduPersonAffiliation
			CustomAttributes: []saml.Attribute{
				{Name: "groups", Values: []saml.AttributeValue{{Type: "xs:string", Value: "/admins"}, {Type: "xs:string", Value: "users"}}},
				{Name: "urn:example:department", FriendlyName: "department", Values: []saml.AttributeValue{{Type: "xs:string", Value: "R&D"}}},
			},
		},
	}
	ti.idp = &saml.IdentityProvider{
		Key:                     key,
		Certificate:             cert,
		Logger:                  log.New(io.Discard, "", 0),
		MetadataURL:             *base.JoinPath("metadata"),
		SSOURL:                  *base.JoinPath("sso"),
		LogoutURL:               *base.JoinPath("slo"),
		ServiceProviderProvider: ti,
		SessionProvider:         ti,
		ResponseWriter:          ti,
	}
	srv.Config.Handler = ti.idp.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return ti
}

func (ti *testIdP) metadataURL() string { return ti.srv.URL + "/metadata" }

// register makes the IdP trust the SP described by s's metadata.
func (ti *testIdP) register(s *SAML) {
	ti.t.Helper()
	raw, err := s.Metadata()
	if err != nil {
		ti.t.Fatal(err)
	}
	var md saml.EntityDescriptor
	if err := xml.Unmarshal(raw, &md); err != nil {
		ti.t.Fatal(err)
	}
	ti.mu.Lock()
	ti.spMetadata = &md
	ti.mu.Unlock()
}

// GetServiceProvider implements saml.ServiceProviderProvider.
func (ti *testIdP) GetServiceProvider(_ *http.Request, id string) (*saml.EntityDescriptor, error) {
	ti.mu.Lock()
	defer ti.mu.Unlock()
	if ti.spMetadata == nil || ti.spMetadata.EntityID != id {
		return nil, os.ErrNotExist
	}
	return ti.spMetadata, nil
}

// GetSession implements saml.SessionProvider: the user is always logged in.
func (ti *testIdP) GetSession(http.ResponseWriter, *http.Request, *saml.IdpAuthnRequest) *saml.Session {
	return ti.session
}

// WriteResponse implements saml.ResponseWriter: it returns the HTTP-POST
// form as JSON instead of an auto-submitting HTML page.
func (ti *testIdP) WriteResponse(w http.ResponseWriter, req *saml.IdpAuthnRequest) error {
	form, err := req.PostBinding()
	if err != nil {
		return err
	}
	writeJSON(w, form)
	return nil
}

// InvalidateSession implements saml.SessionInvalidator.
func (ti *testIdP) InvalidateSession(_ http.ResponseWriter, _ *http.Request, req *saml.IdpLogoutRequest) error {
	ti.mu.Lock()
	defer ti.mu.Unlock()
	if req.MatchesSession(ti.session) {
		ti.invalidated = append(ti.invalidated, req.Request.NameID.Value)
	}
	return nil
}

// AddSessionParticipant implements saml.SessionParticipantTracker.
func (ti *testIdP) AddSessionParticipant(_ *http.Request, _ *saml.Session, p saml.SessionParticipant) error {
	ti.mu.Lock()
	defer ti.mu.Unlock()
	ti.participants = append(ti.participants, p)
	return nil
}

// SessionParticipants implements saml.SessionParticipantTracker.
func (ti *testIdP) SessionParticipants(_ *http.Request, match func(*saml.Session) bool) ([]saml.SessionParticipant, error) {
	ti.mu.Lock()
	defer ti.mu.Unlock()
	if !match(ti.session) {
		return nil, nil
	}
	return append([]saml.SessionParticipant(nil), ti.participants...), nil
}

func testSAMLConfig(t *testing.T) SAMLConfig {
	t.Helper()
	keyPEM, certPEM, err := GenerateSPKeyPair("webtop")
	if err != nil {
		t.Fatal(err)
	}
	return SAMLConfig{
		EntityID:          testSPEntityID,
		ACSURL:            testACSURL,
		SLOURL:            testSLOURL,
		UsernameAttribute: "uid",
		AttributeMap:      map[string]string{"department": "department", "affiliation": "eduPersonAffiliation"},
		SignRequests:      true,
		SingleLogout:      true,
		KeyPEM:            keyPEM,
		CertPEM:           certPEM,
	}
}

// newTestSAML returns an SP configured from the IdP's metadata URL and
// registered at the IdP.
func newTestSAML(t *testing.T, ti *testIdP, cfg SAMLConfig) *SAML {
	t.Helper()
	cfg.IDPMetadataURL = ti.metadataURL()
	s, err := NewSAML(context.Background(), cfg, ti.srv.Client())
	if err != nil {
		t.Fatalf("NewSAML: %v", err)
	}
	ti.register(s)
	return s
}

// ssoLogin sends an AuthnRequest to the IdP and returns the request ID and
// the HTTP-POST form the IdP answers with.
func ssoLogin(t *testing.T, ti *testIdP, s *SAML) (requestID string, form saml.IdpAuthnRequestForm) {
	t.Helper()
	redirectURL, requestID, err := s.AuthnRequestURL("relay-1")
	if err != nil {
		t.Fatalf("AuthnRequestURL: %v", err)
	}
	resp, err := ti.srv.Client().Get(redirectURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("IdP SSO: %s: %s", resp.Status, body)
	}
	if err := json.Unmarshal(body, &form); err != nil {
		t.Fatalf("IdP SSO response: %v: %s", err, body)
	}
	return requestID, form
}

// acsRequest is the browser's POST of form to the ACS endpoint.
func acsRequest(form saml.IdpAuthnRequestForm) *http.Request {
	body := url.Values{"SAMLResponse": {form.SAMLResponse}, "RelayState": {form.RelayState}}.Encode()
	r := httptest.NewRequest(http.MethodPost, form.URL, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}

// inflate decodes a deflated, base64-encoded HTTP-Redirect message.
func inflate(t *testing.T, encoded string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(flate.NewReader(bytes.NewReader(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestGenerateSPKeyPair(t *testing.T) {
	keyPEM, certPEM, err := GenerateSPKeyPair("webtop.example")
	if err != nil {
		t.Fatal(err)
	}
	key, cert, err := parseKeyPair(keyPEM, certPEM)
	if err != nil {
		t.Fatalf("parseKeyPair: %v", err)
	}
	if key.N.BitLen() != 2048 {
		t.Errorf("key size = %d, want 2048", key.N.BitLen())
	}
	if cert.Subject.CommonName != "webtop.example" {
		t.Errorf("CN = %q", cert.Subject.CommonName)
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		t.Errorf("certificate is not self-signed: %v", err)
	}
	want := time.Now().AddDate(10, 0, 0)
	if d := cert.NotAfter.Sub(want); d < -24*time.Hour || d > 24*time.Hour {
		t.Errorf("NotAfter = %v, want about %v", cert.NotAfter, want)
	}

	// PKCS #1 keys are accepted too; mismatched pairs are not.
	pkcs1 := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if _, _, err := parseKeyPair(pkcs1, certPEM); err != nil {
		t.Errorf("PKCS #1 key: %v", err)
	}
	otherKey, _, err := GenerateSPKeyPair("")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseKeyPair(otherKey, certPEM); err == nil {
		t.Error("parseKeyPair accepted a certificate of another key")
	}
}

func TestSAMLMetadataAndAuthnRequest(t *testing.T) {
	ti := newTestIdP(t)
	idpXML, err := xml.Marshal(ti.idp.Metadata())
	if err != nil {
		t.Fatal(err)
	}
	cfg := testSAMLConfig(t)
	cfg.IDPMetadataXML = string(idpXML) // no network: hc nil
	s, err := NewSAML(context.Background(), cfg, nil)
	if err != nil {
		t.Fatalf("NewSAML: %v", err)
	}

	md, err := s.Metadata()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`entityID="` + testSPEntityID + `"`,
		`Location="` + testACSURL + `"`,
		`Location="` + testSLOURL + `"`,
		`AuthnRequestsSigned="true"`,
		`urn:oasis:names:tc:SAML:2.0:bindings:HTTP-POST`,
		`<KeyDescriptor use="signing">`,
		`X509Certificate`,
	} {
		if !bytes.Contains(md, []byte(want)) {
			t.Errorf("metadata lacks %s:\n%s", want, md)
		}
	}
	if bytes.Contains(md, []byte("validUntil")) {
		t.Error("metadata has a validUntil: the copy pasted into the IdP would expire")
	}
	if bytes.Contains(md, []byte("HTTP-Artifact")) {
		t.Error("metadata advertises the artifact binding, which ParseResponse refuses")
	}

	redirectURL, requestID, err := s.AuthnRequestURL("relay-1")
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(redirectURL)
	if err != nil {
		t.Fatal(err)
	}
	if got := u.Scheme + "://" + u.Host + u.Path; got != ti.srv.URL+"/sso" {
		t.Errorf("AuthnRequest goes to %q, want the IdP SSO URL", got)
	}
	q := u.Query()
	if q.Get("RelayState") != "relay-1" || q.Get("Signature") == "" || q.Get("SigAlg") != rsaSHA256 {
		t.Errorf("query = %v, want RelayState and an RSA-SHA256 signature", q)
	}
	if !strings.HasPrefix(requestID, "id-") {
		t.Errorf("request ID = %q", requestID)
	}
	authn := inflate(t, q.Get("SAMLRequest"))
	for _, want := range []string{`ID="` + requestID + `"`, `AssertionConsumerServiceURL="` + testACSURL + `"`, testSPEntityID} {
		if !strings.Contains(authn, want) {
			t.Errorf("AuthnRequest lacks %s:\n%s", want, authn)
		}
	}

	if err := s.Test(context.Background()); err != nil {
		t.Errorf("Test: %v", err)
	}
}

func TestSAMLLoginRoundTrip(t *testing.T) {
	ti := newTestIdP(t)
	s := newTestSAML(t, ti, testSAMLConfig(t))
	requestID, form := ssoLogin(t, ti, s)
	if form.URL != testACSURL || form.RelayState != "relay-1" {
		t.Fatalf("IdP form = %+v", form)
	}
	if xmlResp, _ := base64.StdEncoding.DecodeString(form.SAMLResponse); !bytes.Contains(xmlResp, []byte("EncryptedAssertion")) {
		t.Error("the IdP did not encrypt the assertion to the SP certificate")
	}

	id, err := s.ParseResponse(acsRequest(form), []string{"id-other", requestID})
	if err != nil {
		t.Fatalf("ParseResponse: %v", err)
	}
	want := &Identity{
		Subject:      "persistent-jdoe",
		Username:     "jdoe",
		Email:        "jdoe@example.com",
		DisplayName:  "John Doe",
		Groups:       []string{"/admins", "users"},
		Attributes:   map[string]string{"department": "R&D", "affiliation": "staff"},
		SessionID:    "sidx-1",
		NameID:       "persistent-jdoe",
		NameIDFormat: string(saml.PersistentNameIDFormat),
	}
	if !reflect.DeepEqual(id, want) {
		t.Errorf("identity = %+v\nwant %+v", id, want)
	}

	if _, err := s.ParseResponse(acsRequest(form), []string{"id-wrong"}); err == nil || !strings.Contains(err.Error(), "InResponseTo") {
		t.Errorf("ParseResponse with a wrong request ID: err = %v, want an InResponseTo mismatch", err)
	}
	if _, err := s.ParseResponse(acsRequest(form), nil); err == nil {
		t.Error("ParseResponse accepted an unsolicited response")
	}

	// A response for another SP (audience) is refused.
	cfg := testSAMLConfig(t)
	cfg.EntityID = "https://other.example/saml/metadata"
	other := newTestSAML(t, ti, cfg)
	if _, err := other.ParseResponse(acsRequest(form), []string{requestID}); err == nil {
		t.Error("another SP accepted the response")
	}

	r := httptest.NewRequest(http.MethodPost, testACSURL, strings.NewReader("SAMLart=AAQ"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if _, err := s.ParseResponse(r, []string{requestID}); err == nil {
		t.Error("ParseResponse accepted an artifact")
	}
}

func TestSAMLSPInitiatedLogout(t *testing.T) {
	ti := newTestIdP(t)
	s := newTestSAML(t, ti, testSAMLConfig(t))
	requestID, form := ssoLogin(t, ti, s)
	id, err := s.ParseResponse(acsRequest(form), []string{requestID})
	if err != nil {
		t.Fatal(err)
	}

	logoutURL, err := s.LogoutRequestURL(id.NameID, id.NameIDFormat, id.SessionID, "relay-lo")
	if err != nil {
		t.Fatalf("LogoutRequestURL: %v", err)
	}
	if !strings.HasPrefix(logoutURL, ti.srv.URL+"/slo?") {
		t.Fatalf("LogoutRequest goes to %q", logoutURL)
	}
	lr := inflate(t, mustQuery(t, logoutURL).Get("SAMLRequest"))
	for _, want := range []string{`Format="` + string(saml.PersistentNameIDFormat) + `"`, ">persistent-jdoe<", ">sidx-1<"} {
		if !strings.Contains(lr, want) {
			t.Errorf("LogoutRequest lacks %s:\n%s", want, lr)
		}
	}

	// The IdP verifies our signature, ends its session and redirects back
	// with a signed LogoutResponse.
	rec := httptest.NewRecorder()
	ti.idp.ServeSLO(rec, httptest.NewRequest(http.MethodGet, logoutURL, nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("IdP SLO: %d %s", rec.Code, rec.Body)
	}
	if want := []string{"persistent-jdoe"}; !reflect.DeepEqual(ti.invalidated, want) {
		t.Errorf("IdP ended sessions %q, want %q", ti.invalidated, want)
	}
	location := rec.Header().Get("Location")
	if !strings.HasPrefix(location, testSLOURL+"?") || mustQuery(t, location).Get("RelayState") != "relay-lo" {
		t.Fatalf("IdP redirects to %q", location)
	}

	isResponse, nameID, _, redirect, err := s.HandleSLO(httptest.NewRequest(http.MethodGet, location, nil))
	if err != nil || !isResponse || nameID != "" || redirect != "" {
		t.Errorf("HandleSLO(LogoutResponse) = %v, %q, %q, %v", isResponse, nameID, redirect, err)
	}

	tampered := strings.Replace(location, "Signature=", "Signature=AAAA", 1)
	if isResponse, _, _, _, err := s.HandleSLO(httptest.NewRequest(http.MethodGet, tampered, nil)); err == nil || !isResponse {
		t.Errorf("HandleSLO accepted a LogoutResponse with a bad signature (isResponse=%v)", isResponse)
	}
}

func TestSAMLIdPInitiatedLogout(t *testing.T) {
	ti := newTestIdP(t)
	s := newTestSAML(t, ti, testSAMLConfig(t))
	requestID, form := ssoLogin(t, ti, s) // records the SP as a session participant
	if _, err := s.ParseResponse(acsRequest(form), []string{requestID}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	ti.idp.StartLogout(rec, httptest.NewRequest(http.MethodGet, ti.srv.URL+"/logout", nil), ti.session, "")
	location := rec.Header().Get("Location")
	if rec.Code != http.StatusFound || !strings.HasPrefix(location, testSLOURL+"?") {
		t.Fatalf("IdP StartLogout: %d, Location %q, body %s", rec.Code, location, rec.Body)
	}

	unsigned := mustQuery(t, location)
	unsigned.Del("Signature")
	unsigned.Del("SigAlg")
	if _, _, _, _, err := s.HandleSLO(httptest.NewRequest(http.MethodGet, testSLOURL+"?"+unsigned.Encode(), nil)); err == nil {
		t.Error("HandleSLO accepted an unsigned LogoutRequest")
	}

	isResponse, nameID, sessionIndex, redirect, err := s.HandleSLO(httptest.NewRequest(http.MethodGet, location, nil))
	if err != nil {
		t.Fatalf("HandleSLO(LogoutRequest): %v", err)
	}
	if isResponse || nameID != "persistent-jdoe" || sessionIndex != "sidx-1" {
		t.Errorf("HandleSLO = %v, %q, %q; want a request for persistent-jdoe/sidx-1", isResponse, nameID, sessionIndex)
	}
	if !strings.HasPrefix(redirect, ti.srv.URL+"/slo?") || mustQuery(t, redirect).Get("Signature") == "" {
		t.Fatalf("LogoutResponse redirect = %q, want a signed message to the IdP SLO URL", redirect)
	}

	// The IdP accepts our LogoutResponse and completes the logout.
	back := httptest.NewRequest(http.MethodGet, redirect, nil)
	for _, c := range rec.Result().Cookies() {
		back.AddCookie(c)
	}
	rec = httptest.NewRecorder()
	ti.idp.ServeSLO(rec, back)
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.Contains(body, "You have been logged out") || strings.Contains(body, "could not be confirmed") {
		t.Errorf("IdP did not accept our LogoutResponse: %d %s", rec.Code, body)
	}
}

func TestSAMLSingleLogoutDisabled(t *testing.T) {
	ti := newTestIdP(t)
	cfg := testSAMLConfig(t)
	cfg.SingleLogout = false
	s := newTestSAML(t, ti, cfg)
	if u, err := s.LogoutRequestURL("n", "", "", ""); u != "" || err != nil {
		t.Errorf("LogoutRequestURL = %q, %v; want empty", u, err)
	}
	if _, _, _, _, err := s.HandleSLO(httptest.NewRequest(http.MethodGet, testSLOURL+"?SAMLRequest=x", nil)); err == nil {
		t.Error("HandleSLO worked with single logout disabled")
	}
	if md, _ := s.Metadata(); bytes.Contains(md, []byte("SingleLogoutService")) {
		t.Error("metadata advertises SLO although it is disabled")
	}
}

func TestNewSAMLValidation(t *testing.T) {
	ti := newTestIdP(t)
	valid := testSAMLConfig(t)
	valid.IDPMetadataURL = ti.metadataURL()
	tests := []struct {
		name   string
		change func(*SAMLConfig)
	}{
		{"no entity ID", func(c *SAMLConfig) { c.EntityID = "" }},
		{"relative ACS URL", func(c *SAMLConfig) { c.ACSURL = "/saml/acs" }},
		{"SLO without URL", func(c *SAMLConfig) { c.SLOURL = "" }},
		{"no key", func(c *SAMLConfig) { c.KeyPEM = nil }},
		{"no metadata", func(c *SAMLConfig) { c.IDPMetadataURL = "" }},
		{"metadata 404", func(c *SAMLConfig) { c.IDPMetadataURL = ti.srv.URL + "/nope" }},
		{"metadata not XML", func(c *SAMLConfig) { c.IDPMetadataXML = "{}" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.change(&cfg)
			if _, err := NewSAML(context.Background(), cfg, ti.srv.Client()); err == nil {
				t.Error("NewSAML accepted the configuration")
			}
		})
	}
}

func TestParseIDPMetadataAggregate(t *testing.T) {
	ti := newTestIdP(t)
	idpXML, err := xml.Marshal(ti.idp.Metadata())
	if err != nil {
		t.Fatal(err)
	}
	sp := `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://sp.example"><SPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol"></SPSSODescriptor></EntityDescriptor>`
	wrap := func(entities ...string) []byte {
		return []byte(`<EntitiesDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata">` + strings.Join(entities, "") + `</EntitiesDescriptor>`)
	}
	md, err := parseIDPMetadata(wrap(sp, string(idpXML)))
	if err != nil {
		t.Fatalf("aggregate with one IdP: %v", err)
	}
	if md.EntityID != ti.metadataURL() {
		t.Errorf("EntityID = %q", md.EntityID)
	}
	if _, err := parseIDPMetadata(wrap(string(idpXML), string(idpXML))); err == nil {
		t.Error("aggregate with two IdPs accepted")
	}
	if _, err := parseIDPMetadata([]byte(sp)); err == nil {
		t.Error("SP metadata accepted as IdP metadata")
	}
}

func TestSAMLIdentityFromAssertion(t *testing.T) {
	attr := func(name, friendly string, values ...string) saml.Attribute {
		a := saml.Attribute{Name: name, FriendlyName: friendly}
		for _, v := range values {
			a.Values = append(a.Values, saml.AttributeValue{Value: v})
		}
		return a
	}
	assertion := func(format, nameID string, attrs ...saml.Attribute) *saml.Assertion {
		return &saml.Assertion{
			Subject:             &saml.Subject{NameID: &saml.NameID{Format: format, Value: nameID}},
			AttributeStatements: []saml.AttributeStatement{{Attributes: attrs}},
		}
	}
	transient := string(saml.TransientNameIDFormat)

	s := &SAML{cfg: SAMLConfig{UsernameAttribute: "username"}}
	id, err := s.identityFromAssertion(assertion(transient, "_tmp123",
		attr("username", "", "alice"),
		attr("http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress", "", "alice@example.com"),
		attr("memberOf", "", "cn=a,dc=x", "cn=b,dc=x")))
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "alice" || id.Username != "alice" || id.NameID != "_tmp123" {
		t.Errorf("transient NameID: subject=%q username=%q nameID=%q, want the username as subject", id.Subject, id.Username, id.NameID)
	}
	if id.Email != "alice@example.com" || !reflect.DeepEqual(id.Groups, []string{"cn=a,dc=x", "cn=b,dc=x"}) {
		t.Errorf("default attribute lookup: email=%q groups=%q", id.Email, id.Groups)
	}

	s = &SAML{cfg: SAMLConfig{GroupsAttribute: "Role"}}
	id, err = s.identityFromAssertion(assertion(string(saml.EmailAddressNameIDFormat), "bob@example.com",
		attr("urn:oid:x", "Role", "ops"), attr("groups", "", "ignored")))
	if err != nil {
		t.Fatal(err)
	}
	if id.Subject != "bob@example.com" || id.Username != "bob@example.com" || !reflect.DeepEqual(id.Groups, []string{"ops"}) {
		t.Errorf("NameID as username: %+v", id)
	}

	if _, err := (&SAML{}).identityFromAssertion(assertion(transient, "_tmp")); err == nil {
		t.Error("identity without a username accepted")
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}
