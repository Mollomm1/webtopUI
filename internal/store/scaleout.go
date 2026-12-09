package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- staging ----

type StagingConfig struct {
	ID            string     `json:"id"`
	WorkspaceID   string     `json:"workspace_id"`
	WorkspaceName string     `json:"workspace_name"`
	ZoneID        *string    `json:"zone_id"`
	Sessions      int        `json:"sessions"`
	MaxAgeSeconds int        `json:"max_age_seconds"`
	Language      string     `json:"language"`
	Timezone      string     `json:"timezone"`
	Enabled       bool       `json:"enabled"`
	LastError     string     `json:"last_error"`
	LastErrorAt   *time.Time `json:"last_error_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const stagingCols = `c.id, c.workspace_id::text, w.name, c.zone_id::text, c.sessions, c.max_age_seconds, c.language,
	c.timezone, c.enabled, c.last_error, c.last_error_at, c.created_at, c.updated_at`

func scanStaging(r pgx.Row) (*StagingConfig, error) {
	var c StagingConfig
	if err := r.Scan(&c.ID, &c.WorkspaceID, &c.WorkspaceName, &c.ZoneID, &c.Sessions, &c.MaxAgeSeconds, &c.Language,
		&c.Timezone, &c.Enabled, &c.LastError, &c.LastErrorAt, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &c, nil
}

func (s *Store) ListStagingConfigs(ctx context.Context) ([]*StagingConfig, error) {
	rows, err := s.pool.Query(ctx, `select `+stagingCols+` from staging_configs c join workspaces w on w.id = c.workspace_id
		order by lower(w.name), c.zone_id nulls first`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*StagingConfig{}
	for rows.Next() {
		c, err := scanStaging(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetStagingConfig(ctx context.Context, id string) (*StagingConfig, error) {
	return scanStaging(s.pool.QueryRow(ctx, `select `+stagingCols+` from staging_configs c
		join workspaces w on w.id = c.workspace_id where c.id=$1`, id))
}

// SaveStagingConfig creates (c.ID == "") or updates a staging config.
func (s *Store) SaveStagingConfig(ctx context.Context, c *StagingConfig) (*StagingConfig, error) {
	var err error
	if c.ID == "" {
		err = s.pool.QueryRow(ctx, `insert into staging_configs (workspace_id, zone_id, sessions, max_age_seconds, language,
			timezone, enabled) values ($1,$2,$3,$4,$5,$6,$7) returning id`, c.WorkspaceID, c.ZoneID, c.Sessions,
			c.MaxAgeSeconds, c.Language, c.Timezone, c.Enabled).Scan(&c.ID)
	} else {
		var ct interface{ RowsAffected() int64 }
		ct, err = s.pool.Exec(ctx, `update staging_configs set workspace_id=$2, zone_id=$3, sessions=$4, max_age_seconds=$5,
			language=$6, timezone=$7, enabled=$8, updated_at=now() where id=$1`, c.ID, c.WorkspaceID, c.ZoneID, c.Sessions,
			c.MaxAgeSeconds, c.Language, c.Timezone, c.Enabled)
		if err == nil && ct.RowsAffected() == 0 {
			err = ErrNotFound
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetStagingConfig(ctx, c.ID)
}

func (s *Store) DeleteStagingConfig(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from staging_configs where id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetStagingError records (or clears, with "") a staging config's last error.
func (s *Store) SetStagingError(ctx context.Context, id, msg string) error {
	_, err := s.pool.Exec(ctx, `update staging_configs set last_error=$2,
		last_error_at=case when $2 = '' then last_error_at else now() end where id=$1`, id, msg)
	return err
}

// CreateStagedSession inserts a session without a user (state staging).
func (s *Store) CreateStagedSession(ctx context.Context, sess *Session) error {
	lv := sess.LaunchValues
	if lv == nil {
		lv = map[string]string{}
	}
	return mapErr(s.pool.QueryRow(ctx, `insert into sessions (id, user_id, workspace_id, workspace_name, thumbnail_url, state,
		image, auth_user, auth_secret_enc, resolved_policy, language, timezone, keepalive_seconds, time_limit_seconds,
		master_token_enc, owner_token_enc, launch_ip, profile_volume, network, launch_values, banner,
		runtime, web_filter_id, egress_gateway_id, recording, usage_pool, host_id, zone_id, owner_replica,
		staging_config_id, staging_fingerprint)
		values ($1,null,$2,$3,$4,'staging',$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,'','',null,$15,$16,$17,$18,$19,$20,'',
		$21,$22,$23,$24,$25)
		returning created_at, last_activity_at`,
		sess.ID, sess.WorkspaceID, sess.WorkspaceName, sess.ThumbnailURL, sess.Image, sess.AuthUser, sess.AuthSecretEnc,
		jsonb(sess.ResolvedPolicy), sess.Language, sess.Timezone, sess.KeepaliveSeconds, sess.TimeLimitSeconds,
		sess.MasterTokenEnc, sess.OwnerTokenEnc, jsonb(lv), jsonb(sess.Banner), sess.Runtime, sess.WebFilterID,
		sess.EgressGatewayID, sess.Recording, hostOrLocal(sess.HostID), sess.ZoneID, sess.OwnerReplica,
		sess.StagingConfigID, sess.StagingFingerprint).Scan(&sess.CreatedAt, &sess.LastActivityAt))
}

// MarkStaged moves a staging session to staged.
func (s *Store) MarkStaged(ctx context.Context, id string) (bool, error) {
	ct, err := s.pool.Exec(ctx, `update sessions set state='staged', staged_at=now(), error=null
		where id=$1 and state='staging'`, id)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() > 0, nil
}

// StagedCounts counts staging and staged sessions per staging config.
func (s *Store) StagedCounts(ctx context.Context) (map[string][2]int, error) {
	rows, err := s.pool.Query(ctx, `select staging_config_id::text, count(*) filter (where state='staging'),
		count(*) filter (where state='staged') from sessions
		where state in ('staging', 'staged') and staging_config_id is not null group by 1`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][2]int{}
	for rows.Next() {
		var id string
		var a, b int
		if err := rows.Scan(&id, &a, &b); err != nil {
			return nil, err
		}
		out[id] = [2]int{a, b}
	}
	return out, rows.Err()
}

// StagedSessions lists staging and staged sessions.
func (s *Store) StagedSessions(ctx context.Context) ([]*Session, error) {
	return s.querySessions(ctx, `where s.state in ('staging', 'staged') order by s.created_at`)
}

// ClaimStaged hands the oldest compatible staged session to a user: it
// checks the user's session limit like CreateSession and moves the session
// to starting with the user's details. Zones are tried in order (nil = any).
func (s *Store) ClaimStaged(ctx context.Context, workspaceID, fingerprint string, zones []string, sess *Session, max int) (*Session, error) {
	var id string
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `select 1 from users where id=$1 for update`, sess.UserID); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `select count(*) from sessions where user_id=$1 and state = any($2)`,
			sess.UserID, RunningStates).Scan(&n); err != nil {
			return err
		}
		if max > 0 && n >= max {
			return ErrLimit
		}
		q := `select s.id from sessions s join hosts h on h.id = s.host_id
			where s.state='staged' and s.workspace_id=$1 and s.staging_fingerprint=$2 and h.state='active'`
		args := []any{workspaceID, fingerprint}
		if len(zones) > 0 {
			q += ` and s.zone_id = any($3::uuid[]) order by array_position($3::uuid[], s.zone_id), s.staged_at`
			args = append(args, zones)
		} else {
			q += ` order by s.staged_at`
		}
		if err := tx.QueryRow(ctx, q+` limit 1 for update of s skip locked`, args...).Scan(&id); err != nil {
			return err
		}
		lv := sess.LaunchValues
		if lv == nil {
			lv = map[string]string{}
		}
		_, err := tx.Exec(ctx, `update sessions set user_id=$2, state='starting', launch_ip=$3, launch_values=$4,
			usage_pool=$5, owner_replica=$6, resolved_policy=$7, keepalive_seconds=$8, time_limit_seconds=$9,
			created_at=now(), last_activity_at=now() where id=$1`,
			id, sess.UserID, sess.LaunchIP, jsonb(lv), sess.UsagePool, sess.OwnerReplica, jsonb(sess.ResolvedPolicy),
			sess.KeepaliveSeconds, sess.TimeLimitSeconds)
		return err
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, mapErr(err)
	}
	s.syncUsage(ctx, id)
	return s.GetSession(ctx, id)
}

// ---- persistent profiles ----

type Profile struct {
	UserID        string     `json:"user_id"`
	Username      string     `json:"username"`
	WorkspaceID   string     `json:"workspace_id"`
	WorkspaceName string     `json:"workspace_name"`
	Storage       string     `json:"storage"` // host | s3
	HostID        string     `json:"host_id"`
	ObjectKey     string     `json:"object_key"`
	SizeBytes     int64      `json:"size_bytes"`
	Version       int        `json:"version"`
	SHA256        string     `json:"sha256"`
	Status        string     `json:"status"` // ok | syncing | error
	Error         string     `json:"error"`
	SyncedAt      *time.Time `json:"synced_at"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

const profileCols = `p.user_id::text, coalesce(u.username, ''), p.workspace_id::text, coalesce(w.name, ''), p.storage,
	p.host_id, p.object_key, p.size_bytes, p.version, p.sha256, p.status, p.error, p.synced_at, p.created_at, p.updated_at`

const profileFrom = ` from profiles p left join users u on u.id = p.user_id left join workspaces w on w.id = p.workspace_id`

func scanProfile(r pgx.Row) (*Profile, error) {
	var p Profile
	if err := r.Scan(&p.UserID, &p.Username, &p.WorkspaceID, &p.WorkspaceName, &p.Storage, &p.HostID, &p.ObjectKey,
		&p.SizeBytes, &p.Version, &p.SHA256, &p.Status, &p.Error, &p.SyncedAt, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &p, nil
}

func (s *Store) GetProfile(ctx context.Context, userID, workspaceID string) (*Profile, error) {
	return scanProfile(s.pool.QueryRow(ctx, `select `+profileCols+profileFrom+` where p.user_id=$1 and p.workspace_id=$2`,
		userID, workspaceID))
}

// ListProfiles lists profile records (of one user when userID is set).
func (s *Store) ListProfiles(ctx context.Context, userID string) ([]*Profile, error) {
	q := `select ` + profileCols + profileFrom
	args := []any{}
	if userID != "" {
		q += ` where p.user_id=$1`
		args = append(args, userID)
	}
	rows, err := s.pool.Query(ctx, q+` order by p.updated_at desc`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Profile{}
	for rows.Next() {
		p, err := scanProfile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TouchProfile records that a host holds a user's profile volume.
func (s *Store) TouchProfile(ctx context.Context, userID, workspaceID, storage, hostID string) error {
	_, err := s.pool.Exec(ctx, `insert into profiles (user_id, workspace_id, storage, host_id) values ($1,$2,$3,$4)
		on conflict (user_id, workspace_id) do update set storage=$3, host_id=$4, updated_at=now()`,
		userID, workspaceID, storage, hostID)
	return mapErr(err)
}

// SetProfileSyncing marks a profile upload in progress.
func (s *Store) SetProfileSyncing(ctx context.Context, userID, workspaceID string) error {
	_, err := s.pool.Exec(ctx, `update profiles set status='syncing', updated_at=now() where user_id=$1 and workspace_id=$2`,
		userID, workspaceID)
	return err
}

// ProfileSynced records an uploaded profile version.
func (s *Store) ProfileSynced(ctx context.Context, p *Profile) error {
	_, err := s.pool.Exec(ctx, `insert into profiles (user_id, workspace_id, storage, host_id, object_key, size_bytes,
		version, sha256, status, error, synced_at) values ($1,$2,'s3',$3,$4,$5,$6,$7,'ok','',now())
		on conflict (user_id, workspace_id) do update set storage='s3', host_id=$3, object_key=$4, size_bytes=$5,
		version=$6, sha256=$7, status='ok', error='', synced_at=now(), updated_at=now()`,
		p.UserID, p.WorkspaceID, p.HostID, p.ObjectKey, p.SizeBytes, p.Version, p.SHA256)
	return mapErr(err)
}

// ProfileError records a failed sync. hostID, when set, is the host whose
// volume now holds the only up-to-date copy.
func (s *Store) ProfileError(ctx context.Context, userID, workspaceID, hostID, msg string) error {
	_, err := s.pool.Exec(ctx, `update profiles set status='error', error=$3,
		host_id=case when $4 = '' then host_id else $4 end, updated_at=now()
		where user_id=$1 and workspace_id=$2`, userID, workspaceID, msg, hostID)
	return err
}

func (s *Store) DeleteProfile(ctx context.Context, userID, workspaceID string) error {
	_, err := s.pool.Exec(ctx, `delete from profiles where user_id=$1 and workspace_id=$2`, userID, workspaceID)
	return err
}

// ---- storage providers ----

type StorageProvider struct {
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Kind          string            `json:"kind"`
	Description   string            `json:"description"`
	Enabled       bool              `json:"enabled"`
	Config        map[string]string `json:"config"`
	SecretsEnc    []byte            `json:"-"`
	UserMappable  bool              `json:"user_mappable"`
	ReadOnly      bool              `json:"read_only"`
	DefaultTarget string            `json:"default_target"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

const spCols = `id, name, kind, description, enabled, config, secrets_enc, user_mappable, read_only, default_target,
	created_at, updated_at`

func scanStorageProvider(r pgx.Row) (*StorageProvider, error) {
	var p StorageProvider
	var cfg []byte
	if err := r.Scan(&p.ID, &p.Name, &p.Kind, &p.Description, &p.Enabled, &cfg, &p.SecretsEnc, &p.UserMappable,
		&p.ReadOnly, &p.DefaultTarget, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	p.Config = decodeStringMap(cfg)
	return &p, nil
}

func (s *Store) ListStorageProviders(ctx context.Context) ([]*StorageProvider, error) {
	rows, err := s.pool.Query(ctx, `select `+spCols+` from storage_providers order by lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*StorageProvider{}
	for rows.Next() {
		p, err := scanStorageProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetStorageProvider(ctx context.Context, id string) (*StorageProvider, error) {
	return scanStorageProvider(s.pool.QueryRow(ctx, `select `+spCols+` from storage_providers where id=$1`, id))
}

// SaveStorageProvider creates (p.ID == "") or updates a provider.
func (s *Store) SaveStorageProvider(ctx context.Context, p *StorageProvider) (*StorageProvider, error) {
	var err error
	if p.ID == "" {
		err = s.pool.QueryRow(ctx, `insert into storage_providers (name, kind, description, enabled, config, secrets_enc,
			user_mappable, read_only, default_target) values ($1,$2,$3,$4,$5,$6,$7,$8,$9) returning id`,
			p.Name, p.Kind, p.Description, p.Enabled, jsonb(p.Config), p.SecretsEnc, p.UserMappable, p.ReadOnly,
			p.DefaultTarget).Scan(&p.ID)
	} else {
		var n int64
		var ct interface{ RowsAffected() int64 }
		ct, err = s.pool.Exec(ctx, `update storage_providers set name=$2, description=$3, enabled=$4, config=$5,
			secrets_enc=$6, user_mappable=$7, read_only=$8, default_target=$9, updated_at=now() where id=$1`,
			p.ID, p.Name, p.Description, p.Enabled, jsonb(p.Config), p.SecretsEnc, p.UserMappable, p.ReadOnly,
			p.DefaultTarget)
		if err == nil {
			n = ct.RowsAffected()
		}
		if err == nil && n == 0 {
			err = ErrNotFound
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetStorageProvider(ctx, p.ID)
}

func (s *Store) DeleteStorageProvider(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from storage_providers where id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type StorageMapping struct {
	ID           string            `json:"id"`
	ProviderID   string            `json:"provider_id"`
	ProviderName string            `json:"provider_name"`
	ProviderKind string            `json:"provider_kind"`
	Scope        string            `json:"scope"` // user | group | workspace
	ScopeID      string            `json:"scope_id"`
	Name         string            `json:"name"`
	Target       string            `json:"target"`
	ReadOnly     bool              `json:"read_only"`
	Config       map[string]string `json:"config"`
	SecretsEnc   []byte            `json:"-"`
	Enabled      bool              `json:"enabled"`
	CreatedBy    *string           `json:"created_by"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
}

const smCols = `m.id, m.provider_id::text, p.name, p.kind, m.scope, m.scope_id::text, m.name, m.target, m.read_only,
	m.config, m.secrets_enc, m.enabled, m.created_by::text, m.created_at, m.updated_at`

const smFrom = ` from storage_mappings m join storage_providers p on p.id = m.provider_id`

func scanStorageMapping(r pgx.Row) (*StorageMapping, error) {
	var m StorageMapping
	var cfg []byte
	if err := r.Scan(&m.ID, &m.ProviderID, &m.ProviderName, &m.ProviderKind, &m.Scope, &m.ScopeID, &m.Name, &m.Target,
		&m.ReadOnly, &cfg, &m.SecretsEnc, &m.Enabled, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	m.Config = decodeStringMap(cfg)
	return &m, nil
}

func (s *Store) queryStorageMappings(ctx context.Context, where string, args ...any) ([]*StorageMapping, error) {
	rows, err := s.pool.Query(ctx, `select `+smCols+smFrom+` `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*StorageMapping{}
	for rows.Next() {
		m, err := scanStorageMapping(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListStorageMappings lists mappings of one scope (scope "" = all).
func (s *Store) ListStorageMappings(ctx context.Context, scope, scopeID string) ([]*StorageMapping, error) {
	if scope == "" {
		return s.queryStorageMappings(ctx, `order by m.scope, lower(m.name)`)
	}
	return s.queryStorageMappings(ctx, `where m.scope=$1 and m.scope_id=$2 order by lower(m.name)`, scope, scopeID)
}

func (s *Store) GetStorageMapping(ctx context.Context, id string) (*StorageMapping, error) {
	return scanStorageMapping(s.pool.QueryRow(ctx, `select `+smCols+smFrom+` where m.id=$1`, id))
}

// StorageMappingsFor lists the enabled mappings a session of a user and
// workspace gets (enabled providers only): the user's, their groups', the workspace's.
func (s *Store) StorageMappingsFor(ctx context.Context, userID, workspaceID string) ([]*StorageMapping, error) {
	return s.queryStorageMappings(ctx, `where m.enabled and p.enabled and (
		(m.scope='user' and m.scope_id=$1) or
		(m.scope='group' and m.scope_id in (select group_id from group_members where user_id=$1)) or
		(m.scope='workspace' and m.scope_id=$2)) order by m.scope, lower(m.name)`, userID, workspaceID)
}

// CountUserStorageMappings counts the mappings a user made for themselves.
func (s *Store) CountUserStorageMappings(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from storage_mappings where scope='user' and scope_id=$1`, userID).Scan(&n)
	return n, mapErr(err)
}

// SaveStorageMapping creates (m.ID == "") or updates a mapping.
func (s *Store) SaveStorageMapping(ctx context.Context, m *StorageMapping) (*StorageMapping, error) {
	var err error
	if m.ID == "" {
		err = s.pool.QueryRow(ctx, `insert into storage_mappings (provider_id, scope, scope_id, name, target, read_only,
			config, secrets_enc, enabled, created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) returning id`,
			m.ProviderID, m.Scope, m.ScopeID, m.Name, m.Target, m.ReadOnly, jsonb(m.Config), m.SecretsEnc, m.Enabled,
			m.CreatedBy).Scan(&m.ID)
	} else {
		var ct interface{ RowsAffected() int64 }
		ct, err = s.pool.Exec(ctx, `update storage_mappings set name=$2, target=$3, read_only=$4, config=$5,
			secrets_enc=$6, enabled=$7, updated_at=now() where id=$1`, m.ID, m.Name, m.Target, m.ReadOnly,
			jsonb(m.Config), m.SecretsEnc, m.Enabled)
		if err == nil && ct.RowsAffected() == 0 {
			err = ErrNotFound
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetStorageMapping(ctx, m.ID)
}

// SetStorageMappingSecrets replaces a mapping's sealed secrets (OAuth tokens).
func (s *Store) SetStorageMappingSecrets(ctx context.Context, id string, enc []byte) error {
	_, err := s.pool.Exec(ctx, `update storage_mappings set secrets_enc=$2, updated_at=now() where id=$1`, id, enc)
	return err
}

func (s *Store) DeleteStorageMapping(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from storage_mappings where id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// PutOAuthFlow stores a pending OAuth authorization.
func (s *Store) PutOAuthFlow(ctx context.Context, stateHash []byte, mappingID, userID string, verifierEnc []byte,
	returnTo string, expires time.Time) error {
	_, _ = s.pool.Exec(ctx, `delete from storage_oauth_flows where expires_at < now()`)
	_, err := s.pool.Exec(ctx, `insert into storage_oauth_flows (state_hash, mapping_id, user_id, verifier_enc, return_to,
		expires_at) values ($1,$2,$3,$4,$5,$6)`, stateHash, mappingID, userID, verifierEnc, returnTo, expires)
	return mapErr(err)
}

// TakeOAuthFlow consumes a pending authorization.
func (s *Store) TakeOAuthFlow(ctx context.Context, stateHash []byte) (mappingID, userID string, verifierEnc []byte, returnTo string, err error) {
	err = s.pool.QueryRow(ctx, `delete from storage_oauth_flows where state_hash=$1 and expires_at > now()
		returning mapping_id::text, user_id::text, verifier_enc, return_to`, stateHash).
		Scan(&mappingID, &userID, &verifierEnc, &returnTo)
	return mappingID, userID, verifierEnc, returnTo, mapErr(err)
}

// ---- autoscaling ----

type AutoscaleProvider struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Kind       string         `json:"kind"`
	Config     map[string]any `json:"config"`
	SecretsEnc []byte         `json:"-"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
}

func scanAutoscaleProvider(r pgx.Row) (*AutoscaleProvider, error) {
	var p AutoscaleProvider
	var cfg []byte
	if err := r.Scan(&p.ID, &p.Name, &p.Kind, &cfg, &p.SecretsEnc, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	p.Config = map[string]any{}
	_ = json.Unmarshal(cfg, &p.Config)
	return &p, nil
}

const apCols = `id, name, kind, config, secrets_enc, created_at, updated_at`

func (s *Store) ListAutoscaleProviders(ctx context.Context) ([]*AutoscaleProvider, error) {
	rows, err := s.pool.Query(ctx, `select `+apCols+` from autoscale_providers order by lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AutoscaleProvider{}
	for rows.Next() {
		p, err := scanAutoscaleProvider(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetAutoscaleProvider(ctx context.Context, id string) (*AutoscaleProvider, error) {
	return scanAutoscaleProvider(s.pool.QueryRow(ctx, `select `+apCols+` from autoscale_providers where id=$1`, id))
}

func (s *Store) SaveAutoscaleProvider(ctx context.Context, p *AutoscaleProvider) (*AutoscaleProvider, error) {
	var err error
	if p.ID == "" {
		err = s.pool.QueryRow(ctx, `insert into autoscale_providers (name, kind, config, secrets_enc) values ($1,$2,$3,$4)
			returning id`, p.Name, p.Kind, jsonb(p.Config), p.SecretsEnc).Scan(&p.ID)
	} else {
		var ct interface{ RowsAffected() int64 }
		ct, err = s.pool.Exec(ctx, `update autoscale_providers set name=$2, config=$3, secrets_enc=$4, updated_at=now()
			where id=$1`, p.ID, p.Name, jsonb(p.Config), p.SecretsEnc)
		if err == nil && ct.RowsAffected() == 0 {
			err = ErrNotFound
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetAutoscaleProvider(ctx, p.ID)
}

// ErrProviderInUse is returned when deleting a provider an autoscale config uses.
var ErrProviderInUse = errors.New("provider is used by an autoscale configuration")

func (s *Store) DeleteAutoscaleProvider(ctx context.Context, id string) error {
	var n int
	if err := s.pool.QueryRow(ctx, `select count(*) from autoscale_configs where provider_id=$1`, id).Scan(&n); err != nil {
		return mapErr(err)
	}
	if n > 0 {
		return ErrProviderInUse
	}
	ct, err := s.pool.Exec(ctx, `delete from autoscale_providers where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

type AutoscaleConfig struct {
	ID                    string            `json:"id"`
	Name                  string            `json:"name"`
	ZoneID                string            `json:"zone_id"`
	ProviderID            string            `json:"provider_id"`
	Enabled               bool              `json:"enabled"`
	MinHosts              int               `json:"min_hosts"`
	MaxHosts              int               `json:"max_hosts"`
	StandbySlots          int               `json:"standby_slots"`
	SlotsPerHost          int               `json:"slots_per_host"`
	ScaleDownDelaySeconds int               `json:"scale_down_delay_seconds"`
	BootTimeoutSeconds    int               `json:"boot_timeout_seconds"`
	HostLabels            map[string]string `json:"host_labels"`
	AgentImage            string            `json:"agent_image"`
	NamePrefix            string            `json:"name_prefix"`
	LastAction            string            `json:"last_action"`
	LastActionAt          *time.Time        `json:"last_action_at"`
	LastError             string            `json:"last_error"`
	CreatedAt             time.Time         `json:"created_at"`
	UpdatedAt             time.Time         `json:"updated_at"`
}

const acCols = `id, name, zone_id::text, provider_id::text, enabled, min_hosts, max_hosts, standby_slots, slots_per_host,
	scale_down_delay_seconds, boot_timeout_seconds, host_labels, agent_image, name_prefix, last_action, last_action_at,
	last_error, created_at, updated_at`

func scanAutoscaleConfig(r pgx.Row) (*AutoscaleConfig, error) {
	var c AutoscaleConfig
	var labels []byte
	if err := r.Scan(&c.ID, &c.Name, &c.ZoneID, &c.ProviderID, &c.Enabled, &c.MinHosts, &c.MaxHosts, &c.StandbySlots,
		&c.SlotsPerHost, &c.ScaleDownDelaySeconds, &c.BootTimeoutSeconds, &labels, &c.AgentImage, &c.NamePrefix,
		&c.LastAction, &c.LastActionAt, &c.LastError, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	c.HostLabels = decodeStringMap(labels)
	return &c, nil
}

func (s *Store) ListAutoscaleConfigs(ctx context.Context) ([]*AutoscaleConfig, error) {
	rows, err := s.pool.Query(ctx, `select `+acCols+` from autoscale_configs order by lower(name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*AutoscaleConfig{}
	for rows.Next() {
		c, err := scanAutoscaleConfig(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) GetAutoscaleConfig(ctx context.Context, id string) (*AutoscaleConfig, error) {
	return scanAutoscaleConfig(s.pool.QueryRow(ctx, `select `+acCols+` from autoscale_configs where id=$1`, id))
}

func (s *Store) SaveAutoscaleConfig(ctx context.Context, c *AutoscaleConfig) (*AutoscaleConfig, error) {
	var err error
	if c.ID == "" {
		err = s.pool.QueryRow(ctx, `insert into autoscale_configs (name, zone_id, provider_id, enabled, min_hosts, max_hosts,
			standby_slots, slots_per_host, scale_down_delay_seconds, boot_timeout_seconds, host_labels, agent_image,
			name_prefix) values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) returning id`,
			c.Name, c.ZoneID, c.ProviderID, c.Enabled, c.MinHosts, c.MaxHosts, c.StandbySlots, c.SlotsPerHost,
			c.ScaleDownDelaySeconds, c.BootTimeoutSeconds, jsonb(c.HostLabels), c.AgentImage, c.NamePrefix).Scan(&c.ID)
	} else {
		var ct interface{ RowsAffected() int64 }
		ct, err = s.pool.Exec(ctx, `update autoscale_configs set name=$2, zone_id=$3, provider_id=$4, enabled=$5,
			min_hosts=$6, max_hosts=$7, standby_slots=$8, slots_per_host=$9, scale_down_delay_seconds=$10,
			boot_timeout_seconds=$11, host_labels=$12, agent_image=$13, name_prefix=$14, updated_at=now() where id=$1`,
			c.ID, c.Name, c.ZoneID, c.ProviderID, c.Enabled, c.MinHosts, c.MaxHosts, c.StandbySlots, c.SlotsPerHost,
			c.ScaleDownDelaySeconds, c.BootTimeoutSeconds, jsonb(c.HostLabels), c.AgentImage, c.NamePrefix)
		if err == nil && ct.RowsAffected() == 0 {
			err = ErrNotFound
		}
	}
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetAutoscaleConfig(ctx, c.ID)
}

func (s *Store) DeleteAutoscaleConfig(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from autoscale_configs where id=$1`, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAutoscaleAction records what an autoscale config last did (or its error).
func (s *Store) SetAutoscaleAction(ctx context.Context, id, action, errMsg string) error {
	_, err := s.pool.Exec(ctx, `update autoscale_configs set last_action=case when $2 = '' then last_action else $2 end,
		last_action_at=case when $2 = '' then last_action_at else now() end, last_error=$3 where id=$1`, id, action, errMsg)
	return err
}

// SetHostProvider records the provider instance behind a host.
func (s *Store) SetHostProvider(ctx context.Context, hostID, autoscaleID, instanceID string) error {
	_, err := s.pool.Exec(ctx, `update hosts set autoscale_id=$2, provider_instance_id=$3 where id=$1`, hostID, autoscaleID, instanceID)
	return err
}
