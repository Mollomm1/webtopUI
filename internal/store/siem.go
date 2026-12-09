package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// SIEMSink is a log forwarding destination (syslog, Splunk HEC or HTTP).
type SIEMSink struct {
	ID                   string
	Name                 string
	Kind                 string
	Enabled              bool
	Config               map[string]any
	SecretEnc            []byte
	IncludeSessionEvents bool
	// Forwarding position: the last audit_log.id and session_events.id sent.
	AuditCursor   int64
	EventCursor   int64
	SentTotal     int64
	LastSuccessAt *time.Time
	LastError     string
	LastErrorAt   *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
	// Pending estimates the events not delivered yet: the newest ids minus the
	// cursors (ids have gaps, so it can overcount a little).
	Pending int64
}

// The pending estimate reads max(id) of both logs, which their primary keys
// answer from the index.
const siemCols = `id, name, kind, enabled, config, secret_enc, include_session_events, audit_cursor, event_cursor,
	sent_total, last_success_at, last_error, last_error_at, created_at, updated_at,
	greatest(0, (select coalesce(max(id), 0) from audit_log) - audit_cursor)
	+ case when include_session_events then greatest(0, (select coalesce(max(id), 0) from session_events) - event_cursor)
	  else 0 end`

func scanSIEMSink(r pgx.Row) (*SIEMSink, error) {
	var s SIEMSink
	var cfg []byte
	if err := r.Scan(&s.ID, &s.Name, &s.Kind, &s.Enabled, &cfg, &s.SecretEnc, &s.IncludeSessionEvents, &s.AuditCursor,
		&s.EventCursor, &s.SentTotal, &s.LastSuccessAt, &s.LastError, &s.LastErrorAt, &s.CreatedAt, &s.UpdatedAt,
		&s.Pending); err != nil {
		return nil, mapErr(err)
	}
	s.Config = map[string]any{}
	if json.Unmarshal(cfg, &s.Config) != nil || s.Config == nil {
		s.Config = map[string]any{}
	}
	return &s, nil
}

