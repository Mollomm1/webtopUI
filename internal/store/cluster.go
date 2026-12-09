package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ---- cluster CA ----

// ClusterCA returns the CA certificate and sealed key (ErrNotFound before the first start).
func (s *Store) ClusterCA(ctx context.Context) (certPEM string, keyEnc []byte, err error) {
	err = s.pool.QueryRow(ctx, `select cert_pem, key_enc from cluster_ca where id=1`).Scan(&certPEM, &keyEnc)
	return certPEM, keyEnc, mapErr(err)
}

// InitClusterCA stores a CA unless another replica stored one first; it
// returns the stored one.
func (s *Store) InitClusterCA(ctx context.Context, certPEM string, keyEnc []byte) (string, []byte, error) {
	if _, err := s.pool.Exec(ctx, `insert into cluster_ca (id, cert_pem, key_enc) values (1, $1, $2)
		on conflict (id) do nothing`, certPEM, keyEnc); err != nil {
		return "", nil, err
	}
	return s.ClusterCA(ctx)
}

// ---- zones ----

type Zone struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	PublicURL     string    `json:"public_url"`
	SessionDomain string    `json:"session_domain"`
	ImagePrepull  string    `json:"image_prepull"` // all | selected | none
	IsDefault     bool      `json:"is_default"`
	WorkspaceIDs  []string  `json:"workspace_ids"` // zone_images (image_prepull=selected)
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

const zoneCols = `z.id, z.name, z.description, z.public_url, z.session_domain, z.image_prepull, z.is_default,
	coalesce((select array_agg(x.workspace_id::text order by x.workspace_id) from zone_images x where x.zone_id = z.id), '{}'),
	z.created_at, z.updated_at`

