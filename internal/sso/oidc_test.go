package sso

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

const (
	testClientID     = "webtop"
	testClientSecret = "s3cret"
	testRedirectURL  = "https://webtop.example/auth/oidc/callback"
	testAccessToken  = "at-123"
	testCode         = "code-1"
)

// fakeOP is an in-process OpenID provider: discovery, JWKS, token,
// userinfo and end-session endpoints, signing RS256 tokens.
type fakeOP struct {
	t      *testing.T
	srv    *httptest.Server
	signer jose.Signer
	jwks   jose.JSONWebKeySet

	mu            sync.Mutex
	challenge     string         // PKCE challenge expected at /token
	idClaims      map[string]any // claims of the next id_token
	userinfo      map[string]any // userinfo response
	userinfoCalls int
	noEndSession  bool
}

func newFakeOP(t *testing.T) *fakeOP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	op := &fakeOP{
		t:      t,
		signer: signer,
		jwks: jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
			{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"},
		}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", op.discovery)
	mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, op.jwks) })
	mux.HandleFunc("POST /token", op.token)
	mux.HandleFunc("GET /userinfo", op.userinfoHandler)
	op.srv = httptest.NewServer(mux)
	t.Cleanup(op.srv.Close)
	return op
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (op *fakeOP) discovery(w http.ResponseWriter, _ *http.Request) {
	base := op.srv.URL
	doc := map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/authorize",
		"token_endpoint":                        base + "/token",
		"jwks_uri":                              base + "/jwks",
		"userinfo_endpoint":                     base + "/userinfo",
		"id_token_signing_alg_values_supported": []string{"RS256"},
	}
	op.mu.Lock()
	if !op.noEndSession {
		doc["end_session_endpoint"] = base + "/logout?realm=x"
	}
	op.mu.Unlock()
	writeJSON(w, doc)
}

func (op *fakeOP) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if id != testClientID || secret != testClientSecret {
		w.WriteHeader(http.StatusUnauthorized)
		writeJSON(w, map[string]string{"error": "invalid_client"})
		return
	}
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	op.mu.Lock()
	challenge, claims := op.challenge, op.idClaims
	op.mu.Unlock()
	if r.PostForm.Get("grant_type") != "authorization_code" ||
		r.PostForm.Get("code") != testCode ||
		r.PostForm.Get("redirect_uri") != testRedirectURL ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		w.WriteHeader(http.StatusBadRequest)
		writeJSON(w, map[string]string{"error": "invalid_grant"})
		return
	}
	writeJSON(w, map[string]any{
		"access_token": testAccessToken,
		"token_type":   "Bearer",
		"expires_in":   300,
		"id_token":     op.sign(claims),
	})
}

func (op *fakeOP) userinfoHandler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+testAccessToken {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	op.mu.Lock()
	op.userinfoCalls++
	info := op.userinfo
	op.mu.Unlock()
	writeJSON(w, info)
}

// with runs f with op locked, for tests that change op's state.
func (op *fakeOP) with(f func()) {
	op.mu.Lock()
	defer op.mu.Unlock()
	f()
}

// calls returns how many times userinfo was called.
func (op *fakeOP) calls() int {
	op.mu.Lock()
	defer op.mu.Unlock()
	return op.userinfoCalls
}

// sign returns a compact RS256 JWT carrying claims.
func (op *fakeOP) sign(claims map[string]any) string {
	op.t.Helper()
	payload, err := json.Marshal(claims)
	if err != nil {
		op.t.Fatal(err)
	}
	op.mu.Lock()
	signer := op.signer
	op.mu.Unlock()
	jws, err := signer.Sign(payload)
	if err != nil {
		op.t.Fatal(err)
	}
	raw, err := jws.CompactSerialize()
	if err != nil {
		op.t.Fatal(err)
	}
	return raw
}

// claims returns valid id_token claims for nonce, with extra merged in
// (a nil value deletes the claim).
func (op *fakeOP) claims(nonce string, extra map[string]any) map[string]any {
	now := time.Now()
	c := map[string]any{
		"iss":   op.srv.URL,
		"aud":   testClientID,
		"sub":   "user-1",
		"iat":   now.Unix(),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"nonce": nonce,
	}
	for k, v := range extra {
		if v == nil {
			delete(c, k)
		} else {
			c[k] = v
		}
	}
	return c
}

func newTestOIDC(t *testing.T, op *fakeOP, cfg OIDCConfig) *OIDC {
	t.Helper()
	cfg.Issuer = op.srv.URL
	cfg.ClientID = testClientID
	cfg.ClientSecret = testClientSecret
	rp, err := NewOIDC(context.Background(), cfg, testRedirectURL, op.srv.Client())
	if err != nil {
		t.Fatalf("NewOIDC: %v", err)
	}
	return rp
}

