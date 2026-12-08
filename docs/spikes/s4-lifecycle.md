# S4: Session lifecycle

Date: 2026-12-08. Host: 6 CPU cores, 7.7 GiB RAM, Docker 29.1, Ubuntu 26.04.
Image: `lscr.io/linuxserver/webtop:ubuntu-xfce` already pulled.

## Readiness signal
Selkies answers `GET /` (or the `SUBFOLDER` in path routing) with **200 once
the web client is served**, given the session's basic-auth credentials. The
manager polls every 500 ms and checks every 2 s that the container is still
running, so a crashing image fails fast with its exit code or "out of memory"
instead of waiting for the 3-minute timeout (`runtime.WaitReady`).

## Start times (launch request → `ready`)
- One session: **about 3.5–4 s**.
- Ten sessions launched at the same moment: **p50 5.4–6.5 s, max 7.4–7.5 s** (two runs).
- First launch of a workspace also needs the image pull (2–3 GB for full
  desktops); installing a workspace pulls up front so users never wait on it.

## Resource use
- Idle XFCE desktop: about 180–200 MiB RAM.
- While streaming a mostly static desktop to a browser: about 200 MiB RAM and
  roughly 0.5 core per session (ten streamed sessions: average peak 56–61 % of
  a core and 200–203 MiB each; 2.0 GiB in total). Moving video costs far more CPU
  with software H.264 encoding (risk R2): size hosts for the workload.

## Deferred
Pause/unpause and stop/start reconnect behaviour: those lifecycle actions
arrive in Phase 2 and will be measured then.
