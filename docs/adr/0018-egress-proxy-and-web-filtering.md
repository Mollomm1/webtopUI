# 0018. Egress proxy and web filtering

Status: Accepted (2026-12-09)

## Context
Phase 3 must filter what desktops browse: allow and deny lists, deny by
default, safe search, blocked categories from open lists, and an HTTPS
bypass list. It must also send all of a group's traffic out through a VPN or
an upstream proxy (egress gateways). Browser policies alone are not enough,
because users can run other browsers, `curl` or apps. A desktop has root
inside its container more often than not, so nothing inside the container
can be trusted to enforce anything.

## Decision
- **The manager is the only way out.** A session with a `web_filter` or an
  `egress_gateway` setting gets an `--internal` bridge network (no route
  out), which the manager joins. The manager runs an **HTTP forward proxy**
  (`egress.listen`, default `:3128`) and a **DNS server**
  (`egress.dns_listen`, default `:53`, UDP and TCP) that sessions reach at
  the manager's address on their own network. Other protocols have no route
  out (fail closed). Workspaces of such sessions may join only internal
  Docker networks.
- **Sessions are identified by source address.** The sessions manager
  registers each controlled session's container address with its filter and
  gateway, and unregisters it when the session stops. Unknown sources get
  `403` from the proxy and `REFUSED` from the DNS server. At most 512
  connections per session.
- **Decision order**: the allow list wins, then the deny list, then blocked
  categories, then the default action (`allow` or `deny`). A rule
  `example.com` matches the host and its subdomains (`*.example.com` is the
  same rule). IP addresses only match rules naming them. A rule with a path
  (`example.com/docs`) applies only where the path is visible: plain HTTP
  and decrypted HTTPS. Rules are stored normalized: lowercase, punycode, no
  scheme or port.
- **Categories** are domain lists in PostgreSQL. A host is in a category if
  the host or one of its parent domains is listed. Lookups go through an
  in-memory cache (50 000 entries, 5 minutes). If a lookup fails, a policy
  that blocks categories blocks the request (fail closed). Lists come from a
  UT1-format archive (`<category>/domains`). The default is the UT1 lists of
  Université Toulouse Capitole (CC BY-SA). An import downloads the archive,
  streams it into a temporary table with `COPY`, and replaces the imported
  categories in one transaction, so lookups keep working during the import.
  An import may name only some categories. Custom categories are edited in
  the console and are never replaced: an archive category with the name of a
  custom one is skipped.
- **The proxy** serves absolute-form HTTP and `CONNECT`.
  - It strips hop-by-hop headers and adds no `X-Forwarded-For` or `Via`.
  - Without a gateway, it resolves the name itself and refuses it if *any*
    address is loopback, link-local, multicast, reserved, in a blocked range
    (the session pool, the manager's networks), or private (RFC 1918, CGNAT,
    ULA). Private ranges are allowed only when `egress.allowed_networks` or
    the policy's `allowed_networks` lists them. It then dials an address it
    checked, so DNS rebinding does not work.
  - With a gateway, the name goes to the gateway's dialer unresolved, so the
    lookup happens on the far side. IP literals are still checked.
  - A `CONNECT` tunnel must start with a TLS ClientHello or an HTTP request.
    If the ClientHello names another host than the `CONNECT`, that name is
    filtered too.
  - A blocked plain-HTTP request gets a block page (`403`). A blocked
    `CONNECT` gets a `403`.
- **Safe search**: the proxy connects to the vendor's safe host instead
  (`forcesafesearch.google.com`, `restrict.youtube.com`, `strict.bing.com`,
  `safe.duckduckgo.com`). Those hosts serve the original sites'
  certificates, so this works without decryption. The DNS server answers
  those names with a CNAME to the safe host. Chromium also gets
  `ForceGoogleSafeSearch` and `ForceYouTubeRestrict`.
