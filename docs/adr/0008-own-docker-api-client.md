# 0008. A small Docker Engine API client

Status: Accepted (2026-12-08)

## Context
The official Go SDK (`github.com/docker/docker/client`, now `moby/moby`)
brings a very large dependency tree and frequent breaking changes in its Go
types. webtopUI uses about twenty endpoints.

## Decision
`internal/docker` is a minimal JSON client over the Engine API (unix socket or
TCP), negotiating the API version (1.41 minimum, 1.48 maximum) and defining
only the fields webtopUI reads or writes. Newer features are used only when
the negotiated version allows them (e.g. gateway priority, ADR 0006).

## Consequences
A small, auditable dependency surface and stable types. Supporting a new
endpoint means adding a few lines and a struct. Behaviour is covered by the
end-to-end and integration tests that run against a real daemon.
