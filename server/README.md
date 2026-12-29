# Reeltinee server

This is the Reeltinee server: one binary that signs people in, indexes the
sources, serves the HTTP API and the web app, and runs FFmpeg to play what a
device can't play as it is.

It builds with Go 1.27 or newer (`go.mod`); the web app needs Node
22.22.2+, 24.15.0+ or 26+ (`web/package.json`). Playback also needs `ffmpeg`
and `ffprobe` (see `REELTINEE_FFMPEG` under Settings); without them the server
runs and refuses to play.

```sh
cd server
go test ./...
REELTINEE_DATA_DIR=/tmp/reeltinee REELTINEE_LISTEN=:8080 \
  REELTINEE_ADMIN_USERNAME=admin REELTINEE_ADMIN_PASSWORD='change me now' go run ./cmd/reeltinee
curl localhost:8080/healthz   # liveness: the process (and a SQLite database) answers
curl localhost:8080/readyz    # readiness: the database answers; 503 draining once it starts shutting down
curl -s localhost:8080/api/v1/auth/login -d '{"username":"admin","password":"change me now"}'
```

The web app is [`web/`](../web) (Vite, TypeScript, Preact, Tailwind), a client
of `/api/v1` like any other. The binary embeds its build; a checkout holds only
a placeholder page, so build it to see the app:

```sh
cd web && npm ci && npm run build      # then serve it without rebuilding the server:
REELTINEE_WEB_DIR=../web/dist go run ./cmd/reeltinee   # (from server/, with the settings above)
cd web && npm run dev                  # or Vite on :5173, proxying /api to :8080
```

