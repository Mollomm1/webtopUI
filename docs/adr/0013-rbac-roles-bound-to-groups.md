# 0013. RBAC: roles are permission sets bound to groups

Status: Accepted (2026-12-08)

## Context
v0.1 had two kinds of user, admin and user. Teams need delegated
administration. A help desk resets passwords, a workspace curator installs
images, an LMS integration launches sessions for students. None of them
should be able to make themselves administrator. Users already belong to
groups, and with SSO the identity provider decides those groups.

## Decision
- A **permission** is a fixed key (`users.manage`, `sessions.shadow`,
  `sessions.launch_for_user`, …; `internal/rbac`). `*` means every
  permission, including ones added later.
- A **role** is a named set of permissions bound to **groups**. A user holds
  the union of the roles of their groups. Users with `role: admin` hold `*`.
  Built-in (system) roles cannot be renamed or have their permissions
  changed. Only their group bindings can.
- Permissions are checked per endpoint (`perm(…)` in `internal/api`). The
  OpenAPI contract names the permission of each admin operation
  (`x-permission`).
- **No escalation**: whoever grants something must already hold it.
  - Creating or editing a role needs every permission it has before and
    after the change.
  - Creating an API key needs the key's role.
  - Editing, resetting or deleting a user needs every permission the target
    holds.
  - Adding someone to groups needs every permission those groups grant.
  - Making a user admin needs `*`.
- The admin console shows only what the caller's permissions allow, and
  editors without the matching `*.manage` permission are read-only.
- Session access is separate from admin permissions. Owners and the people
  they share with reach a session through ownership and shares. Admin
  permissions reach any session, and every such use is audited.

## Consequences
Group membership is now security-relevant, so IdP group mappings decide
admin rights. This is intended: an IdP group "webtop-helpdesk" can carry the
help-desk role. Permissions are coarse (per resource type, not per object).
Scoping an admin to a subset of groups or workspaces is left for later.
