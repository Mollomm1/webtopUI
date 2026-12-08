package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// AuthProvider is an OIDC, SAML or LDAP identity provider.
type AuthProvider struct {
	ID              string
	Kind            string
	Name            string
	Slug            string
	Enabled         bool
	AutoCreateUsers bool
	Config          map[string]any
	SecretEnc       []byte
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

const provCols = `id, kind, name, slug, enabled, auto_create_users, config, secret_enc, created_at, updated_at`

func scanProvider(r pgx.Row) (*AuthProvider, error) {
	var p AuthProvider
	var cfg []byte
	if err := r.Scan(&p.ID, &p.Kind, &p.Name, &p.Slug, &p.Enabled, &p.AutoCreateUsers, &cfg, &p.SecretEnc,
		&p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	p.Config = map[string]any{}
	_ = json.Unmarshal(cfg, &p.Config)
	return &p, nil
}

func (s *Store) ListProviders(ctx context.Context) ([]*AuthProvider, error) {
	rows, err := s.pool.Query(ctx, `select `+provCols+` from auth_providers order by lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AuthProvider{}
	for rows.Next() {
		p, err := scanProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetProvider(ctx context.Context, id string) (*AuthProvider, error) {
	return scanProvider(s.pool.QueryRow(ctx, `select `+provCols+` from auth_providers where id=$1`, id))
}

func (s *Store) GetProviderBySlug(ctx context.Context, slug string) (*AuthProvider, error) {
	return scanProvider(s.pool.QueryRow(ctx, `select `+provCols+` from auth_providers where lower(slug)=lower($1)`, slug))
}

func (s *Store) CreateProvider(ctx context.Context, p *AuthProvider) (*AuthProvider, error) {
	var id string
	if err := s.pool.QueryRow(ctx, `insert into auth_providers (kind, name, slug, enabled, auto_create_users, config, secret_enc)
		values ($1,$2,$3,$4,$5,$6,$7) returning id`, p.Kind, p.Name, p.Slug, p.Enabled, p.AutoCreateUsers, jsonb(p.Config),
		p.SecretEnc).Scan(&id); err != nil {
		return nil, mapErr(err)
	}
	return s.GetProvider(ctx, id)
}

// UpdateProvider stores p (all fields).
func (s *Store) UpdateProvider(ctx context.Context, p *AuthProvider) (*AuthProvider, error) {
	ct, err := s.pool.Exec(ctx, `update auth_providers set name=$2, slug=$3, enabled=$4, auto_create_users=$5, config=$6,
		secret_enc=$7, updated_at=now() where id=$1`, p.ID, p.Name, p.Slug, p.Enabled, p.AutoCreateUsers, jsonb(p.Config), p.SecretEnc)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetProvider(ctx, p.ID)
}

func (s *Store) DeleteProvider(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from auth_providers where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- SSO login flows ----

// CreateFlow stores an in-flight SSO login, or with providerID "" a login
// waiting for its second factor.
func (s *Store) CreateFlow(ctx context.Context, id, providerID string, data map[string]string, ttl time.Duration) error {
	var prov any
	if providerID != "" {
		prov = providerID
	}
	_, err := s.pool.Exec(ctx, `insert into auth_flows (id, provider_id, data, expires_at) values ($1,$2,$3,$4)`,
		id, prov, jsonb(data), time.Now().Add(ttl))
	return mapErr(err)
}

// GetFlow returns an unexpired flow of providerID ("" = a second-factor login).
func (s *Store) GetFlow(ctx context.Context, id, providerID string) (map[string]string, error) {
	var b []byte
	if err := s.pool.QueryRow(ctx, `select data from auth_flows where id=$1 and coalesce(provider_id::text, '')=$2
		and expires_at > now()`, id, providerID).Scan(&b); err != nil {
		return nil, mapErr(err)
	}
	m := map[string]string{}
	_ = json.Unmarshal(b, &m)
	return m, nil
}

// UpdateFlow replaces a flow's data.
func (s *Store) UpdateFlow(ctx context.Context, id string, data map[string]string) error {
	_, err := s.pool.Exec(ctx, `update auth_flows set data=$2 where id=$1`, id, jsonb(data))
	return err
}

// FlowByRequestID finds the pending SAML flow that issued requestID.
func (s *Store) FlowByRequestID(ctx context.Context, providerID, requestID string) (string, map[string]string, error) {
	var id string
	var b []byte
	if err := s.pool.QueryRow(ctx, `select id, data from auth_flows where provider_id=$1 and data->>'request_id' = $2
		and expires_at > now()`, providerID, requestID).Scan(&id, &b); err != nil {
		return "", nil, mapErr(err)
	}
	m := map[string]string{}
	_ = json.Unmarshal(b, &m)
	return id, m, nil
}

// PendingRequestIDs lists the SAML request IDs of a provider's unexpired flows.
func (s *Store) PendingRequestIDs(ctx context.Context, providerID string) ([]string, error) {
	rows, err := s.pool.Query(ctx, `select data->>'request_id' from auth_flows where provider_id=$1 and expires_at > now()
		and data ? 'request_id' and not data ? 'subject'`, providerID)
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

func (s *Store) DeleteFlow(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `delete from auth_flows where id=$1`, id)
	return err
}

func (s *Store) DeleteExpiredFlows(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `delete from auth_flows where expires_at <= now()`)
	return err
}

// ---- group mappings ----

type GroupMapping struct {
	ProviderID string `json:"provider_id"`
	Value      string `json:"value"`
}

func (s *Store) GroupMappings(ctx context.Context, groupID string) ([]GroupMapping, error) {
	rows, err := s.pool.Query(ctx, `select provider_id, value from group_mappings where group_id=$1 order by provider_id, value`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GroupMapping{}
	for rows.Next() {
		var m GroupMapping
		if err := rows.Scan(&m.ProviderID, &m.Value); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func setGroupMappings(ctx context.Context, tx pgx.Tx, groupID string, ms []GroupMapping) error {
	if _, err := tx.Exec(ctx, `delete from group_mappings where group_id=$1`, groupID); err != nil {
		return err
	}
	for _, m := range ms {
		if _, err := tx.Exec(ctx, `insert into group_mappings (group_id, provider_id, value) values ($1,$2,$3)
			on conflict do nothing`, groupID, m.ProviderID, m.Value); err != nil {
			return err
		}
	}
	return nil
}

// ---- SSO users ----

// SSOProfile is what a provider asserted about a user.
type SSOProfile struct {
	Subject, Username, Email, DisplayName string
	Groups                                []string
	Attributes                            map[string]string
}

// ErrUsernameTaken means an SSO login would create a user whose name belongs
// to another account; accounts are never linked by name.
var ErrUsernameTaken = errors.New("username already belongs to another account")

// ErrNoAccount means the provider does not create users and none exists.
var ErrNoAccount = errors.New("no account for this identity")

// UpsertSSOUser finds or creates the user of a provider identity, refreshes
// their profile, and re-evaluates IdP group mappings (memberships added by
// the IdP are removed when the IdP stops asserting them; manual memberships
// are never touched).
func (s *Store) UpsertSSOUser(ctx context.Context, p *AuthProvider, prof SSOProfile) (*User, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `select id from users where provider_id=$1 and external_id=$2 for update`, p.ID, prof.Subject).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			if !p.AutoCreateUsers {
				return ErrNoAccount
			}
			var taken bool
			if err := tx.QueryRow(ctx, `select exists(select 1 from users where lower(username)=lower($1))`, prof.Username).Scan(&taken); err != nil {
				return err
			}
			if taken {
				return ErrUsernameTaken
			}
			attrs := prof.Attributes
			if attrs == nil {
				attrs = map[string]string{}
			}
			if err := tx.QueryRow(ctx, `insert into users (username, display_name, email, role, password_hash, realm, provider_id,
				external_id, attributes) values ($1,$2,$3,'user','',$4,$5,$6,$7) returning id`,
				prof.Username, prof.DisplayName, prof.Email, p.Kind, p.ID, prof.Subject, jsonb(attrs)).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `insert into group_members (group_id, user_id)
				select id, $1 from groups where auto_add_users on conflict do nothing`, id); err != nil {
				return err
			}
		} else if err != nil {
			return err
		} else {
			// Attributes from the IdP win; keys the IdP does not send are kept (admin-set).
			if _, err := tx.Exec(ctx, `update users set display_name=coalesce(nullif($2,''), display_name),
				email=coalesce(nullif($3,''), email), attributes = attributes || $4::jsonb, updated_at=now() where id=$1`,
				id, prof.DisplayName, prof.Email, jsonb(prof.Attributes)); err != nil {
				return err
			}
		}
		groups := prof.Groups
		if groups == nil {
			groups = []string{}
		}
		if _, err := tx.Exec(ctx, `delete from group_members gm where gm.user_id=$1 and gm.source='idp'
			and gm.group_id not in (select group_id from group_mappings where provider_id=$2 and value = any($3))`,
			id, p.ID, groups); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `insert into group_members (group_id, user_id, source)
			select distinct group_id, $1::uuid, 'idp' from group_mappings where provider_id=$2 and value = any($3)
			on conflict do nothing`, id, p.ID, groups)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetUser(ctx, id)
}
