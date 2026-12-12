# Playback fixtures

What the server hands a player, once for each delivery mode (`server/internal/playback/modes.go`): made by
the server's own sessions (`Manager.Start`, `StartLive`, `StartPass`, copy and raw-only sessions) and its own
FFmpeg arguments, from generated sources (FFmpeg's test pattern and a 440 Hz tone, 10 seconds), and fetched
through the handlers the API serves players with. Every client plays each fixture its tickets can lead to
through its real player, and checks that the first picture and the sound arrive within a few seconds:

| Client | Where | Players |
| --- | --- | --- |
| Web app | `web/` (Playwright, headless Chromium) | hls.js and the browser's own `<video>` |
| Android | reeltinee-android `app/src/androidTest` | Media3 on the Google TV emulator |
| Apple | reeltinee-ios `Tests/` | AetherEngine and AVPlayer, Apple TV and iPhone simulators |

## Layout

`manifest.json` lists the modes in order. For each:

- `mode`, `summary`, `live`;
- `entry`: the file the player opens, the ticket's `url`; `files`: every file, the entry first;
- `segment_type`: `fmp4` (`EXT-X-MAP` and `.m4s`), `mpegts` or `file` (a direct play);
- `ticket`: the fields of the server's ticket that choose a player's route (`method`, `live`, `passthrough`,
  `live_window_seconds`, `raw_url`), with the fixture's file names as URLs;
- `video` and `audio`: what ffprobe reads from the init segment and first segment (or the file);
- `duration_seconds`: the media the playlists list;
- `source`: the generated source and the server's probe of it;
- `args`: the FFmpeg runs the session started (ingest first), for the source at `http://source.test`.
- `probe`, for the modes the Reeltinee engine plays (raw ingest, a catch-up copy, a file): the name the ticket's
  `probe_url` stands for. The engine adds `kind=streams` or `kind=frame` to it; answer with `probe-streams.json` or
  `probe-frame.json`, the server's own ffprobe answers (`ServeRawProbe`, `Prober.ProbeFile`). A direct ticket carries
  `raw_url` and `probe_url` only when the player asks for raw; the fixture's ticket is the plain one.

Each mode's files are in the directory named for it, flat: playlists name their files relative to themselves.

## Serving them in a test

Serve a mode's directory over HTTP on the loopback, answering `Range` requests (the Reeltinee engine and
AVPlayer send them), with `application/vnd.apple.mpegurl` for `.m3u8`, `video/mp4` for `.mp4`,
`video/iso.segment` for `.m4s` and `video/mp2t` for `.ts`.

A live mode (`live: true`) is a channel: serve its media playlist (the one with `#EXTINF` lines) as one that
grows, so the player meets it as it would the server. List its first three segments at the first request and one
more for every `#EXT-X-TARGETDURATION` seconds since, up to all of them, never with `#EXT-X-ENDLIST`. Serve
every other file as it is. The other modes are served as they are.

## Copying them into a client

`sync.sh <client checkout> <directory in it>` replaces that directory with this one and writes `SOURCE` there:
the server commit it came from. A client keeps its copy in its own repository (CI job tokens read only their own
repository) and syncs it when the server's fixtures change:

- reeltinee-android: `app/src/androidTest/assets/playback-fixtures`
- reeltinee-ios: `Tests/Fixtures/Playback`

## When they change

`TestPlaybackFixtureArgs` (plain `go test`) fails when the server writes other FFmpeg arguments for a mode than
its fixture records, and `TestPlaybackFixtureModes` when a delivery mode has no fixture. CI's `live-ffmpeg` job
remakes every fixture with the production FFmpeg (`TestRealPlaybackFixtures`), checks each decodes cleanly, and
that its sessions ran the arguments recorded here.

To remake them, from `server/`, with FFmpeg 9.0 (the version of `ffmpeg/`, libx264 included)
and ffprobe on `PATH`:

```sh
REELTINEE_TEST_FFMPEG=1 REELTINEE_PLAYBACK_FIXTURES=$PWD/internal/playback/testdata/fixtures \
  go test -count=1 -run '^TestRealPlaybackFixtures$' ./internal/playback
```

then commit them, sync them into each client and open its pull request. A new delivery mode needs its
constant in `modes.go` (and `DeliveryModes`), a `fixtureSpec` in `fixtures_test.go`, the fixtures remade, and
each client's matrix taught it.
