# 0017. API keys and second factors

Status: Accepted (2026-12-08)

## Context
External apps (an LMS, a help-desk tool, a CI job) need to launch, connect
and destroy sessions for users without a browser login. Admins and, by
policy, everyone need a second factor stronger than a password.

## Decision
- **API keys** look like `wtui_<id>_<secret>` and are sent as
  `Authorization: Bearer`. Only the SHA-256 of the secret is stored, and the
  key is shown once.
  - A key is bound to a **role** (ADR 0013) and may expire.
  - Calls made with a key need no CSRF token. They are audited as
    `api-key:<name>`.
  - Failed key attempts are rate-limited per address. `last_used_at` is
    updated at most once a minute.
  - Launching for a user takes `user_id` plus `sessions.launch_for_user`,
    which also allows `policy_overrides` limited to settings marked as
    launch settings.
  - A key can mint a connect link for that user's session, and the browser
    that opens it gets the owner's desktop.
- **TOTP** (RFC 6238, SHA-1, 6 digits, 30 s, ±1 step).
  - The secret is sealed with the user ID as associated data.
  - Setup is confirmed with a code before it is saved.
  - The last used time step is stored, so a code works only once.
- **WebAuthn** security keys and passkeys (go-webauthn), with the RP ID set
  to the dashboard host. Several keys per user are allowed.
- **Recovery codes**: ten single-use codes, issued with the first factor and
  regenerated on demand. Stored hashed.
- **Sign-in with a factor**:
  - After the password, the login is held as a short-lived flow. The client
    gets `401 mfa_required` with the methods and a WebAuthn assertion, and
    completes it at `/auth/mfa`.
  - Attempts are rate-limited, and the last factor cannot be removed while
    `require_2fa` applies.
- **`require_2fa`** (system or group policy) lets users sign in, but every
  call except enrolment answers `403 mfa_enroll_required` until a factor is
  added. Admins with `users.manage` can reset a user's factors; this ends
  their logins.

## Consequences
WebAuthn needs the dashboard on HTTPS (or `localhost`) under a stable host
name. Changing `public_url` invalidates registered keys. API keys are as
powerful as their role, so the console shows the role at creation and
recommends a dedicated, minimal role per integration.
