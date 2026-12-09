# webtopUI Roadmap

The design and the Kasm feature-parity matrix are in [docs/PLAN.md](docs/PLAN.md).
Effort estimates are rough, for **one full-time developer**. Re-estimate after Phase 0.

Fixed decisions (PLAN §9): Go + React/TS + PostgreSQL. v0.1 targets a single
homelab host. Per-session subdomains (wildcard DNS and TLS) are the default.
No SealSkin integration. WTFPL license. **Plain Docker only, no Kubernetes.**

| Phase | Version | Theme | Rough effort |
|---|---|---|---|
| 0 | — | Spikes, decisions, scaffolding | 2–3 wks |
| 1 | v0.1 | **Single-host MVP**: launch webtops from a dashboard, securely | 6–8 wks |
| 2 | v0.2–0.3 | **Teams**: SSO/2FA, group policies, sharing, API, GPU | 8–10 wks |
| 3 | v0.4 | **Security & compliance**: filtering, egress, recording, SIEM | 6–8 wks |
| 4 | v0.5–0.6 | **Scale-out**: agents, zones, scheduler, staging, roaming profiles | 8–10 wks |
| 5 | v0.7–1.0 | **Ecosystem**: casting, RDP/VNC/SSH, extension, Kasm migration, hardening | 8–10 wks |

---

## Phase 0: Spikes & foundations

**Goal:** settle the unknowns in PLAN §7 before committing to the design.

