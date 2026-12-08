# 0006. One bridge network per session

Status: Accepted (2026-12-08)

## Context
The roadmap asks for an "internal session network with inter-container
communication disabled". On a shared bridge, `enable_icc=false` blocks all
container-to-container traffic on that bridge, including the manager's
connection to the session it proxies; working around that needs iptables rules
outside Docker's control. An `internal` network would also remove internet
access from desktops, which browsers in them need.

## Decision
Each session gets its own bridge network, `<prefix>-net-<session>`, with a
small subnet (/28) from a dedicated pool (`10.213.0.0/16` by default). Only the
session container and the manager are attached. Sessions therefore cannot
reach each other (Docker isolates bridges from one another), yet keep normal
outbound access. Session containers never publish ports. When the manager runs
in a container it joins each session network with a gateway priority of -1000
(Docker API 1.48), because Docker publishes ports through the gateway network
and would otherwise move the manager's published port onto the session network
and back, dropping connections each time a session starts or stops.
`scripts/check-exposure.sh` verifies the result on a host.

## Consequences
One network per session (the pool allows 4096 by default), created and removed
with the session and reconciled at start-up. On Docker 20.10–27, which has no
gateway priority, the manager's published port can drop briefly when sessions
start or stop; Docker 28+ is recommended. Egress filtering is a separate,
later feature (v0.4).
