-- +goose Up
-- Phase 3 (Security & compliance): web filtering, egress gateways, session
-- recording, SIEM forwarding, usage accounting and limits, per-workspace
-- runtimes.

-- ---- web filtering ----
create table web_filter_policies (
    id                 uuid primary key default gen_random_uuid(),
    name               text not null,
    description        text not null default '',
    -- allow: everything not denied is allowed; deny: only the allow list (deny by default).
    default_action     text not null default 'allow' check (default_action in ('allow', 'deny')),
    allow_domains      text[] not null default '{}',
    deny_domains       text[] not null default '{}',
    -- Blocked categories (web_categories.name).
    categories         text[] not null default '{}',
    safe_search        boolean not null default false,
    -- HTTPS inspection: decrypt with the egress CA, except tls_bypass_domains.
    inspect_tls        boolean not null default false,
    tls_bypass_domains text[] not null default '{}',
    -- Private address ranges (CIDRs) sessions may reach through the proxy.
    allowed_networks   text[] not null default '{}',
    log_allowed        boolean not null default false,
    block_message      text not null default '',
    created_at         timestamptz not null default now(),
    updated_at         timestamptz not null default now()
);
create unique index web_filter_policies_name_key on web_filter_policies (lower(name));

create table web_categories (
    name         text primary key,
    label        text not null default '',
    description  text not null default '',
    source       text not null default 'custom' check (source in ('list', 'custom')),
    domain_count integer not null default 0,
    updated_at   timestamptz not null default now()
);

create table web_category_domains (
    domain   text not null,
    category text not null references web_categories (name) on delete cascade on update cascade,
    primary key (domain, category)
);
create index web_category_domains_category_idx on web_category_domains (category);

-- ---- egress gateways ----
create table egress_gateways (
    id              uuid primary key default gen_random_uuid(),
    name            text not null,
    description     text not null default '',
    kind            text not null check (kind in ('gluetun', 'proxy')),
    enabled         boolean not null default true,
    user_selectable boolean not null default false,
    -- gluetun: {"image": "...", "env": {...}}; proxy: {"url": "http://host:port", "username": "..."}
    config          jsonb not null default '{}',
    -- gluetun: secret env (JSON object); proxy: the password. AES-GCM sealed.
    secret_enc      bytea,
    status          text not null default 'unknown',
    status_message  text not null default '',
    public_ip       text not null default '',
    checked_at      timestamptz,
    created_at      timestamptz not null default now(),
    updated_at      timestamptz not null default now()
);
create unique index egress_gateways_name_key on egress_gateways (lower(name));

-- Groups whose members may pick a user-selectable gateway at launch.
create table egress_gateway_groups (
    gateway_id uuid not null references egress_gateways (id) on delete cascade,
    group_id   uuid not null references groups (id) on delete cascade,
    primary key (gateway_id, group_id)
);

-- ---- workspaces: OCI runtime ----
alter table workspaces
    -- '' = Docker's default runtime; otherwise a runtime registered with Docker (runsc, sysbox-runc, ...).
    add column runtime          text not null default '',
    add column docker_in_docker boolean not null default false;

-- ---- sessions ----
alter table sessions
    add column runtime           text not null default '',
    add column web_filter_id     uuid,
    add column egress_gateway_id uuid,
    add column recording         boolean not null default false,
    -- Usage pool the session counts against: '' (the user) or a group id.
    add column usage_pool        text not null default '';

-- ---- session recording ----
create table session_recordings (
    id             uuid primary key default gen_random_uuid(),
    session_id     text not null references sessions (id) on delete cascade,
    user_id        uuid references users (id) on delete set null,
    username       text not null default '',
    workspace_name text not null default '',
    seq            integer not null,
    status         text not null default 'recording'
                   check (status in ('recording', 'processing', 'available', 'failed', 'deleted')),
    storage        text not null default 'local' check (storage in ('local', 's3')),
    object_key     text not null default '',
    started_at     timestamptz not null default now(),
    ended_at       timestamptz,
    duration_ms    bigint not null default 0,
    frames         bigint not null default 0,
    size_bytes     bigint not null default 0,
    width          integer not null default 0,
    height         integer not null default 0,
    error          text not null default '',
    expires_at     timestamptz,
    deleted_at     timestamptz,
    unique (session_id, seq)
);
create index session_recordings_started_idx on session_recordings (started_at desc);
create index session_recordings_user_idx on session_recordings (user_id, started_at desc);
create index session_recordings_expiry_idx on session_recordings (expires_at) where status = 'available';

-- ---- usage accounting ----
-- One row per span a session spent running (ready); paused and stopped time
-- does not count.
create table session_usage (
    id             bigserial primary key,
    session_id     text not null references sessions (id) on delete cascade,
    user_id        uuid not null references users (id) on delete cascade,
    workspace_id   uuid references workspaces (id) on delete set null,
    workspace_name text not null default '',
    image          text not null default '',
    started_at     timestamptz not null,
    ended_at       timestamptz
);
create index session_usage_user_idx on session_usage (user_id, started_at);
create index session_usage_time_idx on session_usage (started_at);
create index session_usage_end_idx on session_usage (ended_at);
create unique index session_usage_open_idx on session_usage (session_id) where ended_at is null;

-- History before v0.4: one span per session from ready to end (pauses and
-- stops are not known), so reports and limits have a starting point.
insert into session_usage (session_id, user_id, workspace_id, workspace_name, image, started_at, ended_at)
select id, user_id, workspace_id, workspace_name, image, ready_at,
       case when state = 'ready' then null else coalesce(ended_at, paused_at, stopped_at, ready_at) end
from sessions where ready_at is not null;

-- ---- SIEM forwarding ----
create table siem_sinks (
    id                     uuid primary key default gen_random_uuid(),
    name                   text not null,
    kind                   text not null check (kind in ('syslog', 'splunk_hec', 'http')),
    enabled                boolean not null default true,
    config                 jsonb not null default '{}',
    -- Splunk token, HTTP header values or HMAC secret. AES-GCM sealed.
    secret_enc             bytea,
    include_session_events boolean not null default true,
    -- Forwarding position: the last audit_log.id and session_events.id sent.
    audit_cursor           bigint not null default 0,
    event_cursor           bigint not null default 0,
    sent_total             bigint not null default 0,
    last_success_at        timestamptz,
    last_error             text not null default '',
    last_error_at          timestamptz,
    created_at             timestamptz not null default now(),
    updated_at             timestamptz not null default now()
);
create unique index siem_sinks_name_key on siem_sinks (lower(name));

-- ---- built-in roles ----
update roles set permissions = array(select distinct unnest(permissions ||
        '{reports.view,recordings.view,recordings.download}'::text[]) order by 1)
    where is_system and name = 'Auditor';
insert into roles (name, description, permissions, is_system) values
    ('Monitoring', 'For API keys of monitoring systems: scrape the Prometheus /metrics endpoint.', '{metrics.view}', true)
    on conflict do nothing;

-- +goose Down
delete from roles where is_system and name = 'Monitoring';
update roles set permissions = array(select unnest(permissions) except
        select unnest('{reports.view,recordings.view,recordings.download}'::text[]))
    where is_system and name = 'Auditor';
drop table siem_sinks;
drop table session_usage;
drop table session_recordings;
alter table sessions
    drop column usage_pool, drop column recording, drop column egress_gateway_id, drop column web_filter_id,
    drop column runtime;
alter table workspaces drop column docker_in_docker, drop column runtime;
drop table egress_gateway_groups;
drop table egress_gateways;
drop table web_category_domains;
drop table web_categories;
drop table web_filter_policies;
