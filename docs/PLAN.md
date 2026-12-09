# webtopUI — Product & Technical Plan

> Goal: a self-hosted, open-source **Kasm Workspaces replacement** built on
> [linuxserver/docker-webtop](https://github.com/linuxserver/docker-webtop) and the
> other LinuxServer Selkies-based images. It gives users a browser dashboard of
> desktops and apps. Each session runs in its own disposable container. Admins
> get Kasm-style control over who can launch what, with which data-loss-prevention
> (DLP) rules, on which hosts.

Status: **draft v0.1** (2026-12-08). The delivery order is in [ROADMAP.md](../ROADMAP.md).
Phase 1 (v0.1, single-host MVP) is implemented; where the build differs from
this plan, the [ADRs](adr/README.md) and [spike results](spikes/README.md) say
so and take precedence.

---

## 1. Why this is feasible now

As of June 2025, all webtop images run on **Selkies** (`docker-baseimage-selkies`)
instead of KasmVNC. Since 4 Dec 2026, `latest` is Ubuntu with Selkies 2.3.0. Each
container already exposes nearly every per-session control Kasm offers, as
environment variables, and the user can be prevented from changing them:

| Kasm feature | What the webtop/Selkies container already offers |
|---|---|
| Clipboard up/down/seamless | `SELKIES_ENABLE_CLIPBOARD` = `true\|in\|out\|false`, `SELKIES_CLIPBOARD_SEAMLESS`, `SELKIES_ENABLE_BINARY_CLIPBOARD` |
| Uploads / downloads | `SELKIES_FILE_TRANSFERS` = `upload,download` / `none`, `SELKIES_FILE_TRANSFER_LIMIT_MBPS` |
| Printing (to PDF) | Built-in "Selkies" printer, `SELKIES_PRINTING_ENABLED`, `PAPERSIZE` |
| Audio / mic / webcam / gamepad | `SELKIES_AUDIO_ENABLED`, `SELKIES_MICROPHONE_ENABLED`, `SELKIES_WEBCAM_ENABLED`/`NO_WEBCAM`, `SELKIES_GAMEPAD_ENABLED`/`NO_GAMEPAD`, `*_ON_START` (`demand`) |
| Watermark | `WATERMARK_PNG` + `WATERMARK_LOCATION` (1–6, 6 = animated) |
| Session sharing (view-only / collaborate) | "Secure mode": `SELKIES_MASTER_TOKEN` + token table via `POST /api/tokens` or `SELKIES_TOKENS_FILE`; roles per token |
| Session recording | `SELKIES_RECORDING_SOCKET`: raw encoded stream tap (H.264/H.265 Annex B, AV1 OBU, VP8/9 IVF) |
| Audit logging | `SELKIES_AUDIT_WEBHOOK_URL` (+ `_TOKEN`): JSON event per clipboard/file/print/connect/disconnect/recording/… |
| Kiosk / hardened desktop | `HARDEN_DESKTOP`, `HARDEN_OPENBOX`, `DISABLE_SUDO`, `DISABLE_TERMINALS`, `DISABLE_OPEN_TOOLS`, `RESTART_APP`, `EXIT_ON_APP_CLOSE` |
| Streaming quality | `SELKIES_ENCODER`, `SELKIES_FRAMERATE` (ranges), CRF/bitrate, `SELKIES_MODE` (websockets/webrtc) |
| GPU acceleration | `/dev/dri` passthrough, NVIDIA runtime, `DRINODE`/`DRI_NODE`, `AUTO_GPU`, Wayland via `PIXELFLUX_WAYLAND` |
| Idle / connect hooks | `SELKIES_RUN_AFTER_CONNECT`, `SELKIES_RUN_AFTER_DISCONNECT` |
| Metrics | `SELKIES_ENABLE_METRICS_HTTP` → Prometheus at `/api/metrics` |
| Locking a setting | Append `\|locked` to a boolean, or give a list/range a single value; the client then shows no control for it |

**What is missing is everything around the container.** That means identity,
groups and policies, a catalog, the session lifecycle, routing and proxying,
persistence, multi-host scheduling, filtering and egress, recording storage,
reporting, and an admin UI. That is this project.

### Prior art to study (not copy)

- **SealSkin** (selkies-project/sealskin, linuxserver/docker-sealskin). LinuxServer's
  own multi-user launcher for these images. It offers OIDC/SAML, an app catalog,
  per-session isolated containers proxied only to their owner, collaboration rooms
  via secure mode, Docker/Podman/K8s backends, and clustering. The webtop README
  calls the image "fully compatible" with it. **Decision (2026-12-08): webtopUI is
  built independently. We do not integrate with, fork, or reuse SealSkin.** Its
  public docs are only a reference for how the images expect to be driven. We
  differentiate on **Kasm-grade administration**: group settings with inheritance,
  a DLP policy matrix, recording, web filtering, egress gateways, staging, casting,
  usage limits, a Kasm-compatible API, and migration from Kasm.
- **Kasm Workspaces** is the feature reference; §4 is the parity matrix.
- **Apache Guacamole** (`guacd`) is the likely engine for RDP/VNC/SSH "server" workspaces.
- **gluetun** is a VPN-client container and a candidate for egress gateways.

---

## 2. Goals & non-goals

### Goals
1. **Single-host homelab install in under 5 minutes** (`docker compose up`), that grows
   to multi-host without a rewrite.
2. **Feature parity with the Kasm features people actually use** (see §4),
   including the ones Kasm's docs say need a license (session recording, web-filter
   categorization).
