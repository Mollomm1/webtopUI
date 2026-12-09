# Threat model

Version 0.4 (2026-12-09). It covers one webtopUI install on one Docker host:
the manager container (dashboard, API, gateway, egress proxy and DNS),
PostgreSQL, the session containers, the egress gateway containers, and the
external services the manager talks to (identity providers, registries, S3
storage, SIEM collectors). Review it whenever a phase adds a component or a
listener. The gateway is reviewed in more depth in
[gateway-review.md](gateway-review.md).

## System and trust boundaries

```
 browser ──HTTPS──▶ manager :8080 ─┬─ dashboard + API (cookie/CSRF or API key)
                                   ├─ gateway ──▶ session container :3000 (own bridge network)
                                   └─ /metrics (token or metrics.view)
 session container ──▶ manager :3128 proxy, :53 DNS   (egress-controlled sessions only)
                   ──▶ manager :8082 desktop events   (per-session token)
 manager ──▶ gluetun gateway :8888 proxy ──VPN──▶ internet
 manager ──▶ Docker socket, PostgreSQL, IdPs, registries, S3, SIEM sinks
```

The boundaries, from least to most trusted:

1. **The internet and LAN → the manager's published port.** Only the
   dashboard listener is published. Everything else is reached through it.
2. **A browser → a desktop.** The gateway admits a browser to a session only
   with a desk cookie made from a one-time ticket.
3. **A session container → everything else.** The desktop user controls
   the code in the container, often with sudo. The container is the main
   untrusted component.
4. **The manager → the Docker host.** The manager holds the Docker socket,
   so it is root-equivalent on the host.

## Assets

| Asset | Where | Why it matters |
|---|---|---|
| Docker socket | manager container | Root on the host |
| `secret.key` | data volume | Signs logins, desk cookies, media links and computer-use tokens; seals credentials in the database |
| Database | PostgreSQL volume | Users, password hashes, sealed IdP/S3/SIEM/VPN secrets, audit log, recordings index |
| HTTPS inspection CA key | data volume (`egress/`, 0600) | Can impersonate any site to every session that trusts it |
| Session contents | containers, profile volumes | Users' work, browser sessions, credentials they type |
| Recordings | data volume or S3 bucket | Everything users did on screen in recorded sessions |
| VPN and proxy credentials | database (sealed), gateway container env | Provider accounts; traffic attribution |
| Audit trail | database, SIEM sinks | Accountability; evidence for investigations |

## Attackers

- **A1: a desktop user.** Signed in, with full control of their own
  session, possibly with sudo, possibly malicious. This is the most important
  attacker.
- **A2: a share participant or guest**, who has view or control of someone
  else's session through a link.
- **A3: a network attacker** on the LAN or internet who can reach the
  published port.
- **A4: a delegated administrator** with some permissions, for example help
  desk or auditor, trying to exceed them.
- **A5: a malicious or compromised image** chosen by an administrator.
- **A6: a compromised external service**: an IdP, an S3 store, a SIEM
  collector, a VPN provider, a registry.

Out of scope: administrators with `*` permissions and anyone with root on
the host, who are trusted. Also out of scope are compromises of Docker, the
kernel or Selkies itself, although where webtopUI's configuration narrows
them, that is noted.

## Threats and mitigations

### Reaching what you should not

| Threat | Attacker | Mitigation | Residual |
|---|---|---|---|
| Reach another user's desktop | A1, A2, A3 | Per-session origins, one-time tickets, signed desk cookies bound to session and login, owner check on every request (ADR 0004) | Path routing shares the dashboard origin (G2) |
| Act on the dashboard from a desktop page | A1 | Subdomain routing; `__Host-` cookies; Origin and CSRF checks on the API | Path routing: script in the desktop page can act as whoever opens it, including an admin who shadows (G2). Use subdomain routing. |
| Reach another session's container | A1 | One bridge network per session; the manager is the only other member (ADR 0006); the egress proxy refuses the session pool | None known; `scripts/check-exposure.sh` checks it |
| Reach the host or LAN from a session | A1 | Default: like any container. With `internet_access` off, a web filter or a gateway: internal network with no route out; the proxy refuses private, loopback and link-local addresses unless a filter allows them | Sessions with no egress policy reach the LAN. That is the default; turn on a policy where it matters. |
| Use the manager's listeners from a session | A1 | `:8082` needs a per-session token; `:3128` and `:53` serve only registered session addresses; `:8080` needs a login | `:8080` is the same as reaching the dashboard over the LAN |
| Control or watch a desktop through the recorder API | A2 | Computer-use routes refused by the gateway in every spelling (G1, fixed); token is an HMAC only the manager computes | A1 can read the token inside their own session (see recording) |
| Escalate admin permissions | A4 | Roles cannot grant more than the granting admin holds (ADR 0013); recordings split into view, download and manage; commit needs `sessions.exec` and `workspaces.manage` | A shadow lasts until revoked or 4 h after the admin loses `sessions.shadow` (G3) |
| Break out of the container | A1, A5 | `no-new-privileges`, sudo off by default, no Docker socket, resource limits; optional gVisor; DinD only with Sysbox, never `--privileged` | Kernel exploits on runc sessions; GPU drivers widen the kernel surface (ADR 0012) |

