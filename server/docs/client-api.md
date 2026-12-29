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
{"name": "Reeltinee", "version": "v1.11.1", "api_version": "1", "sign_in": ["pairing", "password", "oidc"], "capabilities": []}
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

### Several people on one TV ("Who's watching?", 1.16.0)

A TV can hold several people's own sessions, each added by pairing again
(Add person). Each is that person's account, so Continue watching,
favorites, preferences and kids limits stay theirs. The app keeps one
refresh token per person and sends only the current person's token.
Remove from this TV is `POST /api/v1/auth/logout` with that person's
refresh token.

- `GET /api/v1/me` has `pin_set` (and `kids`). A person with a PIN is
  asked for it before the TV switches to them: `POST /api/v1/me/pin/verify`
  with `{"pin"}`, sent with **that person's** token, is 204 when it's
  right (or no PIN is set) and 403 `wrong_pin` otherwise. Wrong guesses
  are counted per person: 5, then one every 5 minutes (429 `rate_limited`
  with `Retry-After`).
- `PUT /api/v1/me/pin` with `{"pin": "1234" | null, "current_pin"}` sets,
  changes or turns off the PIN. From a paired device, `current_pin` is
  needed once a PIN is set. The web app's Settings resets a forgotten
  one without it. A kids profile can't have one (403 `kids_no_pin`) and
  is never asked.
- A server before 1.16.0 leaves `pin_set` out and answers 404 to both:
  treat every person as having no PIN.

### Households and profiles (behind a capability)

`GET /api/v1/server` has `capabilities` (absent on older servers, which
means none). When it lists `"profiles"`, the server has households with
profiles, and a client follows [profiles.md](profiles.md) instead of
holding one session per person: one session per device, switched with
`POST /api/v1/profiles/switch`, the kids lock enforced by the server. The
server builds it in but keeps it off (`REELTINEE_PROFILES`, default
`false`) until every login's household is set up; while it is off the
profiles endpoints answer 404 `profiles_off` and this section's model
stands.

With it on, these existing endpoints change, as profiles.md details:
`GET /api/v1/me` gains `household`, `profile`, `permissions` and `grant`,
and its `kids` and `pin_set` follow the active profile; `PUT /api/v1/me/pin`
and `POST /api/v1/me/pin/verify` are the active profile's PIN, with wrong
guesses counted per device; `POST /api/v1/auth/logout` needs
`grown_up_pin` on a kids profile; `POST /api/v1/auth/pair/approve` takes
`grant` and `profile_id`; and a kids profile gets 403 `kids_profile` from
the endpoints it can't use.

## Errors

Errors are JSON, `{"error": {"code": string, "message": string}}`, with a
status code. A client shows `message` when it has nothing better. `429` comes
with `Retry-After` (seconds) when the server is busy starting a stream.

Playback tickets (1.13.0 on):

- `410 ticket_gone` on any `/api/v1/playback/{id}` route: the server doesn't
  have the ticket (it restarted, the ticket went idle or ended at shutdown,
  or it isn't this user's). Start a new play at the current position, with
  backoff (0, 3, 5, 10, 20, then 30 seconds, for up to 5 minutes), keeping
  the last frame up with "Reconnecting". Don't show an error.
