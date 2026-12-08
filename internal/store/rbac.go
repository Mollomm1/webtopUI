package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"webtopui/internal/rbac"
)

// ErrInUse means a row cannot be deleted because others reference it.
var ErrInUse = errors.New("in use")

type Role struct {
	ID          string
	Name        string
	Description string
	Permissions []string
	IsSystem    bool
	GroupIDs    []string
	CreatedAt   time.Time
}

const roleCols = `r.id, r.name, r.description, r.permissions, r.is_system, r.created_at,
	coalesce((select array_agg(gr.group_id::text order by gr.group_id) from group_roles gr where gr.role_id = r.id), '{}')`

func scanRole(r pgx.Row) (*Role, error) {
	var x Role
	if err := r.Scan(&x.ID, &x.Name, &x.Description, &x.Permissions, &x.IsSystem, &x.CreatedAt, &x.GroupIDs); err != nil {
		return nil, mapErr(err)
	}
	if x.Permissions == nil {
		x.Permissions = []string{}
	}
	return &x, nil
}

func (s *Store) ListRoles(ctx context.Context) ([]*Role, error) {
	rows, err := s.pool.Query(ctx, `select `+roleCols+` from roles r order by r.is_system desc, lower(r.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Role{}
	for rows.Next() {
		r, err := scanRole(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRole(ctx context.Context, id string) (*Role, error) {
	return scanRole(s.pool.QueryRow(ctx, `select `+roleCols+` from roles r where r.id=$1`, id))
}

type RolePatch struct {
	Name        *string
	Description *string
	Permissions *[]string
	GroupIDs    *[]string
}

func (s *Store) CreateRole(ctx context.Context, p RolePatch) (*Role, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		name, desc, perms := deref(p.Name), deref(p.Description), []string{}
		if p.Permissions != nil {
			perms = *p.Permissions
		}
		if err := tx.QueryRow(ctx, `insert into roles (name, description, permissions) values ($1,$2,$3) returning id`,
			name, desc, perms).Scan(&id); err != nil {
			return err
		}
		return setRoleGroups(ctx, tx, id, p.GroupIDs)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetRole(ctx, id)
}

func (s *Store) UpdateRole(ctx context.Context, id string, p RolePatch) (*Role, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		r, err := scanRole(tx.QueryRow(ctx, `select `+roleCols+` from roles r where r.id=$1 for update`, id))
		if err != nil {
			return err
		}
		if p.Name != nil {
			r.Name = *p.Name
		}
		if p.Description != nil {
			r.Description = *p.Description
		}
		if p.Permissions != nil {
			r.Permissions = *p.Permissions
		}
		if _, err := tx.Exec(ctx, `update roles set name=$2, description=$3, permissions=$4, updated_at=now() where id=$1`,
			id, r.Name, r.Description, r.Permissions); err != nil {
			return err
		}
		return setRoleGroups(ctx, tx, id, p.GroupIDs)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetRole(ctx, id)
}

func setRoleGroups(ctx context.Context, tx pgx.Tx, roleID string, groupIDs *[]string) error {
	if groupIDs == nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `delete from group_roles where role_id=$1`, roleID); err != nil {
		return err
	}
	for _, g := range *groupIDs {
		if _, err := tx.Exec(ctx, `insert into group_roles (group_id, role_id) values ($1,$2) on conflict do nothing`, g, roleID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) DeleteRole(ctx context.Context, id string) error {
	var keys int
	if err := s.pool.QueryRow(ctx, `select count(*) from api_keys where role_id=$1 and revoked_at is null`, id).Scan(&keys); err != nil {
		return mapErr(err)
	}
	if keys > 0 {
		return ErrInUse
	}
	return mapErr(s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from api_keys where role_id=$1`, id); err != nil {
			return err
		}
		ct, err := tx.Exec(ctx, `delete from roles where id=$1 and not is_system`, id)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	}))
}

