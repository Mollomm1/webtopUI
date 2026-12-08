# Testing

| Layer | Command | Needs | What it covers |
|---|---|---|---|
| Unit | `make test` | Go | Auth (argon2id, password policy, secrets), login rate limiting, config loading and validation, built-in registry, gateway (tickets, desk cookies, cookie scoping, logout closing streams), policy resolution and the translator's golden env output, runtime helpers, GPU and Wayland settings (validation, devices, env, launch errors, warnings), TLS (redirect, certificate reload, ACME logging) |
| Lint | `make lint`, `make web-check` | Go, Node | `gofmt`, `go vet`, TypeScript, ESLint, generated API types in sync with `api/openapi.yaml` |
| Integration | `make integration` | Docker | Starts a real Selkies image with the translator's env and checks every setting and lock the server sends to clients (spike [S3](spikes/s3-policy-matrix.md)), and that Force Wayland reaches Selkies. `WEBTOPUI_TEST_IMAGE` picks the image; `WEBTOPUI_TEST_RENDER_NODE=/dev/dri/renderD128` runs the Wayland check on that GPU. |
| End-to-end | `make e2e` | A running stack, Chromium | Browser tests through the real gateway; see [e2e/README.md](../e2e/README.md) |
| Load | `scripts/load-test.sh [sessions] [hold-s]` | A running stack | N sessions launched at once, all streamed, held, re-checked |
| Exposure | `sudo scripts/check-exposure.sh` | 2+ running sessions | No session port reachable from the host, the LAN, another Docker network or another session |

## Phase 1 exit criteria

Measured on 2026-12-08 on the reference host: 6 CPU cores, 7.7 GiB RAM,
Ubuntu 26.04, Docker Engine 29.1.3, compose stack from `deploy/` in subdomain
routing with the self-signed CA, workspace *Ubuntu XFCE*
(`lscr.io/linuxserver/webtop:ubuntu-xfce`).

All three were run last against the final v0.1 image (`0.1.0-rc`). The
workspace had *Persistent profile* on.

### 1. E2E: login → launch → stream → policy lock visible → delete

`e2e/tests/session.spec.ts`, 4 tests, all passing (23.3 s):

1. **Policy set by the admin.** The admin installs the workspace from the
   registry if needed and turns *Clipboard: session → local* off in the
   workspace form.
2. **Session lifecycle.** Log in, launch, and land on the embedded view. The
   desktop frame is served from `<session-id>.webtop.localhost`. A real
   desktop frame is rendered (screenshot size check).
   - The session got the browser's language and time zone (`fr_FR.UTF-8`,
     `Pacific/Auckland`).
   - In the Selkies sidebar's clipboard panel, the upload toggle is on and the
     download toggle is absent, because the policy is locked.
   - Resuming from a second browser context takes over the stream.
   - Delete. The API answers 404, the dashboard card disappears and the
     session origin stops answering.
3. **Isolation between users.** Another user can neither see nor open the
   admin's session: the API returns 404 and the session origin returns 401.
4. **One session per persistent profile.** A second launch of a workspace
   with a persistent profile is refused with `409 profile_in_use`, and the
   dashboard's launch dialog offers to resume the running session.

### 2. Ten concurrent sessions

`scripts/load-test.sh 10 120` (`e2e/tests/load.spec.ts`): ten users with one
session each, launched simultaneously, every stream open in a browser page,
held for 120 s.

```
[load] 10 sessions ready: p50 6.5s, max 7.5s after a simultaneous launch
[load] holding 10 live streams for 120s
[load] all 10 sessions still ready and streaming after 120s
  ✓  1 tests/load.spec.ts:28:1 › 10 concurrent sessions stay up and streaming (2.5m)
  10 sessions: avg peak 61% CPU, avg peak 200 MiB RAM; all sessions together peaked at 2.0 GiB
```

### 3. No container port reachable from the LAN

`scripts/check-exposure.sh` with two sessions running:

```
2 sessions; host LAN address <host-lan-ip>
1. published ports
  PASS webtopui-io453sqjv4uxh2sj publishes nothing
  PASS webtopui-tors2npni4njrlae publishes nothing
  PASS nothing listens on host port 3000
  PASS nothing listens on host port 3001
2. host LAN address
  PASS <host-lan-ip>:3000 refuses connections
  PASS <host-lan-ip>:3001 refuses connections
3. peer on another Docker network (busybox:1.37 on the default bridge)
  PASS control: manager port <host-lan-ip>:8443 reachable
  PASS 10.213.0.19:3000 unreachable
  PASS 10.213.0.19:3001 unreachable
  PASS 10.213.0.3:3000 unreachable
  PASS 10.213.0.3:3001 unreachable
4. session to session
  PASS control: webtopui-io453sqjv4uxh2sj reaches its own port 3000
  PASS webtopui-io453sqjv4uxh2sj cannot reach webtopui-tors2npni4njrlae
  PASS control: webtopui-tors2npni4njrlae reaches its own port 3000
  PASS webtopui-tors2npni4njrlae cannot reach webtopui-io453sqjv4uxh2sj
exposure check passed: no session port is reachable except through the webtopUI gateway
```

