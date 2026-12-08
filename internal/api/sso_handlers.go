package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"webtopui/internal/auth"
	"webtopui/internal/sso"
	"webtopui/internal/store"
)

// ---- provider configuration ----

type oidcProviderConfig struct {
	Issuer          string            `json:"issuer"`
	ClientID        string            `json:"client_id"`
	Scopes          []string          `json:"scopes"`
	UsernameClaim   string            `json:"username_claim"`
	EmailClaim      string            `json:"email_claim"`
	NameClaim       string            `json:"name_claim"`
	GroupsClaim     string            `json:"groups_claim"`
	AttributeClaims map[string]string `json:"attribute_claims"`
	SingleLogout    *bool             `json:"single_logout"`
}

type samlProviderConfig struct {
	IDPMetadataURL    string            `json:"idp_metadata_url"`
	IDPMetadataXML    string            `json:"idp_metadata_xml"`
	UsernameAttribute string            `json:"username_attribute"`
	EmailAttribute    string            `json:"email_attribute"`
	NameAttribute     string            `json:"name_attribute"`
	GroupsAttribute   string            `json:"groups_attribute"`
	AttributeMap      map[string]string `json:"attribute_map"`
	SignRequests      bool              `json:"sign_requests"`
	SingleLogout      *bool             `json:"single_logout"`
	SPCertificate     string            `json:"sp_certificate"`
}

type ldapProviderConfig struct {
	URL                string            `json:"url"`
	StartTLS           bool              `json:"start_tls"`
	InsecureSkipVerify bool              `json:"insecure_skip_verify"`
	BindDN             string            `json:"bind_dn"`
	BaseDN             string            `json:"base_dn"`
	UserFilter         string            `json:"user_filter"`
	UsernameAttribute  string            `json:"username_attribute"`
	EmailAttribute     string            `json:"email_attribute"`
	NameAttribute      string            `json:"name_attribute"`
	GroupAttribute     string            `json:"group_attribute"`
	AttributeMap       map[string]string `json:"attribute_map"`
}