3. **Secure by default**: containers are never exposed directly, each session gets its
   own credentials, sessions are isolated from each other on the network, and
   least-privilege policies are on by default.
4. **Policy as data**: every DLP/feature toggle is a typed setting resolved from
   system → group → workspace → launch, then turned into container env vars,
   mounts, and runtime options.
5. **API-first**: the UI uses the same public REST API that integrators use.
   It includes a Kasm-compatible endpoint shim to ease migration.

### Non-goals (for v1.0)
- Building our own streaming protocol or client. We use Selkies as shipped.
- Running Windows desktops in containers. Windows comes in through RDP "server"
  workspaces (Phase 5).
- Licensing or billing.
- Running stock Kasm (KasmVNC) images. This is a possible Phase 5 "compatibility
  workspace type", not core.
- **Kubernetes.** The only runtime is plain Docker (Docker Engine API), on one host
  first and on several hosts through agents later.

---

## 3. Personas & core user journeys

| Persona | Journeys |
|---|---|
| **End user** | Log in (SSO/2FA), see allowed workspaces, launch one, get a desktop in a browser tab in a few seconds, resume it later from another device, share it view-only with a colleague, upload and download files if policy allows. |
| **Admin** | Add a workspace from the registry (or a custom image), assign it to groups, set group policies (clipboard, transfers, time limits, …), watch live sessions, shadow or terminate a session, review audit logs and recordings, add hosts. |
| **Integrator** | Use an API key to request a session for a user and get back a launch URL, poll its status, keepalive, destroy it. Create cast links for anonymous or kiosk use. |

---

## 4. Kasm → webtopUI feature parity matrix

Priority: **M** = must for parity, **S** = should, **C** = could. Phase numbers refer to the [roadmap](../ROADMAP.md).

### 4.1 Workspaces (catalog)
| Kasm feature | Approach in webtopUI | Pri | Phase |
|---|---|---|---|
| Container workspaces (image, cores, memory, GPU count, shm) | Workspace = image + resource spec + policy overrides. Default `shm_size=1g`. | M | 1 |
| Workspace registry (one-click install) | Built-in registry JSON listing webtop flavors (`ubuntu-xfce`, `fedora-kde`, …) and the LSIO Selkies app images (browsers, office, dev tools). Supports third-party registry URLs. | M | 1 |
| Categories, thumbnails, descriptions, hide-from-dashboard | Catalog metadata | M | 1 |
| Docker Run Config Override (JSON) | Admin-only raw override merged on top of computed spec, validated against an allowlist | S | 2 |
| Docker Exec Config (`first_launch`, `go`, `assign`) | Exec hooks run by the manager at those lifecycle points | S | 2 |
| Launch Config (custom launch form) | JSON-schema form whose answers map to env vars and args | S | 2 |
| Volume mappings / file mappings with `{username}` templates | Templated mount specs at system, group, workspace, or user level. File mappings inject small files at start. | M | 2 |
| Link workspaces | Catalog entry that opens a URL | C | 2 |
| Server / server-pool workspaces (RDP/VNC/SSH, RemoteApp) | `guacd` connection proxy and `guacamole-common-js` client | C | 5 |
| Create image from session (`docker commit` + push) | Admin action: commit with the source image's config (session secrets blanked), clean injected files, optional push and a new disabled workspace ([ADR 0023](adr/0023-sandboxed-runtimes-and-commit.md)) | C | 3 (done) |
| Session banner | Banner text shown on the dashboard and session page | C | 2 |

