# Contributing to webtopUI

Thanks for helping. Issues and pull requests are welcome. For anything larger
than a fix, open an issue first so the design can be agreed before you write
code. Report security problems privately, as described in
[SECURITY.md](SECURITY.md).

## Layout

| Path | |
|---|---|
| `cmd/webtopui` | The manager binary: API, gateway, dashboard, reconciler |
| `internal/api` | HTTP handlers for `/api/v1` (contract: `api/openapi.yaml`) |
| `internal/gateway` | Session routing, desktop cookies, credential injection, WebSocket proxying |
| `internal/sessions` | Session lifecycle, limits, expiry, reconcile on start-up |
| `internal/runtime`, `internal/docker` | Container, network and volume handling; a small Docker Engine API client |
| `internal/policy` | Policy keys, resolution, and translation to Selkies/LinuxServer env |
| `internal/store`, `internal/db` | PostgreSQL queries and `goose` migrations |
| `internal/auth`, `internal/config`, `internal/server`, `internal/catalog` | Passwords and secrets, settings, listeners and TLS, built-in workspace registry |
| `web/` | React + TypeScript SPA (Vite), embedded into the binary with `-tags embedui` |
| `deploy/` | `docker-compose.yml` and `.env.example` |
| `test/integration` | Policy tests against real Selkies images |
| `e2e/` | Playwright end-to-end tests |
| `docs/` | Plan, ADRs, spike results, install, configuration, upgrade, testing |

## Development setup

You need Go 1.26, Node.js 22.12+, and Docker Engine 28+ on Linux. The manager
must be able to reach containers on Docker bridge networks, so Docker Desktop
on macOS or Windows does not work for running it.

```sh
# PostgreSQL for development
docker run -d --name webtopui-devdb -e POSTGRES_PASSWORD=dev -e POSTGRES_DB=webtopui \
  -p 127.0.0.1:55432:5432 postgres:18-alpine

# Manager without the SPA (API, gateway)
make build-dev
WEBTOPUI_DATABASE_URL='postgres://postgres:dev@127.0.0.1:55432/webtopui?sslmode=disable' \
WEBTOPUI_PUBLIC_URL=http://localhost:5173 \
WEBTOPUI_ROUTING_MODE=path \
WEBTOPUI_DATA_DIR=$PWD/.dev-data \
WEBTOPUI_ADMIN_USERNAME=admin WEBTOPUI_ADMIN_PASSWORD='Dev-Passw0rd!' \
WEBTOPUI_LOG_LEVEL=debug \
  bin/webtopui

# SPA with hot reload, proxying /api and /s/ to the manager on :8080
cd web && npm ci && npm run dev     # http://localhost:5173
```

Notes:

- **`WEBTOPUI_PUBLIC_URL` must be the Vite URL.** The manager checks the
  `Origin` of every state-changing request against it.
- **Path routing for UI work.** The Vite proxy serves only one origin, so
  subdomain routing needs a full build instead. Run `make build`, then start
  `bin/webtopui` with `WEBTOPUI_PUBLIC_URL=http://webtop.localhost:8080` and no
  routing override. `*.localhost` resolves to the loopback address in Chrome
  and Firefox.
- **Docker access.** The user running the manager needs access to the Docker
  socket.
- **The full stack in containers.** `make image up` uses `deploy/.env`; see
  [docs/install.md](docs/install.md).

## Checks

Run these before opening a pull request. CI runs the same ones.

```sh
make lint test       # gofmt, go vet, unit tests with -race
make web-check       # API types in sync, TypeScript, ESLint
make build           # SPA + embedded binary
```

Changes to the gateway, runtime, sessions or policy translation should also
pass the slower suites (they need Docker and multi-GB images, see
[docs/testing.md](docs/testing.md)):

```sh
make integration     # WEBTOPUI_TEST_IMAGE=... for other images
make e2e             # against a running stack, see e2e/README.md
```

## Conventions

- **API first.** Change `api/openapi.yaml`, then `cd web && npm run gen:api`.
  Commit the regenerated `web/src/api/schema.d.ts`.
- **Migrations** go in `internal/db/migrations` as new numbered `goose` files.
  They only move forward; never edit one that has been released.
- **Policy translation.** Golden files in `internal/policy/testdata` pin the
  env produced for each policy set. Regenerate them with
  `UPDATE_GOLDEN=1 go test ./internal/policy/` and review the diff. Run
  `make integration` to confirm the images still honor the result, and record
  anything new about an image in
  [docs/spikes/s3-policy-matrix.md](docs/spikes/s3-policy-matrix.md).
- **Decisions.** Significant design decisions get an ADR in `docs/adr/` (see
  [0001](docs/adr/0001-record-architecture-decisions.md)).
- **Security defaults.** New features start off or locked down. Session
  containers never publish ports.
- **Dependencies.** Prefer the standard library. Pin exact versions in
  `web/package.json` and `e2e/package.json`.
- **Formatting.** Go code is formatted with `gofmt`. The SPA follows its
  ESLint configuration.

## License

webtopUI is under the [WTFPL](LICENSE). By contributing you agree that your
contribution is released under the same license.
