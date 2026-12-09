package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"

	"webtopui/internal/policy"
)

type Group struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description"`
	Priority     int           `json:"priority"`
	AutoAddUsers bool          `json:"auto_add_users"`
	IsSystem     bool          `json:"is_system"`
	Settings     policy.Values `json:"settings"`
	MemberIDs    []string      `json:"member_ids"`
	WorkspaceIDs []string      `json:"workspace_ids"`
	RoleIDs      []string      `json:"role_ids"`
	SSOMappings  []GroupMapping
	CreatedAt    time.Time `json:"created_at"`
}

const groupCols = `g.id, g.name, g.description, g.priority, g.auto_add_users, g.is_system, g.settings, g.created_at,
	coalesce((select array_agg(m.user_id::text order by m.user_id) from group_members m where m.group_id = g.id), '{}'),
	coalesce((select array_agg(w.workspace_id::text order by w.workspace_id) from workspace_groups w where w.group_id = g.id), '{}'),
	coalesce((select array_agg(r.role_id::text order by r.role_id) from group_roles r where r.group_id = g.id), '{}'),
	coalesce((select jsonb_agg(jsonb_build_object('provider_id', x.provider_id, 'value', x.value) order by x.provider_id, x.value)
		from group_mappings x where x.group_id = g.id), '[]')`

func scanGroup(r pgx.Row) (*Group, error) {
	var g Group
	var settings, maps []byte
	if err := r.Scan(&g.ID, &g.Name, &g.Description, &g.Priority, &g.AutoAddUsers, &g.IsSystem, &settings,
		&g.CreatedAt, &g.MemberIDs, &g.WorkspaceIDs, &g.RoleIDs, &maps); err != nil {
		return nil, mapErr(err)
	}
	g.Settings = decodeValues(policy.ScopeGroup, settings)
	g.SSOMappings = []GroupMapping{}
	_ = json.Unmarshal(maps, &g.SSOMappings)
	return &g, nil
}

func decodeValues(scope policy.Scope, b []byte) policy.Values {
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return policy.Sanitize(scope, m)
}