- `409 ticket_ended`: the server ended the ticket on purpose (the same
  user's newer play replaced it, an admin stopped it, the user lost access).
  Show `message` and stop. Starting again would undo the end, and two devices
  of one account would keep replacing each other.
- `503 draining` with `Retry-After` on `POST /api/v1/playback`: the server is
  shutting down. Wait and try again, as for `429`. A proxy's own 502, 503 or
  504, or no answer at all, means the same while the server restarts.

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
| GET | /api/v1/me | 1.11.0 | `kids: true` means a kids profile: hide the admin pages, recording, Keep and problem reports (the server refuses them anyway); `pin_set` (1.16.0) says whether switching to the person asks for a PIN |
| PUT | /api/v1/me/pin | 1.16.0 | Set, change or turn off the person's TV PIN |
| POST | /api/v1/me/pin/verify | 1.16.0 | Check a person's PIN before switching to them |
| GET | /api/v1/me/preferences | 0.13.0 | Guide preferences; `home_rows` (1.11.0) is the Home rows in the person's order, each `{id, hidden}`; `guide_categories` (1.17.1) the guide's channel categories, each `{id, hidden}` |
| GET | /api/v1/categories | 0.1.0 | Channel categories (`?kind=channel`); in the person's order with hidden ones left out, `?all=true` for every one with `hidden` (1.17.1) |
| GET | /api/v1/guide | 0.2.0 | Guide pages |
| GET | /api/v1/channels/{ref}/now | 0.2.0 | Now and next on a channel |
| GET | /api/v1/genres | 0.5.0 | Genres for films or series |
| GET | /api/v1/movies | 0.1.0 | Films |
| GET | /api/v1/series | 0.1.0 | Series |
| GET | /api/v1/series/{ref}/seasons | 0.1.0 | Seasons |
| GET | /api/v1/series/{ref}/seasons/{season}/episodes | 0.1.0 | Episodes |
| GET | /api/v1/search | 0.1.0 | Search |
| GET | `/api/v1/search/dialogue` | 1.21.0 | Lines spoken in films and episodes, with the moment (below) |
| POST | `/api/v1/assistant` | 1.21.0 | "Describe it": find a title from a description; a reply and actions to offer (below) |
| GET | /api/v1/items/{ref} | 0.1.0 | Title detail |
| PUT | /api/v1/items/{ref}/favorite | 0.1.0 | Favorite |
| DELETE | /api/v1/items/{ref}/favorite | 0.1.0 | Unfavorite |
| PUT | /api/v1/items/{ref}/played | 0.1.0 | Mark watched |
| DELETE | /api/v1/items/{ref}/played | 0.1.0 | Mark unwatched |
| GET | /api/v1/items/{ref}/next | 0.5.0 | Up next |
| GET | /api/v1/items/{ref}/similar | 0.19.0 | More like this |
| GET | /api/v1/collections/{ref} | 0.21.0 | A collection |
| GET | /api/v1/library/landing | 0.21.0 | Library landing rows |
| POST | /api/v1/playback | 0.1.0 | Start playback: a ticket. A channel's play may name `next_channels`, the channels beside it in the lineup, for the server to probe ahead (1.17.0) |
| POST | /api/v1/playback/prepare | 1.20.0 | Warm up a play: the body of POST /playback, probed with no ticket and no limit counted; the next play of that version within 5 minutes uses the probe. Send it after a moment on a title page, or on a Continue Watching card in focus |
| POST | /api/v1/playback/{id}/progress | 0.1.0 | Report position |
| POST | /api/v1/playback/{id}/seek | 0.1.0 | Seek through the server |
| DELETE | /api/v1/playback/{id} | 0.1.0 | Stop |
| GET | /api/v1/playback/{id}/trickplay/{name} | 1.11.0 | A preview thumbnail sheet (`{n}.jpg`) of the ticket's `trickplay` (Jellyfin) |
| GET | /api/v1/playback/{id}/on-screen | 1.24.0 | Who is on screen, and when, if the ticket's `on_screen` is true (Jellyfin with the X-Ray plugin); without scenes, the title's `cast` (1.25.0) |
| GET | /api/v1/playback/{id}/{name} | 0.1.0 | The ticket's stream (the ticket's `url` and `raw_url`; `raw_url` since 0.8.0) |
| GET | /api/v1/images/{ref} | 0.1.0 | Artwork, by the paths the server returns; `?w=` asks for it at most that many pixels wide (rounded up to 160, 240, 320, 480, 640, 960 or 1280; 1.21.0), from Jellyfin, Emby and Plex, and is ignored elsewhere |
| GET | /api/v1/dvr | 0.19.0 | Whether recording is offered |
| GET | /api/v1/recordings | 0.19.0 | Recordings |
| POST | /api/v1/recordings | 0.19.0 | Record a program |
| GET | /api/v1/recordings/{id} | 0.19.0 | A recording |
| DELETE | /api/v1/recordings/{id} | 0.19.0 | Delete a recording |
| GET | /api/v1/recording-series | 0.19.0 | Series rules |
| DELETE | /api/v1/recording-series/{id} | 0.19.0 | Delete a series rule |
| GET | /api/v1/sports | 1.17.0 | The sports view: games on the viewer's channels (below) |
| GET | /api/v1/sports/teams | 1.17.0 | Teams to follow |
| GET | /api/v1/sports/stats | 1.17.0 | A game's quick stats (`?event=`) |
| PATCH | /api/v1/me/preferences | 0.13.0 | Save `sports_teams` and `sports_hide_scores` (1.17.0) |
| POST | /api/v1/downloads | 1.17.0 | Save a film or episode for offline (`{item, height}`); 422 for a title that can't be saved (below) |
| GET | /api/v1/downloads | 1.17.0 | The person's offline copies and whether downloads are offered |
| GET | /api/v1/downloads/{id} | 1.17.0 | One copy: state, progress, expiry; a ready one's signed `playlist_url` |
| DELETE | /api/v1/downloads/{id} | 1.17.0 | Remove a copy |
| POST | /api/v1/downloads/sync | 1.17.0 | Renew copies, hear which are revoked, hand in positions watched offline |