// login runs AuthCodeURL + Exchange with the given id_token claims and
// returns the identity and the authorization URL's query.
func login(t *testing.T, op *fakeOP, rp *OIDC, nonce string, claims map[string]any) (*Identity, url.Values, error) {
	t.Helper()
	verifier := NewPKCEVerifier()
	u, err := url.Parse(rp.AuthCodeURL("state-1", nonce, verifier))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	op.mu.Lock()
	op.challenge = q.Get("code_challenge")
	op.idClaims = claims
	op.mu.Unlock()
	id, err := rp.Exchange(context.Background(), testCode, verifier, nonce)
	return id, q, err
}

func TestOIDCHappyPath(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{
		Scopes: []string{"profile", "email", "groups"},
		AttributeClaims: map[string]string{
			"department": "department",
			"employee":   "employee_number",
			"contractor": "contractor",
			"roles":      "realm_access.roles",
			"missing":    "nope",
		},
	})
	claims := op.claims("n-1", map[string]any{
		"preferred_username": "jdoe",
		"email":              "jdoe@example.com",
		"name":               "John Doe",
		"groups":             []string{"/admins", "users", "users"},
		"sid":                "sess-1",
		"department":         "R&D",
		"employee_number":    12345,
		"contractor":         true,
		"realm_access":       map[string]any{"roles": []string{"a", "b"}},
	})
	id, q, err := login(t, op, rp, "n-1", claims)
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}

	wantQuery := map[string]string{
		"response_type":         "code",
		"client_id":             testClientID,
		"redirect_uri":          testRedirectURL,
		"scope":                 "openid profile email groups",
		"state":                 "state-1",
		"nonce":                 "n-1",
		"code_challenge_method": "S256",
	}
	for k, want := range wantQuery {
		if got := q.Get(k); got != want {
			t.Errorf("auth URL %s = %q, want %q", k, got, want)
		}
	}
	if q.Get("code_challenge") == "" {
		t.Error("auth URL has no code_challenge")
	}

	want := &Identity{
		Subject:     "user-1",
		Username:    "jdoe",
		Email:       "jdoe@example.com",
		DisplayName: "John Doe",
		Groups:      []string{"/admins", "users"},
		Attributes: map[string]string{
			"department": "R&D",
			"employee":   "12345",
			"contractor": "true",
			"roles":      "a,b",
		},
		SessionID: "sess-1",
		IDToken:   id.IDToken,
	}
	if !reflect.DeepEqual(id, want) {
		t.Errorf("identity = %+v\nwant %+v", id, want)
	}
	if id.IDToken == "" {
		t.Error("IDToken not set")
	}
	if n := op.calls(); n != 0 {
		t.Errorf("userinfo called %d times, want 0 (id_token had every claim)", n)
	}
}

func TestOIDCUserInfoMerge(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	op.with(func() {
		op.userinfo = map[string]any{
			"sub":                "user-1",
			"preferred_username": "jdoe",
			"email":              "jdoe@example.com",
			"name":               "From Userinfo",
			"groups":             "Domain Admins, users",
		}
	})
	id, _, err := login(t, op, rp, "n-1", op.claims("n-1", map[string]any{"name": "From ID Token"}))
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if n := op.calls(); n != 1 {
		t.Errorf("userinfo called %d times, want 1", n)
	}
	if id.Username != "jdoe" || id.Email != "jdoe@example.com" {
		t.Errorf("username/email = %q/%q, want merged from userinfo", id.Username, id.Email)
	}
	if id.DisplayName != "From ID Token" {
		t.Errorf("DisplayName = %q, want the id_token's value to win", id.DisplayName)
	}
	if want := []string{"Domain Admins", "users"}; !reflect.DeepEqual(id.Groups, want) {
		t.Errorf("Groups = %q, want %q", id.Groups, want)
	}
}

func TestOIDCUsernameFallsBackToEmailThenSubject(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	op.with(func() { op.userinfo = map[string]any{"sub": "user-1"} })

	id, _, err := login(t, op, rp, "n-1", op.claims("n-1", map[string]any{"email": "a@example.com"}))
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if id.Username != "a@example.com" {
		t.Errorf("Username = %q, want the email", id.Username)
	}

	id, _, err = login(t, op, rp, "n-2", op.claims("n-2", nil))
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if id.Username != "user-1" {
		t.Errorf("Username = %q, want the subject", id.Username)
	}
}

