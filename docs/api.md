# REST API

Everything the dashboard does goes through the public REST API under
`/api/v1`. The contract is [`api/openapi.yaml`](../api/openapi.yaml)
(OpenAPI 3.1), served by every install at:

- `/api/v1/openapi.yaml` and `/api/v1/openapi.json`;
- `/api-docs`: a browsable reference in the dashboard (user menu → *API*).

The TypeScript client of the SPA is generated from the same file, and CI
fails when they drift apart.

## Authentication

| Caller | How | Notes |
|---|---|---|
| Browser (the dashboard) | `webtopui_session` cookie from `POST /auth/login` | Every non-GET call needs `X-CSRF-Token` (from `/auth/me`) and a same-origin `Origin`. |
| External app | `Authorization: Bearer wtui_<id>_<secret>` | An API key. No CSRF. |

**API keys** are created in **Admin → API keys** (permission
`api_keys.manage`). Each key:

- has a name and a **role**, which decides what it may do;
- may have an expiry date;
- is shown once, and only its hash is stored;
- can be revoked at any time;
- has its calls audited as `api-key:<name>`.

Give each integration its own key and a role with only what it needs; for a
session broker that is `sessions.launch_for_user` (plus `sessions.view` to
list a user's sessions). You cannot create a key whose role has permissions
you do not hold.

Failed key attempts are rate-limited per client address (`429`).

## Permissions

Admin endpoints name their permission in the reference (`x-permission`). The
keys are listed by `GET /admin/permissions`. A user with the admin role holds
every permission. Others hold the union of the roles bound to their groups
([ADR 0013](adr/0013-rbac-roles-bound-to-groups.md)).

User endpoints (`/sessions`, `/catalog`, `/account/…`) act as the signed-in
user. With an API key they act for the user named by `user_id`.

## Errors

Errors are JSON:

```json
{ "error": "workspace_id: required", "code": "invalid", "fields": { "workspace_id": "required" } }
```

`code` is stable (`invalid`, `not_found`, `forbidden`, `rate_limited`,
`profile_in_use`, `max_sessions`, `wrong_state`, `mfa_required`,
`mfa_enroll_required`, `usage_limit`, …). `usage_limit` (403) on launch,
start or resume names the period that is used up and when it resets.
`GET /account/usage` shows a user's limits and use.
`fields` maps request fields to messages. A session the caller may not see
answers `404`, not `403`.

With several Docker hosts (0.6), two more codes matter to launchers:

- `no_host` (503) on launch: no host can take the session. For callers
  with `hosts.view` or `hosts.manage`, `rejections` lists each host's
  reason, when there are hosts at all; other callers get only the code and
  a plain message:

  ```json
  { "code": "no_host", "error": "no Docker host can run this session (gpu-1: draining)",
    "rejections": [ { "host_id": "h-…", "name": "gpu-1", "reason": "draining" } ] }
  ```

  Retry later, or fix the cause (a drained or full zone, a missing label,
  GPU or runtime).
- `host_offline` (503) on `POST /sessions/{id}/connect`, `stop`, `start`,
  `pause` and `resume`: the session's host is unreachable. `session_id`
  names the session. Nothing changed: the session is kept, and becomes
  usable again when the host reconnects. Deleting it still works.

## Example: an external app launches and destroys a session

This is the flow an LMS or help-desk tool uses. `$KEY` is an API key whose
role has `sessions.launch_for_user`.

```sh
BASE=https://webtop.example.com/api/v1
AUTH="Authorization: Bearer $KEY"

# 1. Find the user and the workspace.
USER_ID=$(curl -s -H "$AUTH" "$BASE/admin/users" | jq -r '.[] | select(.username=="alice") | .id')  # needs users.view
WS_ID=$(curl -s -H "$AUTH" "$BASE/admin/workspaces" | jq -r '.[] | select(.name=="Ubuntu XFCE") | .id')  # needs workspaces.view

# 2. Launch for Alice. Launch policies can be tightened per session.
SID=$(curl -s -H "$AUTH" -H 'Content-Type: application/json' \
  -d "{\"workspace_id\":\"$WS_ID\",\"user_id\":\"$USER_ID\",\"policy_overrides\":{\"session_time_limit\":3600}}" \
  "$BASE/sessions" | jq -r .id)                                                  # 202 Accepted

# 3. Wait until it is ready (requested → pulling → creating → starting → ready).
until [ "$(curl -s -H "$AUTH" "$BASE/sessions/$SID" | jq -r .state)" = ready ]; do sleep 2; done

# 4. Get a one-time link and send Alice's browser to it.
curl -s -H "$AUTH" -X POST "$BASE/sessions/$SID/connect" | jq -r .url

# 5. Destroy it when the lesson ends.
curl -s -H "$AUTH" -X DELETE "$BASE/sessions/$SID"                               # 202 Accepted
```

Notes:

- The session belongs to the user: it appears on their dashboard, counts
  toward their `max_sessions_per_user`, and they can reopen it later.
- `policy_overrides` accepts only settings marked as *launch* settings in
  `GET /admin/policy-definitions` (time limit, keepalive, idle disconnect,
  clipboard, transfers, …). They apply last, over system, group and
  workspace values, for that session only. That is why they need
  `sessions.launch_for_user`.
- The connect link is valid for a minute and for one browser. It opens the
  desktop on its own origin and sets a cookie for that session only.
- `zone_id` on `POST /sessions` picks a zone, but only for users whose
  policy has `zone_user_choice` (otherwise a `400` field error). The
  catalog's `zone_choice` says whether the user may, and `GET /zones` lists
  the zones.
- `GET /sessions?user_id=…` lists a user's sessions (needs `sessions.view`).
  `GET /sessions/{id}/events` returns the session's timeline. Use
  `POST /sessions/{id}/stop`, `/start`, `/pause` and `/resume` to control
  its lifecycle.

## Sharing from an app

`POST /sessions/{id}/shares` with `{"mode":"view","username":"bob"}` shares
with a user. `{"mode":"control","link":true,"require_login":false}` creates a
guest link (returned once as `url`). Both are subject to the session's
sharing policy. `DELETE /sessions/{id}/shares/{share_id}` revokes a share and
disconnects its browsers immediately.

## Hosts, zones and scale-out

The endpoints behind **Admin → Hosts**, **Staging**, **Roaming profiles**
and **Storage** (0.6). Most answer `503 cluster_off` on a manager without
the cluster. Their bodies are in the reference.

| Endpoints | Permission | What |
|---|---|---|
| `GET /admin/cluster`, `PUT /admin/cluster/scheduler` | `hosts.view` / `hosts.manage` | Replicas, leader, CA fingerprint; scheduler `strategy` (`spread`, `binpack`) and `ignore_image_cache`. |
| `GET /admin/hosts`, `GET`, `PATCH`, `DELETE /admin/hosts/{id}`, `POST /admin/hosts/{id}/revoke` | `hosts.view` / `hosts.manage` | Hosts with their stats. `PATCH` sets `name`, `zone_id`, `state` (`active`, `draining`, `disabled`), `labels`, `max_sessions`, `cpu_overcommit`, `memory_overcommit`, `sessions_per_gpu`. `DELETE` needs a revoked or disconnected agent host without sessions (`409 host_connected`, `409 host_in_use`). The built-in host `local` can be deleted only once it is offline, that is when no replica runs with `WEBTOPUI_LOCAL_DOCKER` on (`400 local_host` before that). |
| `GET /admin/hosts/{id}/metrics?hours=24` | `hosts.view` | Per-minute samples of CPU, memory, disk and sessions (1–168 hours; kept 7 days). |
| `GET`, `POST /admin/join-tokens`, `DELETE /admin/join-tokens/{id}` | `hosts.manage` | `POST` takes `description`, `zone_id`, `labels`, `uses` (1–1000; omit for unlimited) and `expires_in_hours` (1–8760, default 24). The response holds the `token` and a ready `command` once. |
| `GET /admin/zones`, `POST`, `PATCH`, `DELETE /admin/zones/{id}` | `hosts.view` (or `settings.view`, `groups.view`) / `hosts.manage` | Zones with `public_url`, `session_domain`, `image_prepull` and `workspace_ids`. The default zone and zones in use cannot be deleted (`409 default_zone`, `409 zone_in_use`). |
| `GET /zones` | signed in | Zones a user may choose. |
| `GET`, `POST /admin/staging`, `PATCH`, `DELETE /admin/staging/{id}` | `workspaces.view` or `hosts.view` / `workspaces.manage` | Staging pools: `workspace_id`, `zone_id` (null = any), `sessions` (0–500), `max_age_seconds` (0 or ≥ 300), `language`, `timezone`, `enabled`; with the pool's counts and last error. |
| `GET`, `PUT /admin/profile-storage`, `POST /admin/profile-storage/test` | `settings.view` / `settings.manage` | The roaming profile bucket. The secret is write-only. |
| `/admin/storage/kinds`, `/admin/storage/providers`, `/admin/storage/mappings`, `POST /admin/storage/mappings/{id}/connect` | `storage.manage` (reads also `settings.view`) | Storage providers and mappings. `connect` returns an OAuth `auth_url`; secrets are write-only (`secrets_set` lists the ones stored). |
| `GET`, `POST /account/storage`, `PATCH`, `DELETE /account/storage/{id}`, `POST /account/storage/{id}/connect` | signed in, policy `storage_user_mappings` | A user's own storage mappings (`409 limit_reached` above `storage_max_user_mappings`). |
| `GET /storage/oauth/callback` | the user who started the flow | OAuth redirect target; registered with the provider as `<public URL>/api/v1/storage/oauth/callback`. |
| `/admin/autoscale/kinds`, `/admin/autoscale/providers`, `/admin/autoscale/configs`, `GET /admin/autoscale/configs/{id}/preview`, `GET /admin/autoscale/proxmox-template.sh` | `hosts.view` / `hosts.manage` (preview: `hosts.manage`) | Autoscaling providers (Hetzner, Proxmox) and per-zone configs; `preview` shows the current decision without acting. A provider used by a config cannot be deleted (`409 provider_in_use`). `proxmox-template.sh` is the script that prepares a Proxmox VM template. |

Session objects carry `host_id` and `zone_id` when an admin reads them
(not for their owner). Workspaces have `host_labels` and `profile_storage` (`host`, `s3`).
Agents use a separate endpoint (`/agent/v1/…` on port 8444) with client
certificates; it is not part of this API.

## Reports, metrics and recordings

- **Reports**: `GET /admin/reports/usage?group_by=user|workspace|image|group|day&from=…&to=…`
  and `GET /admin/reports/concurrency?bucket=hour|day` (need `reports.view`).
  Add `format=csv` for a CSV file. Times are RFC 3339. The period defaults
  to the last 30 days, and is at most 400 days.
- **Prometheus**: `GET /metrics` (on the dashboard origin, not under
  `/api/v1`) with `Authorization: Bearer <WEBTOPUI_METRICS_TOKEN>`, or an
  API key whose role has `metrics.view` (the built-in *Monitoring* role).
  Since 0.6 it adds, per Docker host (labels `host`, `host_id`, `zone`):
  `webtopui_host_up`, `webtopui_host_state` (label `state`),
  `webtopui_host_cpu_usage_ratio`, `webtopui_host_memory_used_bytes`,
  `webtopui_host_memory_total_bytes`, `webtopui_host_disk_used_bytes`,
  `webtopui_host_disk_total_bytes`, `webtopui_host_sessions` (staged
  sessions included) and `webtopui_host_gpus`; per replica,
  `webtopui_replica_leader` (labels `replica`, `hostname`, `version`; 1 for
  the leader) and `webtopui_replica_is_leader` (the scraped replica).
  `webtopui_sessions` gains the states `staging` and `staged`. Every
  replica exports the cluster-wide gauges, so scrape one replica through
  the load balancer, or deduplicate.
- **Recordings**: `GET /admin/recordings` lists segments (filters:
  `session_id`, `user_id`, `status`, `q`, `from`, `to`). To fetch the
  video:
  1. `POST /admin/recordings/{id}/play` (`recordings.view`) or `/download`
     (`recordings.download`) returns a `url` valid for one hour, for the
     same caller only. The request is audited.
  2. `GET` that `url` with the same credentials (`Authorization: Bearer`
     for API keys). It supports `Range`.

  ```sh
  url=$(curl -s -X POST -H "Authorization: Bearer $KEY" "$BASE/api/v1/admin/recordings/$REC/download" | jq -r .url)
  curl -s -H "Authorization: Bearer $KEY" -o rec.mp4 "$BASE$url"
  ```
