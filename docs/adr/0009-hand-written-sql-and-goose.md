# 0009. Hand-written SQL with pgx; goose migrations

Status: Accepted (2026-12-08)

## Context
The data model is small (users, groups, workspaces, sessions, settings, audit
log) but has rules that belong in transactions: the per-user session limit,
first-admin creation, membership in auto-join groups.

## Decision
Queries are written by hand in `internal/store` on top of `pgx/v5`, with typed
row scanning helpers. Schema changes are numbered SQL migrations embedded in
the binary and applied at start-up with `goose`. No ORM and, for now, no code
generator: the query count is small enough that `sqlc` would add a build step
without much safety gain.

## Consequences
SQL stays explicit and reviewable; constraints live in the schema (checks,
unique indexes, foreign keys) and are mapped to API errors. Migrations only
move forward; upgrades are "back up, start the new version" (docs/upgrade.md).
