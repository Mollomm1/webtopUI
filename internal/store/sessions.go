package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"webtopui/internal/policy"
)

// Session states (PLAN §6.3; pause/stop arrive in Phase 2).
const (
	StateRequested   = "requested"
	StatePulling     = "pulling"
	StateCreating    = "creating"
	StateStarting    = "starting"
	StateReady       = "ready"
	StateTerminating = "terminating"
	StateTerminated  = "terminated"
	StateError       = "error"
)

// RunningStates count toward max_sessions_per_user and own a container.
var RunningStates = []string{StateRequested, StatePulling, StateCreating, StateStarting, StateReady}

// ErrLimit is returned when a user already runs max_sessions_per_user sessions.
var ErrLimit = errors.New("session limit reached")

// profileStates are the states in which a session may still have its
// workspace's persistent profile volume mounted.
var profileStates = append(append([]string(nil), RunningStates...), StateTerminating)

// ProfileInUseError is returned when a workspace keeps a persistent profile
// and the user already has a session of it. Two containers writing the same
// profile corrupt each other's desktop state (X11 authority, sound server,
// browser profile locks), so a profile is only ever mounted once.
type ProfileInUseError struct{ SessionID string }

func (e *ProfileInUseError) Error() string {
	return "persistent profile in use by session " + e.SessionID
}

type Session struct {
	ID               string
	UserID           string
	Username         string
	WorkspaceID      *string
	WorkspaceName    string
	ThumbnailURL     string
	State            string
	Error            *string
	Image            string
	ContainerID      *string
	NetworkID        *string
	ContainerIP      *string
	AuthUser         string
	AuthSecretEnc    []byte
	ResolvedPolicy   policy.Values
	Language         string
	Timezone         string
	KeepaliveSeconds int
	TimeLimitSeconds int
	CreatedAt        time.Time
	ReadyAt          *time.Time
	LastActivityAt   time.Time
	EndedAt          *time.Time
	EndReason        *string
}

// Running reports whether the session owns (or is about to own) a container.
func (s *Session) Running() bool {
	for _, st := range RunningStates {
		if s.State == st {
			return true
		}
	}
	return false
}

// ExpiresAt is when the reaper will delete the session: the earlier of the
// time limit and, when no client is connected, keepalive expiration.
func (s *Session) ExpiresAt(connected bool) *time.Time {
	var t *time.Time
	if s.TimeLimitSeconds > 0 {
		x := s.CreatedAt.Add(time.Duration(s.TimeLimitSeconds) * time.Second)
		t = &x
	}
	if !connected && s.KeepaliveSeconds > 0 && s.State == StateReady {
		x := s.LastActivityAt.Add(time.Duration(s.KeepaliveSeconds) * time.Second)
		if t == nil || x.Before(*t) {
			t = &x
		}
	}
	return t
}

const sessCols = `s.id, s.user_id, coalesce(u.username, ''), s.workspace_id, s.workspace_name, s.thumbnail_url, s.state,
	s.error, s.image, s.container_id, s.network_id, s.container_ip, s.auth_user, s.auth_secret_enc, s.resolved_policy,
	s.language, s.timezone, s.keepalive_seconds, s.time_limit_seconds, s.created_at, s.ready_at, s.last_activity_at,
	s.ended_at, s.end_reason`

const sessFrom = ` from sessions s left join users u on u.id = s.user_id`

func scanSession(r pgx.Row) (*Session, error) {
	var s Session
	var pol []byte
	err := r.Scan(&s.ID, &s.UserID, &s.Username, &s.WorkspaceID, &s.WorkspaceName, &s.ThumbnailURL, &s.State,
		&s.Error, &s.Image, &s.ContainerID, &s.NetworkID, &s.ContainerIP, &s.AuthUser, &s.AuthSecretEnc, &pol,
		&s.Language, &s.Timezone, &s.KeepaliveSeconds, &s.TimeLimitSeconds, &s.CreatedAt, &s.ReadyAt,
		&s.LastActivityAt, &s.EndedAt, &s.EndReason)
	if err != nil {
		return nil, mapErr(err)
	}
	m := map[string]any{}
	_ = json.Unmarshal(pol, &m)
	s.ResolvedPolicy = policy.SanitizeKnown(m)
	return &s, nil
}

