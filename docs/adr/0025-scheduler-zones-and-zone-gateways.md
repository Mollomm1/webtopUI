# 0025. Scheduler, zones and zone gateways

Status: Accepted (2026-12-09)

## Context
With more than one Docker host (ADR 0024), every launch has to pick one.
Hosts differ: some have GPUs or a sandboxed runtime, some are in another
region, some are being emptied for maintenance. Users far from the main
site want their desktop, and their stream, close to them. Admins want to
say "this group runs in the EU" without managing hosts by hand.

## Decision
- **Hosts** have a zone, a state (`active`, `draining`, `disabled`), free
  labels, and optional limits: `max_sessions`, `cpu_overcommit` and
  `memory_overcommit` (factors; 0 = no limit) and `sessions_per_gpu`
  (0 = no limit).
- **Workspaces** may require host labels (`host_labels`). A value of `*`
  matches any value of that label.
- **Filters.** The scheduler drops hosts in this order and records why
  (`rejections`, returned with `no_host`):
  1. pinned elsewhere (the user's persistent profile lives on another
     host, ADR 0027);
  2. revoked, offline, or with no tunnel to the replica placing the
     session;
  3. draining or disabled;
  4. outside the zone, when the zone is strict;
  5. missing a required label;
  6. no DRI render node, or no NVIDIA GPU plus `nvidia` runtime, when the
     workspace wants one, or all GPUs at `sessions_per_gpu`;
  7. missing the workspace's runtime;
  8. full (`max_sessions`);
  9. CPU or memory overcommitted: committed cores (or bytes) plus the new
     session's limit would exceed capacity times the factor. Only sessions
     with limits count.
- **Ranking** of what is left:
  1. zone preference (below);
  2. the workspace image already on the host (unless "ignore image
     cache");
  3. utilization, the largest of CPU share, memory share and
     sessions/`max_sessions`: lowest first with `spread` (default), highest
     first with `binpack`;
  4. session count, then name.
  The strategy and the image-cache switch are system settings
  (`PUT /admin/cluster/scheduler`) shared by all replicas.
- **Zones** are named groups of hosts. The migration creates `Default` and
  puts the built-in host `local` in it. A zone cannot be deleted while it
  is the default or hosts, autoscaling or policies use it.
- **Zone preference** comes from policy and, optionally, the user:
  - `zone` (policy key): the preferred zone for a group or workspace;
  - `zone_user_choice`: users may pick a zone in the launch dialog
    (`zone_id` on `POST /sessions`; otherwise a 400 field error). When the
    zone is also restricted, the user may only pick the policy's zone;
  - the replica's own zone (`cluster.zone`) comes last, unless the
    zone is restricted.
  `zone_restrict` makes the policy zone strict: no host outside it is
  considered. Without it, other zones are a fallback.
- **Zone gateways.** A zone may have its own `public_url` and
  `session_domain` (defaulting to the host of its `public_url`), for
  manager replicas (gateways) running near its hosts. A session in that zone gets its connect link and its session
  origin there: `https://<id>.<zone session domain>` in subdomain mode,
  the zone's public URL in path mode. Every replica's gateway accepts every
  zone's session domain, so any replica can serve any session.
- **Image pre-pull.** The leader (ADR 0029) keeps workspace images on the
  hosts that may run them: every 10 minutes, when an agent connects, when
  a zone changes, and on demand. A zone pulls `all` enabled workspaces'
  images, the `selected` ones, or `none`. At most two pulls run per host;
  failures are retried after 15 minutes. Images are pulled by digest, so
  every host runs the same bytes. Hosts whose labels do not match a
  workspace's `host_labels` are skipped. Progress is visible per host.

## Consequences
- A launch fails with `no_host` (503) and the list of rejections when no
  host fits. The launch dialog lists the reasons (with host names) to
  whoever launched.
- Load is what sessions are allowed to use, not what they use: CPU and
  memory shares come from the workspaces' limits. Workspaces without
  limits are bounded only by `max_sessions`. Staged sessions (ADR 0026)
  count.
- `spread` keeps hosts evenly loaded; `binpack` empties hosts faster for
  autoscaling (ADR 0030) at the cost of noisier neighbours.
- A non-strict zone is a preference. A strict zone with no free host fails
  the launch instead of sending the user to another region.
- Zone gateways need their own DNS and TLS for the zone's public URL and
  session domain; webtopUI does not provision them.
- Hosts without the image still work: the image is pulled on first launch,
  which is slower. Pre-pulling spends disk on every host in a zone.