### 4.2 Sessions
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Launch / connect / delete | Core lifecycle state machine (§6.3) | M | 1 |
| Stop / start (keep container fs) and pause / resume | `docker stop/start`, `docker pause/unpause` | M | 2 |
| Max sessions per user | Group setting | M | 1 |
| Session time limit, keepalive interval/expiration, expiration action (delete/stop/pause) | Manager reaper and gateway activity tracking | M | 1 (basic), 2 (actions) |
| Idle disconnect | The gateway classifies client input on the desktop WebSocket (spike S6, ADR 0016). | S | 2 |
| Session sharing (view-only / full control) | Selkies secure mode: the gateway mints per-participant tokens (`controller` / `viewer`) and can revoke them | M | 2 |
| Admin shadowing | Admin gets a viewer (or controller) token for any session | S | 2 |
| Session staging (pre-warmed pool) | Pools per workspace (and zone) built without a user; a launch takes one over when the container it would build has the same fingerprint. Same incompatibilities as Kasm: no persistent profile, per-user mounts, watermark or recording ([ADR 0026](adr/0026-session-staging.md)) | S | 4 (done) |
| Casting (`/cast/<key>`, anonymous, rate limit, captcha, referrer, valid-until) | Cast configs with anonymous ephemeral users | S | 5 |
| Session history | Sessions table and events | M | 2 |
| Thumbnails / screenshots | Selkies computer-use API screenshot (per-session token only the manager knows), downscaled and cached 20 s ([ADR 0020](adr/0020-session-recording.md)) | C | 3 (done) |
| Language / timezone from client | `LC_ALL`, `TZ` set from browser at launch | S | 1 |
| Multi-monitor | Selkies "Add Screen +" (`SELKIES_SECOND_SCREEN`); expose as policy | C | 2 |

### 4.3 Data-loss prevention & client features
All of these map to Selkies env vars with `|locked` (§6.5).

| Kasm group setting | Selkies mapping | Pri | Phase |
|---|---|---|---|
| `allow_kasm_clipboard_up` / `_down` | `SELKIES_ENABLE_CLIPBOARD` = `true`/`in`/`out`/`false` (+`\|locked`) | M | 1 |
| `allow_kasm_clipboard_seamless` | `SELKIES_CLIPBOARD_SEAMLESS` | S | 1 |
| `allow_kasm_uploads` / `_downloads` | `SELKIES_FILE_TRANSFERS` | M | 1 |
| `allow_kasm_printing` | `SELKIES_PRINTING_ENABLED` | M | 1 |
| `allow_kasm_audio` / `_microphone` / `_webcam` / `_gamepad` | `SELKIES_AUDIO_ENABLED`, `SELKIES_MICROPHONE_ENABLED`, `SELKIES_WEBCAM_ENABLED`, `SELKIES_GAMEPAD_ENABLED` | M | 1 |
| `allow_kasm_sharing` | `SELKIES_ENABLE_SHARING` off unless allowed; sharing only through our token flow | M | 2 |
| Watermark (Kasm: RDP only) | Per-session PNG rendered by the manager (username, IP, timestamp), mounted read-only, `WATERMARK_PNG` and `WATERMARK_LOCATION` | S | 2 |
| Sudo / terminal / hardening (no Kasm equivalent) | `DISABLE_SUDO`, `HARDEN_DESKTOP`, … as policy toggles | M | 1 |
| Streaming quality limits (`lock_sharing_video_mode`, quality settings) | "Streaming profile": `SELKIES_ENCODER`, `SELKIES_FRAMERATE` ranges, bitrate caps | S | 2 |
| Smart card / RDP drive redirection | Only applies to RDP workspaces | C | 5 |

### 4.4 Identity & access
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Local users, password policy, lockout | Built-in (argon2id) | M | 1 |
| Groups with priority-ordered settings, `auto_add_local_user` | Groups and typed settings (§6.4) | M | 1 (basic), 2 (full) |
| ~120 granular admin permissions | RBAC: roles = permission sets assigned to groups | M | 2 |
| TOTP (soft/hard), WebAuthn, `require_2fa`, self-enrollment | `pquerna/otp`, `go-webauthn` | M | 2 |
| OIDC (incl. SLO), SAML 2.0, LDAP/AD (+ group mapping) | `coreos/go-oidc`, `crewjam/saml`, `go-ldap`; IdP-group to group mappings re-evaluated at each login | M (OIDC), S (SAML, LDAP) | 2 |
| AD sync / user provisioning | SCIM 2.0 endpoint instead of Kasm's AD write-back | C | 5 |
| API keys (with expiry and permissions) | Hashed keys bound to a role | M | 2 |
| Custom user attributes, SSH key injection, `expose_user_environment_vars` | User attributes as template variables. `WEBTOPUI_USER` env. Authorized-keys file mapping. | C | 2 |

