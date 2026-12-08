# Installing webtopUI (single host)

webtopUI runs as one manager container next to PostgreSQL. The manager creates
a container per desktop session on the same Docker host, puts each one on its
own private network, and is the only thing exposed: no session container ever
publishes a port.

```
browser ──HTTPS──▶ webtopUI manager ──private network per session──▶ webtop / app container
                   (dashboard, API, gateway)
```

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
- **Egress is all or nothing for now**: by default sessions can reach the
  internet and your LAN like any container. The `internet_access` policy
  turned off puts a session on an internal Docker network with no route out
  at all (only the Docker networks its workspace joins). Finer egress
  controls are planned for v0.4.
- **The desktop-events listener** (`:8082` inside the manager) is reachable
  only from session networks and checks a per-session token. Do not publish
  it.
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
Sessions share a GPU; there is no per-GPU session limit yet.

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

## Backups

- PostgreSQL: `docker compose exec db pg_dump -U webtopui webtopui > webtopui.sql`
- The `webtopui-data` volume: `secret.key` (signs logins and encrypts session
  credentials), `tls/`, `acme/`
- Profile volumes (`docker volume ls --filter label=webtopui.kind=profile`)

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

See also: [configuration.md](configuration.md) for every setting, and
[upgrade.md](upgrade.md) before updating.