// decodeConfig converts a stored or submitted config object into T,
// refusing unknown keys.
func decodeConfig[T any](m map[string]any) (T, error) {
	var out T
	b, err := json.Marshal(m)
	if err != nil {
		return out, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	err = dec.Decode(&out)
	return out, err
}

func toMap(v any) map[string]any {
	b, _ := json.Marshal(v)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}

func boolOr(p *bool, def bool) bool {
	if p == nil {
		return def
	}
	return *p
}

func (a *API) providerSecret(p *store.AuthProvider) (string, error) {
	if p.SecretEnc == nil {
		return "", nil
	}
	b, err := a.keys.Open(p.SecretEnc, []byte("auth-provider"))
	return string(b), err
}

func (a *API) providerURL(p *store.AuthProvider, endpoint string) string {
	return a.cfg.PublicOrigin() + "/api/v1/auth/sso/" + p.Slug + "/" + endpoint
}

func (a *API) ldapConfig(p *store.AuthProvider) (sso.LDAPConfig, error) {
	c, err := decodeConfig[ldapProviderConfig](p.Config)
	if err != nil {
		return sso.LDAPConfig{}, err
	}
	pw, err := a.providerSecret(p)
	if err != nil {
		return sso.LDAPConfig{}, err
	}
	return sso.LDAPConfig{URL: c.URL, StartTLS: c.StartTLS, InsecureSkipVerify: c.InsecureSkipVerify, BindDN: c.BindDN,
		BindPassword: pw, BaseDN: c.BaseDN, UserFilter: c.UserFilter, UsernameAttribute: c.UsernameAttribute,
		EmailAttribute: c.EmailAttribute, NameAttribute: c.NameAttribute, GroupAttribute: c.GroupAttribute,
		AttributeMap: c.AttributeMap}, nil
}

// ssoClient is a built OIDC or SAML client of one provider version.
type ssoClient struct {
	updated time.Time
	built   time.Time
	oidc    *sso.OIDC
	saml    *sso.SAML
	slo     bool
}

// ssoFor returns the (cached) client of an OIDC or SAML provider. Building
// one fetches the IdP's discovery document or metadata, so clients are
// kept for ten minutes or until the provider is edited.
func (a *API) ssoFor(ctx context.Context, p *store.AuthProvider) (*ssoClient, error) {
	a.ssoMu.Lock()
	c, ok := a.ssoCache[p.ID]
	a.ssoMu.Unlock()
	if ok && c.updated.Equal(p.UpdatedAt) && time.Since(c.built) < 10*time.Minute {
		return c, nil
	}
	c, err := a.buildSSO(ctx, p)
	if err != nil {
		return nil, err
	}
	a.ssoMu.Lock()
	a.ssoCache[p.ID] = c
	a.ssoMu.Unlock()
	return c, nil
}

func (a *API) buildSSO(ctx context.Context, p *store.AuthProvider) (*ssoClient, error) {
	c := &ssoClient{updated: p.UpdatedAt, built: time.Now()}
	switch p.Kind {
	case "oidc":
		cfg, err := decodeConfig[oidcProviderConfig](p.Config)
		if err != nil {
			return nil, err
		}
		secret, err := a.providerSecret(p)
		if err != nil {
			return nil, err
		}
		c.slo = boolOr(cfg.SingleLogout, true)
		c.oidc, err = sso.NewOIDC(ctx, sso.OIDCConfig{Issuer: cfg.Issuer, ClientID: cfg.ClientID, ClientSecret: secret,
			Scopes: cfg.Scopes, UsernameClaim: cfg.UsernameClaim, EmailClaim: cfg.EmailClaim, NameClaim: cfg.NameClaim,
			GroupsClaim: cfg.GroupsClaim, AttributeClaims: cfg.AttributeClaims, SingleLogout: c.slo},
			a.providerURL(p, "callback"), a.hc)
		if err != nil {
			return nil, err
		}
	case "saml":
		cfg, err := decodeConfig[samlProviderConfig](p.Config)
		if err != nil {
			return nil, err
		}
		key, err := a.providerSecret(p)
		if err != nil {
			return nil, err
		}
		c.slo = boolOr(cfg.SingleLogout, true)
		c.saml, err = sso.NewSAML(ctx, sso.SAMLConfig{IDPMetadataURL: cfg.IDPMetadataURL, IDPMetadataXML: cfg.IDPMetadataXML,
			EntityID: a.providerURL(p, "metadata"), ACSURL: a.providerURL(p, "acs"), SLOURL: a.providerURL(p, "slo"),
			UsernameAttribute: cfg.UsernameAttribute, EmailAttribute: cfg.EmailAttribute, NameAttribute: cfg.NameAttribute,
			GroupsAttribute: cfg.GroupsAttribute, AttributeMap: cfg.AttributeMap, SignRequests: cfg.SignRequests,
			SingleLogout: c.slo, KeyPEM: []byte(key), CertPEM: []byte(cfg.SPCertificate)}, a.hc)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%s providers have no browser sign-in", p.Kind)
	}
	return c, nil
}

// ---- browser flows ----

func (a *API) ssoCookieName() string {
	if a.cfg.Secure() {
		return "__Host-webtopui_sso"
	}
	return "webtopui_sso"
}

func (a *API) setSSOCookie(w http.ResponseWriter, val string, maxAge int) {
	// Lax: it must come back on the top-level redirect from the IdP.
	http.SetCookie(w, &http.Cookie{Name: a.ssoCookieName(), Value: val, Path: "/", MaxAge: maxAge, HttpOnly: true,
		Secure: a.cfg.Secure(), SameSite: http.SameSiteLaxMode})
}

// ssoFail ends a browser flow on the login page with a message.
func (a *API) ssoFail(w http.ResponseWriter, r *http.Request, msg string) {
	a.setSSOCookie(w, "", -1)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/login?sso_error="+url.QueryEscape(msg), http.StatusSeeOther)
}

// safeNext keeps post-login redirects on the dashboard.
func safeNext(n string) string {
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") || strings.HasPrefix(n, "/\\") || strings.HasPrefix(n, "/api/") {
		return "/"
	}
	return n
}