### 4.5 Infrastructure & scale
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Agents (Docker hosts) | `webtopui-agent` (the manager image) per host dials every manager replica over mutual TLS (NAT-friendly), enrolled with a join token; the manager drives Docker through a filtered Engine API in an HTTP/2 tunnel, and the agent relays streams, proxy, DNS and webhooks ([ADR 0024](adr/0024-host-agents-tunnel-and-pki.md)) | M | 4 (done) |
| Zones / deployment zones / zone selection | Zone = set of hosts, optionally with its own public URL and session domain (zone gateway); zone preference by policy, by the user when allowed, or by the replica ([ADR 0025](adr/0025-scheduler-zones-and-zone-gateways.md)) | S | 4 (done) |
| Load balancing / placement | Scheduler: filter (state, zone, labels, GPU, runtime, capacity, overcommit) then rank (zone, image present, least-loaded or bin-pack) ([ADR 0025](adr/0025-scheduler-zones-and-zone-gateways.md)) | M | 4 (done) |
| Drain server | Host states `active`, `draining`, `disabled`; revoke and delete | M | 4 (done) |
| Image pre-pull | The leader pulls workspace images by digest on every host of a zone (`all`, `selected` or `none`) | S | 4 (done) |
| Autoscaling (AWS/Azure/GCP/DO/OCI/vSphere/Proxmox/…) | Provider interface. Hetzner Cloud and Proxmox VE built; cloud providers after ([ADR 0030](adr/0030-autoscaling-providers.md)). | C | 4 (Hetzner, Proxmox), 5 |
| Connection proxies | The gateway is the connection proxy. Add `guacd` for RDP/VNC/SSH. | M | 1 / 5 |
| GPU (count, DRI3/EGL, VAAPI/NVENC) | Per-host GPU inventory from the agent heartbeat; `/dev/dri/renderD*` and NVIDIA device allocation; `DRINODE`/`DRI_NODE`; sessions per GPU as a scheduling limit | S | 2 (single host), 4 (scheduled, done) |
| Kubernetes | Out of scope: Docker only (see §2) | — | — |
| HA manager | Stateless manager replicas plus Postgres; leader elected with an advisory lock; replicas talk over `LISTEN`/`NOTIFY` ([ADR 0029](adr/0029-ha-manager-replicas-and-leader-election.md)) | S | 4 (done) |

### 4.6 Storage & persistence
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Persistent profiles (volume path or S3) | Per user and workspace `/config` volume (local). S3 mode: a `tar.gz` uploaded on stop and end, restored before start on another host; the volume on the last host is a cache ([ADR 0027](adr/0027-roaming-profiles-in-s3.md)). | M (local) | 1 (local), 4 (S3, done) |
| Enforce workspace persistent profile / user opt-in / reset profile | Settings and a "reset profile" action | S | 2 |
| Storage providers (cloud drives) | An rclone sidecar per mapping on the session's host (S3, WebDAV, Nextcloud, Google Drive, OneDrive, Dropbox), with sealed config and OAuth tokens, its FUSE mount propagated into the session. Avoids FUSE privileges in the desktop container ([ADR 0028](adr/0028-storage-providers-rclone-sidecars.md)). | S | 4 (done) |
| `allow_user_storage_mapping`, max mappings, read-only | Policy keys `storage_mappings`, `storage_user_mappings`, `storage_max_user_mappings`, `storage_read_only` | S | 4 (done) |

### 4.7 Network security
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Web filtering (allow/deny lists, deny-by-default, safe search, categories, SSL bypass) | Layered: (1) Chromium/Firefox enterprise policies (`URLBlocklist`/`URLAllowlist`, SafeSearch) written into the session; (2) a filtering forward proxy in the manager that filtered sessions must use, since their network is `--internal`; (3) the manager's DNS refuses denied names and forces safe-search hosts. Categories are imported from UT1. Optional TLS inspection with a per-install CA added to the session's trust store, with a bypass list ([ADR 0018](adr/0018-egress-proxy-and-web-filtering.md)). | S | 3 (done) |
| Egress gateways (VPN / proxy per session) | Sessions on an `--internal` network reach the outside only through the manager's proxy, which chains into the session's gateway: a supervised `gluetun` container (WireGuard/OpenVPN, health-checked, adopted on restart, no direct fallback) or an upstream HTTP/SOCKS proxy. Assigned per group, or offered for users to choose ([ADR 0019](adr/0019-egress-gateways.md)). | S | 3 (done) |
| Restrict to Docker network / allow network selection | Workspace network policy | S | 2 |
| Session-to-session isolation | Bridge network with inter-container communication (ICC) disabled, or one network per session. Never published on host ports. | M | 1 |

### 4.8 Observability, compliance, branding
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Session recording (Enterprise in Kasm) | Selkies 2.3's own recorder (fragmented MP4, video only) driven by the manager through the computer-use API (spike S5). Segments are copied out with the Docker archive API and stored on the data volume or S3-compatible storage with template paths and retention. Playback and downloads are audited ([ADR 0020](adr/0020-session-recording.md)). | S | 3 (done) |
| Logging / SIEM (syslog, Splunk HEC, HTTP) | Unified audit stream (our events and Selkies audit webhook) with pluggable sinks, delivered at least once from cursors ([ADR 0021](adr/0021-siem-forwarding.md)) | S | 3 (done) |
| Dashboard & reports (usage, top images, concurrent sessions) | Admin dashboard; usage (per user, workspace, image, group, day) and concurrency reports with CSV export; Prometheus `/metrics` | S | 2 (basic), 3 (done) |
| Usage limits (hours per day/week/month/total) | Running-time spans per session; limits per user or shared group pool; enforced at launch, start and resume, and by stopping sessions over the limit ([ADR 0022](adr/0022-usage-accounting-and-limits.md)) | S | 3 (done) |
| System metrics (agent CPU/mem/disk) | Agent heartbeat; per-minute history for 7 days; Prometheus `webtopui_host_*` and `webtopui_replica_*` | S | 4 (done) |
| Branding (logo, colors, login page, title, notice/banner) | Theme settings; `TITLE` env in sessions | S | 2 |
| Login notice, CAPTCHA, same-site cookie policy, session lifetime | Server settings | C | 2 |

