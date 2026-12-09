# Installing webtopUI

webtopUI runs as one manager container next to PostgreSQL. The manager creates
a container per desktop session on the same Docker host, puts each one on its
own private network, and is the only thing exposed: no session container ever
publishes a port.

```
browser ──HTTPS──▶ webtopUI manager ──private network per session──▶ webtop / app container
                   (dashboard, API, gateway)
```

This guide starts with one host. To add Docker hosts or run several
managers, see [Multiple hosts](#multiple-hosts-scale-out).

## Requirements

| | |
|---|---|
| Host | Linux, amd64 or arm64 |
| Docker | Engine **28 or newer** recommended (API 1.48). 20.10+ works; see [Docker < 28](#docker-older-than-28). Compose v2. |
| DNS | Subdomain routing (default): a host name **and its wildcard**, e.g. `webtop.example.lan` and `*.webtop.example.lan`, pointing at the host. Path routing needs only the host name. |
| GPU (optional) | Intel/AMD with a `/dev/dri` render node, or NVIDIA with driver 580+ and the NVIDIA Container Toolkit; see [GPU acceleration](#gpu-acceleration-and-wayland) |
| Sizing | About 200 MiB RAM per idle XFCE session and 0.5–1 CPU core per session while streaming a mostly static desktop (video playback costs far more). Ten streamed sessions peaked at 2 GiB RAM on a 6-core, 8 GiB host; see [testing.md](testing.md). |

## Quick start

```sh
git clone <this repository> webtopui && cd webtopui
make image                       # or: docker buildx build -t webtopui:latest .
cd deploy
cp .env.example .env             # then edit it (at least POSTGRES_PASSWORD and WEBTOPUI_PUBLIC_URL)
docker compose up -d
docker compose logs webtopui     # shows the one-time setup token
```

Open `WEBTOPUI_PUBLIC_URL`, enter the setup token and create the first
administrator. To skip the token, set `WEBTOPUI_ADMIN_USERNAME` and
`WEBTOPUI_ADMIN_PASSWORD` in `.env` before the first start (they are only used
while no administrator exists).

Then, as the administrator:

1. **Admin → Workspaces → Add from registry**: install a desktop (for example
   *Ubuntu XFCE*) or an app. Installing pulls the image and pins its digest; the
   row shows the progress and turns *Ready*.
2. **Admin → Users**: create accounts. New users join the *All Users* group,
   which can launch every workspace installed with the default groups.
3. **Dashboard → Launch**. The desktop opens embedded in the dashboard; *New
   tab* opens it on its own page. Sessions keep running when the tab closes and
   can be resumed from any device until they expire.

Next steps for a team:

- Sign people in with your directory: **Admin → Sign-in providers** (OIDC,
  SAML 2.0 or LDAP/AD; see [sso.md](sso.md)), and map its groups on
  **Groups**.
- Require a second factor with the `require_2fa` policy on a group or in
  **Settings**.
- Allow sharing (`sharing`, `sharing_links`) on the groups that need it. It
  is off by default.
- Delegate administration with **Roles**, and connect other tools with
  **API keys** ([api.md](api.md)).

## Routing modes

### Subdomain routing (default, recommended)

Every session is served from its own origin,
`https://<session-id>.webtop.example.lan`. A desktop's web page therefore
cannot read the dashboard's cookies or call its API, even if a user with
`sudo` modifies the web client inside their container.

You need a wildcard DNS record. Typical homelab setups:

- Pi-hole / dnsmasq: `address=/webtop.example.lan/192.168.1.10`
- AdGuard Home: a DNS rewrite for `*.webtop.example.lan` and one for
  `webtop.example.lan`
- A public zone: `webtop.example.com A …` and `*.webtop.example.com CNAME webtop.example.com`

For a quick local try, `*.localhost` names resolve to the loopback address in
Chrome and Firefox without any DNS: use `WEBTOPUI_PUBLIC_URL=https://webtop.localhost:8443`
and `WEBTOPUI_PORT=8443`.

`WEBTOPUI_SESSION_DOMAIN` defaults to the public URL's host name; set it if
sessions should live under another domain.

### Path routing (fallback)

`WEBTOPUI_ROUTING_MODE=path` serves sessions under
`https://webtop.example.lan/s/<session-id>/` and needs no wildcard DNS or
certificate. Sessions then share the dashboard's origin: **a user who can
modify the desktop's web client (for example with sudo) could run script with
the dashboard's privileges.** The admin console warns about this on every
workspace that allows sudo. Use path routing only when all users are trusted
or sudo stays off.

## TLS

Set `WEBTOPUI_TLS_MODE`:

| Mode | Use it when | Notes |
|---|---|---|
| `selfsigned` (compose default) | Homelab, LAN only | webtopUI creates a local CA (10 years) and a server certificate for the host name and its wildcard (397 days, renewed at start-up when less than 30 days remain). Download the CA once from `https://<host>/ca.crt` and import it into your OS or browser trust store. Files live in `/data/tls`. |
| `acme` | The host has a public DNS name | Let's Encrypt via [certmagic](https://github.com/caddyserver/certmagic). Subdomain routing needs a wildcard certificate, so DNS-01 is required: set `WEBTOPUI_ACME_DNS_PROVIDER=cloudflare` and `WEBTOPUI_ACME_DNS_API_TOKEN` (a token with *Zone → DNS → Edit*). In path mode, without a DNS provider, the certificate is obtained in the background after start-up through TLS-ALPN-01, which needs the CA to reach the manager on host port **443** (`WEBTOPUI_PORT=443`). To use HTTP-01 as well and redirect plain HTTP, set `WEBTOPUI_TLS_HTTP_LISTEN=:8081` and publish host port 80 to it. Certificates are kept in `/data/acme` and renewed automatically. |
| `manual` | You already have certificates | `WEBTOPUI_TLS_CERT_FILE` / `WEBTOPUI_TLS_KEY_FILE` (mount them). Files are re-read within a minute of changing, so renewals need no restart. |
| `off` | Behind your own reverse proxy | See below. |

Browsers only allow the desktop stream (WebCodecs), clipboard and microphone in
a secure context, so serve users over HTTPS. Plain `http://` works only on
`localhost`.

### Behind a reverse proxy

Set `WEBTOPUI_TLS_MODE=off`, keep `WEBTOPUI_PUBLIC_URL=https://…` (what users
type), bind the manager to the proxy only (e.g. `WEBTOPUI_BIND=127.0.0.1`) and
list the proxy in `WEBTOPUI_TRUSTED_PROXIES` so client IPs come from
`X-Forwarded-For`. The proxy must:

- route both `webtop.example.com` and `*.webtop.example.com` to the manager,
- pass the original `Host` header,
- forward WebSocket upgrades and not buffer responses,
- not add its own authentication or cookies on session hosts.

Caddy:

```caddyfile
webtop.example.com, *.webtop.example.com {
	tls {
		dns cloudflare {env.CF_API_TOKEN}
	}
	reverse_proxy 127.0.0.1:8443
}
```

nginx:

```nginx
map $http_upgrade $connection_upgrade { default upgrade; '' close; }
server {
	listen 443 ssl;
	server_name webtop.example.com *.webtop.example.com;
	ssl_certificate     /etc/ssl/webtop/fullchain.pem;   # wildcard certificate
	ssl_certificate_key /etc/ssl/webtop/privkey.pem;
	location / {
		proxy_pass http://127.0.0.1:8443;
		proxy_http_version 1.1;
		proxy_set_header Host $host;
		proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
		proxy_set_header X-Forwarded-Proto https;
		proxy_set_header Upgrade $http_upgrade;
		proxy_set_header Connection $connection_upgrade;
		proxy_buffering off;
		proxy_read_timeout 1d;
		client_max_body_size 0;
	}
}
```

## Security model in one page

- **The manager is root-equivalent**: it holds the Docker socket. Protect the
  host and the `.env` file accordingly.
- **Session containers publish no ports.** Each runs on its own bridge network
  (`webtopui-net-<id>`, from `10.213.0.0/16` by default); the manager joins
  that network to proxy the stream, and other sessions cannot reach it. Run
  `sudo scripts/check-exposure.sh` with two sessions running to verify this on
  your host.
- **Users never see container credentials**: each session gets a random
  password, and the gateway adds it to every proxied request. Each browser
  allowed into a session gets its own Selkies token: the owner, each share,
  each admin shadow. Revoking one cuts that browser off at once (secure
  mode, [ADR 0014](adr/0014-sharing-through-selkies-secure-mode.md)).
- **Defaults are locked down**: sudo off, `no-new-privileges`, no Docker inside
  sessions, microphone and webcam off, sharing off, and Selkies' own sharing
  links and collaboration disabled. Administrators open features per
  workspace or group.
- **Egress is open unless a policy closes it**: by default sessions can
  reach the internet and your LAN like any container. Policies can restrict
  this:
  - `internet_access` turned off puts a session on an internal Docker network
    with no route out at all (only the Docker networks its workspace joins).
  - A **web filter** or an **egress gateway** also puts the session on an
    internal network. Its only way out is the manager's filtering proxy and
    DNS resolver, which apply the filter and send the traffic directly or
    through the gateway (a VPN or an upstream proxy). LAN and private
    addresses stay unreachable unless the filter allows them.
- **Recording and thumbnails** use a per-session token for Selkies'
  computer-use API, which only the manager knows. The gateway refuses those
  routes to browsers.
- **The desktop-events listener** (`:8082` inside the manager) is reachable
  only from session networks and checks a per-session token. The same goes
  for the egress proxy (`:3128`) and DNS resolver (`:53`), which only serve
  registered session addresses. Do not publish them.
- **The threat model** is in [security/threat-model.md](security/threat-model.md).
- **GPUs are opt-in per workspace**: only render nodes (Intel/AMD) or the
  NVIDIA devices the toolkit provides are passed in, never card nodes. See
  [GPU acceleration](#gpu-acceleration-and-wayland).

## Persistent profiles

Workspaces with a profile mode of *Enforced* (or *Opt-in*, when the user
ticks it at launch) keep `/config` (the desktop user's home) in a Docker
volume per user and workspace,
`webtopui-profile-<user>-<workspace>`. It survives session deletion and is
mounted again on the next launch.

A profile is only ever used by one session. Two desktops writing the same
home directory break each other: the display login, the sound server and
browser profiles all keep state there. So with a persistent profile, each
user can run **one session of that workspace at a time**. Launching it again
offers to resume the running session, and a new one can start once the old
one has shut down. Turning the option off does not delete the volumes.
Users can reset their own profile in **Account → Profiles**, and admins can
reset anyone's (`users.manage`).

A volume lives on one Docker host, so with [several hosts](#multiple-hosts-scale-out)
a user's sessions of that workspace always start on the host that has it.
Set the workspace's *Profile storage* to *S3* to make profiles roam instead:
when a session stops or ends, `/config` is saved as
`<prefix>/<user id>/<workspace id>.tar.gz` in the bucket configured in
**Admin → Settings → Roaming profiles**, and restored on whichever host the
next session lands. The volume on the last host is reused as is when the
session lands there again. Paths such as `.cache` are left out (the list is
editable), and profiles over the size limit (default 2048 MB) are not
saved; the last saved copy stays. Saving stops the desktop first, so
stopping and ending sessions take as long as the upload. When an upload
fails (S3 unreachable, profile too large), the session still ends and the
user's next session starts on the host that kept the volume, until an
upload succeeds. Until a bucket is configured, *S3* workspaces keep
profiles on the host.

## GPU acceleration and Wayland

By default sessions render and encode video on the CPU. Each workspace's
**Graphics** settings (admin console → Workspaces → edit) can give its
sessions a GPU and force the Wayland display stack. Changes apply to sessions
launched afterwards.

| GPU | What sessions get | Host setup |
|---|---|---|
| None | CPU rendering and encoding | Nothing |
| Intel / AMD | One DRI render node (default `/dev/dri/renderD128`) for OpenGL/Vulkan rendering and VA-API encoding. Rendering and encoding use the same node, so frames stay on the GPU. | A working kernel driver (`ls /dev/dri` shows `renderD128`, …). The render node's group needs read/write access, which is the default. |
| NVIDIA | All GPUs, or the indexes/UUIDs you list (`0,1`), for rendering and NVENC encoding, plus `/dev/nvidia-modeset` when the host has it (Vulkan) | NVIDIA driver 580 or newer and the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html). Then run `sudo nvidia-ctk runtime configure --runtime=docker` and restart Docker. Not supported by LinuxServer's Alpine-based images. |

On a host with several GPUs, list them with `ls -l /dev/dri/by-path`
(Intel/AMD) or `nvidia-smi -L` (NVIDIA) and set the workspace's *GPU device*.
Sessions share a GPU. To limit how many sessions use each GPU of a host,
set *Sessions per GPU* on the host (**Admin → Hosts**).

**Force Wayland** runs the desktop on Selkies' own Wayland compositor instead of
X11 (Xvfb), with Xwayland for X11 applications (`PIXELFLUX_WAYLAND=true`). With
a GPU, the compositor renders on it as well. The image has to support Wayland.
For the built-in desktops, LinuxServer lists:

- **Wayland on request:** every i3 flavor, Ubuntu XFCE, KDE and LXQt, Alpine and
  Arch XFCE, Fedora KDE.
- **Always Wayland:** Alpine KDE, Arch KDE.
- **X11 only:** every MATE flavor, Debian and Fedora XFCE, Debian KDE. The
  console warns when Force Wayland is on for one of these.

For app images and custom images, see the image's documentation.

The console also warns when a workspace asks for NVIDIA but Docker has no
`nvidia` runtime, or uses an Alpine-based tag. A session that cannot get its GPU
fails to launch with the reason, for example a render node that does not exist
on the host.

**Security.** A GPU widens what a session can reach on the host: its kernel
driver is shared with every container that uses it. Sessions only ever get
render nodes, never card nodes (no display control), and keep
`no-new-privileges`, but give GPUs only to workspaces that need them. See
[ADR 0012](adr/0012-gpu-acceleration.md).

## Sandboxed runtimes (gVisor, Sysbox)

A workspace can run its sessions under another OCI runtime registered with
Docker (*Workspaces → edit → Isolation*). The list shows the runtimes the
Docker daemon has; the console refuses a runtime it does not have. See
[ADR 0023](adr/0023-sandboxed-runtimes-and-commit.md).

- **gVisor (`runsc`)** puts a user-space kernel between the desktop and the
  host. It suits untrusted code, at the cost of slower video encoding, and
  some apps do not start under it. Install it as the
  [gVisor docs](https://gvisor.dev/docs/user_guide/install/) describe
  (`runsc install` adds it to `/etc/docker/daemon.json`), then reload Docker
  (`sudo systemctl reload docker`; running containers are not affected).
- **Sysbox (`sysbox-runc`)** runs system containers. It is what *Docker in
  Docker* needs: the session gets `START_DOCKER=true`, so LinuxServer's
  images start their own Docker daemon, without `--privileged`. Install it
  with the [Sysbox package](https://github.com/nestybox/sysbox#installation)
  for your distribution.

GPU acceleration cannot be combined with a non-default runtime.

## Egress gateways (VPN)

An egress gateway sends the traffic of the sessions that use it out
through a VPN or an upstream proxy, not from the host's own address.
Create gateways in *Admin → Network → Egress gateways*:

- **VPN (gluetun)**: webtopUI runs one [gluetun](https://github.com/qdm12/gluetun)
  container per gateway. It supports WireGuard and OpenVPN with most VPN
  providers, or your own server (`VPN_SERVICE_PROVIDER=custom`). Set the
  gluetun variables for your provider in the gateway. Put credentials
  (`WIREGUARD_PRIVATE_KEY`, `OPENVPN_PASSWORD`, …) under *secret
  variables*: they are sealed in the database and never shown again.
  webtopUI sets gluetun's HTTP proxy, control server and firewall itself,
  and refuses those variables.
- **Upstream proxy**: an `http://`, `https://` or `socks5://` proxy with
  optional credentials.

Then select the gateway in the `egress_gateway` policy of a group or
workspace. Or allow users to pick from the gateways assigned to their
groups when they launch (*user-selectable*).

Every session that uses a gateway gets an internal network, so its
traffic can only leave through the manager, which sends it into the
gateway. If the tunnel is down, connections fail: they never go out
directly.

Host requirements for VPN gateways:

- **`/dev/net/tun`** on the Docker host (present on most Linux hosts).
  gluetun gets this device and the `NET_ADMIN` capability, and nothing
  else.
- **The `wireguard` kernel module** (`sudo modprobe wireguard`) for kernel
  WireGuard. Without it, gluetun falls back to its slower userspace
  implementation.
- **Outbound access** from the host to the VPN provider's endpoints.

The manager creates `<prefix>-egress-<id>` containers on their own
`<prefix>-egress-net-<id>` networks and joins those networks. Containers
restart with Docker (`unless-stopped`). They are recreated when the gateway
changes, and removed when it is deleted or disabled. The gateway list
shows each gateway's health and public IP address. Only TCP goes through a
gateway: QUIC and other UDP traffic are blocked, and browsers fall back to
TCP. See [ADR 0019](adr/0019-egress-gateways.md).

## Session recording

With the `recording` policy on (*Settings*, a group or a workspace), every
session it applies to is recorded from launch to end. The recorder is part
of Selkies 2.3+, so it needs a LinuxServer Selkies image. Users see a "this
session is recorded" notice unless `recording_notice` is off. The video
has no sound. Recordings appear in *Admin → Recordings*:

- `recordings.view` lists recordings and plays them in the browser.
- `recordings.download` downloads them.
- `recordings.manage` deletes them and sets storage.

Every playback and download is in the audit log.

- **Storage**: the data volume (`/data/recordings`) by default, or an
  S3-compatible bucket (AWS S3, MinIO, Ceph, SeaweedFS, Garage, …) set in
  *Admin → Recordings → Storage*.
- **Size**: about 0.3–2 MB per minute at the default 10 fps. The recorder
  only encodes when the screen changes, so idle sessions cost almost
  nothing.
- **Segments**: recordings are cut into segments (30 minutes by default),
  and each segment is stored when it ends. The data volume also holds
  segments waiting to be stored (`/data/recordings-spool`).
- **Retention**: `recording_retention_days` deletes videos automatically.
  The list keeps a *deleted* entry with the metadata.
- **Tamper detection**: the manager checks each recorder every 30 seconds.
  A recorder that was stopped is restarted and the interruption is
  audited. A session whose recording cannot run is paused.

## Multiple hosts (scale-out)

From 0.6, sessions can run on more Docker hosts than the manager's own, and
several managers can serve the same installation. Nothing changes until you
add a host: the manager's own Docker daemon is the host `local` in the zone
`Default`.

```
browser ──HTTPS──▶ load balancer ──▶ manager replicas ◀──mutual TLS (outbound)── webtopui-agent on each Docker host
                                     (API, gateway)                              ──▶ session containers
```

Each extra Docker host runs **`webtopui-agent`**, the manager image started
with the `agent` argument. The agent dials out to every manager replica
on the agent port (TCP **8444**) with mutual TLS, so the host needs no
inbound ports. The manager drives the host's Docker through the agent, which
only allows what webtopUI itself does; streams, the egress proxy, DNS and
webhooks are relayed through the same connection. See
[ADR 0024](adr/0024-host-agents-tunnel-and-pki.md).

### Adding a Docker host

1. **Open the agent port.** The compose file publishes port 8444 on
   loopback only. Set `WEBTOPUI_AGENT_BIND` (for example `0.0.0.0` or the
   address the hosts reach) and allow TCP 8444 from the hosts in your
   firewall. Agents dial `WEBTOPUI_CLUSTER_ADVERTISE`, which defaults to the
   public URL's host name and port 8444. Set it when agents reach the
   manager by another name or port, for example
   `WEBTOPUI_CLUSTER_ADVERTISE=10.0.0.10:8444`.
2. **Make the image pullable.** New hosts run the agent from
   `WEBTOPUI_AGENT_IMAGE` (default `webtopui:latest`, which only exists
   where you built it). Push the manager image to a registry the hosts can
   pull from and set `WEBTOPUI_AGENT_IMAGE=registry.example.com/webtopui:0.6.0`.
   Workspace images must be pullable by every host too; images built
   locally on the manager's host, and images created from sessions without
   a registry, are not.
3. **Create a join token**: **Admin → Hosts → Join tokens**. Choose the zone
   and labels the new hosts get, how many hosts may use the token (empty:
   unlimited until it expires) and its lifetime (default 24 hours). The
   token and a ready-made command are shown once.
4. **Run the agent** on the new host (Linux with Docker; 28 or newer
   recommended):

   ```sh
   docker run -d --name webtopui-agent --restart unless-stopped \
     -v /var/run/docker.sock:/var/run/docker.sock -v webtopui-agent:/data \
     -e WEBTOPUI_AGENT_MANAGER=webtop.example.com:8444 \
     -e WEBTOPUI_AGENT_JOIN_TOKEN=wtj1.… \
     -e WEBTOPUI_AGENT_NAME="$(hostname)" \
     registry.example.com/webtopui:0.6.0 agent
   ```

   The agent enrolls, keeps its key and certificate in the `webtopui-agent`
   volume, and needs no token after that, restarts included. The token
   carries the fingerprint of the cluster's CA, so the agent refuses a
   manager that presents another CA. `WEBTOPUI_AGENT_NAME` is the host's
   name in the console, here the machine's host name; without it, it is the
   agent container's host name, which is its container ID unless you pass
   `--hostname`. The agent image has a health check: it reports unhealthy
   when no heartbeat reached the manager in the last 2 minutes. The other
   agent settings are in [configuration.md](configuration.md#host-agent).
5. The host appears under **Admin → Hosts** with its CPUs, memory, disk,
   GPUs, Docker version and runtimes. On its page you can set labels, the
   zone, `max_sessions`, CPU and memory overcommit, and sessions per GPU.

The host must reach the registries of the workspace images. Image
pre-pull keeps them on every host of a zone (see below); a host without the
image pulls it on the first launch. GPUs and sandboxed runtimes are set up
on each host as for a single host ([GPU](#gpu-acceleration-and-wayland),
[runtimes](#sandboxed-runtimes-gvisor-sysbox)); the scheduler only sends a
workspace to hosts that have what it asks for.

### Placing sessions

The scheduler picks a host for each launch. It skips hosts that are
offline, draining, disabled, outside a strict zone, missing a label the
workspace requires (*Host labels* on the workspace), without the GPU or
runtime the workspace needs, full, or overcommitted. Among the rest it
prefers the preferred zone, then a host that already has the image, then
the least loaded (**spread**, default) or the most loaded (**bin-pack**)
host. Switch the strategy under **Admin → Hosts**. When no host fits, the
launch fails with every host's reason. See
[ADR 0025](adr/0025-scheduler-zones-and-zone-gateways.md).

- **Drain** a host before maintenance: running sessions continue, new ones
  go elsewhere. **Disable** also removes its staged sessions.
- **Revoke** a host to cut it off: its certificate is refused and its
  tunnels close. **Delete** forgets a revoked or disconnected host once it
  has no sessions; its containers and volumes on the machine stay.
- A host is **offline** after 60 s without a heartbeat. Its sessions are
  kept so that a host that only rebooted gives them back. Connecting to one
  answers `503 host_offline` and an open tab says the server is
  unreachable. When the agent comes back, sessions whose container is gone
  or stopped are marked as errors and cleaned up.

### Zones

Zones group hosts, for example by site or region. **Admin → Hosts → Zones**
manages them. Every host belongs to one; join tokens without a zone put
new hosts in the default zone.

- **Preference.** The `zone` policy key (system, group or workspace) sets
  the preferred zone. `zone_restrict` makes it strict (no fallback to other
  zones). `zone_user_choice` lets users pick a zone in the launch dialog.
  A replica with `WEBTOPUI_ZONE` prefers its own zone when nothing else
  says otherwise.
- **Image pre-pull.** Each zone pulls the images of `all` enabled
  workspaces (default), only the `selected` ones, or `none`, on every host
  of the zone whose labels match. The leader checks every 10 minutes and
  when a host connects.
- **Zone gateways.** A zone may have its own public URL and session domain,
  served by a manager replica near its hosts. Its sessions' links then use
  that address. The session domain defaults to the host of the zone's
  public URL, as the main one does. Give it DNS and a certificate like the main address (in
  subdomain mode, the wildcard of its session domain), and point it at a
  replica of the same installation.

### Sessions on agents only

To keep the manager's machine free of desktops, set
`WEBTOPUI_LOCAL_DOCKER=false`. The manager then runs sessions only on agent
hosts and does not use the Docker socket. On an installation that ran
sessions locally before, drain the host `local` first and wait for its
sessions to end. Once it shows as offline you can delete it on its page;
persistent profiles kept on its volumes start over on another host (their
volumes stay on the machine). Egress gateways (VPN) need a replica with local Docker; see
below.

### Several manager replicas

Run two or more managers against the same PostgreSQL database behind a
load balancer. They elect a leader for the periodic work (reaping, usage
limits, staging, pre-pulls, autoscaling); every replica serves users and
accepts agents. See
[ADR 0029](adr/0029-ha-manager-replicas-and-leader-election.md).

- **Same secret key and database.** Set the same `WEBTOPUI_SECRET_KEY` on
  every replica (copy `secret.key` from the first one's data volume). It
  signs logins and seals the cluster CA and stored secrets; a replica with
  another key refuses to start.
- **Own identity.** Give each replica a distinct `WEBTOPUI_REPLICA_ID`
  (`m1`, `m2`, …; otherwise one is generated and kept in its data volume)
  and its own `WEBTOPUI_CLUSTER_ADVERTISE`, the address agents reach
  **that** replica at. Agents connect to every replica.
- **Local Docker off** on replicas that run on different machines
  (`WEBTOPUI_LOCAL_DOCKER=false`), and run an agent on every Docker host
  instead. Every replica would otherwise call its own daemon `local`.
- **TLS.** Terminate TLS at the load balancer and run the managers with
  `WEBTOPUI_TLS_MODE=off` ([behind a reverse proxy](#behind-a-reverse-proxy)),
  or give every replica the same certificate (`manual`). `selfsigned` and
  `acme` keep their state per replica.
- **Load balancer.** Check `/healthz` (answers `ok` while the process runs;
  `/readyz` also checks the database), pass WebSocket upgrades, and retry
  a failed connection on another replica. HAProxy:

  ```haproxy
  backend webtopui
      balance roundrobin
      option httpchk GET /healthz
      option redispatch
      retries 2
      timeout tunnel 1d
      server m1 10.0.0.11:8443 check   # each replica's WEBTOPUI_PORT
      server m2 10.0.0.12:8443 check
  ```

  No sticky sessions are needed: logins, connect links and share tokens
  work on every replica.
- PostgreSQL is the remaining single point; make it highly available with
  its own tools.

### Staging, roaming profiles and cloud storage

- **Staging** keeps sessions of a workspace started ahead of demand
  (**Admin → Workspaces → Staging**). A launch that would build the same
  container takes one over and is ready in well under a second. Sessions
  with a persistent profile, recording, watermark, or volume, file or
  storage mappings are never staged. See
  [ADR 0026](adr/0026-session-staging.md).
- **Roaming profiles** keep persistent profiles in S3 so they follow users
  between hosts. Configure the bucket in **Admin → Settings → Roaming
  profiles**, then set *Profile storage* to *S3* on the workspace. See
  [Persistent profiles](#persistent-profiles) and
  [ADR 0027](adr/0027-roaming-profiles-in-s3.md).
- **Cloud storage** mounts S3, WebDAV, Nextcloud, Google Drive, OneDrive or
  Dropbox in desktops through an rclone container per mapping
  (**Admin → Storage**; users map their own under **Account → Storage**
  when allowed). The mounts appear under `/run/webtopui/storage` on the
  session's host, which must be a shared mount (it is on systemd hosts;
  check with `findmnt -o TARGET,PROPAGATION /run`). For Google Drive,
  OneDrive and Dropbox, register an OAuth app with
  `<public URL>/api/v1/storage/oauth/callback` as redirect URI. See
  [ADR 0028](adr/0028-storage-providers-rclone-sidecars.md).

### Autoscaling

**Admin → Hosts → Autoscaling** creates and removes hosts in a zone on
Hetzner Cloud or Proxmox VE: a provider holds the credentials, an
autoscale config sets the minimum and maximum hosts, the free session slots
to keep, and how long a host must be empty before removal. New hosts get a
single-use join token. *Preview* shows what the autoscaler would do now.
See [ADR 0030](adr/0030-autoscaling-providers.md).

- **Hetzner Cloud**: a project API token with read and write access.
  Servers are set up with cloud-init, which installs Docker when the image
  lacks it (default image `ubuntu-24.04`) and starts the agent.
- **Proxmox VE**: an API token with `VM.Clone`, `VM.Allocate`,
  `VM.Config.*`, `VM.PowerMgmt`, `VM.Audit` and `Datastore.AllocateSpace`,
  and a VM template with Docker installed and the webtopUI boot script
  enabled as a systemd unit (`webtopui-agent-boot.service`, running
  `/usr/local/sbin/webtopui-agent-boot`). To make the template, download
  *Template script* on **Admin → Hosts → Autoscaling** (or
  `GET /api/v1/admin/autoscale/proxmox-template.sh`), run it as root in a
  VM with Docker, then shut the VM down and convert it to a template.
  webtopUI passes the agent's
  settings in the clone's SMBIOS serial number (base64 JSON with the
  manager address `m`, join token `t`, image `i` and environment `e`); the
  script reads `/sys/class/dmi/id/product_serial`, writes
  `/etc/webtopui-agent.env` (mode 0600) and starts the agent container
  with it. The template must not already contain an agent container.
- The agent image (`WEBTOPUI_AGENT_IMAGE` or the config's own) must be
  pullable by the new machines.

### What stays on the manager's host

- **Egress gateways** (VPN) run as gluetun containers on a replica's own
  Docker host, so they need a replica with local Docker. Sessions on other
  hosts reach them through the relays.
- **Images created from sessions** stay on the session's host. Push them to
  a registry (an option of *Create image*) before other hosts can run them.
- **Staged sessions have no user** when they start: their container has
  no `WEBTOPUI_USER`. Scripts that need the user's name belong in the
  workspace's *assign* hook.

## Backups

- PostgreSQL: `docker compose exec db pg_dump -U webtopui webtopui > webtopui.sql`
- The `webtopui-data` volume: `secret.key` (signs logins and encrypts session
  credentials), `tls/`, `acme/`
- Profile volumes (`docker volume ls --filter label=webtopui.kind=profile`)
  on every Docker host; roaming profiles are in their S3 bucket
- Recordings on the data volume (`/data/recordings`), when not stored in S3
- Agent hosts: nothing besides profile volumes. An agent that loses its
  `webtopui-agent` volume enrolls again with a new join token.

The cluster CA, join tokens and every stored secret are in the database,
sealed with the secret key: back up both together.

## Browsing from the Docker host itself

Chrome and Edge abort page loads with `ERR_NETWORK_CHANGED` when the
machine's network interfaces change, which Docker does each time it creates or
removes a session network. Browsing webtopUI from the Docker host itself can
therefore show a blank dashboard right after a session starts or stops; reload
the page. Other machines on the network are not affected.

## Docker older than 28

Docker publishes a container's ports through the network that provides its
default gateway. When the manager runs in a container it joins every session
network, and on Docker 28+ it does so with a low gateway priority (API 1.48),
so its published port never moves. Docker 20.10–27 have no gateway priority
and pick the gateway network by name: there, the manager's published port can
drop for a moment whenever a session starts or stops (browsers retry, but an
in-flight request can fail). Use Docker 28 or newer.

## Uninstalling

```sh
docker compose down -v      # manager, database and their volumes
docker rm -f $(docker ps -aq --filter label=webtopui.managed=true)
docker network rm $(docker network ls -q --filter label=webtopui.managed=true)
docker volume rm $(docker volume ls -q --filter label=webtopui.managed=true)   # profiles
```

On every agent host, remove the agent first, then run the last three
commands there as well:

```sh
docker rm -f webtopui-agent && docker volume rm webtopui-agent
```

See also: [configuration.md](configuration.md) for every setting, and
[upgrade.md](upgrade.md) before updating.
