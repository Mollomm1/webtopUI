# 0014. Session sharing through Selkies secure mode

Status: Accepted (2026-12-08)

## Context
Teams want to show a desktop to a colleague, hand control to them, give a
guest a temporary link, or let an admin watch or take over a session. In
v0.1 every connection used the session's single Basic-auth credential, which
the gateway injects, and Selkies' own sharing was forced off. Spike
[S2](../spikes/s2-secure-mode.md) showed that Selkies' secure mode supports
per-client tokens with roles, exclusive input and instant revocation.

## Decision
- Every session runs in secure mode: a random master token per session, and
  one Selkies token per **participant**. The owner is a controller.
  Participants are:
  - a user share;
  - a link share, with or without sign-in;
  - an admin shadow, which can view or take over (`mk_control`).

  Tokens are stored sealed (AES-GCM with the session ID as associated data).
  The manager provisions the whole table after start/resume and whenever a
  participant changes.
- The **gateway stays the gatekeeper**. A connect ticket names the session,
  the login (if any) and the participant, and the desk cookie is bound to
  them. On every request and WebSocket upgrade the gateway re-checks that
  the login is alive and the participant active (cached 5 s), and forwards
  only that participant's token. Revoking a share removes the token from
  Selkies, which closes the client in milliseconds, and closes the gateway's
  connections for that participant.
- **Policy decides what may be shared**: `sharing` (off/view/control),
  `sharing_links`, `sharing_guest_links` and `sharing_max_lifetime`, set per
  system, group or workspace and frozen at launch. Sharing is off by default.
- Links are random 32-byte tokens shown once. Only their SHA-256 is stored.
  The token stays in the URL fragment (`/share#…`), so it never reaches a log.
  A link that requires sign-in sends the visitor through the login page.
- Selkies' own sharing UI, collaboration mode and extra player slots stay off
  and locked. Viewers join beside the owner (`SELKIES_ENABLE_SHARING=true`)
  instead of taking the stream.
- Admin shadowing needs `sessions.shadow`. It is a participant like any
  other, lasts at most 4 hours, and is recorded in the session timeline and
  the audit log.

## Consequences
Sessions started before v0.2 have no tokens and cannot be shared until they
are relaunched. Every share adds a Selkies client and its own encode, so
viewers cost CPU like the owner does. A participant with a shell in the
session could read the master token from the environment. It is not
an isolation boundary *inside* one desktop: it only separates the browsers
connected to it.
