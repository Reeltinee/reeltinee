# Client API contract

Reeltinee's native apps live in their own repositories and talk to the server only
through the HTTP API described here. Today those are
[Reeltinee for iPhone and Apple TV](https://github.com/reeltinee/reeltinee-ios) and
[Reeltinee for Android TV and Google TV](https://github.com/reeltinee/reeltinee-android). A client never reads the server's
database, files or configuration, and the server never ships client code.

The full API, admin calls included, is the OpenAPI document the server serves
at `GET /api/v1/openapi.json` (source: `server/internal/api/openapi.json`).
This page is the subset a released client depends on, and the rules for
changing it. `server/internal/api/clientapi_test.go` checks that every
endpoint in the table below is in the OpenAPI document.

## Versions

- **API version**: the path prefix (`/api/v1`) and `api_version` in
  `GET /api/v1/server`. Today it is `"1"`.
- **Server version**: the release, `version` in `GET /api/v1/server`.
  Releases are tagged `v<x.y.z>`, and a release image reports
  `v<x.y.z>`. Versions before 1.0.0 were private releases; 1.0.0, the first
  public one, has every endpoint below. Other builds report `sha-<commit>` (branch images) or `dev`
  (local builds), which clients treat as current.

### Rules for changing the API

Within API version 1, changes are **additive only**:

- New endpoints, new optional request fields, new response fields and new
  enum values are fine. Clients ignore response fields they don't know.
- Removing or renaming an endpoint or field, changing a field's type or
  meaning, or making an optional request field required is a breaking
  change. It needs `/api/v2` and `api_version: "2"`, and the server keeps
  serving `/api/v1` for as long as a released client uses it.
- When a server change touches an endpoint in the table below, say so in the
  pull request and check the client against it.

### Minimum server version

Each client pins the oldest server release that has everything it calls.
The client asks `GET /api/v1/server` before it adopts a server and again at
launch. If the server is older than its minimum, or reports another
`api_version`, the client says so plainly instead of failing screen by
screen.

| Client | Minimum server | API version | Where it is pinned |
|---|---|---|---|
| iPhone and Apple TV (`reeltinee-ios`) | **0.21.0** | 1 | `ServerCompat.minimumVersion`, `Shared/ServerCompat.swift` |
| Android TV and Google TV (`reeltinee-android`) | **0.21.0** | 1 | `ServerCompat.MINIMUM_VERSION`, `app/src/main/kotlin/io/github/reeltinee/app/api/ServerCompat.kt` |

A client raises its minimum when it starts using an endpoint or field that
an older release lacks, and updates this table and the "Since" column below
in the same change.

## Discovery

`GET /api/v1/server` needs no token:

```json
{"name": "Reeltinee", "version": "v0.25.0", "api_version": "1", "sign_in": ["pairing", "password", "oidc"]}
```

`sign_in` lists the sign-in methods this server offers. Native apps use
`pairing`.

## Sign-in and tokens

Native apps sign in by **pairing**, like a TV app:

1. `POST /api/v1/auth/pair/start` with `{"device_name", "device_kind"}`
   (`iphone`, `appletv`, `androidtv`). The answer is `{code, device_secret, expires_in, interval}`.
2. The app shows the code and the address `<server>/pair?code=<code>`.
   Someone signed in to Reeltinee in a browser approves it there.
3. The app polls `POST /api/v1/auth/pair/poll` with `{"device_secret"}`
   every `interval` seconds. It gets `pending` until approved, then
   `approved` with `access_token`, `refresh_token`, `expires_in` and `user`.
4. Leaving the sign-in screen, the app calls `POST /api/v1/auth/pair/cancel`
   with `{"device_secret"}` (1.4.0): the code lasts only while it is on
   screen, and coming back starts again. A code entered after it ran out or
   was canceled answers 410 `pairing_expired`.

A paired app is never an admin (1.4.0), whoever approved it.

After that:

- Every call except discovery and sign-in sends
  `Authorization: Bearer <access_token>`.
- Access tokens last 15 minutes. `POST /api/v1/auth/refresh` with
  `{"refresh_token"}` returns a new pair. Refresh tokens last 30 days and
  **rotate on use**, so the client keeps only the newest one.
- A `401` means the access token lapsed or was revoked. Refresh once and
  retry, and treat a second `401` as signed out.
- `POST /api/v1/auth/logout` with `{"refresh_token"}` ends the session.

The server's sign-in policy (Pocket ID, local accounts, OIDC re-checks) stays
on the server. A client only ever holds its own device's tokens.

## Errors

Errors are JSON, `{"error": {"code": string, "message": string}}`, with a
status code. A client shows `message` when it has nothing better. `429` comes
with `Retry-After` (seconds) when the server is busy starting a stream.

## Endpoints the native apps use

Paths are relative to the server address the viewer typed. "Since" is the
first release with the endpoint. The Android TV app uses the same set except
the recordings (it doesn't record yet), and sends its own device profile
object with each play request.

| Method | Path | Since | Use |
|---|---|---|---|
| GET | /api/v1/server | 0.1.0 | Discovery and version check (no token) |
| POST | /api/v1/auth/pair/start | 0.1.0 | Start pairing (no token) |
| POST | /api/v1/auth/pair/poll | 0.1.0 | Poll pairing (no token) |
| POST | /api/v1/auth/pair/cancel | 1.4.0 | End the code on leaving sign-in (no token) |
| POST | /api/v1/auth/refresh | 0.1.0 | Rotate tokens (no token) |
| POST | /api/v1/auth/logout | 0.1.0 | Sign out |
| GET | /api/v1/home | 0.1.0 | Home rows |
| GET | /api/v1/me | 1.11.0 | `kids: true` means a kids profile: hide the admin pages, recording, Keep and problem reports (the server refuses them anyway) |
| GET | /api/v1/me/preferences | 0.13.0 | Guide preferences; `home_rows` (1.11.0) is the Home rows in the person's order, each `{id, hidden}` |
| GET | /api/v1/categories | 0.1.0 | Channel categories (`?kind=channel`) |
| GET | /api/v1/guide | 0.2.0 | Guide pages |
| GET | /api/v1/channels/{ref}/now | 0.2.0 | Now and next on a channel |
| GET | /api/v1/genres | 0.5.0 | Genres for films or series |
| GET | /api/v1/movies | 0.1.0 | Films |
| GET | /api/v1/series | 0.1.0 | Series |
| GET | /api/v1/series/{ref}/seasons | 0.1.0 | Seasons |
| GET | /api/v1/series/{ref}/seasons/{season}/episodes | 0.1.0 | Episodes |
| GET | /api/v1/search | 0.1.0 | Search |
| GET | /api/v1/items/{ref} | 0.1.0 | Title detail |
| PUT | /api/v1/items/{ref}/favorite | 0.1.0 | Favorite |
| DELETE | /api/v1/items/{ref}/favorite | 0.1.0 | Unfavorite |
| PUT | /api/v1/items/{ref}/played | 0.1.0 | Mark watched |
| DELETE | /api/v1/items/{ref}/played | 0.1.0 | Mark unwatched |
| GET | /api/v1/items/{ref}/next | 0.5.0 | Up next |
| GET | /api/v1/items/{ref}/similar | 0.19.0 | More like this |
| GET | /api/v1/collections/{ref} | 0.21.0 | A collection |
| GET | /api/v1/library/landing | 0.21.0 | Library landing rows |
| POST | /api/v1/playback | 0.1.0 | Start playback: a ticket |
| POST | /api/v1/playback/{id}/progress | 0.1.0 | Report position |
| POST | /api/v1/playback/{id}/seek | 0.1.0 | Seek through the server |
| DELETE | /api/v1/playback/{id} | 0.1.0 | Stop |
| GET | /api/v1/playback/{id}/trickplay/{name} | 1.11.0 | A preview thumbnail sheet (`{n}.jpg`) of the ticket's `trickplay` (Jellyfin) |
| GET | /api/v1/playback/{id}/{name} | 0.1.0 | The ticket's stream (the ticket's `url` and `raw_url`; `raw_url` since 0.8.0) |
| GET | /api/v1/images/{ref} | 0.1.0 | Artwork, by the paths the server returns |
| GET | /api/v1/dvr | 0.19.0 | Whether recording is offered |
| GET | /api/v1/recordings | 0.19.0 | Recordings |
| POST | /api/v1/recordings | 0.19.0 | Record a program |
| GET | /api/v1/recordings/{id} | 0.19.0 | A recording |
| DELETE | /api/v1/recordings/{id} | 0.19.0 | Delete a recording |
| GET | /api/v1/recording-series | 0.19.0 | Series rules |
| DELETE | /api/v1/recording-series/{id} | 0.19.0 | Delete a series rule |

Stream and image URLs come from the server's answers, and the client resolves
them against the server address. It doesn't build them itself.

### Web pages the app opens

These are pages of the server's web app, opened in the browser, not API
calls:

- `<server>/pair?code=<code>`: approve a pairing (since 0.1.0).
- `<server>/settings/account`: the viewer's account (since 0.13.0).

## What stays out of clients

Sources and their credentials, users and policies, private addresses, and the
server's licenses and configuration all stay on the server. A client has no
built-in server address. The viewer types their own on first run.
