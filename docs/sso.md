# Single sign-on: OIDC, SAML 2.0 and LDAP

webtopUI signs users in with local accounts and with any number of identity
providers. They are configured in **Admin → Sign-in providers** (permission
`auth.manage`) and take effect immediately. The design is in
[ADR 0015](adr/0015-external-identity-providers.md).

Every provider has:

- a **slug**, which appears in its URLs (`/api/v1/auth/sso/<slug>/…`);
- a display name, shown on the login button;
- *Enabled*;
- **Create accounts on first sign-in** (`auto_create_users`). When it is off,
  only users an admin created for that provider can sign in.

The provider page lists the URLs to register at the identity provider, and
**Test** checks that its discovery document, metadata or directory is
reachable.

## How accounts and groups work

- A user is identified by *(provider, subject)*: the OIDC `sub`, the SAML
  NameID (or username attribute when the NameID is transient), or the LDAP
  `entryUUID`/`objectGUID`. Accounts are never matched by username.
  - If the IdP sends a username that a local or other-provider account
    already uses, the sign-in is refused. It is not merged, so a directory
    cannot take over an existing account.
  - E-mail, display name and attributes are refreshed at every sign-in
    (attributes the IdP does not send keep their admin-set values). The
    username is fixed when the account is created.
- **Attributes** (claims mapped in the provider settings, e.g.
  `department ← department`) are stored on the user. Volume and file mappings
  can use them as `{attr:department}`.
- **Group mapping** is set on each group (**Groups → SSO mappings**): a
  provider plus a value. The value is a group name, a claim value (Keycloak
  sends paths like `/engineering`), or an LDAP group DN.
  - At every sign-in the user is added to the groups whose values the IdP
    sent, and removed from mapped groups it no longer sends.
  - Memberships added by hand are never touched.
  - Because roles are bound to groups, IdP groups can grant admin
    permissions too (see [ADR 0013](adr/0013-rbac-roles-bound-to-groups.md)).
- **Second factor**: OIDC and SAML users use the IdP's MFA; `require_2fa`
  does not apply to them. LDAP users are password users, so local TOTP or
  security keys apply.
- **Sign-out**: with *Single logout* on (the default), signing out of
  webtopUI also signs the user out at the IdP and returns them to the login
  page. Sign-outs started at the IdP end the matching webtopUI logins and
  their desktop connections:
  - OIDC through back-channel logout;
  - SAML through IdP-initiated SLO.

## OpenID Connect

Register a confidential client at the IdP with:

| Setting | Value |
|---|---|
| Redirect URI | `https://<dashboard>/api/v1/auth/sso/<slug>/callback` |
| Post-logout redirect URI | `https://<dashboard>/login` |
| Back-channel logout URI (optional) | `https://<dashboard>/api/v1/auth/sso/<slug>/backchannel-logout` |
| Grant | Authorization code (webtopUI uses PKCE, `state` and `nonce`) |

Then in webtopUI:

| Field | Default | |
|---|---|---|
| `issuer` | *(required)* | Must match the `iss` the IdP puts in tokens; `/.well-known/openid-configuration` is read from it. |
| `client_id`, client secret | *(required)* | The secret is stored encrypted and never shown again. |
| `scopes` | `openid profile email` | Add `groups` (or what your IdP needs) for the group claim. |
| `username_claim` | `preferred_username` | Falls back to the e-mail, then the subject. |
| `email_claim`, `name_claim` | `email`, `name` | |
| `groups_claim` | `groups` | An array, or a string split on commas or spaces. |
| `attribute_claims` | | `{ "department": "department" }` |
| `single_logout` | on | RP-initiated logout through `end_session_endpoint`. |

Notes per IdP:

- **Keycloak**: issuer `https://<host>/realms/<realm>`. Add a *Group
  Membership* mapper (claim `groups`, full path on or off, as you like) to
  the client's dedicated scope.
- **Microsoft Entra ID**: issuer
  `https://login.microsoftonline.com/<tenant-id>/v2.0`. The `groups` claim
  carries group object IDs unless you configure it to emit names, so map
  groups by ID. Use `username_claim: preferred_username` (the UPN).
- **Google Workspace**: issuer `https://accounts.google.com`. Google sends
  no group claim, so assign groups in webtopUI.
- **Authentik, Okta, Zitadel, Dex**: standard; enable a groups scope or
  claim.

## SAML 2.0

webtopUI is the service provider. It generates its own signing key and
certificate when the provider is created. Give the IdP our metadata, or
these values:

| Setting | Value |
|---|---|
| SP entity ID / metadata | `https://<dashboard>/api/v1/auth/sso/<slug>/metadata` |
| ACS (HTTP-POST) | `https://<dashboard>/api/v1/auth/sso/<slug>/acs` |
| Single logout (Redirect or POST) | `https://<dashboard>/api/v1/auth/sso/<slug>/slo` |

Then in webtopUI:

| Field | Default | |
|---|---|---|
| `idp_metadata_url` or `idp_metadata_xml` | *(one required)* | The IdP's metadata (entity ID, SSO and SLO endpoints, signing certificate). |
| `username_attribute` | the NameID | |
| `email_attribute`, `name_attribute`, `groups_attribute` | common names | E.g. `email`/`mail`/the `…/claims/emailaddress` URI, `displayName`, `groups`/`memberOf`. |
| `attribute_map` | | `{ "department": "department" }` |
| `sign_requests` | off | Sign AuthnRequests (logout messages are always signed). |
| `single_logout` | on | SP-initiated SLO, and accepting IdP-initiated SLO. |

Assertions must be signed by the IdP. The flow cookie that ties the ACS
POST to the browser is `SameSite=Lax`. The ACS stores the result and
redirects, so it works with IdPs on other sites.

## LDAP and Active Directory

LDAP providers do not redirect. The login form gets a provider picker, and
users type their directory username and password. webtopUI searches for the
user with a service account and then binds as them.

| Field | Default | |
|---|---|---|
| `url` | *(required)* | `ldaps://dc.example.com:636`, or `ldap://…` with `start_tls`. Plain `ldap://` without StartTLS sends passwords in clear. |
| `start_tls`, `insecure_skip_verify` | off | Skip verification only for testing. |
| `bind_dn`, bind password | *(required)* | A read-only service account. |
| `base_dn` | *(required)* | Where users are searched. |
| `user_filter` | `(&(objectClass=person)(uid={username}))` | AD: `(&(objectClass=user)(sAMAccountName={username}))`. `{username}` is escaped. |
| `username_attribute` | `uid` | AD: `sAMAccountName`. |
| `email_attribute`, `name_attribute` | `mail`, `cn` | |
| `group_attribute` | `memberOf` | DN values; map them on groups by DN. Only direct memberships. |
| `attribute_map` | | `{ "department": "department" }` |

A wrong password and an unknown user get the same answer. Failed attempts
count toward the per-address sign-in limit.

## Checked against

- Keycloak 26.4 (OIDC with groups, back-channel and RP-initiated logout;
  SAML with SP- and IdP-initiated SLO).
- OpenLDAP 2.4.57 (`osixia/openldap:1.5.0`, plain LDAP on loopback, the
  `memberOf` overlay).

See [testing.md](testing.md#phase-2-exit-criteria).
