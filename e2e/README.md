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

The suite changes the workspace's clipboard policy, turns its persistent
profile on for one test (and back off if it was off), deletes the admin's
sessions before it starts, and creates (then deletes) temporary users.
**Do not point it at a production install.**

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
