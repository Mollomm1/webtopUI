# Phase 0 spikes

Results of the spikes listed in [PLAN §7](../PLAN.md#7-risks--open-technical-questions--phase-0-spikes).
Spikes that only matter for later phases are deferred to the phase that needs
them, so they are answered against the Selkies version current at that time.

| Spike | Question | Result |
|---|---|---|
| [S1](s1-proxy.md) | Selkies behind our Go proxy, subdomain and `SUBFOLDER` routing | **Done**: works in both modes over HTTPS, including WebSocket streaming and audio |
| S2 | Selkies secure mode / sharing tokens | Deferred to Phase 2 (sharing). Until then every Selkies sharing feature is forced off. |
| [S3](s3-policy-matrix.md) | Policy env vars and `\|locked` per image | **Done**: matrix verified on 6 images (2 desktops, 4 apps; Ubuntu, Debian and Alpine bases); fixtures in `test/integration/testdata` |
| [S4](s4-lifecycle.md) | Start times, readiness signal, sizing | **Done** for start/readiness/sizing; pause and stop/start deferred to Phase 2 (those features land there) |
| S5 | Recording | Deferred to Phase 3 (recording) |
| S6 | Input-idle detection | Deferred to Phase 2 (idle disconnect). v0.1 expires sessions by open connections (keepalive) |
| S7 | Gateway-served pinned Selkies client | Deferred. Subdomain routing (ADR 0004) removes the risk it addresses; S7 matters only for hardening path mode |
