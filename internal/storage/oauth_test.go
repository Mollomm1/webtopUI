package storage

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// fakeProvider is a token endpoint and a Microsoft Graph /me/drive.
type fakeProvider struct {
	mu       sync.Mutex
	forms    []url.Values
	noRotate atomic.Bool // omit the refresh token from responses
	srv      *httptest.Server
}

// requests returns the token requests so far and the last one.
func (f *fakeProvider) requests() (int, url.Values) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.forms) == 0 {
		return 0, nil
	}
	return len(f.forms), f.forms[len(f.forms)-1]
}

func newFakeProvider(t *testing.T) *fakeProvider {
	f := &fakeProvider{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		f.mu.Lock()
		f.forms = append(f.forms, r.PostForm)
		f.mu.Unlock()
		id, secret, ok := r.BasicAuth()
		if !ok {
			id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
		}
		if id != "cid" || secret != "csecret" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"invalid_client"}`))
			return
		}
		resp := map[string]any{"access_token": "at-1", "token_type": "Bearer", "expires_in": 3600}
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			if r.PostForm.Get("code") != "the-code" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			resp["refresh_token"] = "rt-1"
		case "refresh_token":
			resp["access_token"] = "at-2"
			resp["refresh_token"] = "rt-2"
		}
		if f.noRotate.Load() {
			delete(resp, "refresh_token")
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("GET /graph/me/drive", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			http.Error(w, `{"error":{"code":"InvalidAuthenticationToken"}}`, http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"id":"b!drive","driveType":"business","owner":{}}`))
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	old := graphBaseURL
	graphBaseURL = f.srv.URL + "/graph"
	t.Cleanup(func() { graphBaseURL = old })
	return f
}

// kind returns a copy of a catalog kind pointing at the fake provider.
func (f *fakeProvider) kind(t *testing.T, name string) *Kind {
	k, ok := LookupKind(name)
	if !ok {
		t.Fatal(name)
	}
	c := *k
	o := *k.OAuth
	o.AuthURL, o.TokenURL = f.srv.URL+"/authorize", f.srv.URL+"/token"
	c.OAuth = &o
	return &c
}

func TestAuthCodeURL(t *testing.T) {
	gd, _ := LookupKind("gdrive")
	verifier := NewVerifier()
	u, err := url.Parse(AuthCodeURL(gd, "cid", "https://webtop.example/cb", "st", verifier))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Host != "accounts.google.com" || q.Get("client_id") != "cid" || q.Get("redirect_uri") != "https://webtop.example/cb" ||
		q.Get("state") != "st" || q.Get("response_type") != "code" || q.Get("scope") != "https://www.googleapis.com/auth/drive" ||
		q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != oauth2.S256ChallengeFromVerifier(verifier) {
		t.Errorf("gdrive URL %s", u)
	}
	od, _ := LookupKind("onedrive")
	u, _ = url.Parse(AuthCodeURL(od, "cid", "https://webtop.example/cb", "st", ""))
	if q := u.Query(); q.Get("scope") != "Files.ReadWrite.All offline_access" || q.Has("code_challenge") || u.Host != "login.microsoftonline.com" {
		t.Errorf("onedrive URL %s", u)
	}
	db, _ := LookupKind("dropbox")
	u, _ = url.Parse(AuthCodeURL(db, "cid", "https://webtop.example/cb", "st", verifier))
	if q := u.Query(); q.Get("token_access_type") != "offline" || q.Get("code_challenge") == "" || q.Has("scope") {
		t.Errorf("dropbox URL %s", u)
	}
	s3, _ := LookupKind("s3")
	if AuthCodeURL(s3, "cid", "https://webtop.example/cb", "st", "") != "" {
		t.Error("URL for a kind without OAuth")
	}
}

