package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

type User struct {
	ID                 string     `json:"id"`
	Username           string     `json:"username"`
	DisplayName        string     `json:"display_name"`
	Email              string     `json:"email"`
	Role               string     `json:"role"`
	PasswordHash       string     `json:"-"`
	Disabled           bool       `json:"disabled"`
	MustChangePassword bool       `json:"must_change_password"`
	FailedLogins       int        `json:"-"`
	LockedUntil        *time.Time `json:"locked_until"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"-"`
	LastLoginAt        *time.Time `json:"last_login_at"`
	GroupIDs           []string   `json:"group_ids"`

	// Realm is local, oidc, saml or ldap; ProviderID is set for the others.
	Realm        string
	ProviderID   *string
	ProviderName *string
	ExternalID   *string
	Attributes   map[string]string
	// TOTPSecretEnc is the sealed TOTP secret (nil = TOTP off).
	TOTPSecretEnc []byte
	TOTPLastStep  int64
	WebAuthnCount int
	RecoveryCount int
}

// HasMFA reports whether the user has any second factor.
func (u *User) HasMFA() bool { return u.TOTPSecretEnc != nil || u.WebAuthnCount > 0 }

// Locked reports whether the account is locked out at now.
func (u *User) Locked(now time.Time) bool { return u.LockedUntil != nil && u.LockedUntil.After(now) }

const userCols = `u.id, u.username, u.display_name, u.email, u.role, u.password_hash, u.disabled,
	u.must_change_password, u.failed_logins, u.locked_until, u.created_at, u.updated_at, u.last_login_at,
	coalesce((select array_agg(gm.group_id::text order by gm.group_id) from group_members gm where gm.user_id = u.id), '{}'),
	u.realm, u.provider_id, (select p.name from auth_providers p where p.id = u.provider_id), u.external_id,
	u.attributes, u.totp_secret_enc, u.totp_last_step,
	(select count(*) from webauthn_credentials w where w.user_id = u.id),
	(select count(*) from recovery_codes c where c.user_id = u.id)`

func scanUser(r pgx.Row) (*User, error) {
	var u User
	var attrs []byte
	err := r.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.PasswordHash, &u.Disabled,
		&u.MustChangePassword, &u.FailedLogins, &u.LockedUntil, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt, &u.GroupIDs,
		&u.Realm, &u.ProviderID, &u.ProviderName, &u.ExternalID, &attrs, &u.TOTPSecretEnc, &u.TOTPLastStep,
		&u.WebAuthnCount, &u.RecoveryCount)
	if err != nil {
		return nil, mapErr(err)
	}
	u.Attributes = decodeStringMap(attrs)
	return &u, nil
}

func decodeStringMap(b []byte) map[string]string {
	m := map[string]string{}
	var raw map[string]any
	if json.Unmarshal(b, &raw) == nil {
		for k, v := range raw {
			if s, ok := v.(string); ok {
				m[k] = s
			}
		}
	}
	return m
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from users`).Scan(&n)
	return n, err
}

// CreateUser inserts u, adds it to groupIDs and to every auto-add group.
func (s *Store) CreateUser(ctx context.Context, u *User, groupIDs []string) (*User, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		realm := u.Realm
		if realm == "" {
			realm = "local"
		}
		attrs := u.Attributes
		if attrs == nil {
			attrs = map[string]string{}
		}
		err := tx.QueryRow(ctx, `insert into users (username, display_name, email, role, password_hash, must_change_password,
			realm, provider_id, external_id, attributes)
			values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) returning id`,
			u.Username, u.DisplayName, u.Email, u.Role, u.PasswordHash, u.MustChangePassword,
			realm, u.ProviderID, u.ExternalID, jsonb(attrs)).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `insert into group_members (group_id, user_id)
			select id, $1 from groups where auto_add_users on conflict do nothing`, id); err != nil {
			return err
		}
		return setUserGroups(ctx, tx, id, groupIDs, false)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetUser(ctx, id)
}

// CreateFirstAdmin creates an admin only if no user exists yet (atomic).
func (s *Store) CreateFirstAdmin(ctx context.Context, username, hash string) (*User, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `lock table users in exclusive mode`); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `select count(*) from users`).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrConflict
		}
		if err := tx.QueryRow(ctx, `insert into users (username, role, password_hash) values ($1, 'admin', $2) returning id`,
			username, hash).Scan(&id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into group_members (group_id, user_id)
			select id, $1 from groups where auto_add_users on conflict do nothing`, id)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetUser(ctx, id)
}

func (s *Store) GetUser(ctx context.Context, id string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `select `+userCols+` from users u where u.id = $1`, id))
}

func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	return scanUser(s.pool.QueryRow(ctx, `select `+userCols+` from users u where lower(u.username) = lower($1)`, username))
}

