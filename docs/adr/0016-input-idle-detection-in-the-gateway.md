# 0016. Input-idle detection in the gateway

Status: Accepted (2026-12-08)

## Context
Keepalive (v0.1) expires sessions nobody has *open*. Organizations also want
to disconnect a browser that is open but unused: a forgotten tab on a shared
machine, or a licence-bound app. Selkies streams video to an open tab
whether or not anyone is there, and reports no input events. Spike
[S6](../spikes/s6-idle.md) found that client input travels as text messages
with fixed prefixes on the same WebSocket as everything else.

## Decision
- The gateway inspects the **client→server** direction of desktop
  WebSockets. It reads frame headers incrementally, unmasks only the first
  bytes of text frames, and reports input messages (`m`, `kd`, `js`, …) for
  controller streams to the session tracker (at most once a second). It
  never buffers or alters the stream. On anything unexpected (an unmasked
  frame, a parse error) it stops inspecting that connection; the stream is
  never cut.
- It strips `Sec-WebSocket-Extensions` on upgrade, so frames are not
  compressed and stay readable. The extra bandwidth is limited to the small
  client→server messages: video is binary and already compressed.
- The `idle_disconnect` policy (seconds; 0 = off; minimum 60) is enforced by
  the reaper. Past it, the gateway records an *idle cut* for the session,
  closes its streams, and refuses reconnects with desk cookies issued before
  the cut. Reopening from the dashboard gets a fresh link. The session keeps
  running, and the keepalive countdown starts.

## Consequences
Detection depends on Selkies' client protocol. A future client that
compresses or renames its messages would make every session look idle. The
classifier is therefore unit-tested against the known prefixes, and the
Selkies version is pinned per image. Viewers never count as activity.
Reading message types, not content, does not expose what users type beyond
the fact that they typed.
