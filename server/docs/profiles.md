# Nested profiles: the API contract

Reeltinee is moving from "one account per person" to **households with
profiles** (the Netflix model). This page is the contract the server, the
web app, the Apple apps and the Android apps build against at the same time.
It extends [client-api.md](client-api.md); everything there still holds
unless this page says otherwise.

The order of work: this contract first; then the tables and the one-time
upgrade, the server's endpoints, the web app, the Apple apps and the
Android apps, all at once against it; and last, switching the capability on
with the household merge and invitations ("Later", below).

The Go shapes are in `server/internal/auth/profiles_contract.go`. The
example answers and requests in
[`profiles-fixtures/`](profiles-fixtures/) decode strictly into them
(`TestProfilesFixtures`), so a fixture and the server can't drift apart.

## The `profiles` capability

`GET /api/v1/server` has `capabilities`, a list of optional features this
server has switched on (always present from the release with this contract;
an older server leaves it out, which means none):

```json
{"name": "Reeltinee", "version": "v1.19.0", "api_version": "1", "sign_in": ["pairing", "password", "oidc"], "capabilities": ["profiles"]}
```

(`server.json`.) **Everything on this page applies only when
`capabilities` has `"profiles"`.** Without it, a client keeps today's model
(one person per session, "Who's watching?" by holding several people's
sessions; client-api.md) and doesn't call any endpoint below; a server
answers them 404 `profiles_off`. The capability stays off on production
until the last step ("Later"). Clients ship with both paths, and pick at launch and
whenever they adopt a server. A client treats a capability name it doesn't
know as absent.

## The model

- A **login** is how someone signs in: a password or Pocket ID (OIDC)
  account, the `users` row of today. Logins keep their ids, so `/me.id`,
  passwords, Pocket ID subjects and sessions stay as they are.
- A **household** has one or more logins and one or more **profiles**.
  Every existing login becomes its own household with one profile at the
  upgrade; an admin then merges a family into one household ("Later").
  A second login joins a household by invitation ("Later").
- A **profile** is a person watching: a name, an avatar, a kind
  (`grown_up` or `kids`), a PIN (grown-ups only) and, on a kids profile, its
  kids limits. Kids profiles have no login.
- **All grown-ups are equal**: any grown-up profile manages kids' profiles,
  resets PINs and deletes the household's recordings. A kids profile does
  none of that.
- Each login has a **default profile**: where a new session of that login
  starts (below), and the profile a client that doesn't know about profiles
  runs as.

What belongs where:

| Scope | What |
|---|---|
| Profile | Watch history and progress, Continue watching, favorites, recent channels (`live_views`), preferences (Home rows, guide categories, subtitles, sports teams), recommendations, the PIN, kids limits, downloads, notifications and follows, Keep requests, dismissed guide suggestions |
| Login | Password, Pocket ID identity, sessions, server admin, group membership, mapped accounts on per-person library sources, agent tokens, the DVR scheduling permission, download permission, problem reports (with the profile noted) |
| Household | Profiles, recordings and series rules (each noting the profile that made it), recording quotas, the optional narrowing of the server's sources, paired TVs' grants |
| Server | Sources (one set the server owner curates; every household sees all of it unless narrowed for that household), groups, settings |