func (s *Store) ListUsers(ctx context.Context) ([]*User, error) {
	rows, err := s.pool.Query(ctx, `select `+userCols+` from users u order by lower(u.username)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UserPatch holds optional changes; nil fields are left alone.
type UserPatch struct {
	DisplayName        *string
	Email              *string
	Role               *string
	Disabled           *bool
	MustChangePassword *bool
	GroupIDs           *[]string
	Attributes         *map[string]string
}

func (s *Store) UpdateUser(ctx context.Context, id string, p UserPatch) (*User, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		u, err := scanUser(tx.QueryRow(ctx, `select `+userCols+` from users u where u.id = $1 for update`, id))
		if err != nil {
			return err
		}
		if p.DisplayName != nil {
			u.DisplayName = *p.DisplayName
		}
		if p.Email != nil {
			u.Email = *p.Email
		}
		if p.Role != nil {
			u.Role = *p.Role
		}
		if p.Disabled != nil {
			u.Disabled = *p.Disabled
		}
		if p.MustChangePassword != nil {
			u.MustChangePassword = *p.MustChangePassword
		}
		if p.Attributes != nil {
			u.Attributes = *p.Attributes
		}
		if _, err := tx.Exec(ctx, `update users set display_name=$2, email=$3, role=$4, disabled=$5,
			must_change_password=$6, attributes=$7, updated_at=now() where id=$1`,
			id, u.DisplayName, u.Email, u.Role, u.Disabled, u.MustChangePassword, jsonb(u.Attributes)); err != nil {
			return err
		}
		if p.GroupIDs != nil {
			return setUserGroups(ctx, tx, id, *p.GroupIDs, true)
		}
		return nil
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetUser(ctx, id)
}

// setUserGroups adds the user to groupIDs; with replace it also leaves every
// other non-auto group. Auto-add groups ("All Users") always keep the user.
func setUserGroups(ctx context.Context, tx pgx.Tx, userID string, groupIDs []string, replace bool) error {
	if replace {
		if _, err := tx.Exec(ctx, `delete from group_members gm using groups g
			where gm.group_id = g.id and gm.user_id = $1 and not g.auto_add_users and gm.source = 'manual'
			and not (gm.group_id::text = any($2))`,
			userID, groupIDs); err != nil {
			return err
		}
	}
	for _, g := range groupIDs {
		if _, err := tx.Exec(ctx, `insert into group_members (group_id, user_id) values ($1, $2)
			on conflict (group_id, user_id) do update set source = 'manual'`, g, userID); err != nil {
			return err
		}
	}
	return nil
}

// SetPassword stores a new hash, clears lockout, and sets must_change_password.
func (s *Store) SetPassword(ctx context.Context, id, hash string, mustChange bool) error {
	ct, err := s.pool.Exec(ctx, `update users set password_hash=$2, must_change_password=$3, failed_logins=0,
		locked_until=null, updated_at=now() where id=$1`, id, hash, mustChange)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteUser(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from users where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CountAdmins counts enabled admins.
func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from users where role='admin' and not disabled`).Scan(&n)
	return n, err
}

// RecordLoginFailure increments the failure counter and locks the account
// for lockFor once threshold is reached (threshold 0 disables lockout).
func (s *Store) RecordLoginFailure(ctx context.Context, id string, threshold int, lockFor time.Duration) error {
	_, err := s.pool.Exec(ctx, `update users set
		failed_logins = failed_logins + 1,
		locked_until = case when $2::int > 0 and failed_logins + 1 >= $2::int
			then now() + make_interval(secs => $3::float8) else locked_until end
		where id = $1`, id, threshold, lockFor.Seconds())
	return err
}

func (s *Store) RecordLoginSuccess(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `update users set failed_logins=0, locked_until=null, last_login_at=now() where id=$1`, id)
	return err
}

