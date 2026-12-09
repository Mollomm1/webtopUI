# 0020. Session recording with Selkies' own recorder

Status: Accepted (2026-12-09)

## Context
Compliance teams want a video of what happened in some sessions (contractors,
privileged access, exams). It must not depend on someone watching, must
survive manager restarts, and must be stored somewhere the desktop user
cannot reach. Every play and download must be audited. Spike S5
([result](../spikes/s5-recording.md)) found that Selkies 2.3 records the
display itself through its "computer use" API, as fragmented MP4, with or
without a client.

## Decision
- **Policy**: `recording` (on/off), `recording_retention_days` (0 = keep)
  and `recording_notice` (show users a "this session is recorded" banner;
  on by default), at system, group and workspace scope. They are not launch
  settings, and a user cannot turn them off.
- **Recorder**: every session gets `PIXELFLUX_CU_TOKEN`, an HMAC of the
  session ID that only the manager can compute. Recorded sessions also get
  `PIXELFLUX_RECORD_DIR=/var/lib/webtopui/recordings`, created owned by the
  desktop user. The manager calls `POST /record_start` with
  `{"path": "<recording id>.mp4", "fps": <fps>}` on the session's container
  address, never through the gateway.
- **Fail closed**:
  - A recorded session is marked ready only after recording starts; if it
    cannot start, the launch fails. Start and resume behave the same way.
  - A watchdog (every 30 s) asks `/record_status`. A stopped recorder is
    recorded as `recording.interrupted` (session event and audit log) and
    restarted.
  - A session whose recorder cannot be restarted is paused.
- **Segments**:
  - Recording is cut into segments (`segment_minutes`, 30 by default) and
    stopped before pause, stop and terminate. Each segment is a row in
    `session_recordings` with `seq`, duration, frames, size and resolution.
  - A finished segment is copied out of the container through the Docker
    archive API into `<data dir>/recordings-spool`, deleted from the
    container, then stored in the background with retries.
  - At start, segments that were spooled but not stored are stored again.
    Segments that were open are adopted, saved or marked failed.
- **Storage** (`recording_storage` in server settings; `recordings.manage`):
  - `local`: the data volume.
  - `s3`: any S3-compatible bucket. A small SigV4 client is built in, with
    no AWS SDK. The secret is sealed, as other secrets are.
- **Object names** come from a path template with `{username}`, `{user_id}`,
  `{session_id}`, `{workspace}`, `{date}`, `{yyyy}`, `{mm}`, `{dd}`,
  `{seq}` and `{recording_id}`. A template must make names unique, and
  values are reduced to safe path segments.
- **Retention**: a segment's `expires_at` is set from the session's policy
  when it is stored. A reaper deletes expired videos every 10 minutes and
  audits `recording.delete` with the reason `retention`. The row stays,
  as `deleted`, so the audit trail keeps its metadata.
- **Access**:
  - `recordings.view` lists recordings and plays them.
  - `recordings.download` downloads them.
  - `recordings.manage` deletes them and sets storage.
  - The roles are separate, so an auditor can watch without being able to
    take copies.
  - Play and download links are signed, one-hour URLs bound to the caller
    (user or API key) and the mode. Each link issued is audited
    (`recording.play`, `recording.download`). The media endpoint checks the
    permission again and serves byte ranges, so the browser's player can
    seek.
- **The gateway refuses the computer-use and recording routes**
  (`/computer-use`, `/record_*`, `/api/recording`) to browsers, in every
  spelling, so a participant's own bearer token cannot reach them.

## Consequences
- **No sound.** Selkies' audio-capable recorder writes into the user's
  Desktop folder, where the user can read or delete it.
- **The recorder runs inside the session.** A determined desktop user can
  find the token in the Selkies process environment and stop recording.
  That is detected within 30 s, audited and undone (or the session is
  paused), but up to 30 s of activity can go unrecorded. The threat model
  records this.
- **Damage-driven capture keeps idle sessions cheap.** Videos run at their
  real time scale; the idle tail before a stop is not in the file.
- **Thumbnails reuse the same API.** The dashboard asks
  `{"action":"screenshot"}` for ready sessions (cached for 20 s, at most
  four at once).
