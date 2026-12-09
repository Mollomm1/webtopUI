# 0026. Session staging: pre-warmed sessions claimed by fingerprint

Status: Accepted (2026-12-09)

## Context
A launch pulls nothing when the image is cached, but creating the
container, starting the desktop and waiting for Selkies still takes
several seconds, more for heavy images. Classrooms and shift changes launch
dozens of the same workspace at once. Kasm calls the answer "staging":
keep sessions running with nobody in them and hand one over on launch.

A staged container is built before anyone owns it. Anything that depends
on the user (their profile, files, mounts, watermark, recording, the
policy of their groups) cannot be in it, and handing over a container
built for different settings would bypass policy.

## Decision
- **Staging configs** (`/admin/staging`, needs `workspaces.manage`) say
  how many sessions (0–500) of a workspace to keep staged, optionally in
  one zone (strictly; none = the scheduler's choice), with an optional
  language and time zone, and a maximum age (0 = none, else at least
  5 minutes).
- **Staged sessions are ordinary session rows** in two new states,
  `staging` (building) and `staged` (ready, unowned). They have no user.
  The admin session list leaves them out; the Staging page shows each
  pool's counts, and the session state metric has both states. They count
  toward host load in the scheduler. They are built by the normal launch
  code with the system and workspace policy only (no user, no groups).
- **Fingerprint.** Each staged session records a hash of what its
  container was built from: workspace ID, image digest, workspace
  `updated_at`, the policy's container environment, internet access, web
  filter, egress gateway, `no-new-privileges`, network, launch form
  answers, language and time zone.
- **Claim.** A launch first tries to take a staged session when:
  - the workspace keeps no persistent profile for this launch;
  - the user's resolved policy has no recording and no watermark;
  - the user has no volume or file mappings and, with `storage_mappings`
    on, no storage mappings for the workspace;
  - the fingerprint computed from **the user's** resolved policy and launch
    equals a pool's. The user's language and time zone are tried first,
    then a pool without them.
  Zones are tried in the user's preference order, then any zone unless the
  zone is strict. The claim is one transaction: it locks the user's row,
  enforces `max_sessions_per_user`, takes the oldest staged session on an
  active host with `for update skip locked`, and sets the owner and
  `starting`. The workspace's `first_launch` and `assign` hooks then run
  and the session becomes `ready`. If no staged session matches, the
  launch builds a container as before.
- **Not stageable** (the config shows why): link workspaces, workspaces
  not installed or disabled, enforced persistent profiles, recording or
  watermark in the system or workspace policy, a choice among several
  networks, required launch form fields without defaults, and web
  filtering or a gateway when egress control is off.
- **Maintenance** (leader only, every 15 s). Per config, at most three new
  staged sessions per pass. Staged sessions are dropped, with the reason
  in their end reason (`staging_<reason>`), when the config is deleted or
  disabled, their host drains or is disabled, the fingerprint changed
  (`outdated`), they are older than the maximum age (`expired`), a build
  hangs for 20 minutes (`stuck`), or the pool shrinks (newest first). A
  staged session whose host is unreachable at claim time is terminated and
  the launch builds a new one.

## Consequences
- A claimed session starts in about the time its hooks take.
- Staged sessions cost what running sessions cost (CPU, memory, a slot on
  the host and in `max_sessions`), all the time. Usage accounting starts
  when a claimed session becomes `ready`.
- Any change that affects the fingerprint (editing the workspace, a new
  image digest, a system policy change) replaces the whole pool.
- Users whose group policy changes the container (other environment
  variables, internet access, filter, gateway, sudo) never match a pool
  staged with the system and workspace policy, and get a normal launch.
- A staged container has no `WEBTOPUI_USER` and no user-specific
  environment. Images or hooks that need the user's name at start must
  get it in the `assign` hook instead.
- The desktop language and time zone are baked in when staged; users with
  a different locale match only a pool without one.