- **HTTPS inspection** (`inspect_tls`) is opt-in per policy.
  - The proxy terminates TLS with a leaf certificate for the host (ALPN
    `http/1.1`). The leaf is signed by an ECDSA P-256 inspection CA,
    generated once under `<data_dir>/egress/` (key `0600`). Leaves last 7
    days and are cached in memory.
  - Each decrypted request is filtered with its path and forwarded over a
    new TLS connection, verified against the system roots. A certificate
    failure shows an error page. WebSocket upgrades are piped through.
  - Blocked HTTPS gets the block page.
  - `tls_bypass_domains` are tunneled untouched.
  - Sessions trust the CA through browser policies (`CACertificates`,
    Firefox `Certificates`) and the system store (an init script runs
    `update-ca-certificates`). The CA can be downloaded at
    `/admin/egress/ca.crt`.
- **DNS**:
  - Names the policy blocks get `NXDOMAIN`, unless a path of the host is
    allowed.
  - `AAAA`, `HTTPS` and `SVCB` get empty answers: session networks are IPv4,
    and `HTTPS` records could announce Encrypted Client Hello.
  - Other queries are forwarded to the gateway's DNS server or, for direct
    sessions, to the manager's resolvers.
  - A gateway without a DNS server gets `SERVFAIL`, so that lookups do not
    leak to the host's resolvers. Proxied browsers do not need DNS.
  - If port 53 cannot be bound, the DNS server is disabled with a warning,
    and sessions keep Docker's default resolver.
- **Browser policies** are written into sessions before they start, for
  defence in depth and so that proxy settings are locked.
  - Chromium-family browsers get a managed `webtopui-egress.json` in their
    `policies/managed` directories (Chromium, Chrome, Brave, Edge), with
    `ProxySettings` (`fixed_servers`), QUIC and DNS-over-HTTPS off, and
    `URLBlocklist`/`URLAllowlist`.
  - Firefox gets `policies.json` (`Proxy`, locked; `DNSOverHTTPS` off;
    `WebsiteFilter`; `Certificates`) at `/etc/firefox/policies/`, which takes
    precedence over the installation's `distribution/policies.json`.
    Firefox reads only one file, so an init script merges the image's own
    policies into it at container start, with ours winning (`jq`).
  - Browsers cap lists at 1000 entries; the proxy enforces the rest.
  - The environment sets `http_proxy`/`https_proxy` (upper and lower case)
    and `no_proxy=localhost,127.0.0.1,::1`.
- **Logging**: blocked requests become `web.blocked` session events (host,
  URL without query, reason, rule, categories), at most once a minute per
  host. With `log_allowed`, allowed requests become `web.allowed` events, at
  most once every 5 minutes per host. Each session is capped at 120 events a
  minute. Policy changes reach running sessions within seconds: the API
  invalidates the caches, and policies are reloaded every 30 seconds.
  Browser policies change for sessions launched afterwards.

## Consequences
- Filtering cannot be bypassed from inside the container: an `--internal`
  network has no route, and the proxy checks every destination. What
  remains possible is tunneling through allowed HTTPS sites, as with any web
  filter.
- Without inspection, HTTPS filtering sees only host names. Path rules and
  block pages for HTTPS need `inspect_tls`. Inspection breaks pinned apps
  (use the bypass list) and lets webtopUI see decrypted traffic.
- The browser lists differ from the proxy at the edges. Chromium lets the
  more specific rule win, while the proxy lets the allow list win. The proxy
  is authoritative.
- The full UT1 archive (27 MB) holds 69 categories and 5.8 million
  domains, 4.6 million of them in `adult`. Measured on PostgreSQL 17 (6
  cores): parsing takes 1.5 s, and the import 3.5 minutes. Almost all of
  that is the sorted insert into the indexed table, which stays readable
  meanwhile. The table takes 690 MB (355 MB of rows, 335 MB of indexes).
  It peaks near twice that during a re-import, until autovacuum reclaims
  the old rows. A category lookup that misses the cache takes about
  0.3 ms. An import can therefore be limited to chosen categories
  (`only`); without `adult` the full lists are about 1.2 million domains.
- Docker 29's embedded DNS forwards the lookups of internal-network
  containers to an explicit `--dns` server on the same network, with the
  container's own address as source (checked), so the DNS server can tell
  sessions apart.
