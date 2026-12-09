# Internal security review: the session gateway

Date: 2026-12-09 (v0.4). Scope: `internal/gateway` (ticket exchange, desk
cookies, HTTP and WebSocket proxying to session containers, idle tracking),
and how it meets the Phase 3 additions: the Selkies computer-use API used
for recording and thumbnails, egress-controlled sessions and the
`/metrics` endpoint. Out of scope: the dashboard API (reviewed with ADRs
0013 and 0017), the egress proxy (see [threat-model.md](threat-model.md)),
and Selkies itself.

## Method
- Read the gateway code line by line against
  [ADR 0004](../adr/0004-per-session-origins.md) and
  [ADR 0014](../adr/0014-sharing-through-selkies-secure-mode.md). Every
  input a browser controls was listed: host, path, query, cookies,
  `Authorization`, `Upgrade`/`Connection`, WebSocket frames.
- Followed each input to its sink: the routing decision, the upstream
  request, response headers, cookie jars, the idle tracker and stream
  bookkeeping.
- Checked the result against the unit tests in `gateway_test.go`, which
  cover tickets, desk cookies, path-mode cookie scoping, revocation,
  secure-mode headers, logout and idle cut-off. Added tests and a fuzz
  target where something was untested.
- Probed G1 on a running stack (Docker 29, Selkies 2.3) with curl: the
  manager-only routes in many spellings, with the session's real
  computer-use token (see [testing.md](../testing.md#other-phase-3-checks)).

## What holds
- **Tickets**: 32 random bytes, single use (deleted even when the session
  does not match), 60 s, bound to the session. The connect response sets
  `Referrer-Policy: no-referrer` and `Cache-Control: no-store`, and its
  redirect carries the Selkies token only in the fragment.
- **Desk cookies**:
  - HMAC-signed with a purpose string ("desk"). They bind the session,
    user, dashboard login, participant, role and issue time, and expire
    after 12 h.
  - They are `HttpOnly`. Over HTTPS they carry the `__Host-` prefix in
    subdomain mode and `__Secure-` in path mode.
  - Every request re-checks:
    - the login (cached 10 s);
    - the participant (cached 5 s);
    - for owner cookies, that the session still belongs to that user.
  - Logout, disabling a user, revoking a share, stopping or pausing a
    session and idle disconnect all cancel open WebSocket streams.
- **Header hygiene**:
  - `Proxy-Authorization` and `Selkies-Authorization` are removed.
  - Client `X-Forwarded-*` headers are dropped (`httputil` `Rewrite`)
    before the gateway sets its own.
  - webtopUI's cookies are removed from upstream requests, and a
    container's `Set-Cookie` for those names is dropped. Container cookies
    lose `Domain` and are path-scoped in path mode.
  - CORS headers from the container are removed. `frame-ancestors` is
    forced to the dashboard.
- **Upstream target**: it comes only from the manager's session record (the
  container address on its own network), never from the request, so the
  gateway cannot be turned into an open proxy. The upstream transport
  ignores proxy environment variables.
- **Denial of service**:
  - Tickets are only created by authenticated dashboard calls, and expired
    ones are purged on each issue.
  - The login and participant caches are capped at 10,000 entries.
  - The server sets `ReadHeaderTimeout` (15 s), `IdleTimeout` and
    `MaxHeaderBytes` (64 KiB). Upstream response headers time out after
    60 s.
- **Error pages** escape their message and are served with
  `default-src 'none'`.

## Findings

| # | Severity | Finding | Status |
|---|---|---|---|
| G1 | Medium | Manager-only Selkies routes were reachable through the gateway | **Fixed** in v0.4 |
| G2 | Medium | Path routing shares the dashboard origin, including for admin shadows | Accepted; documented |
| G3 | Low | A shadow outlives its admin's permission | Accepted for v0.4 |
| G4 | Low | Plain HTTP drops cookie prefixes | Accepted (testing only) |
| G5 | Info | The connect ticket is in a query string | Accepted |
| G6 | Info | Idle detection trusts the client | Accepted (by design) |

### G1: manager-only Selkies routes reachable through the gateway (fixed)
In secure mode the gateway forwards a browser's own
`Authorization: Bearer …` header, because Selkies decides the participant's
role from it. Selkies 2.3 also accepts a bearer token on its computer-use
routes, which inject input, take screenshots and control recording. Those
routes were therefore reachable through the gateway by anyone holding the
session's computer-use token.

That token is not given to browsers. But the desktop user can read it from
the Selkies process, and could pass it to a view-only participant, who would
then gain control, or use it to stop recording from outside the desktop.

**Fix**: the gateway refuses `/computer-use`, `/api/computer-use`,
`/record_start`, `/record_stop`, `/record_status` and `/api/recording` with
403 before any proxying. The check runs on both the raw and the decoded
path, after:
- repeated percent-decoding, lowercasing and backslash folding;
- cutting `;` parameters and dot-segment cleaning.

It applies relative to the session base and at any depth.

`TestManagerOnlyPath` covers the spellings, and `FuzzManagerOnlyPath`
asserts that no input which a lenient server would route to one of these
endpoints is let through (230,000 executions, no failures). The manager
itself calls these routes on the container's address, not through the
gateway.

### G2: path routing shares the dashboard origin (accepted, documented)
In path mode a desktop's web client is served from the dashboard's origin. A
user who can modify that client (sudo in the desktop, or a custom image)
can run script in the dashboard origin for anyone who opens the desktop. The
risk is largest for an **administrator who shadows** the session: such
script can read the CSRF token from `/api/v1/auth/me` and call the API as
that administrator.

This is the known trade-off of ADR 0004. The console already warns on
workspaces that allow sudo, and install.md says to use path routing only
when all users are trusted. v0.4 adds the shadowing case to the threat
model and to SECURITY.md.

**Recommendation**: use subdomain routing anywhere shadowing or sharing is
used.

### G3: a shadow outlives its admin's permission (accepted for v0.4)
A shadow participant stays valid until it is ended, revoked or reaches its
4-hour lifetime. If the admin loses `sessions.shadow` (a role or group
change), open shadows are not revoked.

Disabling or deleting the admin, or changing their password, does end them,
because those actions end the admin's logins and the gateway re-checks the
login.

**Recommendation**: revoke a user's shadows when their permissions shrink.
Until then, revoke them from the session page.

### G4: plain HTTP drops cookie prefixes (accepted, testing only)
Without HTTPS, cookies cannot use the `__Host-` or `__Secure-` prefixes. A
session origin could then plant a cookie for the parent domain named like
the desk cookie of another session. That cookie fails signature
verification (it is bound to its session), so the victim is only refused
(denial of service). Plain HTTP is documented for `localhost` only.

### G5: the connect ticket is in a query string (accepted)
`?t=` can appear in the access log of a reverse proxy in front of webtopUI.
It is single use and valid for 60 s, and redeeming it needs nothing else, so
a log reader would have to win a race with the browser. The fragment-only
Selkies token is not logged.

### G6: idle detection trusts the client (accepted, by design)
A client can send synthetic input frames to look active. Idle disconnect is
a resource control, not a security boundary. Usage limits (v0.4) cap
running time no matter what a client sends.

## Phase 3 surfaces checked
- **Egress-controlled sessions** do not change the gateway path: browsers
  still reach the container only through the gateway. The container's own
  traffic goes through the egress proxy, never through the gateway.
- **The new manager-side listeners** (the egress proxy on `:3128` and DNS
  on `:53`):
  - They listen inside the manager container. Compose does not publish
    them.
  - They serve only source addresses registered to a live, egress-controlled
    session, so other containers on the manager's networks are refused.
  - They are not reachable through the gateway, which only proxies to
    container addresses.
- **`/metrics`** is served by the dashboard handler, not on session origins.
  It needs a bearer token (compared in constant time) or the `metrics.view`
  permission. Session origins cannot call it with the viewer's cookies:
  dashboard cookies are host-only and `__Host-` prefixed.
- **Recording media links** are signed, bound to the caller and the mode,
  and expire after one hour. The media endpoint checks the permission again
  on every request. They are served from the dashboard origin with
  `Content-Disposition` set, so a video cannot run as a page.
