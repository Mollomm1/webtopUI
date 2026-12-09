package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"webtopui/internal/policy"
)

// Session states (PLAN §6.3).
const (
	// StateStaging and StateStaged are pre-warmed sessions without a user
	// (being built, and ready to be handed out).
	StateStaging     = "staging"
	StateStaged      = "staged"
	StateRequested   = "requested"
	StatePulling     = "pulling"
	StateCreating    = "creating"
	StateStarting    = "starting"
	StateReady       = "ready"
	StateStopping    = "stopping"
	StateStopped     = "stopped"
	StatePaused      = "paused"
	StateTerminating = "terminating"
	StateTerminated  = "terminated"
	StateError       = "error"
)

// LaunchStates are the states of a launch in progress.
var LaunchStates = []string{StateRequested, StatePulling, StateCreating, StateStarting}

// RunningStates count toward max_sessions_per_user and own a container
// (stopped and paused sessions keep theirs).
var RunningStates = []string{StateRequested, StatePulling, StateCreating, StateStarting, StateReady,
	StateStopping, StateStopped, StatePaused}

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

	MasterTokenEnc []byte
	OwnerTokenEnc  []byte
	LaunchIP       string
	ProfileVolume  string
	Network        *string
	LaunchValues   map[string]string
	Banner         Banner
	HooksDone      bool
	PausedAt       *time.Time
	StoppedAt      *time.Time

	// Runtime is the OCI runtime ("" = Docker default).
	Runtime string
	// WebFilterID and EgressGatewayID are the egress controls the session
	// launched with (nil = none / direct).
	WebFilterID     *string
	EgressGatewayID *string
	// Recording is set when the session's screen is recorded.
	Recording bool
	// UsagePool is what the session's running time counts against for usage
	// limits: "" (its user) or a group id (a shared group pool).
	UsagePool string

	// HostID is the Docker host running the session; ZoneID its zone.
	HostID string
	ZoneID *string
	// OwnerReplica is the manager replica running an in-flight launch.
	OwnerReplica string
	// Staging: the staging config that built the session, what it was built
	// for, and when it became staged.
	StagingConfigID    *string
	StagingFingerprint string
	StagedAt           *time.Time
	// IdleCutMs is the Unix ms of the last idle disconnect.
	IdleCutMs int64
}

// Secure reports whether the session runs in Selkies secure mode (Phase 2+).
func (s *Session) Secure() bool { return s.MasterTokenEnc != nil }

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

const sessCols = `s.id, coalesce(s.user_id::text, ''), coalesce(u.username, ''), s.workspace_id, s.workspace_name, s.thumbnail_url, s.state,
	s.error, s.image, s.container_id, s.network_id, s.container_ip, s.auth_user, s.auth_secret_enc, s.resolved_policy,
	s.language, s.timezone, s.keepalive_seconds, s.time_limit_seconds, s.created_at, s.ready_at, s.last_activity_at,
	s.ended_at, s.end_reason, s.master_token_enc, s.owner_token_enc, s.launch_ip, s.profile_volume, s.network,
	s.launch_values, s.banner, s.hooks_done, s.paused_at, s.stopped_at, s.runtime, s.web_filter_id::text,
	s.egress_gateway_id::text, s.recording, s.usage_pool, s.host_id, s.zone_id::text, s.owner_replica,
	s.staging_config_id::text, s.staging_fingerprint, s.staged_at, s.idle_cut_ms`

const sessFrom = ` from sessions s left join users u on u.id = s.user_id`

