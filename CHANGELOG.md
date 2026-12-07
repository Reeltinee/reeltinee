# Changelog

Reeltinee's releases, newest first. Versions follow
[Semantic Versioning](https://semver.org/): a major release (2.0.0) may change
settings, the API or the database in ways that need attention, and says so here
under **Upgrading**.

## 1.11.1 (2026-12-07)

- Seek bar previews showed on no title with Jellyfin 12.4: its one-item
  endpoint answers without trickplay, so the server now asks the item query,
  which does, and falls back to the item's only set of sheets when the
  version names differ.

## 1.11.0 (2026-12-07)

- **Your own Home rows:** each person can reorder and hide the rows on Home
  (Continue watching, Unfinished series, Your channels, Favorites, Top rated
  you haven't seen, New films and New episodes) under Settings, Live TV &
  Home, with Move up, Move down, a Show/Hide switch and Reset to default.
  The choice is saved on the server, so every device shows the same Home,
  and a row added in a later release appears where Home puts it. A hidden
  row asks for nothing. The API adds `home_rows` to
  `/api/v1/me/preferences`.
- **Seek bar previews:** hovering or dragging the web player's seek bar (and
  moving it with the keys) shows the picture at that time above the bar,
  from Jellyfin's trickplay thumbnails (10.9+), for the version playing.
  A ticket from `POST /api/v1/playback` gains an optional `trickplay`, and
  `GET /api/v1/playback/{id}/trickplay/{n}.jpg` serves a sheet through the
  server without showing Jellyfin's address or key. Titles without
  thumbnails, and other sources, are unchanged.
- **Kids profile:** a group's policy can now carry `"kids": {"max_age",
  "allow_unrated", "live_categories"}`. Its members see only films and series
  rated up to `max_age` (and, if `allow_unrated`, those without a rating) and
  only the live channels in the listed categories, everywhere the server
  answers: lists, search, details, seasons and episodes, Home rows, Continue
  watching, Up next, recommendations, favorites, Discover and Stream now,
  playback, the guide, On now, and recordings. Keep (requests) and problem
  reports are off for them. Several groups combine to the strictest, and
  admins are never restricted. Jellyfin's and Emby's `OfficialRating` is the
  source of ratings (a season or episode without one is its series'); other
  sources give none, so their titles are unrated. Titles indexed before this
  release are unrated until their source is indexed again. `GET /api/v1/me`
  says `"kids": true`. The web admin's Groups and Default policy forms have
  the controls.
- **Subtitle timing in the web player:** the subtitle menu has Subtitle
  timing, - and + in 0.1-second steps from -10 to +10 seconds and a Reset,
  for the text and picture subtitles the player draws (not burned-in ones
  or closed captions). It applies to this playback only; the last setting for
  a title is kept until the page is closed. There is no audio delay: the
  browser's player and the Reeltinee engine play the sound with the picture
  and can't hold it back on its own.
- **Search for subtitles:** for a Jellyfin film or episode the subtitle menu
  has "Search for subtitles…": pick a language (your subtitle language to
  start with), see what Jellyfin's subtitle providers offer, with a hash-match
  badge, and download one into Jellyfin. If Jellyfin has no subtitle
  provider plugin, the panel says so. The API adds `subtitle_search` to
  details, `GET /api/v1/items/{ref}/subtitles/search` and
  `POST /api/v1/items/{ref}/subtitles/{id}`, limited to 10 a minute for each
  user.
- **External subtitles from Jellyfin:** subtitle files Jellyfin keeps beside
  a film or episode (a downloaded `.srt`, say) now show in the player's
  subtitle menu with the file's own, as text subtitles with the timing
  control. Reeltinee reads them from Jellyfin as the viewer; Jellyfin's
  address and key stay on the server. A subtitle just downloaded appears
  after "Restart with these subtitles". The API adds `external` to subtitle
  tracks.
- "Report a problem" is offered only for titles Seerr has a media entry for:
  streamed titles nobody asked for used to answer `not_in_seerr`.

**Upgrading:** migration 0017 adds `content_rating` and `content_age` to the
catalog. It runs on start and needs nothing from you; titles indexed before it
count as unrated until their source is indexed again (libraries are indexed
every hour, or use Refresh now on the source in Settings), so a kids profile
without "Allow titles without a rating" sees few titles until then.

## 1.10.0 (2026-12-07)

- Live TV offers to play from the beginning when a visible recording of the
  channel has been running for more than two minutes.
- The web player asks if you're still watching after four hours without input
  or three consecutive autoplay transitions. It stops after a minute without
  a response.
- Shared DVR entries show who scheduled them and ask before canceling or
  deleting another member's recording or series rule.
- Signed-in OIDC members can report video, audio, subtitle, and other problems
  from title details when the server is built with Seerr and a proxy is configured.

## 1.9.0 (2026-12-06)

- **Streamed library titles:** a film a media library streams rather than
  holds (a Jellyfin STRM file, such as a Discover catalog's) now says so.
  Its poster carries a STREAM mark and its page says "Streams, may take a
  few seconds to start". It no longer counts as owned, and "Keep in the
  library" (Seerr) is offered for it. Such titles stay out of Home's
  Recently added and New films, so a catalog added all at once doesn't push
  the household's own new arrivals out. Instead the Library has **Stream
  now** shelves: Top rated to stream, then one shelf for each of the genres
  with the most titles. Only viewers a streamed library is shared with see
  any of it. The API adds `streams` to items and `stream_now` to
  `/api/v1/library/landing`.

## 1.8.1 (2026-12-05)

- **Fixed:** the Channels & guide page's Channels tab stayed on "Loading
  channels…" when no channel was hidden, edited, a placeholder or waiting
  for review. `/api/v1/admin/channels` and `/api/v1/admin/guide/health` now
  send every count, 0 when nothing counts toward it, and the page reads a
  missing count as 0. Admin pages only; viewers were not affected.
- The Match channels panel on the Guides tab filters by group as well as by
  source.

## 1.8.0 (2026-12-05)

- **Channels & guide settings:** admins get a Channels & guide page beside
  Sources: every channel with search, filters and changes to many at once;
  one channel's name, number, group, logo, guide and backups; rules, groups,
  favorites lists and name cleanup; extra guides, matching channels to them
  and program fixes; and a health view of what needs a look.
- **Channels and guides, groundwork:** channels are now kept as each
  source sends them, apart from what viewers see, so that admins' edits,
  rules and extra guides (coming in this release) survive every re-index.
  Nothing changes until an admin edits something: the lineup and guide are
  exactly what the sources send. The database migrates once (migration 16).
- **Channels and guides, admin API:** `/api/v1/admin/channels` lists every
  live channel as its source sent it and as viewers see it, with what decided
  each field; channels can be renamed, renumbered, regrouped, given a logo,
  shown or hidden, one at a time or in bulk. Ordered rules with a live
  preview, custom groups with numbering ranges, favorites lists, per-source
  defaults (hide what no rule shows, hold new channels for review, prefer the
  guide's logos), and a channel-name editor that strips prefixes and suffixes
  such as `US| ` and ` HD`. A hidden channel is gone for everyone: lists, the
  guide, search, and every request that names it, playback included.
- **Channels and guides, extra guides and matching:** admins can add XMLTV
  guides by URL (gzip or not), each read on its own schedule, and order them
  after the sources' own guides. A channel its source's guide has no programs
  for is matched to the first guide with the same guide ID, name or number;
  similar names become suggestions to accept, or are taken on their own above
  a score set in the guide settings. Any channel can be mapped by hand from a
  ranked list of candidates, shifted by an offset (per guide or per channel),
  or given placeholder blocks named after it when no guide has it.
  Placeholders can't be recorded or played back. Find-and-replace fixes clean
  program titles and descriptions, in every guide or one. A health page lists
  failing guides (the last good copy stays in use), channels whose guide ID
  is missing, edits whose channel vanished and channels waiting for review.
  With no guide added and nothing mapped, the guide is exactly what the
  sources send.
- **Channels and guides, favorites, backups and schedules:** custom groups
  now show as one category across sources, and favorites lists as categories
  of their own, their channels in the list's order and under their names in
  the list, in Live TV and the guide. A channel can have up to five backup
  channels, from any source: when it can't be played (no stream, unreadable,
  or every tuner in use), playback tries them in turn. The Health tab lists
  channels with the same name and merges them into one, the others hidden as
  its backups. Each source can be re-indexed on a schedule of its own.

## 1.7.2 (not released: these changes shipped in 1.8.0)

- **Search, a cold search no longer looks complete when it isn't:** the first
  search for a word could show only some of the movies and series that match,
  with no "+" and no Show more ("man" showed 7 films; 44 match). AIOStreams'
  TMDB search catalogs take longer on a word not searched lately, and each
  request to them was cut off at 6 seconds. A catalog search now gets up to 18
  seconds, and its answer may be up to 32 MiB (it was 8 MiB). While a source is
  still searching, the answer is marked incomplete and keeps "+" and Show more
  for the kinds that source serves (`more`), and a kind's Show more shares the
  first page's search; the app asks again until it is complete, each time
  after the last answer is in.
  - Members: a first search says "Still searching…" and fills in. A kind with
    nothing found yet still offers Show more, and Show more never shows fewer
    than the first page did. If a source still hasn't finished after a few
    tries, the page says "Some results may be missing." and offers **Search
    again**.
- **DVR, series rules survive a renumber in Dispatcharr:** Dispatcharr's
  Xtream output sends a channel's number as its guide ID, and series rules
  were kept by guide ID, so renumbering a channel there silently stopped its
  rules: the guide no longer marked their airings, Reeltinee's recorder
  scheduled no new episodes, and it could record the channel at the times
  of a program with the same title on the channel that took the old number.
  A rule now follows its channel by the source's own ID for it (the Xtream
  stream ID) and reads the channel's guide ID afresh. A rule whose channel is
  gone, or has no guide, is kept and says so in the Series list instead of
  stopping without a word. The database migrates once (migration 15); two
  rules for one program on one channel (one made again after a renumber)
  become the older, with both rules' recordings.
  - Members: a series you record keeps recording after the channel is
    renumbered; a series whose channel is gone says "Channel gone" under
    Recordings, Series.

## 1.7.1 (2026-12-05)

- **Search, Show more only where there is more:** the 50 results a search
  asks for are shared by Live TV, Movies and Series, and when all 50 came back
  each kind was marked "+" with **Show more**, even one whose results were all
  shown already (searching "a" showed Movies (15+), and Show more found
  nothing). The search answer now says which kinds have more (`more`), and
  only those show "+" and Show more.
  - Members: Show more no longer appears under a kind that has no more results.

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
