# 0027. Roaming profiles: archives in S3, host volumes as a cache

Status: Accepted (2026-12-09)

## Context
A persistent profile is a Docker volume holding the user's `/config`. A
volume lives on one host. With several hosts (ADR 0024), a user with a
profile can only run on the host that has it: if that host is full,
draining or gone, the user cannot launch, and losing the host loses the
profile.

PLAN.md proposed tar archives in object storage, restored before the
desktop starts. Recording storage (ADR 0020) already talks S3.

## Decision
- **Per workspace.** `profile_storage` is `host` (default, as before) or
  `s3`. With `s3`, each user's profile of the workspace is one object:
  `<prefix>/<user id>/<workspace id>.tar.gz`.
- **One store per installation** (Settings → Roaming profiles,
  `/admin/profile-storage`): endpoint (empty = AWS), region (default
  `us-east-1`), bucket, access key, secret (sealed with the secret key,
  AAD `profile_storage`), path-style addressing, key prefix (default
  `profiles`), size limit (default 2048 MB, up to 100 GB) and excluded
  paths under `/config` (default `.cache`, `.local/share/Trash`,
  `.config/rclone`; up to 64 relative paths). `POST
  /admin/profile-storage/test` checks the bucket.
- **The `profiles` table** records each profile's storage, the host whose
  volume holds the newest copy, object key, size, SHA-256, version and
  status (`ok`, `syncing`, `error`).
- **Save.** When a session stops, and when an ended session is cleaned up,
  the manager stops the container (for a consistent copy), reads `/config`
  with Docker's archive API, drops excluded paths, enforces the size limit
  on the uncompressed bytes, gzips (fastest level) and streams the result
  to S3. On success the version increases and the host is recorded. On
  failure the status is `error` and the previous object stays. Deleting a
  stopped session whose profile was saved at stop does not upload again.
- **Restore.** At launch, if the chosen host's volume is the newest copy,
  it is used as is. Otherwise a stale volume on that host is removed and
  the archive is extracted into the new container before it starts. A
  profile never uploaded starts from the image's `/config`.
- **Placement.** A roaming profile with a good copy in S3 runs anywhere.
  It is pinned to the host of its newest copy only while S3 has none
  (never uploaded, or the last upload failed). Host profiles are always
  pinned. If the pinned host was deleted, the profile starts over.
  Volumes from before 0.6 are adopted as host profiles of the built-in
  host `local`.
- **Switching a workspace from `host` to `s3`** keeps each user on the
  host with their volume until their first upload; after that they roam.
- **Reset** (`DELETE` of a profile) deletes the object, the volume on every
  reachable host and the record.

## Consequences
- The volume is a cache. Launching on the host that saved last costs
  nothing; elsewhere it costs a download and extraction before the desktop
  starts, which grows with the profile.
- Only one copy is current. Two sessions of the same profile cannot run at
  once (as before: `profile_in_use`).
- Stopping and ending a session take as long as the upload. A host that
  dies with a session running loses the changes since that session
  started; the last uploaded version remains.
- A failed upload (S3 unreachable, profile over the size limit) is a
  `profile.sync_failed` session event and leaves the last good version in
  S3. After a stop, the session stays stopped. When a session ends, the
  cleanup goes on: the container is removed, the volume stays on the host,
  and the profile's `error` status pins the user's next launch to that
  host, whose volume is now the newest copy. The next successful upload
  lets the profile roam again. (Waiting for S3 instead would keep the
  session `terminating` and block the user's next launch of the workspace.)
- Without a bucket configured, `s3` workspaces keep profiles on the host,
  as `host` workspaces do. Once a bucket is set, each profile moves to S3
  at its next upload.
- The object is plain gzip in the bucket. Use bucket encryption and access
  policies; webtopUI does not encrypt the archive itself.
- Changing the secret key makes the stored S3 secret unreadable; re-enter
  it.
