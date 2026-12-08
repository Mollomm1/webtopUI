package sso

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCConfig configures an OpenID Connect relying party.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret string
	// Scopes requested at the authorization endpoint. Default openid,
	// profile, email; "openid" is always included.
	Scopes []string
	// UsernameClaim names the claim holding the username. Default
	// "preferred_username"; when the claim is empty the email, then the
	// subject, is used.
	UsernameClaim string
	// EmailClaim and NameClaim default to "email" and "name".
	EmailClaim, NameClaim string
	// GroupsClaim defaults to "groups". The claim may be a JSON array of
	// strings or a single string, which is split on commas when it holds
	// one, else on white space. Values are kept as-is, so Keycloak full
	// group paths such as "/admins" stay that way.
	GroupsClaim string
	// AttributeClaims maps an attribute name to the claim it is read from.
	// String, number and boolean values are stringified; arrays of them are
	// joined with ",".
	AttributeClaims map[string]string
	// SingleLogout enables RP-initiated logout (EndSessionURL).
	SingleLogout bool
}

// withDefaults returns a copy of c with the defaults applied.
func (c OIDCConfig) withDefaults() OIDCConfig {
	c.Issuer = strings.TrimSpace(c.Issuer)
	c.ClientID = strings.TrimSpace(c.ClientID)
	scopes := c.Scopes
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, oidc.ScopeProfile, oidc.ScopeEmail}
	}
	c.Scopes = appendUnique([]string{oidc.ScopeOpenID}, scopes...)
	c.UsernameClaim = firstNonEmpty(c.UsernameClaim, "preferred_username")
	c.EmailClaim = firstNonEmpty(c.EmailClaim, "email")
	c.NameClaim = firstNonEmpty(c.NameClaim, "name")
	c.GroupsClaim = firstNonEmpty(c.GroupsClaim, "groups")
	return c
}

// OIDC is an OpenID Connect relying party for one provider. It is safe for
// concurrent use.
type OIDC struct {
	cfg        OIDCConfig
	hc         *http.Client
	provider   *oidc.Provider
	verifier   *oidc.IDTokenVerifier
	oauth      oauth2.Config
	endSession string
}

// discoveryExtras are the discovery fields go-oidc does not expose.
type discoveryExtras struct {
	EndSessionEndpoint string `json:"end_session_endpoint"`
	JWKSURI            string `json:"jwks_uri"`
}

// NewOIDC runs OpenID Connect discovery for cfg.Issuer and returns a relying
// party that redirects back to redirectURL.
func NewOIDC(ctx context.Context, cfg OIDCConfig, redirectURL string, hc *http.Client) (*OIDC, error) {
	cfg = cfg.withDefaults()
	if cfg.Issuer == "" {
		return nil, errors.New("oidc: issuer is required")
	}
	if cfg.ClientID == "" {
		return nil, errors.New("oidc: client ID is required")
	}
	if redirectURL == "" {
		return nil, errors.New("oidc: redirect URL is required")
	}
	hc = httpClient(hc)

	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, hc), cfg.Issuer)
	if err != nil {
		return nil, fmt.Errorf("oidc: discovery for %s: %w", cfg.Issuer, err)
	}
	var extras discoveryExtras
	if err := provider.Claims(&extras); err != nil {
		return nil, fmt.Errorf("oidc: parse discovery document: %w", err)
	}

	endpoint := provider.Endpoint()
	if cfg.ClientSecret == "" {
		// Public client: send client_id in the body, there is no secret
		// for HTTP Basic authentication.
		endpoint.AuthStyle = oauth2.AuthStyleInParams
	}
	return &OIDC{
		cfg:      cfg,
		hc:       hc,
		provider: provider,
		verifier: provider.Verifier(&oidc.Config{ClientID: cfg.ClientID}),
		oauth: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret,
			Endpoint:     endpoint,
			RedirectURL:  redirectURL,
			Scopes:       cfg.Scopes,
		},
		endSession: extras.EndSessionEndpoint,
	}, nil
}

// NewPKCEVerifier returns a new random PKCE code verifier (RFC 7636).
func NewPKCEVerifier() string {
	return oauth2.GenerateVerifier()
}

// AuthCodeURL returns the provider's authorization URL for a login with the
// given state, nonce and PKCE verifier (sent as an S256 challenge).
func (o *OIDC) AuthCodeURL(state, nonce, pkceVerifier string) string {
	return o.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(pkceVerifier))
}