func TestExchangeOneDrive(t *testing.T) {
	f := newFakeProvider(t)
	k := f.kind(t, "onedrive")
	verifier := NewVerifier()
	tokJSON, extra, err := Exchange(context.Background(), k, "cid", "csecret", "https://webtop.example/cb", "the-code", verifier, f.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if extra["drive_id"] != "b!drive" || extra["drive_type"] != "business" || len(extra) != 2 {
		t.Errorf("extra = %v", extra)
	}
	var tok map[string]any
	if err := json.Unmarshal([]byte(tokJSON), &tok); err != nil {
		t.Fatal(err)
	}
	if tok["access_token"] != "at-1" || tok["refresh_token"] != "rt-1" || tok["token_type"] != "Bearer" {
		t.Errorf("token %s", tokJSON)
	}
	exp, err := time.Parse(time.RFC3339, tok["expiry"].(string))
	if err != nil || time.Until(exp) < 50*time.Minute {
		t.Errorf("expiry %v (%v)", tok["expiry"], err)
	}
	_, form := f.requests()
	if form.Get("code_verifier") != verifier || form.Get("redirect_uri") != "https://webtop.example/cb" {
		t.Errorf("token request %v", form)
	}
	// The token is usable in a config as is.
	conf, err := Config("onedrive", map[string]string{"client_id": "cid"}, map[string]string{"client_secret": "csecret"}, extra, nil, tokJSON)
	if err != nil || TokenFromConfig(conf) != tokJSON {
		t.Errorf("config %q, %v", conf, err)
	}
}

func TestExchangeErrors(t *testing.T) {
	f := newFakeProvider(t)
	db := f.kind(t, "dropbox")
	ctx := context.Background()
	if tok, extra, err := Exchange(ctx, db, "cid", "csecret", "https://w/cb", "the-code", "", f.srv.Client()); err != nil || len(extra) != 0 || !strings.Contains(tok, "rt-1") {
		t.Errorf("dropbox: %q %v %v", tok, extra, err)
	}
	if _, _, err := Exchange(ctx, db, "cid", "csecret", "https://w/cb", "wrong", "", f.srv.Client()); err == nil {
		t.Error("bad code accepted")
	}
	if _, _, err := Exchange(ctx, db, "cid", "nope", "https://w/cb", "the-code", "", f.srv.Client()); err == nil {
		t.Error("bad client accepted")
	}
	f.noRotate.Store(true)
	if _, _, err := Exchange(ctx, db, "cid", "csecret", "https://w/cb", "the-code", "", f.srv.Client()); err == nil || !strings.Contains(err.Error(), "no refresh token") {
		t.Errorf("missing refresh token: %v", err)
	}
	f.noRotate.Store(false)
	s3, _ := LookupKind("s3")
	if _, _, err := Exchange(ctx, s3, "cid", "csecret", "https://w/cb", "the-code", "", f.srv.Client()); err == nil {
		t.Error("exchange for s3")
	}
	// Graph rejects the token.
	od := f.kind(t, "onedrive")
	graphBaseURL = f.srv.URL + "/nowhere"
	if _, _, err := Exchange(ctx, od, "cid", "csecret", "https://w/cb", "the-code", "", f.srv.Client()); err == nil || !strings.Contains(err.Error(), "drive") {
		t.Errorf("graph failure: %v", err)
	}
}

func TestRefresh(t *testing.T) {
	f := newFakeProvider(t)
	k := f.kind(t, "onedrive")
	ctx := context.Background()
	fresh := `{"access_token":"at-1","token_type":"Bearer","refresh_token":"rt-1","expiry":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`
	if got, err := Refresh(ctx, k, "cid", "csecret", fresh, f.srv.Client()); err != nil || got != fresh {
		t.Errorf("fresh token: %q %v", got, err)
	}
	if n, _ := f.requests(); n != 0 {
		t.Errorf("fresh token: %d token requests", n)
	}
	stale := `{"access_token":"at-1","token_type":"Bearer","refresh_token":"rt-1","expiry":"` + time.Now().Add(time.Minute).UTC().Format(time.RFC3339) + `"}`
	got, err := Refresh(ctx, k, "cid", "csecret", stale, f.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"access_token":"at-2"`) || !strings.Contains(got, `"refresh_token":"rt-2"`) {
		t.Errorf("refreshed %s", got)
	}
	if _, form := f.requests(); form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != "rt-1" {
		t.Errorf("refresh request %v", form)
	}
	// A provider that does not rotate keeps the old refresh token.
	f.noRotate.Store(true)
	got, err = Refresh(ctx, k, "cid", "csecret", stale, f.srv.Client())
	if err != nil || !strings.Contains(got, `"refresh_token":"rt-1"`) {
		t.Errorf("no rotation: %s %v", got, err)
	}
	if _, err := Refresh(ctx, k, "cid", "wrong", stale, f.srv.Client()); err == nil {
		t.Error("bad client accepted")
	}
	if _, err := Refresh(ctx, k, "cid", "csecret", `{"access_token":"x","expiry":"2000-01-01T00:00:00Z"}`, f.srv.Client()); err == nil {
		t.Error("expired token without refresh token accepted")
	}
	if _, err := Refresh(ctx, k, "cid", "csecret", "nope", f.srv.Client()); err == nil {
		t.Error("bad JSON accepted")
	}
}
