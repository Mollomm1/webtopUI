// Package sso implements the protocol side of webtopUI's external identity
// providers: OpenID Connect (authorization code flow with PKCE), SAML 2.0
// (service provider role) and LDAP / Active Directory password
// authentication.
//
// The package holds no flow state and no global state. HTTP handlers,
// sessions, the database and the per-login state (OIDC state, nonce and PKCE
// verifier, SAML request IDs) live elsewhere: callers generate and store them
// and pass them back in. Every network call takes a context and goes through
// the *http.Client given to the constructor (nil means a client with a 15
// second timeout).
package sso

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

// ErrInvalidCredentials is returned when a username/password pair is
// rejected. It deliberately does not say whether the user exists.
var ErrInvalidCredentials = errors.New("invalid username or password")

// Identity is what a provider asserts about a user.
type Identity struct {
	// Subject is the stable identifier of the user at the provider: the
	// OIDC "sub" claim; the SAML NameID (or the username attribute when the
	// NameID is transient); the LDAP entryUUID, objectGUID (hex) or else the
	// lowercased DN.
	Subject     string
	Username    string
	Email       string
	DisplayName string
	Groups      []string
	// Attributes holds the values of the configured attribute maps.
	// Multi-valued attributes are joined with ",".
	Attributes map[string]string
	// SessionID identifies the login session at the provider, for single
	// logout: the OIDC "sid" claim or the SAML SessionIndex.
	SessionID    string
	NameID       string // SAML
	NameIDFormat string // SAML
	// IDToken is the raw OIDC id_token, used as id_token_hint at logout.
	IDToken string
}

// defaultHTTPTimeout is the timeout of the client used when callers pass a
// nil *http.Client.
const defaultHTTPTimeout = 15 * time.Second

// httpClient returns hc, or a client with a 15 s timeout when hc is nil.
func httpClient(hc *http.Client) *http.Client {
	if hc != nil {
		return hc
	}
	return &http.Client{Timeout: defaultHTTPTimeout}
}

// appendUnique appends the non-empty, trimmed values to dst, skipping
// values already present.
func appendUnique(dst []string, values ...string) []string {
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		dup := false
		for _, have := range dst {
			if have == v {
				dup = true
				break
			}
		}
		if !dup {
			dst = append(dst, v)
		}
	}
	return dst
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