func scanZone(r pgx.Row) (*Zone, error) {
	var z Zone
	if err := r.Scan(&z.ID, &z.Name, &z.Description, &z.PublicURL, &z.SessionDomain, &z.ImagePrepull, &z.IsDefault,
		&z.WorkspaceIDs, &z.CreatedAt, &z.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	return &z, nil
}

func (s *Store) ListZones(ctx context.Context) ([]*Zone, error) {
	rows, err := s.pool.Query(ctx, `select `+zoneCols+` from zones z order by z.is_default desc, lower(z.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Zone{}
	for rows.Next() {
		z, err := scanZone(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}

func (s *Store) GetZone(ctx context.Context, id string) (*Zone, error) {
	return scanZone(s.pool.QueryRow(ctx, `select `+zoneCols+` from zones z where z.id=$1`, id))
}

// DefaultZone is the zone of hosts not assigned elsewhere.
func (s *Store) DefaultZone(ctx context.Context) (*Zone, error) {
	return scanZone(s.pool.QueryRow(ctx, `select `+zoneCols+` from zones z where z.is_default`))
}

// SaveZone creates (z.ID == "") or updates a zone.
func (s *Store) SaveZone(ctx context.Context, z *Zone) (*Zone, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if z.ID == "" {
			if err := tx.QueryRow(ctx, `insert into zones (name, description, public_url, session_domain, image_prepull)
				values ($1,$2,$3,$4,$5) returning id`, z.Name, z.Description, z.PublicURL, z.SessionDomain,
				z.ImagePrepull).Scan(&z.ID); err != nil {
				return err
			}
		} else {
			ct, err := tx.Exec(ctx, `update zones set name=$2, description=$3, public_url=$4, session_domain=$5,
				image_prepull=$6, updated_at=now() where id=$1`, z.ID, z.Name, z.Description, z.PublicURL,
				z.SessionDomain, z.ImagePrepull)
			if err != nil {
				return err
			}
			if ct.RowsAffected() == 0 {
				return ErrNotFound
			}
		}
		if z.IsDefault {
			if _, err := tx.Exec(ctx, `update zones set is_default=false where is_default and id<>$1`, z.ID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `update zones set is_default=true where id=$1`, z.ID); err != nil {
				return err
			}
		}
		if z.WorkspaceIDs == nil {
			return nil
		}
		if _, err := tx.Exec(ctx, `delete from zone_images where zone_id=$1`, z.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `insert into zone_images (zone_id, workspace_id) select $1, unnest($2::uuid[])
			on conflict do nothing`, z.ID, z.WorkspaceIDs)
		return err
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.GetZone(ctx, z.ID)
}

// ErrZoneInUse is returned when deleting the default zone or a zone with hosts.
var ErrZoneInUse = errors.New("zone has hosts or is the default zone")

func (s *Store) DeleteZone(ctx context.Context, id string) error {
	return mapErr(s.tx(ctx, func(tx pgx.Tx) error {
		var def bool
		var hosts int
		if err := tx.QueryRow(ctx, `select is_default, (select count(*) from hosts where zone_id=$1) from zones
			where id=$1 for update`, id).Scan(&def, &hosts); err != nil {
			return err
		}
		if def || hosts > 0 {
			return ErrZoneInUse
		}
		_, err := tx.Exec(ctx, `delete from zones where id=$1`, id)
		return err
	}))
}

// ---- hosts ----

type Host struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name"`
	Kind               string            `json:"kind"` // local | agent
	ZoneID             string            `json:"zone_id"`
	ZoneName           string            `json:"zone_name"`
	State              string            `json:"state"` // active | draining | disabled
	Labels             map[string]string `json:"labels"`
	MaxSessions        int               `json:"max_sessions"`
	CPUOvercommit      float64           `json:"cpu_overcommit"`
	MemoryOvercommit   float64           `json:"memory_overcommit"`
	SessionsPerGPU     int               `json:"sessions_per_gpu"`
	CertSerial         string            `json:"cert_serial"`
	CertExpiresAt      *time.Time        `json:"cert_expires_at"`
	Revoked            bool              `json:"revoked"`
	Status             json.RawMessage   `json:"status"`
	Version            string            `json:"version"`
	Address            string            `json:"address"`
	LastSeenAt         *time.Time        `json:"last_seen_at"`
	AutoscaleID        *string           `json:"autoscale_id"`
	ProviderInstanceID string            `json:"provider_instance_id"`
	CreatedAt          time.Time         `json:"created_at"`
	UpdatedAt          time.Time         `json:"updated_at"`
}

// Host states.
const (
	HostActive   = "active"
	HostDraining = "draining"
	HostDisabled = "disabled"
)

const hostCols = `h.id, h.name, h.kind, h.zone_id::text, z.name, h.state, h.labels, h.max_sessions,
	h.cpu_overcommit::float8, h.memory_overcommit::float8, h.sessions_per_gpu, h.cert_serial, h.cert_expires_at,
	h.revoked, h.status, h.version, h.address, h.last_seen_at, h.autoscale_id::text, h.provider_instance_id,
	h.created_at, h.updated_at`

const hostFrom = ` from hosts h join zones z on z.id = h.zone_id`

func scanHost(r pgx.Row) (*Host, error) {
	var h Host
	var labels []byte
	if err := r.Scan(&h.ID, &h.Name, &h.Kind, &h.ZoneID, &h.ZoneName, &h.State, &labels, &h.MaxSessions,
		&h.CPUOvercommit, &h.MemoryOvercommit, &h.SessionsPerGPU, &h.CertSerial, &h.CertExpiresAt, &h.Revoked,
		&h.Status, &h.Version, &h.Address, &h.LastSeenAt, &h.AutoscaleID, &h.ProviderInstanceID, &h.CreatedAt,
		&h.UpdatedAt); err != nil {
		return nil, mapErr(err)
	}
	h.Labels = decodeStringMap(labels)
	return &h, nil
}

func (s *Store) ListHosts(ctx context.Context) ([]*Host, error) {
	rows, err := s.pool.Query(ctx, `select `+hostCols+hostFrom+` order by h.kind desc, lower(h.name)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Host{}
	for rows.Next() {
		h, err := scanHost(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) GetHost(ctx context.Context, id string) (*Host, error) {
	return scanHost(s.pool.QueryRow(ctx, `select `+hostCols+hostFrom+` where h.id=$1`, id))
}

// EnsureLocalHost registers the manager's own Docker host (in the default
// zone the first time) and refreshes its name.
func (s *Store) EnsureLocalHost(ctx context.Context, id, name string) (*Host, error) {
	if _, err := s.pool.Exec(ctx, `insert into hosts (id, name, kind, zone_id)
		values ($1, $2, 'local', (select id from zones where is_default))
		on conflict (id) do nothing`, id, name); err != nil {
		if errors.Is(mapErr(err), ErrConflict) { // name taken by another host
			if _, err := s.pool.Exec(ctx, `insert into hosts (id, name, kind, zone_id)
				values ($1, $1, 'local', (select id from zones where is_default)) on conflict (id) do nothing`, id); err != nil {
				return nil, mapErr(err)
			}
		} else {
			return nil, mapErr(err)
		}
	}
	return s.GetHost(ctx, id)
}

// CreateAgentHost registers an enrolled agent.
func (s *Store) CreateAgentHost(ctx context.Context, h *Host) error {
	return mapErr(s.pool.QueryRow(ctx, `insert into hosts (id, name, kind, zone_id, labels, cert_serial, cert_expires_at,
		autoscale_id, provider_instance_id, address, max_sessions)
		values ($1,$2,'agent',$3,$4,$5,$6,$7,$8,$9,$10) returning created_at, updated_at`,
		h.ID, h.Name, h.ZoneID, jsonb(h.Labels), h.CertSerial, h.CertExpiresAt, h.AutoscaleID, h.ProviderInstanceID,
		h.Address, h.MaxSessions).Scan(&h.CreatedAt, &h.UpdatedAt))
}

// HostPatch holds admin changes to a host; nil fields are left alone.
type HostPatch struct {
	Name             *string
	ZoneID           *string
	State            *string
	Labels           *map[string]string
	MaxSessions      *int
	CPUOvercommit    *float64
	MemoryOvercommit *float64
	SessionsPerGPU   *int
}

func (s *Store) UpdateHost(ctx context.Context, id string, p HostPatch) (*Host, error) {
	var labels any
	if p.Labels != nil {
		labels = jsonb(*p.Labels)
	}
	ct, err := s.pool.Exec(ctx, `update hosts set name=coalesce($2, name), zone_id=coalesce($3::uuid, zone_id),
		state=coalesce($4, state), labels=coalesce($5::jsonb, labels), max_sessions=coalesce($6, max_sessions),
		cpu_overcommit=coalesce($7, cpu_overcommit), memory_overcommit=coalesce($8, memory_overcommit),
		sessions_per_gpu=coalesce($9, sessions_per_gpu), updated_at=now() where id=$1`,
		id, p.Name, p.ZoneID, p.State, labels, p.MaxSessions, p.CPUOvercommit, p.MemoryOvercommit, p.SessionsPerGPU)
	if err != nil {
		return nil, mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return nil, ErrNotFound
	}
	return s.GetHost(ctx, id)
}

// HostHeartbeat records a host's status.
func (s *Store) HostHeartbeat(ctx context.Context, id string, status any, version, address string) error {
	_, err := s.pool.Exec(ctx, `update hosts set status=$2, version=$3, address=case when $4 = '' then address else $4 end,
		last_seen_at=now() where id=$1`, id, jsonb(status), version, address)
	return err
}

// SetHostCert records a host's (renewed) client certificate.
func (s *Store) SetHostCert(ctx context.Context, id, serial string, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `update hosts set cert_serial=$2, cert_expires_at=$3, updated_at=now() where id=$1`,
		id, serial, expires)
	return err
}

// RevokeHost revokes an agent's certificate: it can no longer connect.
func (s *Store) RevokeHost(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `update hosts set revoked=true, state='disabled', updated_at=now() where id=$1 and kind='agent'`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrHostInUse is returned when deleting a host that still has sessions.
var ErrHostInUse = errors.New("host still has sessions")

// DeleteHost forgets a host without live sessions.
func (s *Store) DeleteHost(ctx context.Context, id string) error {
	return mapErr(s.tx(ctx, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `select count(*) from sessions where host_id=$1 and state <> 'terminated'
			and user_id is not null`, id).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrHostInUse
		}
		if _, err := tx.Exec(ctx, `update sessions set state='terminated', ended_at=now(), end_reason='host_deleted'
			where host_id=$1 and state <> 'terminated'`, id); err != nil {
			return err
		}
		ct, err := tx.Exec(ctx, `delete from hosts where id=$1`, id)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	}))
}

// HostLoad is what the scheduler needs to know of a host's sessions.
type HostLoad struct {
	Sessions  int     // live sessions (staged included)
	CPUCores  float64 // sum of the sessions' CPU limits
	MemoryMB  int64   // sum of the sessions' memory limits
	GPUs      int     // sessions using a GPU
	Workspace map[string]int
}

// HostLoads sums live sessions per host.
func (s *Store) HostLoads(ctx context.Context) (map[string]*HostLoad, error) {
	rows, err := s.pool.Query(ctx, `select s.host_id, s.workspace_id::text, count(*), coalesce(sum(w.cpu_cores), 0)::float8,
		coalesce(sum(w.memory_mb), 0)::bigint, count(*) filter (where w.gpu <> 'none')
		from sessions s left join workspaces w on w.id = s.workspace_id
		where s.state not in ('terminated', 'error') group by 1, 2`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*HostLoad{}
	for rows.Next() {
		var host string
		var ws *string
		var n, gpus int
		var cpu float64
		var mem int64
		if err := rows.Scan(&host, &ws, &n, &cpu, &mem, &gpus); err != nil {
			return nil, err
		}
		l := out[host]
		if l == nil {
			l = &HostLoad{Workspace: map[string]int{}}
			out[host] = l
		}
		l.Sessions += n
		l.CPUCores += cpu
		l.MemoryMB += mem
		l.GPUs += gpus
		if ws != nil {
			l.Workspace[*ws] += n
		}
	}
	return out, rows.Err()
}

// ---- join tokens ----

type JoinToken struct {
	ID          string            `json:"id"`
	SecretHash  []byte            `json:"-"`
	Description string            `json:"description"`
	ZoneID      string            `json:"zone_id"`
	Labels      map[string]string `json:"labels"`
	UsesLeft    *int              `json:"uses_left"`
	ExpiresAt   time.Time         `json:"expires_at"`
	AutoscaleID *string           `json:"autoscale_id"`
	CreatedBy   string            `json:"created_by"`
	CreatedAt   time.Time         `json:"created_at"`
	LastUsedAt  *time.Time        `json:"last_used_at"`
}

const tokenCols = `id, secret_hash, description, zone_id::text, labels, uses_left, expires_at, autoscale_id::text,
	created_by, created_at, last_used_at`

func scanJoinToken(r pgx.Row) (*JoinToken, error) {
	var t JoinToken
	var labels []byte
	if err := r.Scan(&t.ID, &t.SecretHash, &t.Description, &t.ZoneID, &labels, &t.UsesLeft, &t.ExpiresAt,
		&t.AutoscaleID, &t.CreatedBy, &t.CreatedAt, &t.LastUsedAt); err != nil {
		return nil, mapErr(err)
	}
	t.Labels = decodeStringMap(labels)
	return &t, nil
}

func (s *Store) CreateJoinToken(ctx context.Context, t *JoinToken) error {
	return mapErr(s.pool.QueryRow(ctx, `insert into join_tokens (id, secret_hash, description, zone_id, labels, uses_left,
		expires_at, autoscale_id, created_by) values ($1,$2,$3,$4,$5,$6,$7,$8,$9) returning created_at`,
		t.ID, t.SecretHash, t.Description, t.ZoneID, jsonb(t.Labels), t.UsesLeft, t.ExpiresAt, t.AutoscaleID,
		t.CreatedBy).Scan(&t.CreatedAt))
}

// ListJoinTokens lists unexpired tokens.
func (s *Store) ListJoinTokens(ctx context.Context) ([]*JoinToken, error) {
	rows, err := s.pool.Query(ctx, `select `+tokenCols+` from join_tokens where expires_at > now()
		and autoscale_id is null order by created_at desc`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*JoinToken{}
	for rows.Next() {
		t, err := scanJoinToken(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) DeleteJoinToken(ctx context.Context, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from join_tokens where id=$1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ErrTokenInvalid means a join token is unknown, expired, used up or wrong.
var ErrTokenInvalid = errors.New("invalid or expired join token")

// UseJoinToken checks a token's secret hash and consumes one use; it
// returns the token as it was.
func (s *Store) UseJoinToken(ctx context.Context, id string, check func(hash []byte) bool) (*JoinToken, error) {
	var out *JoinToken
	err := s.tx(ctx, func(tx pgx.Tx) error {
		t, err := scanJoinToken(tx.QueryRow(ctx, `select `+tokenCols+` from join_tokens where id=$1 for update`, id))
		if err != nil {
			return ErrTokenInvalid
		}
		if !check(t.SecretHash) || time.Now().After(t.ExpiresAt) || (t.UsesLeft != nil && *t.UsesLeft <= 0) {
			return ErrTokenInvalid
		}
		if _, err := tx.Exec(ctx, `update join_tokens set uses_left = case when uses_left is null then null else uses_left - 1 end,
			last_used_at=now() where id=$1`, id); err != nil {
			return err
		}
		out = t
		return nil
	})
	if errors.Is(err, ErrTokenInvalid) {
		return nil, err
	}
	return out, mapErr(err)
}

// PurgeJoinTokens deletes tokens expired for a day.
func (s *Store) PurgeJoinTokens(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `delete from join_tokens where expires_at < now() - interval '1 day'`)
	return err
}

// ---- manager replicas ----

type Replica struct {
	ID          string    `json:"id"`
	Hostname    string    `json:"hostname"`
	Version     string    `json:"version"`
	AgentAddr   string    `json:"agent_addr"`
	ZoneID      *string   `json:"zone_id"`
	Leader      bool      `json:"leader"`
	StartedAt   time.Time `json:"started_at"`
	HeartbeatAt time.Time `json:"heartbeat_at"`
}

// ReplicaHeartbeat upserts a replica row. The leader's heartbeat also
// clears the claim of a previous leader that died without cleaning up.
func (s *Store) ReplicaHeartbeat(ctx context.Context, r *Replica) error {
	_, err := s.pool.Exec(ctx, `insert into manager_replicas (id, hostname, version, agent_addr, zone_id, leader)
		values ($1,$2,$3,$4,$5,$6) on conflict (id) do update set hostname=$2, version=$3, agent_addr=$4, zone_id=$5,
		leader=$6, heartbeat_at=now()`, r.ID, r.Hostname, r.Version, r.AgentAddr, r.ZoneID, r.Leader)
	if err == nil && r.Leader {
		_, err = s.pool.Exec(ctx, `update manager_replicas set leader=false where leader and id<>$1`, r.ID)
	}
	return err
}

// ListReplicas lists replicas seen within maxAge.
func (s *Store) ListReplicas(ctx context.Context, maxAge time.Duration) ([]*Replica, error) {
	rows, err := s.pool.Query(ctx, `select id, hostname, version, agent_addr, zone_id::text, leader, started_at, heartbeat_at
		from manager_replicas where heartbeat_at > now() - $1::interval order by started_at`, maxAge.String())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Replica{}
	for rows.Next() {
		var r Replica
		if err := rows.Scan(&r.ID, &r.Hostname, &r.Version, &r.AgentAddr, &r.ZoneID, &r.Leader, &r.StartedAt,
			&r.HeartbeatAt); err != nil {
			return nil, err
		}
		out = append(out, &r)
	}
	return out, rows.Err()
}

// RemoveReplica deletes a replica row (at shutdown) and its stream presence.
func (s *Store) RemoveReplica(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `delete from manager_replicas where id=$1`, id)
	if err == nil {
		_, err = s.pool.Exec(ctx, `delete from stream_presence where replica_id=$1`, id)
	}
	return err
}

// PurgeReplicas deletes replicas (and their stream presence) silent for maxAge.
func (s *Store) PurgeReplicas(ctx context.Context, maxAge time.Duration) error {
	_, err := s.pool.Exec(ctx, `delete from stream_presence where replica_id not in (select id from manager_replicas
		where heartbeat_at > now() - $1::interval)`, maxAge.String())
	if err == nil {
		_, err = s.pool.Exec(ctx, `delete from manager_replicas where heartbeat_at < now() - $1::interval`, maxAge.String())
	}
	return err
}

// ---- stream presence ----

// SetStreamPresence replaces a replica's open-stream counts.
func (s *Store) SetStreamPresence(ctx context.Context, replicaID string, streams map[string]int, lastInput map[string]time.Time) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from stream_presence where replica_id=$1`, replicaID); err != nil {
			return err
		}
		for id, n := range streams {
			var li *time.Time
			if t, ok := lastInput[id]; ok && !t.IsZero() {
				li = &t
			}
			if _, err := tx.Exec(ctx, `insert into stream_presence (replica_id, session_id, streams, last_input_at)
				values ($1,$2,$3,$4)`, replicaID, id, n, li); err != nil {
				return err
			}
		}
		return nil
	})
}

