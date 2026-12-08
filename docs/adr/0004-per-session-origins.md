# 0004. One browser origin per session; path routing as a fallback

Status: Accepted (2026-12-08, PLAN §5.3 and §9.3)

## Context
A session container runs code the user controls, often with sudo. Its web
client (the Selkies page) is served by the container. If that page shared the
dashboard's origin, a user could modify it and run script with the dashboard's
cookies and API access: for an administrator's session, that is full control.

## Decision
- **Subdomain routing is the default**: every session is served from
  `<session-id>.<session_domain>`. The dashboard never shares cookies with it.
- The dashboard opens a session with a **one-time ticket** (random, 60 s,
  single use, bound to the session, user and dashboard login). The session
  origin exchanges it for a **host-only cookie** (`__Host-` prefixed over
  HTTPS, HttpOnly, signed with HMAC, bound to the session and login, 12 h).
  Every request checks that the login still exists (cached 10 s) and that the
  user owns the session; logging out closes the desktop streams opened under
  that login.
- The gateway injects the container's basic-auth header; users never see
  container credentials. It strips webtopUI's cookies before forwarding, drops
  `Set-Cookie` attempts for them and makes container cookies host-only, and
  sets `frame-ancestors` so only the dashboard can embed a desktop.
- The dashboard API accepts state-changing requests only from the dashboard
  origin (Origin / Sec-Fetch-Site check plus a CSRF header), so a session
  origin cannot drive it even though both are same-site.
- **Path routing** (`/s/<id>/`, `SUBFOLDER` set in the container) remains for
  installs without wildcard DNS. It uses the dashboard login directly, scopes
  container cookies to the session path, and the admin console warns on every
  workspace that allows sudo.

## Consequences
Subdomain routing needs wildcard DNS and a wildcard certificate (ACME DNS-01,
a self-signed CA, or a proxy that has one). Session origins are same-site with
the dashboard, which is why the API relies on Origin checks and `__Host-`
cookies rather than SameSite alone. Plain HTTP weakens this (no `__Host-`
prefix) and is only meant for `localhost` testing.