// UserPermissions is the union of the permissions of the roles bound to the
// user's groups, plus everything for users with the admin role.
func (s *Store) UserPermissions(ctx context.Context, u *User) (rbac.Set, error) {
	set := rbac.Set{}
	if u.Role == "admin" {
		set.Add(rbac.All)
		return set, nil
	}
	rows, err := s.pool.Query(ctx, `select distinct unnest(r.permissions) from roles r
		join group_roles gr on gr.role_id = r.id join group_members gm on gm.group_id = gr.group_id
		where gm.user_id = $1`, u.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		set.Add(p)
	}
	return set, rows.Err()
}

// GroupPermissions is the union of the permissions of the roles bound to groupIDs.
func (s *Store) GroupPermissions(ctx context.Context, groupIDs []string) (rbac.Set, error) {
	set := rbac.Set{}
	rows, err := s.pool.Query(ctx, `select distinct unnest(r.permissions) from roles r
		join group_roles gr on gr.role_id = r.id where gr.group_id::text = any($1)`, groupIDs)
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		set.Add(p)
	}
	return set, rows.Err()
}

// ---- API keys ----

type APIKey struct {
	ID            string
	Name          string
	Prefix        string
	RoleID        string
	RoleName      string
	Permissions   []string
	CreatedByID   *string
	CreatedByName string
	CreatedAt     time.Time
	ExpiresAt     *time.Time
	LastUsedAt    *time.Time
	LastUsedIP    string
	RevokedAt     *time.Time
}

const keyCols = `k.id, k.name, k.key_prefix, k.role_id, r.name, r.permissions, k.created_by, k.created_by_name, k.created_at,
	k.expires_at, k.last_used_at, k.last_used_ip, k.revoked_at`

func scanKey(r pgx.Row) (*APIKey, error) {
	var k APIKey
	if err := r.Scan(&k.ID, &k.Name, &k.Prefix, &k.RoleID, &k.RoleName, &k.Permissions, &k.CreatedByID, &k.CreatedByName,
		&k.CreatedAt, &k.ExpiresAt, &k.LastUsedAt, &k.LastUsedIP, &k.RevokedAt); err != nil {
		return nil, mapErr(err)
	}
	return &k, nil
}

func (s *Store) ListAPIKeys(ctx context.Context) ([]*APIKey, error) {
	rows, err := s.pool.Query(ctx, `select `+keyCols+` from api_keys k join roles r on r.id = k.role_id order by k.created_at desc`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*APIKey{}
	for rows.Next() {
		k, err := scanKey(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *Store) CreateAPIKey(ctx context.Context, k *APIKey, hash []byte) (*APIKey, error) {
	var id string
	if err := s.pool.QueryRow(ctx, `insert into api_keys (name, key_prefix, key_hash, role_id, created_by, created_by_name, expires_at)
		values ($1,$2,$3,$4,$5,$6,$7) returning id`, k.Name, k.Prefix, hash, k.RoleID, k.CreatedByID, k.CreatedByName,
		k.ExpiresAt).Scan(&id); err != nil {
		return nil, mapErr(err)
	}
	return scanKey(s.pool.QueryRow(ctx, `select `+keyCols+` from api_keys k join roles r on r.id = k.role_id where k.id=$1`, id))
}

// APIKeyByHash returns a usable (unrevoked, unexpired) key.
func (s *Store) APIKeyByHash(ctx context.Context, hash []byte) (*APIKey, error) {
	return scanKey(s.pool.QueryRow(ctx, `select `+keyCols+` from api_keys k join roles r on r.id = k.role_id
		where k.key_hash=$1 and k.revoked_at is null and (k.expires_at is null or k.expires_at > now())`, hash))
}

// TouchAPIKey records a use (at most once a minute per key).
func (s *Store) TouchAPIKey(ctx context.Context, id, ip string) error {
	_, err := s.pool.Exec(ctx, `update api_keys set last_used_at=now(), last_used_ip=$2 where id=$1
		and (last_used_at is null or last_used_at < now() - interval '1 minute' or last_used_ip <> $2)`, id, ip)
	return err
}

func (s *Store) RevokeAPIKey(ctx context.Context, id string) (*APIKey, error) {
	ct, err := s.pool.Exec(ctx, `update api_keys set revoked_at=coalesce(revoked_at, now()) where id=$1`, id)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return scanKey(s.pool.QueryRow(ctx, `select `+keyCols+` from api_keys k join roles r on r.id = k.role_id where k.id=$1`, id))
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
