//go:build integration

package sso

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestLDAPIntegration runs against a real directory. It is skipped unless
// WEBTOPUI_TEST_LDAP_URL is set:
//
//	WEBTOPUI_TEST_LDAP_URL            ldap://localhost:389 or ldaps://...
//	WEBTOPUI_TEST_LDAP_BIND_DN        service account DN ("" = anonymous)
//	WEBTOPUI_TEST_LDAP_BIND_PASSWORD
//	WEBTOPUI_TEST_LDAP_BASE_DN        e.g. dc=example,dc=org
//	WEBTOPUI_TEST_LDAP_USER           a user that can log in
//	WEBTOPUI_TEST_LDAP_PASSWORD       its password
//	WEBTOPUI_TEST_LDAP_USER_FILTER    optional, default (&(objectClass=person)(uid={username}))
//	WEBTOPUI_TEST_LDAP_STARTTLS       "1" to use StartTLS
//	WEBTOPUI_TEST_LDAP_INSECURE       "1" to skip certificate verification
//	WEBTOPUI_TEST_LDAP_GROUP          optional group DN the user must be in (memberOf)
//
// Run with: go test -tags integration -run LDAPIntegration ./internal/sso/
func TestLDAPIntegration(t *testing.T) {
	env := os.Getenv
	if env("WEBTOPUI_TEST_LDAP_URL") == "" {
		t.Skip("WEBTOPUI_TEST_LDAP_URL not set")
	}
	cfg := LDAPConfig{
		URL:                env("WEBTOPUI_TEST_LDAP_URL"),
		StartTLS:           env("WEBTOPUI_TEST_LDAP_STARTTLS") == "1",
		InsecureSkipVerify: env("WEBTOPUI_TEST_LDAP_INSECURE") == "1",
		BindDN:             env("WEBTOPUI_TEST_LDAP_BIND_DN"),
		BindPassword:       env("WEBTOPUI_TEST_LDAP_BIND_PASSWORD"),
		BaseDN:             env("WEBTOPUI_TEST_LDAP_BASE_DN"),
		UserFilter:         env("WEBTOPUI_TEST_LDAP_USER_FILTER"),
		Timeout:            5 * time.Second,
	}
	user, password := env("WEBTOPUI_TEST_LDAP_USER"), env("WEBTOPUI_TEST_LDAP_PASSWORD")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	if err := cfg.Test(ctx); err != nil {
		t.Fatalf("Test: %v", err)
	}

	id, err := cfg.Authenticate(ctx, user, password)
	if err != nil {
		t.Fatalf("Authenticate(%q): %v", user, err)
	}
	t.Logf("identity: %+v", id)
	if id.Subject == "" || !strings.EqualFold(id.Username, user) {
		t.Errorf("identity = %+v, want a subject and username %q", id, user)
	}
	if group := env("WEBTOPUI_TEST_LDAP_GROUP"); group != "" && !slices.ContainsFunc(id.Groups, func(g string) bool { return strings.EqualFold(g, group) }) {
		t.Errorf("groups = %q, want %q among them", id.Groups, group)
	}

	again, err := cfg.Authenticate(ctx, user, password)
	if err != nil || again.Subject != id.Subject {
		t.Errorf("second login: subject %q, %v; want the same stable subject %q", again.Subject, err, id.Subject)
	}

	for _, tc := range []struct{ name, user, password string }{
		{"wrong password", user, password + "-wrong"},
		{"empty password", user, ""},
		{"unknown user", "no-such-user-webtopui", password},
		{"wildcard", "*", password},
		{"filter injection", user + ")(uid=*", password},
	} {
		if _, err := cfg.Authenticate(ctx, tc.user, tc.password); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("%s: Authenticate = %v, want ErrInvalidCredentials", tc.name, err)
		}
	}
}
