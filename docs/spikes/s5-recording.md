# S5: Session recording

Date: 2026-12-09. Image: `lscr.io/linuxserver/webtop:ubuntu-xfce`
(Selkies 2.3.0, the Rust "pixelflux" server).

## Question
How can webtopUI record what happens on a session's screen into a file an
auditor can download and play, without a browser being connected? Can it
record sound? What does it cost? The roadmap item assumed Selkies'
recording socket and an ffmpeg muxer in the manager.

## Method
Selkies 2.3's environment variables and HTTP routes were read from the
binary and its documentation, then exercised against a running webtop:
recording with no client connected, with a client streaming, while idle and
while windows moved (xdotool), across a `docker pause`, after `kill` of the
recorder, and with the file copied out through the Docker archive API.

## Results
- **Selkies 2.3 has its own recorder**, reached through the "computer use"
  API. Setting `PIXELFLUX_CU_TOKEN=<token>` enables, on port 3000, with
  `Authorization: Bearer <token>` (no basic auth needed):
  - `POST /record_start` with `{"path":"<file name>.mp4","fps":10}` (also
    `display`, `bitrate_kbps`). `path` must be a bare file name; the file is
    written to `PIXELFLUX_RECORD_DIR`, which must exist and be writable by
    the desktop user (uid 911). An absolute path is refused ("is not a file
    name").
  - `POST /record_stop` returns the final statistics with `"stopped":true`.
  - `GET /record_status` returns `active`, `frames`, `duration_s`, `bytes`,
    `path`, `width`, `height`, `files[]`, `error` and `mode: own-capture`.
  - `POST /computer-use {"action":"screenshot"}` returns
    `{"data":"<base64 PNG>"}` at full resolution in about 34 ms. Other
    actions inject input (click, type, key).
- **Output**: fragmented MP4 (one `moof`/`mdat` per frame), H.264 `avc1`,
  timescale 90000, wall-clock timestamps. It is crash-safe: a file cut short
  by a killed recorder or container still plays up to the last fragment.
- **Capture is damage-driven**: frames are encoded when the screen changes
  (a burst of about 7 frames per change at 10 fps). An idle desktop costs
  almost nothing; timing stays correct because timestamps are wall-clock. The
  idle time after the last change before `record_stop` is not in the file.
  Sizes observed: ~0.3–2 MB per minute of office-style work at 10 fps.
- **The recorder does not need a client**: it captures the X display itself,
  whether or not a browser is streaming.
- **`docker pause` freezes it** (like everything in the container); the
  manager stops the segment before pausing and starts a new one on resume.
- **Sound**: `PIXELFLUX_RECORD_AUDIO` expects a PulseAudio socket path, and
  `/record_start` records video only. A second route, `/api/recording`
  (GET status, POST start, DELETE stop; it accepts the computer-use token),
  can mux audio, but it writes only inside the file-manager directory
  (`/config/Desktop`), where the desktop user can see and delete the file,
  and it shares state with `/record_start`. Not used.
- **`PIXELFLUX_RECORDING_SOCKET`** (the roadmap's "recording socket") is a
  raw H.264 elementary-stream tap with no container or timestamps. Muxing it
  in the manager would need a per-session reader and an MP4 writer for no
  gain over the built-in recorder. Not used.
- **Copying out**: `GET /containers/{id}/archive?path=…` streams the file as
  a tar from a running, paused or stopped container; ~1 s for 100 MB on the
  test host.
- **The desktop user can reach the API**: the token is in the environment of
  the Selkies process, which runs as the desktop user, so a user who looks
  for it can call `/record_stop` or delete the file in the recording
  directory. The manager's watchdog notices a stopped recorder within 30
  seconds, records `recording.interrupted` in the audit log and starts a new
  segment; a session whose recording cannot be restarted is paused.
- **The gateway must refuse the API**: in secure mode it forwards a
  browser's own `Authorization: Bearer` header to the container, so a
  participant could call these routes with a guessed or leaked token. It now
  refuses them by path (see docs/security/gateway-review.md).

## Decision
Record with Selkies' own recorder through `/record_start` (video only) into
`/var/lib/webtopui/recordings` inside the container, cut segments (30
minutes by default), copy each one out through the Docker archive API, and
store it on the data volume or in an S3-compatible bucket. See
[ADR 0020](../adr/0020-session-recording.md). Sound and tamper-proof capture
from outside the container stay open.