// RemoteStreams sums the open streams other live replicas report per
// session, with the latest input they saw.
func (s *Store) RemoteStreams(ctx context.Context, replicaID string, maxAge time.Duration) (map[string]int, map[string]time.Time, error) {
	rows, err := s.pool.Query(ctx, `select p.session_id, sum(p.streams)::int, max(p.last_input_at) from stream_presence p
		join manager_replicas r on r.id = p.replica_id
		where p.replica_id <> $1 and r.heartbeat_at > now() - $2::interval group by 1`, replicaID, maxAge.String())
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	inputs := map[string]time.Time{}
	for rows.Next() {
		var id string
		var n int
		var li *time.Time
		if err := rows.Scan(&id, &n, &li); err != nil {
			return nil, nil, err
		}
		out[id] = n
		if li != nil {
			inputs[id] = *li
		}
	}
	return out, inputs, rows.Err()
}

// ---- images per host ----

type HostImage struct {
	HostID      string        `json:"host_id"`
	WorkspaceID string        `json:"workspace_id"`
	Digest      string        `json:"digest"`
	Status      string        `json:"status"` // pulling | ready | error
	Error       string        `json:"error"`
	Progress    *PullProgress `json:"progress"`
	UpdatedAt   time.Time     `json:"updated_at"`
}

