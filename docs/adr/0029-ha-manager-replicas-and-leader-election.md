# 0029. Manager replicas behind a load balancer; leader by advisory lock

Status: Accepted (2026-12-09)

## Context
With sessions spread over hosts (ADR 0024), the manager is the remaining
single point of failure: if it stops, nobody can sign in, launch or
connect, and agents lose their tunnels. Running several managers needs
shared state and a way to run the periodic jobs (reaping, usage limits,
staging, pre-pulls, autoscaling) exactly once.

ADR 0003 kept the manager stateless apart from PostgreSQL and Docker,
which leaves PostgreSQL as the natural coordinator. No new dependency
(etcd, Redis) is wanted.

## Decision
- **Replicas are equal.** Any number of managers run the same image
  against the same database with the same secret key, behind a load
  balancer. Each has a replica ID (`cluster.replica_id`, default generated
  once and kept in `data_dir/replica_id`), heartbeats every 5 s into
  `manager_replicas`, and counts as alive for 30 s.
- **Leader election** uses a PostgreSQL session-level advisory lock
  (`pg_try_advisory_lock`) held on a dedicated connection taken out of the
  pool. The holder is the leader until that connection dies or it shuts
  down. It checks every 5 s that it still holds the lock (`pg_locks`);
  others try every 5 s.
- **Leader-only loops**: the reaper (idle, keepalive, time limits), usage
  enforcement, recording checks and expiry, image update checks, session
  staging, image pre-pull, host metrics sampling and purges, autoscaling,
  and pruning dead replicas. When a replica becomes leader it runs a
  takeover once: a full reconcile (a launch interrupted on a replica that
  is no longer alive is marked failed), resumes interrupted image pulls,
  and re-sends share token tables to running sessions. The leader is also
  the only replica that forwards audit events to SIEM sinks, so a sink
  does not receive each event once per replica.
- **Every replica** serves the API, the SPA and the gateway, accepts
  agents, heartbeats its own Docker host when it has one, flushes
  activity, and reconciles its own view (network membership) every 5
  minutes.
- **Launches run on the replica that received them.** The session row
  records the owner replica.
- **Shared state moved to the database:**
  - connect tickets (`connect_tickets`, single use, 60 s, stored hashed),
    so a link created on one replica works on another;
  - idle cut-offs (`sessions.idle_cut_ms`);
  - stream presence (`stream_presence`): each replica publishes every 5 s
    which sessions it streams and the last input, so the leader's reaper
    and idle disconnect see streams on all replicas.
- **Bus.** Replicas tell each other about changes with PostgreSQL
  `LISTEN`/`NOTIFY` on `webtopui_bus` (payload at most 7900 bytes, best
  effort, own messages ignored): scheduler settings, host changes, revoked
  hosts (drop tunnels), pre-pull requests, zones, staging and roaming
  settings changes (drop caches), and gateway actions (disconnect a
  session or participant, forget a login or user), so a stream proxied by
  another replica is cut too.
- **Agents connect to every live replica** (ADR 0024), so any replica can
  reach any host. A host is usable from a replica only while it has a
  tunnel to that replica.
- **Health.** `/healthz` answers `ok` while the process runs; `/readyz`
  also pings the database.

## Consequences
- The load balancer needs health checks on `/healthz` and should retry or
  redispatch idempotent requests on connection failure. WebSocket streams
  through a replica that dies drop; the client reconnects through another.
- All replicas must share the secret key: it seals the cluster CA key,
  cookies and stored secrets. A replica with another key fails to start.
- Each replica needs its own `cluster.agent_advertise`, reachable by every
  agent.
- A replica with `cluster.local_docker` on registers its daemon as the
  host `local`. That ID is the same on every replica, so on several
  machines turn local Docker off and run an agent on each Docker host
  instead.
- Failover takes up to about 5 s after the old leader's database
  connection is gone (longer if the connection hangs rather than closes).
  Leader loops are idempotent; an image pull interrupted by the failover
  may run twice.
- The bus is best effort, and a replica that is down or reconnecting to
  the database misses messages. Zones are re-read every 30 s anyway; the
  scheduler settings and the roaming profile store are re-read on a
  message, a restart or a listener reconnect (below). A missed
  "disconnect" leaves that stream open on the replica that proxies it.
- SIEM forwarding pauses during a failover and the new leader resumes
  from the stored cursors. Delivery stays
  at least once: a leader that dies between sending and saving its cursor
  makes the next one send those events again.
- Messages missed while a replica's listener was down are covered by a
  local `resync`: when the listener reconnects, the replica reloads the
  scheduler settings and drops its host, zone and roaming store caches.
- PostgreSQL itself is not made highly available by webtopUI; use the
  database's own replication and failover.
