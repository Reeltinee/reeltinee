# Linking Jellyfin and Emby accounts

A Jellyfin or Emby source is per-user: Reeltinee asks the server for each
person's own libraries, resume points and played marks, as that person. So
each Reeltinee user who should see it needs to be linked to their account on the
media server. Someone who isn't linked doesn't see the source at all. (A Plex
source is shared instead: everyone it is visible to sees the server owner's
libraries.)

## Add the source

In **Settings, Sources**, add a source of kind Jellyfin or Emby with:

- the server's base URL, e.g. `http://jellyfin.lan:8096` (Jellyfin 10.9 or
  newer, Emby 4.8 or newer);
- an API key: Jellyfin's **Dashboard, API Keys**, or Emby's **Dashboard,
  Advanced, Security**.

The key is stored write-only: the API and the web app show `********`.

## Find a person's user ID

Linking uses the media server's user ID, a 32-character hex string, not the
username. In Jellyfin or Emby, open **Dashboard, Users**, click the person,
and copy the `userId=` value from the address bar.

## Link someone who already has a Reeltinee account

In **Settings, Sources**, open the source and use **User accounts**: pick the
Reeltinee user and paste the account ID. Their library appears once the source is
indexed for them, a minute or so for a typical library.

The API equivalent is `PUT /api/v1/admin/sources/{id}/accounts/{user}` with
`{"account_id": "..."}` ([`server/README.md`](../server/README.md#sources-and-access)).

## Link someone before their first sign-in

People who sign in through an identity provider ([sign-in.md](sign-in.md))
have no Reeltinee account until they first sign in, so there is no user to pick
yet. Set their account aside by email instead:

```sh
curl -X PUT https://tv.example.com/api/v1/admin/sources/<source id>/pending-accounts \
  -H "Authorization: Bearer <an admin's access token>" \
  -H 'Content-Type: application/json' \
  -d '{"email": "ana@example.com", "account_id": "<their Jellyfin user ID>"}'
```

The admin's token comes from `POST /api/v1/auth/login`, and admin routes
need a sign-in from the last hour.

Their first sign-in links it, but only if the provider gives that email and
marks it verified (`email_verified: true`), so nobody can claim someone
else's account by typing their address. If someone already has that email in
Reeltinee, it is linked to them at once.

## Who sees the source

Linking an account is not enough by itself: the person's groups must also
allow the source (**Settings, Groups**, the group's sources). Admins see
every enabled source, but still only with an account linked on a per-user
one.