func TestOIDCRejectsUserInfoSubjectMismatch(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	op.with(func() { op.userinfo = map[string]any{"sub": "someone-else", "preferred_username": "admin"} })
	if _, _, err := login(t, op, rp, "n-1", op.claims("n-1", nil)); err == nil || !strings.Contains(err.Error(), "subject") {
		t.Fatalf("Exchange error = %v, want userinfo subject mismatch", err)
	}
}

func TestOIDCRejectsBadTokens(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	op.with(func() { op.userinfo = map[string]any{"sub": "user-1"} })
	past := time.Now().Add(-time.Hour)
	tests := []struct {
		name    string
		claims  map[string]any
		wantErr string
	}{
		{"wrong nonce", op.claims("other-nonce", nil), "nonce"},
		{"missing nonce", op.claims("n-1", map[string]any{"nonce": nil}), "nonce"},
		{"expired", op.claims("n-1", map[string]any{"exp": past.Unix(), "iat": past.Add(-time.Minute).Unix()}), "expired"},
		{"wrong audience", op.claims("n-1", map[string]any{"aud": "other-client"}), "audience"},
		{"wrong issuer", op.claims("n-1", map[string]any{"iss": "https://evil.example"}), "issued by a different provider"},
		{"foreign azp", op.claims("n-1", map[string]any{"aud": []string{testClientID, "x"}, "azp": "x"}), "azp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := login(t, op, rp, "n-1", tt.claims)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Exchange error = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

func TestOIDCRejectsWrongPKCEVerifier(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	u, _ := url.Parse(rp.AuthCodeURL("s", "n-1", NewPKCEVerifier()))
	claims := op.claims("n-1", nil)
	op.with(func() {
		op.challenge = u.Query().Get("code_challenge")
		op.idClaims = claims
	})
	if _, err := rp.Exchange(context.Background(), testCode, NewPKCEVerifier(), "n-1"); err == nil {
		t.Fatal("Exchange accepted a verifier that does not match the challenge")
	}
}

func TestOIDCRejectsForgedSignature(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	forger := newFakeOP(t) // same kid "k1", different key
	// The real OP's token endpoint now serves tokens signed with the
	// forger's key, which is not in the JWKS.
	op.with(func() { op.signer = forger.signer })
	if _, _, err := login(t, op, rp, "n-1", op.claims("n-1", nil)); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("Exchange error = %v, want a signature failure", err)
	}
}

func TestOIDCEndSessionURL(t *testing.T) {
	op := newFakeOP(t)

	if got := newTestOIDC(t, op, OIDCConfig{}).EndSessionURL("idt", "https://webtop.example/", "st"); got != "" {
		t.Errorf("EndSessionURL with SingleLogout off = %q, want empty", got)
	}

	rp := newTestOIDC(t, op, OIDCConfig{SingleLogout: true})
	u, err := url.Parse(rp.EndSessionURL("idt", "https://webtop.example/", "st"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := u.Scheme+"://"+u.Host+u.Path, op.srv.URL+"/logout"; got != want {
		t.Errorf("end session endpoint = %q, want %q", got, want)
	}
	want := url.Values{
		"realm":                    {"x"},
		"client_id":                {testClientID},
		"id_token_hint":            {"idt"},
		"post_logout_redirect_uri": {"https://webtop.example/"},
		"state":                    {"st"},
	}
	if !reflect.DeepEqual(u.Query(), want) {
		t.Errorf("query = %v, want %v", u.Query(), want)
	}

	u, _ = url.Parse(rp.EndSessionURL("", "", ""))
	if q := u.Query(); q.Has("id_token_hint") || q.Has("state") || q.Get("client_id") != testClientID {
		t.Errorf("empty arguments: query = %v, want only client_id and realm", q)
	}

	op.with(func() { op.noEndSession = true })
	if got := newTestOIDC(t, op, OIDCConfig{SingleLogout: true}).EndSessionURL("idt", "", ""); got != "" {
		t.Errorf("EndSessionURL without end_session_endpoint = %q, want empty", got)
	}
}

func TestOIDCVerifyLogoutToken(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{SingleLogout: true})
	const event = "http://schemas.openid.net/event/backchannel-logout"
	logoutClaims := func(extra map[string]any) map[string]any {
		now := time.Now()
		c := map[string]any{
			"iss":    op.srv.URL,
			"aud":    testClientID,
			"iat":    now.Unix(),
			"exp":    now.Add(2 * time.Minute).Unix(),
			"jti":    "jti-1",
			"sub":    "user-1",
			"sid":    "sess-1",
			"events": map[string]any{event: map[string]any{}},
		}
		for k, v := range extra {
			if v == nil {
				delete(c, k)
			} else {
				c[k] = v
			}
		}
		return c
	}

	sub, sid, err := rp.VerifyLogoutToken(context.Background(), op.sign(logoutClaims(nil)))
	if err != nil {
		t.Fatalf("VerifyLogoutToken: %v", err)
	}
	if sub != "user-1" || sid != "sess-1" {
		t.Errorf("got sub=%q sid=%q, want user-1/sess-1", sub, sid)
	}
	if sub, sid, err := rp.VerifyLogoutToken(context.Background(), op.sign(logoutClaims(map[string]any{"sub": nil}))); err != nil || sub != "" || sid != "sess-1" {
		t.Errorf("sid-only token: sub=%q sid=%q err=%v", sub, sid, err)
	}

	forger := newFakeOP(t)
	rejects := []struct {
		name string
		raw  string
	}{
		{"nonce present", op.sign(logoutClaims(map[string]any{"nonce": "n"}))},
		{"no events claim", op.sign(logoutClaims(map[string]any{"events": nil}))},
		{"other event", op.sign(logoutClaims(map[string]any{"events": map[string]any{"urn:other": map[string]any{}}}))},
		{"no sub nor sid", op.sign(logoutClaims(map[string]any{"sub": nil, "sid": nil}))},
		{"no iat", op.sign(logoutClaims(map[string]any{"iat": nil}))},
		{"iat in the future", op.sign(logoutClaims(map[string]any{"iat": time.Now().Add(time.Hour).Unix()}))},
		{"wrong audience", op.sign(logoutClaims(map[string]any{"aud": "other"}))},
		{"wrong issuer", op.sign(logoutClaims(map[string]any{"iss": "https://evil.example"}))},
		{"expired", op.sign(logoutClaims(map[string]any{"exp": time.Now().Add(-time.Minute).Unix()}))},
		{"forged signature", forger.sign(logoutClaims(nil))},
		{"id token", op.sign(op.claims("n-1", nil))},
		{"empty", ""},
	}
	for _, tt := range rejects {
		t.Run(tt.name, func(t *testing.T) {
			if _, _, err := rp.VerifyLogoutToken(context.Background(), tt.raw); err == nil {
				t.Fatal("VerifyLogoutToken accepted the token")
			}
		})
	}
}

func TestOIDCDiscoveryAndTest(t *testing.T) {
	op := newFakeOP(t)
	rp := newTestOIDC(t, op, OIDCConfig{})
	if err := rp.Test(context.Background()); err != nil {
		t.Errorf("Test: %v", err)
	}

	_, err := NewOIDC(context.Background(), OIDCConfig{Issuer: op.srv.URL + "/other", ClientID: testClientID}, testRedirectURL, op.srv.Client())
	if err == nil {
		t.Error("NewOIDC accepted an issuer whose discovery fails")
	}
	if _, err := NewOIDC(context.Background(), OIDCConfig{Issuer: op.srv.URL}, testRedirectURL, nil); err == nil {
		t.Error("NewOIDC accepted an empty client ID")
	}
}

func TestOIDCConfigDefaults(t *testing.T) {
	c := OIDCConfig{Scopes: []string{"email", "openid", "email"}}.withDefaults()
	if want := []string{"openid", "email"}; !reflect.DeepEqual(c.Scopes, want) {
		t.Errorf("Scopes = %q, want %q", c.Scopes, want)
	}
	c = OIDCConfig{}.withDefaults()
	if want := []string{"openid", "profile", "email"}; !reflect.DeepEqual(c.Scopes, want) {
		t.Errorf("default Scopes = %q, want %q", c.Scopes, want)
	}
	if c.UsernameClaim != "preferred_username" || c.EmailClaim != "email" || c.NameClaim != "name" || c.GroupsClaim != "groups" {
		t.Errorf("claim defaults = %+v", c)
	}
}

func TestClaimGroups(t *testing.T) {
	tests := []struct {
		in   any
		want []string
	}{
		{[]any{"/admins", "users", "/admins", "", float64(7)}, []string{"/admins", "users", "7"}},
		{"admins users\tops", []string{"admins", "users", "ops"}},
		{"Domain Admins, Users,", []string{"Domain Admins", "Users"}},
		{"single", []string{"single"}},
		{[]any{[]any{"nested"}, "flat"}, []string{"flat"}},
		{map[string]any{"x": 1}, nil},
	}
	for _, tt := range tests {
		if got := claimGroups(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("claimGroups(%#v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
