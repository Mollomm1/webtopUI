package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// graphBaseURL is Microsoft Graph, asked for a OneDrive account's drive
// (a variable for tests).
var graphBaseURL = "https://graph.microsoft.com/v1.0"

// refreshMargin: Refresh renews tokens that expire within it.
const refreshMargin = 5 * time.Minute

// NewVerifier returns a PKCE code verifier for AuthCodeURL and Exchange.
func NewVerifier() string { return oauth2.GenerateVerifier() }

func oauthConfig(k *Kind, clientID, clientSecret, redirectURL string) (*oauth2.Config, error) {
	if k == nil || k.OAuth == nil {
		return nil, errors.New("storage kind does not use OAuth")
	}
	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL,
		Scopes:       k.OAuth.Scopes,
		Endpoint:     oauth2.Endpoint{AuthURL: k.OAuth.AuthURL, TokenURL: k.OAuth.TokenURL},
	}, nil
}

// AuthCodeURL is the provider's consent page for a "Connect" flow. state
// is the caller's CSRF token; verifier (from NewVerifier, "" = no PKCE)
// adds an S256 code challenge when the provider supports PKCE. It returns
// "" for a kind without OAuth.
func AuthCodeURL(k *Kind, clientID, redirectURL, state string, verifier string) string {
	cfg, err := oauthConfig(k, clientID, "", redirectURL)
	if err != nil {
		return ""
	}
	keys := make([]string, 0, len(k.OAuth.AuthParams))
	for key := range k.OAuth.AuthParams {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var opts []oauth2.AuthCodeOption
	for _, key := range keys {
		opts = append(opts, oauth2.SetAuthURLParam(key, k.OAuth.AuthParams[key]))
	}
	if verifier != "" && k.OAuth.PKCE {
		opts = append(opts, oauth2.S256ChallengeOption(verifier))
	}
	return cfg.AuthCodeURL(state, opts...)
}

// Exchange trades an authorization code for a token and returns it as
// rclone's token JSON. extra holds mapping settings learned from the
// account: drive_id and drive_type for OneDrive (from Microsoft Graph).
// hc (nil = http.DefaultClient) makes the requests.
func Exchange(ctx context.Context, k *Kind, clientID, clientSecret, redirectURL, code, verifier string, hc *http.Client) (tokenJSON string, extra map[string]string, err error) {
	cfg, err := oauthConfig(k, clientID, clientSecret, redirectURL)
	if err != nil {
		return "", nil, err
	}
	if hc != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, hc)
	}
	var opts []oauth2.AuthCodeOption
	if verifier != "" && k.OAuth.PKCE {
		opts = append(opts, oauth2.VerifierOption(verifier))
	}
	tok, err := cfg.Exchange(ctx, code, opts...)
	if err != nil {
		return "", nil, fmt.Errorf("%s: token exchange: %w", k.Label, err)
	}
	if tok.RefreshToken == "" {
		return "", nil, fmt.Errorf("%s returned no refresh token, so the mount would stop working within an hour; remove webtopUI's access in the account's settings and connect again", k.Label)
	}
	extra = map[string]string{}
	if k.RcloneType == "onedrive" {
		id, typ, err := oneDriveDrive(ctx, tok.AccessToken, hc)
		if err != nil {
			return "", nil, err
		}
		extra["drive_id"], extra["drive_type"] = id, typ
	}
	s, err := tokenToJSON(tok)
	return s, extra, err
}

// Refresh renews tokenJSON (rclone's token JSON) when it has expired or
// expires within a few minutes, and returns the token to store and write
// into the config (tokenJSON itself when it is still fresh). Providers that
// rotate refresh tokens (Microsoft) return a new one with each renewal.
func Refresh(ctx context.Context, k *Kind, clientID, clientSecret, tokenJSON string, hc *http.Client) (string, error) {
	cfg, err := oauthConfig(k, clientID, clientSecret, "")
	if err != nil {
		return "", err
	}
	var t rcloneToken
	if err := json.Unmarshal([]byte(tokenJSON), &t); err != nil {
		return "", fmt.Errorf("invalid OAuth token: %w", err)
	}
	if t.AccessToken != "" && (t.Expiry.IsZero() || time.Until(t.Expiry) > refreshMargin) {
		return tokenJSON, nil
	}
	if t.RefreshToken == "" {
		return "", fmt.Errorf("%s: the access token expired and there is no refresh token; connect the account again", k.Label)
	}
	if hc != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, hc)
	}
	// An expired token makes the token source use the refresh token.
	old := &oauth2.Token{RefreshToken: t.RefreshToken, TokenType: t.TokenType, Expiry: time.Unix(1, 0)}
	tok, err := cfg.TokenSource(ctx, old).Token()
	if err != nil {
		return "", fmt.Errorf("%s: renew the access token (connect the account again if it was revoked): %w", k.Label, err)
	}
	return tokenToJSON(tok)
}

func tokenToJSON(tok *oauth2.Token) (string, error) {
	b, err := json.Marshal(rcloneToken{AccessToken: tok.AccessToken, TokenType: tok.TokenType,
		RefreshToken: tok.RefreshToken, Expiry: tok.Expiry.UTC()})
	return string(b), err
}

// oneDriveDrive asks Graph for the signed-in user's default drive.
func oneDriveDrive(ctx context.Context, accessToken string, hc *http.Client) (id, driveType string, err error) {
	if hc == nil {
		hc = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(graphBaseURL, "/")+"/me/drive", nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("OneDrive: look up the drive: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("OneDrive: look up the drive: %s: %s", resp.Status, strings.TrimSpace(string(body[:min(len(body), 300)])))
	}
	var d struct {
		ID        string `json:"id"`
		DriveType string `json:"driveType"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return "", "", fmt.Errorf("OneDrive: look up the drive: %w", err)
	}
	if d.ID == "" || d.DriveType == "" {
		return "", "", errors.New("OneDrive: the account has no drive (is OneDrive set up for it?)")
	}
	return d.ID, d.DriveType, nil
}
