# S6: Input-idle detection

Date: 2026-12-08. Image: `lscr.io/linuxserver/webtop:ubuntu-xfce`
(Selkies 2.3.0).

## Question
How can the manager tell that nobody is *using* a session (no keyboard,
mouse, touch or gamepad input) while a browser still has it open and video
is still flowing? Selkies has no idle signal of its own, and the audit
webhook reports only connects and transfers.

## Method
The client→server WebSocket messages of the Selkies web client were logged
while the desktop was idle, while it was used, and while the tab was hidden.
The gateway already proxies that WebSocket, so it was then checked whether
the gateway can classify those messages without breaking the stream.

## Results
- **The client→server direction is small text frames.** Input messages have
  fixed prefixes:

  | Prefix | Meaning |
  |---|---|
  | `m`, `m2` | pointer move / relative move |
  | `kd`, `ku`, `kr` | key down, key up, keyboard reset |
  | `kh` | key heartbeat (sent while a key is held) |
  | `js` | gamepad |
  | `sf`, `sfe` | touch / scroll |
  | `co` | clipboard sent to the desktop |
  | `p` | pointer lock |

- **Not input**: `_stats*`, `_f`, `pong`, `r` (resize), `SETTINGS`,
  `START_*`/`STOP_*`, `REQUEST_*`, `cr`, `_gz`, `_crf` and `_arg_fps`. An idle
  client sends these continuously: stats about once a second and pongs. So
  traffic volume is no signal; only the message type is.
- **Frames are masked** (client→server always is) and usually unfragmented.
  Only the first bytes of each text frame need inspecting.
- **Compression would hide them**: Chromium offers `permessage-deflate`. If
  the gateway removes `Sec-WebSocket-Extensions` from the upgrade request,
  Selkies answers without compression and the stream works unchanged.
- **Viewers** send stats and pongs too, but their input is dropped by
  Selkies, so it must not count as activity.

## Decision
- The gateway strips `Sec-WebSocket-Extensions` on upgrade. It wraps the
  hijacked client connection with an incremental frame parser
  (`internal/gateway/wsinspect.go`) that reads frame headers, unmasks only the
  first bytes of text frames, and reports input for **controller** streams.
  Reports go to the session tracker at most once a second.
- The parser fails open: an unmasked or malformed frame stops inspection for
  that connection, never the stream. A connection's open time counts as
  input, so a browser that never sends any is still timed from when it
  connected.
- The `idle_disconnect` policy (seconds, 0 = off, minimum 60) is enforced by
  the reaper. When the last input is older than that, the gateway records an
  *idle cut* for the session, closes its streams, and records an
  `idle_disconnect` event.
- The cut refuses WebSocket upgrades on desk cookies issued before it
  (millisecond precision). An idle tab therefore cannot reconnect by itself.
  Opening the session again from the dashboard issues a fresh link and
  works. The session itself keeps running, and the keepalive countdown starts.

Unit tests cover the classifier and the parser (byte-by-byte and whole
frames, fragmented, control, binary and 70 KB frames). A gateway test checks
that controller input moves the tracker, that viewer input and non-input do
not, and that a cut refuses a reconnect with an old cookie but not a new one.
Spike results and the decision are in
[ADR 0016](../adr/0016-input-idle-detection-in-the-gateway.md).
