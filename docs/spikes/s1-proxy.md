# S1: Selkies behind the webtopUI gateway

Date: 2026-12-08. Images: `lscr.io/linuxserver/webtop:ubuntu-xfce` (`c069b8aa-ls16`),
Selkies 2.3 as shipped in LinuxServer images.

## Question
Does Selkies work behind a Go `httputil.ReverseProxy` with per-session
subdomains and with `SUBFOLDER` path routing, including the WebSocket stream,
WebCodecs, audio, microphone and gamepad?

## Method
The manager (`internal/gateway`) proxies to the container's port 3000 on a
private network, injecting `Authorization: Basic …` for the random
`CUSTOM_USER`/`PASSWORD`. Tested from headless Chromium (Playwright) through
the compose stack with the self-signed CA, in both routing modes.

## Results
- **HTTP and WebSocket**: the Selkies client loads and streams through the
  proxy (`FlushInterval: -1`, Go's built-in upgrade handling). Selkies runs in
  `websockets` mode (no WebRTC, so no TURN/STUN traffic), H.264 decoded by
  WebCodecs in the browser. Verified by screenshots of the live desktop and by
  the E2E suite.
- **Subdomain routing**: works with `SELKIES_ALLOWED_ORIGINS` set to the session
  origin and `SELKIES_FRAME_ANCESTORS` to the dashboard, so the dashboard can
  embed the desktop in an iframe. The gateway overrides `frame-ancestors` in
  its own CSP header as well.
- **Path routing**: works with `SUBFOLDER=/s/<id>/`. Selkies then answers 404
  on `/` and 200 on the subfolder, so readiness must probe the subfolder
  (fixed in `runtime.WaitReady`).
- **Credentials**: injecting basic auth at the proxy works for every request,
  including the WebSocket upgrade; the browser never sees the password.
- **One active client**: when a second browser opens the same session, Selkies
  hands the stream to it and tells the first one "a new primary client
  connected". This is what "resume from another device" relies on.
- **Audio**: enabled and locked by policy; the audio pipeline starts in the
  session (`audio_enabled` reported to the client). Not listened to in
  headless runs.
- **Microphone, webcam, gamepad**: the settings reach the client and are
  locked as configured (S3). Real device capture needs a headed browser with
  devices and was not exercised; browsers only expose them in a secure
  context, which the gateway provides over HTTPS.

## Follow-ups
- Exercise microphone and gamepad with a real browser before 1.0 (manual test
  plan).
