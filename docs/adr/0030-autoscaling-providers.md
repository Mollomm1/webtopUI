# 0030. Autoscaling zones with Hetzner Cloud and Proxmox VE

Status: Accepted (2026-12-09)

## Context
Demand for desktops follows the working day. Keeping enough hosts for the
peak wastes money at night; adding hosts by hand is slow. With join tokens
(ADR 0024) a host can join without an admin, so webtopUI can create hosts
itself. Users self-host, so the first providers are a public cloud with a
simple API (Hetzner Cloud) and the common on-premises hypervisor (Proxmox
VE).

## Decision
- **Providers** (`/admin/autoscale/providers`, `hosts.manage`) hold the
  credentials of a Hetzner project (API token, server type, image,
  location, SSH keys, networks, firewalls) or a Proxmox VE node (URL, API
  token, node, template VM ID, full or linked clone, storage, pool, cores,
  memory, CA certificate). Secrets are sealed with the secret key (AAD
  `autoscale:<id>`). A provider in use cannot be deleted
  (`provider_in_use`).
- **Autoscale configs** (`/admin/autoscale/configs`) tie a provider to a
  zone: minimum and maximum managed hosts, standby slots (free session
  slots to keep), slots per host (expected capacity of a new host),
  scale-down delay, boot timeout, labels for new hosts, the agent image and
  a name prefix. New configs start disabled.
- **Plan** (leader, every minute, per enabled config; a pure function
  with a preview endpoint):
  1. Remove managed hosts still not online after the boot timeout, and
     managed hosts that are draining or disabled and have no sessions.
  2. Create hosts while there are fewer managed hosts than the minimum, or
     while free slots plus the slots of hosts still provisioning are below
     the standby target. Never above the maximum, and one host
     provisioning at a time.
  3. Otherwise, and only when nothing is provisioning, remove one managed
     online host that has been empty for the scale-down delay (the one
     empty longest), if the minimum and the standby slots still hold.
  Free slots are `max_sessions` (or slots per host) minus sessions, on
  online active hosts of the zone. Unmanaged hosts count toward free slots
  but are never removed.
- **Create.** A host is named `<prefix>-<6 random>`. The leader makes a
  single-use join token for the zone and labels that expires after the
  boot timeout, and passes a boot payload: its own advertised agent
  address, the token, the agent image and `WEBTOPUI_AGENT_NAME`.
  - Hetzner: cloud-init user data (at most 32 KiB) writes
    `/etc/webtopui-agent.env` (mode 0600) and a start script, installs
    Docker if the image lacks it, and runs the agent container with
    `--env-file`, so the token is never on a command line.
  - Proxmox: clones the template and puts the payload (base64 JSON) in the
    VM's SMBIOS serial number. A boot script in the template reads
    `/sys/class/dmi/id/product_serial`, writes the same env file and starts
    the agent. The template must have Docker and that script with its
    systemd unit; `GET /admin/autoscale/proxmox-template.sh` (*Template
    script* in the console) installs both.
  Instances carry `webtopui-autoscale=<config id>`: a Hetzner label, or on
  Proxmox the tag `webtopui` plus the label in the VM description. They
  are matched to hosts by instance ID or name. Instances that never
  enrolled count as provisioning.
- **Remove.** Disable the host, delete the instance, close its tunnels,
  delete the host row, and audit `host.autoscale_remove` (creation is
  audited as `host.autoscale_create`).

## Consequences
- Only managed hosts are ever deleted, and only when they have no
  sessions. Staged sessions (ADR 0026) count as sessions, so a host
  holding a staging pool is not scaled down.
- Draining a managed host makes the autoscaler delete it once it is empty.
- Scale-up adds one host at a time: the next is created only when the
  previous one is online. Size `standby_slots` for the launches expected
  while a host boots.
- "Empty since" is kept in the leader's memory. A leader change restarts
  the scale-down delay.
- The boot payload names the leader's agent address. The new agent then
  connects to every replica the manager lists.
- The agent image must be pullable by the new host. The default
  `webtopui:latest` is a local build name; push the image to a registry
  and set it per config or with `cluster.agent_image`.
- Proxmox needs a prepared template; Hetzner needs nothing but the
  project.
