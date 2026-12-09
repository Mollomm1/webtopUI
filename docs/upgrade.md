# Upgrading webtopUI

## How upgrades work

- **Database migrations run automatically** when the manager starts. They
  only move forward; there is no automatic downgrade.
- **Running sessions survive a manager restart.** Session containers are
  independent of the manager. On start-up it reconciles: it re-joins session
  networks, refreshes container addresses, marks sessions whose container
  disappeared as failed, and removes containers and networks it no longer
  knows (only those labelled with its own `instance_id`). Open desktop streams
  drop while the manager restarts; reload the desktop (or use *Reconnect* in
  the embedded view) if it does not reconnect by itself. Desktop access links
  stay valid across restarts.
- **Session images are not touched.** Installed workspaces stay pinned to the
  digest they were installed with. The admin console shows *Update available*
  when the tag moved upstream; pulling it is an explicit admin action
  (**Workspaces → Re-pull**). New sessions use the new digest; running sessions
  keep theirs.

## Procedure

```sh
cd deploy
docker compose exec db pg_dump -U webtopui webtopui > backup-$(date +%F).sql   # 1. back up
git pull && make image          # 2. new image (or set WEBTOPUI_IMAGE to a released tag)
docker compose up -d            # 3. recreate the manager; migrations run on start
docker compose logs -f webtopui # 4. check start-up
```

To roll back, restore the database dump into a fresh `db` volume and start the
previous image: a newer schema is not guaranteed to work with an older manager.

PostgreSQL major upgrades (e.g. 18 → 19) follow the usual `pg_dump` / restore
path; the compose file pins a major version for that reason.

## Version notes

### 0.6.0

0.6 is the scale-out release (roadmap Phase 4, v0.5–0.6); the previous
release is 0.4.0. Migration `00005_scale_out` runs on start and needs no
action. It adds the cluster tables (CA, zones, hosts, join tokens,
replicas, staging, roaming profiles, storage, autoscaling) and creates the
zone `Default`. Existing sessions are placed on the host `local`.

- **A single host keeps working as before.** The manager registers its own
  Docker daemon as the host `local` in the zone `Default`, named after the
  manager's host name (`WEBTOPUI_LOCAL_HOST_NAME` to choose another). Every
  launch goes there until you add hosts. Running sessions keep running.
- **New listener for agents on port 8444** (`WEBTOPUI_CLUSTER_LISTEN`,
  mutual TLS). The compose file publishes it on `127.0.0.1` only; open it
  (`WEBTOPUI_AGENT_BIND`) when you add hosts. Set
  `WEBTOPUI_CLUSTER_LISTEN=` (empty) to turn agents off. A cluster CA is
  created in the database on first start, sealed with the secret key.
- **The secret key now also seals the cluster CA.** A manager started with
  another `WEBTOPUI_SECRET_KEY` (or without the old `secret.key`) refuses
  to start. Every replica must have the same key.
- **Persistent profiles stay where they are.** Existing profile volumes are
  adopted as profiles of the host `local` on their next launch. Workspaces
  keep `profile_storage: host`; switch a workspace to `s3` to make its
  profiles roam (each user stays on `local` until their first upload).
- **Built-in roles**: *Auditor* and *Session operator* gain `hosts.view`.
  New permissions `hosts.manage` and `storage.manage` go to no role but the
  admin role; add them to custom roles as needed.
- **New policy keys** with defaults that change nothing: `zone`,
  `zone_restrict`, `zone_user_choice`, `storage_mappings` (on, but no
  mappings exist yet), `storage_user_mappings`,
  `storage_max_user_mappings`, `storage_read_only`.
- **API changes**:
  - launches answer `503 no_host`, with each host's reason, when no host
    can take the session, and also when no Docker host is reachable;
  - `POST /sessions/{id}/connect` answers `503 host_offline` when the
    session's host is unreachable;
  - session objects read by admins carry `host_id` and `zone_id`;
    workspaces have `host_labels` and `profile_storage`;
  - `POST /sessions` accepts `zone_id` when the policy allows it.
- **Metrics**: `webtopui_host_*` and `webtopui_replica_*` are new;
  `webtopui_sessions` has the states `staging` and `staged`.
