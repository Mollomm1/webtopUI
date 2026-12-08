package sso

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/go-ldap/ldap/v3"
)

// LDAPConfig configures password authentication against an LDAP directory
// or Active Directory.
type LDAPConfig struct {
	// URL is ldap://host[:389] or ldaps://host[:636].
	URL string
	// StartTLS upgrades an ldap:// connection with StartTLS.
	StartTLS bool
	// InsecureSkipVerify disables verification of the server certificate.
	InsecureSkipVerify bool
	// BindDN and BindPassword are the service account used to search for
	// users; an empty BindDN searches anonymously.
	BindDN, BindPassword string
	// BaseDN is where users are searched (whole subtree).
	BaseDN string
	// UserFilter selects the user. Default
	// "(&(objectClass=person)(uid={username}))"; {username} is replaced
	// with the LDAP-filter-escaped username.
	UserFilter string
	// UsernameAttribute defaults to "uid" (AD: sAMAccountName).
	UsernameAttribute string
	// EmailAttribute and NameAttribute default to "mail" and "cn".
	EmailAttribute, NameAttribute string
	// GroupAttribute defaults to "memberOf"; its values are group DNs.
	GroupAttribute string
	// AttributeMap maps an attribute name to the LDAP attribute it is read
	// from. Multi-valued attributes are joined with ",".
	AttributeMap map[string]string
	// Timeout bounds connecting and each LDAP operation. Default 10 s.
	Timeout time.Duration
}

// withDefaults returns a copy of c with the defaults applied.
func (c LDAPConfig) withDefaults() LDAPConfig {
	c.URL = strings.TrimSpace(c.URL)
	c.UserFilter = firstNonEmpty(strings.TrimSpace(c.UserFilter), "(&(objectClass=person)(uid={username}))")
	c.UsernameAttribute = firstNonEmpty(c.UsernameAttribute, "uid")
	c.EmailAttribute = firstNonEmpty(c.EmailAttribute, "mail")
	c.NameAttribute = firstNonEmpty(c.NameAttribute, "cn")
	c.GroupAttribute = firstNonEmpty(c.GroupAttribute, "memberOf")
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	return c
}

// userFilter returns the search filter for username, escaped as RFC 4515
// requires so that the username cannot alter the filter.
func (c LDAPConfig) userFilter(username string) string {
	return strings.ReplaceAll(c.UserFilter, "{username}", ldap.EscapeFilter(username))
}

// searchAttributes lists the attributes to fetch for a user entry.
func (c LDAPConfig) searchAttributes() []string {
	attrs := appendUnique(nil, c.UsernameAttribute, c.EmailAttribute, c.NameAttribute, c.GroupAttribute, "entryUUID", "objectGUID")
	for _, a := range c.AttributeMap {
		attrs = appendUnique(attrs, a)
	}
	return attrs
}

// Authenticate checks a username and password: it binds with the service
// account (or anonymously when BindDN is empty), searches BaseDN for
// exactly one entry matching UserFilter, then binds as that entry with
// password. An empty username or password is rejected before any bind, so
// that an unauthenticated bind cannot pass for a successful one. No entry,
// several entries or a refused user bind yield ErrInvalidCredentials.
func (c LDAPConfig) Authenticate(ctx context.Context, username, password string) (*Identity, error) {
	c = c.withDefaults()
	if strings.TrimSpace(username) == "" || password == "" {
		return nil, ErrInvalidCredentials
	}
	if c.BaseDN == "" {
		return nil, errors.New("ldap: base DN is required")
	}
	conn, closeConn, err := c.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer closeConn()

	if err := c.serviceBind(conn); err != nil {
		return nil, ctxErr(ctx, err)
	}
	entry, err := c.findUser(conn, username)
	if err != nil {
		return nil, ctxErr(ctx, err)
	}
	if err := conn.Bind(entry.DN, password); err != nil {
		if isLDAPResult(err) {
			return nil, ErrInvalidCredentials
		}
		return nil, ctxErr(ctx, fmt.Errorf("ldap: user bind: %w", err))
	}
	return c.identity(entry, username), nil
}

// Test connects, binds with the service account and reads BaseDN.
func (c LDAPConfig) Test(ctx context.Context) error {
	c = c.withDefaults()
	if c.BaseDN == "" {
		return errors.New("ldap: base DN is required")
	}
	conn, closeConn, err := c.connect(ctx)
	if err != nil {
		return err
	}
	defer closeConn()
	if err := c.serviceBind(conn); err != nil {
		return ctxErr(ctx, err)
	}
	req := ldap.NewSearchRequest(c.BaseDN, ldap.ScopeBaseObject, ldap.NeverDerefAliases,
		1, c.timeLimit(), false, "(objectClass=*)", []string{"1.1"}, nil)
	if _, err := conn.Search(req); err != nil {
		return ctxErr(ctx, fmt.Errorf("ldap: read base DN %q: %w", c.BaseDN, err))
	}
	return nil
}