func (s *Store) ListHostImages(ctx context.Context, hostID string) ([]*HostImage, error) {
	q := `select host_id, workspace_id::text, digest, status, error, progress, updated_at from host_images`
	args := []any{}
	if hostID != "" {
		q += ` where host_id=$1`
		args = append(args, hostID)
	}
	rows, err := s.pool.Query(ctx, q+` order by host_id, workspace_id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*HostImage{}
	for rows.Next() {
		var h HostImage
		var progress []byte
		if err := rows.Scan(&h.HostID, &h.WorkspaceID, &h.Digest, &h.Status, &h.Error, &progress, &h.UpdatedAt); err != nil {
			return nil, err
		}
		if len(progress) > 0 && string(progress) != "null" {
			var p PullProgress
			if json.Unmarshal(progress, &p) == nil {
				h.Progress = &p
			}
		}
		out = append(out, &h)
	}
	return out, rows.Err()
}

func (s *Store) SetHostImage(ctx context.Context, h *HostImage) error {
	var p any
	if h.Progress != nil {
		p = jsonb(h.Progress)
	}
	_, err := s.pool.Exec(ctx, `insert into host_images (host_id, workspace_id, digest, status, error, progress)
		values ($1,$2,$3,$4,$5,$6) on conflict (host_id, workspace_id) do update set digest=$3, status=$4, error=$5,
		progress=$6, updated_at=now()`, h.HostID, h.WorkspaceID, h.Digest, h.Status, h.Error, p)
	return mapErr(err)
}

// ---- host metrics ----

type HostMetric struct {
	HostID    string    `json:"host_id"`
	TS        time.Time `json:"ts"`
	CPU       float64   `json:"cpu"`
	MemUsed   int64     `json:"mem_used"`
	MemTotal  int64     `json:"mem_total"`
	DiskUsed  int64     `json:"disk_used"`
	DiskTotal int64     `json:"disk_total"`
	Sessions  int       `json:"sessions"`
}

func (s *Store) AddHostMetric(ctx context.Context, m HostMetric) error {
	_, err := s.pool.Exec(ctx, `insert into host_metrics (host_id, ts, cpu, mem_used, mem_total, disk_used, disk_total, sessions)
		values ($1,$2,$3,$4,$5,$6,$7,$8) on conflict do nothing`, m.HostID, m.TS, m.CPU, m.MemUsed, m.MemTotal,
		m.DiskUsed, m.DiskTotal, m.Sessions)
	return err
}

// HostMetrics returns samples of every host (or one) since a time.
func (s *Store) HostMetrics(ctx context.Context, hostID string, since time.Time) ([]HostMetric, error) {
	q := `select host_id, ts, cpu, mem_used, mem_total, disk_used, disk_total, sessions from host_metrics where ts >= $1`
	args := []any{since}
	if hostID != "" {
		q += ` and host_id=$2`
		args = append(args, hostID)
	}
	rows, err := s.pool.Query(ctx, q+` order by host_id, ts`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HostMetric{}
	for rows.Next() {
		var m HostMetric
		if err := rows.Scan(&m.HostID, &m.TS, &m.CPU, &m.MemUsed, &m.MemTotal, &m.DiskUsed, &m.DiskTotal, &m.Sessions); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PurgeHostMetrics deletes samples older than keep.
func (s *Store) PurgeHostMetrics(ctx context.Context, keep time.Duration) error {
	_, err := s.pool.Exec(ctx, `delete from host_metrics where ts < now() - $1::interval`, keep.String())
	return err
}

// ---- connect tickets ----

// PutTicket stores a one-time connect ticket.
func (s *Store) PutTicket(ctx context.Context, hash []byte, sessionID string, access any, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `insert into connect_tickets (token_hash, session_id, access, expires_at) values ($1,$2,$3,$4)`,
		hash, sessionID, jsonb(access), expires)
	return mapErr(err)
}

// TakeTicket consumes a ticket (single use) and returns its session and access.
func (s *Store) TakeTicket(ctx context.Context, hash []byte) (sessionID string, access []byte, err error) {
	err = s.pool.QueryRow(ctx, `delete from connect_tickets where token_hash=$1 and expires_at > now()
		returning session_id, access`, hash).Scan(&sessionID, &access)
	return sessionID, access, mapErr(err)
}

// PurgeTickets deletes expired tickets.
func (s *Store) PurgeTickets(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `delete from connect_tickets where expires_at < now()`)
	return err
}
