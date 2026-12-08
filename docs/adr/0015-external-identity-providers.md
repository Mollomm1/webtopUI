# 0015. External identity providers: OIDC, SAML 2.0, LDAP

Status: Accepted (2026-12-08)

## Context
A small organization signs people in with Entra ID, Google Workspace,
Keycloak, Authentik, Okta or Active Directory. They expect group membership
to follow the directory and signing out to be complete.

## Decision
- Admins configure **providers** in the console, not in the config file, so
  they can be added and tested without a restart. Each provider has a slug
  (`/api/v1/auth/sso/<slug>/…`), a kind, a JSON config validated per kind,
  and an optional secret (client secret or bind password) sealed with the
  instance key.
- **OIDC**: authorization code flow with PKCE, `state` and `nonce`; issuer
  discovery; claims mapped to username, email, display name, groups and
  custom attributes. Single logout uses the provider's `end_session_endpoint`
  with `id_token_hint`; back-channel logout ends matching logins.
- **SAML 2.0** as a service provider: SP-initiated login (AuthnRequests
  signed when the provider is set to; logout messages always are),
  HTTP-POST ACS, IdP metadata by URL or XML. The SP key pair is
  generated per provider and published in our metadata. SP- and
  IdP-initiated single logout are supported.
- **LDAP/AD**: search with a service account, then bind as the user, over
  LDAPS or StartTLS (plain `ldap://` only if the admin configures it). The
  username is escaped into the filter. Groups come from a DN-valued attribute
  (`memberOf` by default; direct memberships only). The login form shows a
  provider picker when an LDAP provider is enabled.
- **Accounts**: a user is identified by (provider, subject), never by
  username. A username already used by another account is refused
  (`ErrUsernameTaken`), so a directory cannot take over a local admin.
  - Providers may create accounts on first login (`auto_create_users`) or
    only admit existing ones.
  - Attributes from claims are stored on the user, for mapping templates.
- **Group mapping**: a group lists provider values (a group name, claim
  value or DN) that make users members. Memberships that came from an IdP
  are re-synchronized at every login. Manual memberships are never touched.
- **Second factor**: OIDC and SAML users rely on the IdP's MFA, so
  `require_2fa` does not apply to them. LDAP is a password check, so local
  TOTP/WebAuthn applies as for local users.

## Consequences
The browser leg of SSO needs a flow cookie (`__Host-webtopui_sso`,
SameSite=Lax), because SAML's ACS is a cross-site POST. Provider changes
apply immediately (the client cache keys on `updated_at`). SCIM provisioning
is not in scope: accounts appear at first login. A user removed from the
directory keeps their webtopUI account (disabled by an admin or simply unable
to sign in) until it is deleted.
