# End-to-end tests

Playwright tests that drive the real dashboard, gateway and Selkies desktops in
Chromium. They run against a running stack; they do not start one.

## Prerequisites

1. A stack in **subdomain routing** reachable at `https://webtop.localhost:8443`
   (`*.localhost` resolves to the loopback address in Chromium, so no DNS is
   needed). In `deploy/.env`:

   ```sh
   WEBTOPUI_PUBLIC_URL=https://webtop.localhost:8443
   WEBTOPUI_PORT=8443
   WEBTOPUI_TLS_MODE=selfsigned
   WEBTOPUI_ADMIN_USERNAME=admin
   WEBTOPUI_ADMIN_PASSWORD=<a password>
   ```

   then `make image up`.
2. The Ubuntu XFCE image pulled or pullable (the first test installs the
   workspace from the registry when it is missing; the pull is about 3.5 GB).
3. Dependencies:

   ```sh
   cd e2e && npm ci && npx playwright install --with-deps chromium
   ```

## Running

```sh
cd e2e
WEBTOPUI_E2E_PASSWORD='<admin password>' npx playwright test
```

| Variable | Default | |
|---|---|---|
| `WEBTOPUI_E2E_URL` | `https://webtop.localhost:8443` | Dashboard URL |
| `WEBTOPUI_E2E_USER` / `WEBTOPUI_E2E_PASSWORD` | `admin` / *(required)* | An administrator |
| `WEBTOPUI_E2E_WORKSPACE` | `Ubuntu XFCE` | Workspace name to launch |
| `WEBTOPUI_E2E_REGISTRY_ID` | `webtop-ubuntu-xfce` | Registry entry installed when the workspace is missing |
| `WEBTOPUI_E2E_LOAD` | *(off)* | Number of sessions for `tests/load.spec.ts` |
| `WEBTOPUI_E2E_LOAD_HOLD` | `120` | Seconds the load test holds all streams |

The suite changes the workspace's clipboard policy, sets its profile mode to
*enforced* for one test (and back afterwards), deletes the admin's sessions
before it starts, and creates (then deletes) temporary users, a temporary
group that allows sharing, and an API key, which it revokes. `security.spec.ts`
also creates (then deletes) a web filter, a category, a group, a proxy gateway
and a log sink, and runs the storage test of the recording settings. **Do not point
it at a production install.**

| File | Covers |
|---|---|
| `tests/session.spec.ts` | Phase 1 exit criterion: install, launch, stream, policy lock, resume from a second device, delete; isolation between users; one session per persistent profile |
| `tests/teams.spec.ts` | Phase 2: sharing with a second user and a guest link, then revocation (including the desktops' audit events); TOTP, security key (Chromium virtual authenticator) and recovery-code sign-in; an API key launching, opening and destroying a session for a user; idle disconnect (takes about 1.5 min) |
| `tests/security.spec.ts` | Phase 3 console: a deny-by-default web filter with a custom category, its URL test and a group applying it; a proxy egress gateway and its check; a log forwarding sink; reports and CSV export; recordings and their storage test. Everything it creates is deleted afterwards |
| `tests/scaleout.spec.ts` | Phase 4 console: drain and reactivate a host, a join token and its agent command, a zone, a staging pool and a launch it serves in under 3 s, a WebDAV storage provider with a read-only group mapping, the roaming-profile bucket test, and an autoscaling config whose preview runs against a closed local port (no cloud is contacted). Works on a single host; everything it creates is deleted afterwards |
| `tests/load.spec.ts` | The load test below (skipped unless `WEBTOPUI_E2E_LOAD` is set) |

`teams.spec.ts` needs the workspace that `session.spec.ts` installs; run the
whole suite, or `session.spec.ts` once first.

Tests run serially (one Selkies session per user at a time is the normal
case, and a second browser on the same session takes over its stream). The
browser runs with the `fr-FR` locale and the `Pacific/Auckland` time zone to
check that both reach the session.

## Load test

```sh
WEBTOPUI_E2E_PASSWORD='<admin password>' ../scripts/load-test.sh 10 120
```

launches ten sessions at once, opens every stream, holds them for two minutes
and prints per-session CPU and memory peaks from `docker stats`. Results for
the reference host are in [docs/testing.md](../docs/testing.md).