### 4.9 Clients & integrations
| Kasm feature | Approach | Pri | Phase |
|---|---|---|---|
| Developer API (`request_kasm`, `get_kasm_status`, `destroy_kasm`, `keepalive`, `exec_command_kasm`, `get_kasms`, users/groups CRUD, …) | Native REST `/api/v1` (OpenAPI 3.1) plus an optional `/api/public/*` Kasm-compatible shim for the most-used calls | M (native), S (shim) | 2 / 5 |
| `get_login` (passwordless login URL) | One-time login links | C | 5 |
| Browser extension ("open link in isolated browser") | WebExtension that calls the launch API with `kasm_url`-style param | C | 5 |
| PWA install | Web manifest for dashboard and session pages | S | 2 |
| i18n (`default_ui_language`) | i18next; EN first | C | 5 |

---

## 5. Architecture

```
                         Browser (dashboard SPA + Selkies web client)
                                         │ HTTPS / WSS
                         ┌───────────────▼────────────────┐
                         │   Gateway (in manager binary)  │  TLS, authn, session routing,
                         │   - /            → SPA         │  per-session auth injection,
                         │   - /api/v1      → API         │  activity tracking, sharing tokens
                         │   - <sid>.desk.* → session WS  │
                         └──────┬──────────────────┬──────┘
                                │                  │ (via agent tunnel)
                  ┌─────────────▼──────┐   ┌───────▼────────────────────┐
                  │  Manager / API     │   │  Agent (per Docker host)   │
                  │  - users, groups,  │◄──┤  - filtered Docker API     │
                  │    policies, RBAC  │h2    - heartbeat, GPU inv.     │
                  │  - scheduler       │mTLS  - proxy/DNS/webhook relay │
                  │  - reaper, audit   │   │  - stream relay to gateway │
                  └─────────┬──────────┘   └───────┬────────────────────┘
                            │                      │
                     ┌──────▼─────┐        ┌───────▼──────────────────────────┐
                     │ PostgreSQL │        │ session containers               │
                     └────────────┘        │ lscr.io/linuxserver/webtop:*     │
                                           │ lscr.io/linuxserver/<app>:*      │
                                           │ internal network, port 3000 only │
                                           └──────────────────────────────────┘
```

### 5.1 Components
- **`webtopui` (manager + gateway)** is one Go binary. In Phase 1 it also drives the
  local Docker socket directly through an in-process "local agent".
  - REST API, auth, policy engine, scheduler, reaper (time limits, keepalive, usage),
    audit pipeline, embedded SPA.
  - Gateway: reverse proxy (HTTP and WebSocket) to session containers. Every
    session request is authorized against the user's session cookie, or a share
    token, and the session's ACL.
- **`webtopui-agent`** (Phase 4) is the same codebase and image, started as
  `webtopui agent`. It runs on each Docker host and connects outward to every
  manager replica (mutual TLS, enrolled with a join token). It reports stats,
  GPU inventory and image cache state, exposes a filtered Docker Engine API and
  TCP streams to sessions over a multiplexed tunnel, so the gateway never needs
  routable access to session networks, and relays the sessions' proxy, DNS and
  webhook traffic back to the manager ([ADR 0024](adr/0024-host-agents-tunnel-and-pki.md)).
- **PostgreSQL**: all state. Docker labels act as a second source of truth
  for reconciliation.
- **Frontend**: React + TypeScript + Vite SPA (user dashboard and admin console).
  It uses the generated OpenAPI client.

### 5.2 Stack (decided: see §9)
| Concern | Choice | Why |
|---|---|---|
| Backend | **Go** | Native Docker SDK, first-class reverse proxy and WebSocket support (`httputil.ReverseProxy`), single static binary for manager and agent, low memory per proxied stream |
| DB | **PostgreSQL** from day one (bundled in compose), `sqlc` + `goose` migrations | Avoids supporting two databases; HA-ready. SQLite "lite mode" can come later. |
| Frontend | React 19 + TS + Vite, TanStack Query/Router, shadcn/ui (Tailwind) | Mainstream, fast to build an admin console |
| API spec | OpenAPI 3.1 as the source of truth; generated TS client | Keeps UI and integrators on the same contract |
| Auth libs | `go-webauthn`, `pquerna/otp`, `coreos/go-oidc`, `crewjam/saml`, `go-ldap` | Mature, maintained |
| Agent RPC | gRPC + mTLS, agent dials out | Works through NAT/firewalls |
| Packaging | `docker compose` (manager + postgres) | Matches the LSIO audience; Docker-only by decision |