func scanSession(r pgx.Row) (*Session, error) {
	var s Session
	var pol, lv, banner []byte
	err := r.Scan(&s.ID, &s.UserID, &s.Username, &s.WorkspaceID, &s.WorkspaceName, &s.ThumbnailURL, &s.State,
		&s.Error, &s.Image, &s.ContainerID, &s.NetworkID, &s.ContainerIP, &s.AuthUser, &s.AuthSecretEnc, &pol,
		&s.Language, &s.Timezone, &s.KeepaliveSeconds, &s.TimeLimitSeconds, &s.CreatedAt, &s.ReadyAt,
		&s.LastActivityAt, &s.EndedAt, &s.EndReason, &s.MasterTokenEnc, &s.OwnerTokenEnc, &s.LaunchIP, &s.ProfileVolume,
		&s.Network, &lv, &banner, &s.HooksDone, &s.PausedAt, &s.StoppedAt, &s.Runtime, &s.WebFilterID,
		&s.EgressGatewayID, &s.Recording, &s.UsagePool, &s.HostID, &s.ZoneID, &s.OwnerReplica, &s.StagingConfigID,
		&s.StagingFingerprint, &s.StagedAt, &s.IdleCutMs)
	if err != nil {
		return nil, mapErr(err)
	}
	s.LaunchValues = decodeStringMap(lv)
	_ = json.Unmarshal(banner, &s.Banner)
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
		if exclusiveProfile && sess.ProfileVolume != "" {
			var other string
			err := tx.QueryRow(ctx, `select id from sessions where profile_volume=$1 and state = any($2)
				order by created_at limit 1`, sess.ProfileVolume, profileStates).Scan(&other)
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
		lv := sess.LaunchValues
		if lv == nil {
			lv = map[string]string{}
		}
		return tx.QueryRow(ctx, `insert into sessions (id, user_id, workspace_id, workspace_name, thumbnail_url, state,
			image, auth_user, auth_secret_enc, resolved_policy, language, timezone, keepalive_seconds, time_limit_seconds,
			master_token_enc, owner_token_enc, launch_ip, profile_volume, network, launch_values, banner,
			runtime, web_filter_id, egress_gateway_id, recording, usage_pool, host_id, zone_id, owner_replica)
			values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26,
			$27,$28,$29)
			returning created_at, last_activity_at`,
			sess.ID, sess.UserID, sess.WorkspaceID, sess.WorkspaceName, sess.ThumbnailURL, sess.State, sess.Image,
			sess.AuthUser, sess.AuthSecretEnc, jsonb(sess.ResolvedPolicy), sess.Language, sess.Timezone,
			sess.KeepaliveSeconds, sess.TimeLimitSeconds, sess.MasterTokenEnc, sess.OwnerTokenEnc, sess.LaunchIP,
			sess.ProfileVolume, sess.Network, jsonb(lv), jsonb(sess.Banner), sess.Runtime, sess.WebFilterID,
			sess.EgressGatewayID, sess.Recording, sess.UsagePool, hostOrLocal(sess.HostID), sess.ZoneID,
			sess.OwnerReplica).Scan(&sess.CreatedAt, &sess.LastActivityAt)
	}))
}

func (s *Store) GetSession(ctx context.Context, id string) (*Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `select `+sessCols+sessFrom+` where s.id=$1`, id))
}

// ListUserSessions lists a user's sessions that have not ended.
func (s *Store) ListUserSessions(ctx context.Context, userID string) ([]*Session, error) {
	return s.querySessions(ctx, `where s.user_id=$1 and s.state <> 'terminated' order by s.created_at`, userID)
}

// ListLiveSessions lists every user session that has not ended (staged
// sessions are not listed).
func (s *Store) ListLiveSessions(ctx context.Context) ([]*Session, error) {
	return s.querySessions(ctx, `where s.state <> 'terminated' and s.user_id is not null order by s.created_at`)
}

// ListAllLiveSessions lists every session that has not ended, staged ones included.
func (s *Store) ListAllLiveSessions(ctx context.Context) ([]*Session, error) {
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
	s.syncUsage(ctx, id)
	return ct.RowsAffected() > 0, nil
}

func (s *Store) SetSessionContainer(ctx context.Context, id string, containerID, networkID, ip *string) error {
	_, err := s.pool.Exec(ctx, `update sessions set container_id=coalesce($2, container_id),
		network_id=coalesce($3, network_id), container_ip=coalesce($4, container_ip) where id=$1`, id, containerID, networkID, ip)
	return err
}

