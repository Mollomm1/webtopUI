package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// VolumeMapping mounts a Docker volume or a host directory into sessions.
type VolumeMapping struct {
	SourceType string `json:"source_type"` // volume | bind
	Source     string `json:"source"`
	Target     string `json:"target"`
	ReadOnly   bool   `json:"read_only"`
}

// FileMapping writes a small file into sessions before they start.
type FileMapping struct {
	Target  string `json:"target"`
	Content string `json:"content"`
	Mode    string `json:"mode"`  // octal, e.g. "0644"
	Owner   string `json:"owner"` // root | user
}

// Mapping is a volume or file mapping at system, group, workspace or user scope.
type Mapping struct {
	ID        string         `json:"id"`
	Scope     string         `json:"scope"`
	ScopeID   *string        `json:"scope_id"`
	Kind      string         `json:"kind"`
	Name      string         `json:"name"`
	Enabled   bool           `json:"enabled"`
	Volume    *VolumeMapping `json:"volume"`
	File      *FileMapping   `json:"file"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

const mapCols = `id, scope, scope_id, kind, name, enabled, config, created_at, updated_at`

func scanMapping(r pgx.Row) (*Mapping, error) {
	var m Mapping
	var cfg []byte
	if err := r.Scan(&m.ID, &m.Scope, &m.ScopeID, &m.Kind, &m.Name, &m.Enabled, &cfg, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	switch m.Kind {
	case "volume":
		m.Volume = &VolumeMapping{}
		_ = json.Unmarshal(cfg, m.Volume)
	case "file":
		m.File = &FileMapping{}
		_ = json.Unmarshal(cfg, m.File)
	}
	return &m, nil
}

func (m *Mapping) config() any {
	if m.Kind == "volume" {
		return m.Volume
	}
	return m.File
}

func (s *Store) queryMappings(ctx context.Context, where string, args ...any) ([]*Mapping, error) {
	rows, err := s.pool.Query(ctx, `select `+mapCols+` from mappings `+where, args...)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := []*Mapping{}
	for rows.Next() {
		m, err := scanMapping(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListMappings lists mappings, optionally of one scope and scope id.
func (s *Store) ListMappings(ctx context.Context, scope, scopeID string) ([]*Mapping, error) {
	return s.queryMappings(ctx, `where ($1 = '' or scope = $1) and ($2 = '' or scope_id::text = $2)
		order by scope, name, created_at`, scope, scopeID)
}

// MappingsFor returns the enabled mappings that apply to a launch: system,
// every group of the user, the workspace, and the user (merged, PLAN §6.4).
func (s *Store) MappingsFor(ctx context.Context, userID, workspaceID string) ([]*Mapping, error) {
	return s.queryMappings(ctx, `where enabled and (scope = 'system'
		or (scope = 'group' and scope_id in (select group_id from group_members where user_id = $1))
		or (scope = 'workspace' and scope_id = $2) or (scope = 'user' and scope_id = $1))
		order by case scope when 'system' then 0 when 'group' then 1 when 'workspace' then 2 else 3 end, created_at`,
		userID, workspaceID)
}

func (s *Store) GetMapping(ctx context.Context, id string) (*Mapping, error) {
	return scanMapping(s.pool.QueryRow(ctx, `select `+mapCols+` from mappings where id=$1`, id))
}

func (s *Store) CreateMapping(ctx context.Context, m *Mapping) (*Mapping, error) {
	var id string
	if err := s.pool.QueryRow(ctx, `insert into mappings (scope, scope_id, kind, name, enabled, config)
		values ($1,$2,$3,$4,$5,$6) returning id`, m.Scope, m.ScopeID, m.Kind, m.Name, m.Enabled, jsonb(m.config())).Scan(&id); err != nil {
		return nil, mapErr(err)
	}
	return s.GetMapping(ctx, id)
}

func (s *Store) UpdateMapping(ctx context.Context, m *Mapping) (*Mapping, error) {
	ct, err := s.pool.Exec(ctx, `update mappings set scope=$2, scope_id=$3, kind=$4, name=$5, enabled=$6, config=$7,
		updated_at=now() where id=$1`, m.ID, m.Scope, m.ScopeID, m.Kind, m.Name, m.Enabled, jsonb(m.config()))
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetMapping(ctx, m.ID)
}

func (s *Store) DeleteMapping(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from mappings where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteScopeMappings removes the mappings of a deleted group, workspace or user.
func (s *Store) DeleteScopeMappings(ctx context.Context, scope, scopeID string) error {
	_, err := s.pool.Exec(ctx, `delete from mappings where scope=$1 and scope_id::text=$2`, scope, scopeID)
	return err
}

// ---- server configuration ----

// GetConfig decodes server_config[key] into v; a missing key leaves v alone.
func (s *Store) GetConfig(ctx context.Context, key string, v any) error {
	var b []byte
	err := s.pool.QueryRow(ctx, `select value from server_config where key=$1`, key).Scan(&b)
	if err != nil {
		if mapErr(err) == ErrNotFound {
			return nil
		}
		return err
	}
	return json.Unmarshal(b, v)
}

func (s *Store) PutConfig(ctx context.Context, key string, v any) error {
	_, err := s.pool.Exec(ctx, `insert into server_config (key, value) values ($1,$2)
		on conflict (key) do update set value=excluded.value, updated_at=now()`, key, jsonb(v))
	return err
}

// ---- audit log ----

type AuditRow struct {
	ID        int64          `json:"id"`
	TS        time.Time      `json:"ts"`
	ActorID   *string        `json:"actor_id"`
	ActorName string         `json:"actor_name"`
	Action    string         `json:"action"`
	Target    string         `json:"target"`
	IP        string         `json:"ip"`
	Data      map[string]any `json:"data"`
}

// AuditFilter selects audit rows (newest first, keyset paging by id).
type AuditFilter struct {
	Before                int64
	Limit                 int
	Action, Actor, Target string
}

func (s *Store) ListAudit(ctx context.Context, f AuditFilter) ([]*AuditRow, error) {
	rows, err := s.pool.Query(ctx, `select id, ts, actor_id, actor_name, action, target, ip, data from audit_log
		where ($1 = 0 or id < $1) and ($2 = '' or action like $2 || '%') and ($3 = '' or actor_name ilike '%' || $3 || '%')
		and ($4 = '' or target ilike '%' || $4 || '%') order by id desc limit $5`,
		f.Before, f.Action, f.Actor, f.Target, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AuditRow{}
	for rows.Next() {
		var a AuditRow
		var b []byte
		if err := rows.Scan(&a.ID, &a.TS, &a.ActorID, &a.ActorName, &a.Action, &a.Target, &a.IP, &b); err != nil {
			return nil, err
		}
		a.Data = map[string]any{}
		if json.Unmarshal(b, &a.Data) != nil || a.Data == nil { // a JSON null decodes to a nil map
			a.Data = map[string]any{}
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}
