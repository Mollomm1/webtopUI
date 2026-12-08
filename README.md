# webtopUI

webtop UI to manage multiple web desktops like kasm.

A self-hosted, Kasm Workspaces–style orchestrator for
[linuxserver/docker-webtop](https://github.com/linuxserver/docker-webtop) and the
other LinuxServer Selkies-based images: a dashboard of desktops and apps,
per-session isolated containers, group policies (clipboard, file transfer,
printing, …), SSO, sharing, recording, and multi-host scaling.

**Status: v0.1 (single-host MVP).** Phase 1 of the [roadmap](ROADMAP.md) is
implemented. SSO, sharing and recording come in later phases.

## What v0.1 does

- **Run it.** Run `docker compose up` on one Docker host. It brings up the
  manager (dashboard, API, gateway) and PostgreSQL.
- **Users and groups.**
  - Local accounts with argon2id passwords, a password policy and lockout.
  - Admin and user roles, with first-run admin setup.
  - Groups that decide who may launch which workspace.
- **Workspaces.**
  - Install webtop desktops and LinuxServer app images from a built-in
    registry, with pull progress, or add any custom image.
  - Images are pinned by digest, with an *update available* indicator.
- **Sessions.**
  - Launch, open embedded or in a new tab, resume from any device, delete.
  - Per-user session limits, time limits and keepalive expiry.
  - The browser's language and time zone are passed to the session.
  - Optional persistent profiles.
  - Optional GPU acceleration per workspace (Intel/AMD render node or NVIDIA),
    with or without forced Wayland.
- **Isolation.**
  - Each session gets its own container, its own private network and, by
    default, its own browser origin (`<session>.webtop.example.lan`).
  - No container port is ever published. The gateway injects per-session
    credentials, so users never see them.
- **Policies.**
  - Clipboard (each direction), uploads, downloads, printing, audio,
    microphone, webcam, gamepad, sudo, desktop hardening and kiosk.
  - Policies are set per system, group or workspace and locked in the
    desktop client.
- **TLS.** Self-signed CA, ACME (Let's Encrypt, DNS-01 for wildcards),
  your own certificates, or behind a reverse proxy.

## Documentation

- [Install](docs/install.md) · [Configuration](docs/configuration.md) · [Upgrade](docs/upgrade.md)
- [Testing](docs/testing.md) and Phase 1 exit-criteria results
- [Plan & Kasm feature-parity matrix](docs/PLAN.md) · [Roadmap](ROADMAP.md)
- [Architecture decisions](docs/adr/README.md) · [Spike results](docs/spikes/README.md)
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