A household's sources: by default every household sees the whole
server-curated set; the server owner can narrow it for a household (this
replaces group source limits; admin endpoints come with the server's work).
Kids limits move from group policy to each kids profile. While the
capability is off, group policy is what the server enforces, as today (the
upgrade copies each login's effective limits into its profile); switching
the capability on copies them again, so a group edit made in between still
counts, and from then on the profile's limits are enforced and group kids
limits are retired.

**Login-scoped rights always follow the session's login**, whichever
profile is active: mapped accounts on per-person library sources, source
access, the DVR scheduling and download permissions, server admin. A
profile's history and favorites are read through the session's login's
source access, so a title that login can't reach doesn't show.

**Direct modes** (an app pointed straight at Jellyfin, Emby or an IPTV
list, no Reeltinee server) stay a local setup on the device: no household,
no profiles, no person item.

## Sessions and the active profile

With profiles on, **every session has exactly one active profile**, and every
request runs as it: personal endpoints (`/me/preferences`, favorites,
progress, `/home`, downloads, notifications, `/me/pin` and the rest) read and
write the active profile's data. There is no "no profile" state, so a
client that doesn't know about profiles keeps working as one profile.

A new session starts on:

- a password, Pocket ID or browser sign-in: the login's default profile;
- a pairing with a `household` grant: the approving login's default profile;
- a pairing with a `kids` grant: the kids profile the approver picked
  (`profile_id`), or the household's oldest kids profile.

`POST /auth/refresh` keeps the active profile. Switching
(`POST /profiles/switch`) replaces the session: new tokens, the old ones
revoked. The new session keeps the old one's login, sign-in method,
`signed_in_at` and sign-in freshness (for admin actions), device name and
kind (as listed in the account's devices), and grant; the device's push
registration moves to the new profile.

**"Who's watching?"** is client UI. At launch a client shows the picker when
the household (as the device's grant allows) has more than one profile,
with today's launch rule; choosing the active profile needs no switch, and
when it has a PIN the client checks it with `POST /api/v1/me/pin/verify`
(no new tokens). Choosing another profile is a switch. Asking again after about 4 hours idle is
a device setting, off by default. A client never switches offline.

## The profile object

```json
{"id": "pr_01JF3QC", "name": "Mia", "kind": "kids", "avatar": "fox", "color": "orange", "pin_set": false,
 "kids_limits": {"max_age": 10, "allow_unrated": false, "live_categories": ["Kids", "Family"]}, "created_at": "2026-12-12T09:01:00Z"}
```

| Field | |
|---|---|
| `id` | Opaque string. Key every per-person cache by it (with the server). |
| `name` | 1 to 40 characters. |
| `kind` | `grown_up` or `kids`. Fixed once made. |
| `avatar` | A preset id, or `null` for initials. |
| `color` | The background color for initials, a preset color id. |
| `pin_set` | Whether picking this profile asks for its PIN. Always `false` on a kids profile. |
| `kids_limits` | Kids profiles only: `max_age` 0 to 18, `allow_unrated`, `live_categories` (channel category names; empty means no live TV). Same rules as today's group kids policy. |
| `created_at` | RFC 3339. |

**Avatars: preset set plus initials.** Preset ids: `fox`, `owl`, `bear`,
`cat`, `dog`, `panda`, `rabbit`, `penguin`, `lion`, `frog`, `whale`,
`robot`. Colors: `red`, `orange`, `amber`, `green`, `teal`, `blue`,
`indigo`, `purple`, `pink`, `gray`. The art and the exact color values are
client assets, designed once with the web app's profiles and shared with the apps.
A client draws the preset; with `avatar` `null`, or a preset or color it
doesn't know (new ones are additive), it draws the name's first letter on
`color` (`gray` when unknown).

A household has at most 12 profiles. PINs are 4 digits, as today.

## Endpoints

All need a signed-in session (`Authorization: Bearer`, or the web app's
cookies with the CSRF header) and answer 404 `profiles_off` while the
capability is off.

| Method | Path | Who | Use |
|---|---|---|---|
| GET | /api/v1/profiles | anyone | The household's profiles this device may switch to |
| POST | /api/v1/profiles/switch | anyone | Switch the session to a profile: new tokens |
| POST | /api/v1/profiles | grown-up | Add a profile |
| PATCH | /api/v1/profiles/{id} | grown-up | Rename, change avatar or color, change kids limits |
| DELETE | /api/v1/profiles/{id} | grown-up | Remove a profile and its personal data |
| PUT | /api/v1/profiles/{id}/pin | grown-up | Set or clear another grown-up's PIN |
| POST | /api/v1/profiles/grown-up-pin/verify | anyone | Check a grown-up's PIN for a kids-lock gate |

Changed endpoints: `GET /api/v1/me` (new fields), `PUT /api/v1/me/pin`
(the active profile's PIN), `POST /api/v1/auth/pair/approve` (a grant),
`POST /api/v1/auth/logout` (a grown-up's PIN to leave a kids profile).

"grown-up" means the session's active profile is a grown-up; a kids profile
gets 403 `kids_profile`.

### GET /api/v1/profiles

```json
{
  "household": {"id": "hh_01JF3Q", "name": "The Rivera household"},
  "profiles": [{"id": "pr_01JF3QA", "name": "Sam", "kind": "grown_up", "avatar": "owl", "color": "teal", "pin_set": true, "created_at": "..."}, "..."],
  "active_profile_id": "pr_01JF3QA",
  "grant": "household"
}
```

Oldest first. A kids profile sees the list too (the picker needs it).
A TV with a `kids` grant sees only the kids profiles. `grant` is present on a
paired device only. Fixtures: `profiles.json`, `profiles-kids-grant.json`.

### POST /api/v1/profiles/switch

```json
{"profile_id": "pr_01JF3QA", "pin": "4821"}
```

(`switch-request.json`.) A switch needs **at most one PIN**, sent as `pin`:

1. Switching **to a grown-up with a PIN** needs that profile's PIN. It also
   covers leaving a kids profile.
2. Otherwise, **leaving a kids profile** (for a grown-up without a PIN, or
   another kids profile) needs any grown-up's own PIN. On a TV with a `kids`
   grant, switching between kids profiles needs none.
3. Otherwise no PIN.

Missing, it answers 403 `pin_required` (case 1) or 403
`grown_up_pin_required` (case 2); wrong, 403 `wrong_pin`. Wrong guesses are
counted per session (so one device's guessing never locks out the
household's other devices): 5, then one every 5 minutes (429 `rate_limited`
with `Retry-After`). A profile outside the household is 404
`profile_not_found`; one outside the TV's grant 403 `profile_not_allowed`.
Switching to the active profile is allowed (and still checks the PIN).

It answers 200 with the token answer of `POST /auth/refresh`, its `user` the
full `/me` of the new session (`switch-response.json`). A bearer client
replaces both tokens; a cookie session (the web app) gets new cookies and
no tokens in the body. The old session ends at once on every replica: its
access and refresh tokens answer 401, and its playback tickets end
(`409 ticket_ended`). So before switching a client stops playback, and
after it drops every per-profile cache (Home, Continue watching, favorites,
preferences, notifications) and reloads. The web app tells its other tabs.

### Adding, changing and removing profiles

`POST /api/v1/profiles` (`create-request.json`) answers 201 with the
profile (`create-response.json`). `kind` is required; `kids_limits` is
required for `kids` and refused for `grown_up` (422 `invalid_profile`);
`color` defaults to one picked from the name. A new kids profile needs at
least one grown-up in the household to have a PIN: otherwise 409
`grown_up_pin_needed` (the client offers to set the caller's PIN first).
The 13th profile is 409 `profile_limit`.

`PATCH /api/v1/profiles/{id}` (`update-request.json`) changes only what it
sends: `name`, `avatar` (a preset id, or `""` for initials), `color`, and
`kids_limits` on a kids profile. `kind` can't change. Answers 200 with the
profile.

`DELETE /api/v1/profiles/{id}` answers 204 and deletes the profile's personal
data (history, favorites, preferences, downloads, notifications). The
household's recordings stay. Refused: the session's active profile (409
`profile_active`), the household's last grown-up (409 `last_grown_up`),
and the last grown-up with a PIN while a kids profile exists (409
`last_grown_up_pin`).
Removing a login's default profile moves that login's default to the oldest
grown-up left. Sessions on a removed profile end (401).

Validation failures are 422 `invalid_profile` with a `message` naming the
field.

### PINs

- `PUT /api/v1/me/pin` (client-api.md) sets the **active profile's** PIN,
  with the same body and rules. A kids profile still gets 403 `kids_no_pin`.
  Clearing the last grown-up PIN in a household that has a kids profile is
  409 `last_grown_up_pin`.
- `PUT /api/v1/profiles/{id}/pin` (`profile-pin-request.json`): any
  grown-up sets (`"pin": "1234"`) or clears (`"pin": null`) another
  grown-up's PIN, for a forgotten one. From a paired device, `current_pin`
  is the caller's own PIN, needed once the caller has one. A kids target is
  403 `kids_no_pin`; the last grown-up PIN rule applies.
- `POST /api/v1/me/pin/verify` stays for older clients and checks the active
  profile's PIN. It grants nothing.
- `POST /api/v1/profiles/grown-up-pin/verify`
  (`grown-up-pin-verify-request.json`): 204 when the PIN is any grown-up's
  in the household, 403 `wrong_pin` otherwise, counted with the switch's
  guesses. It also grants nothing: it is for the kids-lock gates below.

### The kids lock

On a kids profile:

- Settings, Add profile and Remove from this TV are behind a grown-up's
  PIN: the client asks and checks it with
  `POST /profiles/grown-up-pin/verify`.
- Leaving it needs a grown-up's PIN: switching (above), and signing out:
  `POST /api/v1/auth/logout` takes `grown_up_pin` (`logout-request.json`)
  and answers 403 `grown_up_pin_required` or `wrong_pin` without it. The
  check uses the refresh token's session, so it works with a lapsed access
  token. The client asks for it first; a grown-up signing the session out
  from another device ("sign out everywhere", the device list) needs none.
  A client could still just drop its tokens: the server check binds clients
  that play by the rules, and what really holds is that getting back in
  needs a grown-up (pairing approval, a password or Pocket ID).
- The server refuses with 403 `kids_profile` (`error-kids-profile.json`):
  managing profiles and PINs, changing the login's password
  (`POST /me/password`), removing devices or signing out everywhere
  (`/me/devices`), approving a pairing, admin pages, scheduling,
  stopping or deleting recordings, Keep requests and problem reports.
  `permissions` in `/me` says so in advance; clients hide Record, Keep and
  problem reports (owner: "Same screens + limits").
- Kids limits apply on every listing, search, detail, row, ticket, guide,
  recording and download, as today's kids policy does, and now follow the
  profile, even on an admin's login.
- No grown-up's pushes are delivered while the device's active profile is a
  kids profile. A device's push registration follows its active profile.
- The last grown-up PIN can't be cleared while a kids profile exists, and a
  kids profile can't be made before a grown-up has a PIN (and a grown-up
  holding the last PIN can't be removed), so leaving a kids
  profile is always behind a PIN.

### GET /api/v1/me

With profiles on, `/me` gains (`me-grown-up.json`, `me-kids.json`):

```json
{
  "household": {"id": "hh_01JF3Q", "name": "The Rivera household"},
  "profile": {"id": "pr_01JF3QA", "name": "Sam", "kind": "grown_up", "avatar": "owl", "color": "teal", "pin_set": true, "created_at": "..."},
  "permissions": {"manage_profiles": true, "record": true, "keep": true, "report_problems": true, "admin": false},
  "grant": "household"
}
```

The existing fields keep their meaning for the login (`id`, `username`,
`display_name`, `email`, `groups`, `library`, `has_password`, `session`),
except two that now follow the active profile: `kids` (the active profile is
a kids profile) and `pin_set` (its PIN). `is_admin` is the login's admin
right and is false on a paired device, as today; `permissions.admin` is
whether this session may use the admin pages now (false on a kids profile).
`record` also needs the login's DVR permission and a server that records.

### Pairing

`POST /api/v1/auth/pair/approve` gains `grant` and `profile_id`
(`pair-approve-request.json`):

- `"grant": "household"` (the default): the TV may switch to any profile of
  the household, and starts on the approver's default profile.
- `"grant": "kids"`: the TV sees and switches only between the household's
  kids profiles, and starts on `profile_id` (a kids profile) or the oldest.
  A household with no kids profile answers 409 `no_kids_profile`.
- `profile_id` with a `household` grant, or naming a grown-up, is 422
  `invalid_grant`; so is an unknown `grant`.
- When a kids-grant TV's last kids profile is removed, its session ends
  (401) and the TV goes back to pairing.

Only a grown-up approves (a kids profile gets 403 `kids_profile`). A TV holds
**one** session per household from now on, not one per person; the poll's
answer and the tokens are unchanged. A kids-grant TV can't reach a grown-up
profile at all, PIN or not.

The web pair page asks which grant.

### Everything else

Downloads, notifications, push, preferences and history are the active
profile's:

- `GET /downloads` lists the active profile's copies;
  `POST /downloads/sync` renews only the active profile's. A device keeps
  each profile's copies apart and plays only the active profile's; switching
  away doesn't delete them, signing out or changing servers deletes all.
  Offline, the active profile stays as it was.
- Recordings are the household's: every profile lists them (kids within
  their limits), grown-ups may delete any.
- Upstream history (a library source's own watched state) syncs only for the
  login's default profile.

## Errors

New codes, with the shape of client-api.md's "Errors":

| Status | Code | Means |
|---|---|---|
| 404 | `profiles_off` | The capability is off; use today's model |
| 404 | `profile_not_found` | No such profile in this household |
| 403 | `profile_not_allowed` | Not in this TV's grant |
| 403 | `pin_required` | Send the target grown-up's PIN |
| 403 | `grown_up_pin_required` | Leaving a kids profile: send a grown-up's PIN (`error-grown-up-pin-required.json`) |
| 403 | `wrong_pin` | The PIN is wrong |
| 403 | `kids_profile` | A kids profile can't do this |
| 409 | `grown_up_pin_needed` | Set a grown-up PIN before adding a kids profile |
| 409 | `last_grown_up_pin` | The last grown-up PIN can't be cleared while a kids profile exists |
| 409 | `last_grown_up` | The last grown-up profile can't be removed |
| 409 | `profile_active` | That's this session's profile; switch first |
| 409 | `profile_limit` | The household has 12 profiles |
| 409 | `no_kids_profile` | A kids grant, but the household has no kids profile |
| 422 | `invalid_grant` | A pairing's `grant` or `profile_id` doesn't fit |
| 422 | `invalid_profile` | A field is missing or out of range; `message` names it |
| 429 | `rate_limited` | Too many wrong PINs; wait `Retry-After` |

Endpoints that refused a kids person before (with `forbidden` or another
code) answer `kids_profile` with profiles on. A client treats any 403 it
doesn't know as "not allowed" and shows `message`.

## Fixtures

[`profiles-fixtures/`](profiles-fixtures/): `server.json`,
`profiles.json`, `profiles-kids-grant.json`, `me-grown-up.json`,
`me-kids.json`, `switch-request.json`, `switch-response.json`,
`create-request.json`, `create-response.json`, `update-request.json`,
`profile-pin-request.json`, `grown-up-pin-verify-request.json`,
`pair-approve-request.json`, `logout-request.json`,
`error-grown-up-pin-required.json`, `error-kids-profile.json`.

Copy them into a client's tests or its fixture server; they are the same
household (two grown-ups, Sam with a PIN and Alex without, and Mia on a
kids profile).

## Upgrade and rollback

- One transactional upgrade, SQLite and Postgres (migration 27): each
  existing login becomes its own household with one profile, its default,
  both with the login's id, so every id stored before still names the same
  person. The PIN hash moves onto the profile. Per-person tables move to the
  profile (`profile_id`); downloads and Keep requests also keep the login
  that asked, whose source access and accounts they use. Recordings and
  series rules get the household and the profile that made them and keep the
  login that scheduled them. Ids of logins, recordings and media references
  don't change.
- At its first start, the upgraded server copies each login's effective kids
  limits (its groups' or the default policy's, the strictest) onto its
  profile, which becomes a kids profile; an admin's stays unlimited.
- A new login (sign-up, the provider's first sign-in, an admin, the
  first-run admin) gets its own household and profile the same way.
  Removing a household's last login removes the household, its profiles and
  their data, as removing a user did before.
- No dual-write: both replicas restart into the new version once (owner:
  "Short restart OK"). The upgrade runs once, under the migration lock, and
  an older server refuses the upgraded database.
- **Back up first**: the SQLite file (stopped, or `VACUUM INTO`), or a
  Postgres snapshot. Rollback is restoring that backup with the previous
  image; writes after the upgrade are lost.
- A login that is a kids person today (a kids group policy) becomes a
  household whose one profile is a kids profile, with no grown-up. Until an
  admin merges it into a family's household, the rules that need a
  grown-up's PIN don't apply to it (there is none to give): it signs out and
  sees Settings as today, and the server's other kids refusals still hold.
- Day one changes nothing for anyone: each session runs as its login's one
  profile and the capability stays off until the last step.

## Later

Switching the capability on in production, an admin's household merge
(preview, then commit; affected sessions and grants end), invitations for a
second login, re-pairing TVs that hold several people's sessions into one
household session, and removing the old per-person keys and group kids
limits.