// MarkReady moves a starting session to ready.
func (s *Store) MarkReady(ctx context.Context, id string) (bool, error) {
	ct, err := s.pool.Exec(ctx, `update sessions set state='ready', ready_at=coalesce(ready_at, now()), last_activity_at=now(),
		error=null, stopped_at=null where id=$1 and state='starting'`, id)
	if err != nil {
		return false, err
	}
	s.syncUsage(ctx, id)
	return ct.RowsAffected() > 0, nil
}

// MarkTerminated records the end of a session; its shares end with it.
func (s *Store) MarkTerminated(ctx context.Context, id, reason string) error {
	_, err := s.pool.Exec(ctx, `update sessions set state='terminated', ended_at=now(),
		end_reason=coalesce(end_reason, $2), container_ip=null where id=$1`, id, reason)
	s.syncUsage(ctx, id)
	if err == nil {
		_, err = s.pool.Exec(ctx, `update session_participants set revoked_at=now() where session_id=$1 and revoked_at is null`, id)
	}
	return err
}

// MarkStopped records a stopped container.
func (s *Store) MarkStopped(ctx context.Context, id string) (bool, error) {
	ct, err := s.pool.Exec(ctx, `update sessions set state='stopped', stopped_at=now(), error=null where id=$1 and state='stopping'`, id)
	if err != nil {
		return false, err
	}
	s.syncUsage(ctx, id)
	return ct.RowsAffected() > 0, nil
}

// SetPaused moves ready → paused (paused=true) or paused → ready.
func (s *Store) SetPaused(ctx context.Context, id string, paused bool) (bool, error) {
	q := `update sessions set state='paused', paused_at=now() where id=$1 and state='ready'`
	if !paused {
		q = `update sessions set state='ready', paused_at=null, last_activity_at=now() where id=$1 and state='paused'`
	}
	ct, err := s.pool.Exec(ctx, q, id)
	if err != nil {
		return false, err
	}
	s.syncUsage(ctx, id)
	return ct.RowsAffected() > 0, nil
}

// MarkHooksDone records that first_launch/assign ran.
func (s *Store) MarkHooksDone(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `update sessions set hooks_done=true where id=$1`, id)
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

// ProfileInUse reports whether a session that may still mount volume exists.
func (s *Store) ProfileInUse(ctx context.Context, volume string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists(select 1 from sessions where profile_volume=$1 and state = any($2))`,
		volume, profileStates).Scan(&ok)
	return ok, mapErr(err)
}

func hostOrLocal(id string) string {
	if id == "" {
		return LocalHostID
	}
	return id
}

// LocalHostID is the host id of the manager's own Docker daemon.
const LocalHostID = "local"

// SetSessionHost records where a session is placed.
func (s *Store) SetSessionHost(ctx context.Context, id, hostID string, zoneID *string) error {
	_, err := s.pool.Exec(ctx, `update sessions set host_id=$2, zone_id=$3 where id=$1`, id, hostID, zoneID)
	return err
}

// SetIdleCut records an idle disconnect (Unix ms).
func (s *Store) SetIdleCut(ctx context.Context, id string, ms int64) error {
	_, err := s.pool.Exec(ctx, `update sessions set idle_cut_ms=greatest(idle_cut_ms, $2) where id=$1`, id, ms)
	return err
}

// SessionByHostAddr finds the running session with a container address on a host.
func (s *Store) SessionByHostAddr(ctx context.Context, hostID, ip string) (*Session, error) {
	return scanSession(s.pool.QueryRow(ctx, `select `+sessCols+sessFrom+` where s.host_id=$1 and s.container_ip=$2
		and s.state = any($3) order by s.created_at desc limit 1`, hostID, ip,
		append(append([]string{StateStaging, StateStaged}, RunningStates...), StateTerminating)))
}

// HostSessions lists live sessions (including staged ones) on a host.
func (s *Store) HostSessions(ctx context.Context, hostID string) ([]*Session, error) {
	return s.querySessions(ctx, `where s.host_id=$1 and s.state <> 'terminated' order by s.created_at`, hostID)
}
