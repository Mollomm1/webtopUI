-- +goose Up
-- Phase 2 (Teams): SSO, 2FA, RBAC, API keys, session lifecycle and sharing,
-- workspace extensions, mappings, branding.

-- ---- identity providers ----
create table auth_providers (
    id                uuid primary key default gen_random_uuid(),
    kind              text not null check (kind in ('oidc', 'saml', 'ldap')),
    name              text not null,
    slug              text not null,
    enabled           boolean not null default true,
    auto_create_users boolean not null default true,
    config            jsonb not null default '{}',
    -- OIDC client secret, LDAP bind password or SAML SP private key, AES-GCM sealed.
    secret_enc        bytea,
    created_at        timestamptz not null default now(),
    updated_at        timestamptz not null default now()
);
create unique index auth_providers_slug_key on auth_providers (lower(slug));

-- In-flight SSO logins (OIDC state, SAML request IDs), bound to the browser by a cookie.
create table auth_flows (
    id          text primary key,
    provider_id uuid references auth_providers (id) on delete cascade, -- null: a pending second-factor login
    data        jsonb not null default '{}',
    expires_at  timestamptz not null
);

-- ---- users ----
alter table users
    add column realm           text not null default 'local' check (realm in ('local', 'oidc', 'saml', 'ldap')),
    add column provider_id     uuid references auth_providers (id) on delete set null,
    add column external_id     text,
    add column attributes      jsonb not null default '{}',
    add column totp_secret_enc bytea,
    add column totp_last_step  bigint not null default 0;
create unique index users_external_key on users (provider_id, external_id) where external_id is not null;

create table webauthn_credentials (
    id            uuid primary key default gen_random_uuid(),
    user_id       uuid not null references users (id) on delete cascade,
    name          text not null default '',
    credential_id bytea not null unique,
    credential    jsonb not null,
    created_at    timestamptz not null default now(),
    last_used_at  timestamptz
);
create index webauthn_credentials_user_idx on webauthn_credentials (user_id);

create table recovery_codes (
    user_id   uuid not null references users (id) on delete cascade,
    code_hash bytea not null,
    primary key (user_id, code_hash)
);

alter table auth_sessions
    add column mfa_enroll_required boolean not null default false,
    add column provider_id         uuid references auth_providers (id) on delete cascade,
    add column sso_subject         text not null default '',
    add column sso_session         text not null default '',
    add column sso_name_id_format  text not null default '',
    add column id_token_enc        bytea;
create index auth_sessions_sso_idx on auth_sessions (provider_id, sso_subject) where provider_id is not null;

-- ---- groups, roles ----
alter table group_members add column source text not null default 'manual' check (source in ('manual', 'idp'));

create table group_mappings (
    group_id    uuid not null references groups (id) on delete cascade,
    provider_id uuid not null references auth_providers (id) on delete cascade,
    value       text not null,
    primary key (group_id, provider_id, value)
);

create table roles (
    id          uuid primary key default gen_random_uuid(),
    name        text not null,
    description text not null default '',
    permissions text[] not null default '{}',
    is_system   boolean not null default false,
    created_at  timestamptz not null default now(),
    updated_at  timestamptz not null default now()
);
create unique index roles_name_key on roles (lower(name));

create table group_roles (
    group_id uuid not null references groups (id) on delete cascade,
    role_id  uuid not null references roles (id) on delete cascade,
    primary key (group_id, role_id)
);
create index group_roles_role_idx on group_roles (role_id);

insert into roles (name, description, permissions, is_system) values
    ('Administrator', 'Everything, like a user with the admin role.', '{*}', true),
    ('Session operator', 'Watch, help with and manage running sessions.',
     '{sessions.view,sessions.manage,sessions.shadow,users.view,workspaces.view,dashboard.view}', true),
    ('Auditor', 'Read-only access to configuration, sessions and the audit log.',
     '{users.view,groups.view,workspaces.view,sessions.view,settings.view,audit.view,dashboard.view}', true),
    ('Integration', 'For API keys of external apps: launch, connect and destroy sessions for users.',
     '{sessions.view,sessions.manage,sessions.launch_for_user,users.view,workspaces.view}', true);

create table api_keys (
    id              uuid primary key default gen_random_uuid(),
    name            text not null,
    key_prefix      text not null,
    key_hash        bytea not null unique,
    role_id         uuid not null references roles (id) on delete restrict,
    created_by      uuid references users (id) on delete set null,
    created_by_name text not null default '',
    created_at      timestamptz not null default now(),
    expires_at      timestamptz,
    last_used_at    timestamptz,
    last_used_ip    text not null default '',
    revoked_at      timestamptz
);

