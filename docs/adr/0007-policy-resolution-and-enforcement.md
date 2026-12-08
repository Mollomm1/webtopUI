# 0007. Policy resolution and enforcement through Selkies settings

Status: Accepted (2026-12-08)

## Context
Administrators set behaviour (clipboard, file transfer, devices, sudo, limits)
at system, group and workspace level. LinuxServer's Selkies images read their
settings from environment variables; a `|locked` suffix stops the user from
changing a setting in the client. Spike S3 found image-specific behaviour, for
example the init script rewriting `SELKIES_WEBCAM_ENABLED` unless `NO_WEBCAM`
is set.

## Decision
- A registry of typed policy definitions (`internal/policy`) with defaults
  and the scopes where each may be set.
- Resolution: workspace setting, else the setting of the user's group with the
  lowest priority number (ties by name), else the system setting, else the
  default. The resolved policy is **frozen at launch** and stored with the
  session.
- A pure translator turns a resolved policy into container environment
  variables, locking every security-relevant setting (`|locked`) and hiding
  client controls that do not apply. Golden files pin its output
  (`internal/policy/testdata`); integration tests start real images and read
  back the settings the Selkies server sends to clients
  (`test/integration`).
- Per-image caveats are shown in the admin console as compatibility warnings
  (custom images, kiosk on full desktops, sudo under path routing).

## Consequences
Enforcement is as strong as the image's Selkies server: a custom image not
based on LinuxServer's Selkies base image may ignore the settings, which the
console says. Upstream renames are caught by the integration tests when images
are updated (risk R1).
