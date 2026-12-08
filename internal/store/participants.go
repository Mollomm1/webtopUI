package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// Participant kinds.
const (
	ParticipantUser   = "user"   // shared with a named user
	ParticipantLink   = "link"   // shared by link
	ParticipantShadow = "shadow" // an admin watching or controlling
)

// Participant is someone besides the owner with access to a session: a
// share or an admin shadow. Each holds its own Selkies token.
type Participant struct {
	ID            string
	SessionID     string
	Kind          string
	Mode          string // view | control
	UserID        *string
	Username      *string
	RequireLogin  bool
	Label         string
	TokenEnc      []byte
	CreatedByID   *string
	CreatedByName string
	CreatedAt     time.Time
	ExpiresAt     *time.Time
	RevokedAt     *time.Time
	LastUsedAt    *time.Time
}

// Active reports whether the participant may still connect at now.
func (p *Participant) Active(now time.Time) bool {
	return p.RevokedAt == nil && (p.ExpiresAt == nil || p.ExpiresAt.After(now))
}

const partCols = `p.id, p.session_id, p.kind, p.mode, p.user_id, u.username, p.require_login, p.label, p.token_enc,
	p.created_by, p.created_by_name, p.created_at, p.expires_at, p.revoked_at, p.last_used_at`

const partFrom = ` from session_participants p left join users u on u.id = p.user_id`

func scanParticipant(r pgx.Row) (*Participant, error) {
	var p Participant
	if err := r.Scan(&p.ID, &p.SessionID, &p.Kind, &p.Mode, &p.UserID, &p.Username, &p.RequireLogin, &p.Label, &p.TokenEnc,
		&p.CreatedByID, &p.CreatedByName, &p.CreatedAt, &p.ExpiresAt, &p.RevokedAt, &p.LastUsedAt); err != nil {
		return nil, mapErr(err)
	}
	return &p, nil
}