Stream and image URLs come from the server's answers, and the client resolves
them against the server address. It doesn't build them itself.

Item detail also carries `people`: the cast and directors as the source lists
them, each `{name, role, kind, image}`. `role` is the character an actor
plays (absent when unknown), `kind` is `actor` or `director`, and `image` is
a path on this server like `backdrop` (absent when the source has no photo).
`cast` and `directors` stay as bare names for older clients; a server that
predates `people` sends none.

### Dialog search (1.21.0)

When `GET /api/v1/server` lists the `"dialogue_search"` capability, Search
can find a line a person remembers. `GET /api/v1/search/dialogue?q=` (3 to
200 characters, 2 of them letters; `limit` 1 to 20) answers `{"hits":
[...]}`, each `{item, start_ms, end_ms, line, before, after, phrase}`:
`item` is the film or episode as other lists give it (an episode with
`series`, `series_title`, `season` and `number`), `line` the line without
markup, `before` and `after` the lines either side (absent at either end),
and `phrase` true when the line has the words as typed, in order (those
come first). Show the title, the line and the time, and offer "Play from
here": start playback with `start_ms` a few seconds before the line (the
web app takes 3 s). A line matches when it has every word of `q`, whole
words, without regard to case or accents, so ask on submit rather than per
keystroke. The server indexes one text subtitle of each title in the
background, a title every few seconds, so a library's first pass takes
hours and answers meanwhile are partial. Without the capability (an older
server, or `REELTINEE_DIALOGUE_SEARCH=false`) the endpoint answers 404
`dialogue_search_off` or 404 `not_found`: show no Lines section.

### Describe it (1.21.0)

