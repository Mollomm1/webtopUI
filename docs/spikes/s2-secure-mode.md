# S2: Selkies secure mode and sharing tokens

Date: 2026-12-08. Image: `lscr.io/linuxserver/webtop:ubuntu-xfce`
(Selkies 2.3.0, Rust server, as shipped by LinuxServer).

## Question
Can the manager decide who views and who controls a session (the owner,
users it is shared with, guests holding a link, an admin shadowing it)? Can it
take that access away at once, without restarting the desktop or touching the
owner's stream?

## Method
A webtop container was started with `SELKIES_MASTER_TOKEN` set. Token tables
were posted to it directly, and then through the manager. WebSocket clients
(Node and Chromium) connected with different tokens. Revocation and container
restarts were timed, and the audit webhook was captured with a small HTTP
sink.

## Results
- **Secure mode** is switched on by `SELKIES_MASTER_TOKEN`. HTTP Basic auth
  (`CUSTOM_USER`/`PASSWORD`, which the gateway injects) still guards every
  request, so the two layers stack. The static client loads with Basic auth
  alone. Every API route and the stream need a session token on top.
- **Provisioning**: `POST <base>api/tokens` replaces the whole table. The body
  is `{"<token>": {"role": "controller"|"viewer", "slot": null, "mk_control": bool}}`.
  It needs Basic auth in `Authorization` and the master token in
  `Selkies-Authorization: Bearer …`. A request carries only one
  `Authorization` header, which Basic auth already uses. The answer is
  `200 OK`, and `GET` is `405`.
- **Client side**: the page is opened as `<base>#token=<token>`. The fragment
  never reaches a server log. The client offers the token as a WebSocket
  subprotocol (`selkies.token.<base64url>`) and sends it as `Bearer` on
  fetches. It also mirrors it into a `selkies_token` cookie scoped to
  `<base>/api/`. A bad token closes the socket with `4001`. A viewer gets
  `MK_ACCESS,0`, and its input is ignored server-side.
- **Revocation**: posting a table without a token closes that client with
  `4002 Token revoked` within about 6 ms. Other clients are not disturbed.
- **Restart**: after `docker stop`/`start` the table is empty and no client
  streams until a table arrives. The manager must provision again after every
  start or resume.
- **Several clients**: with `SELKIES_ENABLE_SHARING=false` a second page takes
  the stream from the first ("new primary client connected"). With `true`,
  pages join side by side. Selkies' own sharing links and collaboration
  (`SELKIES_ENABLE_SHARED`, `SELKIES_ENABLE_COLLAB`, extra player slots) are
  separate switches and can stay off.
- **Connection throttle**: Selkies refuses a WebSocket that arrives within
  about one second of the previous one from the same address. It closes it
  with `4029 Rate limited: reconnecting too quickly`, whatever the token, and
  ignores `X-Forwarded-For`. Every browser reaches Selkies through the
  gateway, so two people opening the same session in the same second
  collide, and the second client connects on its retry.
- **`mk_control: true`** gives one token exclusive keyboard and mouse.
  Everyone else becomes read-only until a table drops it. This is what an
  admin "take over" needs.
- **Audit webhook**: `SELKIES_AUDIT_WEBHOOK_URL` and `_TOKEN` make Selkies
  post JSON such as
  `{"event":"session.connect","role":"viewer","slot":null,"transport":"websockets","ts":"…"}`.
  Disconnects add `duration_s`. Clipboard and file transfers send
  `clipboard.*` and `file.*` events with metadata only. The token arrives as
  `Authorization: Bearer …`. A container on a session network reaches the
  manager at that network's gateway address.

## Decision
Every session launched from v0.2 runs in secure mode
([ADR 0014](../adr/0014-sharing-through-selkies-secure-mode.md)):

- The manager generates a master token and an owner token per session and
  stores both sealed in the database.
- Each share or shadow is a *participant* with its own token. The owner and
  participants are provisioned after every start and resume, and whenever a
  share is created, revoked or expires.
- The gateway decides which token a browser gets. Its connect ticket carries
  the participant ID, and the desk cookie is bound to that participant, so a
  revoked participant's reconnect is refused at the gateway as well.
- Selkies sharing is on (`SELKIES_ENABLE_SHARING=true|locked`), so viewers
  join beside the owner. Selkies' own sharing UI, links, collaboration and
  player slots stay off and locked.
- The audit webhook is enabled on a separate plain-HTTP listener
  (`webhook_listen`, default `:8082`), reachable only from session networks.
  Each session has its own token.

Sessions started before v0.2 keep working but cannot be shared
(`ErrNotSecure`); relaunching them enables sharing.
