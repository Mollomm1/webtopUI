# Security policy

webtopUI gives people remote desktops and holds the Docker socket of its host,
so security reports get priority over everything else.

## Reporting a vulnerability

**Do not open a public issue, pull request or discussion for a
vulnerability.**

1. Report it privately to the maintainers. If you have no private contact,
   open an issue titled *"Security contact request"* with **no details**, and
   a maintainer will reach out with a private channel.
2. Include the version (`webtopui -version` or the image tag), your
   configuration (routing and TLS modes, reverse proxy if any), steps to
   reproduce, and the impact you expect.
3. You will get an acknowledgement within 7 days. We aim to ship a fix within
   30 days for high-severity issues and to agree on a disclosure date with
   you. Reporters are credited in the release notes unless they ask not to be.

## Supported versions

Until 1.0 only the latest release gets security fixes. Upgrades are in-place
(see [docs/upgrade.md](docs/upgrade.md)).

## Scope

In scope: the manager (API, dashboard, gateway, session handling), the
container and network configuration it creates, the policy translation, the
compose deployment and the documentation's security advice.

Especially interesting:

- **Escapes between sessions or users.** One user reaching another user's
  session, profile, credentials or dashboard login.
- **Session-origin escapes.** Code running in a desktop's web page getting
  dashboard privileges in subdomain routing mode.
- **Gateway bypass.** Reaching a session container without the gateway, or
  learning its credentials.
- **Policy bypass.** A locked policy (clipboard, file transfer, devices,
  hardening, kiosk) that a user can turn back on from the browser.
- **Authentication flaws.** Brute-force protection, lockout, CSRF, cookie
  handling, privilege escalation from user to admin.

Out of scope, or known and documented:

- **The manager is root-equivalent on its host.** It holds the Docker socket,
  so administrators and anyone with access to the host or `.env` are trusted.
- **Path routing has reduced isolation.** A user who can modify the desktop's
  web client (for example with sudo) can act on the dashboard origin. That
  includes acting as an administrator who shadows the session. This is
  documented and warned about in the admin console. Use subdomain routing.
- **Sessions without a web filter or egress gateway are not egress-filtered.**
  They can reach the network like any container, unless their workspace
  turns internet access off.
- **Recording runs inside the session.** A desktop user who finds the
  recorder's token can stop it. The manager notices within 30 seconds,
  audits it, and restarts the recorder or pauses the session. See the
  [threat model](docs/security/threat-model.md).
- **Vulnerabilities in Selkies or the LinuxServer images** belong with those
  projects. Tell us as well if webtopUI's configuration makes one worse or
  could work around it.

## Security model

The design is in [docs/PLAN.md §5.3–5.4](docs/PLAN.md#53-session-routing-security-critical)
and these ADRs:

- [0004 Per-session origins](docs/adr/0004-per-session-origins.md)
- [0006 One network per session](docs/adr/0006-network-per-session.md)
- [0007 Policy resolution and enforcement](docs/adr/0007-policy-resolution-and-enforcement.md)
- [0010 TLS modes](docs/adr/0010-tls-modes.md)
- [0012 GPU acceleration](docs/adr/0012-gpu-acceleration.md)
- [0014 Sharing through Selkies secure mode](docs/adr/0014-sharing-through-selkies-secure-mode.md)
- [0018 Web filtering](docs/adr/0018-egress-proxy-and-web-filtering.md),
  [0019 Egress gateways](docs/adr/0019-egress-gateways.md),
  [0020 Session recording](docs/adr/0020-session-recording.md),
  [0021 SIEM forwarding](docs/adr/0021-siem-forwarding.md),
  [0023 Sandboxed runtimes](docs/adr/0023-sandboxed-runtimes-and-commit.md)

The [threat model](docs/security/threat-model.md) lists assets, attackers and
residual risks. The [gateway review](docs/security/gateway-review.md)
records the v0.4 internal review of the session gateway.

Operator guidance is in [docs/install.md](docs/install.md#security-model-in-one-page).

In short:

- **Containers.** No session container publishes a port. Each session has its
  own bridge network, which only the manager joins.
- **Credentials.** Each session gets random credentials that only the gateway
  knows and injects.
- **Logins.** Dashboard logins are `HttpOnly`, `SameSite=Strict` cookies.
  State-changing requests need a CSRF token and a same-origin `Origin`.
- **Desktop access.** A desktop is opened with a single-use ticket that is
  exchanged for a host-only cookie bound to the session and the login.
  Logging out, a password change, or disabling or deleting a user closes that
  user's open desktop streams.
- **Passwords.** They are hashed with argon2id. Failed logins are rate-limited
  and lock the account after a threshold.
- **Defaults.** Containers run with `no-new-privileges`, sudo off and resource
  limits. Microphone, webcam, Selkies command messages and Selkies sharing are
  off by default.
- **GPUs.** Off by default. A workspace with a GPU gets one DRI render node
  (never a card node) or the NVIDIA devices the toolkit provides.
- **Self-check.** `scripts/check-exposure.sh` verifies the network isolation
  on a running host.