### Web filtering and egress

| Threat | Attacker | Mitigation | Residual |
|---|---|---|---|
| Bypass the filter by not using the proxy | A1 | The session network is internal: the proxy and DNS at the manager's address are the only way out, so unsetting proxy variables only breaks access | None while the session is on an internal network. Extra workspace networks that route out are refused at launch. |
| Bypass by name tricks (IP literals, other resolvers, DoH) | A1 | The proxy decides on the requested host (CONNECT host and Host header) and resolves names itself; IP literals are checked against the same rules; DNS answers come from the filtering resolver | — |
| Domain fronting, or encrypted ClientHello, to an allowed CDN host | A1 | With HTTPS inspection on, the proxy sees the real Host inside TLS | Without inspection, a fronted request to an allowed host is not caught. Categories are only as good as the open lists. |
| Abuse the HTTPS inspection CA | A3, A6 | Key generated per install, 0600 on the data volume, never leaves the manager; leaf certificates are short-lived; only sessions with inspection trust it; bypass list for pinned or sensitive sites | Anyone with the data volume can impersonate sites to filtered sessions until the CA is rotated |
| Use the proxy as an open relay or SSRF | A1, A3 | Proxy not published; only registered session addresses; private ranges refused unless a filter allows them | — |
| Leak traffic outside the VPN | A1, A6 | Sessions reach the internet only through the manager, which dials through the gateway's proxy; gluetun's firewall blocks traffic outside the tunnel; if the gateway is down, connections fail (fail closed) | DNS of filtered names is resolved by the manager unless the gateway's DNS is used (see ADR 0019) |
| Steal VPN credentials | A1, A4 | Sealed in the database, write-only in the API, given only to the gateway container's env | Visible to anyone with Docker access on the host |
| Abuse gateway containers | A6 | gluetun gets `NET_ADMIN` and `/dev/net/tun` only, on its own network; its HTTP proxy and control server need per-gateway credentials | A compromised gluetun image controls the traffic of its sessions. Pin the image. |

### Recording, monitoring, data

| Threat | Attacker | Mitigation | Residual |
|---|---|---|---|
| Stop or delete one's own recording | A1 | The recorder writes into a directory the manager copies out of; a watchdog every 30 s restarts a stopped recorder and audits `recording.interrupted`; a session whose recorder cannot run is paused | Up to 30 s unrecorded per interruption. The video is made inside the session, so a user with root in the container could feed it false content. Sound is not recorded. |
| Watch or take recordings without permission | A4 | `recordings.view`, `recordings.download` and `recordings.manage` are separate; one-hour signed links bound to the caller and mode; every link audited; media endpoint re-checks permissions | An auditor who may play can screen-record the playback |
| Tamper with stored recordings | A6 | Not mitigated by webtopUI: no signatures or hashes over the videos | Use bucket versioning or object lock where it matters |
| Lose audit events | A1, A6 | SIEM delivery is at least once from cursors over append-only tables; sinks never follow redirects; secrets sealed | An admin with `*` can delete sinks; the database itself is not append-only |
| Inject into the SIEM | A1 | Events are JSON-encoded, and syslog messages are length-capped | Collectors must treat field values as data |
| Leak secrets in committed images | A4 | Commit uses the source image's config with session variables blanked, then deletes injected files | Whatever the user saved in their home (browser cookies, SSH keys) is in the image; review it before sharing |
| Scrape metrics | A3 | `/metrics` needs a token of 16+ characters (compared in constant time) or `metrics.view` | Metrics reveal counts, not names |
| Exhaust the host | A1 | CPU, memory, PID and shm limits; usage limits; session limits | Disk: recordings and profiles are not quota'd. Watch the data volume. |

## Assumptions

- The Docker host, its kernel and Docker are kept patched, and only trusted
  administrators have shell or Docker access.
- `secret.key`, the data volume and database backups are protected like
  credentials.
- HTTPS is on. Plain HTTP is for `localhost` testing only.
- Images are chosen by administrators and pinned by digest.
- Subdomain routing is used wherever users are not fully trusted.

## Open items

- Revoke shadows when an admin loses `sessions.shadow` (G3).
- Sign or hash recordings at rest, for evidence-grade use.
- Record sound without exposing the file to the desktop user.
- Disk quotas for recordings and profiles.