// connect dials the server, upgrades the connection with StartTLS when
// configured, and returns it with a function that closes it. Cancelling
// ctx closes the connection, aborting any operation in progress.
func (c LDAPConfig) connect(ctx context.Context) (*ldap.Conn, func(), error) {
	u, err := url.Parse(c.URL)
	if err != nil {
		return nil, nil, fmt.Errorf("ldap: invalid URL %q: %w", c.URL, err)
	}
	host, port := u.Hostname(), u.Port()
	var useTLS bool
	switch u.Scheme {
	case "ldap":
		port = firstNonEmpty(port, "389")
	case "ldaps":
		port = firstNonEmpty(port, "636")
		useTLS = true
	default:
		return nil, nil, fmt.Errorf("ldap: URL %q must start with ldap:// or ldaps://", c.URL)
	}
	if host == "" {
		return nil, nil, fmt.Errorf("ldap: URL %q has no host", c.URL)
	}
	if useTLS && c.StartTLS {
		return nil, nil, errors.New("ldap: StartTLS is only valid with ldap:// URLs")
	}
	tlsConfig := &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: c.InsecureSkipVerify, //nolint:gosec // explicit admin choice
		MinVersion:         tls.VersionTLS12,
	}

	dialCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: c.Timeout}
	var nc net.Conn
	if useTLS {
		nc, err = (&tls.Dialer{NetDialer: dialer, Config: tlsConfig}).DialContext(dialCtx, "tcp", addr)
	} else {
		nc, err = dialer.DialContext(dialCtx, "tcp", addr)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("ldap: connect to %s: %w", addr, err)
	}

	conn := ldap.NewConn(nc, useTLS)
	conn.Start()
	conn.SetTimeout(c.Timeout)
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	closeConn := func() {
		stop()
		conn.Close()
	}
	if c.StartTLS {
		// The TLS handshake has no timeout of its own: close the
		// connection if it takes longer than Timeout.
		tlsCtx, cancelTLS := context.WithTimeout(ctx, c.Timeout)
		stopTLS := context.AfterFunc(tlsCtx, func() { conn.Close() })
		err := conn.StartTLS(tlsConfig)
		stopTLS()
		cancelTLS()
		if err != nil {
			closeConn()
			return nil, nil, ctxErr(ctx, fmt.Errorf("ldap: StartTLS: %w", err))
		}
	}
	return conn, closeConn, nil
}

// serviceBind binds with the service account, or does nothing (anonymous)
// when no bind DN is configured.
func (c LDAPConfig) serviceBind(conn *ldap.Conn) error {
	if c.BindDN == "" {
		return nil
	}
	if c.BindPassword == "" {
		return errors.New("ldap: bind password is required with a bind DN")
	}
	if err := conn.Bind(c.BindDN, c.BindPassword); err != nil {
		return fmt.Errorf("ldap: service bind as %q: %w", c.BindDN, err)
	}
	return nil
}

// findUser returns the single entry under BaseDN matching the user filter.
func (c LDAPConfig) findUser(conn *ldap.Conn, username string) (*ldap.Entry, error) {
	req := ldap.NewSearchRequest(c.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
		2, c.timeLimit(), false, c.userFilter(username), c.searchAttributes(), nil)
	req.EnforceSizeLimit = true
	res, err := conn.Search(req)
	if errors.Is(err, ldap.ErrSizeLimitExceeded) || ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return nil, ErrInvalidCredentials // more than one match
	}
	if err != nil {
		return nil, fmt.Errorf("ldap: search user: %w", err)
	}
	if len(res.Entries) != 1 {
		return nil, ErrInvalidCredentials
	}
	return res.Entries[0], nil
}

// identity maps a user entry to an Identity.
func (c LDAPConfig) identity(e *ldap.Entry, username string) *Identity {
	id := &Identity{
		Subject:     ldapSubject(e),
		Username:    firstNonEmpty(e.GetEqualFoldAttributeValue(c.UsernameAttribute), username),
		Email:       e.GetEqualFoldAttributeValue(c.EmailAttribute),
		DisplayName: e.GetEqualFoldAttributeValue(c.NameAttribute),
		Groups:      appendUnique(nil, e.GetEqualFoldAttributeValues(c.GroupAttribute)...),
	}
	if len(c.AttributeMap) > 0 {
		id.Attributes = make(map[string]string, len(c.AttributeMap))
		for name, attr := range c.AttributeMap {
			if v := appendUnique(nil, e.GetEqualFoldAttributeValues(attr)...); len(v) > 0 {
				id.Attributes[name] = strings.Join(v, ",")
			}
		}
	}
	return id
}

// timeLimit is the server-side search time limit in seconds.
func (c LDAPConfig) timeLimit() int {
	return max(1, int(c.Timeout/time.Second))
}

// ldapSubject returns the entry's stable identifier: entryUUID (OpenLDAP
// and RFC 4530 servers), objectGUID as hex (Active Directory), else the
// lowercased DN.
func ldapSubject(e *ldap.Entry) string {
	if v := e.GetEqualFoldAttributeValue("entryUUID"); v != "" {
		return strings.ToLower(v)
	}
	if v := e.GetEqualFoldRawAttributeValue("objectGUID"); len(v) > 0 {
		return hex.EncodeToString(v)
	}
	return strings.ToLower(e.DN)
}

// isLDAPResult reports whether err is a result code sent by the server, as
// opposed to a client-side or network error.
func isLDAPResult(err error) bool {
	var le *ldap.Error
	return errors.As(err, &le) && le.ResultCode < ldap.ErrorNetwork
}

// ctxErr returns the context's error when it is done, which explains the
// network error an aborted operation produces; otherwise err.
func ctxErr(ctx context.Context, err error) error {
	if errors.Is(err, ErrInvalidCredentials) || ctx.Err() == nil {
		return err
	}
	return fmt.Errorf("ldap: %w", ctx.Err())
}
