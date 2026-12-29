# Nested profiles: the API contract

Reeltinee is moving from "one account per person" to **households with
profiles** (the Netflix model). This page is the contract the server, the
web app, the Apple apps and the Android apps build against at the same time.
It extends [client-api.md](client-api.md); everything there still holds
unless this page says otherwise.

The order of work: this contract first; then the tables and the one-time
upgrade, the server's endpoints, the web app, the Apple apps and the
Android apps, all at once against it; and last, switching the capability on
with the household merge and invitations ("Household administration", below).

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
answers them 404 `profiles_off`. A server advertises
the capability only when its profiles flag is on. Clients ship with both paths, and pick at launch and
whenever they adopt a server. A client treats a capability name it doesn't
know as absent.

## The model

- A **login** is how someone signs in: a password or Pocket ID (OIDC)
  account, the `users` row of today. Logins keep their ids, so `/me.id`,
  passwords, Pocket ID subjects and sessions stay as they are.
- A **household** has one or more logins and one or more **profiles**.
  Every existing login becomes its own household with one profile at the
  upgrade; an admin then merges a family into one household ("Household administration").
  A second login joins a household by invitation ("Household administration").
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
| Login | Password, Pocket ID identity, sessions, server admin, group membership, mapped accounts on per-person library sources, agent tokens, recording quotas, the DVR scheduling permission, download permission, problem reports (with the profile noted) |
| Household | Profiles, recordings and series rules (each noting the profile that made it), the optional narrowing of the server's sources, paired TVs' grants |
| Server | Sources (one set the server owner curates; every household sees all of it unless narrowed for that household), groups, settings |

While profiles are off, the server enforces group and default policy.
On each startup before activation and once more at activation, it copies
each login's effective source limits to its household and kids limits to
its default profile. An unrestricted household sees all server sources.
An empty source list gives access to none.

After activation, edits to group source and kids limits leave existing
households and profiles unchanged. Policy still sets the initial limits
for a new standalone login. An invited grown-up joins an existing
household and shares its source limits. Group admin rights still apply.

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

- a password, Pocket ID or browser sign-in uses the login's default profile.
  With profiles on, Pocket ID must confirm fresh authentication through
  `auth_time`. Otherwise the browser keeps its previous kids profile in
  that household or the sign-in is refused.
- a pairing with a `household` grant: the profile its approver was using when
  they approved it, and no other ("Pairing" below);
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

All but the switch's second step need a signed-in session (`Authorization: Bearer`, or the web app's
cookies with the CSRF header) and answer 404 `profiles_off` while the
capability is off.

