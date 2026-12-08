# 0003. v0.1 targets one host; plain Docker only

Status: Accepted (2026-12-08, PLAN §9.2 and §9.6)

## Context
The first users are homelabs and small teams running one Docker host.
Kubernetes would add an operator, CRDs and a second runtime path to every
feature, for an audience that mostly does not run it.

## Decision
v0.1 manages sessions on the Docker Engine it runs next to, through the Docker
API. There will be no Kubernetes backend or Helm chart. Multi-host arrives in
Phase 4 as webtopUI agents on additional Docker hosts.

## Consequences
The manager needs the Docker socket, which is root-equivalent; the install
guide says so. Everything (networks, volumes, limits, reconcile) is written
against one well-known API. The runtime code sits behind a small driver so
the Phase 4 agent can reuse it.
