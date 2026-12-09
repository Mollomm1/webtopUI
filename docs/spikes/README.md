# Phase 0 spikes

Results of the spikes listed in [PLAN §7](../PLAN.md#7-risks--open-technical-questions--phase-0-spikes).
Spikes that only matter for later phases are deferred to the phase that needs
them, so they are answered against the Selkies version current at that time.

| Spike | Question | Result |
|---|---|---|
| [S1](s1-proxy.md) | Selkies behind our Go proxy, subdomain and `SUBFOLDER` routing | **Done**: works in both modes over HTTPS, including WebSocket streaming and audio |
| [S2](s2-secure-mode.md) | Selkies secure mode / sharing tokens | **Done** (Phase 2): per-participant tokens provisioned by the manager; revocation closes a client in ~6 ms; the table must be re-sent after every start |
| [S3](s3-policy-matrix.md) | Policy env vars and `\|locked` per image | **Done**: matrix verified on 6 images (2 desktops, 4 apps; Ubuntu, Debian and Alpine bases); fixtures in `test/integration/testdata` |
| [S4](s4-lifecycle.md) | Start times, readiness signal, sizing, pause, stop/start | **Done**: start ~3.5–4 s; pause/resume ~0.04 s; stop ~4 s; start → ready ~2.3 s (Phase 2) |
| [S5](s5-recording.md) | Recording | **Done** (Phase 3): Selkies 2.3's own recorder (`/record_start`, fragmented MP4, video only, damage-driven) through the computer-use API; segments copied out with the Docker archive API |
| [S6](s6-idle.md) | Input-idle detection | **Done** (Phase 2): the gateway classifies client→server WebSocket messages; input prefixes are known and stable |
| S7 | Gateway-served pinned Selkies client | Deferred. Subdomain routing (ADR 0004) removes the risk it addresses; S7 matters only for hardening path mode |
| [S8](s8-relay.md) | Stream relay through the agent tunnel vs a WireGuard mesh | **Done** (Phase 4): the tunnel + gateway adds ~0.2 ms p50 over raw WireGuard and carries ~1 Gbit/s per connection; a mesh needs per-host session pools and Docker firewall exceptions on every host. Streams go through the tunnel |