func (s *Store) ListSIEMSinks(ctx context.Context) ([]*SIEMSink, error) {
	rows, err := s.pool.Query(ctx, `select `+siemCols+` from siem_sinks order by lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*SIEMSink{}
	for rows.Next() {
		x, err := scanSIEMSink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Store) GetSIEMSink(ctx context.Context, id string) (*SIEMSink, error) {
	return scanSIEMSink(s.pool.QueryRow(ctx, `select `+siemCols+` from siem_sinks where id=$1`, id))
}

// The newest ids handed out by the log tables' sequences. Cursors start
// there rather than at max(id): when the newest rows were deleted (session
// events go with their session), max(id) lags the sequence and the next
// row would look like it follows a gap still being filled.
const (
	auditHead  = `coalesce(pg_sequence_last_value(pg_get_serial_sequence('audit_log', 'id')::regclass), 0)`
	eventsHead = `coalesce(pg_sequence_last_value(pg_get_serial_sequence('session_events', 'id')::regclass), 0)`
)

// CreateSIEMSink stores a new sink. Its cursors start at the newest audit
// entry and session event, so it receives only what happens from now on.
func (s *Store) CreateSIEMSink(ctx context.Context, x *SIEMSink) (*SIEMSink, error) {
	var id string
	if err := s.pool.QueryRow(ctx, `insert into siem_sinks (name, kind, enabled, config, secret_enc, include_session_events,
		audit_cursor, event_cursor) values ($1,$2,$3,$4,$5,$6, `+auditHead+`, `+eventsHead+`) returning id`,
		x.Name, x.Kind, x.Enabled, jsonb(x.Config), x.SecretEnc, x.IncludeSessionEvents).Scan(&id); err != nil {
		return nil, mapErr(err)
	}
	return s.GetSIEMSink(ctx, id)
}

// UpdateSIEMSink stores a sink's settings (not its delivery state). A sink
// that starts including session events gets them from now on, not the
// backlog of when it did not; a disabled sink keeps its position and catches
// up when it is enabled again.
func (s *Store) UpdateSIEMSink(ctx context.Context, x *SIEMSink) (*SIEMSink, error) {
	ct, err := s.pool.Exec(ctx, `update siem_sinks set name=$2, enabled=$3, config=$4, secret_enc=$5,
		event_cursor = case when $6 and not include_session_events
			then greatest(event_cursor, `+eventsHead+`) else event_cursor end,
		include_session_events=$6, updated_at=now() where id=$1`,
		x.ID, x.Name, x.Enabled, jsonb(x.Config), x.SecretEnc, x.IncludeSessionEvents)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetSIEMSink(ctx, x.ID)
}

func (s *Store) DeleteSIEMSink(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from siem_sinks where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SIEMSinkDelivered records a successful delivery: the cursors move forward
// (never back) and sent_total grows by n.
func (s *Store) SIEMSinkDelivered(ctx context.Context, id string, auditCursor, eventCursor, n int64) error {
	_, err := s.pool.Exec(ctx, `update siem_sinks set audit_cursor=greatest(audit_cursor, $2),
		event_cursor=greatest(event_cursor, $3), sent_total=sent_total+$4, last_success_at=now() where id=$1`,
		id, auditCursor, eventCursor, n)
	return mapErr(err)
}

// SIEMSinkFailed records a failed delivery; the cursors stay.
func (s *Store) SIEMSinkFailed(ctx context.Context, id, msg string) error {
	if len(msg) > 1000 {
		msg = msg[:1000]
	}
	_, err := s.pool.Exec(ctx, `update siem_sinks set last_error=$2, last_error_at=now() where id=$1`, id, msg)
	return mapErr(err)
}

// ---- reading the logs by cursor ----

// LogRecord is an audit entry or a session event, as forwarded to a SIEM.
type LogRecord struct {
	Stream    string // "audit" or "session_event"
	ID        int64
	TS        time.Time
	Age       time.Duration // how long ago the row was written (database clock)
	ActorID   *string
	ActorName string
	Action    string // audit action or session event type
	Target    string
	IP        string
	SessionID string
	Data      map[string]any
}

// AuditAfter returns up to limit audit entries with id > after, oldest first.
func (s *Store) AuditAfter(ctx context.Context, after int64, limit int) ([]*LogRecord, error) {
	return s.logRecords(ctx, "audit", `select id, ts, extract(epoch from clock_timestamp() - ts)::float8, actor_id::text,
		actor_name, action, target, ip, '', data from audit_log where id > $1 order by id limit $2`, after, limit)
}

// SessionEventsAfter returns up to limit session events with id > after,
// oldest first.
func (s *Store) SessionEventsAfter(ctx context.Context, after int64, limit int) ([]*LogRecord, error) {
	return s.logRecords(ctx, "session_event", `select id, ts, extract(epoch from clock_timestamp() - ts)::float8,
		actor_id::text, actor_name, type, session_id, '', session_id, data from session_events where id > $1
		order by id limit $2`, after, limit)
}

// LogHeads returns the newest audit_log and session_events ids.
func (s *Store) LogHeads(ctx context.Context) (audit, events int64, err error) {
	err = s.pool.QueryRow(ctx, `select (select coalesce(max(id), 0) from audit_log),
		(select coalesce(max(id), 0) from session_events)`).Scan(&audit, &events)
	return audit, events, err
}

func (s *Store) logRecords(ctx context.Context, stream, q string, after int64, limit int) ([]*LogRecord, error) {
	rows, err := s.pool.Query(ctx, q, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*LogRecord{}
	for rows.Next() {
		r := LogRecord{Stream: stream}
		var age float64
		var b []byte
		if err := rows.Scan(&r.ID, &r.TS, &age, &r.ActorID, &r.ActorName, &r.Action, &r.Target, &r.IP, &r.SessionID,
			&b); err != nil {
			return nil, err
		}
		r.Age = time.Duration(age * float64(time.Second))
		r.Data = map[string]any{}
		if json.Unmarshal(b, &r.Data) != nil || r.Data == nil {
			r.Data = map[string]any{}
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}
