package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Egress gateway kinds.
const (
	EgressGluetun = "gluetun" // a VPN client container webtopUI runs
	EgressProxy   = "proxy"   // an existing HTTP, HTTPS or SOCKS5 proxy
)

// Egress gateway statuses.
const (
	EgressStatusUnknown   = "unknown"
	EgressStatusStarting  = "starting"
	EgressStatusHealthy   = "healthy"
	EgressStatusUnhealthy = "unhealthy"
	EgressStatusDisabled  = "disabled"
	EgressStatusError     = "error"
)

// EgressGatewayConfig is the non-secret configuration (column config).
type EgressGatewayConfig struct {
	// gluetun
	Image         string            `json:"image,omitempty"` // "" = the configured default image
	Env           map[string]string `json:"env,omitempty"`
	SecretEnvKeys []string          `json:"secret_env_keys,omitempty"` // names of the sealed variables
	// proxy
	URL      string `json:"url,omitempty"` // http://, https:// or socks5://host:port, no credentials
	Username string `json:"username,omitempty"`
}

// EgressGateway is a VPN (gluetun) or upstream proxy that session traffic
// can leave the host through.
type EgressGateway struct {
	ID             string
	Name           string
	Description    string
	Kind           string
	Enabled        bool
	UserSelectable bool
	Config         EgressGatewayConfig
	// SecretEnc is sealed with the gateway id as associated data (see
	// EgressSecretAD): gluetun, a JSON object of secret env; proxy, the
	// password. nil = none.
	SecretEnc []byte
	// GroupIDs may pick the gateway at launch when it is user-selectable.
	GroupIDs []string

	Status        string
	StatusMessage string
	PublicIP      string
	CheckedAt     *time.Time
	// SessionsRunning counts the gateway's sessions that are not terminated.
	SessionsRunning int
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// EgressSecretAD is the associated data secret_enc of gateway id is sealed with.
func EgressSecretAD(id string) []byte { return []byte("egress-gateway:" + id) }

// EgressGatewayHealth is what a health check found.
type EgressGatewayHealth struct {
	Status    string
	Message   string
	PublicIP  string
	CheckedAt time.Time
}

const egressCols = `g.id, g.name, g.description, g.kind, g.enabled, g.user_selectable, g.config, g.secret_enc,
	g.status, g.status_message, g.public_ip, g.checked_at, g.created_at, g.updated_at,
	coalesce((select array_agg(x.group_id::text order by x.group_id) from egress_gateway_groups x where x.gateway_id = g.id), '{}'),
	(select count(*) from sessions s where s.egress_gateway_id = g.id and s.state <> 'terminated')`

func scanEgressGateway(r pgx.Row) (*EgressGateway, error) {
	var g EgressGateway
	var cfg []byte
	if err := r.Scan(&g.ID, &g.Name, &g.Description, &g.Kind, &g.Enabled, &g.UserSelectable, &cfg, &g.SecretEnc,
		&g.Status, &g.StatusMessage, &g.PublicIP, &g.CheckedAt, &g.CreatedAt, &g.UpdatedAt, &g.GroupIDs,
		&g.SessionsRunning); err != nil {
		return nil, mapErr(err)
	}
	_ = json.Unmarshal(cfg, &g.Config)
	if g.Config.Env == nil {
		g.Config.Env = map[string]string{}
	}
	if g.Config.SecretEnvKeys == nil {
		g.Config.SecretEnvKeys = []string{}
	}
	if g.GroupIDs == nil {
		g.GroupIDs = []string{}
	}
	return &g, nil
}

func (s *Store) queryEgressGateways(ctx context.Context, where string, args ...any) ([]*EgressGateway, error) {
	rows, err := s.pool.Query(ctx, `select `+egressCols+` from egress_gateways g `+where+` order by lower(g.name)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*EgressGateway{}
	for rows.Next() {
		g, err := scanEgressGateway(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// ListEgressGateways returns every gateway, by name.
func (s *Store) ListEgressGateways(ctx context.Context) ([]*EgressGateway, error) {
	return s.queryEgressGateways(ctx, "")
}

// GetEgressGateway returns one gateway (ErrNotFound when missing).
func (s *Store) GetEgressGateway(ctx context.Context, id string) (*EgressGateway, error) {
	return scanEgressGateway(s.pool.QueryRow(ctx, `select `+egressCols+` from egress_gateways g where g.id=$1`, id))
}

// EgressGatewayName returns a gateway's name (ErrNotFound when missing).
func (s *Store) EgressGatewayName(ctx context.Context, id string) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `select name from egress_gateways where id=$1`, id).Scan(&name)
	return name, mapErr(err)
}

// EgressGatewayNames maps every gateway id to its name.
func (s *Store) EgressGatewayNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `select id::text, name from egress_gateways`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// SelectableEgressGateways returns the gateways userID may pick at launch:
// enabled, user-selectable and assigned to one of the user's groups.
func (s *Store) SelectableEgressGateways(ctx context.Context, userID string) ([]EgressGateway, error) {
	gs, err := s.queryEgressGateways(ctx, `where g.enabled and g.user_selectable and exists (
		select 1 from egress_gateway_groups x join group_members m on m.group_id = x.group_id
		where x.gateway_id = g.id and m.user_id = $1)`, userID)
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]EgressGateway, 0, len(gs))
	for _, g := range gs {
		out = append(out, *g)
	}
	return out, nil
}

// UnknownEgressGroupIDs returns the ids that are not groups (to validate a
// gateway's group_ids).
func (s *Store) UnknownEgressGroupIDs(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `select x from unnest($1::text[]) x
		where not exists (select 1 from groups g where g.id::text = x)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// CreateEgressGateway stores a new gateway with its groups. g.ID may be set
// in advance (the secret is sealed with the id as associated data); ""
// lets the database choose one.
func (s *Store) CreateEgressGateway(ctx context.Context, g *EgressGateway) (*EgressGateway, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		var given any
		if g.ID != "" {
			given = g.ID
		}
		status := g.Status
		if status == "" {
			status = EgressStatusUnknown
		}
		if err := tx.QueryRow(ctx, `insert into egress_gateways (id, name, description, kind, enabled, user_selectable,
			config, secret_enc, status) values (coalesce($1::uuid, gen_random_uuid()), $2, $3, $4, $5, $6, $7, $8, $9)
			returning id`, given, g.Name, g.Description, g.Kind, g.Enabled, g.UserSelectable, jsonb(g.Config),
			g.SecretEnc, status).Scan(&id); err != nil {
			return err
		}
		return setEgressGatewayGroups(ctx, tx, id, g.GroupIDs)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetEgressGateway(ctx, id)
}

// UpdateEgressGateway stores g (every field but the health columns).
func (s *Store) UpdateEgressGateway(ctx context.Context, g *EgressGateway) (*EgressGateway, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `update egress_gateways set name=$2, description=$3, enabled=$4, user_selectable=$5,
			config=$6, secret_enc=$7, updated_at=now() where id=$1`, g.ID, g.Name, g.Description, g.Enabled,
			g.UserSelectable, jsonb(g.Config), g.SecretEnc)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		return setEgressGatewayGroups(ctx, tx, g.ID, g.GroupIDs)
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetEgressGateway(ctx, g.ID)
}

func setEgressGatewayGroups(ctx context.Context, tx pgx.Tx, id string, groupIDs []string) error {
	if _, err := tx.Exec(ctx, `delete from egress_gateway_groups where gateway_id=$1`, id); err != nil {
		return err
	}
	if len(groupIDs) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `insert into egress_gateway_groups (gateway_id, group_id)
		select $1, x::uuid from unnest($2::text[]) x on conflict do nothing`, id, groupIDs)
	return err
}

// DeleteEgressGateway removes a gateway (callers check EgressGatewayInUse first).
func (s *Store) DeleteEgressGateway(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from egress_gateways where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetEgressGatewayHealth records a health check (updated_at is left alone).
func (s *Store) SetEgressGatewayHealth(ctx context.Context, id string, h EgressGatewayHealth) error {
	var checked any
	if !h.CheckedAt.IsZero() {
		checked = h.CheckedAt
	}
	_, err := s.pool.Exec(ctx, `update egress_gateways set status=$2, status_message=$3, public_ip=$4,
		checked_at=coalesce($5, checked_at) where id=$1`, id, h.Status, egressTruncate(h.Message, 1000), h.PublicIP, checked)
	return mapErr(err)
}

func egressTruncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// EgressGatewayReferences lists what uses gateway id: the system, group and
// workspace egress_gateway settings and sessions that are not terminated.
// Empty means the gateway can be deleted.
func (s *Store) EgressGatewayReferences(ctx context.Context, id string) ([]string, error) {
	var refs []string
	var system bool
	if err := s.pool.QueryRow(ctx, `select exists (select 1 from system_settings
		where key = 'egress_gateway' and value #>> '{}' = $1)`, id).Scan(&system); err != nil {
		return nil, mapErr(err)
	}
	if system {
		refs = append(refs, "the system settings")
	}
	for _, q := range []struct{ what, sql string }{
		{"group", `select name from groups where settings ->> 'egress_gateway' = $1 order by lower(name)`},
		{"workspace", `select name from workspaces where settings ->> 'egress_gateway' = $1 order by lower(name)`},
	} {
		rows, err := s.pool.Query(ctx, q.sql, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return nil, err
			}
			refs = append(refs, fmt.Sprintf("%s %q", q.what, name))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	var n int
	if err := s.pool.QueryRow(ctx, `select count(*) from sessions where egress_gateway_id::text = $1
		and state <> 'terminated'`, id).Scan(&n); err != nil {
		return nil, mapErr(err)
	}
	if n == 1 {
		refs = append(refs, "1 session")
	} else if n > 1 {
		refs = append(refs, fmt.Sprintf("%d sessions", n))
	}
	return refs, nil
}

// EgressGatewayInUse reports whether a setting or a session that is not
// terminated references gateway id.
func (s *Store) EgressGatewayInUse(ctx context.Context, id string) (bool, error) {
	refs, err := s.EgressGatewayReferences(ctx, id)
	return len(refs) > 0, err
}