// Exchange redeems an authorization code and returns the identity asserted
// by the verified ID token. The ID token's signature, issuer, audience,
// expiry and nonce are checked. When the ID token lacks the username, email
// or groups claim, the userinfo endpoint is queried and its claims fill in
// those missing from the ID token.
func (o *OIDC) Exchange(ctx context.Context, code, pkceVerifier, nonce string) (*Identity, error) {
	if code == "" {
		return nil, errors.New("oidc: missing authorization code")
	}
	if nonce == "" {
		return nil, errors.New("oidc: missing nonce")
	}
	ctx = oidc.ClientContext(ctx, o.hc)

	token, err := o.oauth.Exchange(ctx, code, oauth2.VerifierOption(pkceVerifier))
	if err != nil {
		return nil, fmt.Errorf("oidc: token exchange: %w", err)
	}
	rawIDToken, _ := token.Extra("id_token").(string)
	if rawIDToken == "" {
		return nil, errors.New("oidc: token response has no id_token")
	}
	idToken, err := o.verifier.Verify(ctx, rawIDToken)
	if err != nil {
		return nil, fmt.Errorf("oidc: verify id_token: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return nil, errors.New("oidc: id_token nonce does not match")
	}
	if idToken.AccessTokenHash != "" {
		if err := idToken.VerifyAccessToken(token.AccessToken); err != nil {
			return nil, fmt.Errorf("oidc: %w", err)
		}
	}

	claims := map[string]any{}
	if err := idToken.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc: decode id_token claims: %w", err)
	}
	// OIDC Core 3.1.3.7: with several audiences, the authorized party must
	// be us.
	if azp, _ := claims["azp"].(string); azp != "" && azp != o.cfg.ClientID {
		return nil, fmt.Errorf("oidc: id_token azp %q is not the client ID", azp)
	} else if azp == "" && len(idToken.Audience) > 1 {
		return nil, errors.New("oidc: id_token has several audiences but no azp")
	}

	if o.needsUserInfo(claims) {
		if err := o.mergeUserInfo(ctx, token, idToken.Subject, claims); err != nil {
			return nil, err
		}
	}

	id := o.identityFromClaims(claims)
	id.Subject = idToken.Subject
	id.Username = firstNonEmpty(id.Username, id.Email, idToken.Subject)
	id.IDToken = rawIDToken
	return id, nil
}

// needsUserInfo reports whether the ID token lacks a claim that the
// userinfo endpoint may provide.
func (o *OIDC) needsUserInfo(claims map[string]any) bool {
	if o.provider.UserInfoEndpoint() == "" {
		return false
	}
	for _, name := range []string{o.cfg.UsernameClaim, o.cfg.EmailClaim, o.cfg.GroupsClaim} {
		if _, ok := lookupClaim(claims, name); !ok {
			return true
		}
	}
	return false
}

// mergeUserInfo fetches the userinfo claims and adds those missing from
// claims. The userinfo subject must be the ID token's (OIDC Core 5.3.2).
func (o *OIDC) mergeUserInfo(ctx context.Context, token *oauth2.Token, subject string, claims map[string]any) error {
	info, err := o.provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return fmt.Errorf("oidc: userinfo: %w", err)
	}
	if info.Subject != subject {
		return errors.New("oidc: userinfo subject does not match the id_token")
	}
	extra := map[string]any{}
	if err := info.Claims(&extra); err != nil {
		return fmt.Errorf("oidc: decode userinfo claims: %w", err)
	}
	for k, v := range extra {
		if _, ok := claims[k]; !ok {
			claims[k] = v
		}
	}
	return nil
}

// identityFromClaims maps claims to an Identity according to the
// configuration. Subject, IDToken and the username fallbacks are left to
// the caller.
func (o *OIDC) identityFromClaims(claims map[string]any) *Identity {
	str := func(name string) string {
		v, _ := lookupClaim(claims, name)
		return claimString(v)
	}
	id := &Identity{
		Username:    str(o.cfg.UsernameClaim),
		Email:       str(o.cfg.EmailClaim),
		DisplayName: str(o.cfg.NameClaim),
		SessionID:   str("sid"),
	}
	if v, ok := lookupClaim(claims, o.cfg.GroupsClaim); ok {
		id.Groups = claimGroups(v)
	}
	if len(o.cfg.AttributeClaims) > 0 {
		id.Attributes = make(map[string]string, len(o.cfg.AttributeClaims))
		for attr, claim := range o.cfg.AttributeClaims {
			if v := str(claim); v != "" {
				id.Attributes[attr] = v
			}
		}
	}
	return id
}

