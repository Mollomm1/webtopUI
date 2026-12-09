package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Recording statuses.
const (
	RecRecording  = "recording"
	RecProcessing = "processing"
	RecAvailable  = "available"
	RecFailed     = "failed"
	RecDeleted    = "deleted"
)

// Recording is one video segment of a session.
type Recording struct {
	ID            string
	SessionID     string
	UserID        *string
	Username      string
	WorkspaceName string
	Seq           int
	Status        string
	Storage       string // local | s3
	ObjectKey     string
	StartedAt     time.Time
	EndedAt       *time.Time
	DurationMS    int64
	Frames        int64
	SizeBytes     int64
	Width         int
	Height        int
	Error         string
	ExpiresAt     *time.Time
	DeletedAt     *time.Time
}

const recCols = `id, session_id, user_id::text, username, workspace_name, seq, status, storage, object_key, started_at,
	ended_at, duration_ms, frames, size_bytes, width, height, error, expires_at, deleted_at`

func scanRecording(r interface{ Scan(...any) error }) (*Recording, error) {
	var x Recording
	err := r.Scan(&x.ID, &x.SessionID, &x.UserID, &x.Username, &x.WorkspaceName, &x.Seq, &x.Status, &x.Storage,
		&x.ObjectKey, &x.StartedAt, &x.EndedAt, &x.DurationMS, &x.Frames, &x.SizeBytes, &x.Width, &x.Height, &x.Error,
		&x.ExpiresAt, &x.DeletedAt)
	if err != nil {
		return nil, mapErr(err)
	}
	return &x, nil
}

// CreateRecording inserts the next segment of a session (Seq is assigned).
func (s *Store) CreateRecording(ctx context.Context, r *Recording) error {
	return mapErr(s.pool.QueryRow(ctx, `insert into session_recordings (session_id, user_id, username, workspace_name,
		seq, status, storage) select $1, $2, $3, $4, coalesce(max(seq), 0) + 1, 'recording', $5
		from session_recordings where session_id=$1
		returning id, seq, started_at`, r.SessionID, r.UserID, r.Username, r.WorkspaceName, r.Storage).
		Scan(&r.ID, &r.Seq, &r.StartedAt))
}

// RecordingStats are the results of a finished segment.
type RecordingStats struct {
	EndedAt    time.Time
	DurationMS int64
	Frames     int64
	SizeBytes  int64
	Width      int
	Height     int
}

// FinishRecording records a segment's stats and moves it to processing (its
// file is being stored).
func (s *Store) FinishRecording(ctx context.Context, id string, st RecordingStats) error {
	_, err := s.pool.Exec(ctx, `update session_recordings set status='processing', ended_at=$2, duration_ms=$3,
		frames=$4, size_bytes=$5, width=$6, height=$7 where id=$1 and status in ('recording', 'processing')`,
		id, st.EndedAt, st.DurationMS, st.Frames, st.SizeBytes, st.Width, st.Height)
	return mapErr(err)
}

// RecordingStored marks a segment available at storage/key.
func (s *Store) RecordingStored(ctx context.Context, id, storage, key string, size int64, expires *time.Time) error {
	_, err := s.pool.Exec(ctx, `update session_recordings set status='available', storage=$2, object_key=$3,
		size_bytes=case when $4 > 0 then $4 else size_bytes end, expires_at=$5, error='' where id=$1`,
		id, storage, key, size, expires)
	return mapErr(err)
}

// RecordingFailed marks a segment failed.
func (s *Store) RecordingFailed(ctx context.Context, id, msg string) error {
	_, err := s.pool.Exec(ctx, `update session_recordings set status='failed', error=$2,
		ended_at=coalesce(ended_at, now()) where id=$1 and status <> 'deleted'`, id, msg)
	return mapErr(err)
}

// MarkRecordingDeleted records that a segment's video was deleted.
func (s *Store) MarkRecordingDeleted(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `update session_recordings set status='deleted', deleted_at=now() where id=$1`, id)
	return mapErr(err)
}

func (s *Store) GetRecording(ctx context.Context, id string) (*Recording, error) {
	return scanRecording(s.pool.QueryRow(ctx, `select `+recCols+` from session_recordings where id=$1`, id))
}

func (s *Store) queryRecordings(ctx context.Context, q string, args ...any) ([]*Recording, error) {
	rows, err := s.pool.Query(ctx, `select `+recCols+` from session_recordings `+q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Recording{}
	for rows.Next() {
		r, err := scanRecording(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SessionRecordings lists a session's segments in order.
func (s *Store) SessionRecordings(ctx context.Context, sessionID string) ([]*Recording, error) {
	return s.queryRecordings(ctx, `where session_id=$1 order by seq`, sessionID)
}

// OpenRecordings lists segments left recording or processing (after a restart).
func (s *Store) OpenRecordings(ctx context.Context) ([]*Recording, error) {
	return s.queryRecordings(ctx, `where status in ('recording', 'processing') order by started_at`)
}

// ExpiredRecordings lists available segments past their expiry.
func (s *Store) ExpiredRecordings(ctx context.Context, now time.Time, limit int) ([]*Recording, error) {
	return s.queryRecordings(ctx, `where status='available' and expires_at is not null and expires_at <= $1
		order by expires_at limit $2`, now, limit)
}

// RecordingFilter selects recordings for the admin list.
type RecordingFilter struct {
	SessionID string
	UserID    string
	Query     string
	Status    string
	From, To  *time.Time
	Limit     int
	Offset    int
}

// ListRecordings returns a page of recordings, newest first, and the total.
func (s *Store) ListRecordings(ctx context.Context, f RecordingFilter) ([]*Recording, int, error) {
	var where []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if f.SessionID != "" {
		add("session_id=$%d", f.SessionID)
	}
	if f.UserID != "" {
		add("user_id::text=$%d", f.UserID)
	}
	if f.Status != "" {
		add("status=$%d", f.Status)
	}
	if f.From != nil {
		add("started_at >= $%d", *f.From)
	}
	if f.To != nil {
		add("started_at < $%d", *f.To)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+strings.ToLower(q)+"%")
		n := len(args)
		where = append(where, fmt.Sprintf("(lower(username) like $%d or lower(workspace_name) like $%d or session_id like $%d)", n, n, n))
	}
	w := ""
	if len(where) > 0 {
		w = "where " + strings.Join(where, " and ")
	}
	var total int
	if err := s.pool.QueryRow(ctx, `select count(*) from session_recordings `+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	args = append(args, limit, max(f.Offset, 0))
	items, err := s.queryRecordings(ctx, w+fmt.Sprintf(` order by started_at desc, seq desc limit $%d offset $%d`,
		len(args)-1, len(args)), args...)
	return items, total, err
}