// browserProvider loads an enabled provider by the {slug} of the path.
func (a *API) browserProvider(w http.ResponseWriter, r *http.Request) (*store.AuthProvider, *ssoClient, bool) {
	p, err := a.st.GetProviderBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || !p.Enabled || (p.Kind != "oidc" && p.Kind != "saml") {
		a.ssoFail(w, r, "unknown sign-in provider")
		return nil, nil, false
	}
	c, err := a.ssoFor(r.Context(), p)
	if err != nil {
		a.log.Warn("sso provider", "provider", p.Slug, "err", err)
		a.ssoFail(w, r, "the identity provider is unreachable or misconfigured")
		return nil, nil, false
	}
	return p, c, true
}

func (a *API) ssoStart(w http.ResponseWriter, r *http.Request) {
	p, c, ok := a.browserProvider(w, r)
	if !ok {
		return
	}
	flow := auth.RandomToken(24)
	data := map[string]string{"next": safeNext(r.URL.Query().Get("next"))}
	var dest string
	if c.oidc != nil {
		data["verifier"], data["nonce"] = sso.NewPKCEVerifier(), auth.RandomToken(16)
		dest = c.oidc.AuthCodeURL(flow, data["nonce"], data["verifier"])
	} else {
		u, reqID, err := c.saml.AuthnRequestURL(flow)
		if err != nil {
			a.log.Warn("saml authn request", "provider", p.Slug, "err", err)
			a.ssoFail(w, r, "could not start sign-in")
			return
		}
		data["request_id"], dest = reqID, u
	}
	if err := a.st.CreateFlow(r.Context(), flow, p.ID, data, 10*time.Minute); err != nil {
		a.ssoFail(w, r, "could not start sign-in")
		return
	}
	a.setSSOCookie(w, flow, 600)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, dest, http.StatusFound)
}

// flowCookieMatches binds a flow to the browser that started it.
func (a *API) flowCookieMatches(r *http.Request, flow string) bool {
	c, err := r.Cookie(a.ssoCookieName())
	return err == nil && flow != "" && c.Value == flow
}

func (a *API) ssoCallback(w http.ResponseWriter, r *http.Request) {
	p, c, ok := a.browserProvider(w, r)
	if !ok {
		return
	}
	if c.oidc == nil {
		a.ssoFail(w, r, "unknown sign-in provider")
		return
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		msg := q.Get("error_description")
		if msg == "" {
			msg = e
		}
		a.ssoFail(w, r, "the identity provider refused the sign-in: "+msg)
		return
	}
	state := q.Get("state")
	if !a.flowCookieMatches(r, state) {
		a.ssoFail(w, r, "this sign-in was started in another browser or has expired; try again")
		return
	}
	data, err := a.st.GetFlow(r.Context(), state, p.ID)
	if err != nil {
		a.ssoFail(w, r, "this sign-in has expired; try again")
		return
	}
	_ = a.st.DeleteFlow(r.Context(), state)
	id, err := c.oidc.Exchange(r.Context(), q.Get("code"), data["verifier"], data["nonce"])
	if err != nil {
		a.log.Warn("oidc exchange", "provider", p.Slug, "err", err)
		a.ssoFail(w, r, "the identity provider's answer was not accepted")
		return
	}
	a.ssoFinish(w, r, p, id, data["next"])
}

// ssoACS receives the SAML response. The IdP posts it cross-site, so the
// flow cookie is not sent here; the result waits in the flow until the
// browser comes back to /complete with the cookie.
func (a *API) ssoACS(w http.ResponseWriter, r *http.Request) {
	p, c, ok := a.browserProvider(w, r)
	if !ok {
		return
	}
	if c.saml == nil {
		a.ssoFail(w, r, "unknown sign-in provider")
		return
	}
	if err := r.ParseForm(); err != nil {
		a.ssoFail(w, r, "invalid SAML response")
		return
	}
	flow := r.PostFormValue("RelayState")
	data, err := a.st.GetFlow(r.Context(), flow, p.ID)
	if err != nil || data["request_id"] == "" || data["subject"] != "" {
		a.ssoFail(w, r, "this sign-in has expired; try again")
		return
	}
	id, err := c.saml.ParseResponse(r, []string{data["request_id"]})
	if err != nil {
		a.log.Warn("saml response", "provider", p.Slug, "err", err)
		a.ssoFail(w, r, "the identity provider's answer was not accepted")
		return
	}
	b, _ := json.Marshal(id)
	data["identity"], data["subject"] = string(b), id.Subject
	if err := a.st.UpdateFlow(r.Context(), flow, data); err != nil {
		a.ssoFail(w, r, "sign-in failed")
		return
	}
	http.Redirect(w, r, "/api/v1/auth/sso/"+p.Slug+"/complete?flow="+url.QueryEscape(flow), http.StatusSeeOther)
}