func (s *Store) querySessions(ctx context.Context, where string, args ...any) ([]*Session, error) {
	rows, err := s.pool.Query(ctx, `select `+sessCols+sessFrom+` `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Session{}
	for rows.Next() {
		x, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// CreateSession inserts sess unless the user already runs max sessions or,
// with exclusiveProfile, already has a session of the same workspace.
func (s *Store) CreateSession(ctx context.Context, sess *Session, max int, exclusiveProfile bool) error {
	return mapErr(s.tx(ctx, func(tx pgx.Tx) error {
		// Serialize launches per user so two concurrent requests cannot both pass the limit.
		if _, err := tx.Exec(ctx, `select 1 from users where id=$1 for update`, sess.UserID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `select count(*) from sessions where user_id=$1 and state = any($2)`,
			sess.UserID, RunningStates).Scan(&n); err != nil {
			return err
		}
		if exclusiveProfile && sess.WorkspaceID != nil {
			var other string
			err := tx.QueryRow(ctx, `select id from sessions where user_id=$1 and workspace_id=$2 and state = any($3)
				order by created_at limit 1`, sess.UserID, *sess.WorkspaceID, profileStates).Scan(&other)
			if err == nil {
				return &ProfileInUseError{SessionID: other}
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
		}
		if max > 0 && n >= max {
			return ErrLimit
		}
		return tx.QueryRow(ctx, `insert into sessions (id, user_id, workspace_id, workspace_name, thumbnail_url, state,
			image, auth_user, auth_secret_enc, resolved_policy, language, timezone, keepalive_seconds, time_limit_seconds)
			values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) returning created_at, last_activity_at`,
			sess.ID, sess.UserID, sess.WorkspaceID, sess.WorkspaceName, sess.ThumbnailURL, sess.State, sess.Image,
			sess.AuthUser, sess.AuthSecretEnc, jsonb(sess.ResolvedPolicy), sess.Language, sess.Timezone,
			sess.KeepaliveSeconds, sess.TimeLimitSeconds).Scan(&sess.CreatedAt, &sess.LastActivityAt)
	}))
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `select `+sessCols+sessFrom+` where s.id=$1`, id))
}

// ListUserSessions lists a user's sessions that have not ended.
func (s *Store) ListUserSessions(ctx context.Context, userID string) ([]*Session, error) {
	return s.querySessions(ctx, `where s.user_id=$1 and s.state <> 'terminated' order by s.created_at`, userID)
}

// ListLiveSessions lists every session that has not ended.
func (s *Store) ListLiveSessions(ctx context.Context) ([]*Session, error) {
	return s.querySessions(ctx, `where s.state <> 'terminated' order by s.created_at`)
}

// SessionsInStates lists sessions in any of states.
func (s *Store) SessionsInStates(ctx context.Context, states ...string) ([]*Session, error) {
	return s.querySessions(ctx, `where s.state = any($1) order by s.created_at`, states)
}

// CountWorkspaceRunning counts running sessions of a workspace.
func (s *Store) CountWorkspaceRunning(ctx context.Context, workspaceID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from sessions where workspace_id=$1 and state = any($2)`,
		workspaceID, RunningStates).Scan(&n)
	return n, mapErr(err)
}

// SetState moves a session to state if it is currently in one of from (any state when from is empty).
// It reports whether the row changed.
func (s *Store) SetState(ctx context.Context, id, state string, errMsg *string, from ...string) (bool, error) {
	q := `update sessions set state=$2, error=coalesce($3, error) where id=$1`
	args := []any{id, state, errMsg}
	if len(from) > 0 {
		q += ` and state = any($4)`
		args = append(args, from)
	}
	ct, err := s.pool.Exec(ctx, q, args...)
	if err != nil {
		return false, mapErr(err)
	}
	return ct.RowsAffected() > 0, nil
}

func (s *Store) SetSessionContainer(ctx context.Context, id string, containerID, networkID, ip *string) error {
	_, err := s.pool.Exec(ctx, `update sessions set container_id=coalesce($2, container_id),
		network_id=coalesce($3, network_id), container_ip=coalesce($4, container_ip) where id=$1`, id, containerID, networkID, ip)
	return err
}

// MarkReady moves a starting session to ready.
func (s *Store) MarkReady(ctx context.Context, id string) (bool, error) {
	ct, err := s.pool.Exec(ctx, `update sessions set state='ready', ready_at=now(), last_activity_at=now(), error=null
		where id=$1 and state='starting'`, id)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() > 0, nil
}

// MarkTerminated records the end of a session.
func (s *Store) MarkTerminated(ctx context.Context, id, reason string) error {
	_, err := s.pool.Exec(ctx, `update sessions set state='terminated', ended_at=now(),
		end_reason=coalesce(end_reason, $2), container_ip=null where id=$1`, id, reason)
	return err
}

// SetEndReason records why a session is ending (first reason wins).
func (s *Store) SetEndReason(ctx context.Context, id, reason string) error {
	_, err := s.pool.Exec(ctx, `update sessions set end_reason=coalesce(end_reason, $2) where id=$1`, id, reason)
	return err
}

// TouchActivity sets last_activity_at=now() for ids.
func (s *Store) TouchActivity(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `update sessions set last_activity_at=now() where id = any($1) and state='ready'`, ids)
	return err
}