- [x] Decide stack, v0.1 target, session-origin model, license, runtime (PLAN §9, decided 2026-12-08)
- [x] **S1** Go reverse-proxy PoC: webtop behind subdomain and `SUBFOLDER` routing, injected basic auth, WSS, audio, mic, gamepad over HTTPS ([result](docs/spikes/s1-proxy.md); mic and gamepad with real devices still to be tried by hand)
- [x] **S2** Selkies secure mode PoC: `SELKIES_MASTER_TOKEN`, `POST /api/tokens`, viewer/controller roles, revoke ([result](docs/spikes/s2-secure-mode.md), done in Phase 2; `TestSecureMode` integration test)
- [x] **S3** Policy matrix: verify every DLP env var and `|locked` on webtop flavors and top LSIO app images; record results as test fixtures ([result](docs/spikes/s3-policy-matrix.md): 6 images, fixtures in `test/integration/testdata`)
- [x] **S4** Lifecycle bench: cold/warm start times, readiness signal, pause/unpause and stop/start reconnect behavior ([result](docs/spikes/s4-lifecycle.md); pause and stop/start measured in Phase 2)
- [x] **S5** Recording PoC ([result](docs/spikes/s5-recording.md), done in Phase 3: Selkies 2.3's own recorder through the computer-use API instead of `SELKIES_RECORDING_SOCKET` and ffmpeg; video only)
- [x] **S6** Input-idle detection approach ([result](docs/spikes/s6-idle.md), done in Phase 2: the gateway classifies client→server WebSocket messages)
- [ ] **S7** Serve a pinned Selkies web client from the gateway (container serves WS/API only) (deferred: only path routing needs it)
- [x] Repo scaffolding: Go module (`cmd/webtopui`, `cmd/webtopui-agent`), `web/` SPA, OpenAPI spec, Makefile, CI (lint, test, build, container image), pre-commit, `CONTRIBUTING.md`, `SECURITY.md` (`cmd/webtopui-agent` arrived with Phase 4)
- [x] ADRs written for each decision in `docs/adr/`

**Exit criteria:** every spike has a written result; PLAN.md updated; CI green on an empty skeleton.

---

## Phase 1 — v0.1 Single-host MVP

**Goal:** a homelab user runs `docker compose up`, creates users, and launches
isolated webtop sessions from a dashboard without exposing a single container port.

**Platform**
- [x] Manager binary with embedded SPA, Postgres, migrations, config file and env
- [x] Local Docker runtime driver (create/start/stop/remove, labels, reconcile on boot)
- [x] Gateway: HTTPS (built-in ACME or behind an external proxy), session routing, per-session credential injection, WebSocket proxying, activity tracking
- [x] Internal session network with inter-container communication (ICC) disabled; never publish ports (one bridge network per session, [ADR 0006](docs/adr/0006-network-per-session.md))
- [x] Resource limits: CPU, memory, `shm_size`, `pids_limit`

**Identity**
- [x] Local users (argon2id), login/logout, password policy, lockout
- [x] Admin vs. user role; first-run admin bootstrap
- [x] Groups (basic) with workspace assignment

**Workspaces**
- [x] Built-in registry: webtop flavors and curated LSIO Selkies app images; install = pull with progress
- [x] Custom image workspaces; categories, thumbnails, descriptions
- [x] Image digest pinning and an "update available" indicator

**Sessions**
- [x] Launch → ready → connect (new tab or embedded view), delete
- [x] Resume existing session from dashboard (any device)
- [x] `max_sessions_per_user`, `session_time_limit`, keepalive expiration (delete)
- [x] Client language/timezone passthrough (`LC_ALL`, `TZ`)
- [x] Persistent profile per user and workspace (local volume), on/off per workspace

**Policies v1** (group-level, translated to Selkies env with `|locked`)
- [x] Clipboard up/down/seamless, uploads, downloads, printing
- [x] Audio, microphone, webcam, gamepad
- [x] Sudo / `HARDEN_DESKTOP` / kiosk toggles
- [x] Per-image compatibility warnings in the admin UI

**UI**
- [x] User dashboard: catalog, search, running sessions, launch/resume/delete
- [x] Admin console: users, groups, workspaces, live sessions (terminate)

**Release**
- [x] `docker-compose.yml`, install guide, upgrade notes, multi-arch images (amd64/arm64)

**Exit criteria:** E2E test (Playwright) covers login → launch → stream → policy lock visible → delete. Ten concurrent sessions on a reference host. No container port reachable from the LAN.
All three met on 2026-12-08; evidence in [docs/testing.md](docs/testing.md).

---

## Phase 2 — v0.2–0.3 Teams

**Goal:** good enough to replace Kasm for a small organization.

**Identity & access**
- [x] TOTP and WebAuthn 2FA; `require_2fa`, self-enrollment, admin reset (plus recovery codes; [ADR 0017](docs/adr/0017-api-keys-and-second-factors.md))
- [x] OIDC (with group-claim mapping and single logout), then SAML 2.0 and LDAP/AD ([ADR 0015](docs/adr/0015-external-identity-providers.md), [docs/sso.md](docs/sso.md))
- [x] Full group settings with priority-based resolution (PLAN §6.4)
- [x] RBAC: roles = permission sets bound to groups; granular admin permissions ([ADR 0013](docs/adr/0013-rbac-roles-bound-to-groups.md))
- [x] API keys (hashed, expiring, role-bound)

**Sessions**
- [x] Stop/start and pause/resume; keepalive expiration actions (delete/stop/pause)
- [x] Idle disconnect (based on the Phase 0 S6 result; [ADR 0016](docs/adr/0016-input-idle-detection-in-the-gateway.md))
- [x] **Session sharing** via secure mode: view-only and full-control links, per-user or link-based, revocable, expiring ([ADR 0014](docs/adr/0014-sharing-through-selkies-secure-mode.md))
- [x] Admin shadowing (view or take over any session) with audit trail
- [x] Session history and event timeline

**Workspaces**
- [x] Volume and file mappings with `{username}`/`{user_id}`/attribute templates (system/group/workspace/user)
- [x] Exec hooks (`first_launch`, `go`, `assign`), launch forms, admin run-config override (validated)
- [x] Link workspaces, session banner, hide-from-dashboard
- [x] Network selection / restrict-to-network
- [x] GPU on a single host: `/dev/dri` and NVIDIA, GPU choice per workspace, `DRINODE`/`DRI_NODE`, optional forced Wayland ([ADR 0012](docs/adr/0012-gpu-acceleration.md); a per-GPU session limit came with the Phase 4 scheduler)

**DLP & UX**
- [x] Per-session watermark (username, IP, time) via generated PNG
- [x] Streaming profiles (encoder, FPS and bitrate caps), multi-monitor toggle
- [x] Profile management: enforce / user opt-in / reset

**Platform**
- [x] Public REST API `/api/v1` (OpenAPI 3.1) + docs site (built-in reference at `/api-docs`; [docs/api.md](docs/api.md))
- [x] Audit log (our events and Selkies audit webhook), basic admin dashboard (active sessions, launches per day, top workspaces)
- [x] Branding: logo, colors, login notice, page title
- [x] PWA manifest

**Exit criteria:** OIDC-backed org of 50 users on one host. Sharing works across two users with revocation. API lets an external app launch and destroy sessions.
All three met on 2026-12-08; evidence in [docs/testing.md](docs/testing.md#phase-2-exit-criteria).

---

## Phase 3 — v0.4 Security & compliance

**Goal:** cover the features Kasm needs a license for (recording, web-filter
categorization), plus the controls security teams ask for.

- [x] **Web filtering**: policies (allow/deny lists, deny-by-default, safe search, categories via open lists, TLS-bypass list). Enforced by browser enterprise policies, a filtering egress proxy, and DNS ([ADR 0018](docs/adr/0018-egress-proxy-and-web-filtering.md); categories imported from UT1)
- [x] **Egress gateways**: per-session VPN/proxy via `gluetun`-style gateway containers; group-assigned or user-selectable ([ADR 0019](docs/adr/0019-egress-gateways.md); gluetun containers or an upstream proxy)
- [x] **Session recording**: recorder from the Selkies recording socket; S3-compatible upload with path templates; retention; audited playback and download ([ADR 0020](docs/adr/0020-session-recording.md); Selkies 2.3's own recorder driven through its computer-use API instead of the socket, per S5)
- [x] **SIEM forwarding**: syslog (RFC 5424), Splunk HEC, generic HTTP/webhook sinks ([ADR 0021](docs/adr/0021-siem-forwarding.md))
- [x] **Usage limits**: hours per day/week/month/total, per user or group ([ADR 0022](docs/adr/0022-usage-accounting-and-limits.md))
- [x] Reports: usage, concurrency, per-image, per-user; CSV export; Prometheus `/metrics` ([docs/api.md](docs/api.md#reports-metrics-and-recordings))
- [x] Optional runtimes per workspace: gVisor (`runsc`), Sysbox (for DinD) ([ADR 0023](docs/adr/0023-sandboxed-runtimes-and-commit.md))
- [x] Create image from session (`docker commit`, optional push) ([ADR 0023](docs/adr/0023-sandboxed-runtimes-and-commit.md))
- [x] Session thumbnails on dashboard
- [x] Threat model document; internal security review of the gateway ([threat model](docs/security/threat-model.md), [gateway review](docs/security/gateway-review.md))

**Exit criteria:** recorded session is downloadable and audited; filtered browser blocks a deny-listed and a categorized domain; all session traffic for a group exits through a VPN gateway.
All three met on 2026-12-09; evidence in [docs/testing.md](docs/testing.md#phase-3-exit-criteria).

---

## Phase 4 — v0.5–0.6 Scale-out

**Goal:** multiple Docker hosts behave like one pool.

- [x] `webtopui-agent`: join-token enrollment, mTLS, outbound gRPC, heartbeat with capacity and GPU inventory ([ADR 0024](docs/adr/0024-host-agents-tunnel-and-pki.md); an HTTP/2 tunnel over TLS 1.3 instead of gRPC, carrying a Docker API allow-list, heartbeats and relays)
- [x] Stream relay through agent tunnel (benchmark against a direct WireGuard mesh) (spike [S8](docs/spikes/s8-relay.md): +0.2 ms p50 over WireGuard, ~1 Gbit/s per connection)
- [x] Zones; user/group zone preference; gateway per zone ([ADR 0025](docs/adr/0025-scheduler-zones-and-zone-gateways.md); a zone gateway is a manager replica serving the zone's public URL and session domain)
- [x] Scheduler: label/GPU/image-cached filters; least-loaded or bin-pack scoring; drain mode ([ADR 0025](docs/adr/0025-scheduler-zones-and-zone-gateways.md); also runtime, sessions per GPU and CPU/memory overcommit)
- [x] Image pre-pull and pinned images per zone ([ADR 0025](docs/adr/0025-scheduler-zones-and-zone-gateways.md))
- [x] **Session staging**: pre-warmed pools per workspace and zone, with Kasm-equivalent compatibility rules ([ADR 0026](docs/adr/0026-session-staging.md))
- [x] **Roaming profiles**: S3-backed profile sync (stop → upload, start → restore) ([ADR 0027](docs/adr/0027-roaming-profiles-in-s3.md))
- [x] **Storage providers**: rclone-backed per-user mounts (S3, WebDAV/Nextcloud, Google Drive, OneDrive, Dropbox), with mapping limits and read-only option ([ADR 0028](docs/adr/0028-storage-providers-rclone-sidecars.md))
- [x] HA manager (multiple stateless replicas, leader election for reaper and scheduler) ([ADR 0029](docs/adr/0029-ha-manager-replicas-and-leader-election.md); Postgres advisory lock)
- [x] Autoscaling provider interface and first providers (Proxmox, Hetzner) ([ADR 0030](docs/adr/0030-autoscaling-providers.md))
- [x] Agent and system metrics in dashboard (Hosts pages and dashboard card; `webtopui_host_*` and `webtopui_replica_*` in Prometheus)

**Exit criteria:** 3-host cluster; killing one host leaves others serving; staged session connects in under 3 s; a user's profile follows them across hosts.
All four met on 2026-12-09; evidence in [docs/testing.md](docs/testing.md#phase-4-exit-criteria).

---

## Phase 5 — v0.7–1.0 Ecosystem & GA

- [ ] **Casting**: `/cast/<key>` links, anonymous users, rate limits, CAPTCHA, referrer restriction, valid-until, enforced client settings, dynamic `url` param
- [ ] **Server workspaces**: RDP/VNC/SSH through `guacd`, server pools, user–server assignment, RemoteApp
- [ ] Browser extension ("open in isolated browser") and one-time login links
- [ ] Kasm-compatible API shim (`/api/public/request_kasm`, …) and a **Kasm → webtopUI migration tool** (users, groups, workspaces, settings through Kasm's API)
- [ ] Optional KasmVNC-image workspace type (run existing `kasmweb/*` images)
- [ ] SCIM 2.0 provisioning
- [ ] i18n framework and first translations; accessibility pass
- [ ] External security audit; performance and soak tests; docs freeze
- [ ] **v1.0**: stable API (semver), documented upgrade path, migration guide

---

## Later / ideas backlog
- SQLite "lite mode" for tiny installs
- Mobile companion app / deep links
- AI agent sessions via Selkies Pelorus / Computer Use API (`/api/computer-use`)
- Scheduled sessions / classroom mode (pre-launch for a group at a set time)
- Per-session cost accounting for cloud autoscaled hosts
