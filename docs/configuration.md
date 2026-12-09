# Configuration reference

The manager reads an optional YAML file (`-config`, or `WEBTOPUI_CONFIG`;
default `/etc/webtopui/config.yaml`, ignored when absent), then environment
variables, which win. Every variable also accepts a `_FILE` form
(`WEBTOPUI_DATABASE_URL_FILE=/run/secrets/db_url`) for Docker secrets.
Invalid settings stop the manager at start-up with a message naming the key.

Durations use Go syntax: `90s`, `15m`, `6h`, `168h`.

## Core

| YAML | Environment | Default | Description |
|---|---|---|---|
| `public_url` | `WEBTOPUI_PUBLIC_URL` | `http://localhost:8080` | The dashboard URL users type, scheme and host (and port) only. Must be `https://` unless TLS is `off`. |
| `listen` | `WEBTOPUI_LISTEN` | `:8080` | Address of the main listener (HTTPS unless TLS is `off`). |
| `database_url` | `WEBTOPUI_DATABASE_URL` | *(required)* | PostgreSQL URL. Migrations run automatically at start-up. |
| `data_dir` | `WEBTOPUI_DATA_DIR` | `/data` | Generated secret key, self-signed CA and certificates, ACME state. |
| `secret_key` | `WEBTOPUI_SECRET_KEY` | generated | At least 32 characters. Signs logins and desktop cookies and encrypts session credentials. Generated into `data_dir/secret.key` when empty; changing it signs everybody out and makes running sessions unreachable until relaunched. |
| `trusted_proxies` | `WEBTOPUI_TRUSTED_PROXIES` | *(none)* | Comma-separated CIDRs or IPs whose `X-Forwarded-For` is honored (login rate limits, audit log). |
| `webhook_listen` | `WEBTOPUI_WEBHOOK_LISTEN` | `:8082` | Plain-HTTP listener for the desktops' audit events (Selkies audit webhook: connects, clipboard and file transfers). Session containers reach it on their own network; each session has its own token. Never publish this port. Empty disables desktop audit events. Must not share a port with `listen` or `tls.http_listen`. |

## Routing

