-- +goose Up
create table users (
    id                   uuid primary key default gen_random_uuid(),
    username             text not null,
    display_name         text not null default '',
    email                text not null default '',
    role                 text not null default 'user' check (role in ('admin', 'user')),
    password_hash        text not null,
    disabled             boolean not null default false,
    must_change_password boolean not null default false,
    failed_logins        integer not null default 0,
    locked_until         timestamptz,
    created_at           timestamptz not null default now(),
    updated_at           timestamptz not null default now(),
    last_login_at        timestamptz
);
create unique index users_username_key on users (lower(username));

-- Dashboard logins. The cookie holds a random token; only its SHA-256 is stored.
create table auth_sessions (
    id           uuid primary key default gen_random_uuid(),
    user_id      uuid not null references users (id) on delete cascade,
    token_hash   bytea not null unique,
    csrf_token   text not null,
    ip           text not null default '',
    user_agent   text not null default '',
    created_at   timestamptz not null default now(),
    last_seen_at timestamptz not null default now(),
    expires_at   timestamptz not null
);
create index auth_sessions_user_idx on auth_sessions (user_id);

create table groups (
    id             uuid primary key default gen_random_uuid(),
    name           text not null,
    description    text not null default '',
    -- Lower number wins when two groups set the same policy (Kasm semantics).
    priority       integer not null default 100 check (priority between 1 and 1000),
    auto_add_users boolean not null default false,
    is_system      boolean not null default false,
    settings       jsonb not null default '{}',
    created_at     timestamptz not null default now(),
    updated_at     timestamptz not null default now()
);
create unique index groups_name_key on groups (lower(name));

create table group_members (
    group_id uuid not null references groups (id) on delete cascade,
    user_id  uuid not null references users (id) on delete cascade,
    primary key (group_id, user_id)
);
create index group_members_user_idx on group_members (user_id);

create table workspaces (
    id                 uuid primary key default gen_random_uuid(),
    name               text not null,
    description        text not null default '',
    image              text not null,
    image_digest       text,
    image_status       text not null default 'missing'
                       check (image_status in ('missing', 'pulling', 'ready', 'error')),
    image_error        text,
    pull_progress      jsonb,
    remote_digest      text,
    update_checked_at  timestamptz,
    registry_id        text,
    family             text not null default 'custom' check (family in ('webtop', 'app', 'custom')),
    categories         text[] not null default '{}',
    thumbnail_url      text not null default '',
    cpu_cores          numeric(6, 2) not null default 2,
    memory_mb          integer not null default 4096,
    shm_mb             integer not null default 1024,
    pids_limit         integer not null default 4096,
    persistent_profile boolean not null default false,
    enabled            boolean not null default true,
    settings           jsonb not null default '{}',
    created_at         timestamptz not null default now(),
    updated_at         timestamptz not null default now()
);

create table workspace_groups (
    workspace_id uuid not null references workspaces (id) on delete cascade,
    group_id     uuid not null references groups (id) on delete cascade,
    primary key (workspace_id, group_id)
);
create index workspace_groups_group_idx on workspace_groups (group_id);

-- System-level policy values (override built-in defaults).
create table system_settings (
    key        text primary key,
    value      jsonb not null,
    updated_at timestamptz not null default now()
);

create table sessions (
    id                 text primary key,
    user_id            uuid not null references users (id) on delete cascade,
    workspace_id       uuid references workspaces (id) on delete set null,
    workspace_name     text not null,
    thumbnail_url      text not null default '',
    state              text not null
                       check (state in ('requested', 'pulling', 'creating', 'starting', 'ready',
                                        'terminating', 'terminated', 'error')),
    error              text,
    image              text not null,
    container_id       text,
    network_id         text,
    container_ip       text,
    -- Per-session basic-auth credentials for the container, AES-GCM sealed.
    auth_user          text not null,
    auth_secret_enc    bytea not null,
    resolved_policy    jsonb not null,
    language           text not null default '',
    timezone           text not null default '',
    keepalive_seconds  integer not null default 0,
    time_limit_seconds integer not null default 0,
    created_at         timestamptz not null default now(),
    ready_at           timestamptz,
    last_activity_at   timestamptz not null default now(),
    ended_at           timestamptz,
    end_reason         text
);
create index sessions_user_active_idx on sessions (user_id) where state not in ('terminated');
create index sessions_active_idx on sessions (state) where state not in ('terminated');

create table audit_log (
    id         bigserial primary key,
    ts         timestamptz not null default now(),
    actor_id   uuid,
    actor_name text not null default '',
    action     text not null,
    target     text not null default '',
    ip         text not null default '',
    data       jsonb not null default '{}'
);
create index audit_log_ts_idx on audit_log (ts desc);

insert into groups (name, description, priority, auto_add_users, is_system)
values ('All Users', 'Every user is added to this group.', 1000, true, true);

-- +goose Down
drop table audit_log;
drop table sessions;
drop table system_settings;
drop table workspace_groups;
drop table workspaces;
drop table group_members;
drop table groups;
drop table auth_sessions;
drop table users;
