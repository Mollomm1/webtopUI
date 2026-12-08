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