| YAML | Environment | Default | Description |
|---|---|---|---|
| `routing.mode` | `WEBTOPUI_ROUTING_MODE` | `subdomain` | `subdomain`: each session at `<id>.<session_domain>` (needs wildcard DNS and certificate). `path`: sessions at `/s/<id>/` on the dashboard origin, reduced isolation (see [install.md](install.md#path-routing-fallback)). |
| `routing.session_domain` | `WEBTOPUI_SESSION_DOMAIN` | public URL host | Parent domain of session origins. The public URL's port is reused. |

## TLS

| YAML | Environment | Default | Description |
|---|---|---|---|
| `tls.mode` | `WEBTOPUI_TLS_MODE` | `off` (compose: `selfsigned`) | `off`, `selfsigned`, `manual` or `acme`. |
| `tls.cert_file`, `tls.key_file` | `WEBTOPUI_TLS_CERT_FILE`, `WEBTOPUI_TLS_KEY_FILE` | | PEM files for `manual`; reloaded when they change. |
| `tls.http_listen` | `WEBTOPUI_TLS_HTTP_LISTEN` | *(off)* | Extra plain-HTTP listener that redirects to HTTPS and answers ACME HTTP-01. |
| `tls.acme.email` | `WEBTOPUI_ACME_EMAIL` | | ACME account contact. |
| `tls.acme.ca` | `WEBTOPUI_ACME_CA` | Let's Encrypt | ACME directory URL (e.g. the staging CA while testing). |
| `tls.acme.dns_provider` | `WEBTOPUI_ACME_DNS_PROVIDER` | | `cloudflare`. Required with subdomain routing (wildcard certificates need DNS-01). |
| `tls.acme.dns_api_token` | `WEBTOPUI_ACME_DNS_API_TOKEN` | | Cloudflare API token with *Zone → DNS → Edit*. |

## Docker

| YAML | Environment | Default | Description |
|---|---|---|---|
| `docker.host` | `WEBTOPUI_DOCKER_HOST` | `unix:///var/run/docker.sock` | Docker Engine API (`unix://` or `tcp://`). |
| `docker.session_network_pool` | `WEBTOPUI_SESSION_NETWORK_POOL` | `10.213.0.0/16` | IPv4 range carved into one bridge network per session. Pick a range unused on your LAN and by other Docker networks. |
| `docker.session_subnet_bits` | `WEBTOPUI_SESSION_SUBNET_BITS` | `28` | Prefix length of each session network (/28 → 4096 sessions in a /16). |
| `docker.self_container` | `WEBTOPUI_SELF_CONTAINER` | auto | The manager's container name or ID, so it can join session networks. Detected automatically; set it if detection fails. |
| `docker.instance_id` | `WEBTOPUI_INSTANCE_ID` | `default` | Label value separating installs that share a Docker host. Each install only reconciles and cleans up its own containers. |
| `docker.container_prefix` | `WEBTOPUI_CONTAINER_PREFIX` | `webtopui` | Names: `<prefix>-<session>`, `<prefix>-net-<session>`, `<prefix>-profile-<user>-<workspace>`. |
| `docker.image_check_interval` | `WEBTOPUI_IMAGE_CHECK_INTERVAL` | `6h` | How often installed images are compared with their registry digest to show *Update available*. `0` disables the checks. |
| `docker.bind_mount_roots` | `WEBTOPUI_BIND_MOUNT_ROOTS` | *(none)* | Comma-separated host directories that volume mappings may bind-mount from, e.g. `/srv/home` for a mapping `/srv/home/{username}` → `/config/Documents`. Paths are on the Docker host. Empty allows only named Docker volumes. |

## Egress control

Sessions with a web filter or an egress gateway get an internal Docker
network with no route out. Their only ways out are the manager's filtering
HTTP proxy and its DNS resolver, at the manager's address on that network.
See [ADR 0018](adr/0018-egress-proxy-and-web-filtering.md) and
[ADR 0019](adr/0019-egress-gateways.md).

| YAML | Environment | Default | Description |
|---|---|---|---|
| `egress.listen` | `WEBTOPUI_EGRESS_LISTEN` | `:3128` | Filtering HTTP/HTTPS proxy. Only addresses of registered session containers may use it. Never publish this port. Empty disables web filtering and egress gateways: sessions that need them fail to launch. |
| `egress.dns_listen` | `WEBTOPUI_EGRESS_DNS_LISTEN` | `:53` | Filtering DNS resolver (UDP and TCP) for those sessions. |
| `egress.allowed_networks` | `WEBTOPUI_EGRESS_ALLOWED_NETWORKS` | *(none)* | Comma-separated private CIDRs that every filtered session may reach through the proxy (intranet sites). Private (RFC 1918, CGNAT, ULA) and special-use (`198.18.0.0/15`, `192.0.0.0/24`) addresses are refused unless listed here or in a filter. Loopback, link-local, the session network pool and the manager's own Docker networks always are. |
| `egress.gluetun_image` | `WEBTOPUI_GLUETUN_IMAGE` | `qmcgaw/gluetun:v3.41.3` | Image of VPN gateway containers. |

- **DNS port**: binding port 53 needs root or `CAP_NET_BIND_SERVICE`. The
  manager image runs as root. Without the port, DNS filtering is off, the
  proxy still filters, and a warning is logged.
- **HTTPS inspection CA**: generated on first use in
  `<data_dir>/egress/ca.crt` and `ca.key` (0600). Sessions whose filter
  inspects HTTPS trust it automatically. Admins can download the
  certificate at `GET /api/v1/admin/egress/ca.crt`. Deleting the files
  makes a new CA, which only sessions launched afterwards trust.
- **Category imports** download the archive from the manager, through
  `HTTPS_PROXY` when set, and unpack it under `<data_dir>/egress`. A full
  UT1 import is about 5.8 million domains and 700 MB of database space,
  and needs about twice that while it replaces the previous import.

## Cluster (scale-out)

Settings of each manager replica for agents, zones and replicas. A single
manager needs none of them. See [install.md](install.md#multiple-hosts-scale-out).

| YAML | Environment | Default | Description |
|---|---|---|---|
| `cluster.agent_listen` | `WEBTOPUI_CLUSTER_LISTEN` | `:8444` | Mutual-TLS endpoint agents connect to (enrollment, heartbeats, tunnel, relays). Empty turns agents off. Must not share a port with another listener. |
| `cluster.agent_advertise` | `WEBTOPUI_CLUSTER_ADVERTISE` | public URL host + listen port | `host:port` agents dial to reach **this** replica. Join commands and autoscaled hosts get it, and agents learn every live replica's address from their heartbeat. Set it per replica. |
| `cluster.replica_id` | `WEBTOPUI_REPLICA_ID` | generated | Name of this replica (`a-z`, `0-9`, `-`, up to 32). When empty, `r-` plus 8 random characters is generated once and kept in `data_dir/replica_id`. |
| `cluster.zone` | `WEBTOPUI_ZONE` | *(none)* | Name or ID of the zone this replica prefers after the user's choice and the `zone` policy (ignored when that policy is strict). An unknown zone logs a warning and is ignored. |
| `cluster.local_docker` | `WEBTOPUI_LOCAL_DOCKER` | `true` | Run sessions on this replica's own Docker daemon, registered as the host `local`. Set `false` to run sessions only on agents; replicas on different machines must. Egress gateways (gluetun) need a replica with local Docker. |
| `cluster.local_host_name` | `WEBTOPUI_LOCAL_HOST_NAME` | manager's host name | Name of the host `local` in the console. Only used when the host is first registered. |
| `cluster.storage_root` | `WEBTOPUI_STORAGE_ROOT` | `/run/webtopui/storage` | Where cloud storage mounts appear on the local Docker host. Absolute, at least two levels deep, on a shared mount (`/`, `/run` and `/tmp` are on systemd hosts). |
| `cluster.agent_image` | `WEBTOPUI_AGENT_IMAGE` | `webtopui:latest` | Image that join commands and autoscaled hosts run the agent from. Every new host must be able to pull it, so push the manager image to a registry and name it here. |

All replicas of an installation share the database and must have the same
`secret_key`.

## Host agent

`webtopui-agent` is configured with environment variables only (no file,
no `_FILE` forms). Start it as `webtopui agent` from the manager image, or
as a binary named `webtopui-agent`; `-version` prints the version.
`-healthcheck` exits 0 when a heartbeat reached the manager in the last
2 minutes (the image's `HEALTHCHECK` uses it for agents too).

| Environment | Default | Description |
|---|---|---|
| `WEBTOPUI_AGENT_MANAGER` | *(required to enroll)* | `host:port` of a replica's agent endpoint. After enrolling, the agent connects to every replica the manager lists and falls back to this one. |
| `WEBTOPUI_AGENT_JOIN_TOKEN` | | Join token (`wtj1.…`), needed for the first start only. |
| `WEBTOPUI_AGENT_NAME` | container host name | The generated join command sets it to the machine's host name. The host's name in the console (letters, digits, `.`, `_`, `-`; up to 63). An invalid name falls back to the host ID; a taken one gets `-2`, `-3`, …. |
| `WEBTOPUI_AGENT_STATE_DIR` | `/data` | Key, certificate, CA, host ID and last manager config (files mode 0600). Keep it on a volume. |
| `WEBTOPUI_AGENT_DOCKER_HOST` | `unix:///var/run/docker.sock` | The host's Docker Engine API. |
| `WEBTOPUI_AGENT_STORAGE_ROOT` | `/run/webtopui/storage` | As `cluster.storage_root`, on this host. |
| `WEBTOPUI_AGENT_SELF_CONTAINER` | auto | The agent's own container name or ID (it joins session networks for the relays). Detected automatically. |
| `WEBTOPUI_AGENT_INSTANCE_ID` | | Cloud instance ID, reported for autoscaling. |
| `WEBTOPUI_AGENT_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |

The agent's relays listen inside its container on the manager's egress
proxy, DNS and webhook ports (`egress.listen`, `egress.dns_listen`,
`webhook_listen`), so sessions on the host use the same addresses as on the
manager's host.

## Usage and metrics

| YAML | Environment | Default | Description |
|---|---|---|---|
| `usage.timezone` | `WEBTOPUI_USAGE_TIMEZONE` | `UTC` | IANA time zone in which usage days, weeks (from Monday) and months begin, for limits and the day report. |
| `metrics.token` | `WEBTOPUI_METRICS_TOKEN` | *(none)* | Bearer token for Prometheus at `GET /metrics` (at least 16 characters). Without it, only logins and API keys with `metrics.view` can read the metrics. |

Example Prometheus job:

```yaml
scrape_configs:
  - job_name: webtopui
    scheme: https
    authorization: { credentials_file: /etc/prometheus/webtopui-token }
    static_configs: [{ targets: ["webtop.example.com"] }]
```

## Bootstrap, security, logging

| YAML | Environment | Default | Description |
|---|---|---|---|
| `bootstrap.admin_username`, `bootstrap.admin_password` | `WEBTOPUI_ADMIN_USERNAME`, `WEBTOPUI_ADMIN_PASSWORD` | | Create this administrator at start-up while none exists. Without them, a one-time setup token is printed to the log. |
| `security.password_min_length` | `WEBTOPUI_PASSWORD_MIN_LENGTH` | `10` | Minimum 8. Passwords also need two character classes (unless 16+ characters) and must differ from the username. |
| `security.lockout_threshold` | `WEBTOPUI_LOCKOUT_THRESHOLD` | `5` | Failed logins before the account is locked; `0` disables lockout. Admins can unlock from the console. |
| `security.lockout_duration` | `WEBTOPUI_LOCKOUT_DURATION` | `15m` | |
| `security.login_lifetime` | `WEBTOPUI_LOGIN_LIFETIME` | `168h` | Absolute lifetime of a dashboard login. |
| `security.login_idle_timeout` | `WEBTOPUI_LOGIN_IDLE_TIMEOUT` | `24h` | A login unused this long ends. Ending a login also cuts its desktop connections. |
| `log.level` | `WEBTOPUI_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error`. |
| `log.format` | `WEBTOPUI_LOG_FORMAT` | `text` | `text` or `json`. |

Independently of account lockout, each client address may fail to sign in 20
times per minute; successful sign-ins do not count. Behind a reverse proxy,
set `trusted_proxies`, or every user shares the proxy's address.

## Example file

```yaml
public_url: https://webtop.example.com
database_url: postgres://webtopui:secret@db:5432/webtopui?sslmode=disable
routing:
  mode: subdomain
tls:
  mode: acme
  acme:
    email: admin@example.com
    dns_provider: cloudflare
    dns_api_token: "<token>"   # or WEBTOPUI_ACME_DNS_API_TOKEN_FILE
docker:
  session_network_pool: 10.213.0.0/16
  image_check_interval: 12h
cluster:                       # only with agents or several replicas
  agent_advertise: m1.webtop.example.com:8444
  replica_id: m1
  local_docker: false
  agent_image: registry.example.com/webtopui:0.6.0
security:
  lockout_threshold: 10
```

## Policies

Per-session behaviour is not configured here but in the admin console:
**Settings** (system defaults), **Groups** and **Workspaces**. Policies cover:

- clipboard, file transfer and printing;
- audio, microphone, webcam and gamepad;
- sudo, hardening and kiosk;
- session limits, keepalive action (delete, stop or pause) and idle
  disconnect;
- sharing (off, view, control; links; guest links; maximum lifetime);
- streaming (encoder, frame rate and bitrate caps, second screen);
- watermark, internet access and `require_2fa`;
- web filter and egress gateway (the filter or gateway a session uses, and
  whether users may pick a gateway at launch);
- recording (on/off, retention in days, the "this session is recorded"
  notice);
- usage limits (hours per day, week, month and in total; per user or as a
  shared group pool), see [ADR 0022](adr/0022-usage-accounting-and-limits.md);
- placement: the preferred `zone`, `zone_restrict` (no fallback to other
  zones) and `zone_user_choice` (users pick a zone at launch); system,
  group or workspace, see [ADR 0025](adr/0025-scheduler-zones-and-zone-gateways.md);
- cloud storage: `storage_mappings` (mount storage mappings; on by
  default), `storage_user_mappings` (users add their own; system or group),
  `storage_max_user_mappings` (1–50, default 5; system or group) and
  `storage_read_only`, see [ADR 0028](adr/0028-storage-providers-rclone-sidecars.md).

The **Policies** reference in the console lists every setting with its range
and where it may be set. A workspace setting wins over group settings; among groups the
lowest priority number wins (ties by name); groups win over system settings.
The resolved policy is frozen when a session launches. See
[ADR 0007](adr/0007-policy-resolution-and-enforcement.md).

GPU acceleration and Wayland are set per workspace too, in its **Graphics**
card; the host needs the GPU drivers (see
[install.md](install.md#gpu-acceleration-and-wayland)). So are the container
runtime (gVisor `runsc`, Sysbox `sysbox-runc`) and Docker in Docker, in its
**Isolation** card (see [install.md](install.md#sandboxed-runtimes-gvisor-sysbox)).

## Sign-in providers, roles, API keys, branding

These live in the database and are managed in the console (or the API), not
in this file:

- **Sign-in providers** (OIDC, SAML 2.0, LDAP/AD): *Admin → Sign-in providers*. See
  [sso.md](sso.md).
- **Roles** (permission sets bound to groups): *Admin → Roles*. See
  [ADR 0013](adr/0013-rbac-roles-bound-to-groups.md). Since 0.6, the
  *Infrastructure* permissions are `hosts.view` (hosts, zones, replicas,
  host metrics and images; added to the built-in *Auditor* and *Session
  operator* roles), `hosts.manage` (enroll, drain, revoke and delete hosts;
  zones, join tokens, the scheduler and autoscaling) and `storage.manage`
  (storage providers and mappings).
- **API keys**: *Admin → API keys*. See [api.md](api.md).
- **Volume and file mappings** (system, group, workspace or user scope, with
  `{username}`, `{user_id}`, `{email}`, `{workspace_id}`, `{session_id}` and
  `{attr:NAME}` templates): *Admin → Settings → Mappings*.
- **Branding** (product name, page title, logo, primary colour, login
  notice): *Admin → Settings → Branding*. The PWA manifest
  (`/manifest.webmanifest`) follows it.
- **Web filters and categories**: *Admin → Network → Web filters*. See
  [ADR 0018](adr/0018-egress-proxy-and-web-filtering.md).
- **Egress gateways** (VPN through gluetun, or an upstream proxy):
  *Admin → Network → Egress gateways*. See [ADR 0019](adr/0019-egress-gateways.md).
- **Recording storage** (data volume or an S3-compatible bucket, path
  template, segment length, frame rate): *Admin → Recordings → Storage*.
  Most S3-compatible stores other than AWS need *path-style* addressing. The
  endpoint defaults to AWS for the region. *Test* writes and deletes a small
  object under `.webtopui-test/`. Path templates take `{username}`,
  `{user_id}`, `{session_id}`, `{workspace}`, `{date}`, `{yyyy}`, `{mm}`,
  `{dd}`, `{seq}` and `{recording_id}`. See
  [ADR 0020](adr/0020-session-recording.md).
- **Log forwarding** (SIEM sinks: syslog RFC 5424 over UDP, TCP or TLS;
  Splunk HEC; HTTP webhook): *Admin → Log forwarding*, with `siem.manage`.
  Delivery is at least once, so deduplicate on `type` + `id`. With several
  replicas, only the leader forwards. Syslog over UDP
  has no acknowledgement and caps messages at 8 KiB. HTTP sinks with `hmac`
  send `X-Webtopui-Signature: sha256=<hex HMAC-SHA256 of the body>`.
  `tls_skip_verify` is for testing only. See
  [ADR 0021](adr/0021-siem-forwarding.md).
- **Hosts** (labels, zone, state, `max_sessions`, CPU and memory
  overcommit factors, sessions per GPU), **join tokens**, **zones** (public
  URL, session domain, image pre-pull `all`, `selected` or `none`) and the
  **scheduler** (`spread` or `binpack`, ignore cached images):
  *Admin → Hosts*. See [ADR 0024](adr/0024-host-agents-tunnel-and-pki.md)
  and [ADR 0025](adr/0025-scheduler-zones-and-zone-gateways.md).
- **Host labels** a workspace requires and its **profile storage** (`host`
  or `s3`): the workspace's edit page.
- **Staging pools** (sessions per workspace and zone, maximum age,
  language, time zone): *Admin → Workspaces → Staging*. See
  [ADR 0026](adr/0026-session-staging.md).
- **Roaming profile storage** (S3 endpoint, region, bucket, keys,
  path-style, key prefix `profiles`, size limit 2048 MB by default and up to
  100 GB, excluded paths `.cache`, `.local/share/Trash`, `.config/rclone`
  by default): *Admin → Settings → Roaming profiles*. *Test* checks the
  bucket. See [ADR 0027](adr/0027-roaming-profiles-in-s3.md).
- **Storage providers and mappings** (S3, WebDAV, Nextcloud, Google Drive,
  OneDrive, Dropbox; user, group or workspace scope; read-only): *Admin →
  Storage*, and users' own under *Account → Storage*. OAuth apps need
  `<public URL>/api/v1/storage/oauth/callback` as redirect URI (one URI for
  both; the flow returns to *Admin → Storage* or *Account → Storage*,
  wherever it started). See
  [ADR 0028](adr/0028-storage-providers-rclone-sidecars.md).
- **Autoscaling** (Hetzner Cloud and Proxmox VE providers; per zone the
  minimum and maximum hosts, standby slots, slots per host, scale-down
  delay, boot timeout, labels, agent image, name prefix): *Admin → Hosts →
  Autoscaling*. See [ADR 0030](adr/0030-autoscaling-providers.md).
