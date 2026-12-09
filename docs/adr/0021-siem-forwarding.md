# 0021. SIEM forwarding: polled cursors over the audit log

Status: Accepted (2026-12-09)

## Context
Security teams want the audit trail in their SIEM, not only in the console.
The usual inputs are syslog (RFC 5424), Splunk's HTTP Event Collector and a
plain HTTPS webhook. The events already live in two append-only tables with
increasing ids: `audit_log` (API actions, logins) and `session_events`
(launches, state changes, desktop audit events, blocked web requests). A
collector can be down for hours, and nothing may be lost when it comes back.

## Decision
- **Sinks** (`siem_sinks`) are configured in the console, never in the
  config file: kind `syslog`, `splunk_hec` or `http`, a config object, and a
  secret sealed like other secrets (associated data `siem-sink`, never
  returned, only `secret_set`). `siem.manage` edits them, `settings.view`
  reads them. Changes take effect at the next poll.
- **One event shape for every sink** (`internal/siem.Event`):

  ```json
  {"type": "audit", "id": 812, "time": "2026-12-09T10:04:05.123456Z",
   "host": "webtopui-1", "action": "session.terminate",
   "actor": {"id": "6f1c…", "name": "alice"}, "target": "k3j9…",
   "ip": "203.0.113.7", "session_id": "k3j9…", "data": {"owner": "bob"}}
  ```

  - `type`: `audit`, `session_event` or `test` (the console's *Test*
    button). `(type, id)` is unique, so receivers can deduplicate.
  - Session events: `action` is the event type (`started`, `error`, …),
    `target` and `session_id` are the session, `ip` comes from `data.ip`.
  - Audit entries: `session_id` is the target of `session.*` actions or
    `data.session_id`.
  - `actor.id` is null for API keys (`api-key:<name>`) and the system.
  - `time` is UTC with microseconds; `host` is the manager's host name.
- **Transports**:
  - *syslog*: RFC 5424, `APP-NAME` `webtopui`, `MSGID` the action (32
    characters at most), no structured data, and the event JSON as `MSG`.
    UDP sends one datagram per event (8 KiB at most). TCP and TLS (RFC 5425)
    use octet counting (RFC 6587), 64 KiB at most. An event too large loses
    its `data` first (`{"_truncated": true, "_size": n}`). The facility is
    `auth` (4) for authentication and credential events, `log audit` (13)
    for other audit entries and `user` (1) for session events. The severity
    is `warning` for failures, denials, blocks and errors, `notice` for
    authentication, administrative changes, deletions and privileged session
    actions (exec, shadow, terminate), and `informational` otherwise.
  - *splunk_hec*: `POST <url>/services/collector/event` with
    `Authorization: Splunk <token>`. The body holds newline-separated
    `{"time", "host", "source", "sourcetype", "index", "event"}` objects.
    `source` defaults to `webtopui`, `sourcetype` to `webtopui:audit`, and
    an empty `index` uses the token's default.
  - *http*: `POST` a JSON array of events. `auth` is `none`, `bearer`
    (`Authorization: Bearer <secret>`) or `hmac`
    (`X-Webtopui-Signature: sha256=<hex HMAC-SHA256 of the body>`, the
    GitHub webhook convention). Every request carries
    `X-Webtopui-Timestamp` (Unix seconds), which the signature does not
    cover.
  - HTTP sinks do not follow redirects (they would resend credentials), and
    a request carries at most about 900 KB. `tls_skip_verify` exists for
    testing.
- **Delivery by cursor**:
  - Each sink stores the last `audit_log.id` and `session_events.id` it
    received. A new sink starts at the ids its tables' sequences last handed
    out, so it only gets new events. It does not start at `max(id)`, which
    lags when the newest rows were deleted (session events go with their
    session).
  - Every 2 s (sooner after `Forwarder.Kick`), the forwarder reads up to
    500 rows past each cursor, sends them ordered by time, then advances the
    cursors and `sent_total`. A sink catches up at up to 20 batches per run.
  - A failure keeps the cursors and records `last_error` and
    `last_error_at`. The sink then waits 2 s, 4 s, 8 s, …, at most 5 min.
    Delivery is therefore at least once, in id order per table.
  - Ids come from sequences, so an insert still committing can sit below a
    visible row. Rows stop at the first id gap until the row after it is
    10 s old. After that the gap counts as a rolled-back insert and is
    skipped.
  - Disabling a sink pauses it: it catches up when enabled again. Turning on
    `include_session_events` starts the session events from now, not from
    the backlog.
  - `pending` is the newest ids minus the cursors. This is an estimate:
    gaps make it count a little high.
- The forwarder is one goroutine in the manager. Each sink delivers in its
  own goroutine, so a slow collector does not hold up the others. It keeps
  no state outside the database apart from backoff timers.

## Consequences
No events are lost while a collector is down, and no queue or outbox table
is needed. The cost is one indexed query per sink every 2 seconds.
Receivers must tolerate duplicates after a failure, and can drop them by
`(type, id)`. An insert whose transaction stays open more than 10 s after a
later row commits can be skipped. Syslog has no acknowledgements: a UDP or
TCP write that the kernel accepts counts as delivered.
Purging `audit_log` or `session_events` below a lagging sink's cursor drops
those rows for that sink. With several managers (Phase 4), only one may run
the forwarder, or each sink would receive every event several times.