func (a *API) ssoComplete(w http.ResponseWriter, r *http.Request) {
	p, _, ok := a.browserProvider(w, r)
	if !ok {
		return
	}
	flow := r.URL.Query().Get("flow")
	if !a.flowCookieMatches(r, flow) {
		a.ssoFail(w, r, "this sign-in was started in another browser or has expired; try again")
		return
	}
	data, err := a.st.GetFlow(r.Context(), flow, p.ID)
	if err != nil || data["identity"] == "" {
		a.ssoFail(w, r, "this sign-in has expired; try again")
		return
	}
	_ = a.st.DeleteFlow(r.Context(), flow)
	var id sso.Identity
	if err := json.Unmarshal([]byte(data["identity"]), &id); err != nil {
		a.ssoFail(w, r, "sign-in failed")
		return
	}
	a.ssoFinish(w, r, p, &id, data["next"])
}

// ssoFinish logs the identity in and returns to the dashboard.
func (a *API) ssoFinish(w http.ResponseWriter, r *http.Request, p *store.AuthProvider, id *sso.Identity, next string) {
	c := &reqCtx{ip: a.ClientIP(r)}
	u, err := a.upsertIdentity(r.Context(), p, id)
	if err != nil {
		a.audit(r, c, "auth.login_failed", id.Username, map[string]any{"reason": err.Error(), "provider": p.Slug})
		a.ssoFail(w, r, err.Error())
		return
	}
	n := store.NewLogin{ProviderID: &p.ID, SSOSubject: id.Subject, SSOSession: id.SessionID}
	if p.Kind == "saml" {
		n.SSOSubject, n.SSONameIDFormat = id.NameID, id.NameIDFormat
	}
	if id.IDToken != "" {
		n.IDTokenEnc = a.keys.Seal([]byte(id.IDToken), []byte("id-token"))
	}
	if _, err := a.newLogin(w, r, c.ip, u, n); err != nil {
		a.log.Error("sso login", "err", err)
		a.ssoFail(w, r, "sign-in failed")
		return
	}
	_ = a.st.RecordLoginSuccess(r.Context(), u.ID)
	c.user = u
	a.audit(r, c, "auth.login", u.Username, map[string]any{"method": p.Kind, "provider": p.Slug})
	a.setSSOCookie(w, "", -1)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, safeNext(next), http.StatusSeeOther)
}

