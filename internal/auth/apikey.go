package auth

import (
	"strings"
)

// API keys look like wtui_<prefix>_<secret>. The prefix (8 base32
// characters) identifies the key in lists and logs; only the SHA-256 of the
// whole key is stored.
const apiKeyScheme = "wtui_"

// NewAPIKey returns a new key and its display prefix.
func NewAPIKey() (key, prefix string) {
	prefix = RandomID(8)
	return apiKeyScheme + prefix + "_" + RandomToken(30), prefix
}

// LooksLikeAPIKey reports whether a bearer token has the API key shape.
func LooksLikeAPIKey(tok string) bool {
	rest, ok := strings.CutPrefix(tok, apiKeyScheme)
	if !ok {
		return false
	}
	p, s, ok := strings.Cut(rest, "_")
	return ok && len(p) == 8 && len(s) >= 32
}
