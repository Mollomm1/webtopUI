# 0028. Cloud storage in sessions: providers, mappings and rclone sidecars

Status: Accepted (2026-12-09)

## Context
Users keep their files in S3, WebDAV, Nextcloud, Google Drive, OneDrive or
Dropbox and want them inside the desktop. Volume and file mappings
(Phase 2) only cover what is on the Docker host. With several hosts, a
session's files cannot depend on one host's disk either.

Mounting remote storage needs FUSE, which needs `CAP_SYS_ADMIN` and
`/dev/fuse`. The desktop container must not get those. rclone supports
every backend above and mounts them with FUSE.

## Decision
- **Providers** (admin, `storage.manage`): a kind (`s3`, `webdav`,
  `nextcloud`, `gdrive`, `onedrive`, `dropbox`), its shared settings (an
  endpoint, OAuth client ID and secret), whether users may map it
  themselves (`user_mappable`), read-only, and a default target folder.
- **Mappings** add the per-user part (bucket and path, account,
  password, or an OAuth token) and a target folder in the desktop. A
  mapping applies to one user, a group or a workspace. Config values and
  targets may use the same templates as volume mappings (`{username}` and
  friends). The target must be absolute and not `/` or `/config`.
- **Secrets** are sealed with the secret key: provider secrets with AAD
  `storage-provider:<id>`, mapping secrets and tokens with
  `storage-mapping:<id>`. The API only says which secrets are set.
- **OAuth** (Google Drive, OneDrive, Dropbox) uses the authorization code
  flow with PKCE. `POST …/connect` returns the provider's URL. The state is
  32 random bytes, stored hashed with the sealed PKCE verifier, the user
  and a return path for 15 minutes. The callback
  (`/api/v1/storage/oauth/callback` on the public URL) must be completed by
  the same user; it stores the token (and, for OneDrive, the drive ID and
  type). A refresh token is required.
- **Users' own mappings** (Account → Storage) need the policy keys
  `storage_mappings` and `storage_user_mappings`, a `user_mappable`
  provider, and stay within `storage_max_user_mappings` (default 5).
- **Read-only** if the mapping, the provider or the policy
  (`storage_read_only`) says so. rclone enforces it (`--read-only`); a
  read-only bind would not cover a mount that propagates in later.
- **One rclone sidecar per mapping and session** (`rclone/rclone:1.76.0`)
  on the session's host:
  - it has `/dev/fuse`, `CAP_SYS_ADMIN` only, `apparmor=unconfined`,
    `no-new-privileges`, 256 MiB of memory and 256 PIDs;
  - it runs on Docker's default bridge, so rclone reaches the provider
    outside the session's egress rules and web filter;
  - it mounts the remote under `<storage root>/<session>/<mapping>` on the
    host, binding the parent with `rshared` propagation. The session binds
    that directory with `rslave` at the target;
  - writes are cached in the sidecar and uploaded 5 s after a file is
    closed;
  - the session container starts first, then the sidecars. A sidecar that
    fails is a `storage.mount_failed` event; a mapping that cannot be
    rendered is `storage.mapping_skipped`. The session starts either way.
- **Stop and end.** Sidecars stop with the session after rclone reports
  no pending uploads (waiting at most 2 minutes) and start again on
  resume. When the session ends, refreshed OAuth tokens are saved, the
  sidecars are removed and a cleanup container removes stale mount
  points.
- **The storage root** (`cluster.storage_root`, default
  `/run/webtopui/storage`) must be on a shared mount of the Docker host
  (`/`, `/run` or `/tmp` on systemd hosts). Agents use the same default.
- **Staging** (ADR 0026) is skipped for users with storage mappings for
  the workspace.

## Consequences
- The desktop container gains no privileges. The sidecar has
  `CAP_SYS_ADMIN` and no AppArmor profile, so a flaw in rclone's FUSE
  handling is a flaw on the host. The agent's Docker filter (ADR 0024)
  allows this only for containers labelled as storage sidecars.
- Storage traffic does not go through the egress proxy, so web filtering
  and egress gateways do not apply to it.
- Files written in the last seconds before a host dies may be lost; the
  2-minute wait covers normal stops.
- Each mapping costs a container per session (up to 256 MiB).
- OAuth apps must be registered by the admin with the provider, with
  `<public URL>/api/v1/storage/oauth/callback` as redirect URI
  (`GET /admin/storage/kinds` returns it). Zone gateways do not change it.
