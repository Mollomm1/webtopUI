# 0024. Host agents: outbound tunnel, cluster PKI and a filtered Docker API

Status: Accepted (2026-12-09)

## Context
Until 0.6 every session ran on the Docker daemon next to the manager. One
host caps the number of desktops, and a host failure takes all of them
down. Sessions must be able to run on other Docker hosts, possibly behind
NAT or in another network, without exposing their Docker sockets.

The manager already talks to Docker through the Engine API, and the
gateway, egress proxy, DNS server and webhook listener all expect to reach
session containers (or be reached by them) over TCP. PLAN.md planned a
gRPC agent; spike S8 (docs/spikes/s8-relay.md) measured a relayed stream
through a multiplexed tunnel and found the overhead acceptable.

## Decision
- **One binary.** The agent is the manager image started as
  `webtopui agent` (or a binary named `webtopui-agent`). It runs as a
  container with the host's Docker socket and a `/data` volume for its
  key, certificate and host ID.
- **The agent dials out.** Hosts need no inbound ports. Each replica
  listens for agents on `cluster.agent_listen` (default `:8444`) and
  advertises `cluster.agent_advertise`. The agent connects to every live
  replica the manager lists in its heartbeat reply, falling back to the
  address it was enrolled with. Reconnects back off from 1 s to 30 s with
  jitter.
- **Cluster PKI.**
  - A cluster CA (ECDSA P-256, 20 years) is created on first start. Its key
    is sealed with the secret key (AAD `cluster-ca`) and stored in the
    database, so every replica shares it.
  - Each replica gets a 90-day server certificate for its agent endpoint,
    held in memory and renewed when less than a third of its lifetime is
    left.
  - An agent sends a CSR with a **join token** to `POST /agent/v1/enroll`
    and receives a one-year certificate. The CSR is checked (signature,
    ECDSA P-256 or P-384 key) before the token is used, so a malformed
    request does not use up a single-use token. The heartbeat reply asks for
    renewal when less than 30 days are left (`POST /agent/v1/renew`).
  - The role is in the certificate's OU (`webtopui-manager` or
    `webtopui-agent`); both sides check it, and both sides use TLS 1.3.
    Host names are not checked: replicas are reached by IP as often as by
    name.
- **Join tokens** look like `wtj1.<id>.<secret>.<CA fingerprint>`. The
  database keeps only `SHA-256("webtopui-join:" + secret)`. The token
  carries the CA's SHA-256 fingerprint, so the agent pins the CA on first
  contact. A token sets the new host's zone and labels, may be limited in
  uses (1–1000) and expires (1 hour to 1 year, default 24 hours).
- **Tunnel.** The agent opens TLS to a replica and sends
  `GET /agent/v1/tunnel` with `Upgrade: webtopui-tunnel/1`. After the
  `101`, roles flip: the agent serves HTTP/2 (cleartext HTTP/2 inside the
  TLS stream) and the manager is the client. Streams are multiplexed (up
  to 4096 concurrent, 1 MiB frames, 4 MiB windows, a ping every 15 s).
  The tunnel exposes:
  - `GET /v1/info`;
  - `/v1/docker/...`, a filtered Docker Engine API (below);
  - `POST /v1/dial?network=tcp&addr=...`, a TCP stream to a session
    container. Only addresses in the session pool are accepted.
  The manager's Docker client, the gateway's proxy to Selkies and health
  checks all go through these endpoints. A revoked host's tunnels are
  closed on every replica.
- **Agent to manager** calls are plain HTTPS with the client certificate:
  heartbeat (every 15 s), renew, and three relays.
- **Relays.** Sessions on a remote host must still reach the manager's
  egress proxy, DNS server and webhook listener at the addresses they were
  given. The agent listens on the same ports inside its own container
  (3128, 53 UDP and TCP, 8082 by default), joins the session networks,
  accepts only sources in the session pool, and forwards each request or
  connection to `/agent/v1/relay/{proxy,dns,webhook}` with the session's
  address in `X-Webtopui-Source`. The manager applies the policy of the
  session with that address **on that host**.
- **Heartbeat.** The agent reports host name, OS, kernel, Docker version,
  CPUs, CPU usage, load, memory, disk, GPUs (DRI render nodes and NVIDIA
  devices), Docker runtimes, images and containers. A host is offline after
  60 s without a heartbeat.
- **Filtered Docker API.** The agent forwards only an allow-list of
  Engine API calls and enforces:
  - Containers, networks and volumes must carry `webtopui.managed=true`.
    Objects without it, and the agent's own container, look like they do
    not exist (Docker-style 404).
  - Container create: no `Privileged`; no `host` or `container:`
    namespaces (network, PID, IPC, UTS, user, cgroup); no `CgroupParent`,
    `VolumesFrom` or device cgroup rules; bind mounts only under the
    storage root and admin-configured bind roots, never the Docker socket;
    mount types `bind`, `volume` and `tmpfs` only; devices only
    `/dev/dri/*`, `/dev/nvidia*`, plus `/dev/fuse` for storage sidecars and
    `/dev/net/tun` for egress gateways; capabilities only `SYS_ADMIN`
    (storage sidecars) and `NET_ADMIN` (egress gateways); security options
    only `no-new-privileges` and `apparmor=unconfined` (storage sidecars);
    sysctls only `net.*`.
  - Networks: bridge driver, managed label. Volumes: local driver, no
    driver options, managed label. Exec: never privileged. Commit: owned
    containers only.
- **The manager's own daemon is a host too.** It is registered as the host
  `local` and used directly, without an agent. `cluster.local_docker:
  false` turns that off.

## Consequences
- Agents need outbound TCP to every replica's agent port. Hosts behind NAT
  work; nothing listens on them.
- A stolen agent certificate gives Docker access limited by the filter
  above, not root on the manager. Revoking the host closes its tunnels
  everywhere; the certificate is rejected from then on.
- Changing the secret key makes the CA key unreadable, so the manager
  refuses to start ("open CA key (was the secret key changed?)") until the
  key is restored. Re-creating the CA means re-enrolling every agent.
- Everything a session does over the network that the manager mediates
  (streaming, proxy, DNS, webhooks) crosses the tunnel or a relay. Spike
  S8 measured the tunnel plus gateway at about 0.2 ms over raw WireGuard
  at p50 and about 1 Gbit/s per connection, far above one stream's needs.
- The filter is a deny-by-default allow-list. New Docker features the
  manager starts using need a matching rule in the agent first.
- There is no version negotiation. The agent reports its version on every
  request and the Hosts page shows it; upgrade agents together with the
  manager.