-- ---- workspaces ----
alter table workspaces
    add column kind           text not null default 'container' check (kind in ('container', 'link')),
    add column link_url       text not null default '',
    add column hidden         boolean not null default false,
    add column banner         jsonb not null default '{}',
    add column profile_mode   text not null default 'off' check (profile_mode in ('off', 'enforced', 'opt_in')),
    add column exec_hooks     jsonb not null default '{}',
    add column launch_form    jsonb not null default '[]',
    add column run_override   jsonb not null default '{}',
    add column networks       text[] not null default '{}',
    add column network_choice text not null default 'all' check (network_choice in ('all', 'user'));
update workspaces set profile_mode = 'enforced' where persistent_profile;
alter table workspaces drop column persistent_profile;

-- ---- mappings (volumes and files, merged across scopes) ----
create table mappings (
    id         uuid primary key default gen_random_uuid(),
    scope      text not null check (scope in ('system', 'group', 'workspace', 'user')),
    scope_id   uuid,
    kind       text not null check (kind in ('volume', 'file')),
    name       text not null default '',
    enabled    boolean not null default true,
    config     jsonb not null default '{}',
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    check ((scope = 'system') = (scope_id is null))
);
create index mappings_scope_idx on mappings (scope, scope_id);

-- ---- sessions ----
alter table sessions drop constraint sessions_state_check;
alter table sessions add constraint sessions_state_check check (state in ('requested', 'pulling', 'creating',
    'starting', 'ready', 'stopping', 'stopped', 'paused', 'terminating', 'terminated', 'error'));
alter table sessions
    -- Selkies secure mode: the master token provisions the token table; the
    -- owner's own token. Both AES-GCM sealed. Null for pre-Phase-2 sessions.
    add column master_token_enc bytea,
    add column owner_token_enc  bytea,
    add column launch_ip        text not null default '',
    add column profile_volume   text not null default '',
    add column network          text,
    add column launch_values    jsonb not null default '{}',
    add column banner           jsonb not null default '{}',
    add column hooks_done       boolean not null default false,
    add column paused_at        timestamptz,
    add column stopped_at       timestamptz;
create index sessions_created_idx on sessions (created_at desc);

create table session_participants (
    id              uuid primary key default gen_random_uuid(),
    session_id      text not null references sessions (id) on delete cascade,
    kind            text not null check (kind in ('user', 'link', 'shadow')),
    mode            text not null check (mode in ('view', 'control')),
    user_id         uuid references users (id) on delete cascade,
    link_token_hash bytea unique,
    require_login   boolean not null default true,
    label           text not null default '',
    token_enc       bytea not null,
    created_by      uuid references users (id) on delete set null,
    created_by_name text not null default '',
    created_at      timestamptz not null default now(),
    expires_at      timestamptz,
    revoked_at      timestamptz,
    last_used_at    timestamptz
);
create index session_participants_session_idx on session_participants (session_id);
create index session_participants_user_idx on session_participants (user_id) where user_id is not null;

create table session_events (
    id         bigserial primary key,
    session_id text not null references sessions (id) on delete cascade,
    ts         timestamptz not null default now(),
    type       text not null,
    actor_id   uuid,
    actor_name text not null default '',
    data       jsonb not null default '{}'
);
create index session_events_session_idx on session_events (session_id, id);

-- ---- server configuration (branding etc.) ----
create table server_config (
    key        text primary key,
    value      jsonb not null,
    updated_at timestamptz not null default now()
);

create index audit_log_action_idx on audit_log (action, id desc);

-- +goose Down
drop index audit_log_action_idx;
drop table server_config;
drop table session_events;
drop table session_participants;
drop index sessions_created_idx;
alter table sessions
    drop column stopped_at, drop column paused_at, drop column hooks_done, drop column banner,
    drop column launch_values, drop column network, drop column profile_volume, drop column launch_ip,
    drop column owner_token_enc, drop column master_token_enc;
update sessions set state = 'terminated', ended_at = coalesce(ended_at, now())
    where state in ('stopping', 'stopped', 'paused');
alter table sessions drop constraint sessions_state_check;
alter table sessions add constraint sessions_state_check check (state in ('requested', 'pulling', 'creating',
    'starting', 'ready', 'terminating', 'terminated', 'error'));
drop table mappings;
alter table workspaces add column persistent_profile boolean not null default false;
update workspaces set persistent_profile = profile_mode <> 'off';
alter table workspaces
    drop column network_choice, drop column networks, drop column run_override, drop column launch_form,
    drop column exec_hooks, drop column profile_mode, drop column banner, drop column hidden,
    drop column link_url, drop column kind;
drop table api_keys;
drop table group_roles;
drop table roles;
drop table group_mappings;
alter table group_members drop column source;
drop index auth_sessions_sso_idx;
alter table auth_sessions
    drop column id_token_enc, drop column sso_name_id_format, drop column sso_session, drop column sso_subject,
    drop column provider_id, drop column mfa_enroll_required;
drop table recovery_codes;
drop table webauthn_credentials;
drop index users_external_key;
alter table users
    drop column totp_last_step, drop column totp_secret_enc, drop column attributes, drop column external_id,
    drop column provider_id, drop column realm;
drop table auth_flows;
drop table auth_providers;
