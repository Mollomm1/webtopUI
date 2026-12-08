# 0011. SPA embedded in the binary; OpenAPI as the API contract

Status: Accepted (2026-12-08)

## Context
The release should be one image with one process. Frontend and backend evolve
together and must agree on the API.

## Decision
- `api/openapi.yaml` (OpenAPI 3.1) is the source of truth for `/api/v1`. The
  SPA's types are generated from it (`npm run gen:api`), and CI fails when the
  generated file is stale.
- The SPA is built into `web/dist` and embedded with `go:embed` behind the
  `embedui` build tag. Without the tag (plain `go build`), a placeholder page
  is embedded so backend work needs no Node toolchain; `npm run dev` proxies
  to such a manager.
- The manager serves the SPA with a strict CSP, immutable caching for hashed
  assets and an `index.html` fallback for client-side routes.

## Consequences
Release builds need `-tags embedui` after building the SPA (the Dockerfile
and `make build` do this). Server-side API changes start in the spec.