func (s *Store) Unlock(ctx context.Context, id string) (*User, error) {
	ct, err := s.pool.Exec(ctx, `update users set failed_logins=0, locked_until=null where id=$1`, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetUser(ctx, id)
}

// ---- dashboard logins ----

type AuthSession struct {
	ID                string
	UserID            string
	CSRFToken         string
	CreatedAt         time.Time
	LastSeenAt        time.Time
	ExpiresAt         time.Time
	MFAEnrollRequired bool
	// SSO login details, for single logout.
	ProviderID      *string
	SSOSubject      string
	SSOSession      string
	SSONameIDFormat string
	IDTokenEnc      []byte
}

// NewLogin describes a login to create.
type NewLogin struct {
	UserID            string
	TokenHash         []byte
	CSRF, IP, UA      string
	Expires           time.Time
	MFAEnrollRequired bool
	ProviderID        *string
	SSOSubject        string
	SSOSession        string
	SSONameIDFormat   string
	IDTokenEnc        []byte
}

func (s *Store) CreateAuthSession(ctx context.Context, n NewLogin) (*AuthSession, error) {
	a := AuthSession{UserID: n.UserID, CSRFToken: n.CSRF, ExpiresAt: n.Expires, MFAEnrollRequired: n.MFAEnrollRequired,
		ProviderID: n.ProviderID, SSOSubject: n.SSOSubject, SSOSession: n.SSOSession, SSONameIDFormat: n.SSONameIDFormat,
		IDTokenEnc: n.IDTokenEnc}
	err := s.pool.QueryRow(ctx, `insert into auth_sessions (user_id, token_hash, csrf_token, ip, user_agent, expires_at,
		mfa_enroll_required, provider_id, sso_subject, sso_session, sso_name_id_format, id_token_enc)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) returning id, created_at, last_seen_at`,
		n.UserID, n.TokenHash, n.CSRF, n.IP, n.UA, n.Expires, n.MFAEnrollRequired, n.ProviderID, n.SSOSubject,
		n.SSOSession, n.SSONameIDFormat, n.IDTokenEnc).Scan(&a.ID, &a.CreatedAt, &a.LastSeenAt)
	return &a, mapErr(err)
}

const authCols = `id, user_id, csrf_token, created_at, last_seen_at, expires_at, mfa_enroll_required, provider_id,
	sso_subject, sso_session, sso_name_id_format, id_token_enc`

func scanAuth(r pgx.Row) (*AuthSession, error) {
	var a AuthSession
	err := r.Scan(&a.ID, &a.UserID, &a.CSRFToken, &a.CreatedAt, &a.LastSeenAt, &a.ExpiresAt, &a.MFAEnrollRequired,
		&a.ProviderID, &a.SSOSubject, &a.SSOSession, &a.SSONameIDFormat, &a.IDTokenEnc)
	if err != nil {
		return nil, mapErr(err)
	}
	return &a, nil
}

// GetAuthSession returns the unexpired login for tokenHash and its user.
func (s *Store) GetAuthSession(ctx context.Context, tokenHash []byte) (*AuthSession, *User, error) {
	a, err := scanAuth(s.pool.QueryRow(ctx, `select `+authCols+` from auth_sessions where token_hash=$1 and expires_at > now()`, tokenHash))
	if err != nil {
		return nil, nil, err
	}
	u, err := s.GetUser(ctx, a.UserID)
	if err != nil {
		return nil, nil, err
	}
	return a, u, nil
}

// ClearMFAEnroll lifts the enrollment restriction of a user's logins once they have a factor.
func (s *Store) ClearMFAEnroll(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `update auth_sessions set mfa_enroll_required=false where user_id=$1`, userID)
	return err
}

// SSOLogins lists the logins created by provider for subject (and IdP session sid when not empty).
func (s *Store) SSOLogins(ctx context.Context, providerID, subject, sid string) ([]*AuthSession, error) {
	rows, err := s.pool.Query(ctx, `select `+authCols+` from auth_sessions where provider_id=$1
		and ($2 = '' or sso_subject=$2) and ($3 = '' or sso_session=$3) and ($2 <> '' or $3 <> '')`, providerID, subject, sid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*AuthSession
	for rows.Next() {
		a, err := scanAuth(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AuthSessionValid reports whether login id still exists, is unexpired, and its user is enabled.
func (s *Store) AuthSessionValid(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists(select 1 from auth_sessions a join users u on u.id = a.user_id
		where a.id=$1 and a.expires_at > now() and not u.disabled)`, id).Scan(&ok)
	return ok, mapErr(err)
}

// ExtendAuthSession moves the idle expiry forward but never past the absolute limit.
func (s *Store) ExtendAuthSession(ctx context.Context, id string, idleExpiry, absoluteExpiry time.Time) error {
	_, err := s.pool.Exec(ctx, `update auth_sessions set last_seen_at=now(), expires_at=least($2::timestamptz, $3::timestamptz) where id=$1`,
		id, idleExpiry, absoluteExpiry)
	return err
}

func (s *Store) DeleteAuthSession(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `delete from auth_sessions where id=$1`, id)
	return err
}

// DeleteUserAuthSessions logs a user out everywhere except keepID ("" = everywhere).
func (s *Store) DeleteUserAuthSessions(ctx context.Context, userID, keepID string) error {
	_, err := s.pool.Exec(ctx, `delete from auth_sessions where user_id=$1 and id::text <> $2`, userID, keepID)
	return err
}

func (s *Store) DeleteExpiredAuthSessions(ctx context.Context) (int64, error) {
	ct, err := s.pool.Exec(ctx, `delete from auth_sessions where expires_at <= now()`)
	return ct.RowsAffected(), err
}
