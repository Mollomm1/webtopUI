# 0019. Egress gateways: supervised gluetun containers and upstream proxies

Status: Accepted (2026-12-09)

## Context
Phase 3 must send all traffic of chosen sessions out through a VPN or an
existing proxy, per group or by the user's choice at launch, and prove it
(exit criterion: "all session traffic for a group exits through a VPN
gateway"). The egress proxy of ADR 0018 is already the sessions' only way
out, so a gateway only has to give it a way to dial through the VPN or proxy.
Admins use commercial VPN providers as well as their own WireGuard or
OpenVPN servers.

## Decision
- **Two kinds** (table `egress_gateways`):
  - `gluetun`: a [gluetun](https://github.com/qdm12/gluetun) VPN client
    container that webtopUI runs. It covers WireGuard and OpenVPN with any
    provider gluetun supports, or `VPN_SERVICE_PROVIDER=custom`. The admin
    gives gluetun's environment: plain `env` and sealed `secret_env`.
  - `proxy`: an existing `http://`, `https://` or `socks5://` proxy, with an
    optional username and a sealed password.
- **The dialer contract.** The egress proxy dials `host:port` through the
  gateway's `Dialer`. Names are passed unresolved:
  - with HTTP `CONNECT` (gluetun's built-in HTTP proxy, or an upstream
    HTTP/HTTPS proxy),
  - or with SOCKS5 `DOMAINNAME` (our own small client, RFC 1928/1929).
  So names are resolved on the far side, and the host's DNS never sees them.
  Plain HTTP also goes through a `CONNECT` tunnel.
  - A `2xx` answer to `CONNECT` is never read as having a body: gluetun's
    answer carries `Transfer-Encoding: chunked`.
  - The dialer refuses loopback, link-local, multicast and unspecified
    addresses, `localhost`, and, for gluetun, its own Docker network.
    Otherwise a session could reach gluetun's control server
    (`127.0.0.1:8000`) or the manager through the tunnel.
- **Secrets.** `secret_enc` is AES-GCM sealed with the gateway id as
  associated data. It holds a JSON object of secret variables for gluetun,
  or the password for a proxy.
  - The API returns only `secret_env_keys` and `proxy_password_set`.
  - On update, `secret_env` replaces the stored set, but a key sent with an
    empty value keeps its stored value. Leaving `proxy_password` out keeps
    it, and `null` clears it.
  - Variables that look like credentials (`*PASSWORD*`, `*PRIVATE_KEY*`,
    `*PRESHARED_KEY*`, `*TOKEN*`, `*SECRET*`, `OPENVPN_USER`, `OPENVPN_KEY`)
    are refused in `env`.
- **The gluetun container** `<prefix>-egress-<12 hex of the id>`:
  - It runs alone on its own bridge network `<prefix>-egress-net-…`, which
    the manager joins without taking its default gateway. No port is
    published.
  - It has `NET_ADMIN`, `/dev/net/tun`, restart `unless-stopped`, and the
    labels managed/instance/kind `egress`, `webtopui.egress_gateway_id` and
    `webtopui.config_hash`.
  - The image is the gateway's `image`, or `egress.gluetun_image`
    (`WEBTOPUI_GLUETUN_IMAGE`, default `qmcgaw/gluetun:v3.41.3`; v3.40.0 is
    also tested).
- **What webtopUI sets in gluetun.** Admins cannot set these variables:
  - its HTTP proxy, `:8888`, with user `webtopui` and a password derived
    from the master key (HMAC of the gateway id, never stored), in stealth
    mode;
  - its control server, `:8000`, with a role file written into the
    container before it starts (`/etc/webtopui/gluetun-auth.toml`). The
    file lets a derived API key read `GET /v1/vpn/status` and
    `GET /v1/publicip/ip`; every other route answers `401`. Since v3.40,
    unprotected routes print warnings and later versions lock them by
    default.
  - the firewall forced on (its kill switch), Shadowsocks and pprof off,
    and the health server on loopback.

  Refused names: `HTTPPROXY*`, `HTTP_CONTROL_SERVER*`, `FIREWALL*` except
  `FIREWALL_DEBUG`, `SHADOWSOCKS*`, `PPROF*` and `HEALTH_SERVER_ADDRESS`.
  So `FIREWALL_OUTBOUND_SUBNETS` and `FIREWALL_INPUT_PORTS` cannot open a
  path around the tunnel. `VPN_SERVICE_PROVIDER` is required.
- **DNS.** gluetun's DNS server listens on `:53` of its network and resolves
  over DNS over TLS through the tunnel. `DNSServer` returns
  `<gluetun ip>:53`, unless `DOT=off` (≤ v3.40) or `DNS_SERVER=off`
  (later). Proxy gateways have no DNS server: per ADR 0018, the session DNS
  then answers `SERVFAIL`, and names are resolved by the proxy.
- **Supervision.** A reconcile loop runs at start, every 30 s, and on
  `Changed(id)` after API writes.
  - It adopts existing containers by label.
  - It recreates a container whose config hash differs. The hash is a keyed
    HMAC, so the label does not reveal secrets.
  - It starts stopped containers.
  - It removes the containers and networks of deleted or disabled gateways.
- **Health checks.** gluetun gateways are checked every 30 s (every 5 s
  while starting); a check looks at:
  - whether the container is running,
  - Docker's health status (gluetun's own check, a TCP dial through the
    tunnel),
  - whether the proxy port answers,
  - the control server, for the public address.

  The status is one of:
  - `starting`: not healthy yet, up to 2 minutes after the container starts;
  - `healthy`;
  - `unhealthy`, with gluetun's last error;
  - `error`: cannot create or start the container, or it exits;
  - `disabled`.

  Proxy gateways are checked every 60 s with a tunnel to
  `cloudflare.com:443`. If the proxy answers and accepts the credentials
  but refuses that target, it still counts as healthy, with a message. The
  public address comes from an IP echo through the proxy, every 10 minutes.
  `checked_at` and `public_ip` are stored.
- **Fail closed.** At launch the sessions manager calls `Ensure(id)`.
  - For gluetun, `Ensure` reconciles the gateway, then waits up to 60 s for
    it to be healthy. It returns an error right away if the gateway is
    disabled, deleted or in `error`.
  - For a proxy, it uses a check from the last minute or checks it now.
  - If `Ensure` fails, the launch fails. `Dialer(id)` fails for unknown and
    disabled gateways.
  - With the tunnel down, gluetun's firewall drops traffic instead of
    letting it out directly. `test/egress-vpn` proves this.
- **API** `/admin/egress-gateways`:
  - Reading needs `network.manage`, `settings.view`, `groups.view` or
    `workspaces.view` (policy editors pick gateways); writing needs
    `network.manage`.
  - A name already in use gets `409 conflict`. Deleting a gateway that a
    system, group or workspace `egress_gateway` setting, or a session that
    is not terminated, still uses gets `409 in_use`.
  - Writes are audited as `egress_gateway.create|update|delete|check|restart`.

## Consequences
- The Docker host needs `/dev/net/tun`, and preferably the `wireguard`
  kernel module (gluetun falls back to userspace). gluetun containers run
  with `NET_ADMIN`.
- Anyone with Docker access can read a gateway's secrets in
  `docker inspect`. They own the host anyway.
- Only TCP leaves through a gateway: QUIC and other UDP do not, and
  browsers fall back to TCP. IPv6 exits only if the VPN and gluetun provide
  it.
- For VPNs without internet access (corporate VPNs), set gluetun's
  `HEALTH_TARGET_ADDRESS` (≤ v3.40) or `HEALTH_TARGET_ADDRESSES` to a
  reachable host, or the gateway stays unhealthy and launches fail. For
  internal names, set `DNS_ADDRESS` with `DOT=off`, or gluetun's
  rebinding-protection exemptions.
- A proxy gateway uses the system CA roots for `https://` proxies; client
  certificates are not supported.
- A config change or a restart cuts the connections of the gateway's
  sessions while the container is replaced.