| Method | Path | Who | Use |
|---|---|---|---|
| GET | /api/v1/profiles | anyone | The household's profiles this device may switch to |
| POST | /api/v1/profiles/switch | anyone | Switch the session to a profile: new tokens, or with `prepare` a switch to confirm |
| POST | /api/v1/profiles/switch/confirm | its switch token | Make a prepared switch: new tokens |
| POST | /api/v1/profiles/switch/cancel | its switch token | Make sure a prepared switch can't happen |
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
counted per session lineage and, on unpaired kids profiles, by login as
well. Each allows five tries, then one every five minutes (429 `rate_limited`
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

### Switching in two steps

A switch in one step ends the old session as it answers, so a client that
never gets the answer is signed out. Every client switches in two steps
instead:

1. **Prepare:** `POST /profiles/switch` with `"prepare": true`
   (`switch-prepare-request.json`). The profile, grant and PIN are checked
   as above. The answer (`switch-prepared.json`) has a `switch_token`, how
   long it can be confirmed (`expires_in`, 120 seconds) and the `profile`.
   Nothing has changed: no tokens, no cookies, the same session. A newer
   prepare replaces an older one.
2. **Confirm:** `POST /profiles/switch/confirm` with `{"switch_token": ...}`
   (`switch-token-request.json`). It makes the switch and answers like a
   switch in one step.

**A confirm can be sent again.** For 30 seconds from the switch, however
often it is asked, and until the new session's tokens have been refreshed,
it answers with the same session: the same refresh token and a new access
token. Refresh tokens rotate and end a session on reuse as ever, and no
refresh token ever leads to another profile.

**In a browser** the switch stays in cookies, on a repeat too: it needs the
CSRF header and the refresh cookie of the session that prepared it or, on a
repeat, the one the lost answer brought. The switch token alone is not
enough. A refresh that arrives late with the cookie the switch replaced
answers 401 `session_switched` and leaves the new cookies alone.

**Confirm checks again** that the session and its login are alive, that the
profile is still in the household and the grant, and that the PINs that
allowed the switch haven't changed. It answers:

| | |
|---|---|
| 404 `switch_not_found` | Canceled, replaced, or its session has ended. It can't happen anymore. |
| 410 `switch_expired` | Not confirmed in time. It can't happen anymore. |
| 409 `switch_changed` | A PIN or the household changed. It can't happen anymore; choose the profile again. |
| 409 `switch_committed` | It has happened, and its answer can't be given again. |
| 403 `switch_not_yours` | Another browser's switch. |

**Cancel:** `POST /profiles/switch/cancel` with the switch token answers 200
with what became of that attempt, and touches no other
(`switch-cancel-response.json`): `canceled`, `committed` (it has happened),
or `unknown` (no such switch waits, so it can't happen).

**What a client does**

- It covers the screen from the choice until it knows the outcome, and
  repeats the confirm for about 20 seconds.
- It keeps a record of the switch on the device before it confirms, and
  doesn't confirm if that can't be written.
- It never takes a 401, the old session still working, or an error that isn't
  in the table above to mean that the switch failed: a delayed confirm may
  still arrive. Before it shows the old profile again it cancels, and stays
  covered until it has the answer.
- `committed` with no answer to be had: it uses the session it can still
  check with `/me` (a browser whose new cookies arrived), or signs in again.
- Whoever comes back to an unfinished switch, after leaving "Try again" or
  "Stay", or restarting the app, goes through the launch rule's PIN again,
  for the old profile as for the new one. For a switch that left a kids
  profile that is a grown-up's PIN, though the target has none.
- The web app lets refreshes in every tab finish before it confirms (it gives
  the switch up if one doesn't), and starts none until it is done. Tabs ask
  each other with BroadcastChannel; in a browser without it, or for a tab that
  is asleep, only the record of the switch stops new refreshes, and one
  already on its way isn't waited for.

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
A kids profile that a login starts on cannot be deleted
(409 `kids_login_default`). This keeps a child's sign-in from opening a
grown-up profile. An admin must remove the child's login first. Removing a login's default grown-up profile moves that login's default to the oldest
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
  problem reports; the screens are otherwise the same.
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
  the household, and starts on the grown-up profile the approver was using
  when they approved it, even one with a PIN: they are already in it, so
  nothing opens that they couldn't open. If that profile is gone when the TV
  collects its sign-in, the poll answers 410 `pairing_expired` and the TV
  shows a new code; it never falls back to another profile. A client says so
  before the approval when that profile has a PIN. Asking for the PIN later
  is the client's launch rule, as on any device.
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
- A login with effective kids limits starts with a kids profile. An admin
  starts with an unrestricted grown-up profile. When an admin switches to
  a kids profile, its kids limits and the household's source limits apply.
- A new login (sign-up, the provider's first sign-in, an admin, the
  first-run admin) gets its own household and profile the same way.
  Removing a household's last login removes the household, its profiles and
  their data, as removing a user did before.
- Migration 27 runs once under the migration lock. Servers that predate
  that migration refuse the upgraded database. Later additive migrations
  preserve compatibility with the preceding release.
- **Back up first** using a stopped SQLite database, `VACUUM INTO` or a
  consistent Postgres snapshot. Test a restore with the previous image
  before migrating. Reversing migration 27 or undoing a household merge
  requires restoring the backup. That loses later writes for everyone.
- A login that is a kids person today (a kids group policy) becomes a
  household whose one profile is a kids profile, with no grown-up. Until an
  admin merges it into a family's household, the rules that need a
  grown-up's PIN don't apply to it (there is none to give): it signs out and
  sees Settings as today, and the server's other kids refusals still hold.
- Day one changes nothing for anyone: each session runs as its login's one
  profile, and the capability is advertised only once the profiles flag is on.

After activation, switching the flag off is unsafe if the household
structure or limits no longer match the legacy model. The server refuses
to start in that case or if checking the limits fails. Restore the tested
backup for a rollback that would discard those protections.

## Household administration

Both `/me` and `/profiles` can return `kids_pin_exempt: true` for a migrated
kids profile whose **whole household** has no grown-up. Only this explicit
exception waives the client PIN gates on Settings and logout. A kids-only TV
grant can hide grown-ups and is never evidence of an exception. All kids
limits and refusals still apply.

### Merge preview and commit

A recently signed-in server admin can list households and preview the
change before activation. The list and preview are read-only. With profiles
off, preview projects limits and sources from policy as at first activation.
A kids profile follows household source limits even on an admin login.
A grown-up on an admin login sees all sources. The `sources_change` warning
lists affected kids in `profile_ids`. The other profile operations stay off. All paths here start with `/api/v1`.

`POST /admin/households/merge/preview` takes `household_id` (kept),
`merge_ids` (one or more whole joining households), optional `name` and
optional `sources` (default `"intersection"`, or explicitly `"all"` or an
array of source IDs). An unrestricted list is null. Repeated or missing IDs
are 400, an unknown household is 404. A successful preview returns 200 with
the following fields.

- `digest` (opaque), `can_merge`, `profiles_on`, and `household` with
  `id`, `name` and resulting `sources`.
- `logins[]` with `id`, `username`, `display_name`, `admin`, `disabled`,
  `from_household_id`, `default_profile_id`, `sources_gained` and
  `sources_lost` (each an array of id/name objects), `downloads` (count)
  and `devices[]` with `name`, `kind`, `paired` and `last_seen_at`.
- `profiles[]` with `id`, `name`, `kind`, `avatar`, `color`, `pin_set`,
  `kids_limits`, `from_household_id`, `login_ids` (defaults), local
  `history` and `favorites` counts and `upstream_history`. A profile on a
  TV approved by another login won't see or update its own login's
  Jellyfin history there. Its state there stays in Reeltinee.
- `recordings` with counts `total`, `newly_visible`, `private` (previously
  only the owner could see them), `in_progress` and `series`. Its `items`
  and `rules` identify the recordings and series by `id`, `title` and
  `from_household_id`, with `private`, `newly_visible` and `in_progress` on items.
- `ends` counts `sessions`, `paired`, `pairings`, `push_devices` and
  `invitations` (unused, unexpired links), and flags `own_session`.
  Every session in the kept and joining households at commit ends,
  including phones and paired TVs. Sign in or pair again.
  Apple devices may erase offline copies when signed out.
- `blockers[]` and `warnings[]` with `code`, `message`, `profile_ids` and
  `login_ids`. Resolve blockers first (no grown-up, kids without a grown-up
  PIN, more than 12 profiles or an empty source intersection).

`POST /admin/households/merge` requires profiles on and the same request
plus `digest`. Recheck the plan inside the transaction. Changed membership,
defaults, profile limits or PIN presence, sources or recording visibility
require a new preview (409 `preview_changed`). Device activity and history
counts are snapshots. A blocked plan returns 409 `merge_blocked`, a busy
DVR 503 `busy`. Success returns 200 with `household` (admin list entry),
`sessions_ended` and `signed_out` (this admin must sign in again).
Login credentials, defaults, profile IDs and personal data stay separate.
Recording quotas continue to count per login.

### Invitations

A recent admin can invite a new grown-up when profiles and password
sign-in are available. A seven-day single-use invitation creates one
non-admin login with a new grown-up default profile. Existing logins,
including Pocket ID accounts, join through preview and merge instead.
Only a digest is stored. Keep the invitation in the URL fragment, never
in a query string. Recheck capacity and validity at redemption.
The issuer can sign out after sharing a link. When someone uses it, the
issuer must still be an enabled admin, directly or through a group.
If the issuer is disabled, revoked by the identity provider or no longer
an admin, return the same 404 as for an invalid link.

`POST /admin/households/{household}/invitations` returns 201 with `id`,
`expires_at` and the one-time `token`. The web app opens `/join#<token>`
and immediately removes the fragment from browser history. The admin
can list outstanding invitations with GET on the same path (`items`,
without tokens) and revoke one with DELETE on that path plus `/{id}`.
`POST /auth/invitations/accept` takes `token`, `username` and `password`
in the JSON body. Success is 204. Sign in normally afterward. A username
collision (409) leaves the invitation unused. An unknown, expired,
revoked or consumed credential gets 404. Both issuing and accepting need
a host that offers passwords. A household merge ends outstanding links.

## Rollout checklist

1. Check that all clients support profiles. Keep `REELTINEE_PROFILES` off.
   Before updating the database, stop writes and back up SQLite or take a
   consistent Postgres snapshot. Restore it in isolation with the previous
   image and verify logins, household counts, recording ownership and the
   schema version. Protect the copy like production.
2. Migrations 31 and 32 add merge provenance and invitation storage. Keep
   the old columns through the recovery window. Reversing migration 27 or
   undoing a merge requires restoring a backup. Later writes on **every**
   household will be lost.
3. As a recently signed-in admin, open Settings → Households. Choose the
   household to keep, the joining households and their source access.
   Preview without committing. Review each login, profile, PIN, recording,
   series rule and source change with the owner. Resolve blockers. Check
   which TVs must pair again. Apple TV can discard other legacy sign-ins
   at activation, even on a TV outside the planned merge.
4. Only with approval, stop both replicas for a short maintenance window,
   take a final verified backup and start both with the same profiles flag
   enabled. The server advertises the capability server-wide. A household
   with a single profile skips the picker. Preview again before confirming
   any household. If the effects differ, stop for a fresh review.
5. Confirm the approved merge once. Sign in again, pair TVs with the
   intended grant, check kids limits, private recordings and separate
   histories, and verify old sessions no longer work. If a response was
   lost, inspect household membership before retrying.
