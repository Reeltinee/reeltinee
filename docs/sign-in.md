# Signing in with an identity provider

Reeltinee signs people in three ways: a password made in Reeltinee, a code typed on
a TV (pairing), and an OpenID Connect (OIDC) provider such as Pocket ID,
Authentik, Keycloak, Authelia or Zitadel. This page sets up the provider.
Every setting it names is in [`server/README.md`](../server/README.md#settings).

## 1. Make a client at the provider

Create a confidential OIDC client (one with a secret) with:

| Field | Value |
|---|---|
| Redirect (callback) URL | `<REELTINEE_BASE_URL>/api/v1/auth/oidc/callback`, e.g. `https://tv.example.com/api/v1/auth/oidc/callback` |
| Scopes | `openid`, `profile`, `email`, `groups`, `offline_access` |
| Grant types | authorization code and refresh token |
| PKCE | allowed (Reeltinee sends it) |

`REELTINEE_BASE_URL` must be the exact `https://` address people type, as the
callback URL is built from it.

Two of those scopes matter more than they look:

- **`offline_access`** gives Reeltinee a refresh token. Reeltinee asks the provider
  about every linked person every 15 minutes, so someone removed or disabled
  there loses access here within 15 minutes. Without a refresh token that
  check can't run, and the person's sessions end at the first one: everyone
  is signed out about 15 minutes after signing in. The server logs
  `OIDC provider gave no refresh token (is offline_access allowed?)`. Some
  providers give refresh tokens only when the client is allowed them in its
  settings.
- **`groups`** gives the person's groups, which Reeltinee maps to its own groups
  (step 3). The provider must put them in userinfo or the ID token as a
  `groups` claim, a list of names.

## 2. Tell Reeltinee about it

```yaml
environment:
  REELTINEE_BASE_URL: "https://tv.example.com"
  REELTINEE_OIDC_ISSUER: "https://id.example.com"   # the issuer, as in /.well-known/openid-configuration
  REELTINEE_OIDC_CLIENT_ID: "reeltinee"
  REELTINEE_OIDC_CLIENT_SECRET: "<the client's secret>"
  REELTINEE_OIDC_NAME: "Pocket ID"                  # the button reads "Sign in with Pocket ID"; "SSO" if unset
```

Keep the secret out of the compose file where you can: Docker secrets, an
`env_file` readable only by you, or your orchestrator's secret store.

## 3. Decide who gets in

With the defaults (`REELTINEE_OIDC_CREATE_USERS=true`, and so
`REELTINEE_OIDC_REQUIRE_GROUP=true`), anyone the provider signs in gets a Reeltinee
account on first sign-in, **but only if they are in a provider group mapped
to a Reeltinee group**. Map one before anyone signs in:

1. Sign in as the first admin (the password one from `REELTINEE_ADMIN_USERNAME`
   and `REELTINEE_ADMIN_PASSWORD`).
2. In **Settings, Groups**, make a group (say `family`), set which sources it
   sees, and put the provider's group name in **OIDC group**.
3. For admins, make a group with **Members are admins** ticked and map it to
   the provider's admin group.

Membership follows the provider at every sign-in and every 15-minute check:
someone taken out of the provider group leaves the Reeltinee group too. Groups
with no provider group are managed by hand in Reeltinee and left alone.

If the provider sends no `groups` claim at all, nobody gets in while
`REELTINEE_OIDC_REQUIRE_GROUP` is on (the server logs `OIDC provider sent no
groups claim`). With it off, people get in but lose every provider-mapped
group, admin included. Fix the provider's scope or claim mapping rather than
turning the requirement off.

To make accounts yourself instead, set `REELTINEE_OIDC_CREATE_USERS=false`:
someone with no Reeltinee account is then refused (`not_provisioned`). An OIDC
sign-in links to an existing account by the provider's subject, never by
name or email.

## 4. Passwords, once the provider works

Password sign-in stays on, alongside the provider, unless you turn it off:

- `REELTINEE_PASSWORD_LOGIN=false` turns it off everywhere. Only the provider
  and pairing remain.
- `REELTINEE_PASSWORD_LOGIN_HOSTS` offers it only at some addresses, such as the
  server's LAN address. The browser chooses the `Host` header, so this
  setting only limits anything when the reverse proxy sets `Host` itself or
  routes only its public name to Reeltinee. If you aren't sure, use
  `REELTINEE_PASSWORD_LOGIN=false`.

## If nobody can administer the server

If the only admins sign in through the provider and the provider stops
admitting them, or every admin was disabled, run this on the server:

```sh
docker compose exec reeltinee reeltinee reset-admin --no-password <username>   # make an OIDC user admin again
docker compose exec -T reeltinee reeltinee reset-admin admin < new-password.txt  # or set a password (made if missing)
```

With a password it reads the first line of stdin, sets it, and signs that
user out everywhere. A password works only while password sign-in is on.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| The provider says the redirect URI is invalid | the client's callback URL doesn't match `REELTINEE_BASE_URL` + `/api/v1/auth/oidc/callback` exactly (scheme, host, port) |
| `no_access` after signing in | the person is in no provider group mapped to a Reeltinee group, or the provider sends no `groups` claim |
| `not_provisioned` | `REELTINEE_OIDC_CREATE_USERS=false` and nobody made their account |
| Everyone is signed out about 15 minutes after signing in | no refresh token: allow `offline_access` (and refresh tokens) on the client |
| Signed out within 15 minutes of a change at the provider | working as intended: the provider is the source of truth |
| An admin page asks to sign in again | admin pages need a sign-in from the last hour; the provider is asked again |
