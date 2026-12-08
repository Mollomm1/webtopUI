package store

import (
	"context"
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
}

// Locked reports whether the account is locked out at now.
func (u *User) Locked(now time.Time) bool { return u.LockedUntil != nil && u.LockedUntil.After(now) }

const userCols = `u.id, u.username, u.display_name, u.email, u.role, u.password_hash, u.disabled,
	u.must_change_password, u.failed_logins, u.locked_until, u.created_at, u.updated_at, u.last_login_at,
	coalesce((select array_agg(gm.group_id::text order by gm.group_id) from group_members gm where gm.user_id = u.id), '{}')`

func scanUser(r pgx.Row) (*User, error) {
	var u User
	err := r.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role, &u.PasswordHash, &u.Disabled,
		&u.MustChangePassword, &u.FailedLogins, &u.LockedUntil, &u.CreatedAt, &u.UpdatedAt, &u.LastLoginAt, &u.GroupIDs)
	if err != nil {
		return nil, mapErr(err)
	}
	return &u, nil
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
		err := tx.QueryRow(ctx, `insert into users (username, display_name, email, role, password_hash, must_change_password)
			values ($1,$2,$3,$4,$5,$6) returning id`,
			u.Username, u.DisplayName, u.Email, u.Role, u.PasswordHash, u.MustChangePassword).Scan(&id)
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
		if _, err := tx.Exec(ctx, `update users set display_name=$2, email=$3, role=$4, disabled=$5,
			must_change_password=$6, updated_at=now() where id=$1`,
			id, u.DisplayName, u.Email, u.Role, u.Disabled, u.MustChangePassword); err != nil {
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
			where gm.group_id = g.id and gm.user_id = $1 and not g.auto_add_users and not (gm.group_id::text = any($2))`,
			userID, groupIDs); err != nil {
			return err
		}
	}
	for _, g := range groupIDs {
		if _, err := tx.Exec(ctx, `insert into group_members (group_id, user_id) values ($1, $2) on conflict do nothing`, g, userID); err != nil {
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
	ID         string
	UserID     string
	CSRFToken  string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

func (s *Store) CreateAuthSession(ctx context.Context, userID string, tokenHash []byte, csrf, ip, ua string, expires time.Time) (*AuthSession, error) {
	a := AuthSession{UserID: userID, CSRFToken: csrf, ExpiresAt: expires}
	err := s.pool.QueryRow(ctx, `insert into auth_sessions (user_id, token_hash, csrf_token, ip, user_agent, expires_at)
		values ($1,$2,$3,$4,$5,$6) returning id, created_at, last_seen_at`,
		userID, tokenHash, csrf, ip, ua, expires).Scan(&a.ID, &a.CreatedAt, &a.LastSeenAt)
	return &a, mapErr(err)
}

// GetAuthSession returns the unexpired login for tokenHash and its user.
func (s *Store) GetAuthSession(ctx context.Context, tokenHash []byte) (*AuthSession, *User, error) {
	var a AuthSession
	err := s.pool.QueryRow(ctx, `select id, user_id, csrf_token, created_at, last_seen_at, expires_at
		from auth_sessions where token_hash=$1 and expires_at > now()`, tokenHash).
		Scan(&a.ID, &a.UserID, &a.CSRFToken, &a.CreatedAt, &a.LastSeenAt, &a.ExpiresAt)
	if err != nil {
		return nil, nil, mapErr(err)
	}
	u, err := s.GetUser(ctx, a.UserID)
	if err != nil {
		return nil, nil, err
	}
	return &a, u, nil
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