As built in v0.1:
- **Docker.** A small Engine API client instead of the Docker SDK
  ([ADR 0008](adr/0008-own-docker-api-client.md)).
- **SQL.** Hand-written SQL on `pgx` with `goose` migrations instead of `sqlc`
  ([ADR 0009](adr/0009-hand-written-sql-and-goose.md)).
- **UI components.** Tailwind with a few in-house components instead of
  shadcn/ui.

As built in v0.6:
- **Agent RPC.** HTTP/2 inside a TLS 1.3 connection the agent opens and
  upgrades (`webtopui-tunnel/1`), with the manager as the HTTP/2 client,
  instead of gRPC. The manager's existing Docker client and reverse proxy
  work through it unchanged
  ([ADR 0024](adr/0024-host-agents-tunnel-and-pki.md); relay cost:
  [spikes/s8-relay.md](spikes/s8-relay.md)).

### 5.3 Session routing (security-critical)
Session containers run code the user controls, often with sudo. A user who can
modify the Selkies web client inside their container could otherwise serve
JavaScript **on our origin**. So:

1. **Separate origin per session** (the default, decided 2026-12-08):
   `https://<session-id>.desk.example.com`. This needs a wildcard DNS record and a
   wildcard TLS certificate (ACME DNS-01). The dashboard origin's cookies never
   reach session origins. Each session origin gets its own short-lived cookie
   through a one-time token exchange.
2. **Path mode** for simple installs: `https://example.com/s/<session-id>/`, with
   `SUBFOLDER=/s/<session-id>/` set in the container. The UI flags this as
   "reduced isolation" when sudo is enabled.
3. **Trusted client assets** (spike S7): LinuxServer's docs say the web client can
   be served by the orchestrator, from the copy at `/usr/share/selkies/web` in each
   image, with the container answering only the session API/WebSocket. If confirmed, the gateway serves a pinned copy of the Selkies
   client and proxies only `/websocket` and the session API. That closes the
   injection vector even in path mode.

In all modes:
- The container listens on port **3000** (HTTP, "must be proxied") on an internal
  network only. Browser to gateway is HTTPS, which satisfies the
  WebCodecs secure-context requirement.
- Each session gets a random `CUSTOM_USER`/`PASSWORD`. **The gateway injects the
  `Authorization` header**, so users never see container credentials.
- `SELKIES_ALLOWED_ORIGINS` is pinned to the session origin, and
  `SELKIES_FRAME_ANCESTORS` to the dashboard origin if we embed the client in an
  iframe.
- Secure mode (`SELKIES_MASTER_TOKEN`) is enabled whenever sharing is allowed. The
  manager holds the master token and provisions or revokes per-participant tokens
  via `POST /api/tokens`.

### 5.4 Container hardening defaults
- No `--privileged`, no Docker socket, default seccomp/AppArmor. Optional `cap_drop`
  set per workspace.
