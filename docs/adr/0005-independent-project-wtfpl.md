# 0005. Independent of SealSkin; WTFPL license

Status: Accepted (2026-12-08, PLAN §9.4 and §9.5)

## Context
LinuxServer's SealSkin is a related project around Selkies. The repository was
published under the WTFPL.

## Decision
webtopUI does not integrate, fork or reuse SealSkin. It talks to the public
interfaces of LinuxServer/Selkies images (environment variables, the Selkies
web client and its settings protocol) only. The project keeps the WTFPL.

## Consequences
No shared code or release coupling with SealSkin. Anything webtopUI needs from
Selkies goes through documented behaviour, verified by integration tests
against real images (see `test/integration`).
