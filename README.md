# webtopUI

webtop UI to manage multiple web desktops like kasm.

A self-hosted, Kasm Workspaces–style orchestrator for
[linuxserver/docker-webtop](https://github.com/linuxserver/docker-webtop) and the
other LinuxServer Selkies-based images: a dashboard of desktops and apps,
per-session isolated containers, group policies (clipboard, file transfer,
printing, …), SSO, sharing, recording, and multi-host scaling.

**Status: v0.6 (scale-out).** Phases 1 to 4 of the
[roadmap](ROADMAP.md) are implemented: several Docker hosts and manager
replicas now work as one pool. The ecosystem work for 1.0 comes next.

## What it does

- **Run it.** Run `docker compose up` on one Docker host. It brings up the
  manager (dashboard, API, gateway) and PostgreSQL.
- **Scale it out.**
  - Add Docker hosts by running `webtopui-agent` with a join token. The agent
    dials out to the managers (mutual TLS), reports capacity and GPUs, and
    relays the desktops' streams, so hosts need no inbound ports.
  - A scheduler places sessions by zone, labels, GPU, runtime, cached image
    and load (spread or bin-pack). Hosts can be drained.
  - Zones each have their own address. Users or groups can prefer a zone,
    images are pre-pulled per zone, and autoscaling adds or removes Proxmox
    or Hetzner hosts.
  - Staging pools keep desktops pre-warmed, so a launch connects in a
    fraction of a second.
  - Roaming profiles follow users between hosts through S3.
  - Users and groups can mount cloud storage in their desktops through
    rclone: S3, WebDAV/Nextcloud, Google Drive, OneDrive or Dropbox,
    optionally read-only.
  - Several stateless manager replicas run behind a load balancer, with
    leader election.
- **Sign-in and access.**
  - Local accounts (argon2id, password policy, lockout).
  - OIDC, SAML 2.0 and LDAP/Active Directory, with group mapping, attributes
    and single logout.
  - TOTP, security keys/passkeys (WebAuthn) and recovery codes; `require_2fa`
    per group.
  - Roles: permission sets bound to groups for delegated administration
    (help desk, workspace curators, …).
  - API keys for integrations.
- **Workspaces.**
  - Install webtop desktops and LinuxServer app images from a built-in
    registry, with pull progress, or add any custom image. Images are pinned
    by digest, with an *update available* indicator.
  - Link workspaces, launch forms, exec hooks, admin run-config overrides,
    network choice, banners, hidden workspaces.
  - Volume and file mappings with `{username}` / `{attr:…}` templates.
  - Optional GPU acceleration (Intel/AMD render node or NVIDIA), with or
    without forced Wayland.
  - Optional sandboxed runtimes (gVisor) and Docker in Docker (Sysbox).
  - Create an image (and a workspace) from a configured session.
- **Sessions.**
  - Launch, open embedded or in a new tab, resume from any device.
  - Stop/start, pause/resume, delete.
  - Per-user limits, time limits, keepalive expiry (delete, stop or pause),
    and disconnect after no keyboard or mouse input.
  - **Sharing**: view-only or full control, with a user or by link (with or
    without sign-in), expiring and revocable at once. Admins can shadow or
    take over, and that is audited.
  - Session history with an event timeline; persistent profiles (enforced or
    opt-in, resettable); live thumbnails on the dashboard.
  - **Usage limits**: hours per day, week, month or in total, per user or
    as a shared group pool.
- **Isolation.**
  - Each session gets its own container, its own private network and, by
    default, its own browser origin (`<session>.webtop.example.lan`).
  - No container port is ever published. The gateway injects per-session
    credentials and Selkies tokens, so users never see them.
- **Policies.** Set per system, group or workspace and locked in the desktop
  client:
  - clipboard (each direction), uploads, downloads, printing;
  - audio, microphone, webcam, gamepad;
  - sudo, desktop hardening, kiosk;
  - sharing, streaming caps, watermark (user, IP, time) and internet access.
- **Security and compliance.**
  - **Web filtering**: allow and deny lists, deny by default, categories
    from open blocklists, safe search, a TLS bypass list. It is enforced by
    browser policies, a filtering proxy and DNS.
  - **Egress gateways**: a session's traffic leaves through a WireGuard or
    OpenVPN tunnel (gluetun) or an upstream proxy, assigned to groups or
    picked at launch.
  - **Session recording** to the data volume or S3-compatible storage, with
    path templates, retention, tamper detection, and audited playback and
    download.
  - **SIEM forwarding** of the audit stream to syslog (RFC 5424), Splunk HEC
    or HTTP webhooks.
  - Usage and concurrency reports with CSV export; Prometheus `/metrics`,
    including per-host and per-replica metrics.
- **Platform.** REST API (OpenAPI 3.1, built-in reference), audit log
  (including clipboard and file-transfer events reported by desktops), admin
  dashboard, branding, installable PWA.
- **TLS.** Self-signed CA, ACME (Let's Encrypt, DNS-01 for wildcards),
  your own certificates, or behind a reverse proxy.

## Documentation

- [Install](docs/install.md) · [Configuration](docs/configuration.md) · [Upgrade](docs/upgrade.md)
- [Single sign-on](docs/sso.md) · [REST API](docs/api.md)
- [Testing](docs/testing.md) and exit-criteria results for Phases 1 to 4
- [Plan & Kasm feature-parity matrix](docs/PLAN.md) · [Roadmap](ROADMAP.md)
- [Architecture decisions](docs/adr/README.md) · [Spike results](docs/spikes/README.md)
- [Threat model](docs/security/threat-model.md) · [Gateway review](docs/security/gateway-review.md)
- [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

## Quick start

```sh
make image
cd deploy && cp .env.example .env    # set POSTGRES_PASSWORD and WEBTOPUI_PUBLIC_URL
docker compose up -d
docker compose logs webtopui         # one-time setup token for the first admin
```

See [docs/install.md](docs/install.md) for DNS, TLS and reverse-proxy setups.

## License

[WTFPL](LICENSE).
