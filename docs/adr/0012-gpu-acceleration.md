# 0012. GPU acceleration and Wayland per workspace

Status: Accepted (2026-12-08)

## Context
Selkies renders and encodes on the CPU unless the container gets a GPU, and
software H.264 encoding is the main cost of a streamed session (risk R2).
LinuxServer's Selkies images use a GPU when it is passed in:

- Intel/AMD: `--device /dev/dri`, with `DRINODE` (render) and `DRI_NODE`
  (VA-API encode).
- NVIDIA: `--runtime nvidia --gpus all --device /dev/nvidia-modeset`.

They can also run a Wayland stack instead of X11 (`PIXELFLUX_WAYLAND=true`,
overridden by `SELKIES_WAYLAND`). That is Selkies' own compositor with Xwayland
for X11 apps. Which GPU and which display stack work depends on the host and
on the image. Docker checks devices only when it starts a container, not when
it creates one.

## Decision
- GPU and display stack are **workspace** settings (`gpu`, `gpu_device`,
  `force_wayland` columns), like CPU and memory. They are not group policies,
  because they depend on the image and the host, not on who launches the
  session. They are off by default.
- **Intel/AMD (`dri`)**: the session gets exactly one render node (default
  `/dev/dri/renderD128`) at the same path, never the whole `/dev/dri` and never
  a card node, so it cannot drive displays (KMS). `DRINODE` and `DRI_NODE` are
  both set to that node, so frames stay on the GPU from render to encode.
  LinuxServer's init adds the desktop user to the node's group.
- **NVIDIA (`nvidia`)**: a device request equal to `--gpus all` (or
  `--gpus device=<ids>`), and `NVIDIA_DRIVER_CAPABILITIES=all`. The `nvidia`
  runtime is named only when Docker has it registered, since `--gpus` also
  works through the toolkit's hook alone. `/dev/nvidia-modeset` is passed when
  the host has it. If Docker cannot find it at start, the container is created
  again without it.
- **Force Wayland** sets `PIXELFLUX_WAYLAND=true` and `SELKIES_WAYLAND=true`, so
  an image default cannot undo it. When it is off, the image chooses.
- Docker's start errors for a missing render node or a missing NVIDIA toolkit
  become launch errors that say what to fix. Compatibility warnings in the
  console flag NVIDIA on Alpine-based tags, NVIDIA without the `nvidia` runtime,
  and Force Wayland on built-in flavors that LinuxServer documents as X11 only.
  The built-in registry records each desktop flavor's Wayland support.
- Changes to GPU settings are recorded in the audit log.

## Consequences
GPU sessions share the host's GPU kernel driver, a wider attack surface than a
CPU-only container. That is why it is opt-in per workspace and limited to
render nodes. There is no GPU inventory or per-GPU session limit on a single
host. Phase 4 adds both, with GPU-aware placement across agents. Verified on a
virtio-gpu (virgl) host: a session on `/dev/dri/renderD128` with Force Wayland
reports `[Wayland] Renderer: GL on /dev/dri/renderD128` and runs XFCE under
labwc. The NVIDIA path is only covered by unit tests and the error path, for
lack of an NVIDIA host.
