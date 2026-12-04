# Changelog

Reeltinee's releases, newest first. Versions follow
[Semantic Versioning](https://semver.org/): a major release (2.0.0) may change
settings, the API or the database in ways that need attention, and says so here
under **Upgrading**.

## Unreleased

## 1.7.0 (2026-12-04)

- **Search, no "Limit" picker:** a search always asks for 50 results. When 50
  came back, each kind shown (Live TV, Movies, Series) ends with **Show more**,
  which asks again for that kind alone, up to 100, and shows those in its
  place; the others keep theirs. A kind with fewer than asked has no "+" and no
  button. An old link's `limit=` is ignored.
  - Members: Search no longer asks how many results to show; press Show more
    under Movies, Series or Live TV to see more of that kind.
- **Dependencies:** golang.org/x/oauth2 0.38.0, x/crypto 0.59.0, modernc sqlite
  1.63.0; web eslint, jsdom, typescript-eslint, vite and vitest.

## 1.6.0 (2026-12-02)

- **DVR, Reeltinee records itself:** with
  `REELTINEE_DVR_STORAGE` = `s3` or `filesystem`, Reeltinee's own recorder
  replaces Dispatcharr's DVR for new recordings. It reads the channel as a
  viewer does and writes HLS segments to an S3 bucket (OVHcloud Object
  Storage, MinIO, any S3) or a directory as they finish, with nothing on local
  disk for S3. Recordings play while they record, and from a bucket every
  segment is read straight from it through presigned URLs, so playback skips
  the server's uplink. Retention, quotas and series rules are Reeltinee's;
  series rules move off Dispatcharr once, and Dispatcharr's existing
  recordings stay until they expire. Off by default (`dispatcharr`): nothing
  changes until the storage is set. See README, DVR, Reeltinee's recorder.
  - Members: once the server records itself, a recording can be watched
    while it is still recording, and away from home it streams from cloud
    storage instead of the home connection.

## 1.5.0 (2026-12-01)

- **Home, the owner's fuller layout:** top to bottom,
  Continue Watching, Unfinished series, Your channels, **Favorites**, **Top
  rated you haven't seen**, **New films** and **New episodes**. Still no
  "Because you watched".
  - **Unfinished series is never empty while the library has series:** after
    the next episode of each series in progress come **Start a series** cards,
    unwatched series from your libraries, best rated first ("Start S1 E1 · ★
    8.5").
  - **Your channels stays filled:** your favorite channels, then the ones you
    watch most, then the most watched. A channel live in Continue Watching is
    no longer left out of it.
  - **Server:** `GET /api/v1/home` adds three rows after `recent_channels`:
    `start_series` (series from the viewer's libraries they haven't begun,
    best rated first, rated only), and `new_films` and `new_series`
    (`recently_added` split by kind). `top_rated` now leaves out films the
    viewer started or finished, and is titled "Top rated you haven't seen".
- **American English everywhere:** the web app, the
  server's messages, the API reference, the MCP tools' descriptions and the
  docs spell the American way: favorite, color, canceled, catalog, program,
  license, -ize. API fields, error codes and settings keep their names
  (`programme`, `programme_not_found`, a `cancelled` result), so no client
  changes. A spelling check (codespell, `.codespellrc`) now runs over the
  Markdown in CI.

## 1.4.0 (2026-11-30)

- **Pairing follows the owner's rules:**
  - **A paired TV is never an admin,** whoever approved it. It watches,
    records and keeps its own settings; admin calls answer 403, and its
    `is_admin` is false.
  - **A code lasts only while the TV shows it:** a TV leaving its sign-in
    screen calls the new `POST /api/v1/auth/pair/cancel`, and the code stops
    working. Ten minutes stays the limit.
  - **An expired code says so:** entering one that ran out or was canceled
    answers 410 `pairing_expired`, and the web app's pairing page says "That
    code has expired" with the steps to get a new one. A wrong code still says
    no TV is waiting with it.

- **Search, a half-answered streaming search isn't final:** when one of
  AIOStreams' catalogs fails and another answers (a cold film catalog timing
  out while the series one answered), the answer says `incomplete` and isn't
  kept, so the apps ask again and the films show up, instead of series alone
  for two minutes.
- **Server, streamed episodes name their show too:** an AIOStreams episode
  in Continue Watching now carries its series and season (`series`,
  `series_title`, `season`), as Jellyfin and Emby ones do since 1.3.0, so the
  apps show "Blade Runner 2099 · S1 · E3 · Hades" instead of "Hades" alone.

## 1.3.0 (2026-11-30)

- **Search waits for a slow source:** a streaming catalog that hasn't answered
  a search within 2.5 seconds goes on searching on the server, and the web app
  says "Still searching…" and asks again, so its titles show up instead of "No
  results". The answer says `incomplete` while a source is
  still searching.
- **Server, episodes name their show in Continue Watching:** a Jellyfin or
  Emby episode on Home's Continue Watching now carries its series and
  season (`series`, `series_title`, `season`), as Up Next's do. The apps can
  then show "Blade Runner 2099 · S1 · E3 · Hades" instead of "Hades" alone.
- **Server, live window in the ticket:** a channel's ticket says how far back
  its playlist reaches (`live_window_seconds`), so the apps size their rewind
  to the server's `REELTINEE_LIVE_WINDOW` instead of assuming 3 minutes.
- **Web app, live cards on Home:** a live channel's card and the backdrop
  behind the row use the program's wide picture, then the channel's
  landscape image or logo, never a portrait poster. Only one card looks
  selected at a time: the keyboard's wins over the mouse's.
- **Web app, Live TV on phones:** under 640 px wide, Live TV is a list with
  one row per channel: what's on, how long it has left and what's next.
  Tapping a row plays the channel, and a chevron or a long press opens that
  channel's day in the guide. Wider screens keep the grid.

## 1.2.0 (2026-11-30)

- **Server, Jellyfin accounts linked through SSO:** a Jellyfin source can
  name the SSO plugin's provider and issuer (`sso_provider`, `sso_issuer`).
  Then someone's first sign-in is given the Jellyfin account the plugin links
  to them, so a newly enrolled member sees their own library without an
  admin mapping it. It needs a plugin with the admin lookup.
- **Web app, no skip-length setting:** Settings → Playback no longer has
  "Skip buttons jump". The player's skips are fixed at 10 seconds back and
  30 seconds forward on every app. The server still keeps the account's
  `skip_seconds` for older clients that send it.
- **Server, live TV window setting:** `REELTINEE_LIVE_WINDOW` sets how far
  back viewers can pause and rewind live TV, from 1 minute to 6 hours. The
  default stays 3 minutes. A longer window keeps more of each channel on
  disk while it plays.
- **Web app, the player to the shared player spec:** the top has Back, the
  title and one line about it (a film's year, genre and length; an episode's
  series, S·E and title; a channel's number and name, time slot and what's
  next), with no poster or Reeltinee mark over the picture. The bottom has one
  coral scrubber with elapsed and remaining time, then play/pause, back 10 s,
  forward 30 s (Left and Right too), volume and the time, and on the right
  Subtitles, Settings, Cast, AirPlay, picture in picture and full screen. Live
  channels scrub the window the stream keeps (REELTINEE_LIVE_WINDOW), with a
  LIVE pill that turns gray with how far behind, Jump to live, and channel
  up/down buttons when opened from the guide. One menu: Audio, Subtitles, then
  More (Quality, Save data, Play on, Source video, Playback); Audio and
  Subtitles start with Reeltinee Preferred, which follows your playback
  languages. The skip-length setting no longer changes the web player.
- **Web app, a new Home:** Home opens on one Continue Watching row: what
  you were watching, the next episode of each series, then the channels you
  were watching that are live now, each labeled Resume, Next episode or
  Live. On a computer, the card you point at or move to shows its picture
  and title above the row. Below it are Unfinished series, Your channels
  (your favorite channels on now) and Recently added. On now, Up next,
  Because you watched, Coming soon (still in the Library), Today's pick and
  the sources' shelves are no longer on Home.
- **Web app, one header everywhere:** every main screen (Home, Live TV,
  Library, Settings) now has the same header with the Reeltinee wordmark,
  search and your avatar, on a phone too. On a phone the tabs are Home, Live
  TV and Library, and Settings is behind the avatar, as on a computer. Home
  no longer opens on a rotating banner: it starts with Continue watching,
  then Up next and On now. Recordings moved into Live TV, beside the Guide.
- **Reeltinee engine:** films kept as QuickTime (.mov) with MP3 sound now
  play in the engine. It didn't recognize that kind of MP3 track and sent
  them to the browser's player.
- **Browser's player:** films whose 5.1 AAC sound names no channel layout
  now play in Chrome and Edge. The server passed that sound through as it
  was, which the browser refused; it now converts it to standard 5.1.
- **Brand:** the marquee R's bulbs are evenly spaced round the letter and clear
  of its rim, in the icons, the favicon, the wordmark and the launch
  animation. Small sizes (the top bar, the favicon) use the small-size R with
  fewer, larger bulbs.
- **Reeltinee engine, live TV:** H.264 channels with open GOPs (a news channel, for
  one) now play in the engine instead of falling back to the browser's
  player most of the time. Those channels send their picture settings only
  every couple of seconds but mark more keyframes than that. The server's
  raw segments were cut at those keyframes, and most carried no settings,
  so the engine refused the channel (`codec-unsupported`). The server now
  repeats the settings ahead of every keyframe in the raw segments.
- **Reeltinee engine:** when the engine turns down a video it can't decode,
  its play report now says why: the stream's codec, profile, bit depth and
  size, what the browser's check found for that H.264 profile, and the
  player's Decoder setting. Before, it only said `codec-unsupported`
  (a 1080p news channel on a test browser).
- **Security:** sign-in and pairing hardening.

## 1.1.0 (2026-11-29)

- **Quality in the player** (web; the iPhone and Apple TV app gets it in its next build): the player's settings have a Quality line:
  **Auto** (Reeltinee picks the best version the device plays without
  converting) or a maximum size (up to 1080p, 720p or 480p, converted on the
  server only when no version fits), applied at once, on catch-up too, and
  kept on the device. Low data mode is now **Save data**,
  under Quality. Tickets list the sizes on offer (`qualities`).
  [docs/quality.md](docs/quality.md) explains Auto.
- **Continue watching** is newest first for Jellyfin and Emby libraries too
  (Reeltinee now updates their last-played date with your place), and shows
  at most 12 items.
- **Reeltinee engine:** a channel or film it refused because of a remembered
  check (Chrome on Windows sometimes said it couldn't play plain AAC) is
  checked again on the spot and plays, instead of going to the browser's
  player until the page is reloaded. A refused audio track's report now names
  what the check found.
- **Reeltinee engine:** films and episodes with a picture-based subtitle
  chosen (Blu-ray PGS, DVD, DVB) now play in the engine, which draws the
  subtitle over the picture, instead of in the browser's player with the
  subtitle burned in by a server conversion. The server reads the subtitle's
  pictures from the file; nothing is converted.
- **Reeltinee engine:** HE-AAC sound (v1 and v2, including the kind many
  channels label AAC Main) plays in the engine where the browser's own decoder
  handles it (Chrome, Edge), instead of sending those channels and films to the
  browser's player. Each browser is checked once by decoding a short sample;
  where it fails, they play in the browser's player as before.
- **Reeltinee engine:** HDR10 HEVC films and episodes already played in the
  engine on a desktop from their original file, tone mapped to SDR in the page;
  the docs and roadmap said otherwise, and now say so, with tests from the
  server's probe to the engine's route. A 4K one on an iPhone or iPad still
  plays in the browser's player.
- **Reeltinee engine:** closed captions (CEA-608 in the video, as US broadcast
  and many channels carry) now show in the engine, on channels, catch-up and
  films, instead of sending the play to the browser's player. The engine reads
  them from H.264, HEVC and MPEG-2 video as it plays and the page draws them
  like a subtitle.

## 1.0.2 (2026-11-28)

- **Live TV:** a channel whose H.264 picture settings arrive late no longer
  fails to start in the browser's player (the server's conversion stopped
  with "dimensions not set", and the player showed "could not be played").
  The server starts the channel again with a longer look at the stream, and
  keeps that for the channel's later plays.

## 1.0.1 (2026-11-28)

- **Reeltinee engine:** switching players, changing channel or a fallback no
  longer makes the next engine start fail with "The shared audio worklet output
  is already leased" (seen on iPhone Safari). A stopped engine is now closed,
  giving back the page's audio output and its GPU device, instead of only
  paused.

## 1.0.0 (2026-11-28)

The first public release. Reeltinee ran privately before this (as Klieg, then
Reeltinee); that history is not carried over.

- **Live TV** from HDHomeRun tuners, Xtream providers and M3U playlists, with
  XMLTV guides and catch-up. Each channel is read once and each picture size
  converted once, however many people watch it on whatever devices; a channel
  a device can play as it is passes through with no FFmpeg. Recording (DVR)
  through Dispatcharr.
- **Films and series** from Jellyfin, Emby and Plex, with versions, resume
  points and favorites, ratings and trailers, and optionally streams an
  AIOStreams addon finds.
- **One player**: the Reeltinee engine decodes in the page with WebGPU and
  WebAssembly where the browser can, and the browser's built-in player takes
  over elsewhere (**Playback: Reeltinee / Browser** in the player's menu).
- Direct play, audio-only conversion and full transcoding with FFmpeg on the
  CPU, NVIDIA NVENC, VAAPI or Intel Quick Sync, with HDR tone mapping.
- **Accounts** with passwords, OpenID Connect and TV pairing; groups decide
  which sources each person sees; `reeltinee reset-admin` recovers a server
  nobody can administer. Guides for an identity provider, a reverse proxy and
  Jellyfin or Emby accounts are in `docs/`, with `compose.example.yaml`.
- A source reaches a private (LAN) address only where its own URL points;
  anything else needs the source's `allow_hosts`.
- **Assistants** (off by default) can use Reeltinee as one person over MCP.
- A web app that installs to a home screen, casts to Chromecast and AirPlay,
  and can be driven from a keyboard or a remote control; the native
  [iPhone and Apple TV app](https://github.com/reeltinee/reeltinee-ios) uses the
  same server.
- Container image `ghcr.io/reeltinee/reeltinee` (linux/amd64), with its FFmpeg
  build's corresponding source published beside it.