// EndSessionURL returns the provider's RP-initiated logout URL, or "" when
// single logout is disabled or the provider has no end_session_endpoint.
// Empty arguments are left out of the URL.
func (o *OIDC) EndSessionURL(idTokenHint, postLogoutRedirectURI, state string) string {
	if !o.cfg.SingleLogout || o.endSession == "" {
		return ""
	}
	u, err := url.Parse(o.endSession)
	if err != nil {
		return ""
	}
	q := u.Query()
	q.Set("client_id", o.cfg.ClientID)
	for k, v := range map[string]string{
		"id_token_hint":            idTokenHint,
		"post_logout_redirect_uri": postLogoutRedirectURI,
		"state":                    state,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// maxLogoutTokenFutureSkew is how far in the future a logout token's iat
// may be.
const maxLogoutTokenFutureSkew = 5 * time.Minute

// VerifyLogoutToken verifies an OpenID Connect Back-Channel Logout 1.0
// logout token: signature, issuer, audience, expiry, iat, the back-channel
// logout event, the absence of a nonce and the presence of sub or sid. It
// returns the subject and session ID it names (either may be empty).
func (o *OIDC) VerifyLogoutToken(ctx context.Context, raw string) (subject, sid string, err error) {
	if raw == "" {
		return "", "", errors.New("oidc: empty logout token")
	}
	token, err := o.verifier.VerifyLogout(oidc.ClientContext(ctx, o.hc), raw)
	if err != nil {
		return "", "", fmt.Errorf("oidc: verify logout token: %w", err)
	}
	if token.IssuedAt.IsZero() {
		return "", "", errors.New("oidc: logout token has no iat claim")
	}
	if token.IssuedAt.After(time.Now().Add(maxLogoutTokenFutureSkew)) {
		return "", "", errors.New("oidc: logout token issued in the future")
	}
	return token.Subject, token.SessionID, nil
}

// Test re-runs discovery and checks that the provider's JWKS can be
// fetched and holds at least one key.
func (o *OIDC) Test(ctx context.Context) error {
	provider, err := oidc.NewProvider(oidc.ClientContext(ctx, o.hc), o.cfg.Issuer)
	if err != nil {
		return fmt.Errorf("oidc: discovery for %s: %w", o.cfg.Issuer, err)
	}
	var extras discoveryExtras
	if err := provider.Claims(&extras); err != nil {
		return fmt.Errorf("oidc: parse discovery document: %w", err)
	}
	if extras.JWKSURI == "" {
		return errors.New("oidc: discovery document has no jwks_uri")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, extras.JWKSURI, nil)
	if err != nil {
		return fmt.Errorf("oidc: jwks request: %w", err)
	}
	resp, err := o.hc.Do(req)
	if err != nil {
		return fmt.Errorf("oidc: fetch jwks: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("oidc: fetch jwks: %s", resp.Status)
	}
	var jwks struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&jwks); err != nil {
		return fmt.Errorf("oidc: decode jwks: %w", err)
	}
	if len(jwks.Keys) == 0 {
		return errors.New("oidc: jwks has no keys")
	}
	return nil
}

// lookupClaim returns the claim called name. A name that is not a
// top-level claim and contains dots is looked up as a path into nested
// objects, e.g. "realm_access.roles".
func lookupClaim(claims map[string]any, name string) (any, bool) {
	if name == "" {
		return nil, false
	}
	if v, ok := claims[name]; ok && v != nil {
		return v, true
	}
	if !strings.Contains(name, ".") {
		return nil, false
	}
	var cur any = claims
	for _, part := range strings.Split(name, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[part]; !ok || cur == nil {
			return nil, false
		}
	}
	return cur, true
}

// claimString stringifies a string, number or boolean claim value; arrays
// of those are joined with ",". Other values yield "".
func claimString(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case []any:
		var parts []string
		for _, e := range v {
			if s := claimString(e); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	}
	return ""
}

// claimGroups parses a groups claim: an array of values, or a string split
// on commas when it contains one and on white space otherwise.
func claimGroups(v any) []string {
	var groups []string
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			if _, nested := e.([]any); !nested {
				groups = appendUnique(groups, claimString(e))
			}
		}
	case []string:
		groups = appendUnique(groups, v...)
	case string:
		var parts []string
		if strings.Contains(v, ",") {
			parts = strings.Split(v, ",")
		} else {
			parts = strings.FieldsFunc(v, unicode.IsSpace)
		}
		groups = appendUnique(groups, parts...)
	default:
		groups = appendUnique(groups, claimString(v))
	}
	return groups
}
