# 0023. Sandboxed runtimes per workspace; images from sessions

Status: Accepted (2026-12-09)

## Context
Some workspaces run untrusted code, such as malware analysis or student
labs, and want a stronger boundary than namespaces. Others need Docker
inside the desktop, which plain `runc` only allows with `--privileged`.
Admins also want to turn a configured session into a reusable image
("golden image").

## Decision
- **Runtimes**:
  - A workspace may name an OCI runtime registered with the Docker daemon,
    such as `runsc` (gVisor) or `sysbox-runc` (Sysbox). The empty value
    means Docker's default.
  - The console lists the daemon's runtimes (`GET /admin/docker-runtimes`).
    A workspace cannot be saved with a runtime the daemon does not have.
  - The runtime is recorded on each session.
- **Docker in Docker** (`docker_in_docker`) requires `sysbox-runc`. The
  session gets `START_DOCKER=true` (LinuxServer's Docker mod) and no
  privileges.
- **GPU passthrough and a non-default runtime are mutually exclusive.**
  gVisor and Sysbox do not support device nodes the way runc does.
- **Create image from session** (`POST /admin/sessions/{id}/commit`; needs
  `sessions.exec` and `workspaces.manage`). It works on ready or stopped
  sessions and runs as a background job whose status is polled.
  1. `docker commit` the container with the **source image's** config. The
     container's environment (passwords, tokens, proxy settings) and
     webtopUI's labels are blanked, so they are not baked into the image.
  2. In a throwaway container from that image, delete what webtopUI injected
     (browser policy files, CA certificates, watermark, recording
     directory) and commit again.
  3. Optionally push it with registry credentials given for that request
     only (never stored).
  4. Optionally create a disabled workspace that copies the session's
     workspace and pins the new image by local digest.
  The commit is audited (`session.commit`).

## Consequences
- **Runtimes must be installed by the host admin.** webtopUI does not
  install them; docs/install.md shows how.
- **gVisor costs performance.** It adds syscall overhead (video encoding
  is CPU-bound), and some desktop apps fail under it. The workspace page
  warns about this.
- **A committed image contains whatever the user did**, including files in
  their home directory and browser profile. Committing is an admin action
  for that reason, and the docs say to review the image before sharing it.
