// Package store is the PostgreSQL data access layer.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("already exists")
)

type Store struct {
	pool *pgxpool.Pool
}

func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Pool exposes the pool for health checks.
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *Store) tx(ctx context.Context, fn func(q pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, fn)
}

// mapErr turns pgx errors into store errors.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505": // unique_violation
			return ErrConflict
		case "22P02": // invalid_text_representation (e.g. bad uuid)
			return ErrNotFound
		case "23503": // foreign_key_violation
			return ErrNotFound
		}
	}
	return err
}

func jsonb(v any) []byte {
	if v == nil {
		return []byte("{}")
	}
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// AuditEntry is one audit log row.
type AuditEntry struct {
	ActorID   string
	ActorName string
	Action    string
	Target    string
	IP        string
	Data      map[string]any
}

// Audit records an entry; failures are returned but callers usually only log them.
func (s *Store) Audit(ctx context.Context, e AuditEntry) error {
	var actor any
	if e.ActorID != "" {
		actor = e.ActorID
	}
	_, err := s.pool.Exec(ctx,
		`insert into audit_log (actor_id, actor_name, action, target, ip, data) values ($1,$2,$3,$4,$5,$6)`,
		actor, e.ActorName, e.Action, e.Target, e.IP, jsonb(e.Data))
	return err
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return *t
}