- **Connect links are stored in the database** (hashed, one minute, single
  use) instead of the manager's memory, so they work on any replica.
- **Agents and replicas run the same version.** The tunnel API is not
  versioned: upgrade agents (recreate their containers with the new image)
  together with the managers. Running sessions are not affected.

### 0.4.0

Migration `00004_security` runs on start and needs no action. It adds the
web filter, egress gateway, recording, usage and log forwarding tables. It
also seeds usage history with one span per existing session, from ready to
end; earlier pauses and stops are not known.

- **Two new listeners inside the manager container**: the filtering proxy
  (`:3128`) and DNS resolver (`:53`) for sessions with a web filter or an
  egress gateway. Session containers reach them over their private networks.
  Do not publish them. Set `WEBTOPUI_EGRESS_LISTEN=` (empty) to turn egress
  control off; sessions that need it then fail to launch.
- **The manager joins each session network at a fixed address**, the last
  usable one, e.g. `.14` in a /28. This keeps proxy and DNS settings valid
  across manager restarts. Networks joined by 0.3 keep their old address
  until the session ends.
- **Sessions started under 0.3 keep running** but have no thumbnails, cannot
  be recorded and are not egress-controlled. Relaunch them to get these.
  Usage limits apply to them from the upgrade on.
- **Usage limits stop sessions.** Once a limit is set (system, group or
  workspace), a session over it is stopped within a minute, and launches,
  starts and resumes answer `403 usage_limit`. No limit is set by default.
- **The gateway now refuses Selkies' computer-use and recording routes**
  (`/computer-use`, `/record_*`, `/api/recording`) with 403. Only the manager
  uses them, over the container's address.
- **`GET /metrics`** is new on the dashboard origin. It answers `401` unless
  the caller has `WEBTOPUI_METRICS_TOKEN` or the `metrics.view` permission.
- **Built-in roles**: *Auditor* gains `reports.view`, `recordings.view` and
  `recordings.download`. A new *Monitoring* role (`metrics.view`) is meant
  for API keys of monitoring systems. Custom roles get no new permissions;
  add them as needed.
- **VPN egress gateways** need `/dev/net/tun` on the Docker host. The
  manager starts gluetun containers with `NET_ADMIN`. See
  [install.md](install.md#egress-gateways-vpn).
- **Recordings** are stored on the data volume by default
  (`/data/recordings`). Plan disk space, or set an S3-compatible bucket in
  *Admin → Recordings → Storage* before turning recording on.

### 0.2.0

Migration `00003_teams` runs on start and needs no action.

- **Sessions started under 0.1 keep running but cannot be shared** (they
  have no Selkies tokens). They also do not get the watermark or idle
  disconnect. Relaunch them to get these.
- **A second browser joins instead of taking over.** Opening your session on
  another device used to take the stream from the first one. Now both stay
  connected (Selkies sharing mode, which secure mode needs).
- **`persistent_profile` on workspaces became `profile_mode`** (`off`,
  `enforced`, `opt_in`). Existing workspaces with profiles on become
  `enforced`. API clients that sent `persistent_profile` must send
  `profile_mode`.
- **Ended sessions stay readable by their owner** (`state: terminated`, with
  `end_reason`) instead of answering 404. They still leave `GET /sessions`.
- **New listener for desktop audit events** on port 8082 inside the manager
  (`webhook_listen`). Session containers reach it over their private
  networks. Do not publish it. Set `WEBTOPUI_WEBHOOK_LISTEN=` (empty) to turn
  desktop events off.
- **Sharing is off by default.** Enable it per group or workspace
  (`sharing`, `sharing_links`, `sharing_guest_links`).
- **Logout** (`POST /auth/logout`) now answers `200` with `{redirect_url}`
  (the IdP's sign-out page for SSO users) instead of `204`.

### 0.1.0

First release. Nothing to migrate.

Requirements to note before installing:

- Docker Engine 28+ is recommended; see
  [install.md](install.md#docker-older-than-28).
- The compose file publishes the manager on all host addresses (IPv4 and IPv6)
  by default; set `WEBTOPUI_BIND` to restrict it.