A binary with the web app embedded, from the repository root (the build
replaces the placeholder the repository keeps in
`server/internal/webui/dist`, so don't commit that directory afterwards):

```sh
(cd web && npm ci && npm run build)
rm -rf server/internal/webui/dist && cp -r web/dist server/internal/webui/dist
(cd server && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=v0.0.0" -o reeltinee ./cmd/reeltinee)
```

`reeltinee` with no arguments runs the server. Three subcommands do something else
and exit:

- `reeltinee version` prints the version the binary was built with (`dev`
  without `-X main.version=`).
- `reeltinee reset-admin [--no-password] <username>` is the local recovery for a
  server nobody can administer (no enabled admin left, or the only admins
  sign in through a provider that dropped them). It makes `<username>` an
  enabled admin by account, creating it if it doesn't exist. Without
  `--no-password` it reads a new password from the first line of stdin
  (never an argument), sets it and ends that user's sessions; with it, the
  user's sign-in is left alone, for someone who signs in through OIDC. It
  reads the same `REELTINEE_*` settings as the server and can run while the
  server does, e.g. `kubectl exec -i <pod> -- reeltinee reset-admin --no-password ana`.
- `reeltinee db copy [--from …] [--to …]` copies the database into an empty
  one, SQLite to Postgres or back (see [Database](#database)).

## Layout

| Path | What |
|---|---|
| `cmd/reeltinee` | the server binary and its subcommands |
| `internal/config` | settings from `REELTINEE_*` environment variables |
| `internal/store` | the database: SQLite (pure Go, WAL) by default, or Postgres (`REELTINEE_DATABASE_URL`), with numbered migrations for each in `migrations/sqlite` and `migrations/postgres`, applied at startup; the server logs `database ready` with the backend, schema version and the migrations it just applied |
| `internal/httpapi` | HTTP routing, JSON helpers, `/healthz`, `/readyz`, `/api/v1/server` |
| `internal/auth` | sign-in (passwords, OIDC, TV pairing), device sessions, `/api/v1/auth/*`, `/api/v1/me`, `/me/password`, `/me/devices` |
| `internal/source` | the source contract every adapter implements, refs, the stream-URL check |
| `internal/catalog` | the SQLite index of every source's channels, films and series, and its scheduler |
| `internal/api` | the library API (`/api/v1/movies`, `/series`, `/channels`, `/search`, `/categories`, `/genres`, `/library/landing`, `/collections`, `/items`, `/images`, `/home`), the guide (`/api/v1/guide`, `/channels/{ref}/now`), playback (`/api/v1/playback`, live channels and catch-up included) and the FFmpeg relay, preferences (`/api/v1/me/preferences`), player reports, and source, account, group, policy, user, session and server admin (`/api/v1/admin/...`) |
| `internal/playback` | ffprobe, the direct/remux/transcode decision, FFmpeg HLS sessions (shared, reference-counted live sessions included) |
| `internal/watch` | Reeltinee's own watch state (positions, favorites) for shared sources |
| `internal/id` | random IDs and tokens |
| `internal/webui` | serves the web app: the embedded build (`dist/`, a placeholder in the repository) or `REELTINEE_WEB_DIR`; unknown paths get `index.html`. Its CSP allows this server's own files and, for scripts, `https://www.gstatic.com` (the Cast SDK) |

The web app installs to a home screen or as a desktop app (`web/public/manifest.webmanifest`: Add to
Home Screen in Safari, Install in Chrome or Edge), where it opens in its own window without the
browser's bars. It registers no service worker, so it never serves an old build and needs the
server to open.

Its player has two buttons at the right of the controls, Subtitles and Settings, which open one
menu: Audio and Subtitles first, then Quality, **Save data** (Off, Auto, On; a "Save data" badge
shows while it holds the quality down), Play on (this device, Cast, AirPlay), Source video (when
the item has several versions or streamed copies, which come last under their own heading) and the
playback engine's switch. Where the browser can, there is also a picture-in-picture button. For Cast the player page loads Google's sender SDK from
`https://www.gstatic.com`, in Chromium browsers only: the one request the web app makes to
another host. AirPlay sends the usual player's video, so it asks for the new player to be
turned off first, as Cast does for a ticket with no URL a receiver can fetch. Picture-in-picture
with the new player uses Document Picture-in-Picture where the browser has it, or else a stream of
its canvas, and is not offered where neither works. Catch-up plays in the new player from a copy
of the archive, never converted, where the server can make one (see Catch-up, and
webgpu/README.md, Catch-up).

## Image

`server/Dockerfile` builds the container image, from the repository root
(`server/Dockerfile.dockerignore` keeps the context to `server/` and `web/`).
It has three stages:

1. `web` (Node): `npm ci` and `npm run build` in `web/`.
2. `build` (Go): a static binary (`CGO_ENABLED=0`) with that web build
   embedded in place of the placeholder, and `VERSION` as its version.
3. the runtime, `FROM ${RUN_IMAGE}`, with the binary as
   `/usr/local/bin/reeltinee`.

`RUN_IMAGE` must be an image built from [`ffmpeg/`](../ffmpeg): it brings
`ffmpeg` and `ffprobe` on PATH, the VAAPI and QSV drivers, and FFmpeg's
licenses (GPLv2+) in `/opt/ffmpeg/licenses`. The Dockerfile's default is the
published `ghcr.io/reeltinee/reeltinee-ffmpeg:latest`; pass another with
`RUN_IMAGE`, such as one you built from `ffmpeg/` (see its README):

```sh
docker buildx build --platform linux/amd64,linux/arm64 -f server/Dockerfile \
  --build-arg VERSION=v0.0.0 -t reeltinee .
```

The FFmpeg image is built for amd64 and arm64, and so is this one (pass one
`--platform` to build only that). The image runs as
user 65532 (`USER 65532:65532`), listens on port 8080 (`REELTINEE_LISTEN=:8080`)
and writes only under `/data` (`REELTINEE_DATA_DIR=/data`): mount a volume there,
writable by the user the container runs as. The root filesystem can be
read-only.

Published images are `ghcr.io/reeltinee/reeltinee`, tagged with each release's
version (`1.0.0`), its minor (`1.0`), its major (`1`) and `latest`; each release's notes give the
digest and the FFmpeg image it is built on. `.github/workflows/release.yml` builds
them from a `vX.Y.Z` tag, with the Reeltinee engine below.

The new player is not built here. Its prebuilt files (`../webgpu/`,
made by `webgpu/build.sh`; releases take them from the image
`ghcr.io/reeltinee/reeltinee-webgpu-player`, which `.github/workflows/webgpu-player.yml`
builds) are unpacked into `web/public/webgpu/` before the
build, which then serves them at `/webgpu/`. Without them the build still
works, and the image has the usual player only; `--build-arg
WEBGPU_PLAYER=required` makes their absence fail the build. The files'
licenses are in `/webgpu/licenses/`; see `../ACKNOWLEDGEMENTS.md` and
`../webgpu/NOTICE`.

## Settings

Every setting is a `REELTINEE_*` variable. (Before it was published, the server
was called Klieg: it still reads a `KLIEG_*` variable as its `REELTINEE_*` name,
logging it as deprecated, and adopts a data directory's `klieg.db` as
`reeltinee.db`. New installs can ignore this.)

| Variable | Default | |
|---|---|---|
| `REELTINEE_LISTEN` | `:8080` | listen address |
| `REELTINEE_METRICS_LISTEN` | (off) | private address for usage metrics at `/metrics` (Prometheus text): `reeltinee_plays_total{client,live}`, `reeltinee_active_people_7d`, `reeltinee_people_without_library`. Counts only, no names, no authentication: bind it to loopback or the pod address, or guard it with a NetworkPolicy, never the public port or ingress. A bad address stops startup. With several servers, sum the counter (per server, reset on restart) and take the max of the two gauges (the same on every server). |
| `REELTINEE_DATA_DIR` | `/data` | the database, the server key (`secret.key`, made on first start) and anything else written; the only writable path |
| `REELTINEE_DATABASE_URL` | | a `postgres://user:password@host/db` URL: keep the database in Postgres instead of `reeltinee.db` (see [Database](#database)); never logged |
| `REELTINEE_SECRET_KEY_FILE` | | a file holding the server key (64 hex digits, as in `secret.key`), such as a mounted Kubernetes Secret, instead of `secret.key` on the data volume: every server sharing a Postgres database needs the same key (see [More than one server](#more-than-one-server)). The server refuses to start if the file is missing or malformed |
| `REELTINEE_BASE_URL` | `http://localhost:8080` | the public URL people use, `https://…` in any real deployment (even behind a TLS-terminating proxy): it sets the OIDC redirect, and with https the sign-in cookies are `Secure` and named `__Host-…`. Anything but https or a loopback address logs a warning at startup |
| `REELTINEE_LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `REELTINEE_OIDC_ISSUER` | | OpenID Connect issuer, e.g. Pocket ID |
| `REELTINEE_OIDC_CLIENT_ID` | | |
| `REELTINEE_OIDC_CLIENT_SECRET` | | |
| `REELTINEE_OIDC_NAME` | `SSO` | what the web app calls the provider: "Sign in with SSO" on the sign-in page, and in Settings → Account, Users and Server. E.g. `Pocket ID` |
| `REELTINEE_OIDC_CREATE_USERS` | `true` | give a person the provider signs in a Reeltinee account on first sign-in (username from `preferred_username`, else the email's local part, else `user`; lower-case a-z, 0-9, `.`, `_`, `-`) |
| `REELTINEE_OIDC_REQUIRE_GROUP` | same as `REELTINEE_OIDC_CREATE_USERS` | admit only people in a provider group mapped to a Reeltinee group (`groups.oidc_group`), at sign-in and every 15-minute re-check; groups come from userinfo, else the ID token, and none at all is refused. With it off, a sign-in or re-check without a groups claim counts as no groups: the person loses every provider-mapped group (an admin group's included) and keeps only groups an admin set by hand. On by default whenever accounts are created on sign-in, so map a group before the first OIDC sign-in; set `false` only with a provider that admits nobody else |
| `REELTINEE_ADMIN_USERNAME` | | first admin, created at startup only while there are no users; set with the next. 1 to 64 of a-z, 0-9, `.`, `_`, `-` (stored lower-case) |
| `REELTINEE_ADMIN_PASSWORD` | | that admin's password (8+ characters); never logged |
| `REELTINEE_AGENTS` | on if a `REELTINEE_AGENT_TOKEN_<NAME>` is set, else `false` | whether assistants may use Reeltinee over MCP (see [Agents](#agents)); an admin's choice under Settings, Agents wins over it until reset |
| `REELTINEE_AGENT_TOKEN_<NAME>` | | an agent token (`kag_` and 43 base64url characters) for the assistant `<NAME>` (see [Agents](#agents)); never logged, only its SHA-256 is kept. Needs the next |
| `REELTINEE_AGENT_USER_<NAME>` | | the username of the user that agent acts as (or an email exactly one user holds: for a user linked to the OIDC provider, the email the provider verified; for a local account, the one an admin set); a user who hasn't signed in yet is bound once they have (checked every 10 minutes) |
| `REELTINEE_AGENT_RECORD_<NAME>` | `true` | `false`: that agent may not schedule or cancel recordings |
| `REELTINEE_DELEGATE_TOKEN_<NAME>` | | a delegate token (`kdg_` and 43 base64url characters) for the front end `<NAME>` (see [Delegates](#delegates)); never logged, only its SHA-256 is held. Follows `REELTINEE_AGENTS` |
| `REELTINEE_DELEGATE_HOSTS` | | the only `Host` headers at which delegates are answered (as `REELTINEE_PASSWORD_LOGIN_HOSTS`; see [Delegates](#delegates)); empty answers none |
| `REELTINEE_WEB_DIR` | | serve the web app from this directory (a `web/dist` build) instead of the embedded one, read afresh on each request; for development |
| `REELTINEE_TRUSTED_PROXIES` | | reverse proxies (addresses or CIDRs, comma-separated) whose `X-Forwarded-For` gives the client address for rate limiting |
| `REELTINEE_PASSWORD_LOGIN` | `true` | `false` turns password sign-in off at every host, whatever `REELTINEE_PASSWORD_LOGIN_HOSTS` says: `POST /api/v1/auth/login` and password changes answer 403 `password_login_disabled`, and only OIDC and pairing remain. Needs an OIDC provider. Use it rather than `REELTINEE_PASSWORD_LOGIN_HOSTS` when the proxy in front passes `Host` through. `reeltinee reset-admin` still works from the server's shell |
| `REELTINEE_PROFILES` | `false` | `true` switches nested profiles on (households, profiles, the kids lock; [docs/profiles.md](docs/profiles.md)): `GET /api/v1/server` lists the `profiles` capability and the `/api/v1/profiles` endpoints answer. Back up and test recovery before activation. After households or limits change, starting with profiles off can lose protections. The server refuses unsafe rollback or a failed policy check |
| `REELTINEE_PASSWORD_LOGIN_HOSTS` | | if set, the only hosts (comma-separated `host` or `host:port`; a bare host matches any port) where password sign-in is offered: on any other `Host` header `POST /api/v1/auth/login` is a 403 `password_login_disabled` and `GET /api/v1/server` leaves `password` out of `sign_in`, so the web app shows only the other ways in. Only the `Host` the connection sent counts, never `X-Forwarded-Host`. The entry `private` admits any loopback, private (RFC 1918, IPv6 ULA) or CGNAT address literal as the host, from a client whose own address (after `REELTINEE_TRUSTED_PROXIES`) is private too, e.g. in-cluster callers dialling a pod IP. The `Host` header is the client's to write: a named host here is a real limit only if the reverse proxy in front sets `Host` itself or routes only its public name to Reeltinee. E.g. the in-cluster service address, so admins and test accounts sign in from inside while the public host offers only OIDC |
| `REELTINEE_FFMPEG` | `ffmpeg` | FFmpeg, a path or a name looked up on `PATH`. If it or ffprobe isn't found the server still starts, logs a warning, and `POST /api/v1/playback` answers 503 `playback_unavailable` |
| `REELTINEE_FFPROBE` | `ffprobe` | ffprobe, likewise |
| `REELTINEE_TRANSCODE_DIR` | `$REELTINEE_DATA_DIR/transcode` | FFmpeg's scratch space, a directory per session; scratch space (an `emptyDir`) is fine, as what an earlier run left is deleted at start |
| `REELTINEE_IMAGE_CACHE_DIR` | `$REELTINEE_DATA_DIR/images` | where the posters, backdrops and logos fetched from sources are kept, for 7 days each, so they are fetched once and not for every viewer; safe to delete, and scratch space is fine |
| `REELTINEE_IMAGE_CACHE_MB` | `512` | the most that directory holds, in MiB; past it the images used longest ago go. `0` is no limit |
| `REELTINEE_RECOMMENDATIONS` | `true` | "More like this" (`GET /api/v1/items/{ref}/similar`) and Home's "Because you watched" rows; `false` turns both off (the list is empty, and Home has no such rows) |
| `REELTINEE_COMMUNITY_SKIP_TIMES` | `true` | where a film's or episode's source has no intro, recap, credits or preview marker, the server asks the community skip-time databases [IntroDB](https://introdb.app) and [SkipDB](https://skipdb.tv) by its IMDb ID, numbers and runtime (`api.introdb.app` and `api.skipdb.tv`, which the server must be able to reach), keeps their answers in memory for a day, and adds the markers it trusts to the ticket with a `credit`. Players never ask those services. Their data is under the ODbL: the web app's About and the players credit it. Such markers show a button and are never auto-skipped. `false` turns it off
| `REELTINEE_RECOMMENDATION_ROWS` | `1` | how many "Because you watched" rows Home shows, `0` to `5` |
| `REELTINEE_DIALOGUE_SEARCH` | `true` | dialog search: the leading server reads one text subtitle of each film and episode in the Jellyfin libraries, in the background, so Search finds a remembered line and plays from it (see Dialog search). It asks the media server about one title every 3 seconds, so a library's first pass takes hours. `false` stops the indexing, `GET /api/v1/search/dialogue` answers 404 `dialogue_search_off`, and `GET /api/v1/server` leaves out the `dialogue_search` capability; lines already indexed stay in the database |
| `REELTINEE_LOG_KEEP_DAYS` | `14` | how long a log a member's app sent (Settings, About, Send Log) is kept, `1` to `90` days |
| `REELTINEE_HWACCEL` | `none` | video encoder: `none` (libx264/libx265), `nvenc`, `vaapi` or `qsv` |
| `REELTINEE_VAAPI_DEVICE` | `/dev/dri/renderD128` | the render node for `vaapi` |
| `REELTINEE_LIBPLACEBO` | `auto` | HDR tone mapping with `nvenc`: `auto` tone maps on the GPU with FFmpeg's libplacebo filter (Vulkan) if a check at startup finds it working, else on the CPU, and logs which and why. It keeps frames on the GPU when Vulkan and CUDA can share them; otherwise they pass through system memory at no more than 1080p. `host` never shares frames between them; `off` always tone maps on the CPU. If Vulkan fails later, a play that was starting or seeking starts again on the CPU, a live channel restarts on the CPU, and every play after it tone maps on the CPU until the server restarts. Vulkan needs the NVIDIA driver's ICD manifest (`/etc/vulkan/icd.d` or `/usr/share/vulkan/icd.d`) in the container. `vaapi` and `qsv` tone map with their own filters |
| `REELTINEE_MAX_TRANSCODES` | `4` | sessions that convert video at once (the GPU's limit); one more is a 503 `busy`. `0` is no limit. Also bounds ffprobe runs at once, to twice this (8 with no limit) |
| `REELTINEE_MAX_HEIGHT` | `1080` with `REELTINEE_HWACCEL=none`, else `0` | the tallest picture a conversion writes (it scales down, never up); `0` is no limit. On the CPU, libx264 can't convert 2160p in real time and needs several GiB to try. HDR tone mapping on the CPU (and libplacebo through system memory) also works at no more than 1080p |
| `REELTINEE_MAX_HEIGHT_APPLIES_TO` | `conversions` | what `REELTINEE_MAX_HEIGHT` limits. `conversions`: only the picture a conversion writes, so a device that plays a taller picture as it is (4K HEVC HDR10 on a 4K TV, say) is given the original, copied or direct, and only a video converted for some other reason (codec, tone mapping, a burned-in subtitle, the player's retry) is scaled down. The device's own limit, and the play's `max_height`, still refuse a copy. `all`: every play, so a picture taller than the limit is converted even for a device that plays it; this was the only behavior before this setting |
| `REELTINEE_PREFER_STREAMED` | `false` | prefer a streamed copy to avoid a conversion: a library film or episode whose owned copy would need its video converted for the device plays a streamed copy instead when one plays without a video conversion and is at least as good (see Streamed copies). `false` (the default): the owned copy always wins. Low data mode's streamed choice follows it too. The Server page shows it only once an AIOStreams source exists, or while it is on |
| `REELTINEE_AUTO_SKIP_INTROS` | `false` | skip intros automatically, for everyone who hasn't chosen otherwise in their own settings (the `auto_skip_intros` preference): players skip an episode's intro when playback reaches it and offer Undo, instead of a Skip intro button (see the ticket's `auto_skip`). Intros come from the source's segments, so on Jellyfin they need the Intro Skipper plugin; intros from the community databases (`REELTINEE_COMMUNITY_SKIP_TIMES`) show the button only |
| `REELTINEE_STREAMED_TRICKPLAY` | `true` | make seek-bar preview thumbnails of a streamed copy that has none (no owned version as long to borrow them from): each sheet of 25 is made when a player first asks for it, one keyframe of the stream read for each thumbnail (about 1 MiB, never the stream from its start), two at a time in the whole server, and kept on disk. `false`: such a copy shows no previews, as before |
| `REELTINEE_TRICKPLAY_CACHE_DIR` | `$REELTINEE_DATA_DIR/trickplay` | where those sheets are kept, named by the streamed copy, so the next play of it, by anyone, reuses them |
| `REELTINEE_TRICKPLAY_CACHE_MB` | `1024` | the most that directory holds, in MiB; past it the sheets used longest ago go. `0` is no limit |
| `REELTINEE_PASSTHROUGH` | `on` | pass channels through: a channel whose provider sends HLS the device plays as it is is relayed with no FFmpeg (see Passed through). `off` (or `false`): every channel is read by FFmpeg, as before passthrough. Turn it off if passed-through channels stall where converted ones don't |
| `REELTINEE_LIVE_WARM` | `limited` | probe the channels beside the one playing, ahead of a channel change, when the player names them (`next_channels`), so a change to one starts without a probe. `limited`: only on a source that knows its stream limit (an HDHomeRun's tuners), with two free, so one stays free for a viewer. `on`: on every source, which takes one of the provider's connections for a second or two per channel (a proxy such as Dispatcharr may hold it longer). `off`: never. One warm runs at a time on the server |
| `CUDA_CACHE_PATH` | `$REELTINEE_DATA_DIR/cuda-cache` with `nvenc` | the NVIDIA driver's cache of compiled CUDA kernels, passed on to FFmpeg. Without a writable one, every conversion that scales on the GPU waits 7 to 10 s for the driver to compile them again. It holds a few MiB and needs no backup |
| `REELTINEE_LIVE_WINDOW` | `3m` | how far back viewers can pause and rewind live TV: how much of a channel FFmpeg's live playlist keeps, as a Go duration from `1m` to `6h` (`30m`, `2h`). Each live session keeps that much of its channel in `REELTINEE_TRANSCODE_DIR`, at the channel's bitrate: about 2.5 GB an hour for a 5 Mbps channel. A passed-through channel keeps the provider's window instead |
| `REELTINEE_SUBTITLE_LANGUAGES` | all | the only subtitle languages offered, as ISO 639 codes separated by commas (`en,es,fr`). Each text track is converted alongside the picture, and a film with dozens of them starts slowly. A track that names no language is always offered |
| `REELTINEE_MAX_SESSIONS` | `16` | plays at once, direct, remux and transcode, a live session shared by several viewers once, plays still starting included; one more is a 503 `busy`, unless it is a user's whose own direct play has gone silent (no read in flight, and no file request or progress report for 30 seconds: an app killed mid-play), which ends to make room. `0` is no limit |
| `REELTINEE_MDBLIST_API_KEY` | | an [MDBList](https://mdblist.com) API key (a free account's is enough): films' and series' IMDb, Rotten Tomatoes and TMDb scores are fetched in the background and kept (see Ratings). Without it, items have only the scores their sources give. Never logged |
| `REELTINEE_ANTHROPIC_API_KEY` | | an [Anthropic](https://www.anthropic.com) API key: turns on "Describe it", where members find a title by describing it (see Describe it). The server then reaches `api.anthropic.com` over HTTPS. Never logged, never in an error. Off without it |
| `REELTINEE_ANTHROPIC_API_KEY_FILE` | | a file holding that key instead (read once at start), so it can come from a secret mount; set one or the other |
| `REELTINEE_ASSISTANT_MONTHLY_CAP_USD` | `15` | the most "Describe it" may spend on the Anthropic API in a UTC calendar month, in US dollars (`5`, `7.50`). More than 0 and at most 15: a higher value stops the server at start, and raising the most is a change to the code. Once a month's spending reaches it, the assistant rests until the next month |
| `REELTINEE_SEERR_URL` | | only in a build with the `seerr` tag: the base URL of a proxy in front of Seerr that makes each request as the member (see Keep in the library); off unless `REELTINEE_SEERR_TOKEN_FILE` is set too |
| `REELTINEE_SEERR_TOKEN_FILE` | | a file holding Reeltinee's credential for that proxy, sent as `X-Api-Key`; read on each call, so it can be rotated in place. Never logged |
| `REELTINEE_APNS_KEY_FILE` | | an APNs signing key (`.p8`) from the Apple Developer account, for "Ready for you" push to iPhones and iPads (see Ready for you); read once at start, never logged. Push is off unless `REELTINEE_APNS_KEY_ID` and `REELTINEE_APNS_TEAM_ID` are set too |
| `REELTINEE_APNS_KEY_ID` | | that key's ID |
| `REELTINEE_APNS_TEAM_ID` | | the Apple Developer team's ID |
| `REELTINEE_APNS_TOPIC` | `io.github.reeltinee.app` | the iPhone app's bundle ID |
| `REELTINEE_MAX_SESSIONS_PER_USER` | `3` | plays per user, direct and live ones included: one more ends their oldest once it has started (a play that fails to start ends nothing), and while this many of theirs are still starting another is a 429 `busy`. `0` is no limit |
| `REELTINEE_DVR_ENABLED` | `true` | the DVR (see DVR); it records once a source has a Dispatcharr `dvr_api_key`, or with `REELTINEE_DVR_STORAGE` set |
| `REELTINEE_DVR_RECORD` | `everyone` | who may record: `everyone`, `admins` or `per_user` |
| `REELTINEE_DVR_VISIBILITY` | `shared` | who sees a recording: `shared`, `private` or `per_recording` |
| `REELTINEE_DVR_RETENTION_DAYS` | `14` | days after it finished that a recording is deleted; `0` keeps it |
| `REELTINEE_DVR_RETENTION_GB` | `0` | delete the oldest finished recordings while they take more than this; `0` is no cap |
| `REELTINEE_DVR_SERIES` | `true` | allow series rules |
| `REELTINEE_DVR_PADDING_BEFORE` | `1` | minutes recorded before a program |
| `REELTINEE_DVR_PADDING_AFTER` | `2` | minutes recorded after it |
| `REELTINEE_DVR_COMMERCIAL_SKIP` | `off` | `off` or `recorder` (Dispatcharr's Comskip) |
| `REELTINEE_DVR_MAX_CONCURRENT` | `0` | overlapping recordings per source; `0` is its stream limit less one, or none |
| `REELTINEE_DVR_QUOTA_RECORDINGS` | `0` | per-user cap on upcoming recordings; `0` is none |
| `REELTINEE_DVR_QUOTA_GB` | `0` | per-user cap on GB recorded; `0` is none |
| `REELTINEE_DVR_STORAGE` | `dispatcharr` | what records: `dispatcharr` (Dispatcharr's DVR), or Reeltinee's own recorder writing to `s3` (an S3 bucket) or `filesystem` (a directory). See DVR, Reeltinee's recorder |
| `REELTINEE_DVR_PATH` | | with `filesystem`: the directory, local or mounted (NFS, a volume) |
| `REELTINEE_DVR_S3_ENDPOINT` | | with `s3`: the store's URL, e.g. `https://s3.us-east-va.io.cloud.ovh.us` |
| `REELTINEE_DVR_S3_REGION` | | with `s3`: its signing region, e.g. `us-east-va` |
| `REELTINEE_DVR_S3_BUCKET` | | with `s3`: the bucket |
| `REELTINEE_DVR_S3_ACCESS_KEY_ID`, `REELTINEE_DVR_S3_SECRET_ACCESS_KEY` | | with `s3`: the key. It needs get, put, delete and list on the bucket, nothing more. Never logged |
| `REELTINEE_DVR_S3_PREFIX` | `recordings/` | with `s3`: what every key starts with |
| `REELTINEE_DVR_S3_PATH_STYLE` | `false` | with `s3`: `true` puts the bucket in the URL's path (`endpoint/bucket/key`), as MinIO wants; `false` in its host name (`bucket.endpoint/key`) |
| `REELTINEE_DOWNLOADS_ENABLED` | `true` | members may save films and episodes from their own library for offline in the iPhone and iPad app (see Offline downloads); off, every device's copies are revoked at its next sync |
| `REELTINEE_DOWNLOADS_MAX_HEIGHT` | `1080` | the tallest offline copy: `720` or `1080` |
| `REELTINEE_DOWNLOADS_KEEP_DAYS` | `7` | days the server keeps a ready copy for devices to fetch, 1 to 30 |
| `REELTINEE_DOWNLOADS_PATH` | `$REELTINEE_DATA_DIR/downloads` | where copies are kept when the DVR records with Dispatcharr; with `REELTINEE_DVR_STORAGE` set they go in its storage, under the DVR's prefix (`REELTINEE_DVR_S3_PREFIX`, so `recordings/downloads/` by default) |

The `REELTINEE_DVR_*` settings, all but the storage ones, can be changed by an admin under Settings, DVR
(`PUT /api/v1/admin/settings/dvr`; see DVR), the same way. Nine of the
others can also be changed while the server runs, by an admin under the
web app's Settings, Server (`PUT /api/v1/admin/settings/playback`):
`REELTINEE_MAX_TRANSCODES`, `REELTINEE_MAX_SESSIONS`, `REELTINEE_MAX_SESSIONS_PER_USER`,
`REELTINEE_MAX_HEIGHT`, `REELTINEE_MAX_HEIGHT_APPLIES_TO`, `REELTINEE_PREFER_STREAMED`,
`REELTINEE_AUTO_SKIP_INTROS`, `REELTINEE_PASSTHROUGH` and `REELTINEE_SUBTITLE_LANGUAGES`. A value saved there is kept
in the database and wins over the environment variable, across restarts, until
it is reset there; it holds the plays that start from then on and ends none
already running. The ffprobe bound that follows `REELTINEE_MAX_TRANSCODES` is set at
startup, from whichever value is in force then.

The body names the limits to change, as `max_transcodes`, `max_sessions`,
`max_sessions_per_user` (0 to 64 each), `max_height` (0 to 4320),
`max_height_applies_to` (`"conversions"` or `"all"`), `prefer_streamed`,
`auto_skip_intros` and `passthrough` (`true` or `false`) and `subtitle_languages` (at most 20 codes of 2 or 3 letters), with `null` to go
back to the environment's value. The answer is `{settings, defaults,
overridden}`: the limits in force, the environment's, and the names of
those overridden. `GET /api/v1/admin/server`, the Server page, has the same
three beside `version`, `started_at` (Unix seconds), `base_url`, `playback`
(`{available, hwaccel, libplacebo}`, `libplacebo` being `off`, `host` or
`interop` as found at startup), `sign_in` (`{oidc, oidc_issuer,
oidc_create_users, oidc_require_group, password_hosts}`) and `storage`
(`{data_dir, transcode_dir, image_cache_dir, image_cache_limit_bytes,
image_cache_bytes}`). It holds no secrets.

Behind a reverse proxy, set `REELTINEE_TRUSTED_PROXIES` to it: otherwise every
request seems to come from the proxy, and one person's failed sign-ins rate-limit
everyone. Set `REELTINEE_BASE_URL` to the public https URL there too.

The database holds the sources' credentials (Xtream and HDHomeRun passwords,
media-server API keys, playlist URLs with tokens) in the clear, and `secret.key`
unseals the stored provider refresh tokens: treat `REELTINEE_DATA_DIR` and every
backup of it as secrets. Keep it readable by the server's user only (the image
runs as uid 65532), encrypt backups, and don't copy `reeltinee.db` into bug
reports. The admin API never returns a stored secret (see
[Sources and access](#sources-and-access)), but its URL redaction hides a
path's credentials by their look (Xtream's `/USER/PASS/`, long opaque
segments), so a short token in a playlist path can still show to admins; put
such a URL's secret in its query, where every value is hidden.

Back up `secret.key` with the database: without it, the stored provider tokens
can't be read, so every user linked to the OIDC provider is signed out at their
next re-check (all their sessions, password and paired ones too) until they sign
in with the provider again; OIDC sign-ins and refresh retries in flight also fail.
Users with only a password are unaffected.

A user linked to the provider is held to it however they signed in: their
password and paired-device sessions are re-checked with the provider every
15 minutes too, and once the provider refuses them (removed, disabled, or out of
every admitting group) all their sessions end and only an OIDC sign-in lets them
back in.

## Database

SQLite is the default: one file, `reeltinee.db` in `REELTINEE_DATA_DIR`,
and nothing else to run. Set `REELTINEE_DATABASE_URL` to a `postgres://`
URL to keep the database in Postgres instead, the groundwork for running
more than one server. Both backends hold the same schema and pass the same
tests; the server migrates either at startup.

Postgres must be 16 or newer and built with ICU (the official images and
CloudNativePG's are). Give Reeltinee a database of its own, owned by its
user: its first start creates the `unaccent` extension (trusted, so the
owner may), a case-insensitive `nocase` collation for usernames and group
names, and a few functions standing in for SQLite's. Text sorts bytewise
whatever the database's locale.

To move an existing server's data, stop it, back up `/data`, then run the
copy with the same image and settings, `REELTINEE_DATABASE_URL` included:

```sh
reeltinee db copy                      # reeltinee.db -> REELTINEE_DATABASE_URL
reeltinee db copy --from /backup/reeltinee.db --to postgres://…
```

The destination must be empty; the copy runs in one transaction, checks
every table's row count and prints them. It migrates the source to this
version first. It also copies Postgres back to a new SQLite file (`--from`
a URL, `--to` a path). `secret.key` stays on the data volume either way.

### More than one server

On Postgres, servers sharing the database coordinate. A server on SQLite
is always the only one and behaves as it always has.

- **One leads the background work.** Catalog indexing, MDBList ratings,
  the DVR sync and retention, Reeltinee's recorder, writing fetched guides
  and matching channels, agent token upkeep and the sweeps of expired
  sign-ins run on one server at a time: the one holding a Postgres advisory
  lock on a connection of its own. When it stops or its process dies,
  another server takes over within seconds. When it loses Postgres (a
  network partition), it stops that work within about 10 seconds, and
  Postgres frees the lock after 2 minutes idle, so the two never overlap. The log says `cluster: leading background work`. A
  request another server takes ("index this source now", "record this")
  wakes the leader through `LISTEN`/`NOTIFY`. Every server still fetches
  the guides added by URL for itself, since it serves them from memory.
  Each takeover starts a new term (the `cluster_lease` table), and the
  recorder's writes carry the term they began in: a leader that lost the
  lock without noticing yet stops recording at its next write rather than
  writing over the new leader's. While a server older than 1.16 shares
  the database (a rolling upgrade from 1.15), its recorder doesn't check
  terms, so finish the upgrade before relying on this.
- **Limits count every server.** `REELTINEE_MAX_SESSIONS`,
  `REELTINEE_MAX_SESSIONS_PER_USER` and a source's stream limit (its
  tuners) count the plays of every server, through the `cluster_plays`
  table and an advisory lock that admissions take turns on. A user's new
  play on one server ends their oldest on another, which tells its player
  `409 ticket_ended`. A server that stops refreshing its rows (it died)
  stops counting after 30 seconds. A play refused as busy ends the same
  user's silent plays on any server, as it does on one. The admin's
  sessions list shows every server's plays (each names its server), and
  Stop ends a play wherever it runs. `REELTINEE_MAX_TRANSCODES` stays per
  server: it is the GPU limit of the machine the server runs on. If the
  database doesn't answer, a server admits plays on its own counts and
  logs a warning.
- **Sign-in limits are shared** through the `rate_limits` table, keyed by
  an HMAC under the server key, so guessing passwords gets no more tries
  for there being more servers. While the database doesn't answer, each
  server counts on its own.
- **The server key must be the same everywhere.** Put the existing
  `secret.key` in a Secret and point `REELTINEE_SECRET_KEY_FILE` at it on
  every server. Without it, each server makes its own key, and sign-ins,
  pairing codes and signed media URLs from one fail on another. A server on
  Postgres without the setting logs a warning.
- **Recordings need shared storage.** Whichever server leads records, and
  a new leader resumes a recording where the last one stopped, so every
  server needs the same `REELTINEE_DVR_STORAGE`: the same S3 bucket and
  prefix, or the same shared directory, with rights to read, write and
  delete.
- **Offline copies need shared storage too.** The leading server makes
  them and any server serves them, so with Dispatcharr recording, set
  `REELTINEE_DOWNLOADS_PATH` to a directory every server shares; with
  `REELTINEE_DVR_STORAGE` set, copies share the DVR's storage.
- **Settings reach every server.** A change to the sources, the playback
  or agents settings, or the lineup's guides wakes the other servers,
  which load it at once, and every server re-reads the sources and
  playback settings each minute in case a wake was lost. A change to who
  may play what (accounts, groups, users, the default policy, a hidden
  channel) has every server check its plays again.
- **Health:** `/readyz` fails while the database doesn't answer and from
  shutdown on. `/healthz` doesn't check a Postgres database, so a failover
  doesn't restart every server.
- **Connections:** at most 22 per server (1 writing, 16 reading, 4
  coordinating, 1 for the lock). The URL must reach Postgres itself or a
  session-mode pooler: a transaction-mode pooler (PgBouncer's default)
  breaks advisory locks and `LISTEN`.

Not yet: a play ticket lives in the memory of the server that made it, so
two servers can't take turns serving one play behind a plain load balancer.
Pod-addressed tickets and the handoff between servers come in a
later release. Until then, run
one server that takes requests.

## API

The HTTP API is described by an OpenAPI 3.1 document, served at
`GET /api/v1/openapi.json` (no sign-in needed) and embedded in the server
from `internal/api/openapi.json`. A test keeps it in step with the registered
routes. `GET /api/v1/server` (no sign-in either) is `{name, version,
api_version, sign_in}`, `sign_in` the ways in offered to this request
(`password`, `pairing`, `oidc`). An error is
`{"error": {"code": "...", "message": "..."}}` with a stable `code`.

## Signing in

A sign-in makes a session (a device) with two tokens: an access token good
for 15 minutes and a refresh token good for 30 days, replaced by a new pair
at each refresh. Apps get them in the response and send
`Authorization: Bearer <access token>`; the web app asks for cookies instead
(`HttpOnly`, `SameSite=Lax`), and a cookie request that changes something
must send `X-Reeltinee-CSRF: 1`.

- `POST /api/v1/auth/login` with `{"username", "password", "device_name":
  "", "device_kind": "", "cookie": false}` answers `{token_type,
  access_token, expires_in, refresh_token, refresh_expires_in, session_id,
  user}` (`user` is `{id, username, display_name, email, is_admin}`); with
  `"cookie": true` the tokens are set as cookies and left out of the body. A
  wrong username or password is a 401 `invalid_credentials`, too many
  attempts a 429 `rate_limited` with `Retry-After`, and a user the OIDC
  provider has refused a 403 `oidc_reauth_required`. A disabled account
  answers as a wrong password does (401 `invalid_credentials`), so a guess
  never learns its password is right.
- `POST /api/v1/auth/refresh` with `{"refresh_token"}` (or no body, for the
  cookie) answers the same without `user`. A refresh token used a second
  time, past 30 seconds' grace, ends the session (401 `token_reused`).
- `POST /api/v1/auth/logout` (204) ends the session of the access token, or
  of the refresh token sent as for a refresh, and clears the cookies.
- `GET /api/v1/auth/oidc/start?return_to=/path&device_name=&reauth=1`
  redirects the browser to the provider (a 404 `oidc_disabled` when none is
  configured); `GET /api/v1/auth/oidc/callback` finishes the sign-in, sets
  the cookies and redirects to `return_to` (a path on this server, `/` by
  default). Someone with no Reeltinee account when accounts aren't created on
  sign-in is a 403 `not_provisioned`, someone in no admitting group a 403
  `no_access`.

A TV, or anything else awkward to type on, pairs instead:

1. The device calls `POST /api/v1/auth/pair/start` with `{"device_name",
   "device_kind"}` and gets `{code, device_secret, expires_in, interval}`:
   a code like `ABCD-2345` to show, good for 10 minutes.
2. A signed-in user types the code (the web app's pairing page):
   `POST /api/v1/auth/pair/lookup` with `{"code"}` shows which device is
   asking (`{device_name, device_kind, expires_in}`) and
   `POST /api/v1/auth/pair/approve` with the same body approves it. A code
   nobody is waiting with is a 404 `pairing_not_found`; one that ran out or
   was canceled is a 410 `pairing_expired` whose message says how to get a
   new one. Case, the dash and spaces in the code don't matter.
3. Meanwhile the device calls `POST /api/v1/auth/pair/poll` with
   `{"device_secret"}` every `interval` seconds (5): `{"status": "pending",
   "interval": 5}` until approved, then once `{"status": "approved", ...}`
   with the tokens and `user` as for a login. After that, or once the code
   has expired, it is a 410 (`pairing_used`, `pairing_expired`).
4. The code lasts only while the device shows it:
   leaving its sign-in screen, the device calls `POST
   /api/v1/auth/pair/cancel` with `{"device_secret"}` (204), and coming back
   starts again.

A paired device is never an admin, whoever approved it: admin calls answer
403 `forbidden`, and its `is_admin` is false. It watches, records and keeps
its own settings.

The signed-in user's own account:

- `GET /api/v1/me` is `{id, username, display_name, email, is_admin, groups,
  has_password, pin_set, session, kids}`: `groups` their groups' names, `session` this
  sign-in's `{id, method, signed_in_at}` (`method` is `password`, `pairing`
  or `oidc`), `kids` true (and left out otherwise) for a user with a kids
  profile, `pin_set` whether they have a TV PIN.
- `POST /api/v1/me/password` with `{"current_password", "new_password"}`
  (204) changes the password and signs out the user's other sessions. An
  account without a password is a 400 `no_password`, a wrong current
  password a 403 `invalid_credentials` (counted like a failed sign-in), and
  a host where password sign-in isn't offered a 403
  `password_login_disabled`.
- `PUT /api/v1/me/pin` with `{"pin", "current_pin"}` (204) sets, changes or
  (with `"pin": null`) turns off the 4-digit PIN a shared TV asks for before
  switching to the person ("Who's watching?"). It is hashed like a password
  and works on every TV. Once one is set, a paired device must send the
  current PIN to change it (403 `wrong_pin`); a password or provider sign-in
  doesn't, which is how a forgotten PIN is reset. A kids profile can't have
  one (403 `kids_no_pin`). `POST /api/v1/me/pin/verify` with `{"pin"}` is 204
  when it's right or none is set, else 403 `wrong_pin`. Wrong guesses count
  per person: 5, then one every 5 minutes (429 `rate_limited`), shared across
  servers on Postgres.
- `GET /api/v1/me/devices` is `{"items": [{id, name, kind, method,
  created_at, last_seen_at, expires_at, current}]}`, the user's sessions,
  most recently used first; `DELETE /api/v1/me/devices/{id}` (204) signs
  one out.
- `GET /api/v1/me/preferences` is the user's preferences, the same on all
  their devices, and `PATCH /api/v1/me/preferences` changes those it names
  (`null` puts one back to its default) and answers them all. The server
  keeps and checks them; the web app applies them.

  | Preference | Values | Default |
  |---|---|---|
  | `audio_languages`, `subtitle_languages` | up to 4 distinct language codes of 2 or 3 letters, in the order the person prefers them | `[]` |
  | `audio_language`, `subtitle_language` | the first of its list, or `""`: setting one puts its language first in the list (at most 4 kept), and `""` empties it; with the list in the same change, the list wins | `""` |
  | `subtitles` | `"off"`, `"on"`, `"auto"` (only when the audio playing isn't in one of the person's languages: `audio_languages`, or `subtitle_languages` when that is empty) | `"off"` |
  | `autoplay_next` | true, false | true |
  | `auto_skip_intros` | `"default"` (the server's `REELTINEE_AUTO_SKIP_INTROS`), `"on"`, `"off"` | `"default"` |
  | `skip_seconds` | 5, 10, 15, 30 (kept for old clients; no current client reads it) | 10 |
  | `max_height` | 0 (whatever suits the device), 480, 720, 1080 | 0 |
  | `data_saver` | true, false | false |
  | `favorites_first` | true, false | true |
  | `hidden_channels` | channel refs, at most 2000 | `[]` |
  | `guide_category` | text, at most 200 bytes | `""` |
  | `clock` | `""` (follow the device), `"12"`, `"24"` | `""` |
  | `start_page` | `"home"`, `"guide"`, `"movies"`, `"series"` | `"home"` |
  | `new_player` | true, false: the new player | true |
  | `home_rows` | the Home rows in the person's order: `[{"id": "continue_watching", "hidden": false}, ...]` | every row, in Home's order, none hidden |
  | `guide_categories` | the guide's channel categories in the person's order: `[{"id": "<category ref>", "hidden": false}, ...]`, at most 2000 | `[]` (the sources' order, none hidden) |

  `guide_categories` ids are the refs `GET /api/v1/categories?kind=channel`
  gives. The server keeps the list as sent, since a source's categories come
  and go, and drops repeats. `GET /api/v1/categories` applies it: channel
  categories come in the person's order, with the hidden ones left out, and
  one the list doesn't name keeps its default place beside its neighbors.
  `?all=true` lists every channel category with `hidden`, for an editor.
  Hiding a category only takes it out of the category list: its channels stay
  in All channels, Search and favorites. Clients show their editor only when
  `GET /me/preferences` has the key (1.17.1 and later).

  `home_rows` ids are `ready_for_you`, `continue_watching`,
  `unfinished_series`, `your_channels`, `favorites`, `top_rated`,
  `new_films`, `new_episodes`,
  `because_you_watched` (where Home shows the "Because you watched" rows; a
  person who hides it gets no such rows from `GET /api/v1/home`, which then
  doesn't build them) and `todays_pick` (the web app's Today's pick card), the
  last two last by default.
  A PATCH may send any part of the list: ids the server doesn't know and
  repeats are dropped (not an error), and a row left out keeps its default
  place beside its neighbors, visible. GET always answers the resolved list,
  every row once, so clients don't merge it themselves. A row Home has no data
  for is skipped by the client whatever its place.

Every `/api/v1/admin/...` route, reads included, needs an admin whose
sign-in is at most an hour old: an older one gets a 403 `reauth_required`
and signs in again (with OIDC, through `/auth/oidc/start?reauth=1`, which
makes the provider ask again). A refresh doesn't count as a sign-in, a
paired device is as recent as the session that approved it, and an OIDC
sign-in is as recent as the provider's `auth_time` says (without one, only a
`reauth=1` sign-in counts as recent).

## Users

Admins manage users under `/api/v1/admin/users` (the web app's
Settings, Users):

- `GET /api/v1/admin/users` is `{"users": [...]}`, by username, and
  `GET /api/v1/admin/users/{id}` one user:
  ```json
  {"id": "...", "username": "ann", "display_name": "", "email": "",
   "admin": true, "admin_flag": false, "disabled": false,
   "created_at": "2026-11-06T10:00:00Z", "last_seen_at": "2026-11-06T11:00:00Z",
   "sign_in": {"password": true, "oidc": false, "devices": 2},
   "groups": [{"id": "...", "name": "family", "admin": true}]}
  ```
  `admin` is whether they are an admin at all, `admin_flag` their own flag
  (a group's policy can make them one too). `last_seen_at` is the last use of
  any of their sessions (null if none); `devices` counts their live sessions
  (browsers, apps, paired TVs).
- `POST /api/v1/admin/users` with `{"username", "password", "admin": false,
  "display_name": ""}` makes a local user who signs in with that password:
  the username follows `REELTINEE_ADMIN_USERNAME`'s rule (1 to 64 of a-z, 0-9,
  `.`, `_`, `-`, stored lower-case), the password 8 to 1024 characters.
  A taken username, in any case, is a 409 `username_taken`. Answers 201 with
  the user.
- `PATCH /api/v1/admin/users/{id}` with any of `{"disabled", "password",
  "admin", "display_name", "email"}` answers the user. `disabled: true` ends every sign-in they have
  (sessions, paired TVs, approved pairings not yet collected) and every
  video they are playing, and refuses them every way in (password, OIDC,
  pairing, refresh) until `disabled: false`. `password` sets or resets their
  local password (an OIDC user can be given one) and signs out their
  sessions, all but the caller's own when it is their own password; it is
  never returned or logged. `admin` sets their own flag. `display_name` (trimmed, at most 128
  characters, may be empty) and `email` (trimmed; empty clears it, else at
  most 254 bytes with one `@` between non-empty parts and no whitespace) set
  their name and address; invalid values are a 400. For a user linked to
  OIDC the provider overwrites both at each sign-in, so a change is refused
  with 409 `managed_by_oidc` (sending the values they already have is fine).
- `DELETE /api/v1/admin/users/{id}` (204) removes the user and everything
  of theirs in one transaction: password, OIDC links, sessions and paired
  devices, group memberships, source accounts, watch state, favorites and
  live views. Their videos stop.

An admin can't disable or delete their own account (409 `own_account`), and
no change, to a user or to a group (its admin policy, its members, deleting
it), may leave no enabled admin (409 `last_admin`, nothing changed).
Group membership is changed with the groups endpoints (see Sources and
access).

## Sources and access

Admins add sources with `POST /api/v1/admin/sources` (`kind` from
`GET /api/v1/admin/source-kinds`, `name`, the adapter's `config`, optional
`allow_hosts`). The config is checked by building the source, and every URL
in it (`url`, `*_url`) must pass `source.CheckURL`: http(s) only, never
loopback, link-local or a metadata address, unless the host is in the
source's `allow_hosts` (a tuner on `127.0.0.1`, say). An `allow_hosts` entry
is `host` or `host:port` (`[fd00::1]:8096` for IPv6); without a port it
allows every port for the source's own reads. Every request a source makes
goes through an HTTP client held to that policy: the address actually
connected to is checked (so a name that later resolves to loopback is
refused), and so is each redirect, at most 5. A redirect to another origin
(scheme, host or port) carries none of the source's headers but User-Agent
and Range, so its token stays with its own server; give a source the URL it
really answers on (`https://…` if it redirects there), or its reads fail.

A private address (RFC 1918, ULA, CGNAT) is reached only where the source's
own URL settings point: the address a URL's host is (or resolves to, looked
up again every minute), at that URL's port. So a LAN source can't be made,
by a redirect, a playlist entry or an HLS child URI, to reach any other
machine or port on the LAN, and a public source reaches none of it. An
HDHomeRun source counts its device's stream port, 5004, too. Streams,
images or a guide on another private host or port (a tuner's own CDN, a
picon server) need that host in `allow_hosts`.

A source in a response is `{id, kind, name, enabled, position, config,
secrets_set, allow_hosts, env_set, created_at, updated_at, status}`:
`secrets_set` names the secret settings that hold a value, `env_set` (only
for a source with a setting naming an environment variable, `*_env`) says
whether each such variable is set on the server, and `status`, for an enabled
source, is `{loaded, error, identity, capabilities}` (`identity` is
`shared` or `per_user`; `error` says why its settings didn't load). The
other source routes, under `/api/v1/admin/sources`:

- `GET` lists them as `{"sources": [...]}` in `position` order, and
  `GET /{id}` is one. `POST` answers 201 with the new source, enabled
  unless `"enabled": false` and last in order unless `position` is given.
- `PATCH /{id}` with any of `{"name", "enabled", "position", "config",
  "allow_hosts"}` answers the source; `config`, when sent, is laid over
  the stored one: a setting left out is kept, one sent as `null` is removed (secrets as below). `DELETE /{id}` (204) removes it, its index, and its ID from every
  group's and the default policy's `sources`.
- `POST /{id}/enable` and `/{id}/disable` answer the source. Disabling
  drops its index.
- `PUT /order` with `{"ids": [...]}`, every source exactly once, sets the
  order and answers the list.
- `POST /{id}/refresh` (202) indexes it now; a 409 `not_loaded` if it is
  disabled or its settings don't load. Otherwise IPTV sources (HDHomeRun,
  Xtream, M3U) are indexed every 6 hours and libraries (Jellyfin, Emby,
  Plex) every hour, give or take a tenth.
- `GET /{id}/runs` is its last 50 index runs: `{"runs": [{view, started,
  finished, ok, error, items, changed}]}`, `view` empty for a shared source
  and an opaque key per account for a per-user one.

Secrets are write-only: responses show `********` for any setting named
like a credential (`password`, `api_key`, `*_token`, ...) and, in URLs, for
user information, query values and credential-like path segments (Xtream's
`/live/USER/PASS/...`, `/get/USER/PASS/`, and any 20+ character opaque
token); source status and index-run errors are redacted the same way. An
update that leaves a secret out or sends `********` back keeps the stored
one, and `""` clears it, except when the update changes where requests go
(a URL setting's scheme, host or port, or `allow_hosts`): that is a 400
`secrets_required`, and the secrets must be sent again. An update made
while another changed the same source is a 409 `conflict`: reload it and
try again.

A per-user source (Jellyfin, Emby) is visible only to users mapped to an
account on it: `PUT /api/v1/admin/sources/{id}/accounts/{user}` (`{user}` a
Reeltinee user ID) with `{"account_id": "<the server's user ID>"}` answers
`{user_id, username, account_id}`. Each account is indexed as its own
view. `GET .../accounts` lists them (`{"accounts": [...]}`) and
`DELETE .../accounts/{user}` (204) removes one. On a shared source, setting
an account is a 409 `not_per_user`.
An OIDC user who hasn't signed in yet has no Reeltinee user to map: set their
account aside by email with `PUT /api/v1/admin/sources/{id}/pending-accounts`
and `{"email": "...", "account_id": "..."}`. Their first OIDC sign-in whose
provider gives that email, marked verified (`email_verified: true`), maps it. If a
user already has the email, the account is mapped to them at once; the
answer is `{email, account_id, pending, applied_to_user}`. `GET
.../pending-accounts` lists those still waiting (`{"pending_accounts":
[{email, account_id, created_at}]}`) and `DELETE
.../pending-accounts?email=` (204) removes one.

Which sources a user sees comes from their groups' `policy`:

```json
{"admin": false, "sources": ["<source id>", "*"], "prefer": ["jellyfin", "xtream"]}
```

- `admin`: members are admins. Admins see every enabled source.
- `sources`: source IDs members may see; `"*"` is every enabled source. A
  user sees the union over their groups that set `sources`. A group that
  leaves it out neither grants nor restricts (so a group made only to admit
  people through OIDC changes nothing).
- `prefer`: source kinds, best first, choosing which copy of a film in
  several sources is listed; joined across groups in name order. Without
  it, library sources (Jellyfin, Emby, Plex) come before IPTV. Among
  sources of equal preference, and within one source, a local file comes
  before a plugin's stream of the same title (a Gelato item; see Jellyfin
  sources), and a copy the person has progress in comes before everything.

Groups are managed under `/api/v1/admin/groups`. A group is `{id, name,
oidc_group, policy, members, created_at}`, `members` a list of `{user_id,
username}`, and `oidc_group` the provider group whose members belong to it
(see `REELTINEE_OIDC_REQUIRE_GROUP`; null for none).

- `GET` is `{"groups": [...]}` by name, and `GET /{id}` one group.
- `POST` with `{"name", "oidc_group", "policy"}` (only `name` required, 1
  to 100 characters) answers 201 with the group; `PATCH /{id}` with any of
  the three answers it, and `DELETE /{id}` is a 204. A name or `oidc_group`
  another group has is a 409 `conflict`.
- `PUT /{id}/members/{user}` (`{user}` a user ID) adds a member and answers
  the group; `DELETE /{id}/members/{user}` (204) removes one.

#### Kids profile

A group's policy can add a kids profile, which the server enforces on every
path (clients only hide controls):

```json
{"kids": {"max_age": 10, "allow_unrated": false, "live_categories": ["Kids TV"]}}
```

- `max_age` (0 to 18): the highest age rating allowed. Films and series rated
  for older people are gone from every list, search, detail, season and
  episode list, Home row, recommendation, favorite, Continue watching and
  Up next entry, and playback is a 404, as are a stream or search result a
  source offers (Discover, Stream now) that is rated higher. 0 is titles
  for all ages only. Ratings come from the source (Jellyfin's and Emby's
  `OfficialRating`; Xtream, M3U, Plex and AIOStreams give none, so their
  titles are unrated), read as US film (G to NC-17) and TV (TV-Y to TV-MA)
  ratings, a bare age ("12", "16+") or one with a country in front ("DE-12",
  "FSK-16", "GB-15", "AU-M", "CA-14A"); a season or episode without a rating
  is its series'. G, TV-Y, TV-G are 0; TV-Y7 7; PG and TV-PG 10; PG-13 13;
  TV-14 14; R and TV-MA 17; NC-17 18.
- `allow_unrated`: also allow titles with no rating, or one the server
  can't read ("NR", "Not Rated", "Unrated" count as none). Default `false`.
  Titles indexed before a rating was kept are unrated until their source is
  indexed again.
- `live_categories`: names of the channel categories (groups) live TV is
  limited to, compared without regard to case. Only their channels are in
  the channel list, guide, search, On now and categories, and recordings and
  series rules on other channels are hidden; none (or `[]`) means no live
  TV at all. A kids profile has no program artwork from the library's
  titles, no Keep (requests) and no problem reports.

A user is restricted when any of their groups sets `kids`; several combine to
the strictest (the lowest `max_age`, `allow_unrated` only if every one allows
it, the categories every one lists). A user in no group that sets it gets the
default policy's `kids`, if it has one. Admins are never restricted, and there is
no way to switch a profile off from another group: take the user out of the
group. `GET /api/v1/me` has `"kids": true` for a restricted user.

A user in no group that sets `sources` gets the default policy, which is
**every enabled source** until an admin changes it
(`PUT /api/v1/admin/settings/default-policy`, e.g.
`{"policy": {"sources": []}}` to show such users nothing;
`GET` reads it, in the same shape). It can't make anyone an admin. Reeltinee's
usual home is one household; tighten the default for anything wider.

An item, category or image from a source the caller can't see is a 404,
never a 403. Responses name items by opaque refs and images as
`/api/v1/images/{ref}`, a sealed reference the server opens and fetches
itself (no credentials but a source's own image header, such as Plex's
token, sent only to that source's server and dropped on a redirect to
another origin; CheckURL at connect time and on each of at most 3
redirects, image types only, 5 MiB at most), so upstream URLs never reach a
client. Image fetches are stricter than a source's own reads: an
`allow_hosts` entry applies to the first request only, at its port (or, with
none, the ports the source's URL settings use on that host), and a redirect
never leaves an allow-listed host; private (RFC 1918, ULA, CGNAT) addresses
are refused but where the source's own URL settings point, as above. Each user
has at most 6 image fetches at once; a request that gets no slot within 15
seconds is a 503 `busy` with `Retry-After`. A client may add `?w=` to ask for
an image at most that many pixels wide: it is rounded up to one of a few
steps (160 to 1280), so the cache holds a few sizes of an image rather than
one per screen, and passed to a source that scales its own images (Jellyfin's
and Emby's `maxWidth`, Plex's photo transcoder); other sources, and wider
requests, get the image as the source named it.

## Library

What a signed-in user browses. An item is `{ref, kind, title, source}`
with, where known, `year`, `category`, `number` (a channel's number, or an
episode's in its season), `image`, `rating`, `genres`, `added`,
`released` (the day a film or series came out or comes out, `YYYY-MM-DD`,
from AIOStreams), `provider_ids`, `ratings`, `parent`, `also_in` (the same film or series in other
sources, as `[{ref, source}]`), and for a channel `now` and `catchup`;
`source` is `{id, name, kind}`.

- `GET /api/v1/movies`, `/series` and `/channels` with
  `?sort=&limit=&cursor=&category=&genre=` are a page, `{"items": [...],
  "next": "<cursor>"}`: `sort` is `title`, `added`, `year`, `rating` or
  `number`, `limit` 50 by default and at most 500, `category` a category
  ref and `genre` a genre's name. `/movies` and `/series` also take
  `decade` (a decade's first year, `1990`, or `0` or `older` for every year
  before 1970) and `unwatched=true`, which leaves out what the caller has
  finished, every copy of it (Reeltinee's watch state for shared sources, the
  source's own played marks for Jellyfin and Emby, kept 2 minutes and
  forgotten when the caller marks something). A cursor made for another
  sort is a 400 `bad_cursor`.
- `GET /api/v1/favorites?kind=&limit=&cursor=` is every favorite of the
  caller as a `Page`, in the favorites row's order (Reeltinee's newest
  first, then each per-user source's own), not only the row's twenty titles
  and twenty channels:
  `kind` is `movie`, `series` or `channel` (every kind without it), `limit`
  1 to 500 (100 without it). A favorite the caller no longer sees is left
  out.
- `GET /api/v1/library/landing?kind=` (`movie` or `series`; both without
  it) is what the caller has, with no recommendations:
  `{"genres": [{name, count, image}], "decades": [{decade, label, count}],
  "collections": [...], "favorites_count": N, "coming_soon": {id, title,
  items}, "stream_now": [{id, title, items}]}`, `coming_soon` being Home's row of that name with only the
  landing's kind in it, and absent when that is empty. Genres are every genre,
  most common first, each with the poster of its best-rated item (one with
  a poster, owned first); decades are newest first, then `Older` (`decade`
  0, everything before 1970). Both are read from the index in two queries
  and kept a minute per user. Collections are the BoxSets of the caller's
  Jellyfin and Emby accounts (`source.Collectioner`), by name, each
  `{ref, name, count, owned_count, image, images, source}`: `count` is the
  films and series in it the caller sees, `owned_count` those the server
  holds files for (not Gelato's Remote stand-ins), `images` the first three
  items' posters. A source's collections are kept 5 minutes per account (a
  minute after a failure), fetched once at a time and waited for at most 3
  seconds: a fetch that takes longer finishes for the next request.
  `stream_now`, absent when the caller sees nothing a media library streams
  rather than holds (a STRM catalog such as Discover: films, and series
  whose episodes are all STRM files), is shelves of those titles, less every copy of what the caller has finished (and started,
  where Reeltinee keeps the watch state; a Jellyfin or Emby account says
  only what is played) or owns another copy of: `stream_top_rated`
  (Top rated to stream), then `stream_source_<n>` for each BoxSet tagged
  `reeltinee-stream-now` (any case) in the server's sort order, named after
  it and holding its streamed titles in its order (one per source of the
  catalog, such as "Popular on Netflix"; at least 3 titles, or it is left
  out), then `stream_genre_<n>` for the genres with the most streamed titles
  (6 less the source shelves, at least 4 titles each). A tagged BoxSet is
  never in `collections`. A series in a tagged BoxSet counts as streamed when
  the index does (its episodes are), so a show catalog's BoxSets become
  shelves too. Only a viewer who sees some of a BoxSet's items
  gets it, so the shelves follow the media library's own grants.
- `GET /api/v1/collections/{ref}` is that collection with `items`, its
  films and series in the source's order, each as the index lists it when
  it holds it, plus `backdrop` (wide artwork for the page's hero band: the
  BoxSet's own, or else its first listed title's, left out for a kids
  profile when that title is one they can't see) and `overview` (the
  BoxSet's description), each absent when there is none. An unknown
  collection, or a source with none, is a 404.
- `GET /api/v1/categories?kind=` (`channel`, `movie` or `series`; all
  without it) is `{"categories": [{id, kind, name, items, source}]}`, and
  `GET /api/v1/genres?kind=` (`movie` or `series`, required) is `{"genres":
  [{name, items}]}`, the 50 most common first.
- `GET /api/v1/items/{ref}` is the item with `overview`, `directors`,
  `cast`, `runtime_seconds`, `backdrop`, `resume_seconds`, `played` and
  `favorite`, read from its source, and, where the source has them,
  `trailer` and `local_trailers` (see Trailers). When the source can't be
  reached, an indexed item is answered from the index alone, with
  `"partial": true`.
- `GET /api/v1/series/{ref}/seasons` and
  `/series/{ref}/seasons/{season}/episodes` (`{season}` a season's ref) are
  `{"items": [...]}`, read from the source, at most 2000.
- `GET /api/v1/items/{ref}/next` is `{"item": {...}, "season": N}`, the
  episode after an episode: the next in its season, else the first of the
  next season that has any (specials, season 0, don't follow a numbered
  season). It is `{}` after the last episode and for anything that isn't an
  episode.
- `GET /api/v1/items/{ref}/similar?limit=` (1 to 50, default 20) is
  `{"items": [...]}`, films and series like a film or series, best first:
  what its source suggests, asked as the caller (Jellyfin's and Emby's
  `/Items/{id}/Similar`; Plex's `/library/metadata/{id}/similar`, untested),
  then films or series in the index sharing its genres, nearest year and
  best rated first. If the item's own source suggests nothing (IPTV), the
  first of its other copies whose source does is asked. A suggestion the
  index holds is shown as the index has it (one copy, with `also_in`); one it
  doesn't (with Gelato's RecommendedRemoteTitles, titles the server doesn't
  hold come back as stand-ins; those marked `LocationType` Remote can't be
  opened and are left out) is shown only from a per-user source, which
  answered as the caller's own account, and opens and plays like a search
  hit. Nothing the caller can't see is listed, nor the item itself or its
  other copies. A source's suggestions are kept 6 hours per account and
  item (5 minutes after a failure), and asked for at most 4 seconds. The
  list is empty for anything but a film or series, and with
  `REELTINEE_RECOMMENDATIONS=false`.

Search and the guide are under Guide; the home rows and the played and
favorite marks under Playback.

### Ratings

`ratings` is `{imdb, rt_critic, rt_audience, tmdb}`, each left out when
unknown: IMDb and TMDb out of 10, the Rotten Tomatoes critic score
(Tomatometer) and audience score as percentages. The item is left without
`ratings` when none is known. It is on items in lists, search, home rows and
details. Sources give what they have: Jellyfin and Emby the critic score
(`CriticRating`), Plex its rating images (`rottentomatoes://`, `imdb://`,
`themoviedb://`; untested).

With `REELTINEE_MDBLIST_API_KEY`, Reeltinee also asks MDBList for films and series
that have an IMDb or TMDb ID, and its scores win over the source's where it
has them. A background pass works through the library newest first, and a
title someone opens without kept scores goes to the front of the queue; a
request every 3 seconds at most, and no more than 900 a day (MDBList's free
tier allows 1,000, from 00:00 UTC), counted in the database so a restart
doesn't spend them twice. Scores are kept for 30 days, a title MDBList
knows without scores for 7, and one it doesn't know at all for 30. When
MDBList says the day's requests are spent (429, or none remaining) Reeltinee
waits until it says they are back; a refused key waits until the next UTC
day; a network or server error waits 10 minutes. Without scores the API
answers as before: they are never fetched while a request waits. The key is
sent as MDBList's `apikey` query parameter, and kept out of logs and errors.

### Keep in the library

Only in a server built with the `seerr` build tag (`go build -tags seerr`,
or `--build-arg GO_TAGS=seerr` to `server/Dockerfile`): it needs a proxy of your own in front of Seerr
(described below), so the published image leaves it out. Without the tag the routes below don't
exist, details omit `keep` and `report_issue`, and `REELTINEE_SEERR_URL` is only warned about.

A streamed film or series (from a streaming source such as AIOStreams, or
one a media library streams rather than holds, such as a Discover catalog's
STRM file) with a TMDB ID can be asked for through Seerr, so it is kept in
the library. Its detail has `keep: true` when `REELTINEE_SEERR_URL` and
`REELTINEE_SEERR_TOKEN_FILE` are set and the caller signed in through OIDC;
`GET /api/v1/items/{ref}/keep` says where it stands (`none`, `requested`,
`waiting` with the expected `release` day when known, `partial`,
`available`, `blocked`) and `POST` asks for it (a series: every season).
Local accounts can't ask: the request must be the member's own.

**Report a problem.** When the proxy is configured and the member signed in
through OIDC, details for a movie or series with a TMDB ID include
`report_issue: true` (only when Seerr has a media entry for the title). For an episode the series supplies the TMDB ID.
`POST /api/v1/items/{ref}/issue` accepts a `type` of `video`, `audio`,
`subtitles`, or `other`, and an optional `message` of up to 500 characters
after trimming. It returns 201 with `{"ok":true}`, 404 `not_in_seerr` if
there is no Seerr media, 403 `no_seerr_user` if the member has no linked
identity or the proxy refuses them, or 502 `seerr_unavailable` on other
proxy failures. Reports are logged without the message.

Reeltinee never holds Seerr's API key. It calls a proxy that answers
`GET /api/v1/movie/{tmdb}`, `GET /api/v1/tv/{tmdb}`,
`POST /api/v1/request`, and `POST /api/v1/issue` under the configured URL, with `X-Api-Key` (the
credential file) and `X-Reeltinee-User-Subject` (the member's OIDC subject;
`X-Reeltinee-User-Email` and `X-Reeltinee-User-Name` too). The proxy maps the
subject to the member's Seerr user and sets the request's user itself, so
Seerr's auto-approve and quotas are the member's; it answers 403 for a
member without a Seerr user and 429 when their limit is spent. When it adds
its own status to a title (a `homelab` object with a `status` field, the
proxy's own reading of the request), Reeltinee uses it; otherwise it reads Seerr's
media status and release dates. A title's state is kept a minute per
member; redirects are never followed. Nothing in Reeltinee deletes a request.
For a report, Reeltinee reads `mediaInfo.id` from the movie or TV lookup
and sends it as `mediaId` to `POST /api/v1/issue` with `message` and
`issueType` (1 for video, 2 for audio, 3 for subtitles, and 4 for other).
The proxy attributes the report to the member using the same headers.

### Ready for you

Home's `ready_for_you` row and the apps' badge show what became ready for a
person since they last looked:

- **A title they asked for is in the library.** A Keep request made through
  Reeltinee (see Keep in the library) is checked at Seerr, as the member,
  every 15 minutes until Seerr says it's available; the item links to the
  library's copy once it is indexed (after a day without one, it comes
  without a link). Watched for 180 days.
- **A recording they scheduled finished** with something to play (not one
  that failed, and not one they stopped themselves).
- **A series they follow has a new episode.** Following is favoriting the
  series. The series people seen in the last 30 days follow are checked every
  30 minutes; the first check only notes the newest episode, and several new
  episodes at once are one item.

`GET /api/v1/me/notifications` answers `{"unseen": 2, "items": [...], "push":
true}`: the items of the last 14 days not dismissed, newest first, each with
`id`, `kind` (`requested`, `recording`, `episode`), `title` (what is ready),
`body` (why), `ref` (what to open, when there is one), `created_at` and
`seen`. `push` says the server can send to iPhones. Apps show `unseen` as a
badge on Home and `POST /api/v1/me/notifications/seen` when Home opens;
`DELETE /api/v1/me/notifications/{id}` takes an item off the row. In
`GET /api/v1/home`, the `ready_for_you` row's items carry
`ready: {"id", "kind", "body"}`. Items are deleted after 30 days.

**Push.** With `REELTINEE_APNS_KEY_FILE`, `REELTINEE_APNS_KEY_ID` and
`REELTINEE_APNS_TEAM_ID` set, each new item also goes, through APNs, to the
person's iPhones and iPads that allowed notifications, with their unseen
count as the app's badge. The app registers its device token with
`PUT /api/v1/me/push-devices/{token}` (`{"platform": "ios", "sandbox":
false}`; `sandbox` for a development build) and removes it with `DELETE` when
notifications are turned off or it signs out. A token APNs says is no longer
valid is forgotten, as is one not registered again for 180 days. The server
needs to reach `api.push.apple.com` (and `api.sandbox.push.apple.com` for
development builds) on port 443. Apple TV has no notifications: it shows the
row only.

### Trailers

A detail's `trailer` is a YouTube watch URL,
`https://www.youtube.com/watch?v={id}`, from the trailer link the source
names (Jellyfin's and Emby's `RemoteTrailers`, an Xtream provider's
`youtube_trailer`, often a bare video ID); a link
anywhere else is left out. Clients play it in YouTube's own player: the web
app frames `https://www.youtube-nocookie.com/embed/{id}`, the one frame the
web app's Content-Security-Policy allows. Reeltinee never downloads a trailer.

`local_trailers` are trailer files the source holds, `[{ref, title,
duration_seconds}]`: Jellyfin's and Emby's local trailers
(`/Items/{id}/LocalTrailers`, asked for only when the item has some) and
Plex's trailer extras with a file (`includeExtras=1`; untested), at most 10.
Each plays like any item, `POST /api/v1/playback` with its `ref` and
`"trailer": true`, which keeps the trailer out of watch state.

## Playback

`POST /api/v1/playback` with `{"item": "<ref>", "start_ms": 0, "profile": "chrome"}`
(`"safari"`, `"edge"`, `"default"`, or a device-profile object) returns a
ticket: `{id, method, url, start_offset_ms, duration_ms, live, tracks,
reasons, versions, segments}`. `method` is `direct` (the file as it is),
`remux` or `transcode` (HLS with 4-second fMP4 segments from FFmpeg);
`reasons` say why it isn't direct. The request's optional fields:

- `audio` and `subtitle`: stream indexes from the ticket's tracks.
- `max_height`: the tallest picture this play may have, if lower than the
  profile's. With `raw`, a file, channel or catch-up program taller than
  it isn't given to the new player as it is but converted down to it; one
  that fits still is.
- `version`, `audio_language` and `subtitle_language`: see Versions.
- `convert: true`: convert the video even if the profile says the device
  plays it as it is. A player sends it on its second try, after it could
  not play a ticket. Not for channels or with `raw`.
- `exclude_versions`: at most 64 version IDs the device just failed to
  play (see Versions).
- `version_auto: true`: `version` is the one an earlier ticket chose, which
  the player repeats to keep its track indexes, not one the viewer picked.
  It plays the same; only the log tells the two apart.
- `streamed_fallback: true`: with a streamed copy's `version` (see Streamed
  copies), the player falls back on it because the owned copy failed.
- `low_data: true`: the device's low data mode (see Low data mode).
- `owned: true`: play the owned copy, never a streamed one the server would
  prefer to converting it: the player's retry after a `streamed_preferred`
  ticket would not play (see Streamed copies).
- `trailer: true`: the item is one of a detail's `local_trailers`; the
  ticket writes no progress, played mark or resume point.
- `catchup`: see Catch-up. `raw`: see the two sections on the new player.

`segments`, when the source knows them, are the stretches a player can
offer to skip: `[{"type": "intro", "start_ms": 0, "end_ms": 0}]`, `type`
one of `intro`, `recap`, `preview`, `credits`, in item positions like
`start_ms` and in order. They come from Jellyfin's media segments (10.10+),
Emby's intro and credits chapter markers, or Plex's intro and credits
markers; a source that takes more than 5 seconds to answer gives none, and
a stretch under a second is left out. Stretches of one type that overlap
(a source listing the same intro twice) are given once, spanning both.

`auto_skip` lists the segment types the player skips by itself for this
viewer: `["intro"]` when the item has an intro and the viewer's
`auto_skip_intros` preference is `"on"`, or `"default"` with the server's
auto-skip setting on (`REELTINEE_AUTO_SKIP_INTROS`, or the admin's
override), except on a series' first episode (season 1, episode 1), whose
intro someone starting the show sees once. A player skips such a segment
when playback plays into it, or starts at its start, never when the viewer
seeks into it; it skips each one once a play and offers Undo for a few
seconds. `GET /api/v1/me/preferences` answers `auto_skip_intros_default`,
the server's setting, so a settings screen can name what `"default"` means.

`trickplay`, when the source made preview thumbnails for the version
playing (Jellyfin 10.9+, read as the viewer with `fields=Trickplay`), is
`{"width", "height", "tile_width", "tile_height", "count", "interval_ms",
"sheets"}`: `count` pictures of `width` by `height` pixels, one every
`interval_ms` from the item's start (item time, like `segments`), laid out
in order on `sheets` sheets of `tile_width` across and `tile_height` down.
The size is the smallest of the version's with a width of at least 240,
else its largest. `GET /api/v1/playback/{id}/trickplay/{n}.jpg` (n from 0 to
`sheets` - 1) is a sheet, for the ticket's own user only: it is fetched with
the image proxy's limits (5 MiB, `image/*` only, the source's address
guard), cache and `ETag`, and neither Jellyfin's address nor its key leave the
server. A streamed copy has no sheets of its own, so it shows those of
the owned version whose length is within 2 seconds of the copy's (the
version's own length, else the item's runtime), the closest one, if its
sheets are listed under that version's ID.
The same length doesn't prove the same edit, so a copy with a longer intro
and shorter credits can still show previews a little early or late. A copy
further off, or with no owned sheets to borrow, gets sheets the server makes
itself (`REELTINEE_STREAMED_TRICKPLAY`, on by default) in the same shape:
320 pixels wide, 5 by 5 to a sheet, one every 10 seconds or, for a copy
longer than 40 minutes, every length/240 rounded up to a whole second (at
most 240). A sheet is made when it is first asked for: for each
thumbnail, one FFmpeg seeks the stream before opening it and copies out the
keyframe at or before the thumbnail's time, and a second decodes that one
frame, through the relay, two thumbnails at a time in the whole server and
each for at most 20 seconds. The relay reads the stream in 256 KiB pieces,
shares the header and index among a sheet's thumbnails, and waits (up to 1 s
a piece) while a conversion of the same copy is reading it. Each thumbnail
reads about one keyframe (measured at about 1 MiB a thumbnail for a 10 Mbps
1080p film), never the stream from its start; a stream whose server ignores range requests gets no
sheets (502 `trickplay_unavailable`), as does one whose thumbnails all fail.
A thumbnail that fails is left black, and its sheet isn't kept, so it is
made again at the next ask. A finished sheet is kept on disk, named by the
streamed copy's version ID, for any later play of it. It
is 410 `ticket_gone` for another user's ticket or one the server no longer has
(409 `ticket_ended` for one it ended on purpose; see below), and 404 for a ticket without `trickplay` (any other
source, a streamed copy with the setting off, a title Jellyfin
made none for) and an index past the last sheet. The web player shows the picture for the time
under the pointer, or a key's, above its seek bar.

`on_screen` is true when the source may know who is on screen in the
title playing: a Jellyfin source, for a film or episode that isn't a trailer
or a recording. `GET /api/v1/playback/{id}/on-screen`,
for the ticket's own user (on another of their profiles it answers empty),
then answers `{"preview", "people": [{"name",
"role", "kind", "image"}], "scenes": [{"start_ms", "end_ms", "people"}]}` in
item time, a scene's `people` being places in the list, from Jellyfin's
[X-Ray plugin](https://github.com/jobinlawrance/jellyfin-xray), which has to
be installed and to have analyzed the title; without either, both lists are
empty. A streamed copy gets the scenes of the owned version within 2 seconds of
its length, as for `trickplay`, and none when no owned version is that close.
Without scenes, `cast` has up to 12 of the title's actors, read from Jellyfin as the
viewer; they may or may not be on screen, so a player has to say it is the cast. The plugin takes Reeltinee's API key for an admin, so Reeltinee checks the
viewer first: Jellyfin must let them play the item now, and the plugin is
asked only for a version it lists for them. Names come from face recognition and can be
wrong or missing. The web player shows the people of the scene under the
title, while its controls show, or the cast, headed "Cast".

`tracks` lists `audio` (`{index, language, label, codec, channels,
default, selected}`) and `subtitles` (`{index, language, label, forced,
default, delivery, url, selected, external}`). Changing either track means a new
ticket at the current position with `audio` or `subtitle` (end the old
one), except for showing or hiding a `webvtt` subtitle or `captions`:

- An audio track other than the default is never played directly: the
  ticket is at least a remux with that one track.
- `delivery: "webvtt"`: a text track (SubRip, ASS, WebVTT, mov_text),
  converted by the session's FFmpeg. `url` is the whole track as WebVTT,
  growing while FFmpeg runs (ask again for more; cue times are the
  player's, from the ticket's `start_offset_ms` or the last restarting
  seek's `offset_ms`), and the master playlist lists every such track as
  an HLS subtitle rendition, whose segments the server cuts from that file
  along the video's. Every text track of a session is served, so
  switching between them needs no new ticket.
- `delivery: "none"`: a text track a direct ticket can't serve (it is the
  file alone). Asking for it with `subtitle` makes the play a remux (the
  reason says so), which serves it as `webvtt`.
- `delivery: "burn-in"`: a picture-based track (PGS, DVD, DVB), which can
  only be drawn into the picture. Asking for it with `subtitle` makes the
  play a transcode that overlays it (decoded and overlaid on the CPU, at
  the source's size, then scaled and encoded as configured), and counts
  against the transcode limit; it is then `selected`. Hiding it means a
  new ticket without it.
- `delivery: "picture"`: a picture-based track of a new player's direct
  ticket (asked for with `raw`, see The new player: films and episodes),
  which the page draws over the picture. `url` is WebVTT whose cue text is
  the picture; showing, hiding and switching needs no new ticket.
- `delivery: "captions"`: CEA-608 closed captions in the video (ATSC A/53
  SEI, as US broadcast and many IPTV channels carry), labeled
  `Captions (CC1)`, whose `index` is the video stream's. An HLS session
  keeps them in the video (copied, or carried by the encoder from the
  decoded frames) and its master playlist declares them
  (`#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS`, `INSTREAM-ID="CC1"`), so the
  player shows them as its own captions text track (hls.js reads them from
  the fMP4 segments; Safari natively). The Reeltinee engine reads them from
  the video itself (H.264, HEVC and MPEG-2), so a raw ticket, a channel's or
  a file's, lists them as `"captions"` too. A direct ticket otherwise lists
  them as `"none"`, and asking for them makes the play a remux. Showing and
  hiding them needs no new ticket. ffprobe only sees captions once it decodes some
  video, so a channel or MPEG-TS file is probed decoding its first 120
  packets (`-analyze_frames -read_intervals %+#120`, or `-count_frames` with
  an ffprobe older than 8.0, which has no `-analyze_frames`); other
  containers are probed without decoding, and captions in them are not
  offered.

A `subtitle` that names no such track (or teletext, which needs FFmpeg's
libzvbi, not in Reeltinee's image) is ignored, as is an unknown `audio`.

### External subtitles

A Jellyfin item's version can have text subtitle files beside its video (a
downloaded or uploaded `.srt`, `.ass`, `.ssa` or `.vtt`): Jellyfin's
MediaStreams with `IsExternal`. They are not streams in the file Reeltinee
probes, so a ticket adds them to `tracks.subtitles` itself, after the file's
own, with `external: true` and `delivery: "webvtt"` on every ticket, whatever
its method. Their `url` is the ticket's own `ext<index>.vtt` (signed like the
other media URLs): Reeltinee reads the file with Jellyfin's
`GET /Videos/{itemId}/{mediaSourceId}/Subtitles/{index}/Stream.vtt` as the
viewer, after checking that the viewer's PlaybackInfo lists that index as an
external text subtitle of the version playing, so Jellyfin's address and key
never reach a client. `index` is Jellyfin's own stream number (always past the
file's streams; one that equals a stream of the probed file is left out).
`subtitle` names one like any track, and `subtitle_language` picks one only
when the file has no subtitle in that language. Picture-based subtitle files
are not offered, nor are those of Emby, Plex or streamed copies. Jellyfin
that can't answer, or answers late (5 s), gives a ticket with none.

### Subtitle search and download

A film or episode of a Jellyfin source can get subtitles from Jellyfin's
own subtitle providers (a plugin such as OpenSubtitles). Details carry
`subtitle_search: true` for such an item (not Emby's, Plex's or any other
source's, and not a series or season); the web player then offers
"Search for subtitles…" in its subtitle menu.

- `GET /api/v1/items/{ref}/subtitles/search?language=eng` (an ISO 639-2 or
  639-3 code, required) asks Jellyfin's `GET /Items/{itemId}/RemoteSearch/Subtitles/{language}`
  and answers `{"subtitles": [{id, name, provider, format, downloads,
  hash_match}]}`, nothing more of what the provider sends. The list is
  empty when Jellyfin has no subtitle provider plugin.
- `POST /api/v1/items/{ref}/subtitles/{id}` (a result's `id`) asks Jellyfin's
  `POST /Items/{itemId}/RemoteSearch/Subtitles/{subtitleId}` to download it
  and keep it with the item, and answers 204. Jellyfin queues a refresh of
  the item itself and saves it as an external subtitle file (see External
  subtitles); the web player offers "Restart with these subtitles"
  afterward, which plays the item again from where it is, now with that file
  among its tracks.

Both check, as the viewer's own Jellyfin user, that the item is theirs to see
before anything is asked of a provider. An item of a source that can't
search (or one the viewer can't see) answers 404, `subtitle_search_unavailable`
for the first and `not_found` for the second; a bad language or ID is 400. A user may
make 10 searches and downloads a minute (then 429 `rate_limited` with
`Retry-After`). Jellyfin decides who may search and download (its
subtitle management permission, and the API key's), so a refusal there reads
as 404.

### Versions

An item on a media server can have several versions (Jellyfin's and Emby's
media sources, Plex's Media): the same film as a 2160p HEVC remux, 1080p
H.264 encodes and a 720p copy, say, or a plugin's (Gelato's) streams. Reeltinee
lists them as the source describes them, without probing, and chooses one
for the device before probing anything: it decides on each version's
metadata with the same rules as on a probe, and ranks them by

1. a track in the viewer's `audio_language` (with `audio_languages`, an
   earlier language of the list first), then a subtitle in their
   `subtitle_language` or `subtitle_languages` (which counts in the decision:
   a text one is a remux, a picture-based one a transcode; with `"subtitles":
   "auto"`, only for a version whose audio isn't in their languages);
2. how it would play: direct, then video copied (a remux, the audio perhaps
   converted), then a version the source doesn't describe, then video
   converted, then one the device can't play at all;
3. among copies, the highest resolution class (anything above the device's
   `max_height`, or the server's with `REELTINEE_MAX_HEIGHT_APPLIES_TO=all`, is
   converted, so isn't a copy: by default a 4K version a 4K device plays as
   it is ranks above a 1080p one whatever the server's limit), then a
   version the source describes before one whose video is guessed from its
   name, then the taller picture, then HDR (copied only to a device that
   shows it), then the higher bitrate; among conversions, the highest class
   of the output after scaling to the limit, then described before guessed,
   then SDR (no tone mapping), then the smaller source picture and bitrate;
4. the source's order.

The resolution class is the one a release name would give the picture, by
its width as much as its height: 2160p from 3200 wide or 1800 tall, 1440p
from 2200 or 1300, 1080p from 1600 or 900, 720p from 1100 or 650. So a
3840x1600 film counts as 2160p. A version the source gives no video
details for (as plugins that list streams by release name do) has them
guessed from its name when the name has a codec: `2160p HDR10 HEVC`,
`1080p WEB-DL x264`.

With no `audio_language` in the request, the item's original language
stands in for it, where the source knows it: Jellyfin's and Emby's
`OriginalLanguage` (the first, when it lists several separated by commas;
the series' for an episode that has none of its own). It ranks the versions
as in rule 1 and, in whatever plays (an item with one version too), picks
the audio track in that language when there are several. An `audio` index
in the request, where it counts, wins over either.

So a phone or Chrome without HEVC gets a 1080p H.264 version remuxed rather
than 2160p HEVC converted. Only the chosen version is probed; if it can't
be opened or probed (a plugin's dead stream), the next is tried, up to 3.
The choice is logged at INFO (`playback: version chosen`) with the version,
its tier, the number of versions and why. An item with one version plays
as before.

A version much shorter than its item is something else filed under it (a
plugin that finds streams by title can attach a trailer or a featurette to
a film), so Reeltinee doesn't choose it itself: a version under 70% of the
item's runtime, for an item of 5 minutes or more, is passed over (logged as
a WARN), by the source's word for its length or else the probe's. The
runtime is the source's for the item, or else the longest version's. If
nothing else plays, the best ranked of those passed over does. A version
the viewer chose is never passed over.

A ticket for an item with several versions has `versions`: `[{id, label,
selected}]`, `label` such as `2160p HEVC HDR10 · TrueHD 7.1 · 31 Mbps`.
`"version": "<id>"` in `POST /playback` plays that one (a 400 for an id the
item doesn't have; no fallback). Stream indexes are a version's own, so for
such an item `audio` and `subtitle` count only with `version`; without it,
`"audio_language"` and `"subtitle_language"` (ISO 639-2, as the tracks give
them) pick the tracks of whichever version plays.

Apps with a profile's language lists send them as `"audio_languages"` and
`"subtitle_languages"`, in order (each stands in for its single language), and
`"subtitles"`: the first language of a list the file has a track in wins.
With `"on"`, the subtitle is in the first of the subtitle languages the file
has, then of the audio languages; `"auto"` does the same only when the audio
playing (the one picked, or named by `audio`) isn't in the viewer's languages
(their audio languages, or their subtitle languages when they have none), and
audio of unknown language counts as theirs; `"off"` shows none. Without
`"subtitles"`, a subtitle plays when a subtitle language is named, as before.
A play that names no language at all (no `audio_language`, `subtitle_language`,
lists or `subtitles`, as from apps released before the lists) gets the profile's
`audio_languages`, else the first four languages of its `Accept-Language`
header, as its audio languages; its subtitles stay as it asked.

When a device can't show a frame of the version it was given, the player
asks again with those versions' IDs in `exclude_versions`. Reeltinee then
chooses among the rest, leaving out too any whose video would be sent as it
is and is of the same kind as a refused one (the same codec, HDR or not),
and if none of what is left would play with its video as it is, converts
the best version of all. It is ignored with `version` and for an item with
one version.

### Streamed copies

A library film or episode (on a media server or a mount) can also be played
from an AIOStreams source the viewer can see, in two ways:
picked from the player's Source video menu, where up to 3 streamed copies
are listed after the owned versions, or as a fallback when the owned copy
fails. Reeltinee chooses one over an owned file itself only to avoid a video
conversion, with `REELTINEE_PREFER_STREAMED` (below); exclusions and ranking see
the owned versions only.

The copy is found by exact ID, never by title: a film by its IMDb ID (or
TMDB ID when it has none), an episode by its series' IMDb or TMDB ID with
its season and episode numbers (`tt0903747:1:2`), as Stremio asks. Specials
(season 0) and items with neither ID have none. AIOStreams files some films
under two TMDB records, which is why a title match isn't trusted. The
episode numbers are the library's; where its numbering differs from the
TMDB numbering AIOStreams goes by, the copy found is another episode, which
only the fallback's length check catches.

The streamed copies are asked for when the ticket is, in the background,
for at most 4 seconds; a ticket waits for them at most 1 second more once
the owned copy is ready, then goes without them (`playback: streamed
versions left out` in the log, with why). The search goes on and its answer
is kept for 2 minutes, so the next ticket for the item has them. A slow or
failing AIOStreams never delays an owned play past that second or fails it.

A streamed copy is in `versions` with `streamed: true`, its label
`Streamed · <video>` (e.g. `Streamed · 2160p HEVC HDR10`) when its name says
the video, `Streamed · 1080p` when it gives only the height, else `Streamed`
(numbered `Streamed · Copy 1`, `Copy 2`... when the menu has more than one).
A stream's own name is never shown: it often carries the tags of the service
or indexer that found it. Its ID is
`streamed:<source id>:<title key>:<stream id>`: the AIOStreams source, the
title as asked for (`imdb-tt0113277`, `tmdb-949`, `imdb-tt0903747-s1e2`) and
AIOStreams's place and a hash of the stream's name. It is opaque to a player,
which tells streamed copies by `streamed`. `version` with one plays it (a
400 for one that isn't this item's); its stream is remote, so remuxed or
transcoded, and the ticket has `streamed: true`. Watch progress, the played
mark and resume points are still the owned item's, in its time: a position
reported in a streamed copy more than 1% longer or shorter than the item's
runtime is scaled by the ratio of the two before it is written, so 2h into
the streamed copy resumes at 2h of the owned one; played is still 95% of the
copy.

Fallback, in the player: when the owned copy fails after its retries (the
retry cap), the player asks for the first streamed copy with
`version_auto` and `streamed_fallback`, from where it was, and says a
streamed copy is playing. The streamed copy gets its own retries (3
tickets, 2 of a kind); a refused one is converted, never swapped for
another; past that the play stops with the error. A busy server or a play
stopped on the server is no reason to fall back. With `streamed_fallback`,
a copy much shorter than the item (under 70% of its runtime) is refused as
another title, a 502.

Fallback, on the server: when every owned version fails to open or probe
and the request named no version (or named one with `version_auto`), Reeltinee
plays the first streamed copy, length-checked as above, and the ticket says
`streamed: true` (`playback: owned copy failed, falling back on a streamed
copy` in the log). A version the viewer named still fails as before.

Preferring a streamed copy to avoid a conversion (`REELTINEE_PREFER_STREAMED`,
`prefer_streamed` in the playback settings; off by default). For a request that names no version, stream index or
conversion:

1. the owned copy wins when it plays without a video conversion: direct, a
   remux, a transcode of the audio alone (cheap, on the CPU), or the new
   player's own decode of its file. This is decided on its probe, as
   always, so it is opened and probed first;
2. otherwise, a streamed copy that plays without a video conversion wins
   over converting the owned copy, if it is at least as good as the
   conversion: its resolution class at least what the conversion writes
   (the owned picture's class, scaled down to the lower of the device's and
   the server's height limits). The ticket waits for the streamed search
   only now, until 4 seconds from the request's start at most. The first
   such copy in AIOStreams's order is chosen by what its name says
   (resolution, codec, HDR) for the device, then opened and probed;
3. otherwise, or when that copy fails to open or probe, or its probe shows
   it would be converted too, or smaller, the owned copy is converted, never
   an error. The owned probe is kept meanwhile, so nothing is opened twice.

The ticket says `streamed: true` and `streamed_preferred: true`, and lists
the copy even past the first 3 (up to 10 are asked for). The log says which
way it went and why (`prefer streamed: ...`). A player that can't play a
`streamed_preferred` ticket asks again with `owned: true` (and no version),
for the owned copy converted, within its usual retries. A subtitle in the
viewer's language that the owned copy has, the streamed copy must have too.

Streamed copies are relayed through the Reeltinee server like any remote stream
(never direct to the device), so preferring one saves the server's GPU time,
not its upload.

### Low data mode

A device's low data mode asks with `low_data: true`. The server
then holds the play to 720p and 4,000,000 bit/s, lowering the device
profile's `max_height` and `max_bitrate` (and `raw_limit`'s) to them
whatever the client sent, and logs `low_data=true`. With `prefer_streamed`
on, the rule above applies under that cap:

1. an owned copy within the cap that plays as it is wins (where the probe
   knows only the file's bitrate, the video is taken to have all of it);
2. otherwise, a streamed copy within the cap that plays without a video
   conversion: its bitrate estimated from the size AIOStreams gives
   (`behaviorHints.videoSize`, or a size such as `💾 4.2 GB` in its title
   or description) over the runtime. A stream with no size is never chosen
   in low data mode;
3. otherwise, the owned copy converted down to the cap.

With `prefer_streamed` off, low data mode only caps the owned copy: its
streamed preference follows the same server setting. The new player is
not given a file over the cap (`raw_limit`'s `max_height` and
`max_bitrate`). As above, a streamed copy saves GPU time, not the home
upload.

### Errors, signed URLs and progress

A channel plays live (see Live channels). A full GPU is a 503 `busy`, an item the
device can't play even converted a 415 `unplayable`, a source that can't be
read a 502 (`remote_source` for a media server's remote item it can't open
or sends elsewhere; see Media-server sources). A user has at most 2 plays
starting (being probed) at once; a third is a 429 `busy`. When no
conversion slot is free, the same user's live tickets that have fetched and
reported nothing for 10 seconds (a page closed without stopping) are ended
and the play tried once more before it is refused. A play that ends
within 30 seconds having delivered nothing (no segment of its session, under
1 MiB of a direct play) is logged as a WARN with its source, item, method
and FFmpeg's last error lines (credentials removed), as is FFmpeg exiting
before its first segments.

Every media URL is on this server and signed: `?exp=&sig=` is an HMAC over
the ticket, its user, the file name and the expiry, so players that send no
cookie (AVPlayer, hls.js segment loads, a Chromecast) can fetch it, and
playlists sign each name in them as they are served. Without a signature
the request must be signed in. A bad or expired signature, a disabled
user, or a ticket whose sign-in has ended (signed out, the device removed)
is a 404. A ticket the server doesn't have, or that isn't the caller's, is
`410 ticket_gone`, on every `/api/v1/playback/{id}` route: the server
restarted, the ticket went idle or ended at shutdown. Players start a new
play at their position. A ticket ended on purpose answers
`409 ticket_ended` for 6 hours instead, with a message to show, and players
don't start again: the same user's newer play replaced it, an admin stopped
it, or the user lost access. From shutdown on, `POST /api/v1/playback`
answers `503 draining` with `Retry-After`. A ticket also ends when its
user is disabled or signed out of the sign-in it was made in (checked
every 15 seconds), or may no longer see its source (checked at once after
an admin changes sources, accounts, groups, users or the default policy, and
every minute, for OIDC group changes). URLs last for the rest of
the item and an hour (1 to 12 hours), since a finished playlist is fetched
once; ending the ticket ends them at once. A direct play is
`/api/v1/playback/{id}/file`, the source streamed through Reeltinee with Range
support, at most 4 reads at once per ticket; the device never sees an
upstream URL or credential. Every media response is
`Content-Security-Policy: sandbox; default-src 'none'` and `nosniff`, with
a media type (`video/*`, `audio/*`, an HLS playlist or
`application/octet-stream`; an upstream's other types are replaced by the
container's), so a source can't serve a page on Reeltinee's origin.

Then `POST /api/v1/playback/{id}/seek {"position_ms"}` (answers
`{offset_ms, restarted}`; reload the playlist when restarted),
`POST /api/v1/playback/{id}/progress {"position_ms", "paused"}` (keeps the
session alive; written at most every 10 seconds) and
`DELETE /api/v1/playback/{id}` (optional `{"position_ms"}`) to stop.
`OPTIONS` on a media URL answers a CORS preflight (`GET`, `HEAD`, the
`Range` header); media responses allow any origin, since the signature is
the URL's whole authority and a Cast receiver fetches from its own page. A
session nobody fetches from or reports on for 90 seconds stops by itself; a
direct ticket 30 minutes after its last read or report (a read in flight keeps
it, however long), or 2 minutes after it was made if nothing has read it or
reported on it at all. The 30 minutes can't be much shorter: a paused player
in the background reports nothing (iOS suspends the app, and Safari's timers;
Chrome runs a hidden tab's timers once a minute). A user's next play ends
their silent direct tickets sooner when the server is full (see
`REELTINEE_MAX_SESSIONS`). At shutdown every ticket's last position is written
within 15 seconds, before the database closes. Progress goes to a per-user source that
tracks it (Jellyfin, Emby), otherwise to Reeltinee's watch state (IPTV, Plex); 95% counts as
played. `PUT`/`DELETE /api/v1/items/{ref}/played` and `/favorite` set the
marks the same way; Jellyfin and Emby can also clear a played mark, while a
source that tracks progress without that support answers 501 for unmarking.
`GET /api/v1/home` is `{"rows": [{id, title, items}]}` with the rows
`continue_watching` (Reeltinee's watch state, plus Jellyfin's and Emby's own
resume lists, newest first), `up_next`, `favorites`, `recently_added`, `top_rated`,
`on_now` (live channels: the viewer's favorite channels, then the ones they
watch most, then the ones everyone watches most; with none, the first
channels by number) and `recent_channels` (the channels the viewer watched,
most recent first), in that order. Between `favorites` and `recently_added`
come up to `REELTINEE_RECOMMENDATION_ROWS` "Because you watched" rows
(`because_you_watched`, `because_you_watched_2`, ...), each with `because`,
the film or series it is for, and its title "Because you watched <title>".
Their seeds are the films and series the viewer played last, finished or
partway, newest first: Reeltinee's watch state, and Jellyfin's and Emby's own
play history and resume list (an episode stands for its series; a resume
point with no play date comes after the dated plays). Each row is that seed's
"More like this" list, leaving out what the viewer played lately and what
an earlier row lists; a seed with fewer than 4 left is passed over, and only
rows with something in them are sent. After them, still before
`recently_added`, come the sources' shelves: ranked lists a source offers
for Home (AIOStreams's trending catalogs; see AIOStreams sources), one row
each, `shelf_<source id>_<shelf id>`, titled as the source names them. Every
source that offers shelves is asked at once, beside the other rows, for at
most 3 seconds: one that is slow or fails is left out (with a warning), never
failing Home. A shelf's film or series that the viewer can see in the index
(by provider ID, as dedup matches copies) is shown as the index's copy, so an
owned film opens its file. A title yet to come out (its `released` day is
after today, or, with no date known, its year is after this one) is kept off
the shelves, Today's pick, "More like this" and the "Because you watched"
fills; the shelves' such titles make `coming_soon` instead, right after the
shelves, titled "Coming soon": once each, soonest first (dates, then years
alone, then neither), up to 20, sent only with something in it. It reads no
catalog of its own. A favorite can be set on any of them ahead of time, as
on any title. After it, still before `recently_added`,
comes `todays_pick` when a theme has enough in it: one theme a day, chosen
from the date (each day starts one theme further along a fixed list of
hidden gems, a decade's classics and genre blends such as "Sci-fi
thrillers"), titled as the theme is; a theme with fewer than 6 films is
passed over for the next. It lists up to 12 films from the viewer's media
libraries (all sources when they have none), best rated first, leaving out
what they have started or finished, and for hidden gems what anyone here
has in Reeltinee's watch state. `up_next`, always sent, right after
`continue_watching` (and before `recordings`), is the next episode of each
series the viewer is watching, the newest aired first: Jellyfin's and
Emby's own Next Up as the viewer, and for shared sources the episode after
each of the latest 8 episodes finished in Reeltinee's watch state, unless it is
started or finished too; one per series. Its items carry `series`,
`series_title` and, where known, `season`, as do `continue_watching`'s
episodes from Jellyfin and Emby, so an episode can be shown as its show's. Every Home item has `owned`:
true when it comes from a media library the server holds (Jellyfin, Emby,
Plex), false for a stream (IPTV, Xtream, AIOStreams). Admins list sessions with
`GET /api/v1/admin/sessions` and stop one with `DELETE /api/v1/admin/sessions/{id}`.

FFmpeg and ffprobe never get a source's URL or credentials. The server
listens on `127.0.0.1` at a random port and hands them
`http://127.0.0.1:PORT/relay/{token}/...`, a random token per session that
maps in memory to the source's stream client, URL and headers. The relay
fetches through that client, so every address is checked at connect time
and every redirect before it is followed (loopback and metadata addresses
never; a private address only where the source's URL settings point, or
allow-listed: see [Sources and access](#sources-and-access)), and forwards Range, except to a playlist. Every
2xx HLS playlist is rewritten so its variant, segment and key URLs go
through the relay too, each signed for the token (a 206 that isn't the
whole playlist is a 502, and a URI that isn't http(s) becomes one that is
always 404). Only a 2xx answer's body is passed on: of an error FFmpeg gets
the status alone, and any other answer is a 502. The source's headers go only
to its own origin, and a redirect to another origin (scheme, host or port)
carries only the User-Agent and Range. FFmpeg and ffprobe run with
`-protocol_whitelist crypto,http,tcp` and with the relay as their HTTP proxy
for every host, so a request for any other address comes to the relay too,
which refuses it and logs `relay: refused a request for another host`; the
playback manager and prober accept that one loopback address and nothing else.

### Live channels

A channel's ticket has `"live": true`, `duration_ms` 0, `live_window_seconds` (how far back its
playlist reaches, `REELTINEE_LIVE_WINDOW`; absent for a passed-through channel, whose window is the
provider's), and its `url` is always HLS (the new
player can read the channel another way, below): `remux` when the device plays the channel's codecs,
`transcode` otherwise. When the device plays the video but not the audio
(H.264 beside HE-AAC or AC-3, as many cable channels carry), the video is
copied and only the audio converted to AAC-LC. An interlaced picture is
deinterlaced (`yadif` in software, `yadif_cuda`, `deinterlace_vaapi` or
`vpp_qsv` on the GPU), and with `nvenc` interlaced MPEG-2 is decoded in
software (NVDEC doesn't keep up with real time on field-coded 1080i MPEG-2)
and still deinterlaced on the GPU. The session
writes a sliding playlist of the last 3 minutes, so the player seeks only
within that window: `POST /seek` is a 409 `not_seekable`.

A channel's tracks are chosen by index, with `audio` and `subtitle` as a
film's are (above), each new choice a new ticket at the live edge, except
for closed captions; the viewer's languages (`audio_language`, the lists, a
profile's languages or `Accept-Language`) don't pick a channel's tracks, so
a channel plays its default audio unless `audio` names another, and its
viewers share one session. `audio` picks the
audio track the ingest copies. Of its subtitles, a channel offers its
picture-based tracks (DVB, as European broadcast carries) as `burn-in`,
which makes the play a transcode (it counts against the transcode limit
and, being its own session, takes a tuner or connection of its own), and
its closed captions as `captions`, which change nothing the session writes,
so viewers with and without captions share a session (the raw ingest keeps
them as the source sends them, and the Reeltinee engine reads them there).
Text tracks are not offered on a channel (a growing WebVTT file has no live window), nor is
teletext. Captions survive a copy and a software (libx264), NVENC or QSV
H.264 encode, which carry A/53 captions from the decoded frames; VAAPI and
HEVC encodes may drop them.

A channel starts as fast as its stream allows. The relay reads a channel's
MPEG-TS once for the probe and the ingest after it: both start at the first
picture that carries the codec's parameter sets (an MPEG-2 sequence header,
an H.264 or HEVC SPS), with the program tables put first, and the ingest
carries on with the probe's connection, given what the probe already read.
A third reader, one more than 10 s after the probe, and an ingest started
again get a read of their own, still from such a picture; a stream with a
length, or where no such picture shows within 3 s, is handed on from its
start. An encoder that falls 24 MB behind holds the provider back rather
than the server keeping all it hasn't read. So the probe
of a channel analyzes half a second and decodes 30 packets for captions; one
that leaves the picture's size or the default sound's format unknown runs
again for 2 s. The ingest probes half a second too, and so does the raw
segmenter that reads the ingest's copy from its start (a keyframe); one
that joins later probes FFmpeg's default 5 s. The `live ticket` line logs
`took`, the start as the viewer waited for it.

A channel probed in the last 30 minutes starts without a probe. So a player
names, with a channel's play, the channels before and after it in its lineup
(`next_channels`), and the server probes those not running or probed lately,
one at a time, as `REELTINEE_LIVE_WARM` allows (`playback: channel warmed`).
A viewer's own start of a channel being warmed waits for that probe and
starts from it.

Each live session runs two FFmpeg processes. An ingest, the only one that
reads the channel (through the relay as above), copies the video, the
chosen audio track and any subtitle to burn in to MPEG-TS; the server passes that to the encoder that
writes the HLS. When the encoder converts the video, its audio comes from
a second copy of the feed on its own demuxer: with one demuxer feeding
both, converting the audio holds the video back inside FFmpeg and the
encoder falls behind the channel. The encoder never duplicates frames to
fill time (`-fps_mode vfr`, with no `-r`, which FFmpeg refuses beside it),
and it probes MPEG-2 for 5 MB / 1.5 s, long enough to meet a sequence
header, so the frame size and rate are known. On
the way through, the server reads the video's timestamps: a jump (more
than 1 s back or 30 s ahead, as when an upstream fails over to another
source) is logged and restarts both processes on the same session, and so
does an ingest that has sent nothing for 15 s once its output began (an
upstream stalling with its connection held open; the restart opens a new
one), together at most three times in five minutes; the new run continues
the segment numbering of the HLS and of the raw playlist and marks the
break with `#EXT-X-DISCONTINUITY`. Progress reports keep the ticket
alive but are never written as a position; each play counts a view of the
channel for the user. Signed URLs last 12 hours.

Viewers of the same channel on the same source (as the same account, for a
per-user source) share one FFmpeg session, since tuners and IPTV accounts
allow few connections: the first viewer's play probes the channel (a probe
answers for the channel's next starts for 30 minutes) and
starts it. Later viewers join it if their device plays what it writes as
it is, at the picture height their own play would have (their device,
`max_height`, low data mode), within their device's bitrate limit, with
their `audio` track and burned-in `subtitle`: its audio may be converted
where theirs would have been copied, or its video copied where theirs would
have been converted. Each viewer's ticket marks their own choice of
captions `selected`.

Anyone it doesn't suit gets a **rung**: a session of its own whose encoder
reads the channel's ingest, so the channel is still read once, over one of
the source's connections, whoever watches it. An encode's bitrate cap must
be the one the viewer's own play would have (an uncapped viewer doesn't
watch a capped encode). The ingest copies only the channel session's audio
track and burned-in subtitle, so a viewer who asks for another track gets a
channel session of their own, with its own ingest. A rung counts toward the
server's session limit, and toward the conversion limit while it converts
the video, and later viewers it suits join it as they would the channel.
Rungs come from a ladder, so viewers whose limits differ a little share one:
a live conversion's height limit is snapped down to 2160, 1440, 1080, 720,
540, 480, 360 or 240 lines (and dropped when the picture already fits), and
its bitrate cap down to 40, 25, 16, 12, 8, 6, 4, 3, 2, 1.5, 1 or 0.5 Mbit/s.
When no conversion is free for a rung, a viewer watches a session of the
channel with a shorter picture than theirs if one suits them otherwise,
rather than getting a 503. A new player's rung (`raw`) runs no encoder until
its HLS is asked for: the player reads the channel's raw ingest. A rung ends
with its last viewer, restarts with its channel (on the new ingest, its
numbering continued), and stops with it; the channel isn't stopped while its
rungs are watched. A rung whose encoder falls far behind the channel is cut
off rather than holding the channel up, and its viewers start it again.
**Passed through.** A channel whose source sends HLS (an M3U entry or an
Xtream output in `.m3u8`), which the viewer's device plays as it is (the
decision would copy everything), is relayed with no FFmpeg at all: the
ticket says `"passthrough": true`, and its `url` is the provider's own
playlists, every URI renamed (`p<n>.m3u8`, `p<n>.ts` and so on, signed as
any) so that no upstream URL or credential reaches the device. Each
segment is fetched once, the first time a viewer asks for it, and kept for
the channel's other viewers; a playlist fetched within the last second
answers again. The whole stream passes, every variant and rendition, for
the player to choose among, so a viewer with a height or bitrate limit
(`max_height`, low data mode, a profile's limits, or the server's height
limit when it holds every play), or who asks for an audio track, or the
new player (`raw`, which reads an ingest a passed-through channel has
none of), gets the converted session as before. A passed-through channel
holds one of the source's connections and counts toward the session limit
like any channel; it ends when the stream fails for 30 seconds, or when no
viewer fetches from it. If passing it through fails at the start, the
channel is converted instead. A player that can't play a passthrough
ticket asks again with `convert`, which on a channel joins or starts a
session that converts it. With `REELTINEE_PASSTHROUGH=off` (or `passthrough`
turned off in the playback settings) no channel is passed through: a
channel already passed through when it is turned off carries on for its
viewers, but anyone who asks after gets a session of FFmpeg's.

Viewers who ask while the channel is starting wait for it, then join it; if
it failed (the channel couldn't be read), they, and anyone asking in the
next 10 seconds, get the same error without the channel being probed again. Each viewer has their own
ticket and signed URLs, and stops, idles out (90 seconds without a fetch or
report) or is ended on their own; the session stops when the last viewer's
ticket ends, or when the stream ends. A shared session or rung counts once
toward the server's session and conversion limits (a joining viewer takes no
conversion), and each viewer's ticket counts toward their own per-user
limit. An HDHomeRun gets no more live sessions than its `TunerCount`,
counting channels still starting and sessions whose FFmpeg is still
exiting; a new channel beyond that is a 503 `busy` ("every tuner of this
source is in use"). A channel whose source itself refuses it because every
connection it may open for it is in use (Dispatcharr's 503 "maximum
connection limits reached", or its 429 for a user's stream limit) is a 503
`channel_busy` with `Retry-After: 5`, whether the refusal comes while the
channel is probed or, with its probe remembered, while it starts; the
channel's backups are tried first. Players say so and ask again for about a
minute. When a source's settings change, its plays end (live
and otherwise), and its viewers start afresh with the new settings. The admin session list marks live tickets `"live": true`.

**Start time behind a restreaming proxy.** How soon a channel starts
depends on when the source sends its first bytes. A proxy such as
Dispatcharr that probes a channel with FFmpeg's defaults before forwarding
anything adds several seconds to a channel nobody was watching there, and
nothing on Reeltinee's side shortens that. The log's `playback: ingest output began` and
`ingest output flowing` lines show when the first bytes arrived. A proxy
stream profile with a bounded `-probesize`/`-analyzeduration` shortens the
wait, at the risk of channels missing a late audio track or their picture
size, for every client of the proxy.

#### The new player: raw ingest

The web app's **new player** (`web/src/lib/webgpu.ts`, the engine in
`../webgpu/`) decodes a channel in the browser and needs the channel as it
comes, not the session's HLS. It is on unless the account switched it off
(the `new_player` preference, the gear menu's New player); with it off,
everything plays in the usual player. A live `POST /api/v1/playback` with
`"raw": true` (for a film, see below) adds two signed URLs, the
ticket's own like its other media URLs, to the ticket:

- `raw_url`, `.../raw.m3u8`: the ingest's MPEG-TS, copied (`-c copy`, never
  re-encoded) by a third FFmpeg on the session into 1 s segments, a sliding
  window of 120 (`r<run>_raw<n>_<seq>.ts`, served with the ticket's
  signature). The segmenter starts only once a ticket asks, is fed a copy of
  what the ingest passes the encoder through a bounded queue (one that falls
  behind is stopped, never holding the encoder up, and the next playlist
  request starts another), starts again on each new run, and goes, with its
  files, with the run and the session. A segmenter that replaces another
  numbers its segments on from the last one's and marks its first a
  discontinuity, so the playlist's media sequence never goes back. Once asked for, it runs for the rest
  of the session.
- `probe_url`, `.../probe?kind=streams|frame`: ffprobe's JSON
  (`-show_format -show_streams`, or the first video frame's `-show_frames`)
  for the third newest listed segment, run in the session's directory on
  the segment's name, so it names no server path; it waits up to 10 s for
  that segment, is cached per session and segment, takes 10 s and 1 MB at
  most, and runs at most four at once across sessions.

A live channel's HE-AAC (v1 and v2), AAC signaled as Main, AC-3, E-AC-3 and
MPEG audio are converted to AAC-LC by its ingest, the video still copied
(`playback.LiveIngestMedia`), for every player: its raw ingest, its HLS and its
ticket all carry AAC-LC, and the channel is never passed through. AAC-LC is
copied. The Apple apps' engine re-encoded HE-AAC on the device and lost the
picture's timing after a gap in the provider's stream; AAC-LC it copies, as
every browser decodes it.

The ingest also watches the audio headers it writes (`playback.audioWatch`).
An upstream such as Dispatcharr can move a running channel to another
provider whose feed carries another audio codec on the same stream (AC-3 one
side, AAC the other); FFmpeg's stream copy keeps the first codec's type over
the new codec's frames. When the same new format starts three audio packets
in a row, the session restarts its ingest (`source audio changed` in the log,
one of the live restart budget's restarts), drops the channel's cached probe,
and keeps writing the format the session began with: AAC-LC at the same
channels, converting a new source that it can't copy as it is. A change of
channels within AC-3 (a 5.1 program going to 2.0 for the commercials) is no
restart: the ingest's encoder follows it. A converting ingest writes AAC-LC
whatever its source sends, so it sees such a change another way: FFmpeg's
decoder can't read the new codec and the sound stops while the picture runs
on. When the picture is 5 seconds past the newest audio (8 seconds with no
audio at all), the session restarts the same way (`source audio stopped`)
and probes the source afresh. A restart the budget refuses is tried again
at the next sign.

A channel the engine can't play from MPEG-TS (`playback.NewPlayerUnplayable`,
the table under films below: AAC LTP, say) gets
neither URL: its ticket is the usual one and the page plays it in the browser's
player at once, without first trying the engine. A session started for such a
ticket starts with its encoder, and the server logs `playback: live not raw`
with the reason.

A channel whose session a raw ticket starts runs no encoder: only the ingest
and the raw segmenter run, and the session takes no conversion slot
(`REELTINEE_MAX_TRANSCODES`). The first request for its HLS (the new player fell back,
or a viewer of the usual player joined) starts the encoder: the pipeline
restarts with it (the raw playlist numbers on behind a discontinuity),
the master playlist answers at once and the next request waits for the first
segments, up to the start timeout. Without a free slot it answers 503
`busy` and the session plays on raw. The log shows it: `starting ingest`
with `raw_only=true`, then `live encoder started for HLS`. Each play's
`playback: live ticket` line (`playback: ticket` for a film or an episode)
has `raw`, whether the play asked for the new player, beside its `method`.

Another viewer's ticket on the same shared session, even signed, gets 404 for
both unless it asked for raw too. Neither is an unauthenticated path. The
web UI serves the player's files at `/webgpu/` and, when its build has them,
adds `'wasm-unsafe-eval'` and `blob:` scripts and workers, and `data:` images
(a picture subtitle's cues), to its CSP (`webui.CSPWithPlayer`); see Image for
how a build gets them.

When the new player gives up, the web app posts why:
`POST /api/v1/player-reports` with `{"reason": "...", "item": "<ref>",
"ticket": "<id>", "player": "new"}` (204; `reason` required). The usual
player posts one too when it fails, with `"player": "usual"`: the reason is
a few lines giving the media error (`code 3 (MEDIA_ERR_DECODE): ...`), whether
the browser played the HLS itself (`mode: native`) or hls.js did, hls.js's
error (type, details, response code, fragment), the ticket's method, the last
segment loaded (a path, without its query) and where the video was. A
`player` other than `usual` is `new`; a malformed `ticket` or an over-long
`item` is left out. Any URL or `sig=`, `token=` or `key=` value in the reason
is replaced by `[url]`. The server logs it at WARN (`player report: the new
player gave up` or `player report: the usual player failed`, with the browser
family), shortened to the first and last 600 bytes, and keeps it whole, with
the user ID, the browser's User-Agent, the player, item and ticket, as a file
under `$REELTINEE_DATA_DIR/player-reports`, the newest 20 of them.

Every time the new player gives way to the usual player, the web app also
posts `POST /api/v1/player-fallbacks` with `{"reason", "detail", "item",
"ticket", "decode", "at_start"}` (204; `reason` required, a code:
`unsupported` (no WebGPU adapter), `start_failed`, `start_timeout`,
`kept_loading`, `stopped_playing`, `picture` (the picture check) or
`failed`; `decode` is `file` or `live`). The server logs it at INFO with the
browser family from the User-Agent (`safari iphone`, `chrome mac`, ...).
`detail` is cut to 300 bytes and loses any URL or `sig=`, `token=` or
`key=` value, in the app and again on the server; an `item` that isn't a
reference, or a malformed `ticket` or `decode`, is left out. The server has
no metrics endpoint; admins see the last 100 since it started with
`GET /api/v1/admin/player-fallbacks`, `{"total", "fallbacks": [{at, user_id,
browser, reason, detail, item, ticket, decode, at_start}]}`, newest first.

When a play in the new player stops, once it has played at least 5 seconds,
the web app posts how it went: `POST /api/v1/player-plays` with
`{"decode", "played_s", "stalled_s", "stalls", "longest_stall_s",
"loading", "clock_rate", "ended_by", "item", "ticket"}` (204). `played_s`
leaves out paused time; a stall is the player's clock standing still for a
second or more while it should move; `loading` counts its returns to
loading after it started (a live rejoin, a file waiting for data);
`clock_rate` is media seconds per second played (under 1, a decode that
falls behind); `ended_by` is `stopped`, `ended`, `fallback` or `failed`.
`decode` and `ended_by` are required, and seconds over a day, negative
numbers or a `clock_rate` over 100 are a 400. The server logs it at INFO
(`playback: the Reeltinee engine played`) with the browser family, and keeps
nothing.

#### The new player: films and episodes

The new player also plays a film or an episode from its original file: nothing
is converted on the server. `POST /api/v1/playback` with `"raw": true` on a
Jellyfin, Emby or Plex item that it can play gets a direct
ticket, whatever its device profile says, and its `raw_url` is the ticket's
`url`, the signed `file` proxy, which forwards `Range` and `If-Range` and
passes the source's `206` and `Content-Range` on (`HEAD` too). The source's
address and key stay on the server. Like any direct play it counts toward
`REELTINEE_MAX_SESSIONS` and `REELTINEE_MAX_SESSIONS_PER_USER` and takes no
transcode slot. An item the player can't play, or from another kind of
source (an IPTV provider's film may refuse parallel range requests), gets
the ticket it would have had without raw, with no `raw_url`; the server logs
why at debug level.

What the player can play, decided from the probe
(`playback.NewPlayerUnplayable`):

| Container | Video | Audio |
|---|---|---|
| MKV | H.264, HEVC, VP8, VP9, AV1, MPEG-1, MPEG-2, VC-1, WMV3, MPEG-4 Part 2 | AAC, Opus, FLAC, MP3, Vorbis, AC-3, E-AC-3, DTS, TrueHD, MLP, WMA, PCM |
| MP4, MOV | H.264, HEVC, VP8, VP9, AV1, VC-1, MPEG-4 Part 2 | the same, less MLP and WMA |
| WebM | VP8, VP9, AV1 | Opus, Vorbis |
| MPEG-TS | H.264, HEVC, MPEG-1, MPEG-2, VC-1 | AAC, MP3, AC-3, E-AC-3, DTS |

AAC is AAC-LC, or a profile ffprobe doesn't name (a live channel's HE-AAC
and Main reach the engine as AAC-LC, above). In files, HE-AAC (v1 and v2) plays
too where the raw request says its browser decodes it, `"raw_audio":
["he-aac"]`, and with it AAC Main from MPEG-TS (live channels' HE-AAC often
has ADTS headers that say Main), not from MKV or MP4, whose decoder
configuration names Main, which WebCodecs has no codec string for. The web app sends it when the engine's
`rawAudio()` found that the browser's WebCodecs decodes one frame of
Main-signaled HE-AAC v2 with SBR and PS (`webgpu/host/AudioSupport.ts`).
Other AAC profiles (LTP, SSR, the low-delay ones) play the usual way.

Not interlaced HEVC, H.264 deeper than 10 bits, or any video deeper than 12.
HDR is no reason to refuse it: the player tone-maps HDR10 and HLG in the
page, so an HDR10 HEVC Main 10 film that the device profile would have
converted to SDR on the server plays from its file instead (within
`raw_limit`, so not 4K on an iPhone or iPad).
A chosen subtitle may be text or picture-based (PGS, DVD, DVB): the page draws
either over the picture. Closed captions in H.264, HEVC or MPEG-2 video are read
by the player from the video itself and drawn the same way; closed captions in
other video show only in an HLS player, so with them chosen the item plays in
the usual player. The browser makes the final call: the page falls back to a new
ticket without raw when the new player can't start or fails, and there a
picture-based subtitle is burned in as usual. A catch-up copy for the new player
is a stream, not a file, so a picture-based subtitle chosen there still plays in
the usual player.

A raw request may also say what the browser's own decode keeps up with:
`"raw_limit": {"max_pixel_rate": <width × height × fps>, "max_bit_depth": <bits>}`
(either may be left out or 0, for no limit), and with low data mode
`max_height` and `max_bitrate`: a file taller, or of a higher bitrate
(the video's, or the file's), is converted down instead. A file whose video is past it
gets the ticket it would have had without raw; a frame rate the probe doesn't
know counts as 30. The web app sends `max_pixel_rate` 124416000 (1080p60) on
mobile WebKit (any browser on an iPhone or iPad), where the new player's
decode of a 4K HEVC Main 10 file fell behind the playback clock every time
, and nothing elsewhere. With `REELTINEE_MAX_HEIGHT_APPLIES_TO=all`, a file
taller than the server's `max_height` likewise gets the ticket it would have
had without raw (converted to the limit); by default the limit doesn't stop
it. The ticket log line's `not_raw` says why a raw request didn't get the
file.

Beside the file, the ticket serves, signed as its other URLs:

- `probe_url`, `.../probe?kind=streams|frame`: ffprobe's JSON about the
  file (as for a channel), read through the relay so it names no source,
  with `format.filename` left out. Each kind is probed once per ticket, in
  30 s at most, waiting for a probe slot included (a `503` with
  `Retry-After` past that); a file ffprobe can't read is a 502
  `probe_failed`.
- each text subtitle's `url`, `.../text<index>.vtt?from=<ms>`: that track
  read from the file as WebVTT by FFmpeg from position `from`, written as
  it is read (`-readrate 3` after a 120 s burst, so it runs ahead of the
  picture without reading the film flat out). Cue times are the player's:
  the file's own, an MPEG-TS file's counted from its first timestamp. One
  read runs per ticket: a new one ends the one before. It takes no
  transcode slot (FFmpeg decodes only the subtitle), but it does read the
  file through, alongside the player. A track that can't be read is a 502
  `subtitle_failed`.
- each picture-based subtitle's `url`, `.../picture<index>.vtt?from=<ms>`:
  that track read the same way (the same pace, the same one read per ticket
  with the text ones, the same cue times and errors), FFmpeg drawing each of
  its displays on a transparent canvas (`-filter_complex [0:<index>]null`,
  its sub2video) and writing a PNG each time the canvas changes, with the
  frame's time (`-stats_mux_pre`). The server crops each canvas to what it
  shows and writes it as a WebVTT cue, from when it shows to when the canvas
  next changes, whose text is JSON: `{"x", "y", "width", "height",
  "canvas_width", "canvas_height", "aspect", "src"}`, `src` a PNG `data:` URL
  (with a palette when it has at most 256 colors, as subtitles do) to draw
  at `x`, `y` on the canvas, which covers the video's picture, and `aspect`
  that picture's display aspect ratio (from the probe's sample aspect
  ratio), so the page fits the canvas as the player fits the video. A cue is
  written once FFmpeg has passed where it ends, which can be as late as the
  track's next display or two; the read's head start (a 120 s burst, then
  three times real time) usually covers that, but a display followed by a
  long silence near where a read starts can show late.

### Catch-up

A channel whose source keeps an archive of it (an Xtream stream with
`tv_archive` 1, for `tv_archive_duration` days, at most 14) is listed with
`"catchup": {"days": N}`, and its guide marks each program that has ended
and started within those days `"catchup": true` (the guide reaches 7 days
back, so older archive is out of reach). To play one, `POST
/api/v1/playback` the channel with `"catchup": {"start": "<the program's
start>", "stop": "<its stop>"}` (`stop` optional, checked when given) and,
optionally, `start_ms` into the program. The program must be in the
guide at that start (a 503 `guide_unavailable` while the guide is still
loading), have ended (a 409 `not_ended` while it is on: play the channel,
or start it over, below),
and be in the archive; anything else is a 404, as is a channel on a source
the caller can't see.

The ticket is a film's, not a channel's: `"live": false`, `duration_ms` the
program's length, `start_offset_ms` where it starts, and
`"programme": {...}` the program; time 0 is the program's start. It is always `remux`
or `transcode` (never `direct`), counts toward the caller's limits like a
film, and its progress is never written. Xtream addresses an archive by
the minute in the provider's time zone (`server_info.timezone`, cached for
6 hours, UTC when unknown):
`/timeshift/USER/PASS/MINUTES/YYYY-MM-DD:HH-MM/ID.ts`, read through the
relay like any stream. The server asks for the archive from the minute the
position falls in to the program's end (12 hours at most in one request),
and FFmpeg skips the seconds over. A seek past what has been written asks the provider again from the
minute sought (the relay's token pointed at the new URL), rather than
reading the archive through from the start. Each catch-up session holds
one of the source's connections, as a channel does: a source that knows
its stream limit counts live channels and catch-up programs together,
and one more is a 503 `busy`.

**In the Reeltinee engine.** With `"raw": true`, a program whose video and
chosen audio the engine plays from MPEG-TS (MPEG-2, H.264, HEVC or VC-1;
AAC, MP3, AC-3, E-AC-3 or DTS), within `raw_limit` (and low data mode's
cap), is copied, never converted: the ticket is a `remux` whose reasons
say "copied for the Reeltinee engine", and its `raw_url` (its `url` too) is an
EVENT playlist of MPEG-TS segments that keeps every segment, time 0 at
`start_offset_ms`, ending (`#EXT-X-ENDLIST`) once the archive is read
through; `probe_url` answers `?kind=streams|frame` about it as a
channel's does. It takes no conversion slot. A seek past what is written
is a new ticket at the position; a player that can't play it asks for a
new ticket without `raw`. Anything else plays as without `raw`.

**Start over.** A program that hasn't ended, on a channel with an archive,
is `"start_over": true` in the guide, in `/channels/{ref}/now` and in a
search's `now` while its start is in the archive; while it is on, it can
start over. Clients offer Start over
once it has aired 2½ minutes, by their own clock; before that, playback
refuses it with 409 `not_aired`. `POST /api/v1/playback` with `"catchup": {"start": ..., "start_over":
true}` plays it from its start (or `start_ms`) as a catch-up program that is
still airing: `duration_ms` is the whole program, and the ticket adds
`"start_over": true` and `aired_ms`, how much of it the archive holds at
the answer (the time since its start, less 90 s, as an archive is written
a little behind the channel). A player counts `aired_ms` on with its own
clock as the end of what it can play, and switches to the channel on
reaching it. A `start_ms` or a seek more than 30 s past it is a 409
`not_aired` ("play the channel"), as is a program that has only just
started; a start near the edge begins a minute short of it. The archive
is asked for only up to now (rounded up to the minute), so a run ends
where the archive did: a player that reaches that end short of `aired_ms`
seeks to where it is, and the run starts again from that minute with what
was written since (the Reeltinee engine's copy asks for a new ticket
there). Without `start_over`, a program still on stays a 409 `not_ended`,
so older players never get one that grows. Once the program has ended,
`start_over` is ignored and it is an ordinary catch-up.

### Guide

`GET /api/v1/guide?from=&to=&category=&limit=&cursor=` lists the channels
the caller can see, in channel-number order and a page at a time (`limit`
100 by default, at most 500), each with its programs overlapping the
window:

```json
{"from": "2026-11-06T09:00:00Z", "to": "2026-11-06T16:00:00Z",
 "channels": [{"channel": {"ref": "...", "kind": "channel", "title": "BBC One", "number": 1, "source": {...}},
               "programmes": [{"start": "...", "stop": "...", "title": "...", "subtitle": "...",
                               "description": "...", "categories": ["News"], "catchup": true,
                               "image": "/api/v1/images/...", "backdrop": "/api/v1/images/..."}]}],
 "next": "<cursor>", "incomplete": true}
```

`from` and `to` are RFC 3339 or Unix seconds; the default window is an hour
ago to six hours ahead, one given alone makes a 7-hour window, and a window
of more than 24 hours, an empty one, or one reaching past 7 days back or
ahead is a 400. `category` is a channel category ref (one of a source the
caller can't see gives no channels). `subtitle`, `description`,
`categories`, `catchup`, `start_over`, `next` and `incomplete` are left out
when empty. `catchup` marks a program that can be played from the channel's
archive, and `start_over` one that can be played from its start while it
is on (see Catch-up). `image` and `backdrop` are the program's artwork (see
Program artwork), left out when there is none.
`GET /api/v1/channels/{ref}/now` is one channel's
`{"channel": {...}, "now": {programme} | null, "next": {programme} | null}`, with `incomplete` too; a
ref that isn't a channel, or is on a source the caller can't see, is a 404.
`GET /api/v1/channels/now?refs=a,b,c` is several channels' at once (Home's
live cards): `{"channels": {"<ref as asked>": {now and next as above}}}`, each
source's guide read once. A ref that isn't a channel the caller can see is
left out; more than 100 refs is a 400.

`GET /api/v1/search?q=&kinds=&limit=` (`{"items": [...]}`, `limit` 20 by
default, at most 100) finds live channels as well as films and series: by
title, as everything else, and, unless `kinds` leaves out `channel`, the
caller's channels numbered `q` (when it is a number such as `101` or
`4.1`; listed first) and those whose program on now has every word of
`q` as a word prefix of its title (listed after the title matches). Each
item appears once and the list is cut to `limit`. A channel found has what's
on now as `"now": {programme}` (left out when the guide has nothing).
`"more": ["channel", ...]` lists the kinds asked for that have results
beyond those listed: asked for alone with a higher `limit`, they find more
(left out when none has). `limit` is shared by the kinds, so a full list
alone doesn't say which have more: each kind on a full list is searched again
alone for one more than it has (one kind alone is asked for one more than
`limit`). Only the sources the caller can see are searched, as for the guide. Search reads
guides only as cached and never waits for a fetch, so just after a start
(or a new source) matches by what's on, and `now`, appear once that
source's guide has loaded.

Unless `kinds` leaves out both `movie` and `series`, a media server that
searches live (Jellyfin, Emby) is also asked, as the caller's account, with
the server's own search (`/Items?searchTerm=…&Recursive=true`), which is
where plugins such as Gelato add titles no library holds; so is AIOStreams,
through its catalogs that search. Those results
come after the index's, in source order and up to `limit`; one the list
already has, or that the index holds at all for the caller (a copy it hides
as a duplicate, say), or that has the TMDB, IMDb or TVDB ID of a film or
series the caller can see in the index (Gelato's stand-in for a film the
library holds; IDs match as dedup does, on the first of the three both
have), or the kind, title and year of one (normalized as dedup's title
fallback is: a streaming catalog may know a film by another TMDB record than
the library's copy; a year is required on both sides, so a title alone
never matches), is left out, as are episodes and the stand-ins the server marks
`LocationType` Remote (their IDs are ephemeral and the server itself answers
404 for them). Of the sources' results that share a kind and title and year,
or a kind and a provider ID, with an earlier result (the index's or another
source's), only the first is kept. Every result has `owned`, as in "More
like this": true for one from the caller's media libraries (Jellyfin, Emby,
Plex), false for one only streamed or from IPTV. Each source gets 2.5
seconds, all at once and beside the index's search, so a slow source never
holds the index's results back. A source that hasn't answered by then goes on
searching for up to 20 seconds, and the answer says `"incomplete": true`; the
same search asked again (same words, kinds and limit, as the same account)
joins it, or for 2 minutes after it finished gets its results at once. The
web app asks again three times, 3 seconds apart, and says "Still
searching…" meanwhile (a cold AIOStreams catalog search can take longer). A source that answers with some of its results missing
(one AIOStreams catalog failed while another answered) also makes the answer
`"incomplete": true`, and isn't kept, so asking again asks it again. A
result found only there opens (`GET /api/v1/items/{ref}`, read from the
server) and plays like any other.

Programs come from each source's guide (HDHomeRun's `guide_url`,
Xtream's `xmltv.php`, M3U's `epg_url` or the guide its playlist names),
matched to channels by EPG ID. A guide can be tens
of megabytes of XMLTV, so it is never read per request: each source's (or,
for a per-user source, each account's) guide is fetched once for 7 days
back to 7 days ahead, indexed in memory, and refetched in the background
every 15 minutes while requests keep using the old copy (only this copy is
kept: Xtream's export is parsed per fetch). A guide is bounded whatever a
source sends: at most 256 MiB of XMLTV (uncompressed), programs outside
the 7 days either side dropped as it is parsed, at most 100,000 programs,
descriptions cut to 2 KB, and at most 200 programs per channel in a
response. A request waits at most 20 seconds for a source's first fetch;
past that, or while a guide can't be read (retried after a minute, then
after twice as long with each failure in a row, up to 30 minutes), the
response says `"incomplete": true` and has what is cached.

Guides are read as providers write them rather than as strict XML: a bare
`&` (as in `A&E`) or an HTML entity such as `&eacute;` is text, and a guide
in UTF-8, Latin-1 (ISO-8859-1) or Windows-1252 is read; any other declared
encoding fails the fetch.

#### Program artwork

A program's `image` (a poster or the guide's own picture) and `backdrop`
(wide art) come from the first of:

1. The guide's `<icon src="…"/>`, as `image` (no `backdrop`). A relative
   `src`, as some guide generators (Teamarr) write, is resolved against
   the guide's URL, without that URL's user, query or fragment (an Xtream
   export's credentials); one that isn't http(s) afterwards, or carries a
   user, is dropped.
2. A film or series in the index the caller can see whose title matches
   the program's exactly once both are normalized: case, punctuation,
   apostrophes, spaces, a leading "The", an `XX -` prefix and a trailing
   `(YYYY)` aside. Its poster is `image` and its backdrop, read from its
   source, `backdrop`. When the guide gives a year (`<date>`) the film or
   series must have the same one. A program the guide marks as an episode
   (an `<episode-num>` or `<sub-title>`) matches only a series, by title,
   and its date isn't compared (it is the episode's). Nothing fuzzier is
   tried. A program with a category containing the word news, sport, sports
   or weather, or a title containing the word news, live, sportscenter or
   weather, is never matched.
3. Nothing: the client shows the channel's `image`.

Matching never slows a request: the index's films and series are read
into memory in the background (every 15 minutes) and matched there, each
normalized title's result (no match included) cached for 6 hours (at most
20,000 titles; the cache is emptied when the titles are read again), and a
backdrop is read from the item's source in the background (two at a time,
kept 6 hours, retried after 10 minutes on a failure) and appears in a later
answer. Just after a start programs have only guide icons until the first
read is done. Every URL goes through `/api/v1/images` under the source
that named it, never raw. AIOStreams, which keeps no index, isn't asked.
The same artwork is on `GET /api/v1/channels/{ref}/now`, a search's `now`
and a catch-up ticket's `programme`.

### Dialog search

`GET /api/v1/search/dialogue?q=&limit=` (`{"hits": [...]}`, `limit` 20 by
default and at most) finds lines spoken in the films and episodes the caller
may see. `q` is the line as remembered, 3 to 200 characters, 2 of them
letters (a 400 otherwise); a line matches when it holds every word of `q`
(runs of letters and digits, so "that's" is "that" and "s"), whole, without
regard to case or accents, and lines holding them as one phrase, in order,
come first (`"phrase": true`), each group best first by the full text
index's rank. A hit is `{item, start_ms, end_ms, line, before, after,
phrase}`: `item` the film or episode as other lists give it (an episode
with `series`, `series_title`, `season` and `number`), `line` the line
without markup and `before` and `after` those either side of it. The same
line of the same title in two sources is listed once. Who finds what is
decided as for `GET /api/v1/search`: only the caller's sources and views,
and a kids profile's age limit by the film's rating or, for an episode, its
series'. Searches share a per-user limit like search's (429
`rate_limited`).

The lines come from an index the leading server builds with
`REELTINEE_DIALOGUE_SEARCH` on (the default). It walks the films and series
of every library source whose server converts subtitles (Jellyfin; Emby's
subtitle routes differ and Plex has none), newest first, listing each
series' episodes, and reads one text subtitle of each film and episode as
WebVTT: English, else the title's original language, else the one the
server marks default, else the first; never a forced track, and never a
picture subtitle (PGS, VobSub, DVB), which holds no words. An external file
beats an embedded track of the same language, as Jellyfin reads it without
opening the video; for an embedded one Jellyfin extracts the track from the
file once (and keeps it). Markup, sound descriptions (`[door slams]`),
music notes and speaker dashes are taken out and quotes made straight. A
title whose media the server streams from elsewhere (a `.strm` file, a
plugin's item such as Gelato's, an `Http` media source) is never asked
about, as Jellyfin would read the whole stream to find a subtitle in it.

Every request is made as a viewer: a shared source's own account, and for a
per-user source the first mapped account whose view holds the title. The
indexer asks about one title every 3 seconds (two or three requests: the
item, then its subtitle) and lists one series' episodes every 2 seconds
while it walks a source, so a first pass over a library of 10,000 episodes
takes about 9 hours. After a pass it rests 6 hours, then walks the catalog
again, reading only titles that are new or changed (added again, retitled,
renumbered, streamed or no longer), and retrying a failed read after a
day; titles gone from the catalog are forgotten. It logs its progress at
Info every 100 titles read. `GET /api/v1/admin/server`'s `dialogue_search`
says whether it is on and counts `titles` (with lines), `lines` and `seen`
(every title looked at, those without a usable subtitle included). A
film has 1,000 to 2,000 lines; with their full text index they take about
0.1 MB per 1,000 lines on SQLite and 0.3 MB on Postgres, so a library of
500 films and 10,000 episodes (about 5 million lines) adds about 0.5 GB to
SQLite's file, 1.5 GB on Postgres. A search answers in a few to 25
milliseconds on 225,000 lines.

### Describe it

With `REELTINEE_ANTHROPIC_API_KEY` (or `_FILE`), Search gets a "Describe it"
mode: a member types what they remember ("the episode where they go to the
beach", "that space film with the robot", a line from it) and
`POST /api/v1/assistant` answers with a short reply and actions their app
offers: play a film or episode, from the moment a line is spoken when one was
found, or open a title's page. `GET /api/v1/server` lists the `assistant`
capability while it is on. The server never starts playback itself.

The server runs a small tool loop on Anthropic's Messages API with Claude
Haiku 5.5 at low effort: the model searches the library by title, lists a
series' episodes with their overviews, reads a title's details and, with
dialog search on, searches lines, then replies. Its tools read the library
through the same routes as the member's own app, as that member, so their
groups and their profile's limits decide what it can find: a kids profile
never finds, or is offered, a title it couldn't browse. Only items its tools
returned can be actions. The system prompt and tools are prompt-cached.

Spending has a hard monthly cap (`REELTINEE_ASSISTANT_MONTHLY_CAP_USD`, 15 by
default and at most). Each response's token usage (input, output, cache reads
and writes) is priced at Haiku's rates, constants in the code, and added to
the month's total in the database (`assistant_spend`, one row per UTC month,
shared by the servers on a database). Before each model call, the call's
worst case (its prompt at two bytes a token, billed as cache writes, plus its
full output allowance) is set aside in the same row by one conditional
update, so members asking at once can't pass the cap together; once a month's
spending and what is set aside would pass it, the member's answer is "The
assistant is resting until next month." and no model is asked. A call cut off
by the network counts its worst case. Calls are never retried, so none is
billed twice. `GET /api/v1/admin/server`'s `assistant` shows the month's
spending, the cap and the calls, as the web admin's Server page does.

Each member (login) may ask 20 times an hour and 100 times a day, counted in
the server's memory (a restart starts the counts afresh; the cap still
holds). A request makes at most 6 model calls of at most 1,024 output tokens
each, takes text of at most 500 characters and ends after 30 seconds. A
follow-up sends the earlier answer's `conversation` id: the server keeps a
conversation in memory for 10 minutes after its last use, up to 5 turns and
256 conversations, and only for the member and profile who began it.

### Sports

The Sports page (`GET /api/v1/sports`) lists the games on a person's own
channels, found in the guide: a program whose title or episode title names
two teams ("NFL Football" / "Chicago Bears at Green Bay Packers", "NBA:
Lakers vs. Celtics", "Arsenal v Chelsea"), with a sport from its words or
categories. Programs about a game rather than the game (highlights,
pregame, replays, talk shows) are left out. The channels that show the same
two teams within three hours of each other are one game, sharpest picture
first, and the channels a person hid are left out. It needs no outside
service.

Scores are off by default. An admin can turn on a scores source in
Settings > Server (`PUT /api/v1/admin/settings/sports`): today that is
ESPN's public scoreboards, free and with no key or account, but unofficial
and undocumented, so they can change or stop without notice. Pick the
leagues to read (NFL, college football, NBA, NHL, MLB, MLS, the Premier
League and the Champions League unless chosen otherwise). Each league's
scoreboard is read at most every 30 seconds while one of its games is on
and every 5 minutes otherwise, and only while someone has the Sports page
or the "Games on now" Home row open. A game the source knows gets its score,
clock and up to four quick stats (`GET /api/v1/sports/stats`, cached 30
seconds); the others still show, from the guide. The server needs to reach
`site.api.espn.com` for scores. No paid source is offered.

Each person's followed teams (`sports_teams`) and no-spoiler switch
(`sports_hide_scores`, which has clients hide scores, stats and final
results) are preferences, the same on every device.

### DVR

Reeltinee records from the guide through a source's recorder: Reeltinee's own
(see [Reeltinee's recorder](#reeltinees-recorder), with `REELTINEE_DVR_STORAGE`
set) or [Dispatcharr](https://github.com/Dispatcharr/Dispatcharr)'s DVR.
Reeltinee drives Dispatcharr's through its REST API (`/api/channels/recordings/`,
`series-rules/`, `recordings/<id>/file/`, `recordings/<id>/stop/`,
`recordings/<id>/comskip/`). The
interface is `source.Recorder` in `internal/source/record.go`, so other
recorders can be added later.

**Setup.** An Xtream or M3U source records once its config has a
`dvr_api_key`, a Dispatcharr API key. Keep it in your secret store; it is write-only here, like a password. Dispatcharr wants it in
an `X-API-Key` header. It must belong to a Dispatcharr admin, or to a user
with DVR access "manage", who can see the channels.

`dvr_url` is Dispatcharr's base URL. When blank, the source's own origin is
used, which suits an Xtream or M3U source that *is* Dispatcharr's output.
If that host is private, the source's `allow_hosts` must name it.

Channels map to Dispatcharr's:
- An Xtream `stream_id` is the Dispatcharr channel ID.
- An M3U channel maps through its stream URL: `/proxy/ts/stream/<uuid>`,
  looked up in `channels/summary/`, or `/live/<user>/<pass>/<id>`.

A channel of any other provider can't be recorded (409 `not_recordable`).

**Settings.** Each is a `REELTINEE_DVR_*` environment variable (see Settings),
and an admin can override it under Settings, DVR:
- `GET`/`PUT /api/v1/admin/settings/dvr` works like the playback settings.
  The body names keys, and `null` resets a key to the environment's value.
  The answer is `{settings, defaults, overridden, active, recorders,
  recordings, bytes}`.
- With `record` = `per_user`, `GET /api/v1/admin/dvr/users` and
  `PUT /api/v1/admin/dvr/users/{id}` (`{"may_record": bool}`) say who may
  record.

Clients read only `GET /api/v1/dvr`: `{enabled, can_record, series,
visibility, choose_visibility, padding_before_min, padding_after_min,
retention_days, quota_recordings, scheduled, stop}`.

| Key | Env | Default | |
|---|---|---|---|
| `enabled` | `REELTINEE_DVR_ENABLED` | `true` | on/off. Nothing records until a source has a `dvr_api_key` or `REELTINEE_DVR_STORAGE` is set. While off, Reeltinee leaves the recorders alone: nothing syncs and nothing expires |
| `record` | `REELTINEE_DVR_RECORD` | `everyone` | `everyone`, `admins` or `per_user`. Admins always may |
| `visibility` | `REELTINEE_DVR_VISIBILITY` | `shared` | `shared` (everyone who can see the channel's source), `private` (the recorder's owner and admins) or `per_recording` (each recording's `shared`, true unless it says otherwise) |
| `retention_days` | `REELTINEE_DVR_RETENTION_DAYS` | `14` | delete a finished recording this many days after it finished; `0` keeps it |
| `retention_gb` | `REELTINEE_DVR_RETENTION_GB` | `0` | while finished recordings take more than this many GB, delete the oldest airings first; `0` is no cap. It applies on top of `retention_days` |
| `series` | `REELTINEE_DVR_SERIES` | `true` | allow series rules; `false` allows single airings only |
| `padding_before_min`, `padding_after_min` | `REELTINEE_DVR_PADDING_BEFORE`, `_AFTER` | `1`, `2` | minutes of padding; a recording can override them |
| `commercial_skip` | `REELTINEE_DVR_COMMERCIAL_SKIP` | `off` | `off` or `recorder` (see below) |
| `max_concurrent` | `REELTINEE_DVR_MAX_CONCURRENT` | `0` | recordings that may overlap on one source. `0` means the source's stream limit minus one (kept for live TV), or no limit if the source has none |
| `quota_recordings`, `quota_gb` | `REELTINEE_DVR_QUOTA_RECORDINGS`, `_GB` | `0`, `0` | per-user caps on upcoming recordings and on GB used; `0` is none. Admins have none |

**API** (signed in):

- `POST /api/v1/recordings` with `{"channel": "<channel ref>", "start": "<the
  program's start, as the guide gives it>"}`. Optional fields:
  `padding_before_min`, `padding_after_min`, `shared`, `series` (`"all"` or
  `"new"`) and `keep_last` (with `series`: keep only the newest N finished
  episodes in place of `retention_days`).
  - The answer is `{recording | series, warnings}`: 201, or 200 when that
    airing or rule already exists.
  - `warnings` carries `overlap` when other recordings on the source overlap
    this one. Each holds one of the provider's connections.
  - Errors are 409 unless marked otherwise:
    - `dvr_disabled`
    - `record_forbidden` (403), `series_forbidden` (403)
    - `not_recordable`
    - `programme_not_found` (404)
    - `programme_ended`
    - `quota_exceeded`
    - `recording_conflict`: more overlapping recordings than `max_concurrent`
    - `recorder_refused`: carries Dispatcharr's reason
    - `source_unavailable` (502)
- `GET /api/v1/recordings?state=scheduled|finished|all` lists the recordings
  the caller can see. Upcoming ones come first, soonest first, then finished
  ones, newest first. A list older than 20 seconds syncs with the recorders
  first; `stored=1` answers from what the server has now instead (the
  players' quick look for a recording under way). Each is a `Recording`:
  - `id`, `item`: the ref to play, once finished
  - `channel`, `channel_name`, `channel_image`, `source`
  - `title`, `subtitle`, `description`
  - `programme_start`, `programme_stop`, `start`, `stop` (padded)
  - `state`: `scheduled`, `recording`, `completed`, `stopped`,
    `interrupted` or `failed`
  - `shared`, `owner`, `mine`, `can_delete`, `bytes`, `series`
  - `finished_at`, `expires_at`
  - `overlaps`, `conflict`
  - `position_ms`, `duration_ms`, `played`

  `GET /api/v1/recordings/{id}` is one recording.
  `DELETE /api/v1/recordings/{id}` cancels, stops or deletes it, file
  included. Only its owner or an admin may delete; anyone else gets 403.
- `POST /api/v1/recordings/{id}/stop` ends a recording in progress and keeps
  what was recorded: it becomes `stopped` (`failed` if nothing was) and
  plays like a finished recording. Who may delete it may stop it. 409
  `not_recording` when it isn't in progress, `stop_unsupported` when its
  recorder can't stop early. Dispatcharr's DVR stops through its own
  `recordings/<id>/stop/`; Reeltinee's recorder finishes its playlist with
  what it has (a recording run by another server sharing the database stops
  there within moments). `GET /api/v1/dvr` says `stop: true`; clients
  without it offer only Delete.
- `GET /api/v1/recording-series` lists the series rules.
  `DELETE /api/v1/recording-series/{id}` removes a rule and cancels
  its upcoming airings. Finished ones stay. With Reeltinee's recorder,
  canceling an individual airing skips it on future syncs without removing
  the rule.
- In the guide, `GuideChannel` and `NowNext` gain `recordable`. A program
  gains `recording: {id, state, series}`, with state `series` for an airing
  a rule will record that Dispatcharr hasn't scheduled yet.
- Home gains a `recordings` row after `continue_watching`: finished
  recordings, newest first, as items of kind `recording`.
- A finished recording's `item` ref is (source, `rec:<Dispatcharr id>`).
  `GET /api/v1/items/{ref}` describes it. `POST /api/v1/playback` plays it
  like a film: probe, then direct play or conversion, with resume points kept
  in Reeltinee's watch state. Reeltinee reads Dispatcharr's `file/`, MKV with range
  requests, with the key in a header, so devices never see it.

**Ownership.** Dispatcharr's DVR has a single owner. Reeltinee keeps, per
recording, who asked for it and whether it is shared (tables `recordings`,
`recording_series`, `dvr_recorders`, migration `0011_dvr.sql`). Reeltinee lists,
plays and deletes only recordings it scheduled itself, or that its own series
rules made. Reeltinee adopts a recording made by one of its rules when it matches
the rule's source, channel and title (not the guide ID, which Dispatcharr's
output may send differently). A recording made in Dispatcharr's own
UI is left alone, retention included.

**Sync and retention: Reeltinee deletes, not Dispatcharr.** Dispatcharr has no
retention of any kind: its DVR settings are paths, offsets and comskip,
nothing that deletes. Only Reeltinee knows the per-user, per-series and size rules.

The server syncs with every recorder each minute, and at once after a
settings change. A list syncs first when the last sync is more than 20 s old.
Each sync:
1. Updates state and size.
2. Adopts series recordings.
3. Forgets recordings deleted in Dispatcharr.
4. Applies retention:
   - failed recordings go a day after they ended;
   - a series with `keep_last` keeps its newest N finished episodes;
   - other recordings go `retention_days` after `finished_at`;
   - then the GB cap applies.

This runs in the server, so it doesn't depend on any client being open.
`finished_at` is when Reeltinee first saw the recording end, capped at its stop
time. Dispatcharr's own `ended_at` is a local time with no zone, so Reeltinee
can't use it.

An expired recording is deleted in Dispatcharr first, and forgotten in Reeltinee
only once that worked (or Dispatcharr no longer has it). A Dispatcharr that is
down is retried at the next sync, so no file is left that nobody can see.

**Where Dispatcharr falls short of these settings, and what Reeltinee does instead:**
- *Commercial skip as skippable segments* isn't possible. With Comskip in
  "mark" mode, Dispatcharr writes the commercial times only to an EDL file
  next to the recording, never through its API. So `commercial_skip` =
  `recorder` asks Dispatcharr to run Comskip once a recording completes, and
  Comskip cuts the commercials or only marks them, as Dispatcharr is set up.
  Reeltinee shows no skip markers.
- *Padding.* Dispatcharr adds its own pre/post offsets (Settings, DVR;
  default 0) on top of Reeltinee's padding. A series rule's airings get only
  Dispatcharr's offsets, so set those to taste (for example 1 and 2 minutes).
- *Series rules* match Dispatcharr's guide by EPG channel and exact title,
  with "new only" as Dispatcharr judges it. A rule is sent with the `tvg_id`
  of the EPG data Dispatcharr maps the channel to (`channels/<id>/`, then
  `/api/epg/epgdata/<id>/`), which Dispatcharr can resolve; the source's own
  guide ID only when the channel has none. Reeltinee keeps each rule on its
  channel (the source's own ID for it), not on the channel's guide ID, which
  a source can change under the same channel: Dispatcharr's Xtream output
  sends the channel's number as the guide ID. The guide marks an airing a
  rule will record (same channel, exact title) once the airing is in
  Reeltinee's guide.
- *Retention and quotas* are Reeltinee's alone (see above). A recording someone
  makes in Dispatcharr's UI counts toward neither.
- *Conflicts.* Dispatcharr doesn't check connection limits, so Reeltinee refuses
  more than `max_concurrent` overlapping recordings per source. Reeltinee always
  warns of overlaps, but can't see live viewers' connections ahead of time.

Plex is untested with the DVR; it isn't a recorder in any case.

#### Reeltinee's recorder

With `REELTINEE_DVR_STORAGE` set to `s3` or `filesystem`, Reeltinee records
itself (`internal/recorder`), and every Xtream, M3U and HDHomeRun source can
record, with or without a `dvr_api_key`:

- **Recording.** At its start, a recording opens the channel as a viewer
  does (through the source, so a Dispatcharr source holds one provider
  connection, shared with anyone watching that channel) and FFmpeg copies its
  video and audio, unconverted, into 6-second MPEG-TS HLS segments. FFmpeg
  writes them over HTTP to Reeltinee on a loopback port, and each is uploaded
  to the storage as soon as it is finished: `<prefix><recording id>/`, with
  `index.m3u8` beside the segments. Nothing is written to local disk with
  `s3`. If the stream breaks off, it is opened again every 5 seconds until
  the recording's stop time; the next segment starts with a discontinuity,
  and the recording ends `interrupted`. A server restart mid-recording
  resumes it.
- **Watching.** A recording plays while it records, as soon as its first
  segment is stored: its `item` is set from then on, and its playlist grows
  (an HLS EVENT playlist) until it ends. Where the device plays the recording
  as it is (the usual H.264 and AAC), the ticket's playlist is served by
  Reeltinee, but every segment in it is read from the storage: with `s3`, a
  presigned URL (good for the ticket's media URL lifetime, at most 12 hours),
  so the media comes straight from the bucket and never through the server's
  uplink. With `filesystem`, signed URLs of Reeltinee's. A device that needs a
  conversion is served the usual way, through FFmpeg, once the recording has
  finished (409 `recording_in_progress` until then).
- **The bucket** needs a CORS rule letting the web app's origin `GET` and
  `HEAD` (headers `Range`, `Origin`; exposing `Content-Length`,
  `Content-Range`, `ETag`), since browsers read segments from it directly;
  and devices must reach its host. A lifecycle rule expiring the prefix some
  days after `retention_days` is a good backstop: Reeltinee deletes first.
- **Retention, quotas and conflicts** are the DVR's settings, as above;
  Reeltinee deletes a recording's objects when it expires or is deleted.
  A source that still has recordings Reeltinee made, or one in progress, can't
  be removed: delete them first, or turn the source off to keep them. Removing
  it cancels its scheduled recordings.
- **Series rules** are Reeltinee's own: each sync schedules a rule's airings
  in the next 24 hours from the guide (the rule's channel, at the guide ID it
  has now, and the exact title), with the DVR's padding. A renumber in
  Dispatcharr, which changes the channel's guide ID, doesn't stop a rule. A
  rule whose channel the source no longer has, or whose channel has no
  guide, is kept and schedules nothing; the Series list says so (`problem`
  on `GET /api/v1/recording-series`) and the server logs it once. The guide marks no airing as new, so "new" skips an
  episode, by its subtitle, that the rule has already recorded; an airing
  with no subtitle is recorded.
- **Moving from Dispatcharr.** A source that has a `dvr_api_key` keeps
  Dispatcharr for the recordings it already holds: they sync, play and
  expire as before, while new recordings go to Reeltinee's recorder. Each
  series rule is removed from Dispatcharr once
  (`recording_series.moved_at`), so its airings are recorded once. The key
  can be removed once Dispatcharr's recordings are gone.
- Commercial skip is Dispatcharr's only; Reeltinee's recordings have none.

### Offline downloads

Members save films and episodes from their own library to watch without a
connection in the iPhone and iPad app ("Save for offline"). Reeltinee
supplies no content: only a film or episode of a Jellyfin or Emby source
whose media is a file the library holds can be saved, and the server
refuses everything else, not only the app: live TV, catch-up, recordings,
Xtream and M3U films, AIOStreams, a library's streamed titles (STRM files,
Gelato's, Discover's) and trailers. Item detail and episode lists mark the
titles that may be saved (`downloadable`).

- `POST /api/v1/downloads` (`{"item": ref, "height": 720 or 1080}`) queues
  a copy; `GET /api/v1/downloads` lists the caller's, with `enabled` (the
  server's switch) and `allowed` (theirs). The leading server makes one
  copy at a time: it opens the member's own view of the title (their access
  is checked again), probes it, and FFmpeg writes H.264 and stereo AAC in
  fragmented-MP4 HLS, at most the height asked for and 3 Mb/s (720p) or
  6 Mb/s (1080p), copying what already fits, with the playback encoder
  (NVENC and GPU tone mapping where the server has them). Subtitles aren't
  carried. Each segment goes to storage as FFmpeg finishes it, and
  `progress` is the share of the copy uploaded. FFmpeg waits while 30
  finished segments wait to upload, so a GPU that converts faster than the
  server uploads doesn't fill the scratch disk. A copy whose conversion
  writes nothing and whose uploads don't move for 5 minutes, or whose
  segment upload takes over 2 minutes, fails that try; after three tries it
  is `failed`, with `error`.
- A copy that converts the video takes one of `REELTINEE_MAX_TRANSCODES`'
  slots, and gives it back to any play that needs it: the copy starts over
  once a slot is free.
- A ready download has `playlist_url`, a signed HLS playlist (24 hours;
  its files are signed URLs, or presigned ones on S3) that the app
  downloads into its own sandbox: no Files export, no share sheet. The
  server deletes its copy `keep_days` after it is ready.
- The device's copy plays until `expires_at`, 30 days after it was saved
  or last synced. `POST /api/v1/downloads/sync` (the IDs the device holds,
  and where the member got to in each offline) renews each one, or answers
  it revoked: `downloads_off`, `not_allowed`, `gone` (deleted) or
  `unavailable` (the member no longer sees the title); the app deletes those.
  A position watched offline is saved unless the title was played since.
  Send `watched_at` for each play. Retry the positions whose IDs appear
  in `pending` on the next sync. License renewal is independent.
  Signing out deletes every copy on the device.
- Admins set the switch, the best quality and `keep_days` under Settings,
  Downloads (`GET`/`PUT /api/v1/admin/settings/downloads`), and turn a member
  off there (`PUT /api/v1/admin/downloads/users/{id}`,
  `{"may_download": false}`). Turning downloads off takes every copy off
  every device at its next sync, with no app release.

### Send Log

A member's app sends its setup and recent log to their own server from
Settings, About, Send Log, so an admin can see what went wrong on a device
without screenshots. Nothing is sent unless the member taps it, and only to
this server.

- `POST /api/v1/diagnostics/logs` (signed in): `{"platform": "web" | "ios" |
  "tvos" | "android", "device", "app_version", "note", "log"}`. `log` is text,
  at most 512 KiB (`413 too_large` past it); `note` is what the member says
  happened. The answer (`201`) has the log's `id`, a short `code` such as
  `K7QM-4ZTX` that the app shows for the member to quote, and `expires_at`.
  A member sends 3 at once, then one every 10 minutes (`429 rate_limited`
  with `Retry-After`), and only their newest 20 are kept.
- The app takes out tokens, signed URLs' queries, passwords, `Authorization`
  and `Cookie` headers, credentials in URLs and Xtream paths before it sends
  (the web's `web/src/lib/sendLog.ts`). The server takes out what still looks
  like one as it stores the log.
- Each log is deleted after `REELTINEE_LOG_KEEP_DAYS` (14 by default), and
  with its member.
- Admins see the logs under Settings, About, Sent logs:
  `GET /api/v1/admin/diagnostics/logs` (newest first, without the text;
  `?code=` or `?user=` to narrow), `GET /api/v1/admin/diagnostics/logs/{id}`
  (with `body`), `GET /api/v1/admin/diagnostics/logs/{id}/download` (a text
  file) and `DELETE /api/v1/admin/diagnostics/logs/{id}`. `{id}` is the log's
  ID or its code, typed in any case, with or without the dash.

## Agents

Assistants (AI agents) use Reeltinee as one person each, over
MCP. Agents are **off by default**: an admin turns them on
under Settings, Agents (`PUT /api/v1/admin/settings/agents` with
`{"enabled": true}`, `false`, or `null` for the environment's default; `GET`
shows `{enabled, default, overridden}`). The environment's default is
`REELTINEE_AGENTS`; without it, agents are on only when the environment
provisions a token (`REELTINEE_AGENT_TOKEN_<NAME>`). While off, the endpoint
answers 404 `agents_off` to every token; tokens can still be listed, made and
revoked. A token is bound to one user and **acts as them** through the library's
own routes: their groups decide what it sees, the DVR's settings and their
quota decide what it may record, and a refusal reaches the agent in the
library's words (`record_forbidden`, `quota_exceeded`, ...). An agent is never
an admin, even for an admin's account (admin routes answer 403), and it has
no session: a disabled user, or one the OIDC provider no longer admits (the same
15-minute re-check as a session), stops their agent at once.

- **Endpoint:** `POST /api/v1/agent/mcp` with `Authorization: Bearer kag_...`,
  MCP's Streamable HTTP answered as plain JSON (no stream, no session id;
  `GET` is 405). Versions 2025-06-18, 2025-03-26 and 2024-11-05; batches;
  notifications get 202. A request carrying an `Origin` is refused, so no web
  page can drive it. Each token has its own JSON-RPC messages a minute (a batch counts each, at most 20; 60 unless an
  admin changes it), 429 with `Retry-After` past it.
- **Tools:** `whats_on` (each channel's program now, its ref and whether
  the user may record it), `guide` (a window of up to 48 hours, by channel and
  title, cut at 80 programs), `search`, `continue_watching` (with up next),
  `my_list` (the user's Favorites, until an MDBList "My list" row
  exists), `add_to_my_list`, `remove_from_my_list`, `dvr`, `recordings`, and,
  for a token that may record, `record` (one airing, or `series` all or new),
  `cancel_recording` and `cancel_series`. `cancel_recording` cancels only
  a recording that hasn't started: it deletes through
  `DELETE /api/v1/recordings/{id}?only=scheduled`, which asks the recorder
  first and refuses (409 `recording_started`) unless it still has the airing
  scheduled more than two minutes out. Stopping a recording under way
  (`POST /api/v1/recordings/{id}/stop`, which keeps it) or deleting it stays
  the person's own decision, in their app.
- **Tokens:** from the environment (`REELTINEE_AGENT_TOKEN_<NAME>` with
  `REELTINEE_AGENT_USER_<NAME>`, see [Settings](#settings)), or made by an admin
  under Settings, Agents (`POST /api/v1/admin/agents`, the token shown once).
  Revoke works at once, for either; a revoked environment token stays revoked
  until the environment carries a new one, and one that leaves the
  environment is revoked at the next start. Stored as `agent_tokens`
  (migration 12).

## Delegates

A delegate is a trusted front end that has already verified who a person is
and asks Reeltinee a few things **on that person's behalf**, naming them per
call by the email the OIDC provider verified for them (for example a search
page behind a private proxy that stamps the signed-in person's email). A delegate can do only this:

| Method and path | What |
|---|---|
| `GET /api/v1/delegate/live?q=<words>&limit=<1-20, default 5>` | The member's own channels on now whose name or current program matches `q` (every word but filler such as watch, live, tv, game, vs), program matches first: `{"channels": [{"title", "number", "now": {"start", "stop", "title", "subtitle"}, "watch_url"}]}`. `watch_url` plays the channel live in the web app, where the person signs in as usual. |
| `GET /api/v1/delegate/request/{movie\|tv}/{tmdb}` | Where the title stands at Seerr for the member: Keep's `{"state", "release"}`. |
| `POST /api/v1/delegate/request/{movie\|tv}/{tmdb}` | Requests it through Seerr as the member's own Seerr user, within their quota (seerr builds only; 404 elsewhere). |

- **Where:** only at the hosts `REELTINEE_DELEGATE_HOSTS` lists (the same
  forms as `REELTINEE_PASSWORD_LOGIN_HOSTS`, `private` included; only the
  connection's own `Host`, never `X-Forwarded-Host`). At any other host, such
  as a public edge that always sends the public name, the routes are 404,
  token or not. Empty (the default) answers nowhere.
- **Call:** `Authorization: Bearer kdg_...` and `X-Reeltinee-Member-Email`
  (exactly one header, one address, any case). A request with an `Origin` is
  refused. Answers are `Cache-Control: no-store`. 120 requests a
  minute per delegate, then 429 with `Retry-After`.
- **Who the member is.** The email is matched only against
  `identities.email` (migration 13): the provider's email claim, lower-cased,
  recorded at each sign-in and 15-minute re-check only while the provider
  says it is verified, and held by one identity at a time (the latest one the
  provider vouched for takes it). `users.email`, which a user may edit, is
  never used. No match, or more than one user, is 403 `not_a_member`. The
  member is then acted for exactly as an agent token's user is: enabled, still
  admitted by the provider, never an admin (403 `member_cannot_act`
  otherwise). A member who hasn't signed in or been re-checked since this
  release has no recorded email yet.
- **Nothing else:** no lists, history, recordings, settings or deletes. Logs
  name the delegate, the action and the user ID, never the email.
- **Tokens:** only from the environment, `REELTINEE_DELEGATE_TOKEN_<NAME>`
  (`kdg_` and 43 base64url characters); removing one revokes it at the next
  start. Delegates follow the agents setting: with agents off they get 404
  `agents_off`.
- **Trust.** Reeltinee believes the delegate about who the person is, so a
  delegate token must go only to a front end that verifies identity itself
  and that nothing else can reach with a forged one.

## Source kinds

`GET /api/v1/admin/source-kinds` is `{"kinds": [...]}`. What each kind
gives:

| Kind | Read as | Channels | Guide | Catch-up | Films and series | Versions | Skip segments | Progress and favorites |
|---|---|---|---|---|---|---|---|---|
| `hdhr` | one account for everyone | yes | with `guide_url` | no | no | no | no | Reeltinee's |
| `xtream` | one account for everyone | yes | yes | yes | yes | no | no | Reeltinee's |
| `m3u` | one account for everyone | yes | with a guide URL | channels with `catchup` | no | no | no | Reeltinee's |
| `jellyfin`, `emby` | each user's own account | no | no | no | yes | yes | yes | the server's |
| `plex` | the owner's account for everyone | no | no | no | yes | yes | intro, credits | Reeltinee's |
| `aiostreams` | one account for everyone | no | no | no | searched and on Home, not indexed | no | no | Reeltinee's |

Jellyfin, Emby and AIOStreams are also searched live (see Guide), and only Jellyfin and Emby give an
item's original language (see Versions). A shared source's resume points,
played marks and favorites live in Reeltinee's own watch state; a per-user
source's go to, and come from, the user's account on that server. An
HDHomeRun is the one kind that tells Reeltinee its stream limit (its tuner
count).

## Media-server sources

Kinds `jellyfin` and `emby` (both `internal/source/jellyfin`) take the same
settings JSON in the sources table, `{"url": "http://jellyfin.lan:8096", "api_key": "..."}`:

| Kind | `url` | `api_key` |
|---|---|---|
| `jellyfin` | base URL of Jellyfin 10.9+ | Dashboard, API Keys |
| `emby` | base URL of Emby 4.8+ | Dashboard, Advanced, Security |

Each Reeltinee user's account on the source (`source_accounts`) is their user ID
on that server; every request is made as that user.

**Accounts linked through SSO (Jellyfin).** With `"sso_provider"` and
`"sso_issuer"` in the settings (both or neither), an OIDC sign-in by someone
with no account on the source is given the Jellyfin user that the SSO plugin
(jellyfin-plugin-sso) links to their subject. The plugin's provider
is named by `sso_provider`; `sso_issuer` must be the issuer Reeltinee signs
them in with, or nothing is asked. Reeltinee asks the plugin's admin lookup,
`POST /sso/OID/AdminLookup/{provider}` with `{"sub": ...}`, so the API key must
be an administrator's. The match is by identity only, never by name or
email. An administrator account is never handed out, nor one another
Reeltinee user already holds. A lookup that fails or takes over 5 seconds
waits for the next sign-in. Pending accounts by email still work alongside it.

An item from a plugin such as Gelato (AIOStreams, Stremio) has a remote
media source: `IsRemote`, or a `Protocol` other than `File`, its `Path` a URL
on a host Reeltinee usually can't reach. Reeltinee never reads that URL: it plays the
item from the server's own `/Videos/{id}/stream?static=true&mediaSourceId=…`,
with the key in headers, which Jellyfin answers by fetching the URL itself
and relaying it (from 10.11 with range requests passed on; before, as one
stream). Such an item is always remuxed or transcoded, never direct (the
reason says the source relays it from a remote host): FFmpeg reads it through
the relay, which, for this stream, follows no redirect and no playlist URI
off the server's own origin. Before probing, Reeltinee opens the stream once: if
the server redirects it to another host, or can't open it, the play is a 502
`remote_source` rather than a player stopping silently. Tracks and duration
come from the probe at play time (the server knows none for such items; the
item's runtime is used if the probe finds none).

When indexing a library, Reeltinee asks for each item's `Path` and
`LocationType` only to tell such items from files: an item is remote when
its `LocationType` is `Remote` or its path is a URL or a `.strm` file. The
path is never stored or logged. A remote copy loses dedup to a local copy
of the same title, so a film the household owns is listed (and opened) as
its file, not Gelato's stream. A series is a folder, so its episodes tell
instead: for each TV library, one episode is read first, and when it is a
stream (a library of STRM files, such as a Discover show catalog), every
episode's path is read, and a series is remote when all its episodes are
(missing episodes don't count). Such a library's series with no episode yet
is left out: it has nothing to play. A library whose first episode is a
file is read no further, so a TV library mixing files and STRM files is
read as its first episode is. Its seasons and episodes are marked as
streams too (`streams`), and Keep offers a streamed series to Seerr.

Plex support is untested by the maintainers, who run Jellyfin: it is built
to Plex's API documentation, and reports and pull requests from Plex users
are welcome.

Kind `plex` (`internal/source/plex`) takes
`{"url": "http://plex.local:32400", "token": "..."}`:

| Kind | `url` | `token` |
|---|---|---|
| `plex` | base URL of Plex Media Server | the server owner's `X-Plex-Token` |

`token` is a secret like `api_key` (write-only, `********` in responses).
It is sent only as the `X-Plex-Token` header, with `X-Plex-Client-Identifier`
(stable per source) and `X-Plex-Product: Reeltinee`, never in a URL. Reeltinee reads
the server's movie and show libraries (`/library/sections`), their items,
seasons and episodes, and plays the original file (the first media part,
`/library/parts/...`) through the relay, so Reeltinee remuxes or transcodes it
itself; Plex's transcoder is used only to scale posters, which the image route
fetches with the token. Provider IDs come from each item's `Guid` list
(`imdb://`, `tmdb://`, `tvdb://`) or a legacy agent GUID, in the same form as
Jellyfin's, so copies merge across sources.

A Plex source is shared: per-user tokens for Plex Home and managed users come
only from plex.tv, so every request is made as the owner and every Reeltinee user
who may see the source sees the owner's libraries (limit it with group
`sources` policies). Watch state is Reeltinee's own, as for IPTV: resume points,
played marks and favorites live in Reeltinee's watch store, and nothing is read
from or written to Plex's (no scrobble or timeline), so Reeltinee viewing never
changes the owner's Plex history. It still counts as a library: its films win
over IPTV copies and it is re-indexed hourly.

## AIOStreams sources

Kind `aiostreams` (`internal/source/aiostreams`) reads an AIOStreams
instance directly, as a Stremio addon, rather than through Jellyfin's Gelato
plugin. It takes `{"manifest_url_env": "REELTINEE_AIOSTREAMS_MAIN"}`: the name of
an environment variable on the server holding the addon's manifest URL
(`https://host/stremio/<uuid>/<config>/manifest.json`), never the URL, whose
path carries the instance's debrid keys. The name must match
`REELTINEE_AIOSTREAMS_[A-Z0-9_]+`; a config holding a URL anywhere (`manifest_url`,
`url`, or any value with a scheme) is a 400 that says so, without the URL. The
variable is read on every request, so it can change without touching the
source; a response shows `env_set: {"manifest_url_env": true}` while it is set,
never its value. While it is unset or empty, search, Home's shelves, details
and play fail soft (the source is left out, or the item is a 502), and the
source still loads. Neither the URL nor anything built from it is logged or
put in an error: errors name the request (`catalog movie/<id>`, `meta series`).

The source is shared, and watch state is Reeltinee's own. Its catalogs are
unbounded, so nothing is indexed: its films and series join search
(`GET /api/v1/search` asks every catalog that searches, films and series,
merged by rank) and Home (its catalogs whose ID says `trending`, else its
first film and first series catalog; a row's ID is the catalog's kind and ID
less AIOStreams's hash, e.g. `shelf_<source id>_movie_tmdb_trending`), and a
title the index holds, by IMDb or TMDB ID, is shown as the index's copy
there. Details, seasons and episodes come from the addon's meta. Play opens
the first stream AIOStreams lists with an http(s) URL, in its own order
(torrent-only entries are skipped). Its link usually redirects to a debrid
CDN on another host, so Reeltinee follows the redirects itself first, asking each
hop for one byte: at most 5, each Location checked against the source's URL
rules (and `allow_hosts`) before it is requested, the addon's `proxyHeaders`
sent only to the link's own origin. If the link ends in an error, the next
stream is tried, up to 3. The stream plays from where the redirects end and
is remote, as a Gelato item's is: remuxed or transcoded, never direct, read
by FFmpeg as one stream pinned to that origin. The manifest, catalogs and metas are reused for 5 minutes, and each
request is bounded to 6 seconds. An instance on a private or loopback
address must be in the source's `allow_hosts`, as must the hosts its streams
come from if those are private.

It also finds streams of the library's own films and episodes, by their
IMDb or TMDB ID, for the player's streamed copies (see Streamed copies).

An item's ID is the Stremio type and ID: `movie:tt0113277`,
`series:tmdb:1399`, `season:tt0903747/1`, and
`episode:tt0903747/tt0903747:1:1` (the series' ID, then the video's).

## HDHomeRun sources

Kind `hdhr` (`internal/source/hdhr`) takes
`{"url": "http://192.168.1.50", "guide_url": "", "name_match": true}`.
`url` is the tuner's base URL; `guide_url`, when set, is an XMLTV guide.
Channels are matched to guide IDs by channel number, and with `name_match` by
normalized channel name too. The lineup is read from the device's
`discover.json`; a lineup stream URL is used only when it points at the
configured device, otherwise Reeltinee builds the tuner's usual
`http://HOST:5004/auto/vNUMBER` URL. Channels the lineup marks DRM are left
out. The lineup is reused for 10 minutes.

## Xtream sources

Kind `xtream` (`internal/source/xtream`) takes

```json
{"url": "http://provider.example:8080", "username": "...", "password": "...",
 "user_agent": "", "live_extension": "ts"}
```

| Setting | |
|---|---|
| `url` | the provider's base URL, http(s) |
| `username`, `password` | the account; both required, `password` a secret (write-only) |
| `user_agent` | sent as `User-Agent` on requests to the provider and when reading streams, if set |
| `live_extension` | how channels are asked for: `ts` (the default) or `m3u8` |
| `dvr_api_key` | a Dispatcharr API key: the source records through Dispatcharr's DVR (see DVR); a secret (write-only) |
| `dvr_url` | Dispatcharr's base URL, if not the source's own origin |

Channels, films and series are read from `player_api.php`, the guide from
`xmltv.php`, and streams from the provider's usual
`/live|movie|series/USER/PASS/ID.EXT` URLs, always through Reeltinee (the
credentials are in the URL, so a device never gets it). Catch-up is
described under Catch-up.

## M3U sources

Kind `m3u` (`internal/source/m3u`) takes
`{"url": "http://provider.example/playlist.m3u", "epg_url": "", "user_agent": ""}`.

| Setting | |
|---|---|
| `url` | the playlist, http(s); required |
| `epg_url` | an XMLTV guide. Without it, the guide the playlist names (`url-tvg` or `x-tvg-url` on its `#EXTM3U` line) is used, if it passes the stream-URL check |
| `user_agent` | sent as `User-Agent` when fetching the playlist and guide (`reeltinee` when empty) and when reading streams |
| `dvr_api_key`, `dvr_url` | as for Xtream: record through Dispatcharr's DVR, for a playlist of Dispatcharr's output |

Every entry is a channel: its name, `tvg-logo`, `tvg-chno` as the channel
number, and `group-title` as its category. A channel's guide ID is its
`tvg-id`, else its `tvg-name`. Its own ID, which favorites, recordings
and lineup edits are kept by, is the first of these that no other channel
in the playlist shares: the stream's ID in its URL (Dispatcharr's
`/proxy/ts/stream/<uuid>`, or an Xtream `/live/<user>/<pass>/<id>`, which a
rotated token or password keeps), the `tvg-id`, the `tvg-name` (else the
name) with the `group-title`, and last a hash of its stream URL. Channels
indexed before this scheme had the `tvg-id` or the URL hash; the first
index after the upgrade moves what was stored under those once (table
`item_moves`). `#EXTVLCOPT:http-user-agent=` and
`http-referrer=` before a channel set those headers for its stream, the
first in place of `user_agent`. The playlist is reused for 10 minutes and
may be 64 MiB at most. A channel with a `catchup` attribute (`default`,
`append`, `shift` or `flussonic`, with `catchup-source` and `catchup-shift`
where the playlist gives them) offers catch-up as far back as its
`catchup-days`, or one day when the playlist doesn't say.

## Conventions

- Migrations are `NNNN_description.sql`, applied once in order; never edit one
  that has merged, add the next number.
- Adapters live in `internal/source/<kind>` and call `source.Register` from `init`.
  Every URL an adapter hands to FFmpeg or fetches on a source's say-so passes
  `source.CheckURL`. Credentials stay in `Stream.Header` or the URL on the
  server; logs never print them.
- Errors to clients go through `httpapi.Error` with a stable `code`.
- Endpoints that need a signed-in user wrap their handler in
  `auth.Service.RequireUser` (or `RequireAdmin`) and read `auth.UserFrom(ctx)`.
  Browsers authenticate by cookie; a cookie request that changes something
  must send `X-Reeltinee-CSRF: 1`. Apps send `Authorization: Bearer`.
- Logs never print tokens, codes, passwords or provider secrets.