- CPU (`NanoCPUs` or shares, matching Kasm's "quotas vs shares"), memory,
  `pids_limit`, `shm_size`, and optional storage quota.
- `DISABLE_SUDO=true` unless the workspace or group allows sudo.
- Optional runtimes per workspace: **gVisor (`runsc`)** for untrusted browsing,
  **Sysbox** for Docker-in-Docker without `--privileged`.
- Images pinned by digest once installed; updates are an explicit admin action.

---

## 6. Core design

### 6.1 Data model (initial)
```
users(id, username, email, realm[local|oidc|saml|ldap], password_hash, disabled, locked,
      totp_secret_enc, attributes jsonb, created_at, last_login_at)
webauthn_credentials(id, user_id, …)
groups(id, name, priority, description, auto_add_local_users, idp_mappings jsonb)
group_members(group_id, user_id, source[manual|idp])
roles(id, name, permissions text[])          group_roles(group_id, role_id)
settings(scope[system|group|workspace|cast], scope_id, key, value jsonb)   -- typed by registry
workspaces(id, name, kind[container|link|server|server_pool], image, image_digest, registry_id,
           cpu, memory_mb, shm_mb, gpu_count, runtime, run_override jsonb, exec_config jsonb,
           launch_form jsonb, categories text[], thumbnail_url, enabled, hidden)
workspace_access(workspace_id, group_id)
sessions(id, user_id, workspace_id, agent_id, container_id, state, origin_host,
         auth_secret_enc, master_token_enc, resolved_policy jsonb,
         created_at, started_at, last_activity_at, expires_at, ended_at, end_reason)
session_participants(session_id, user_id|null, role[controller|viewer|player], token_hash, revoked_at)
session_events(id, session_id, ts, type, data jsonb)       -- lifecycle + Selkies audit
profiles(id, user_id, workspace_id, backend[volume|s3], location, size_bytes, last_sync_at)
mappings(id, scope, scope_id, kind[volume|file|storage], spec jsonb)
api_keys(id, name, key_hash, role_id, expires_at, last_used_at)
auth_providers(id, kind[oidc|saml|ldap], config_enc jsonb, enabled)
hosts(id, kind[local|agent], zone_id, name, state[active|draining|disabled], labels, limits, status jsonb, version)  -- P4
zones(id, name, public_url, session_domain, image_prepull, is_default)                                -- P4
staging_configs, cast_configs, web_filter_policies, egress_gateways, recordings, usage_ledger         -- P3–5
audit_log(id, ts, actor, action, target, ip, data jsonb)
```

### 6.2 Container labels (for reconciliation)
`webtopui.managed=true`, `webtopui.session_id`, `webtopui.user_id`, `webtopui.workspace_id`,
`webtopui.policy_hash`. On startup and periodically, the manager or agent reconciles
Docker state against the DB. Orphans are adopted or removed. Missing containers are
marked `error`.

### 6.3 Session state machine
```
requested → scheduling → pulling → creating → starting → ready ⇄ (paused | stopped)
                                                     ↘ error            ↓
                                                              terminating → terminated
```
- **ready** means the HTTP probe on `:3000` succeeds through the internal network.
  S4 result: `GET /` (or the `SUBFOLDER`) with the session's credentials
  answering 200 is a reliable signal, about 4 s after start
  ([spikes/s4-lifecycle.md](spikes/s4-lifecycle.md)).
- Activity: the gateway updates `last_activity_at` while any stream WebSocket is
  open (debounced). `SELKIES_RUN_AFTER_DISCONNECT` can call back to the manager as a
  backup signal.
- The reaper enforces `session_time_limit`, `keepalive_expiration` (action:
  delete/stop/pause), `idle_disconnect`, and usage limits.
- As built: there is no separate `scheduling` state; the host is chosen while
  the session is `requested`. Staged sessions (Phase 4,
  [ADR 0026](adr/0026-session-staging.md)) are built without a user in
  `staging`, wait in `staged`, and continue at `starting` when a user claims
  one.

### 6.4 Policy resolution
- A **settings registry** in code declares every key: type, default, scope(s) where
  it may be set, UI metadata, and **translator** functions to env, mounts, or
  runtime options.
- Resolution order (last wins):
  `system default → groups (Kasm-compatible: setting from the user's highest-priority
  group that defines it) → workspace override → cast config / launch form (only for
  keys marked launch-overridable)`.
- Volume and file mappings are **merged** across groups, as in Kasm.
- The resolved policy is frozen into `sessions.resolved_policy` at launch (for audit
  and for staging compatibility checks), and its hash is stored as a label.

### 6.5 Policy → container translation (examples)
| Setting | Container output |
|---|---|
| `clipboard_up=true, clipboard_down=false` | `SELKIES_ENABLE_CLIPBOARD=in\|locked` (direction semantics checked in spike S3) |
| `uploads=true, downloads=false` | `SELKIES_FILE_TRANSFERS=upload` |
| `printing=false` | `SELKIES_PRINTING_ENABLED=false\|locked` |
| `microphone=demand` | `SELKIES_MICROPHONE_ENABLED=true\|locked`, `SELKIES_MICROPHONE_ON_START=demand` |
| `sudo=false` | `DISABLE_SUDO=true` |
| `kiosk=true` (app images) | `HARDEN_DESKTOP=true`, `HARDEN_OPENBOX=true`, `NO_DECOR=true`, `RESTART_APP=true` |
| `watermark=on` | render `/run/webtopui/wm.png` → `WATERMARK_PNG`, `WATERMARK_LOCATION=6` |
| `sharing=false` | `SELKIES_ENABLE_SHARING=false\|locked`, `SELKIES_ENABLE_SHARED=false\|locked` |
| `max_fps=30` | `SELKIES_FRAMERATE=8-30` |
| always | `SELKIES_UI_*` locks to hide Apps install and session-switch controls unless allowed. `SELKIES_AUDIT_WEBHOOK_URL=<manager>/internal/audit/<sid>`, `SELKIES_AUDIT_WEBHOOK_TOKEN=<per-session>` |

The table shows the original design. What v0.1 actually emits, verified per
image, is in [spikes/s3-policy-matrix.md](spikes/s3-policy-matrix.md) and
`internal/policy/translate.go`. Kiosk, for example, maps to `HARDEN_OPENBOX`
with a locked maximized window, not `HARDEN_DESKTOP`, and Selkies command
messages are off unless the app installer is allowed.

A **compatibility matrix** per image family records which settings each image
honors. Some hardening variables apply only to single-app images; full desktops
honor `HARDEN_DESKTOP` and the `SELKIES_*` locks. The admin UI warns when a policy
can't be enforced on the chosen image.

### 6.6 Public API sketch (`/api/v1`)
```
POST   /sessions                 {workspace_id, user_id?, launch_params?, url?}  → {id, state, launch_url}
GET    /sessions/{id}            → state, timings, resolved policy (admin)
POST   /sessions/{id}/keepalive
POST   /sessions/{id}/pause | /resume | /stop | /start
DELETE /sessions/{id}
POST   /sessions/{id}/exec       {cmd, env, workdir, user}           (admin)
POST   /sessions/{id}/share      {role, user_id?, expires_in} → {url}    DELETE /sessions/{id}/share/{pid}
GET    /sessions/{id}/events     (SSE)
GET|POST|PATCH|DELETE /users, /groups, /workspaces, /registries, /api-keys, /auth-providers, /settings
GET    /audit, /reports/usage, /metrics
```
The Kasm shim (`/api/public/request_kasm`, `get_kasm_status`, `destroy_kasm`, `keepalive`,
`get_kasms`, `exec_command_kasm`, user CRUD) translates to `/api/v1`.

---

## 7. Risks & open technical questions (→ Phase 0 spikes)

| # | Question / risk | Spike |
|---|---|---|
| S1 | Does Selkies behave behind our Go proxy with per-session subdomains and `SUBFOLDER`, including WebSocket, WebCodecs, audio, mic, and gamepad? | Proxy PoC |
| S2 | What is the secure-mode token wire format? Which endpoints and lifetime, does revocation work, and how are tokens carried (URL fragment)? Source: `docs.selkies.io/secure-mode` and the Selkies source. | Sharing PoC |
| S3 | Exact semantics of each policy env var and `\|locked`, per image (webtop flavors and top 10 app images). Clipboard `in`/`out` direction. `WATERMARK_LOCATION` range (docs conflict: 1–6 vs 0–6). | Policy matrix |
| S4 | Cold-start and warm-start times; reliable readiness signal; what happens to the stream across `pause/unpause` and `stop/start`? | Lifecycle bench |
| S5 | Recording: socket tap format, adding audio (the docs mention a built-in fMP4 recorder in the upstream operator API), CPU cost. Is the audit webhook payload schema stable? | Recording PoC |
| S6 | Idle detection by user input (not just open sockets): Selkies metrics, X11 `xprintidle` via exec, or a Selkies hook? | Idle PoC |
| S7 | Can the gateway serve a pinned Selkies web client while the container serves only WS and API? | Trusted-client PoC |
| R1 | Upstream churn: Selkies variables renamed between versions (e.g. legacy `SELKIES_CLIPBOARD_ENABLED`). | Pin image digests; translator tests per image version in CI |
| R2 | Resource cost: Selkies with software encoding is CPU-heavy. | Benchmark sessions per core; GPU encode path; document sizing |
| R3 | Multi-host stream relay adds latency. | Done as spike S8 in Phase 4: the agent tunnel adds about 0.2 ms at p50 over a WireGuard mesh ([spikes/s8-relay.md](spikes/s8-relay.md)) |

Results are in [spikes/README.md](spikes/README.md). S1 to S4 and S6 are
done (S2, the S4 lifecycle part and S6 in Phase 2). S5 and S7 are deferred to
the phases that need them (recording, path-mode hardening). S8, the relay
benchmark for R3, ran in Phase 4.

---

## 8. Quality bar
- **Tests**: unit tests for the policy translator (golden env outputs);
  integration tests that launch real webtop containers in CI (Docker-in-Docker
  runner) and assert locks via the client's settings schema; Playwright E2E for
  launch → connect → share → terminate.
- **Security**: threat model doc, gateway fuzzing, external review before 1.0,
  `SECURITY.md` with a disclosure process.
- **Ops**: structured logs, Prometheus metrics, `/healthz` `/readyz`, DB migration on
  start, zero-downtime manager upgrades from Phase 4.
- **Docs**: install, admin guide (mirrors Kasm's admin guide structure for easy
  migration), API reference generated from OpenAPI, "Kasm → webtopUI" migration guide.

---

## 9. Decisions (2026-12-08)
1. **Stack**: Go backend (manager, gateway, agent), React + TypeScript + Vite
   frontend, PostgreSQL (§5.2).
2. **v0.1 target**: a single-host homelab install. Multi-host arrives in Phase 4.
3. **Session origin model**: per-session subdomains are the secure default, which
   requires wildcard DNS and a wildcard TLS certificate. Path mode is a documented
   fallback with a reduced-isolation warning (§5.3).
4. **SealSkin**: not integrated, forked, or reused. webtopUI is independent.
5. **License**: keep the current license (WTFPL).
6. **Runtime**: plain Docker only. No Kubernetes backend or Helm chart.

Recorded as ADRs 0002–0005 in [docs/adr/](adr/README.md). Later
implementation decisions are ADRs 0006–0011.
