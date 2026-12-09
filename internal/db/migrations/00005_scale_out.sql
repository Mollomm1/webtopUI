-- +goose Up
-- Phase 4 (Scale-out): Docker hosts and agents, zones, the scheduler,
-- manager replicas, image pre-pull, session staging, roaming profiles,
-- storage providers and autoscaling.

-- ---- cluster PKI ----
-- One CA per installation. It signs agent client certificates and the
-- certificates of the replicas' agent endpoints (ADR 0024).
create table cluster_ca (
    id         integer primary key default 1 check (id = 1),
    cert_pem   text not null,
    key_enc    bytea not null,
    created_at timestamptz not null default now()
);

-- ---- zones ----
create table zones (
    id             uuid primary key default gen_random_uuid(),
    name           text not null,
    description    text not null default '',
    -- The zone's gateway: sessions placed in it are served from this origin
    -- (https://<id>.<session_domain> or <public_url>/s/<id>/). Empty = the manager's.
    public_url     text not null default '',
    session_domain text not null default '',
    -- Images kept pulled on the zone's hosts: every installed workspace,
    -- the workspaces in zone_images, or none (pulled at first launch).
    image_prepull  text not null default 'all' check (image_prepull in ('all', 'selected', 'none')),
    is_default     boolean not null default false,
    created_at     timestamptz not null default now(),
    updated_at     timestamptz not null default now()
);
create unique index zones_name_key on zones (lower(name));
create unique index zones_default_key on zones (is_default) where is_default;
insert into zones (name, description, is_default)
values ('Default', 'Hosts that are not assigned to another zone.', true);

create table zone_images (
    zone_id      uuid not null references zones (id) on delete cascade,
    workspace_id uuid not null references workspaces (id) on delete cascade,
    primary key (zone_id, workspace_id)
);

-- ---- autoscaling ----
create table autoscale_providers (
    id          uuid primary key default gen_random_uuid(),
    name        text not null,
    kind        text not null check (kind in ('hetzner', 'proxmox')),
    config      jsonb not null default '{}',
    -- Secret fields (API tokens), a JSON object, AES-GCM sealed.
    secrets_enc bytea,
    created_at  timestamptz not null default now(),
    updated_at  timestamptz not null default now()
);
create unique index autoscale_providers_name_key on autoscale_providers (lower(name));

create table autoscale_configs (
    id                       uuid primary key default gen_random_uuid(),
    name                     text not null,
    zone_id                  uuid not null references zones (id) on delete cascade,
    provider_id              uuid not null references autoscale_providers (id) on delete restrict,
    enabled                  boolean not null default false,
    min_hosts                integer not null default 0 check (min_hosts >= 0),
    max_hosts                integer not null default 3 check (max_hosts >= 0),
    -- Free session slots to keep available in the zone.
    standby_slots            integer not null default 0 check (standby_slots >= 0),
    -- Session slots a new host is expected to add (its max_sessions).
    slots_per_host           integer not null default 10 check (slots_per_host >= 1),
    scale_down_delay_seconds integer not null default 900,
    boot_timeout_seconds     integer not null default 900,
    -- Given to the hosts it creates.
    host_labels              jsonb not null default '{}',
    agent_image              text not null default '',
    name_prefix              text not null default 'webtopui',
    last_action              text not null default '',
    last_action_at           timestamptz,
    last_error               text not null default '',
    created_at               timestamptz not null default now(),
    updated_at               timestamptz not null default now()
);
create unique index autoscale_configs_name_key on autoscale_configs (lower(name));

-- ---- Docker hosts ----
-- 'local' is the Docker host of the manager (when it drives one); agents
-- have random ids and a client certificate from the cluster CA.
create table hosts (
    id                   text primary key,
    name                 text not null,
    kind                 text not null check (kind in ('local', 'agent')),
    zone_id              uuid not null references zones (id),
    -- active: takes new sessions; draining: keeps its sessions, takes no new
    -- ones; disabled: like draining, and staged sessions are removed.
    state                text not null default 'active' check (state in ('active', 'draining', 'disabled')),
    labels               jsonb not null default '{}',
    -- Admission limits (0 = none).
    max_sessions         integer not null default 0 check (max_sessions >= 0),
    cpu_overcommit       numeric(6, 2) not null default 0 check (cpu_overcommit >= 0),
    memory_overcommit    numeric(6, 2) not null default 0 check (memory_overcommit >= 0),
    sessions_per_gpu     integer not null default 0 check (sessions_per_gpu >= 0),
    cert_serial          text not null default '',
    cert_expires_at      timestamptz,
    revoked              boolean not null default false,
    -- Last heartbeat: capacity, usage, GPUs, runtimes, cached images, …
    status               jsonb not null default '{}',
    version              text not null default '',
    address              text not null default '',
    last_seen_at         timestamptz,
    autoscale_id         uuid references autoscale_configs (id) on delete set null,
    provider_instance_id text not null default '',
    created_at           timestamptz not null default now(),
    updated_at           timestamptz not null default now()
);
create unique index hosts_name_key on hosts (lower(name));

create table join_tokens (
    id           text primary key,
    secret_hash  bytea not null,
    description  text not null default '',
    zone_id      uuid not null references zones (id) on delete cascade,
    labels       jsonb not null default '{}',
    -- null: any number of hosts until it expires.
    uses_left    integer check (uses_left >= 0),
    expires_at   timestamptz not null,
    autoscale_id uuid references autoscale_configs (id) on delete cascade,
    created_by   text not null default '',
    created_at   timestamptz not null default now(),
    last_used_at timestamptz
);

-- ---- manager replicas (HA) ----
create table manager_replicas (
    id           text primary key,
    hostname     text not null default '',
    version      text not null default '',
    -- host:port agents use to reach this replica's agent endpoint.
    agent_addr   text not null default '',
    zone_id      uuid references zones (id) on delete set null,
    leader       boolean not null default false,
    started_at   timestamptz not null default now(),
    heartbeat_at timestamptz not null default now()
);

-- Open desktop streams per replica, so the leader's reaper knows a session
-- is in use while its browsers are connected to another replica.
create table stream_presence (
    replica_id    text not null,
    session_id    text not null,
    streams       integer not null,
    last_input_at timestamptz,
    updated_at    timestamptz not null default now(),
    primary key (replica_id, session_id)
);

-- ---- images per host ----
create table host_images (
    host_id      text not null references hosts (id) on delete cascade,
    workspace_id uuid not null references workspaces (id) on delete cascade,
    digest       text not null,
    status       text not null check (status in ('pulling', 'ready', 'error')),
    error        text not null default '',
    progress     jsonb,
    updated_at   timestamptz not null default now(),
    primary key (host_id, workspace_id)
);

-- One sample a minute per host, kept for a week.
create table host_metrics (
    host_id    text not null references hosts (id) on delete cascade,
    ts         timestamptz not null,
    cpu        real not null,
    mem_used   bigint not null,
    mem_total  bigint not null,
    disk_used  bigint not null,
    disk_total bigint not null,
    sessions   integer not null,
    primary key (host_id, ts)
);
create index host_metrics_ts_idx on host_metrics (ts);

-- ---- workspaces ----
alter table workspaces
    -- Hosts must carry these labels (key → value) to run the workspace.
    add column host_labels     jsonb not null default '{}',
    -- Where persistent profiles live: a volume on the host that ran the
    -- session (the session returns there), or S3 (roaming across hosts).
    add column profile_storage text not null default 'host' check (profile_storage in ('host', 's3'));

-- ---- session staging ----
create table staging_configs (
    id              uuid primary key default gen_random_uuid(),
    workspace_id    uuid not null references workspaces (id) on delete cascade,
    -- null: any zone (the scheduler places them).
    zone_id         uuid references zones (id) on delete cascade,
    sessions        integer not null check (sessions between 0 and 500),
    -- Replace staged sessions older than this (0 = keep).
    max_age_seconds integer not null default 0 check (max_age_seconds >= 0),
    language        text not null default '',
    timezone        text not null default '',
    enabled         boolean not null default true,
    last_error      text not null default '',
    last_error_at   timestamptz,
    created_at      timestamptz not null default now(),
    updated_at      timestamptz not null default now()
);
create unique index staging_configs_key on staging_configs
    (workspace_id, coalesce(zone_id, '00000000-0000-0000-0000-000000000000'::uuid));

-- ---- sessions ----
-- Staged sessions are sessions without a user, in state staging (being
-- built) or staged (ready to be handed to a user).
alter table sessions alter column user_id drop not null;
alter table sessions drop constraint sessions_state_check;
alter table sessions add constraint sessions_state_check check (state in ('staging', 'staged', 'requested', 'pulling',
    'creating', 'starting', 'ready', 'stopping', 'stopped', 'paused', 'terminating', 'terminated', 'error'));
alter table sessions
    add column host_id             text not null default 'local',
    add column zone_id             uuid,
    -- Replica running an in-flight launch or transition.
    add column owner_replica       text not null default '',
    add column staging_config_id   uuid references staging_configs (id) on delete set null,
    -- What a staged container was built for; a user can take it only when
    -- their launch would build the same container.
    add column staging_fingerprint text not null default '',
    add column staged_at           timestamptz,
    -- Unix ms of the last idle disconnect (desk cookies issued before it are refused).
    add column idle_cut_ms         bigint not null default 0;
create index sessions_staged_idx on sessions (workspace_id, staging_fingerprint) where state = 'staged';
create index sessions_host_idx on sessions (host_id) where state not in ('terminated');

-- One-time connect links, shared by every replica.
create table connect_tickets (
    token_hash bytea primary key,
    session_id text not null references sessions (id) on delete cascade,
    access     jsonb not null,
    expires_at timestamptz not null
);
create index connect_tickets_expiry_idx on connect_tickets (expires_at);

-- ---- persistent profiles ----
create table profiles (
    user_id      uuid not null references users (id) on delete cascade,
    workspace_id uuid not null references workspaces (id) on delete cascade,
    storage      text not null check (storage in ('host', 's3')),
    -- host: where the volume is. s3: the host whose volume holds the latest copy.
    host_id      text not null default '',
    object_key   text not null default '',
    size_bytes   bigint not null default 0,
    version      integer not null default 0,
    sha256       text not null default '',
    status       text not null default 'ok' check (status in ('ok', 'syncing', 'error')),
    error        text not null default '',
    synced_at    timestamptz,
    created_at   timestamptz not null default now(),
    updated_at   timestamptz not null default now(),
    primary key (user_id, workspace_id)
);

-- ---- storage providers (rclone) ----
create table storage_providers (
    id            uuid primary key default gen_random_uuid(),
    name          text not null,
    kind          text not null check (kind in ('s3', 'webdav', 'nextcloud', 'gdrive', 'onedrive', 'dropbox')),
    description   text not null default '',
    enabled       boolean not null default true,
    config        jsonb not null default '{}',
    secrets_enc   bytea,
    -- Users may add their own mappings with this provider.
    user_mappable boolean not null default true,
    -- Every mapping of this provider is read-only.
    read_only     boolean not null default false,
    -- Desktop path suggested for new mappings ({name} = the mapping's name).
    default_target text not null default '/config/Desktop/{name}',
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now()
);
create unique index storage_providers_name_key on storage_providers (lower(name));

create table storage_mappings (
    id           uuid primary key default gen_random_uuid(),
    provider_id  uuid not null references storage_providers (id) on delete cascade,
    -- Who gets it: one user, a group's members, or every session of a workspace.
    scope        text not null check (scope in ('user', 'group', 'workspace')),
    scope_id     uuid not null,
    name         text not null,
    target       text not null,
    read_only    boolean not null default false,
    config       jsonb not null default '{}',
    secrets_enc  bytea,
    enabled      boolean not null default true,
    -- Set when a user created it for themselves.
    created_by   uuid references users (id) on delete set null,
    created_at   timestamptz not null default now(),
    updated_at   timestamptz not null default now()
);
create index storage_mappings_scope_idx on storage_mappings (scope, scope_id);

create table storage_oauth_flows (
    state_hash   bytea primary key,
    mapping_id   uuid not null references storage_mappings (id) on delete cascade,
    user_id      uuid not null references users (id) on delete cascade,
    verifier_enc bytea not null,
    return_to    text not null default '',
    expires_at   timestamptz not null
);

-- ---- built-in roles ----
update roles set permissions = array(select distinct unnest(permissions || '{hosts.view}'::text[]) order by 1)
    where is_system and name in ('Auditor', 'Session operator');

-- +goose Down
update roles set permissions = array(select unnest(permissions) except select 'hosts.view')
    where is_system and name in ('Auditor', 'Session operator');
drop table storage_oauth_flows;
drop table storage_mappings;
drop table storage_providers;
drop table profiles;
drop table connect_tickets;
delete from sessions where user_id is null;
drop index sessions_host_idx;
drop index sessions_staged_idx;
alter table sessions
    drop column idle_cut_ms, drop column staged_at, drop column staging_fingerprint, drop column staging_config_id,
    drop column owner_replica, drop column zone_id, drop column host_id;
alter table sessions drop constraint sessions_state_check;
alter table sessions add constraint sessions_state_check check (state in ('requested', 'pulling', 'creating',
    'starting', 'ready', 'stopping', 'stopped', 'paused', 'terminating', 'terminated', 'error'));
alter table sessions alter column user_id set not null;
drop table staging_configs;
alter table workspaces drop column profile_storage, drop column host_labels;
drop table host_metrics;
drop table host_images;
drop table stream_presence;
drop table manager_replicas;
drop table join_tokens;
drop table hosts;
drop table autoscale_configs;
drop table autoscale_providers;
drop table zone_images;
drop table zones;
drop table cluster_ca;
