# 0002. Go backend, React + TypeScript SPA, PostgreSQL

Status: Accepted (2026-12-08, PLAN §9.1)

## Context
The manager is a long-running service that talks to the Docker API, proxies
WebSockets, terminates TLS and runs background reconcilers. The dashboard is a
rich client with an admin console. Later phases add an agent on other hosts.

## Decision
- **Go** for the manager, gateway and (later) agent: one static binary, a strong
  standard library for HTTP, TLS and reverse proxying, cheap concurrency, easy
  cross-compilation to amd64 and arm64.
- **React + TypeScript + Vite** for the SPA, with Tailwind CSS, TanStack Query
  and Router, and types generated from the OpenAPI spec (ADR 0011).
- **PostgreSQL** as the only state store: transactional limits (session counts
  per user are enforced in one transaction), JSONB for policy documents,
  robust tooling. No SQLite mode: one supported database keeps the code honest.

## Consequences
Two toolchains (Go, Node) in development and CI; the release is still one
container image. PostgreSQL is a required companion container in compose.
