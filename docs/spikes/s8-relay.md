# S8: Stream relay through the agent tunnel vs a WireGuard mesh

Date: 2026-12-09. Image: `lscr.io/linuxserver/webtop:ubuntu-xfce`
(Selkies 2.3), webtopUI 0.6.0. Phase 4 ([ADR 0024](../adr/0024-host-agents-tunnel-and-pki.md)).

## Question
With several Docker hosts, the manager's gateway must reach session
containers that live on bridge networks of other machines. Two designs:

1. **Agent tunnel** (built): the agent on each host dials out to every
   manager replica (HTTP/2 over TLS 1.3, cluster CA, port 8444). The gateway
   opens a stream through that connection, and the agent connects it to the
   session's `ip:port`.
2. **WireGuard mesh**: managers and hosts share a WireGuard network, and
   the gateway dials session IPs directly over it.

Is the tunnel fast enough for desktop streams, and what does the mesh cost
to run?

## Setup
Everything runs on one machine (6 vCPU, 7.7 GB), so the numbers measure the
CPU cost of each path, not a real network:
- 3 hosts are `docker:29.1.3-dind` containers on a shared bridge, each with
  `webtopui-agent`;
- 2 manager replicas; the session runs on host-1.

Three paths fetch static files from the session's Selkies web server (under
its `SUBFOLDER`):

| Path | From | Route |
|---|---|---|
| **A** host-local | host-1's network namespace | straight to the session IP (the floor) |
| **B** WireGuard | manager replica m1's namespace | kernel WireGuard `wg0` from m1 to host-1 → session IP |
| **C** agent tunnel | m1's namespace | m1's gateway (desk cookie check, reverse proxy) → HTTP/2 tunnel → agent → session IP |

Path C includes the gateway's own proxying and B does not. A WireGuard
design would still proxy through the gateway, so the comparison overstates
the tunnel's cost.

Each run:
- **Latency:** 500 requests for `favicon.ico` on one keep-alive connection, reporting the per-request p50/p95/p99, after a 50-request warm-up.
- **Throughput:** 300 downloads of `selkies-core.js` (546 KB) on one connection, then 4 connections × 150 in parallel.

There were three rounds.

## Results

| Path | p50 | p95 | p99 | 1 connection | 4 connections |
|---|---|---|---|---|---|
| A host-local | 0.21–0.30 ms | 0.30–0.37 ms | 0.34–0.56 ms | 352–381 MB/s | 348–360 MB/s |
| B WireGuard | 0.61–0.66 ms | 0.72–0.74 ms | 0.76–0.98 ms | 148–180 MB/s | 270–282 MB/s |
| C agent tunnel + gateway | 0.85–0.87 ms | 1.09–1.36 ms | 1.41–1.70 ms | 125–129 MB/s | 242–247 MB/s |

- **Latency.** The tunnel plus gateway adds about 0.2 ms at p50 and 0.5–0.7 ms at p99 over raw WireGuard. Part of that is the gateway, which WireGuard would not avoid. A frame interval at 60 fps is 16.7 ms.
- **Throughput.** One tunnelled connection carries about 1 Gbit/s; four carry about 2 Gbit/s. A Selkies stream is about 1–50 Mbit/s (about 0.1–6 MB/s), so one host's tunnel has headroom for hundreds of streams before the agent's CPU matters.
- **WebSockets.** The stream's WebSocket (`…/api/websockets`) upgrades through the tunnel in 6–9 ms (101), measured from a client through the load balancer.

## What a WireGuard mesh needed (found while setting up path B)
- **Session IPs overlap between hosts.** Every host carves session networks from the same pool (`10.213.0.0/16` by default), so host-1 and host-3 both hand out `10.213.0.x`. A routed mesh needs a disjoint pool per host, or NAT, and so a pool registry.
- **Docker drops routed traffic to containers.** The raw table on each host drops packets for a container IP that don't come from that container's bridge (`PREROUTING -d <ip> ! -i br-… -j DROP`). Every host needs extra raw-table and `DOCKER-USER` rules for `wg0`, kept in step with Docker's own.
- **Per-host setup.** Keys, a UDP port reachable between every manager and every host, and `NET_ADMIN` on the manager container.
- **A wider reach.** The manager can reach every session network at L3. The agent instead dials only TCP addresses inside the session pool (`internal/agent/agent.go` `handleDial`), and only for a manager that holds a cluster certificate.

The agent tunnel needs only outbound TCP from the host to the managers. It works through NAT, and it carries the Docker API, heartbeats and the egress relay over the same connection.

## Decision
Relay streams through the agent tunnel and don't require a WireGuard mesh. The tunnel's cost is a fraction of a millisecond and well over the bandwidth that desktop streams use. An operator who already runs a mesh gains nothing from it: the manager reaches sessions only through agents.
