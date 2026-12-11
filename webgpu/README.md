# The Reeltinee engine

Reeltinee's web app plays in one of two engines. The browser's player hands the browser an HLS stream or a file its
`<video>` element plays. The Reeltinee engine decodes in the page instead: it is
[WebGPU Player](https://github.com/alchemyyy/WebGPU-Player) (MIT) behind a small host module
(`host/`), which decodes with WebCodecs and WebAssembly decoder packages and draws with WebGPU.
MPEG-2 and AC-3 decode in WebAssembly, deinterlacing and drawing run on WebGPU, and 5.1 sound
reaches the browser's output as 5.1.

The server serves the player's prebuilt files at `/webgpu/`, and the web app imports
`/webgpu/reeltinee-webgpu.js` at run time (`web/src/lib/webgpu.ts`). They are not part of the web
app's build: a server image built without them works with the browser's player only.

## The switch

Viewers see one player: the Reeltinee engine is used for everyone who has not switched to the
browser's player. The switch is **Playback: Reeltinee / Browser** in the player's Settings menu (the
gear in the controls bar), beside Source video, Audio and Subtitles, and **Use the browser's
built-in player** under Settings, Playback (off by default). It is the account preference
`new_player`: it follows the account to every browser, and each browser keeps a copy so the next
start can read it before the preferences load.

- The menu offers it on channels and on Jellyfin, Emby and Plex films and episodes, in a secure
  context (HTTPS) whose WebGPU has an adapter. Catch-up (a past program from a channel's archive) plays in it too
  where the server can copy the program for it (see Catch-up below).
- With the switch on, a play still starts in the browser's player, with nothing said, when the page
  has had no user activation yet (a reload that starts playing by itself: the player's audio
  could not start), when WebGPU has no adapter, or when the server has no player files.
- A browser where it fails to start on two plays in a row (it loads too slowly, runs out of its
  start time, or gives up before it plays) uses the browser's player for 24 hours: the second
  failure's note says so, and plays ask the server for nothing raw meanwhile. A start that plays
  ends the count, a failure after it played is not counted, and switching it off and on again
  ends the pause.
- AirPlay is refused while the Reeltinee engine plays ("Switch Playback to Browser to use AirPlay"): it
  draws on a canvas, so there is no video to send. Picture-in-picture moves its picture into a
  Document Picture-in-Picture window where the browser has one (Chrome, Edge), with a play/pause
  button and the subtitles; otherwise a stream of its canvas plays in a hidden video that pops out
  (Safari), its sound still coming from the page; with neither (Firefox, a Home Screen web app on
  iOS) there is no button. While the window is open the page reads as visible and takes its
  animation frames from the window, or from a timer while hidden, so the picture keeps moving
  when you switch tab (web/src/lib/pip.ts). Cast sends the receiver the ticket's usual URL, and is refused, with the same advice,
  only for a ticket that has none.
- Turning the switch on or off during a play changes players where it is: a channel goes back to
  the browser's player on the same ticket, and anything else takes a new ticket at the position.

Safari starts audio only in a user gesture, and the player starts after its ticket and decoder
packages load, outside the tap that asked for it, so the host also exports `primeAudio()`: while
the switch is on, the web app loads the module as it starts and calls it on each tap, click or
key, which starts the engine's shared 48 kHz AudioContext; it is held until a playback opens, or
for 60 s. `diagnostics()` gives that context's state, which a start that runs out of time adds to
its reason (behind the fallback note's Details).

The sound never holds up the picture. The engine waits for its context's `resume()` as it starts
and gives up after 5 s, and an iPhone in silent mode or at volume zero could leave it pending. So
before the module loads, the web app puts in place of `AudioContext` a subclass whose `resume()`
settles within 1.5 s even when the context doesn't run yet (`web/src/lib/audioStart.ts`): the
picture plays, each tap asks the context again, and when it runs the sound comes in, the player
seeking to where it is so its sound isn't older than the picture. While it waits the player offers
**Tap for sound**. On Safari the page also asks for the `playback` audio session
(`navigator.audioSession`), as a video gets, so the silent switch doesn't hold the sound back.

When a play stops, once it has played at least 5 seconds, the web app tells the server how it
went (`web/src/lib/playHealth.ts`, `POST /api/v1/player-plays`): seconds played, stalls (the clock
standing still for a second or more while it should move), returns to loading, how fast its clock
ran against the wall clock, and how it ended. The server logs it with the browser family, so how
the engine plays on each browser, an iPhone's above all, is counted from real plays.

Some GPUs can come out of the decode with an empty picture, solid green (zero YUV) while the sound
plays. So once a play starts, the web app reads back a tiny copy of the picture four times over
about 2.4 s, then stops (`web/src/lib/pictureCheck.ts`); a picture of that solid green on every
sample while the clock moves is a failed start, and the browser's player takes over. Another solid
color (a channel opening on black or a slate) is left alone.

## Channels

With the switch on, the web app asks for a channel's ticket with `"raw": true`. Reeltinee starts the
live session as usual, and the ticket also carries `raw_url` and `probe_url`, signed URLs of that
ticket (`server/README.md` describes them):

- `raw_url` is `/api/v1/playback/{id}/raw.m3u8`, a live HLS playlist of the channel's MPEG-TS as
  the source sends it: 1-second segments, the last two minutes. The player plays it instead of the
  session's HLS. A ticket without it (the server could not start the raw ingest, or the engine
  can't play the channel: HE-AAC where the browser's WebCodecs doesn't decode it, see HE-AAC below)
  plays in the browser's player.
- `probe_url` is `/api/v1/playback/{id}/probe`. The engine's sandbox session probes its media with
  ffmpeg.wasm (GPL); Reeltinee answers that probe on the server instead (`?kind=streams|frame`, ffprobe
  on the third newest listed segment), so the page loads no ffmpeg.
- Playback starts about 6 s behind the newest segment. A stream that falls behind the playlist's
  window rejoins at the live edge.
- It rewinds within the playlist's window (`liveWindow()`): the page shows the same skips, scrub
  bar, behind time and Jump to live as for the browser player. The engine's clock starts at 0 on the
  oldest segment listed when it opened the playlist, and segments are named by their media sequence
  number, so the host reads the playlist again every 5 s and maps each segment to where it starts on
  that clock (`host/LiveWindow.ts`). The window runs from 8 s after the oldest listed segment (the
  server drops it within a segment or two) to where playback joins live, 6 s short of the newest
  segment's end; between reads its edge moves on with the clock. A seek stays inside it, and a play
  after a pause that outlasted it resumes live, as the browser's player does. Once the session is older than the
  window (no segment it opened on is still listed), the engine's own seek no longer lands: it read nothing older and
  waited, or read a dropped segment and failed. So such a seek opens the playlist again, as a rejoin does, and seeks
  to the same moment on the new clock; meanwhile the page sees the old window with the target as the position, and
  further skips move the target. A rejoin opens the playlist again too, and its window starts afresh.
- Closed captions (`delivery: "captions"`) are the engine's own: it reads CEA-608 CC1 from the
  video's ATSC A/53 user data (an H.264 or HEVC SEI, an MPEG-2 picture's user data) as it plays and
  tells the page the text of the moment (`onCaptions`), which the page draws over the picture as it
  draws a film's subtitle. Turning them on or off needs no new ticket.
- If the player can't start, hasn't started playing within 35 s, shows only the solid green of an
  empty decode, fails before it has played (a stream it can't read fails the same way again, so it
  isn't rejoined), or gives up after three quick rejoins in a row, the same ticket plays in the browser's player, and the
  page says so in a short sentence, with the reason behind its Details. The Reeltinee engine is not tried again for that play until the viewer turns it back on.

## HE-AAC

Many channels send HE-AAC (AAC-LC with SBR, and v2 with PS too), often with ADTS headers that say
AAC Main at the core rate, and some films carry it. The engine decodes it with the browser's
WebCodecs `AudioDecoder`, as it does AAC-LC: `mediabunny.patch` gives ADTS audio whose headers say
Main AAC-LC's codec string, `mp4a.40.2` (WebCodecs has none for Main, so the decoder was refused
before it saw a frame), and a decoder given ADTS reads each header itself. Chromium's does SBR and
PS, and decodes the Main-signaled stream; the browsers' WebCodecs that don't would fail the start.

So the host's `rawAudio()` (`host/AudioSupport.ts`) decodes one embedded frame of HE-AAC v2 whose
header says Main, configured as Mediabunny configures ADTS, once per page, and answers `['he-aac']`
when it comes out at twice the core rate in stereo and `mp4a.40.5` and `mp4a.40.29` are supported.
The web app sends that as the raw request's `raw_audio`, and only then does the server give HE-AAC
a raw ticket (and AAC Main from MPEG-TS; `server/README.md`, the table under films). An older
build without `rawAudio()` sends nothing, so such channels and files play in the browser's player
as before.

The engine also has a way to decode audio WebCodecs lacks, a decoder package, but it chooses one
only for a codec its capability probe found unsupported, and AAC-LC is supported everywhere, so an
AAC package would need a per-profile capability first. Building one (FFmpeg's native AAC decoder,
LGPL, behind the engine's audio decoder interface, as `wma` is) needs the pinned Emscripten, which
this was written without; where WebCodecs lacks SBR the channel still plays in the browser's player.

## Catch-up

With the switch on, the web app asks for a past program with `"raw": true`. Where the engine can
play the program's video and chosen audio from MPEG-TS, within the play's `raw_limit`, the server
answers with a copy ticket: `method` `remux` with the reason "copied for the Reeltinee engine", and
`url` the same as `raw_url`, an EVENT playlist of the archive's MPEG-TS segments copied as they
are read, `#EXT-X-ENDLIST` once the archive is read through. There is no HLS for the browser's
player behind it. Otherwise the ticket is the usual one, and the program plays in the browser's player.

- The engine plays the copy as a file, from where it was asked: the copy's time 0 is the ticket's
  `start_offset_ms` into the program (up to a minute before the position, as archives go by the
  minute), and the page adds that back for the seek bar.
- A seek within what the copy has written seeks in it. A seek outside it, or a playlist that ends
  more than 10 s before the program does, ends the ticket and asks for a new copy at the position.
  That is moving on, not a failure, so it spends none of the item's retries.
- If the engine can't start or fails, the page asks for a new ticket at the position without
  raw and plays it in the browser's player, as for a film. The engine isn't tried again for that
  program on the page; the channel itself still plays live in it.

## Films and episodes

The same switch plays Jellyfin, Emby and Plex films and episodes. The browser reads the original
file in byte ranges through the ticket's signed `file` proxy (`raw_url`, the same URL as the
ticket's `url`), as the engine's own direct play of a URL does; nothing is converted on the
server, and the source's address and key stay there. `probe_url` answers the player's ffprobe
questions about the file. The server decides from its probe whether the player can play the file
(its container, codecs and chosen subtitle; the table is in `server/README.md`) and otherwise
gives the usual ticket, so the page plays it the usual way without a word.

- H.264, HEVC, VP9 and AV1 decode through WebCodecs, MPEG-2, VC-1, MPEG-4 Part 2 and the audio
  browsers lack in the decoder packages: E-AC-3 (with AC-3), TrueHD, DTS and WMA. HEVC the browser
  can't decode, 10-bit HDR included, falls back to the HEVC package on the GPU. HDR10 and HLG are
  tone-mapped to SDR in the page, as for a channel: an HDR10 HEVC Main 10 film takes the browser's
  WebCodecs decoder where the engine's own check authorizes its HDR route on that device, and
  otherwise the HEVC package, which decodes Main 10 into 10-bit planes for the tone mapping (the
  route `diagnostics()` names is then `gpu/frame-pool gpu-decoder`). So such a film no longer
  needs the server's conversion on a desktop; on an iPhone or iPad a 4K one still plays in the
  browser's player (below). The engine test `test/capability/HDR10HEVCReach.test.ts` (in
  `engine.patch`) holds that route for the server's probe of an x265 HDR10 file.
- Playback starts at the resume position with the ticket's audio track. Seeking, the time and the
  end are the player's; the page reports progress and watch state from them, and shows the
  next-episode card as usual. Another audio track is a new ticket at the position.
- A text subtitle is read from the file as WebVTT by the server, from the position, as it reads
  (again after a seek outside what it has read), and the page draws the cue over the picture. A
  picture-based subtitle (PGS, DVD, DVB) is read the same way: FFmpeg draws its displays and the
  server sends each as a cropped PNG with where it goes on the subtitle's canvas
  (`server/README.md`, delivery `picture`), and the page draws it in an SVG fitted to the video's
  display aspect as the engine fits the picture (`web/src/components/PictureSubtitle.tsx`).
  Closed captions in H.264, HEVC or MPEG-2 video are read by the engine, as for a channel, and drawn
  the same way. Closed captions in other video play in the browser's player, and so does a
  picture-based subtitle on a channel or a catch-up copy (a stream, not a file). In the browser's
  player, after a fallback, a picture-based subtitle is burned in as before.
- If the player can't start, fails, shows only the solid green of an empty decode, or hasn't started playing within
  20 s, the page takes a new ticket without raw where it left off, plays it in the browser's player
  and says so, with the reason behind Details. That film or episode then plays in the browser's player
  for the rest of the page's life (until a reload), unless the viewer turns the Reeltinee engine on again
  during its play.
- On an iPhone or iPad (any browser there: mobile WebKit) the page asks with `raw_limit`
  1080p60 worth of pixels a second, and the server plays a film whose picture is past it (4K, at
  any frame rate a film has) in the browser's player from the start: there the player's decode of 4K
  HEVC Main 10 fell behind the playback clock every time.
- New tickets asked because one failed (the Reeltinee engine gave way, the browser refused a ticket, a
  seek failed, Try again) are capped per item: at most 2 of a kind (raw, as it is, another version,
  converted) and 4 in all within 3 minutes, the second retry after 2 s and each after twice as
  long. Then the play stops with a plain error and no Try again (`web/src/lib/player.ts`,
  Retries).

## Files

- `host/main.ts`: the module the web app imports as `/webgpu/reeltinee-webgpu.js`:
  `isSupported()`, `start({container, playlistURL, probeURL, onStatus, onCaptions})` for a channel and
  `start({container, fileURL, probeURL, startAt, audioTrack, onStatus, onCaptions})` for a file, with
  `primeAudio()` and `diagnostics()`. `onCaptions(text)` is called whenever the closed captions
  shown at the player's clock change ('' for none, rows on their own lines). The player it answers with plays, pauses, sets the volume,
  seeks (`seek(seconds)`) and tells `currentTime()` and `duration()`; a file's reports `'ended'`
  at its end. A channel's also tells `liveWindow()`, the `{start, end}` it can seek in, in
  seconds of `currentTime()`'s time (null for a file, and before the playlist is read).
- `host/LiveWindow.ts`: a live playlist's window on the engine's clock (Channels, above).
- `host/ServerFFprobeTool.ts`: stands in for the sandbox's `FFmpegTool`.
- `host/AudioSupport.ts`: `rawAudio()`, what the engine decodes in this browser beyond the server's
  table (HE-AAC, above), which `host/main.ts` exports. One 2 s deadline holds the whole probe: a raw
  ticket waits for it.
- `host/CaptionTimeline.ts`: the closed captions the engine read, shown as the clock reaches them,
  with two minutes of history behind the clock. A seek clears it; the seek's scan then says what
  shows at the target as soon as it decodes there, an empty caption too.
  `host/AudioSupport.ts`, `host/LiveWindow.ts` and this need no engine: `host/host.test.ts` tests them with the web app's
  vitest (`cd web && npx vitest run --root ../webgpu/host --environment jsdom`).
- `host/surface.css`: the host's style for the element the picture fills.
- `vite.config.mjs`: builds the host from an engine checkout.
- `engine.patch`: Reeltinee's changes to the engine at `0d97a0f`: live HLS from MPEG-TS segments, a
  live playlist's duration, accepting a small playlist's whole-body 200 to a range request, playing
  a URL instead of the file the sandbox opened, opening media at a start time with a chosen
  audio track, defining `Symbol.dispose` before Mediabunny's locks (a browser without it failed a
  file's first read with "Object not disposable"), and an H.264 profile check that accepts a decoder
  padding the coded size as long as the visible rectangle is the probe's (Chromium's software decoder
  answers the 64x64 probe with 64x66, so every H.264 play was refused there), and a session `close()`
  that destroys its controller and presenter (the host closes every session it stops: the page has one
  audio output, which a session only paused kept, so the next start failed with "The shared audio worklet
  output is already leased"), and closed captions: each video attempt reads its
  packets a second time beside the decode (a little ahead of the decoded pictures), takes the A/53
  cc_data of H.264 and HEVC SEI and MPEG-2 user data in presentation order, decodes CEA-608 CC1 (pop-on,
  roll-up, paint-on) and posts the text shown from each time on (`closed-captions`), which the sandbox
  session hands its host (`onClosedCaptions`). It also re-checks, with fresh probes, a refusal that a
  stored capability verdict decided, and names the audio probes behind an audio refusal. These are
  candidates to contribute upstream. It also adds a test, `HDR10HEVCReach.test.ts`, that an HDR10 HEVC
  film's probe reaches the HEVC package's tone-mapped frame pool.
- `mediabunny.patch`: Reeltinee's change to the engine's Mediabunny fork (its `vendor/mediabunny`
  submodule, at the commit the engine pins): an HLS packet lookup before the first segment's
  timestamp searches that segment, so a track that starts ahead of the playlist's timeline (AAC's
  priming puts FFmpeg's audio about 21 ms before the video) finds its first packets. Without it the
  audio cursor's seek to its first packet found none and failed an assertion as playback started. And the MPEG-TS
  demuxer keeps parameter sets that come ahead of an access unit delimiter (some live streams, ABC
  News Live's among them, send SPS, PPS, AUD, SEI, IDR), and hands the decoder that access unit with
  the delimiter first, as Chromium's WebCodecs needs to read it as a key frame. Before, it dropped
  the parameter sets ("could not extract AVCDecoderConfigurationRecord"). And ADTS audio whose
  headers say AAC Main gets the codec string `mp4a.40.2` instead of `mp4a.40.1`, which no
  WebCodecs accepts (see HE-AAC above).
- `check-captures.mjs`: `build.sh` runs it on the built Mediabunny: two synthetic clips with live
  channels' bitstream quirks (`server/internal/playback/testdata/live-captures`) must give their
  video and audio configurations (`mp4a.40.2` for the one whose ADTS headers say Main) and a first
  key packet.
- `build.sh`: builds the archive of everything served at `/webgpu/`.
- `NOTICE`: the licenses of what the archive serves. `eac3.wasm`, `truehd.wasm` and `wma.wasm` hold
  FFmpeg's AC-3, E-AC-3, MLP and WMA decoders and `dts.wasm` libdcadec (all LGPL-2.1-or-later), whose source is in
  the decoders release. `build.sh` checks each package against the engine's pinned SHA-256.

## Maintaining the player build

This section is for whoever maintains the player's files; running Reeltinee needs none of it.

`build.sh` needs Node 22 or newer, make, Python 3, and Rust with the `wasm32-unknown-unknown`
target on `PATH`; the engine installs its own pinned Emscripten. It downloads the decoder
packages and license texts from the pinned decoders release, so it needs network access. It
refuses an engine checkout that differs from the pinned commit with `engine.patch` applied, or whose
`vendor/mediabunny` differs from its pinned commit with `mediabunny.patch` applied.

```sh
git clone https://github.com/alchemyyy/WebGPU-Player engine
git -C engine checkout 0d97a0f
git -C engine apply ../webgpu/engine.patch
git -C engine submodule update --init --depth 1 vendor/mediabunny
git -C engine/vendor/mediabunny apply ../../../webgpu/mediabunny.patch
webgpu/build.sh engine reeltinee-webgpu-player.tgz
```

The engine's own WebAssembly (`wasm/`: the Dolby Vision RPU parser and the audio output stage) needs
Rust's `wasm32-unknown-unknown` target and Emscripten, which `make -C wasm emsdk` downloads from
storage.googleapis.com. Neither patch touches it, so on a host without them `ENGINE_WASM_ARCHIVE=<an earlier archive>`
takes those two modules from an archive built before.
Node's `fetch` downloads the decoder packages; behind a proxy it needs `NODE_USE_ENV_PROXY=1`.

The archive holds the host module (`reeltinee-webgpu.js` and `.css`), the engine's libraries, the
decoder packages, the licenses of everything in it and `build-info.json`; `build.sh` prints its
sha256.

The server image is not built from the engine. `server/Dockerfile` takes whatever is in
`web/public/webgpu/` when it builds the web app: unpack the archive there first, and the image
serves the player; leave it empty, and the image has the browser's player only. The build argument
`WEBGPU_PLAYER=required` makes a missing player fail the build.

Releases do that from `.github/workflows/webgpu-player.yml`, which builds the archive on GitHub's
runners from the pinned engine with both patches and publishes it as the image
`ghcr.io/reeltinee/reeltinee-webgpu-player`, tagged by a hash of `webgpu/` and the clips `build.sh`
checks, so it is rebuilt only when they change. `release.yml` unpacks it into `web/public/webgpu/`
and builds with `WEBGPU_PLAYER=required`.