func (s *Store) ListGroups(ctx context.Context) ([]*Group, error) {
	rows, err := s.pool.Query(ctx, `select `+groupCols+` from groups g order by g.priority, lower(g.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Group
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GetGroup(ctx context.Context, id string) (*Group, error) {
	return scanGroup(s.pool.QueryRow(ctx, `select `+groupCols+` from groups g where g.id=$1`, id))
}

// SystemGroupID returns the id of the built-in "All Users" group.
func (s *Store) SystemGroupID(ctx context.Context) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `select id from groups where is_system order by created_at limit 1`).Scan(&id)
	return id, mapErr(err)
}

// GroupPatch holds optional changes; nil fields are left alone.
type GroupPatch struct {
	Name         *string
	Description  *string
	Priority     *int
	AutoAddUsers *bool
	Settings     *policy.Values
	MemberIDs    *[]string
	WorkspaceIDs *[]string
	SSOMappings  *[]GroupMapping
}

func (s *Store) CreateGroup(ctx context.Context, p GroupPatch) (*Group, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		name, desc, prio, auto := "", "", 100, false
		if p.Name != nil {
			name = *p.Name
		}
		if p.Description != nil {
			desc = *p.Description
		}
		if p.Priority != nil {
			prio = *p.Priority
		}
		if p.AutoAddUsers != nil {
			auto = *p.AutoAddUsers
		}
		var settings policy.Values
		if p.Settings != nil {
			settings = *p.Settings
		}
		if err := tx.QueryRow(ctx, `insert into groups (name, description, priority, auto_add_users, settings)
			values ($1,$2,$3,$4,$5) returning id`, name, desc, prio, auto, jsonb(settings)).Scan(&id); err != nil {
			return err
		}
		return applyGroupLinks(ctx, tx, id, p)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetGroup(ctx, id)
}

func (s *Store) UpdateGroup(ctx context.Context, id string, p GroupPatch) (*Group, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		g, err := scanGroup(tx.QueryRow(ctx, `select `+groupCols+` from groups g where g.id=$1 for update`, id))
		if err != nil {
			return err
		}
		if p.Name != nil {
			g.Name = *p.Name
		}
		if p.Description != nil {
			g.Description = *p.Description
		}
		if p.Priority != nil {
			g.Priority = *p.Priority
		}
		if p.AutoAddUsers != nil {
			g.AutoAddUsers = *p.AutoAddUsers
		}
		if p.Settings != nil {
			g.Settings = *p.Settings
		}
		if _, err := tx.Exec(ctx, `update groups set name=$2, description=$3, priority=$4, auto_add_users=$5,
			settings=$6, updated_at=now() where id=$1`, id, g.Name, g.Description, g.Priority, g.AutoAddUsers, jsonb(g.Settings)); err != nil {
			return err
		}
		return applyGroupLinks(ctx, tx, id, p)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetGroup(ctx, id)
}

func applyGroupLinks(ctx context.Context, tx pgx.Tx, id string, p GroupPatch) error {
	if p.MemberIDs != nil {
		// Members added by an identity provider stay; they follow the IdP.
		if _, err := tx.Exec(ctx, `delete from group_members where group_id=$1 and source='manual'
			and not (user_id::text = any($2))`, id, *p.MemberIDs); err != nil {
			return err
		}
		for _, u := range *p.MemberIDs {
			if _, err := tx.Exec(ctx, `insert into group_members (group_id, user_id) values ($1,$2) on conflict do nothing`, id, u); err != nil {
				return err
			}
		}
	}
	if p.SSOMappings != nil {
		if err := setGroupMappings(ctx, tx, id, *p.SSOMappings); err != nil {
			return err
		}
	}
	if p.WorkspaceIDs != nil {
		if _, err := tx.Exec(ctx, `delete from workspace_groups where group_id=$1`, id); err != nil {
			return err
		}
		for _, w := range *p.WorkspaceIDs {
			if _, err := tx.Exec(ctx, `insert into workspace_groups (workspace_id, group_id) values ($1,$2) on conflict do nothing`, w, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) DeleteGroup(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from groups where id=$1 and not is_system`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UserGroupValues returns the policy settings of every group userID belongs to.
func (s *Store) UserGroupValues(ctx context.Context, userID string) ([]policy.GroupValues, error) {
	rows, err := s.pool.Query(ctx, `select g.id::text, g.name, g.priority, g.settings from groups g
		join group_members m on m.group_id = g.id where m.user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []policy.GroupValues
	for rows.Next() {
		var gv policy.GroupValues
		var b []byte
		if err := rows.Scan(&gv.ID, &gv.Name, &gv.Priority, &b); err != nil {
			return nil, err
		}
		gv.Values = decodeValues(policy.ScopeGroup, b)
		out = append(out, gv)
	}
	return out, rows.Err()
}

// WorkspaceGroupValues returns the settings of every group assigned to a workspace.
func (s *Store) WorkspaceGroupValues(ctx context.Context, workspaceID string) ([]policy.Values, error) {
	rows, err := s.pool.Query(ctx, `select g.settings from groups g
		join workspace_groups w on w.group_id = g.id where w.workspace_id = $1`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []policy.Values
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(out, decodeValues(policy.ScopeGroup, b))
	}
	return out, rows.Err()
}

// ---- system settings ----

func (s *Store) GetSystemSettings(ctx context.Context) (policy.Values, error) {
	rows, err := s.pool.Query(ctx, `select key, value from system_settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	raw := map[string]any{}
	for rows.Next() {
		var k string
		var b []byte
		if err := rows.Scan(&k, &b); err != nil {
			return nil, err
		}
		var v any
		if json.Unmarshal(b, &v) == nil {
			raw[k] = v
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return policy.Sanitize(policy.ScopeSystem, raw), nil
}

// PutSystemSettings replaces all system values.
func (s *Store) PutSystemSettings(ctx context.Context, v policy.Values) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from system_settings`); err != nil {
			return err
		}
		for k, val := range v {
			b, _ := json.Marshal(val)
			if _, err := tx.Exec(ctx, `insert into system_settings (key, value) values ($1, $2)`, k, b); err != nil {
				return err
			}
		}
		return nil
	})
}