func (s *Store) queryParticipants(ctx context.Context, where string, args ...any) ([]*Participant, error) {
	rows, err := s.pool.Query(ctx, `select `+partCols+partFrom+` `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Participant{}
	for rows.Next() {
		p, err := scanParticipant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// CreateParticipant inserts p; linkHash is set for link shares.
func (s *Store) CreateParticipant(ctx context.Context, p *Participant, linkHash []byte) error {
	return mapErr(s.pool.QueryRow(ctx, `insert into session_participants (session_id, kind, mode, user_id, link_token_hash,
		require_login, label, token_enc, created_by, created_by_name, expires_at)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) returning id, created_at`,
		p.SessionID, p.Kind, p.Mode, p.UserID, linkHash, p.RequireLogin, p.Label, p.TokenEnc, p.CreatedByID,
		p.CreatedByName, p.ExpiresAt).Scan(&p.ID, &p.CreatedAt))
}

func (s *Store) GetParticipant(ctx context.Context, id string) (*Participant, error) {
	return scanParticipant(s.pool.QueryRow(ctx, `select `+partCols+partFrom+` where p.id=$1`, id))
}

// ParticipantByLink returns the link share with this token hash.
func (s *Store) ParticipantByLink(ctx context.Context, hash []byte) (*Participant, error) {
	return scanParticipant(s.pool.QueryRow(ctx, `select `+partCols+partFrom+` where p.link_token_hash=$1`, hash))
}

// SessionParticipants lists a session's participants (all = include revoked and expired).
func (s *Store) SessionParticipants(ctx context.Context, sessionID string, all bool) ([]*Participant, error) {
	if all {
		return s.queryParticipants(ctx, `where p.session_id=$1 order by p.created_at`, sessionID)
	}
	return s.queryParticipants(ctx, `where p.session_id=$1 and p.revoked_at is null
		and (p.expires_at is null or p.expires_at > now()) order by p.created_at`, sessionID)
}

// UserShare returns the active share of sessionID with userID, if any.
func (s *Store) UserShare(ctx context.Context, sessionID, userID string) (*Participant, error) {
	return scanParticipant(s.pool.QueryRow(ctx, `select `+partCols+partFrom+` where p.session_id=$1 and p.user_id=$2
		and p.kind='user' and p.revoked_at is null and (p.expires_at is null or p.expires_at > now())
		order by p.mode = 'control' desc, p.created_at desc limit 1`, sessionID, userID))
}

// SharedWithUser lists live sessions with an active user share for userID.
func (s *Store) SharedWithUser(ctx context.Context, userID string) ([]*Session, []*Participant, error) {
	ps, err := s.queryParticipants(ctx, `join sessions s on s.id = p.session_id where p.user_id=$1 and p.kind='user'
		and p.revoked_at is null and (p.expires_at is null or p.expires_at > now()) and s.state <> 'terminated'
		order by p.created_at desc`, userID)
	if err != nil {
		return nil, nil, err
	}
	var ss []*Session
	var out []*Participant
	seen := map[string]bool{}
	for _, p := range ps {
		if seen[p.SessionID] {
			continue
		}
		seen[p.SessionID] = true
		x, err := s.GetSession(ctx, p.SessionID)
		if err != nil {
			continue
		}
		ss = append(ss, x)
		out = append(out, p)
	}
	return ss, out, nil
}

// RevokeParticipant ends a participant's access; it reports whether it was active.
func (s *Store) RevokeParticipant(ctx context.Context, sessionID, id string) (bool, error) {
	ct, err := s.pool.Exec(ctx, `update session_participants set revoked_at=now() where id=$1 and session_id=$2
		and revoked_at is null`, id, sessionID)
	if err != nil {
		return false, mapErr(err)
	}
	return ct.RowsAffected() > 0, nil
}

// ExpireParticipants revokes participants whose expiry passed and returns their session IDs.
func (s *Store) ExpireParticipants(ctx context.Context) ([]*Participant, error) {
	rows, err := s.pool.Query(ctx, `update session_participants set revoked_at=expires_at
		where revoked_at is null and expires_at <= now() returning id, session_id, kind, mode, created_by_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Participant
	for rows.Next() {
		var p Participant
		if err := rows.Scan(&p.ID, &p.SessionID, &p.Kind, &p.Mode, &p.CreatedByName); err != nil {
			return nil, err
		}
		out = append(out, &p)
	}
	return out, rows.Err()
}

// TouchParticipant records a connection.
func (s *Store) TouchParticipant(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `update session_participants set last_used_at=now() where id=$1`, id)
	return err
}

// CountActiveShares counts a session's active shares (not shadows).
func (s *Store) CountActiveShares(ctx context.Context, sessionID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from session_participants where session_id=$1 and kind <> 'shadow'
		and revoked_at is null and (expires_at is null or expires_at > now())`, sessionID).Scan(&n)
	return n, mapErr(err)
}

// ParticipantActive reports whether participant id may still connect (gateway check).
func (s *Store) ParticipantActive(ctx context.Context, id string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `select exists(select 1 from session_participants where id=$1 and revoked_at is null
		and (expires_at is null or expires_at > now()))`, id).Scan(&ok)
	return ok, mapErr(err)
}

// ---- session events ----

// SessionEvent is one entry of a session's timeline.
type SessionEvent struct {
	ID        int64
	SessionID string
	TS        time.Time
	Type      string
	ActorID   *string
	ActorName string
	Data      map[string]any
}

// AddEvent appends to a session's timeline.
func (s *Store) AddEvent(ctx context.Context, e SessionEvent) error {
	var actor any
	if e.ActorID != nil && *e.ActorID != "" {
		actor = *e.ActorID
	}
	_, err := s.pool.Exec(ctx, `insert into session_events (session_id, type, actor_id, actor_name, data) values ($1,$2,$3,$4,$5)`,
		e.SessionID, e.Type, actor, e.ActorName, jsonb(e.Data))
	return err
}

func (s *Store) SessionEvents(ctx context.Context, sessionID string, limit int) ([]*SessionEvent, error) {
	rows, err := s.pool.Query(ctx, `select id, session_id, ts, type, actor_id, actor_name, data from session_events
		where session_id=$1 order by id limit $2`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*SessionEvent{}
	for rows.Next() {
		var e SessionEvent
		var b []byte
		if err := rows.Scan(&e.ID, &e.SessionID, &e.TS, &e.Type, &e.ActorID, &e.ActorName, &b); err != nil {
			return nil, err
		}
		e.Data = map[string]any{}
		if json.Unmarshal(b, &e.Data) != nil || e.Data == nil { // a JSON null decodes to a nil map
			e.Data = map[string]any{}
		}
		out = append(out, &e)
	}
	return out, rows.Err()
}

// ---- history and stats ----

// HistoryFilter selects sessions for the history list.
type HistoryFilter struct {
	UserID, WorkspaceID, Query string
	Limit, Offset              int
}

func (s *Store) SessionHistory(ctx context.Context, f HistoryFilter) ([]*Session, int, error) {
	where := `where ($1 = '' or s.user_id::text = $1) and ($2 = '' or s.workspace_id::text = $2)
		and ($3 = '' or s.id = $3 or u.username ilike '%' || $3 || '%' or s.workspace_name ilike '%' || $3 || '%')`
	var total int
	if err := s.pool.QueryRow(ctx, `select count(*)`+sessFrom+` `+where, f.UserID, f.WorkspaceID, f.Query).Scan(&total); err != nil {
		return nil, 0, err
	}
	ss, err := s.querySessions(ctx, where+` order by s.created_at desc limit $4 offset $5`,
		f.UserID, f.WorkspaceID, f.Query, f.Limit, f.Offset)
	return ss, total, err
}

// DayCount is one day of a histogram.
type DayCount struct {
	Date  string `json:"date"`
	Count int    `json:"launches"`
}

// WorkspaceCount is one row of the top-workspaces table.
type WorkspaceCount struct {
	WorkspaceID   *string `json:"workspace_id"`
	WorkspaceName string  `json:"workspace_name"`
	Launches      int     `json:"launches"`
}

// Stats are the admin dashboard numbers.
type Stats struct {
	SessionsRunning  int              `json:"sessions_running"`
	SessionsPaused   int              `json:"sessions_paused"`
	SessionsStopped  int              `json:"sessions_stopped"`
	UsersTotal       int              `json:"users_total"`
	UsersActiveToday int              `json:"users_active_today"`
	LaunchesPerDay   []DayCount       `json:"launches_per_day"`
	TopWorkspaces    []WorkspaceCount `json:"top_workspaces"`
}

func (s *Store) Stats(ctx context.Context, days int) (*Stats, error) {
	st := &Stats{LaunchesPerDay: []DayCount{}, TopWorkspaces: []WorkspaceCount{}}
	if err := s.pool.QueryRow(ctx, `select
		count(*) filter (where state in ('requested','pulling','creating','starting','ready','stopping')),
		count(*) filter (where state = 'paused'), count(*) filter (where state = 'stopped')
		from sessions where state <> 'terminated'`).Scan(&st.SessionsRunning, &st.SessionsPaused, &st.SessionsStopped); err != nil {
		return nil, err
	}
	if err := s.pool.QueryRow(ctx, `select (select count(*) from users),
		(select count(distinct user_id) from (
			select user_id from sessions where last_activity_at >= date_trunc('day', now()) or created_at >= date_trunc('day', now())
			union select id from users where last_login_at >= date_trunc('day', now())) x)`).Scan(&st.UsersTotal, &st.UsersActiveToday); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `select to_char(d, 'YYYY-MM-DD'),
		(select count(*) from sessions where created_at >= d and created_at < d + interval '1 day')
		from generate_series(date_trunc('day', now()) - make_interval(days => $1 - 1), date_trunc('day', now()), interval '1 day') d
		order by d`, days)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var d DayCount
		if err := rows.Scan(&d.Date, &d.Count); err != nil {
			rows.Close()
			return nil, err
		}
		st.LaunchesPerDay = append(st.LaunchesPerDay, d)
	}
	rows.Close()
	rows, err = s.pool.Query(ctx, `select (array_agg(workspace_id))[1], workspace_name, count(*) from sessions
		where created_at >= now() - make_interval(days => $1) group by workspace_name order by count(*) desc limit 10`, days)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var w WorkspaceCount
		if err := rows.Scan(&w.WorkspaceID, &w.WorkspaceName, &w.Launches); err != nil {
			return nil, err
		}
		st.TopWorkspaces = append(st.TopWorkspaces, w)
	}
	return st, rows.Err()
}
