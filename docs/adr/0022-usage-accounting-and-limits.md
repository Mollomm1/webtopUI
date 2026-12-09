# 0022. Usage accounting and limits

Status: Accepted (2026-12-09)

## Context
Organizations want to cap how long people use desktops (classroom hours,
paid contractor time, shared GPU hosts) and to report on use. Phase 1 only
had a per-session time limit and keepalive. A session's wall-clock lifetime
is the wrong measure, because paused and stopped sessions use nothing.

## Decision
- **Running time** is what counts: the time a session is `ready`. The store
  writes spans to `session_usage` whenever a session's state changes. A span
  opens when the session becomes ready and closes when it leaves that state.
  At start, spans are repaired against the sessions table. The migration
  seeds one span per pre-0.4 session so reports have history.
- **Limits** are policy settings: `usage_hours_day`, `usage_hours_week`,
  `usage_hours_month` and `usage_hours_total` (0 = none), at system, group
  and workspace scope.
- **Who the time counts against** is `usage_limit_scope`:
  - `user`: each user's own time across all sessions.
  - `group`: a pool shared by everyone whose limit comes from the same
    group. The pool is the group whose settings set the limit. It is stored
    on the session (`usage_pool`) at launch, so the time keeps counting
    there even if memberships change.
- **Periods**:
  - They follow `WEBTOPUI_USAGE_TIMEZONE` (UTC by default).
  - Weeks start on Monday; months start on the 1st.
  - "Total" never resets.
- **Enforcement**:
  - Limits are read from the **current** settings of the session's user,
    groups and workspace, not from the policy frozen at launch, unlike
    other policies (ADR 0007). A limit set or lowered later therefore also
    covers sessions that are already running.
  - Launch, start and resume answer `403 usage_limit` with the period and
    when it resets.
  - Every minute, ready sessions over a limit are **stopped**, not
    terminated, so no work is lost. The stop is a session event with the
    reason `usage_limit`.
  - Users see their limits on the dashboard (`GET /account/usage`).
    Admins see any user's limits (`/admin/users/{id}/usage`).
- **Reports** (`reports.view`): usage grouped by user, workspace, image,
  group or day, and concurrency (peak and average per hour or day, swept
  from the spans). Each report is available as JSON or CSV. CSV cells that
  a spreadsheet would read as formulas are prefixed with `'`.
- **Prometheus** `GET /metrics`:
  - Access: a bearer token (`WEBTOPUI_METRICS_TOKEN`) or the
    `metrics.view` permission.
  - Metrics: session counts by state, sessions created, stream connections,
    running seconds, users, workspaces, recordings, egress gateway health,
    SIEM delivery, and Go runtime stats.
  - The values come from a few aggregate queries per scrape.

## Consequences
- **Limits are enforced up to a minute late.** That is acceptable for
  hour-scale limits.
- **Group pools follow policy resolution.** The pool is the
  highest-priority group that sets the limit. A user in two limited groups
  draws from one pool only.
- **A session's time stays in the pool it launched with.** A session
  started before its group set a pooled limit keeps counting against its
  user, not against the new group pool.
- **The group report counts current memberships.** A user's time appears
  under each group they belong to now, so its rows can add up to more than
  the total.