When `GET /api/v1/server` lists the `"assistant"` capability, Search can
offer a "Describe it" mode. `POST /api/v1/assistant` with `{"text": "the
episode where they go to the beach"}` (1 to 500 characters) answers
`{"reply", "actions", "conversation"}`: `reply` is one or two plain
sentences to show, and `actions` (at most 3, best first) are each `{type,
item, start_ms?}`. `type` `play` means start playback of `item` (a film or
episode) the usual way, from `start_ms` when it is there (a line's moment;
the web app starts 3 s before it); `open` means show the title's page (an
episode's series page when the app has no episode page). `item` is `{ref,
kind, title, year?, image?}`, an episode with `series`, `series_title`,
`season` and `episode`. Offer each action as a button; never start playback
without the person choosing it. `actions` is empty when nothing fit: show
the reply alone.

To follow up ("no, the newer one"), send the answer's `conversation` with
the next text. The server keeps it for 10 minutes and 5 turns; an empty
`conversation` in an answer means start over. A request can take several
seconds (30 at most): show that it is working. The server's monthly cap may
put the assistant to rest: the answer is then 200 with `"resting": true`
and the reply "The assistant is resting until next month." Each person may
ask 20 times an hour and 100 a day (429 `rate_limited` with `Retry-After`).
502 `assistant_unavailable` means the model couldn't be reached; 404
`assistant_off` means the server has no key (hide the mode).

### Offline downloads (1.17.0)

Item detail and episode lists carry `downloadable: true` for a film or
episode the person may save: one from their own Jellyfin or Emby library,
never live TV, catch-up, recordings, IPTV films or streamed titles (the
server refuses those with 422 whatever the client sends). A client offers
"Save for offline" only there, on iPhone and iPad (Android phones later).

`POST /api/v1/downloads` queues the server's copy (H.264/AAC fMP4 HLS, 720
or 1080 lines). Follow it with `GET /api/v1/downloads/{id}` (`state`
queued, preparing, ready or failed; `progress`) until it is ready, then
download its `playlist_url` (HLS, signed until `url_expires_at`) and keep the copy in the app's own storage, never where
the person can export or share it. The server keeps its copy for a few days
only (`available_until`); the device's copy lasts until `expires_at`.

`POST /api/v1/downloads/sync` with the IDs the device keeps (and any
positions watched offline) renews each copy for 30 days, or answers it
revoked (`downloads_off`, `not_allowed`, `gone`, `unavailable`): delete
those. Sync at launch, on return to the foreground and when the network
comes back; a copy past `expires_at` must not play. Signing out or changing
servers deletes every copy. A server before 1.17.0 answers 404 here and
never sets `downloadable`.

### The sports view (1.17.0)

`GET /api/v1/sports` lists the games the guide shows on the viewer's own
channels, live first, then by start, over the next 36 hours (`?hours=` 1 to
168; `?live=1` for live games only, the Home row "Games on now"). Each game
has `sport` (football, basketball, hockey, baseball, soccer, other), a
`league` label, `state` (`pre`, `live`, `post`), `start`, two `teams`
(away then home when `home_known`; each with `name`, `abbr` for the badge,
`color` when known, `score` when a scores source covers the game, and
`followed`), and `channels`, best first (on now, sharpest picture, number),
each with the channel `Item`, the guide's program `title`, `start`, `stop`
and `live`. Play a channel as from the guide.

Scores are off unless the server's admin turns a source on. With one,
`scores_source` is `"espn"`, a covered game has `scored: true`, `detail`
(the source's status, "4:12 - 3rd", "Final") and `event`, and
`GET /api/v1/sports/stats?event=<event>` gives up to four quick stats, each
`{label, away, home, away_share}` (`away_share` 0 to 1 is the away team's
part of the bar). A game with no `scored` shows no score: the guide alone
found it ("from the guide").

The person's choices are preferences, the same on every device:
`sports_teams` (followed teams, each `{name, abbr, color, sport}`, from
`GET /api/v1/sports/teams`) and `sports_hide_scores` (the no-spoiler
switch). With it on, a client hides every score, stat and `detail` that
gives a result away (the clock stays), and may reveal one game when the
person asks (a long press); the reveal isn't saved. `home_rows` has
`sports_now` for the Home row; a client draws it
only when there are live games.

`home_rows` also has `recent_channels`, `favorite_channels`,
`trending_movies` and `trending_shows`: the
Apple TV and iPhone apps' rows of the channels watched last, the favorite
channels, and the films and series of the sources' trending `shelf_` rows
in `GET /api/v1/home`. It also has `featured_lists` (the library's curated
lists, each collection the media server tags as a shelf, drawn as its own
shelf: `stream_now`'s `stream_source_<n>` rows in `GET /api/v1/library/landing`)
and `collections` (the landing's `collections`, as one row of collection
cards). A client that doesn't draw a row leaves it out, and keeps it in the
list it saves so another device's choice of it stands.

The default order puts what a person was in the middle of first (Continue
watching, then their favorites, which replace the apps' My Library), then
what's new, then what's picked for them, then the rest: `continue_watching`,
`favorites`, `ready_for_you`, `sports_now`, `recent_channels`,
`favorite_channels`, `new_films`, `new_episodes`, `because_you_watched`,
`featured_lists`, `trending_movies`, `trending_shows`, `unfinished_series`,
`your_channels`, `collections`, `top_rated`, `todays_pick`.

### Web pages the app opens

These are pages of the server's web app, opened in the browser, not API
calls:

- `<server>/pair?code=<code>`: approve a pairing (since 0.1.0).
- `<server>/settings/account`: the viewer's account (since 0.13.0).

## What stays out of clients

Sources and their credentials, users and policies, private addresses, and the
server's licenses and configuration all stay on the server. A client has no
built-in server address. The viewer types their own on first run.