## Bugs these runs caught

- **Two sessions sharing one persistent profile.** In an earlier load run,
  each user had two sessions of the same workspace with a persistent profile.
  One of every two desktops stayed black: both containers mounted the same
  `/config` volume, and the second one broke the first one's X11
  authorization and sound server. A profile is now used by one session at a
  time (`409 profile_in_use`; E2E test 4).
- **Login rate limit counting successful logins.** Ten users signing in from
  one address within a minute hit the per-address limit, as an office behind
  NAT or a reverse proxy without `trusted_proxies` would. Successful sign-ins
  now give their slot back, so only failures count.

## Other checks done for v0.1

- **Manager port stability.** The manager joins every session network. Without
  a gateway priority, Docker moved the manager's default gateway (and with it
  the published port) whenever a session started. That gave intermittent
  connection-refused errors. With `GwPriority=-1000`: 1252 probes of the
  published port while sessions were launched and deleted, 0 failures.
- **Container settings** (`docker inspect` of a session):
  - Limits: 1.5 CPU, 3 GiB memory with no extra swap, 512 MiB `/dev/shm`,
    2048 PIDs.
  - `no-new-privileges`.
  - No published ports, only the session network.
  - Profile volume at `/config`.
- **Persistent profile.** A file created in `/config` was still there after
  deleting the session and launching again.
- **Expiry.** A session with no open connection was deleted for
  `keepalive_expired` after the configured keepalive. A session past its time
  limit was deleted for `time_limit`.
- **Path routing.** Launch, readiness on the `SUBFOLDER`, the stream, and
  cookie scoping to `/s/<id>/`.
- **Policy matrix** on several images; see
  [S3](spikes/s3-policy-matrix.md).
- **ACME** against a local [Pebble](https://github.com/letsencrypt/pebble) CA
  in path routing without a DNS provider:
  - The certificate was obtained through TLS-ALPN-01 on the main listener
    after start-up.
  - The served chain validated against Pebble's root.
  - A restart reused the stored certificate.
- **Manual certificates.** Loading, and reloading after the files change
  (keeping the old certificate when the new files are broken), are covered
  by unit tests.
- **Multi-arch image.** `make image-multiarch` builds `linux/amd64` and
  `linux/arm64` by cross-compiling (no emulation).

## GPU acceleration and Wayland

Checked on 2026-12-08 on a VM host with a virtio-gpu (virgl) render node,
with the manager running on the host in path routing and
`lscr.io/linuxserver/webtop:ubuntu-xfce` (`c069b8aa-ls16`, Selkies 2.3.0):

- **Intel/AMD path with Force Wayland.** The session was ready in 4 s. Its
  container had exactly one device, `/dev/dri/renderD128`, plus
  `DRINODE`/`DRI_NODE` and `PIXELFLUX_WAYLAND`/`SELKIES_WAYLAND`. It kept
  `no-new-privileges` and published no ports. The log showed
  `GPU: virgl … on /dev/dri/renderD128`,
  `[Wayland] Renderer: GL on /dev/dri/renderD128` and `Wayland capture`, and
  XFCE ran under labwc.
- **Missing render node** (`/dev/dri/renderD129`): the launch failed with
  "GPU render node /dev/dri/renderD129 does not exist on the Docker host".
- **NVIDIA on a host without the toolkit**: the console warned that Docker
  has no `nvidia` runtime. The launch dropped the missing
  `/dev/nvidia-modeset`, retried, and failed with "the Docker host cannot
  provide NVIDIA GPUs; install the NVIDIA Container Toolkit".
- **API validation**: card nodes and unknown GPU kinds are refused, and
  switching the GPU kind resets the device.
- **Integration test** `TestGraphics` with
  `WEBTOPUI_TEST_RENDER_NODE=/dev/dri/renderD128`: Selkies reports
  `wayland: true`. The policy cases still pass.

## Not covered yet

- ACME DNS-01 with a real Cloudflare zone, which subdomain routing needs for
  its wildcard certificate. The shared certmagic path is covered by the Pebble
  run above; the Cloudflare provider itself is not.
- Microphone, webcam and gamepad with real devices. Their settings and locks
  are checked by the integration test, but the headless browser has no
  devices.
- NVIDIA GPUs with a real driver and toolkit, and VA-API encoding on a
  physical Intel/AMD GPU. The test host only has a virtual GPU without video
  encoding.
- E2E and integration tests in CI. They need a Docker host and multi-GB images,
  so they run manually or on a self-hosted runner (`workflow_dispatch` in
  `.github/workflows/ci.yml`).