func (a *API) ssoMetadata(w http.ResponseWriter, r *http.Request) {
	p, err := a.st.GetProviderBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || p.Kind != "saml" {
		http.NotFound(w, r)
		return
	}
	c, err := a.ssoFor(r.Context(), p)
	if err != nil {
		http.Error(w, "the IdP metadata could not be loaded: "+err.Error(), http.StatusBadGateway)
		return
	}
	b, err := c.saml.Metadata()
	if err != nil {
		http.Error(w, "metadata unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml")
	_, _ = w.Write(b)
}

// endLogins deletes the dashboard logins an IdP logout names.
func (a *API) endLogins(r *http.Request, p *store.AuthProvider, subject, sid string) int {
	ls, err := a.st.SSOLogins(r.Context(), p.ID, subject, sid)
	if err != nil {
		a.log.Warn("sso logout", "provider", p.Slug, "err", err)
		return 0
	}
	for _, l := range ls {
		_ = a.st.DeleteAuthSession(r.Context(), l.ID)
		a.gw.ForgetLogin(l.ID)
	}
	if len(ls) > 0 {
		a.audit(r, &reqCtx{ip: a.ClientIP(r)}, "auth.sso_logout", p.Slug, map[string]any{"logins": len(ls)})
	}
	return len(ls)
}

// ssoSLO handles SAML single logout: our LogoutRequest's answer, or an
// IdP-initiated LogoutRequest.
func (a *API) ssoSLO(w http.ResponseWriter, r *http.Request) {
	p, c, ok := a.browserProvider(w, r)
	if !ok {
		return
	}
	if c.saml == nil {
		http.NotFound(w, r)
		return
	}
	isResp, nameID, idx, back, err := c.saml.HandleSLO(r)
	if err != nil {
		a.log.Warn("saml slo", "provider", p.Slug, "err", err)
		a.ssoFail(w, r, "the logout message was not accepted")
		return
	}
	if isResp {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	a.endLogins(r, p, nameID, idx)
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// ssoBackchannel handles OIDC back-channel logout (server to server).
func (a *API) ssoBackchannel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, err := a.st.GetProviderBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || p.Kind != "oidc" || !p.Enabled {
		http.NotFound(w, r)
		return
	}
	c, err := a.ssoFor(r.Context(), p)
	if err != nil {
		http.Error(w, "provider unavailable", http.StatusBadGateway)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	sub, sid, err := c.oidc.VerifyLogoutToken(r.Context(), r.PostFormValue("logout_token"))
	if err != nil {
		a.log.Warn("oidc back-channel logout", "provider", p.Slug, "err", err)
		http.Error(w, "invalid logout token", http.StatusBadRequest)
		return
	}
	a.endLogins(r, p, sub, sid)
	w.WriteHeader(http.StatusOK)
}

// singleLogoutURL is where the browser goes after logging out of an SSO
// login, so the IdP session ends too ("" when none).
func (a *API) singleLogoutURL(ctx context.Context, login *store.AuthSession) *string {
	if login.ProviderID == nil {
		return nil
	}
	p, err := a.st.GetProvider(ctx, *login.ProviderID)
	if err != nil || !p.Enabled || (p.Kind != "oidc" && p.Kind != "saml") {
		return nil
	}
	c, err := a.ssoFor(ctx, p)
	if err != nil || !c.slo {
		return nil
	}
	var u string
	if c.oidc != nil {
		var hint string
		if login.IDTokenEnc != nil {
			if b, err := a.keys.Open(login.IDTokenEnc, []byte("id-token")); err == nil {
				hint = string(b)
			}
		}
		u = c.oidc.EndSessionURL(hint, a.cfg.PublicOrigin()+"/login", "")
	} else if login.SSOSubject != "" {
		u, err = c.saml.LogoutRequestURL(login.SSOSubject, login.SSONameIDFormat, login.SSOSession, "")
		if err != nil {
			a.log.Warn("saml logout request", "provider", p.Slug, "err", err)
			return nil
		}
	}
	if u == "" {
		return nil
	}
	return &u
}

// ---- admin: identity providers ----

type providerJSON struct {
	ID              string            `json:"id"`
	Kind            string            `json:"kind"`
	Name            string            `json:"name"`
	Slug            string            `json:"slug"`
	Enabled         bool              `json:"enabled"`
	AutoCreateUsers bool              `json:"auto_create_users"`
	Config          map[string]any    `json:"config"`
	HasSecret       bool              `json:"has_secret"`
	Endpoints       map[string]string `json:"endpoints"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

func (a *API) toProviderJSON(p *store.AuthProvider) providerJSON {
	j := providerJSON{ID: p.ID, Kind: p.Kind, Name: p.Name, Slug: p.Slug, Enabled: p.Enabled, AutoCreateUsers: p.AutoCreateUsers,
		Config: p.Config, HasSecret: p.SecretEnc != nil, Endpoints: map[string]string{}, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	switch p.Kind {
	case "oidc":
		j.Endpoints["login_url"] = a.providerURL(p, "start")
		j.Endpoints["callback_url"] = a.providerURL(p, "callback")
		j.Endpoints["backchannel_logout_url"] = a.providerURL(p, "backchannel-logout")
	case "saml":
		j.Endpoints["login_url"] = a.providerURL(p, "start")
		j.Endpoints["acs_url"] = a.providerURL(p, "acs")
		j.Endpoints["metadata_url"] = a.providerURL(p, "metadata")
		j.Endpoints["slo_url"] = a.providerURL(p, "slo")
		j.HasSecret = false // the SP key is internal
	}
	if j.Config == nil {
		j.Config = map[string]any{}
	}
	return j
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// validateProviderConfig normalizes a config object of kind.
func validateProviderConfig(kind string, in map[string]any) (map[string]any, string) {
	switch kind {
	case "oidc":
		c, err := decodeConfig[oidcProviderConfig](in)
		if err != nil {
			return nil, err.Error()
		}
		if u, err := url.Parse(c.Issuer); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, "issuer must be an http(s) URL"
		}
		if c.ClientID == "" {
			return nil, "client_id is required"
		}
		if len(c.Scopes) == 0 {
			c.Scopes = []string{"openid", "profile", "email"}
		}
		return toMap(c), ""
	case "saml":
		c, err := decodeConfig[samlProviderConfig](in)
		if err != nil {
			return nil, err.Error()
		}
		if c.IDPMetadataURL == "" && c.IDPMetadataXML == "" {
			return nil, "idp_metadata_url or idp_metadata_xml is required"
		}
		if c.IDPMetadataURL != "" {
			if u, err := url.Parse(c.IDPMetadataURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") {
				return nil, "idp_metadata_url must be an http(s) URL"
			}
		}
		return toMap(c), ""
	case "ldap":
		c, err := decodeConfig[ldapProviderConfig](in)
		if err != nil {
			return nil, err.Error()
		}
		if u, err := url.Parse(c.URL); err != nil || (u.Scheme != "ldap" && u.Scheme != "ldaps") || u.Host == "" {
			return nil, "url must be ldap://host or ldaps://host"
		}
		if c.BaseDN == "" {
			return nil, "base_dn is required"
		}
		if c.UserFilter != "" && !strings.Contains(c.UserFilter, "{username}") {
			return nil, "user_filter must contain {username}"
		}
		return toMap(c), ""
	}
	return nil, "unknown kind"
}

type providerInput struct {
	Kind            *string          `json:"kind"`
	Name            *string          `json:"name"`
	Slug            *string          `json:"slug"`
	Enabled         *bool            `json:"enabled"`
	AutoCreateUsers *bool            `json:"auto_create_users"`
	Config          *map[string]any  `json:"config"`
	Secret          nullable[string] `json:"secret"`
}

// nullable is a JSON field that tells "left out" (Set false) from null
// (Set true, V nil).
type nullable[T any] struct {
	Set bool
	V   *T
}

func (n *nullable[T]) UnmarshalJSON(b []byte) error {
	n.Set, n.V = true, nil
	if string(b) == "null" {
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	n.V = &v
	return nil
}

// apply validates in onto p (a new provider when p.ID == "").
func (a *API) applyProvider(in providerInput, p *store.AuthProvider) map[string]string {
	f := map[string]string{}
	if p.ID == "" {
		if in.Kind == nil || (*in.Kind != "oidc" && *in.Kind != "saml" && *in.Kind != "ldap") {
			f["kind"] = "must be oidc, saml or ldap"
			return f
		}
		p.Kind = *in.Kind
	} else if in.Kind != nil && *in.Kind != p.Kind {
		f["kind"] = "cannot be changed"
	}
	if in.Name != nil {
		p.Name = strings.TrimSpace(*in.Name)
	}
	if p.Name == "" || len(p.Name) > 64 {
		f["name"] = "1-64 characters"
	}
	if in.Slug != nil {
		p.Slug = strings.ToLower(strings.TrimSpace(*in.Slug))
	}
	if !slugRe.MatchString(p.Slug) {
		f["slug"] = "1-40 characters: lowercase letters, digits and -"
	}
	if in.Enabled != nil {
		p.Enabled = *in.Enabled
	}
	if in.AutoCreateUsers != nil {
		p.AutoCreateUsers = *in.AutoCreateUsers
	}
	cfg := p.Config
	if in.Config != nil {
		cfg = *in.Config
		if p.Kind == "saml" { // the SP certificate is ours, not input
			delete(cfg, "sp_certificate")
			if old, ok := p.Config["sp_certificate"]; ok {
				cfg["sp_certificate"] = old
			}
		}
	}
	if cfg == nil {
		cfg = map[string]any{}
	}
	norm, msg := validateProviderConfig(p.Kind, cfg)
	if msg != "" {
		f["config"] = msg
	} else {
		p.Config = norm
	}
	if in.Secret.Set && p.Kind != "saml" {
		if in.Secret.V == nil || *in.Secret.V == "" {
			p.SecretEnc = nil
		} else {
			p.SecretEnc = a.keys.Seal([]byte(*in.Secret.V), []byte("auth-provider"))
		}
	}
	if len(f) == 0 {
		return nil
	}
	return f
}

func (a *API) listProviders(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	ps, err := a.st.ListProviders(r.Context())
	if err != nil {
		a.storeError(w, err, "providers")
		return
	}
	out := make([]providerJSON, 0, len(ps))
	for _, p := range ps {
		out = append(out, a.toProviderJSON(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *API) getProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "provider")
		return
	}
	writeJSON(w, http.StatusOK, a.toProviderJSON(p))
}

func (a *API) createProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in providerInput
	if !decode(w, r, &in) {
		return
	}
	p := &store.AuthProvider{Enabled: true, Config: map[string]any{}}
	if f := a.applyProvider(in, p); f != nil {
		writeFieldErrors(w, f)
		return
	}
	if p.Kind == "saml" {
		host, _ := url.Parse(a.cfg.PublicOrigin())
		key, cert, err := sso.GenerateSPKeyPair(host.Hostname())
		if err != nil {
			a.storeError(w, err, "provider")
			return
		}
		p.SecretEnc = a.keys.Seal(key, []byte("auth-provider"))
		p.Config["sp_certificate"] = string(cert)
	}
	p, err := a.st.CreateProvider(r.Context(), p)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeFieldErrors(w, map[string]string{"slug": "already used by another provider"})
			return
		}
		a.storeError(w, err, "provider")
		return
	}
	a.audit(r, c, "auth_provider.create", p.Slug, map[string]any{"kind": p.Kind})
	writeJSON(w, http.StatusCreated, a.toProviderJSON(p))
}

func (a *API) updateProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	var in providerInput
	if !decode(w, r, &in) {
		return
	}
	p, err := a.st.GetProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "provider")
		return
	}
	if f := a.applyProvider(in, p); f != nil {
		writeFieldErrors(w, f)
		return
	}
	p, err = a.st.UpdateProvider(r.Context(), p)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeFieldErrors(w, map[string]string{"slug": "already used by another provider"})
			return
		}
		a.storeError(w, err, "provider")
		return
	}
	a.audit(r, c, "auth_provider.update", p.Slug, map[string]any{"secret_changed": in.Secret.Set})
	writeJSON(w, http.StatusOK, a.toProviderJSON(p))
}

func (a *API) deleteProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "provider")
		return
	}
	if err := a.st.DeleteProvider(r.Context(), p.ID); err != nil {
		a.storeError(w, err, "provider")
		return
	}
	a.ssoMu.Lock()
	delete(a.ssoCache, p.ID)
	a.ssoMu.Unlock()
	a.audit(r, c, "auth_provider.delete", p.Slug, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (a *API) testProvider(w http.ResponseWriter, r *http.Request, c *reqCtx) {
	p, err := a.st.GetProvider(r.Context(), r.PathValue("id"))
	if err != nil {
		a.storeError(w, err, "provider")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch p.Kind {
	case "ldap":
		var cfg sso.LDAPConfig
		if cfg, err = a.ldapConfig(p); err == nil {
			err = cfg.Test(ctx)
		}
	default:
		var sc *ssoClient
		if sc, err = a.buildSSO(ctx, p); err == nil {
			if sc.oidc != nil {
				err = sc.oidc.Test(ctx)
			} else {
				err = sc.saml.Test(ctx)
			}
		}
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": "Connection works."})
}
