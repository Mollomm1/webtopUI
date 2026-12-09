# Architecture decision records

Short records of decisions that shape webtopUI, in the format of
[0001](0001-record-architecture-decisions.md). Add a new record instead of
rewriting an accepted one; mark the old one *Superseded by NNNN*.

| # | Decision | Status |
|---|---|---|
| [0001](0001-record-architecture-decisions.md) | Record architecture decisions | Accepted |
| [0002](0002-stack-go-react-postgresql.md) | Go backend, React + TypeScript SPA, PostgreSQL | Accepted |
| [0003](0003-single-host-plain-docker.md) | v0.1 targets one host; plain Docker only, no Kubernetes | Accepted |
| [0004](0004-per-session-origins.md) | One browser origin per session; path routing as a fallback | Accepted |
| [0005](0005-independent-project-wtfpl.md) | Independent of SealSkin; WTFPL license | Accepted |
| [0006](0006-network-per-session.md) | One bridge network per session instead of a shared network with ICC off | Accepted |
| [0007](0007-policy-resolution-and-enforcement.md) | Policy resolution order and enforcement through Selkies settings | Accepted |
| [0008](0008-own-docker-api-client.md) | A small Docker Engine API client instead of the Docker SDK | Accepted |
| [0009](0009-hand-written-sql-and-goose.md) | Hand-written SQL with pgx; goose migrations | Accepted |
| [0010](0010-tls-modes.md) | TLS modes, including a built-in self-signed CA | Accepted |
| [0011](0011-embedded-spa-and-openapi-contract.md) | SPA embedded in the binary; OpenAPI as the API contract | Accepted |
| [0012](0012-gpu-acceleration.md) | GPU acceleration and Wayland as opt-in workspace settings; render nodes only | Accepted |
| [0013](0013-rbac-roles-bound-to-groups.md) | RBAC: roles are permission sets bound to groups; no escalation | Accepted |
| [0014](0014-sharing-through-selkies-secure-mode.md) | Session sharing through Selkies secure mode, gated by the gateway | Accepted |
| [0015](0015-external-identity-providers.md) | External identity providers: OIDC, SAML 2.0, LDAP | Accepted |
| [0016](0016-input-idle-detection-in-the-gateway.md) | Input-idle detection in the gateway | Accepted |
| [0017](0017-api-keys-and-second-factors.md) | API keys and second factors | Accepted |
| [0018](0018-egress-proxy-and-web-filtering.md) | Egress proxy, DNS server and web filtering | Accepted |
| [0019](0019-egress-gateways.md) | Egress gateways: supervised gluetun containers and upstream proxies | Accepted |
| [0020](0020-session-recording.md) | Session recording with Selkies' own recorder | Accepted |
| [0021](0021-siem-forwarding.md) | SIEM forwarding: polled cursors over the audit log | Accepted |
| [0022](0022-usage-accounting-and-limits.md) | Usage accounting and limits | Accepted |
| [0023](0023-sandboxed-runtimes-and-commit.md) | Sandboxed runtimes per workspace; images from sessions | Accepted |
| [0024](0024-host-agents-tunnel-and-pki.md) | Host agents: outbound tunnel, cluster PKI and a filtered Docker API | Accepted |
| [0025](0025-scheduler-zones-and-zone-gateways.md) | Scheduler, zones and zone gateways | Accepted |
| [0026](0026-session-staging.md) | Session staging: pre-warmed sessions claimed by fingerprint | Accepted |
| [0027](0027-roaming-profiles-in-s3.md) | Roaming profiles: archives in S3, host volumes as a cache | Accepted |
| [0028](0028-storage-providers-rclone-sidecars.md) | Cloud storage in sessions: providers, mappings and rclone sidecars | Accepted |
| [0029](0029-ha-manager-replicas-and-leader-election.md) | Manager replicas behind a load balancer; leader by advisory lock | Accepted |
| [0030](0030-autoscaling-providers.md) | Autoscaling zones with Hetzner Cloud and Proxmox VE | Accepted |
