# 0010. TLS modes, including a built-in self-signed CA

Status: Accepted (2026-12-08)

## Context
Desktop streaming needs a secure context (WebCodecs, clipboard, microphone),
and subdomain routing needs a wildcard certificate. Homelabs often have no
public DNS name; others already run a reverse proxy.

## Decision
`tls.mode` offers four modes:
- `selfsigned` (compose default): webtopUI creates a local CA and a server
  certificate for the host and its wildcard, and serves the CA at `/ca.crt` so
  users can trust it once.
- `acme`: certmagic with Let's Encrypt; DNS-01 through Cloudflare for the
  wildcard; TLS-ALPN-01 / HTTP-01 for path routing (issued in the background
  once the listener is up).
- `manual`: certificate files, reloaded when they change.
- `off`: behind a reverse proxy (with `trusted_proxies`).

## Consequences
HTTPS works out of the box on a LAN at the cost of a one-time CA import.
Only Cloudflare is supported for DNS-01 in v0.1; other libdns providers are
easy to add.
