# Changelog

Reeltinee's releases, newest first. Versions follow
[Semantic Versioning](https://semver.org/): a major release (2.0.0) may change
settings, the API or the database in ways that need attention, and says so here
under **Upgrading**.

## 1.25.0 (2026-12-29)

**Members:** the web app has a new look, Color Tiles, on phones, tablets,
computers and TV browsers. Home opens on tiles for Live TV, Continue watching,
Suggestions, Movies, Shows, Saved and Search. The older color palettes are
still in Settings, under Appearance; they change the colors and keep the new
layout. Favorites is now called Saved, and what you saved is still there.

**Members:** live TV. The guide has your categories, saved channels and all
channels. While a channel plays, Up or Down on a keyboard or remote opens a
small guide over the picture; the channel plays on until you choose another.
Channels follow their numbers there and in All channels. A channel that
doesn't start shows what happened, with a Retry button. In a TV's browser,
Live TV opens the guide, and Settings can change that. On an upright phone or
tablet, Channels and Guide are below the picture: swipe across it to change
channels, or pull it down to keep watching in a small player. Leave live TV
stops playback and goes Home.

**Members:** Movies and Shows open on a wall of posters with a Filter menu,
and Back returns to the title you came from. Pictures have their titles below
them; a long title scrolls when highlighted or held. Search updates as you
type. Fields no longer make Safari zoom in on a phone.

**Members:** with recording on, every profile can play the recordings it may
see from Live TV and Saved, also without a movie or show library. Only
profiles that may record can change them.

**Members:** Who is on screen also shows on a streamed copy as long as your
library's own file. On other streamed copies, and on Jellyfin titles the X-Ray
plugin hasn't analyzed, the web app shows the title's cast in the same place,
headed "Cast".

**For other apps:** `on_screen` is now also true for streamed copies, and
`GET /api/v1/playback/{id}/on-screen` has `cast` when it has no scenes.

## 1.24.0 (2026-12-28)

See who is on screen while you watch.

**Members:** While a film or episode from Jellyfin plays in the web app, the
actors in the scene show under the title whenever the controls do, with photo,
name and role. Names come from face recognition and can be wrong or missing. A
viewer gets this only for titles their own Jellyfin account may open.

This needs the [X-Ray plugin](https://github.com/jobinlawrance/jellyfin-xray)
on the Jellyfin server and a title it has analyzed; without them nothing
changes. Streamed copies, recordings, Live TV, Emby and Plex don't have it.

**Upgrading** — No database migration and no new setting. Rolling back to
1.23.0 needs no restore.

**For other apps:** `on_screen` on a play ticket, and
`GET /api/v1/playback/{id}/on-screen`.

## 1.23.0 (2026-12-27)

Recordings survive interruptions, canceled airings stay canceled, and resume
positions go to the right person.

**Members:** A recording that was cut off picks up again, and says so if part
of it is missing. An airing you cancel no longer comes back with the next guide
update. Back-to-back recordings no longer count as a conflict. Resume positions
stay with the profile that was watching, also for downloads watched offline.

**Upgrading** — Five additive migrations, for SQLite and Postgres: profile
switches (0033), canceled series airings (0034), recording playlists to retry
(0035), recording files to clean up (0036), and episode ages in subtitle search
with device cleanup (0037). No settings change.

Rolling back to 1.22.0 needs no restore. While 1.22.0 runs, series airings you
canceled are scheduled again. Update when nothing is being recorded: a recording
goes on after the restart, but misses the time in between.

A source that still has recordings Reeltinee made can't be removed, and the
answer says how many there are and how much space they take. Delete them first,
or turn the source off to keep them. Before, they became unreachable and their
files stayed behind. The upgrade deletes no files, including those.

Subtitles of episodes are indexed once more after the upgrade. Until that is
done, people with kids limits don't find those episodes in subtitle search.

- **Recordings:**
  - A resumed recording continues after the last saved segment. One with a
    missing ending or lost segments is marked interrupted, and gets a playable
    playlist even after downtime.
  - Canceling a series drops its upcoming recordings and keeps those already
    started.
  - The limit on recordings at once counts those that really run together, so
    one that starts as another ends shares its slot.
  - A new recording can start while old files are still being removed.
  - The recordings list and the recordings row on Home load faster.
- **Playback:**
  - A paused player no longer overwrites a newer position, and stopping tries
    again if the position couldn't be saved.
  - Joining a live channel just as it was about to stop keeps it running.
  - A live channel whose clock jumps while it starts now starts anyway.
  - A rare stall when a catch-up play ended while it was being read is fixed.
- **Downloads:** Positions watched offline are saved by the time you watched, so
  an old one doesn't replace a newer one, and are sent again if a source was
  unreachable. Preparing a download recovers by itself after a failed restart.
- **Guide:** The guide and search name the same program when a channel's
  programs overlap.
- **Sources:** Stricter checks on what a stream's provider sends before FFmpeg
  reads it, and size limits on imported channel lists and guides. Two admins
  editing a source at once no longer overwrite each other.
  A change to a source's indexing schedule takes effect even if the server was
  reading the old one or indexing the source at the time.
- **Signing in:**
  - A device that is signed out gets no more notifications. One that hasn't
    opened the app since before 1.19.0 gets them again once it does.
  - Password sign-in and pairing follow account changes made on another server.
  - An agent token bound by email matches a provider-linked user only through
    the email the provider verified. A username binds as before.

Household profiles stay off by default. Once they are on:

- A profile switch whose answer is lost no longer signs the device out. The web
  app lets you try again or stay on the profile you had.
- A TV approved for the whole household starts on the profile that approved it.
  If that profile is gone, the TV shows a new code.

## 1.22.0 (2026-12-24)

Record from the guide in a phone browser, and live channels start more
reliably on a busy server.

**Members:** On the web, you can record a program or a whole series from the
guide on a phone, and the app always asks before it cancels, stops or deletes
a recording. You can star channels right in the guide, and live channels start
more reliably.

**Upgrading** — Two additive migrations add household merge records (0031)
and invitations (0032) to SQLite and Postgres. Existing columns stay in
place. Back up the database and test a restore before upgrading. While
household profiles have never been switched on (`REELTINEE_PROFILES`),
rolling back to 1.21.3 needs no restore.

The server now stops at startup, with the reason in its log, if it can't copy
each login's kids and source limits. Before, it logged a warning and went on.

After profiles have been switched on, the server refuses to start with them
off if that would remove kids or source limits. The way back is then the
backup taken before the switch. See the
[household upgrade guide](server/docs/profiles.md#rollout-checklist).

- In a phone browser, tap a program in the guide to watch, schedule a recording or record a series. Tap the channel logo to watch live right away.
  A tap on what's on now used to start the channel, and still does when there is nothing to choose.
- The web app now always asks before canceling, stopping or deleting a recording or canceling a series. It tells you whether the recording will be kept.
  If a recording has already started or starts within two minutes, the server refuses the cancellation and the web app explains why. "Stop series" is now "Cancel series".
- In the web app, someone with kids limits can play recordings but no longer sees the buttons to record, cancel or delete. This doesn't need profiles.
- **Star a channel right in the web guide.** Every channel has a star beside
  it, on a phone and on a computer, that adds it to Favorites or takes it
  out. The empty Favorites guide says how to add one. The stars in
  Settings → Live TV & Home now show even when "Favorite channels first" is off.
- **A live channel starts at a whole picture on a busy server too.** A
  channel opened again within about half an hour, or restarted, could lose
  its first moments when the server was busy, and show a broken or missing
  picture until the next full one. Since 1.17.0.
- In Settings → Groups, the live TV categories of a kids group now say what
  the server does: none checked means no live TV. They used to say that every
  category was allowed.
- Admins can preview a household merge in Settings → Households while
  profiles are off. The preview lists the people, source access, recordings
  and series rules that would move, and changes nothing. The default keeps
  only sources allowed in every household.

Household profiles stay off by default. The rest applies only once they are on:

- Switching them on keeps each login's source limits as well as its kids
  limits, a login made later starts with its groups' or the default policy's
  limits, and a kids profile on an admin's login keeps to its household's
  sources. A recording stays with its household when the login that scheduled
  it is removed.
- Admins can merge households after confirming a current preview. Each person
  keeps their own history. Everyone signs in again, TVs need pairing, and
  Apple devices may lose offline copies. A merge invalidates outstanding
  invitations. Undo requires a restore.
- Where password sign-in is on, admins can invite a new grown-up to a
  household. Each private link works once for seven days and can be revoked.
  Opening an invitation in the same browser tab starts a fresh form, even if a
  previous request is still pending.
- Kids settings stay protected across profile switches, and the web app checks
  who is watching before it loads personal pages or playback.

## 1.21.3 (2026-12-23)

A live channel recovers its picture by itself after the provider reconnects.

**Members:** A live channel that kept its sound but lost its picture now
restarts by itself. Some streams that would not play before now do.

No migrations: rolling back to 1.21.2 by digest works.

- A live channel that loses its picture when the provider reconnects now restarts by itself and shows its picture again.
- HLS streams whose playlists name one media file by byte range now pass through, fetching and keeping each named range on its own so files larger than a segment play.

## 1.21.2 (2026-12-18)

Seek-bar previews of streamed copies pull far less (about 1 MiB a thumbnail)
from the stream's host, and wait for a playing stream of the same copy.

**Members:** Scrubbing a streamed title uses much less of the server's
connection, so playback of that title starts and keeps going more smoothly
while its previews are made.

No migrations: rolling back to 1.21.1 by digest works.

- Each thumbnail reads one keyframe of the film, not three. FFmpeg decoding
  only keyframes held each one back until two more keyframes came (the
  decoder waits for frames a stream with B-frames may reorder), so a
  thumbnail read three keyframe intervals of the film. A thumbnail is now
  two FFmpegs: one copies the keyframe's packet out, the other decodes that
  alone. Measured through the relay on a 10 Mbps 1080p H.264 MKV with
  B-frames and a 10 s keyframe interval, 25 thumbnails: 352 MiB a sheet
  (14 MiB a thumbnail) on 1.21.1, 20 to 26 MiB (about 1 MiB) now.
- A thumbnail's read of the stream waits, up to 1 s a piece, while a
  conversion of the same copy is reading it, so the conversion a member is
  watching gets the link first and sheets fill in its pauses.

## 1.21.1 (2026-12-18)

- Seek-bar previews of streamed copies pull far less from the stream's host:
  the server reads it in small bounded pieces, shares the header and index
  among a sheet's thumbnails, and asks FFmpeg for bounded ranges, about
  0.7 MB a thumbnail instead of 15 to 30 MB on a fast, distant link, and
  sheets are made sooner.

## 1.21.0 (2026-12-18)

Skip Intro and Skip Credits on many more titles from community skip times,
Search that finds a remembered line of dialog, seek-bar previews for
streamed copies, title pages that open complete with right-sized artwork,
more web player shortcuts, and an optional assistant that finds a title from
a description.

**Members:** Skip Intro and Skip Credits now show on many more episodes and
films. Search finds a film or episode from a line you remember and plays from
that moment. Streamed titles show previews when you scrub. Title pages open
with their picture already there. On the web: hold Space for 2x, J and L to
jump 10 s, 0–9 to jump through the title, and Favorite and Mark played answer
at once.

Two additive migrations (0029 dialog search, 0030 assistant spending): rolling
back to 1.20.0 by digest works. To turn things on or off:
`REELTINEE_COMMUNITY_SKIP_TIMES` (on; needs egress to `api.introdb.app` and
`api.skipdb.tv`), `REELTINEE_DIALOGUE_SEARCH` (on), `REELTINEE_STREAMED_TRICKPLAY`
(on), and the assistant, off until `REELTINEE_ANTHROPIC_API_KEY` (or `_FILE`)
is set (needs egress to `api.anthropic.com`; monthly cap
`REELTINEE_ASSISTANT_MONTHLY_CAP_USD`, at most 15).

- **Describe it: find a title by describing it.** In Search, Describe it
  takes what you remember, such as "the episode where they go to the beach",
  "that space film with the robot" or a line from it, and answers in a
  sentence with buttons to play it (from the moment the line is spoken,
  when it found one) or open its page. It looks only at what you may watch:
  a kids profile never finds a title it couldn't browse. Off unless the
  server has an Anthropic API key (`REELTINEE_ANTHROPIC_API_KEY` or
  `REELTINEE_ANTHROPIC_API_KEY_FILE`) and can reach `api.anthropic.com`;
  then `GET /api/v1/server` lists the `assistant` capability and apps can
  use `POST /api/v1/assistant`. Spending has a hard monthly cap,
  `REELTINEE_ASSISTANT_MONTHLY_CAP_USD` (15 US dollars by default and at
  most), kept in the database; once a month reaches it the assistant rests
  until the next. Each member may ask 20 times an hour and 100 times a day.
  The admin's Server page shows the month's spending. New table (migration
  30, additive): rolling back works.
- **Streamed copies show seek-bar previews.** A Discover streamed copy
  with no owned version as long to borrow previews from now gets its own:
  the server makes each sheet of thumbnails when a player first asks for it,
  reading one keyframe of the stream per thumbnail (a few MB each, never the
  whole film), and keeps it for the next play. Players that show previews
  show these with no update. `REELTINEE_STREAMED_TRICKPLAY=false`
  turns it off; `REELTINEE_TRICKPLAY_CACHE_DIR` and
  `REELTINEE_TRICKPLAY_CACHE_MB` (1024) place and bound the sheets on disk.
- **Search finds a line you remember.** Type a line from a film or episode
  ("that's what she said") and Search shows a Lines section under the
  titles: the film or episode, the line with the words you typed
  highlighted, when it is spoken, and Play from here, which starts a few
  seconds before it. Kids profiles only find lines of titles they may
  watch. The server reads one text subtitle of each film and episode in
  your Jellyfin libraries in the background (English first), one title
  every few seconds, so the first pass over a library takes hours and
  Lines fill in as it goes; titles streamed from elsewhere (STRM files,
  Gelato) are left alone. On by default; `REELTINEE_DIALOGUE_SEARCH=false`
  turns it off. New tables (migration 29, additive): rolling back to
  1.19.7 works.
- **Skip Intro and Skip Credits on far more titles.** Where the library
  has no markers (Jellyfin hasn't scanned an episode, or it is a streamed
  title), the server now asks the community skip-time databases IntroDB
  and SkipDB by the title's IMDb ID and runtime, and takes only markers it
  can trust: SkipDB's when its runtime matches the copy's, IntroDB's intros
  and recaps timed by several people, and its credits only when they end
  where the copy does. Answers are kept for a day; players never ask those
  services. Their markers show the button with a "Skip times from …"
  credit, and are never skipped by themselves; the web app's About lists
  the credits the databases' license (ODbL) asks for.
  `REELTINEE_COMMUNITY_SKIP_TIMES=false` turns it off. The server needs to
  reach `api.introdb.app` and `api.skipdb.tv`.
- **Title pages open complete, with calmer artwork.** On the web, resting
  the pointer on a film, series or collection for a moment, or moving to it
  with the keyboard, fetches its page's details and backdrop ahead of the
  click, so the page opens with its title and picture in place (about 50 ms
  instead of 260 ms in a local test). It holds back to two a second and
  skips it all when the browser asks to save data, on 2G, or with low data
  mode on. Artwork now waits over its color until it has decoded and fades
  in, an image already loaded shows at once, and reduced motion skips the
  fade. Loading placeholders wait 180 ms before showing, so a quick page
  never flashes one, and keep the room of what they stand for.
- **Artwork comes at the size it is shown.** Images take `?w=`, rounded up
  to one of seven steps from 160 to 1280 pixels, and the server asks
  Jellyfin, Emby or Plex to scale them; other sources send them as they
  are. The web app asks for the width each card shows, so a poster in a
  row now decodes 160 pixels across instead of 400, and in the test above
  Home's first view downloaded less than half the bytes on an ordinary
  screen (a quarter less on a high-density one).
- **More keyboard shortcuts in the web player.** Hold Space to watch at
  double speed until you let go (a tap still plays and pauses), press J or L
  to go back or forward 10 seconds, and press 0 to 9 to jump to that tenth
  of a film or episode. Live channels keep their speed and have no number
  jumps. Click the time under the scrubber to switch between the time left
  and the total length; the browser remembers your choice.
- **Favorite and Mark played answer at once on the web.** On a title's page
  the buttons flip the moment you press them and save in the background, one
  change at a time, so quick taps end where you left them. If a save fails,
  the button goes back to what the server has and says why. Starring
  channels in Live TV settings saves the same way.
## 1.20.0 (2026-12-18)

Play starts sooner after a moment on a title page, and a new play no longer
waits behind the same person's abandoned conversions.

No database changes: rolling back to 1.19.7 by digest works. Nothing to set.

- **Play starts sooner after a moment on a title page.** Apps can now ask
  the server to prepare a play (`POST /api/v1/playback/prepare`): it looks
  the title up, asks for its streamed copies and probes the version it
  would play, with no ticket, so it counts against no play limit. The play
  that follows within 5 minutes uses that probe instead of probing again.
  The web app prepares after a second on a film's or series' page, and when
  a Continue Watching card is pointed at or focused, at most twice a second
  and not on data saver.
- **A new play ends the same person's abandoned conversions.** A conversion
  whose player was gone (a tab closed before its stop arrived, an app
  killed) went on converting for 90 s and slowed the next conversion's
  start: on the demo server a 4K HEVC film's ticket took 4.7–6.8 s beside
  two such conversions, against 3.1–4.8 s alone. When someone starts a
  play, their own conversions with no fetch or progress report for 30 s
  now end first. Players report every 10 s while open, paused or not, so a
  player still showing the title is never ended this way.

## 1.19.7 (2026-12-16)

A live channel whose picture stops after a provider switch reconnects within
seconds instead of standing still until the viewer leaves.

No database changes: rolling back to 1.19.6 by digest works. Nothing to set.

- **A live channel that stops making segments reconnects.** After
  Dispatcharr switched a channel's source mid-stream, FFmpeg could go on
  reading it and write nothing more, saying nothing. A web client stood
  frozen for minutes; before, only a full silence from the source (15 s
  with no bytes) reconnected. The server now also reconnects when a live
  run has written no new segment for 15 s while its source still sends
  (`LiveOutputStall`, defaulting to the silence limit, because bursty feeds
  pause for up to about 10 s). It takes from the same restart budget.

## 1.19.6 (2026-12-15)

A live channel whose provider changes during a reconnect plays on instead
of ending.

No database changes: rolling back to 1.19.5 by digest works. Nothing to set.

- **A live channel survives a reconnect onto a provider with other
  streams.** When a channel's source went quiet, the ingest reconnected with
  the stream numbers its first probe found. If the provider behind the
  channel had changed meanwhile (Dispatcharr moving it back to its first
  choice), those numbers could be gone, FFmpeg refused to start ("matches no
  streams") and the channel ended for every viewer; the channel's cached
  probe then failed the next tune the same way. The reconnect now starts
  again on the source's first video and audio, and the cached probe is
  dropped so the next tune probes afresh.

## 1.19.5 (2026-12-14)

Live channels keep their sound when their provider changes mid-watch: every
live channel's sound now reaches the players as AAC-LC, and the ingest
restarts when a provider switch changes the codec or stops the sound.

No database changes: rolling back to 1.19.4 by digest works. Nothing to set.

- **A live channel keeps its sound when its provider changes mid-watch.**
  Dispatcharr moves a running channel to another provider when one fails,
  and providers' feeds of the same channel differ: AC-3 on one, AAC-LC or
  HE-AAC on another, on the same stream. The ingest's copy kept the first
  codec's type over the new codec's sound, so the sound broke until the
  channel was tuned again, on every player. The ingest now converts AC-3,
  E-AC-3 and MPEG audio to AAC-LC as it already did HE-AAC, so every live
  channel's sound reaches the players as AAC-LC (AAC-LC itself is still
  copied), and it watches the sound it writes: on a change of codec it
  restarts and keeps writing the format the session began with. When a
  converted channel's sound stops while its picture runs on (the decoder
  can't read the new provider's codec), it restarts too, after 5 seconds,
  and probes the source again. A change from 5.1 to 2.0 within AC-3
  (commercials) is followed without a restart.
  Members: on channels with several providers, the sound no longer drops out or garbles after a provider
  switch; no app update is needed.

## 1.19.4 (2026-12-14)

Live channels with HE-AAC sound keep it in step with the picture on the Apple
apps: the server now converts that sound to AAC-LC for every player.

No database changes: rolling back to 1.19.3 by digest works. Nothing to set.

- **Live channels with HE-AAC sound keep it in step with the picture on
  Apple TV and iPhone.** A channel's HE-AAC (and AAC signaled as Main) is
  now converted to AAC-LC by its ingest, the picture still copied, for
  every player. Since 1.19.1 the Apple apps got such channels' raw stream,
  and their engine re-encoded the sound on the device and stamped it from
  its own count: after a gap in the provider's stream of several
  seconds the sound fell behind the picture, cut in and out, and the
  picture stalled, until the channel was tuned again. AAC-LC the apps play
  as sent, following the source's timestamps across gaps and jumps as
  AC-3 channels already did. Such a channel is no longer passed through
  (`REELTINEE_PASSTHROUGH`), since the conversion needs the ingest.
  Members: on Apple TV, channels with HE-AAC sound no longer lose
  their sound's timing or stall after a hiccup in the channel; no app
  update is needed.

## 1.19.3 (2026-12-14)

Fixes from a code review of 1.19.2: a passed-through channel whose segments
fail ends, recordings deleted as they start no longer hang, series rules keep
to quotas, offline copies keep their height, and several fixes to profiles
(still off by default).

No database changes: rolling back to 1.19.2 by digest works. Nothing to set.

- **A passed-through channel whose segments keep failing ends.** A
  channel passed through as the provider's HLS (`REELTINEE_PASSTHROUGH`)
  ended after 30 seconds of failing playlist fetches, but not when the
  provider kept answering for its playlists while every segment failed: the
  session lived on, answering each segment with an error. Segment failures
  now count on their own, and 30 seconds of them end the session as failing
  playlists do, so its viewers start the channel again. Members: a channel
  that went black while its picture stopped arriving starts over by itself
  within about half a minute.
- **A recording deleted as it starts no longer hangs the delete.** When a
  delete or stop of one of Reeltinee's own recordings raced its start, the
  start lost, as it should, but left the delete (or the server's shutdown)
  waiting forever for it.
- **Series rules followed by Reeltinee's recorder keep to the quota.** Each
  airing a series rule schedules now counts against its owner's
  `quota_recordings` and `quota_gb`, as a single recording does; an airing
  over the quota is logged and left unscheduled until there is room.
- **An offline copy asked for again at another height is made at that
  height.** Asking for a copy at 1080p while the 720p one was about to be
  made could leave a 720p copy labeled 1080p.
- **Profiles (still off by default, `REELTINEE_PROFILES`):** a recording
  notes the profile that scheduled it (a series rule's, for its airings), and
  its Ready-for-you item goes to that profile, not the login's default; a
  profile other than its login's default keeps its own favorites rather than
  the login's account's on Jellyfin or Emby, as it already did its history;
  an agent token of a login whose default profile is a kids profile keeps the
  kids lock; removing a profile removes its devices' push registrations
  instead of handing them to the login's default profile; and kids limits are
  copied from group policy at every start while profiles are off, and once
  more at the first start with them on, as the profiles document says (a
  server before this release copied them only at its first start). A server
  that already switched profiles on gets them copied once more at its next
  start.
- **Docs:** a channel's tracks follow `audio` and `subtitle`, never the
  viewer's languages; the README said they were chosen as a film's are.

## 1.19.2 (2026-12-13)

4K Dolby Vision films start on Apple TV in their remux, a remux that fails
to start turns into a transcode on the server, and a channel whose source
switches provider keeps playing.

No database changes: rolling back to 1.19.1 by digest works. Nothing to set.

- **Dolby Vision films start in their remux.** A Dolby Vision film with
  an HDR10 or HLG picture underneath (profile 8, most 4K WEB releases) was
  copied for the Apple app with its Dolby Vision metadata left in the video
  but not declared, as FFmpeg's fMP4 writer leaves that out. Apple TV's
  player read the playlists and then waited, never asking for a segment,
  until the app gave up after 45 seconds and asked for a transcode. The
  copy now drops the Dolby Vision metadata (`dovi_rpu=strip`) and plays as
  the HDR10 or HLG film it carries; profile 5, which has no such picture
  underneath, is unchanged.
- **A remux that fails to start is transcoded on the server.** A remux
  with a transcode to fall back on now gets 15 seconds (not 30) for its
  first segments. If FFmpeg fails or writes nothing in that time, the
  same request starts the transcode and logs `playback: remux failed to
  start, transcoding instead`, rather than answering with an error the
  player then retries. Members: 4K Dolby Vision films (Elf, for one) should
  start on Apple TV in seconds and in 4K HDR, rather than after a 45-second
  wait in 1080p.
- **A channel whose source switches provider keeps playing.** When
  Dispatcharr switched a channel to another provider (a failover or a
  fail-back), whose clock differs, the server restarted the channel once as
  it should. But Dispatcharr replays the seconds before the switch to the
  new connection, so the restarted channel met the same jump again a second
  later, the restart limit refused it, and the channel stalled for most of a
  minute. A restart for a jump now skips that replay and starts at the first
  keyframe on the new clock, so one switch costs one restart. The log says
  `live restart is past the jump` with `skipped_replay`. Members: a channel
  that switches source mid-watch pauses for a moment instead of stalling.

## 1.19.1 (2026-12-13)

Preferred audio and subtitle languages (older apps get the profile's or the
device's language instead of the file's default track), HE-AAC channels on
Apple TV again, a busy channel that says so and retries, a faster
converted-channel start, and a Help link in Settings.

No database changes: rolling back to 1.19.0 by digest works. Nothing to set.

- **HE-AAC channels play on Apple TV 1.0.1 again.** The
  Apple apps ask for a channel's raw stream but never say they decode
  HE-AAC, so an HE-AAC channel got the converted ticket, whose fMP4 HLS the
  tvOS app's live ingest refused at once (build 261211.2147 and
  earlier). The apps' engine decodes HE-AAC v1 and v2 from the raw
  MPEG-TS, so a `tvos` or `ios` ticket for such a channel now carries
  `raw_url`. AAC Main still converts. Members: on Apple TV, channels that
  said "Live source unavailable" for this reason play again.
- **Where a channel's start waits.** The `probed` log line for a channel now
  splits the probe into its steps, each the time since the one before:
  `to_request` (FFprobe starting), `to_answer` and `to_first_byte` (the
  provider's wait), `to_join` (finding a picture to start from), and
  `join_found`. What's left of `took` is FFprobe's own work. Nothing changes
  for members.
- **A converted channel's first segment is one second.** A channel the
  server encodes (for a player that can't decode its video) asked FFmpeg for
  a one-second first segment, but placed its first keyframe after two
  seconds at 30 frames a second, so the first segment waited two seconds of
  the broadcast. The encoder now places a keyframe at one second too. That
  saves up to a second on these starts once the channel arrives in real time.
  The playback fixtures' converted channel (`live-encode`) is remade. Members:
  a converted channel can start up to a second sooner.
- **A busy channel says so.** When a channel's source refuses it because
  every connection it may open for the channel is in use (Dispatcharr's
  "maximum connection limits reached", or a user's stream limit), the play
  answers 503 `channel_busy` with `Retry-After: 5` instead of
  `source_unavailable`, both when the channel is probed and when its
  remembered probe skips that. The web player shows "All connections for
  this channel are in use. Trying again…", asks again every 5 seconds for
  about a minute, then suggests stopping the channel on another device or
  trying again later.
  - Members: a channel that is in use on other devices says so and tries
    again by itself, instead of "Live source unavailable".
- **Preferred languages, up to four each.** Each person can list up to four
  audio languages and four subtitle languages in order (Settings, Playback):
  films, episodes and channels start in the first one they have. Subtitles
  gain a third choice, "Only when the audio isn't one of my languages". The
  web player picks tracks the same way and names every track by its language.
  `/api/v1/me/preferences` adds `audio_languages`, `subtitle_languages` and
  `subtitles: "auto"`; `audio_language` and `subtitle_language` stay as the
  lists' first entries, so older apps keep working. `POST /api/v1/playback`
  takes the lists and `subtitles` too (server/README.md, Versions).
  A play that names no language at all (apps released before the lists)
  gets the profile's audio languages, else the device's `Accept-Language`,
  instead of the file's default track.
  - Members: a film whose first sound track is French plays in English for
    an English speaker, on the Apple TV app already installed too.
- **Help.** Settings › About has a Help link that opens the help pages on
  reeltinee.app: short answers about signing in, live TV, picture and sound,
  kids profiles and privacy, with the steps for each device.
  - Members: Settings › About has a Help link to reeltinee.app/help.

## 1.19.0 (2026-12-12)

Households and profiles in the database (switched off), the web app's
sections matching the apps, Home's new default order with Favorites,
featured lists and Collections, team logos and finals on the web, progress
for shared sources, and a server restart that no longer signs anyone out.

**Upgrading:** migration 27 is **not additive** (a contract migration):
every account becomes its own household with one profile, and what was kept
per account moves to the profile. Back up first (stop the server and copy
`reeltinee.db` and `secret.key`, or take a Postgres dump), then restart
every server into 1.19.0 at once. 1.18.0 and older refuse the migrated
database, so a rollback means restoring that backup with the previous
image; it can't roll back by digest. Migration 28 is additive. Profiles
stay off: `REELTINEE_PROFILES` is unset by default, `GET /api/v1/server`
lists no capabilities, and members see no change from the schema.

- **Home's live cards in one request.** `GET /api/v1/channels/now?refs=a,b,c`
  answers several channels' now and next at once (up to 100, keyed by the
  ref as asked, each source's guide read once; `server/README.md`). The web
  app's Home asks for Continue Watching's and Your channels' channels with
  it, instead of one request per channel, on opening and on each timed
  refresh. Apps can switch to it; the one-channel route stays.
  - Members: Home's live cards fill in with one request instead of one per
    channel.
- **Web Home: channels without guide data are in Your channels.** A channel
  whose guide has nothing on now was left out of Home, so a Live-only server
  whose channels have no guide data showed "Nothing to watch yet". Your
  channels now shows such a channel by its logo and name ("Watch live", or
  what comes next when the guide knows), and it plays. Continue Watching's
  live cards are still those with something on.
  - Members: channels without a TV guide show under Your channels on Home
    and play from there.
- **Web: a server restart no longer signs anyone out.** Only the server
  saying the session is over (a 401) sends the web app to the sign-in page.
  A refresh that can't reach the server or gets a 5xx is tried again: at
  start-up a few times, then every 15 seconds behind a notice; during use the
  request fails as unavailable and the timed refresh tries again.
  - Members: when the server restarts, the web app says it isn't answering
    and picks up where they were once it is back, instead of asking them to
    sign in.
- **What every play delivered, in the log.** `playback: ticket ended` now
  says how long the ticket lived (`after`) and what it delivered (`segments`
  for a stream the server makes, `bytes` for a direct play), so a tune that
  served one segment and died can be counted apart from a play that ended.
  Nothing changes for members.
- **A test that failed now and then.** The followed-series notification test
  counted an episode as new again when a second passed between two checks,
  most often on Postgres. Its episode times are now fixed. Nothing changes
  for members.
- **Details keep progress for sources without their own.** A film or episode
  from a source that keeps no watch state (Xtream VOD, M3U and other shared
  sources) now shows its resume point and played mark on its details page,
  read from Reeltinee's own watch state, where playback and Mark played write
  them. The details' Play then resumes where Continue watching does.
  - Members: a movie Home shows 12 minutes into also resumes at 12 minutes
    from its page, and Mark played stays marked when you come back.
- **A show's page offers the episode Home does.** The web app's series page
  used only Continue watching: with no episode partway it offered the first
  episode, even when Home offered the next one. It now follows Home's order
  (the episode partway, then the next episode, then the first episode) and
  opens on that episode's season.
  - Members: a show Home offers **Next episode: S1 E2** for offers the same
    on its page, not episode 1.
- **Favorite channels no longer crowd out saved titles on Home.** Home's
  Favorites row held the newest 20 favorites of any kind, so about 20
  channels starred after a film pushed the film (and the web's **See all**
  tile) off the row. The row now holds up to 20 films, shows and episodes
  and, apart from them, up to 20 channels, in the same order.
  `GET /favorites?kind=` still lists all of them.
  - Members: a movie you saved stays in Home's Favorites after you star
    more channels, and See all stays with it.
- **Web: a removed favorite leaves the Favorites grid at once.** The web app
  showed a paged list it had loaded in the last 5 minutes without asking the
  server, and adding or removing a favorite didn't forget the Favorites
  lists. Now it does (and the Movies and Shows landings' favorites count),
  so coming back to them asks the server.
  - Members: remove a movie from Favorites, press Back, and it's gone from
    the Favorites grid.
- **Playback fixtures for every client.** For each way the server can deliver
  a stream (a direct file, copied, audio converted or encoded HLS for the
  library and for channels, a channel's own HLS passed through, raw ingest,
  and catch-up copies for the engine), `server/internal/playback/testdata/fixtures`
  holds what a player gets, made by the server's own sessions and FFmpeg
  arguments. The web, Android and Apple apps' tests play them through their
  real players. The server's tests fail when a delivery mode has no fixture,
  or when the server writes other FFmpeg arguments than a fixture was made
  with. The session log now names each session's delivery mode. Nothing
  changes for members.
- **Households and profiles in the database.** Every account becomes its
  own household with one profile, and everything kept per person (watch
  history and progress, favorites, recent channels, preferences, the PIN,
  downloads, notifications, followed series, Keep requests) now belongs to
  the profile. Nothing changes for anyone yet: each session runs as its
  account's one profile (`server/docs/profiles.md`). **Upgrading:** migration
  27 is not additive. Back up first (stop the server and copy
  `reeltinee.db` and `secret.key`, or take a Postgres snapshot); restart
  every server into the new release at once; an older release refuses the
  upgraded database, so rolling back means restoring that backup with the
  previous image.
- **Profiles: switching, PINs and the kids lock, built in and switched off.**
  The server now answers the nested-profiles endpoints of `docs/profiles.md`
  (list, switch, add, change and remove profiles, a grown-up's PIN for
  another, the grown-up PIN check), `GET /me`'s household, profile,
  permissions and grant, TV pairing for the whole household or kids only,
  and the kids lock: leaving or signing out of a kids profile takes a
  grown-up's PIN, and a kids profile can't manage profiles, PINs, devices,
  pairing, recordings, Keep, problem reports or admin pages. Kids limits
  follow the profile, recordings belong to the household, a server admin can
  narrow a household's sources, and only a login's default profile shares
  watch history with Jellyfin or Emby. All of it stays off, and nothing
  changes for anyone, until `REELTINEE_PROFILES=true` lists the `profiles`
  capability in a later release.
- **Groundwork for profiles in a household.** `GET /api/v1/server` now lists
  `capabilities`, the optional features a server has switched on (none yet).
  `server/docs/profiles.md` is the contract for nested profiles (households,
  profiles, switching, the kids lock and TV grants) that the server and the
  apps are building against, with example answers in
  `server/docs/profiles-fixtures/`. Nothing changes for anyone until the
  `profiles` capability is switched on in a later release.
- **Profiles in the web app, ready for when profiles are switched on.** With
  the server's `profiles` capability, the web app asks "Who's watching?" when
  it opens (once per browser session, and again after about 4 hours away if
  you turn that on), with a PIN for a grown-up who has one and a grown-up's
  PIN to leave a kids profile. The header shows your profile's picture and
  first name, opening Switch profile, Manage profiles and Account. Settings ›
  Profiles lets any grown-up add a profile, rename it, pick one of twelve
  pictures and a color, set a kids profile's limits and set another
  grown-up's forgotten PIN. Switching stops playback and reloads as the new
  profile, and the browser's other tabs follow. Pairing a TV asks whether it
  is for the whole household or the kids only. On a kids profile, Settings
  and signing out need a grown-up's PIN, and Record, Keep and problem
  reports are hidden. Without the capability nothing changes.
- **The web app's sections match the Apple TV and iPhone apps.** The top bar
  (and a phone's bottom bar) is Home, Live TV, Movies and Shows, with search
  and a Settings gear at the right; there is no person menu, as the web app
  has one person per sign-in. The Library page is gone: Movies and Shows
  each open on their own genres, Coming soon, Stream now shelves and
  decades, with All movies (or All shows), sort, Unwatched, Favorites and
  decade filters. Old Library addresses lead to Movies or Shows.
- **Favorites, featured lists and Collections on Home in the web app.**
  Home's Favorites row shows the first eight and a See all tile that opens a
  new Favorites page: every favorite film and show, with All, Films and
  Shows chips. Movies' and Shows' Favorites filter lists every favorite of
  that kind, not Home's twenty. Home now draws the Featured lists and
  Collections rows the apps already had, in the order set in Settings ›
  Home rows.

- **Team logos and Finals in the web app's Sports.** Game cards, the games
  to come, the game panel and Home's Games on now show each team's logo where
  the server has one (initials on the team's color where it doesn't), and a
  Finals row lists the games over in the last day, most recent first. A final
  plays from the start on a channel whose archive has it. With Hide scores on,
  a final shows no score and says Ended, not Final.

- **Home leads with what you'd want on opening the app.** The default order of
  Home's rows is now Continue watching, Favorites, Ready for you, Games on
  now, your recent and favorite channels, New films, New episodes, Because
  you watched, the library's featured lists, Trending, then Unfinished
  series, Your channels, Collections, Top rated and Today's pick. Favorites
  sits second because the apps' My Library tab goes away: your favorites
  live on Home, with a See all page, and in Movies' and Shows' Favorites
  filter. Two new rows,
  `featured_lists` (curated lists such as an MDBList list a media server
  tags as a shelf) and `collections` (box sets and franchises), let the Apple
  TV and iPhone apps show those on Home rather than in the Library, and a
  person can move or hide them in Settings › Home rows on any device. Anyone
  who saved their own order keeps it. `docs/client-api.md` lists the ids.
- **Newer Go modules and build images.** go-oidc 3.22.0, x/crypto 0.61.0,
  x/text 0.45.0, modernc SQLite 1.64.0 and their dependencies; the Go 1.27.5
  build image's current digest; Node 26.15.0 (LTS) for the web build.
- **Newer web app packages.** Preact 11.3.0, hls.js 1.7.5, Vite 8.4.2,
  ESLint 10.17.0, jsdom 31.2.0, typescript-eslint 8.75.0 and the brand fonts'
  5.3.1 packages.

## 1.18.0 (2026-12-11)

Team logos and finals in Sports, Send Log, Channels & guide follow-ups, an
arm64 image, the security review's fixes and Go 1.27.5.

**Upgrading:** migrations 24, 25 and 26 are additive (new tables only), so
1.17.2 runs on a database 1.18.0 migrated, and the release rolls back by
digest to 1.17.2. New optional setting: `REELTINEE_LOG_KEEP_DAYS` (14 days by
default). Team logos are fetched from `a.espncdn.com` over HTTPS; where the
server can't reach it, the apps show the team's initials instead.

- **Collection pages open on a hero band.** A Jellyfin or Emby collection's page
  now shows its wide artwork behind the name, the count and the collection's
  description, the way a title's page does. A collection without artwork of
  its own borrows its first title's; one with none keeps the plain header.
  `GET /api/v1/collections/{ref}` gains `backdrop` and `overview` (absent
  when there is none), so the apps can show the same.

- **Web: consistent with the apps' design spec (reeltinee-ios `docs/design.md`).** On a phone,
  Live TV's segments wrap under the title instead of cutting it to "L…". Home's first row is
  "Continue watching" in sentence case, as the server and every other row spell it. An error's
  Try again is at least 24 px tall.

- **Team logos in Sports.** Games the scores source covers now carry each
  team's logo (`logo` on a team in `GET /api/v1/sports` and
  `/api/v1/sports/teams`), served by the new member endpoint
  `GET /api/v1/sports/logos/{dir}/{name}.png?size=64|128|256`. The server
  fetches logos itself from ESPN's image CDN (`a.espncdn.com`, https), only
  at its team-logo path for the leagues it reads; no address from a request
  is ever fetched, redirects off that pattern are refused, and a logo must
  be a PNG of at most 1 MiB and 2048 pixels a side. Logos are scaled to the
  size asked for and kept in the image cache for a week; one that can't be
  had is a 404 with a transparent placeholder (the apps draw the team's
  initials). **Production:** the server needs egress to `a.espncdn.com:443`.

- **Finals in Sports.** `GET /api/v1/sports?finals=1` adds `finals`: the
  games over in the last 24 hours, most recent first (at most 40), those
  your channels showed (with each channel's catch-up when the game can be
  played from the start) and your followed teams' finished games. Without
  `finals=1` the response is unchanged.

- **Sports sits under Live TV on a computer too.** The web app's top bar no
  longer has a Sports tab; Sports is the third part of Live TV beside Guide
  and Recordings on every screen size, as it already was on a phone.
  `/sports` still opens it.

- **New Dispatcharr channels can be recorded at once.** A channel added in
  Dispatcharr after Reeltinee last read its channel list (kept 10 minutes)
  couldn't be recorded, and its recordings showed no channel, until that
  list expired. A lookup that misses now reads the list again (at most every
  30 seconds).

- **A corrected guide address takes effect right away.** Changing an
  extra guide's address while a download from the old one was still running
  installed the old address's guide as fresh when that download finished,
  so the new address wasn't read until the guide's next refresh (hours). The
  old download is now dropped and the new address is read at the next
  check.

- **Search finds your titles in a large household.** A search whose word
  matches more than 2,000 titles across the whole server (often because of a
  big IPTV catalog someone else has) could return only the titles that start
  with that word, leaving out a person's own matches elsewhere in a title
  ("Big Love" for "love"). Only the titles a person may see now count, and
  the wider search looks only among them.

- **Faster Home and channel groups on large libraries.** A person's watched
  list (used to hide watched titles on Home) reads only their own history
  instead of every user's (119 ms to 3 ms with 20 users of 5,000 entries),
  and Settings' channel groups count every group's channels in one pass over
  the catalog instead of one pass per group (about 500 ms to 20 ms with 40
  groups over 20,000 channels; 5 s before with 100,000).

- **Raw AIOStreams metas for admins.** `GET /api/v1/admin/sources/{id}/raw?ref=…`
  shows the addon's Stremio meta for one of an AIOStreams source's items
  (a season's or episode's is its series'), fetched fresh and as sent, with
  the manifest URL's base, path and its UUID and configuration segments
  replaced by `[redacted]` wherever they appear. It lets an admin check
  which keys AIOStreams sends (`releaseInfo`, `status`, `links`, per-video
  `season`). Admins only; other source kinds answer `not_supported`.

- **Send Log.** Settings has a new About page with Send Log: the web app
  sends this device's setup and recent log to the member's own server, with
  an optional note, and shows a short code (such as `K7QM-4ZTX`) to tell the
  admin. Tokens, signed URLs, passwords and credentials in URLs are taken out
  on the device before sending, and again on the server. Admins find, read,
  download and delete the logs under Settings, About, Sent logs
  (`/api/v1/admin/diagnostics/logs`). A log is at most 512 KiB, a member
  sends 3 at once and then one every 10 minutes, and each is kept for
  `REELTINEE_LOG_KEEP_DAYS` (new, 14 days by default). Migration 0025
  (additive) adds `diagnostic_logs`. The Apple TV, iPhone and Android apps
  follow.

- **arm64 image.** The container image is now multi-arch: the same tag
  pulls a linux/arm64 image on a Raspberry Pi 4 or 5 (64-bit OS) or an ARM
  NAS, and linux/amd64 elsewhere. On arm64, FFmpeg keeps VAAPI and every
  software encoder Reeltinee uses but has no NVIDIA, Intel Quick Sync, AMD
  AMF or libplacebo support, so conversions run on the CPU. CI starts the
  arm64 image as an unprivileged user, serving the web app and running
  FFmpeg, before a release publishes it. The FFmpeg image is rebuilt from
  the current `ffmpeg/` tree for both architectures; FFmpeg's version
  (9.0.2) and configuration on amd64 are unchanged, and its Debian
  libraries are trixie's current ones.

- **M3U channels keep their favorites and recordings when a provider
  rotates its tokens.** An M3U channel's ID now comes first from the
  stream's own ID in its URL (Dispatcharr's stream uuid, or an Xtream live
  stream's number), then its `tvg-id`, then its `tvg-name` and
  `group-title`, and only last from a hash of its URL. A rotated token or
  password, or a new guide assignment in Dispatcharr (which changes the
  `tvg-id`), used to give channels new IDs and orphan their favorites, views,
  resume points, hidden choices, lineup edits, guide matches, recordings
  and series rules. The first index of each M3U source after the upgrade
  moves all of those from the old IDs to the new ones, once (logged as
  `catalog moved item IDs`); migration 0024 (additive) records it. Rolling
  back past this release leaves those choices under the new IDs, where the
  older server can't see them.

- **Channels & guide follow-ups.** In Match channels, a guide suggestion
  can be dismissed (`POST /admin/guide/suggestions/dismiss`), and it stays
  dismissed when the matcher runs again; a different guide channel
  suggested later for the same channel still shows. Migration 0026
  (additive) adds the table. The Source groups table gains a Decided by
  column (the rule, the source's default, review, channel edits, or
  several). A channel's page offers the matched guide channel's logo for
  every matched guide, the source's own included, from the channel itself
  (`guide.icon`). A per-source index schedule now applies as soon as it's
  saved, counted from the source's last run, instead of after its next run.

- **Cast photos.** Title details list the cast and directors with their roles
  and photos (`people`), from Jellyfin and Emby, for the apps' round cast
  photos; `cast` and `directors` stay as they were.
- **Channel and trending Home rows.** A person's Home rows (`home_rows`)
  now include Recent channels, Favorite channels, Trending movies and
  Trending shows, after Continue watching, for the Apple TV and iPhone apps;
  the web app doesn't draw them yet.
- **Web: saving Home rows keeps the other devices' choices.** The web app
  left out the rows it doesn't draw (the four above, or any a newer server
  adds) when it read the list. Saving it in Settings then put them back,
  shown, at their default places, losing what was chosen for them on Apple
  TV or iPhone. It now keeps every row the server lists and saves the list
  whole. Settings lists the four apps' rows, marked "On Apple TV and
  iPhone", to order or hide here too.
- **Dependencies:** the web app type-checks with TypeScript 7.0.2, the native
  compiler (`@typescript/native`). typescript-eslint has no TypeScript 7
  support yet, so `typescript` is TypeScript's side-by-side package
  `@typescript/typescript6` 6.0.2 for lint only.
- **Web: typing in Follow teams no longer closes it.** Backspace in the
  sheet's "Find a team" search closed the sheet, and Left and Right moved
  the focus instead of the caret; they edit the text now, and Escape still
  closes it.
- **The web app's first load is smaller.** The player and the settings
  pages are now their own chunks: the code every page loads drops from
  505 kB to 205 kB (152 kB to 67 kB gzipped). The player's chunk is fetched
  once the first page is idle, so pressing play doesn't wait for it. A tab
  left open across an upgrade, whose old chunks are gone, offers a reload
  instead of a blank page.

- **Security review fixes.** A disabled account's sign-in with the right
  password now answers as a wrong one does (401 `invalid_credentials`, not
  403 `account_disabled`), so a guess no longer learns the password is right.
  A member the OIDC provider has refused can no longer fetch offline-download
  files by an earlier signed URL.

- **Xtream catch-up URLs are redacted in logs.** An Xtream archive URL
  (`/timeshift/USER/PASS/...`) quoted in an error, when a provider refused
  or timed out a catch-up play, logged the account's username and password;
  they are now hidden like `/live/` URLs' are.

- **Tighter outbound address checks.** The recorder's FFmpeg now reads only
  over http from the relay, with the same protocol and demuxer lists as
  playback, so a channel's stream can't make it open files or other URLs
  past the relay. IPv6 addresses that carry an IPv4 one (NAT64
  `64:ff9b::/96`, 6to4, IPv4-compatible) are checked as that IPv4 address,
  so they can't reach loopback, link-local, metadata or private addresses.
  An extra guide's server can no longer redirect a guide fetch into the
  LAN: a private address is allowed only where the guide's own URL points.

- **Built with Go 1.27.5.** Fixes GO-2026-6859, an HTTP/1 server crash
  from a race in `net/http`'s `MaxBytesReader`, which the server uses for
  every request body (fixed in 1.27.4), and GO-2026-7038, GO-2026-7049,
  GO-2026-7051 and GO-2026-7052 in `net/http`, HTTP/2 and `encoding/json`
  (fixed in 1.27.5). Server CI now runs `govulncheck`.

- **Request bodies have 30 seconds to arrive.** A JSON body sent a byte at
  a time (no sign-in needed for `POST /api/v1/auth/login`) could hold a
  handler and its connection open indefinitely; it now fails after 30
  seconds with a 400. Media streams and uploads are unaffected.

- **Search is rate limited, and kids profiles see less past their rules.**
  Each member may search about once a second, with a burst of 60 for search
  as you type (then 429 `rate_limited` with `Retry-After`), and at most 64
  sources' searches run at once server-wide, so a script can't flood the
  household's Jellyfin, Emby or AIOStreams accounts. A kids profile's live
  failover no longer plays a backup channel outside its live categories, and
  its Up next no longer shows an episode rated above it (as season lists
  already didn't).

## 1.17.2 (2026-12-10)

No migration and no new setting; rolls back by digest to 1.17.1 (or 1.17.0).

- **Rewind live TV in the Reeltinee engine.** On a channel, the web's
  Reeltinee engine now rewinds within what the server keeps of the channel
  (its raw ingest's last 120 segments: about two minutes, up to four on
  channels with a keyframe every 2 seconds), as the browser's player and the
  apps already do: back 10 s and forward 30 s, the scrub bar over that window,
  the "behind" time and Jump to live, and ←/→ on the keyboard. Forward
  stops where the engine plays live, a few seconds short of the newest
  segment. A pause longer than the window resumes live. The engine reads
  the raw playlist every 5 seconds to follow the window; the server is not
  asked to seek. An engine build from before this plays live at its edge,
  as before.

- **The Reeltinee engine plays on a mono output.** A browser whose sound
  goes to a single speaker, or to a Bluetooth headset in call mode, refused
  the engine's stereo ("Audio destination exposes 1 channels, not 2") and
  fell back to the browser's player; the engine now sends stereo there and
  the browser mixes it down. 5.1 and wider still fall to stereo first, as
  before.

- **Streamed shows are marked and shelved like streamed films.** A series
  in a Jellyfin or Emby TV library of STRM files (such as the Discover
  Shows catalog) now carries the STREAM mark, as do its seasons and
  episodes, and appears in the Library's Stream now shelves, including a
  tagged source BoxSet's shelf: a series' own folder isn't a STRM file, so
  Reeltinee reads its episodes' paths when indexing, and a series counts as
  streamed when every episode is. It stays out of Recently added, isn't
  offered for offline, and Keep in the library asks Seerr for the show.
  Such a library's series with no episode yet is left out until it has
  one. Indexing reads one episode of every other TV library to tell it is
  a library of files.

- **Catch-up opens more reliably, and a program started over opens
  sooner.** An archive minute that begins with pictures nothing can decode
  yet (H.264 without its SPS and PPS until long after) used to fail every
  time after 30 s; the server now checks the start of each archive request
  as it opens and, for such a minute, asks for the minute before instead,
  once, on a first open and on a seek alike. A program started over begins
  at a whole minute of the channel's clock, a minute or two short of the
  edge, so the server no longer reads up to a minute of archive before the
  first picture, and its first run always reuses the archive request the
  probe opened. An archive the provider (or Dispatcharr) has no connection
  free for (503) is now answered 503 `busy`, not 502. Each open logs
  `playback: catch-up archive opened` with how long the archive took to
  answer and to send its first bytes.
- **An intro auto-skip no longer plays the intro first:** in the web app's
  built-in player, a converted episode whose intro is skipped by itself
  still played up to a second and a half of the intro, with its sound,
  under "Seeking..." (longer on a slow server). The skip comes as the play
  starts, before the video is playing, and the hold waited for it to play;
  and on some runs hls.js's interstitials controller (the server sends no
  interstitials) played the video again just after the hold paused it. The
  picture now holds from the skip itself until the jump lands, that
  controller is off, and a play from elsewhere during the wait is paused
  again. Pausing during the wait keeps the video paused after the jump.
- **Catch-up and start over open in about 3 s, not about 15.** A provider's
  archive (through Dispatcharr) is answered as a whole file with a length
  and byte ranges, so the probe treated it as seekable: it read the end for
  the duration and the start again, opening the archive three to eight
  times at a second or more each, and FFmpeg did the same as it started,
  its extra requests going to the provider beside the one the server held
  for it. Both now read an archive once, from its start.

- **Sports scores fall back to the leagues' own feeds.** When ESPN's
  scoreboard can't be read for the NHL or MLB, Reeltinee reads that
  league's own free public feed instead (api-web.nhle.com for the NHL,
  statsapi.mlb.com for MLB; no key, for personal, non-commercial use), and
  matches its games to the guide the same way. Each fallback is logged as a
  warning. Settings › Server › Sports scores now has a Last read list that
  says where each league's scores came from, and when. Quick stats stay
  ESPN's, so a game scored from a league's own feed shows none. NBA has no
  fallback: its own scoreboard serves only today's games and refuses
  clients that aren't browsers. API: `status` in
  `GET /api/v1/admin/settings/sports`. A server that limits outbound hosts
  needs api-web.nhle.com and statsapi.mlb.com allowed.
- **Offline copies show their real progress:** on a server whose GPU
  converts faster than it uploads to S3, a copy's progress sat at a few
  percent for many minutes while the rest of the film uploaded, and a copy
  deleted meanwhile kept uploading until it was all up. Progress now moves
  with the uploads (written at least every 2 seconds), and a deleted copy
  stops within seconds. The conversion waits when 30 finished segments are
  waiting to upload, so the scratch disk holds a few minutes of the copy, not
  the whole film.
- **A stuck copy fails instead of hanging:** a copy whose conversion writes
  nothing and whose uploads don't move for 5 minutes stops. A segment upload
  that takes more than 2 minutes also stops the copy. After three tries, the
  member sees the copy as failed, with a reason, and can try again. The
  server logs FFmpeg's last lines with the failure.

- **Reconnecting after a server restart no longer stops on a streamed copy
  that won't open again.** When the player asks again for a streamed copy
  the server chose for it (prefer streamed copies) and that copy is no
  longer listed or its source doesn't answer, the server now chooses again
  instead of answering 404 or 502: the next streamed copy that plays
  without a conversion, else the owned copy. A streamed copy the player fell
  back on tries the next streamed copy. In the browser, a play request the
  server fails while reconnecting (a 404 or 5xx) is asked again on the same
  schedule (0, 3, 5, 10, 20 and 30 seconds, for up to 5 minutes, then
  **Try again**), and a streamed copy the server chose is let go of so it
  chooses again; a refusal (403, say) is still the error at once.
- **A play that takes an offline copy's conversion slot waits for that
  conversion's FFmpeg to exit** (at most 3 seconds) before starting its own
  encoder, so the GPU never holds both encoder sessions at once. This
  matters on a GPU whose encoder session limit equals the server's
  conversion limit.

- **Removing a series rule recorded by Dispatcharr's DVR removes it there
  even after the channel's guide mapping changed.** Reeltinee now lists
  Dispatcharr's series rules and also removes an exact-title rule for the
  series pinned to the channel, whatever guide ID it was made under; before,
  a rule made before the channel was remapped or overridden stayed in
  Dispatcharr and kept recording. New rules also name the guide source of
  the channel's EPG data (`epg_source_id`), so a guide ID that two sources
  share picks the channel's own. Servers recording with Reeltinee's own
  recorder are unaffected.

## 1.17.1 (2026-12-10)

No migration and no new setting; rolls back by digest to 1.17.0.

- **Sports scores work again.** ESPN's scoreboards stopped answering a
  range of days, so with ESPN scores on, every league showed "the last read
  failed". Reeltinee now asks for one day at a time (yesterday to tomorrow,
  in UTC) and joins them; a day that fails leaves the others, and a failed
  read is logged as a warning naming the league.
- **Seeking in a converted play holds the picture:** in the browser, while a
  seek waits for the server (an intro auto-skip early in a conversion, say),
  the picture now pauses behind a spinner instead of playing on, with its
  sound, under "Seeking...", and plays on once the jump lands. A video you
  paused stays paused. The controls and Up next count the wait as playing.
- **No extra wait after the conversion:** the server answers a seek a little
  ahead of the conversion once it has written the target, and the player
  reads the playlist again at once, rather than on the browser player's
  4-second schedule. The wait is now the conversion's own. Apps that jump as
  soon as the server answers now land there too.
- **Hide and reorder the guide's categories, for each person, on every
  device.** Settings › Live TV › Guide categories moves a category up,
  down or to the top and hides it; the guide's category row has an Edit
  categories link to it. The order and the hidden ones follow the person to
  every device: the server applies them to the category list, so the apps
  show them too. Hiding a category only takes it out of the category list;
  its channels stay in All channels and Search. API: the `guide_categories`
  preference and `GET /api/v1/categories?all=true`.
- Settings, Playback, How subtitles look: a size (Small, Medium, Large or
  Extra large) and a background (none with a shadow, a translucent box or a
  solid box) for text subtitles and closed captions, with a preview. Each
  browser keeps its own, so a TV and a phone can differ. It applies in
  Reeltinee's engine and in the browser's player; picture subtitles keep their
  size. Medium on a translucent box is how they looked before.
- The web app's tests check Home, the guide, the player's controls, Settings
  and Sign in for accessibility problems with axe, so a new one fails the
  build.
- In the Live TV guide, each channel's name is a row header holding its play
  button, the way screen readers expect a grid.

## 1.17.0 (2026-12-09)

The sports view, Start over, Ready for you, offline downloads for the iPhone
and iPad, Because you watched and Today's pick on Home, DVR stop-and-keep,
live channels start sooner, usage signals and a first run for new members.

**Upgrading:** migrations 22 and 23 are additive (new tables only), so 1.16.1
runs on a database 1.17.0 migrated, and the release rolls back by digest to
1.16.1. New optional settings: `REELTINEE_LIVE_WARM`, `REELTINEE_METRICS_LISTEN`
(off by default), `REELTINEE_DOWNLOADS_*` (downloads on by default) and the
APNs keys for Ready for you pushes (`REELTINEE_APNS_KEY_FILE`,
`REELTINEE_APNS_KEY_ID`, `REELTINEE_APNS_TEAM_ID`; push stays off without
them).

- A Sports page lists the games on your channels, found in the guide with no
  outside service: what's on now, with every channel of yours that shows it,
  sharpest picture first, and what starts later today. Filter by live games,
  your teams or sport. On a phone it is Live TV's third tab.
- Follow teams (All teams…), and their games are starred and have a filter of
  their own. Hide scores is a no-spoiler switch: scores, stats and final
  results stay hidden, on every device, until you hold a game to reveal it.
- A "Games on now" Home row, after Your channels, when a game is on.
- Scores are off unless an admin turns on a scores source in Settings >
  Server: ESPN's public scoreboards, free and with no key, for the leagues
  picked. A game it covers shows its score, clock and quick stats.
- API: `GET /api/v1/sports`, `/sports/teams` and `/sports/stats`; the
  `sports_teams` and `sports_hide_scores` preferences; the `sports_now` Home
  row; `GET` and `PUT /api/v1/admin/settings/sports`. The sports view needs
  no migration.
- **Start over**: the program on now, on a channel whose
  provider keeps an archive, can be played from its start. The guide marks
  it `start_over`; once it has aired 2½ minutes, the web guide's details
  and the live player offer **Start over**. It plays like catch-up (pause,
  skip, seek) up to what has aired, and **Jump to live**, or reaching the
  end of what has aired, goes back to the channel. The server asks the
  provider's archive only up to now and asks again as the program goes on;
  a seek past what has aired is a 409 `not_aired`. Older players are
  unaffected (no migration).
- **Because you watched on Home:** Home shows the "Because you
  watched" rows again, last by default, on the web and in the apps. Each
  person can hide or move them in Settings, Home rows (the new
  `because_you_watched` row id); a hidden row isn't built. The rows now
  leave out films and series the viewer has finished, not only what they
  played lately.
- **Today's pick is back on Home** in the web app, as a wide card at the
  bottom by default: its backdrop, title, year, a line of the story and Play,
  without the old "changes daily" heading. Hide or move it in Settings, Home
  rows (the new `todays_pick` row id). A hidden Today's pick isn't built.
- **Settings changes on more than one server:** when Reeltinee runs as
  several servers on Postgres, two quick changes to the same person's
  settings (two Move up clicks in Settings, Home rows, say) could reach
  different servers at once, and one of them was lost. A change now holds
  that person's settings until it's saved. SQLite was never affected.

DVR: stop a recording and keep it (no migration).

- `POST /api/v1/recordings/{id}/stop` ends a recording in progress and keeps
  what was recorded, which then plays as "Recorded (stopped early)". It works
  with Reeltinee's recorder and with Dispatcharr's DVR. `GET /api/v1/dvr`
  says `stop: true`.
- Web Recordings: a recording in progress has Stop, which keeps it, and
  Delete, which asks first. It shows "Stopping…" until the server that
  records it has stopped. Against an older server it keeps the single Stop,
  which deletes.
- Guide (web): Stop recording on a recording under way keeps it, on a server
  that can stop. On an older server, its message now says the recording was
  deleted, as it was.
- Reeltinee's recorder, with several servers: a recording deleted while it is
  being stopped stays deleted, a delete or stop from another server wins over
  a start, a stop that arrives as a recording ends still settles it as
  stopped, and a recording stopped while nothing records it gets a finished
  playlist. Lists refresh as soon as a recording is settled.
- Stopping a recording the recorder no longer has answers 404.
- DVR stop-and-keep fixes: series rules are created under the DVR lock; a
  Dispatcharr rule is kept when its evaluation fails; stops honor the request's
  deadline; Reeltinee's recorder lets FFmpeg flush its last segment, and a
  delete on another server no longer holds up the schedule.
- Series rules recorded through Dispatcharr's DVR record again where the
  source sends channel numbers as guide IDs (Dispatcharr's Xtream output): a
  rule now carries the `tvg_id` of the channel's EPG data (after a channel
  override, where Dispatcharr has them), which Dispatcharr can resolve.

Live channels start sooner. For a channel nobody was watching, about half
the wait was the server's probe.

- The relay reads a channel once for its probe and the ingest after it, from
  the first picture that carries the codec's parameter sets. The ingest no
  longer opens the channel a second time, and starts with what
  the probe read.
- The channel's probe analyzes half a second instead of two, and decodes 30
  packets for captions instead of 120. One that leaves the picture's size or
  the sound's format unknown runs again for two seconds.
- The raw segmenter reading the ingest's copy from its start probes half a
  second instead of FFmpeg's default 5 seconds.
- The `playback: live ticket` line logs `took`, how long the start took.
- The next channel can be kept warm: the web app names the channels before
  and after the one playing, and the server probes them ahead of a channel
  change where a connection is free to spare (`REELTINEE_LIVE_WARM`: by
  default only on a source that knows its stream limit, such as an
  HDHomeRun).

Usage signals and a first run for new members (no migration).

- Apps say which app asks for each play (`client`, `app_version` on
  `POST /playback`), and the server logs both on every ticket. The web app
  sends `web` and the server's version.
- `REELTINEE_METRICS_LISTEN` serves usage metrics on a private port: plays by
  app and live or not, people who watched in the last 7 days, and people with
  no linked library. Counts only, no names. Off by default.
- A member whose media server account isn't linked sees "Your library isn't
  connected yet" on Home, and the server logs a line for the admin when they
  sign in. `GET /me` has a new `library` field.
- A new member gets a short first run on Home: pick favorite channels, pick a
  subtitle language, done. It shows once per person, on any device, only to
  someone who has watched nothing yet and has no favorite channels; Skip setup
  ends it. New preference `first_run_done` and `GET /me` field `new_member`.

**Ready for you** (migration 22, additive: four new tables an older server
ignores). Home has a new row after Continue Watching, Ready for you, and the
Home tab shows a badge with how many things are new:

- a title you asked for with Keep is now in the library (checked at Seerr, as
  you, every 15 minutes);
- a recording you scheduled finished (not one that failed or that you stopped
  yourself);
- a series you follow, meaning one you favorited, has a new episode (checked
  every 30 minutes; several at once are one item).

Opening Home clears the badge, and each item can be dismissed. Items stay for
14 days. The row can be hidden or moved like the other Home rows. With an APNs
key set (`REELTINEE_APNS_KEY_FILE`, `REELTINEE_APNS_KEY_ID`,
`REELTINEE_APNS_TEAM_ID`), each new item is also pushed to the iPhones and
iPads that allowed notifications. New API: `GET /api/v1/me/notifications`,
`POST /api/v1/me/notifications/seen`, `DELETE /api/v1/me/notifications/{id}`,
and `PUT`/`DELETE /api/v1/me/push-devices/{token}`; `GET /api/v1/home` ends with
a `ready_for_you` row.

Offline downloads for the iPhone and iPad app. Migration 23 adds the
`downloads`, `download_files` and `download_denied` tables on both backends
(additive, so 1.16.1 runs on it too).

- Members save films and episodes from their own Jellyfin or Emby library for
  offline ("Save for offline"): the server makes a lighter 720p or 1080p copy
  on the GPU, the app keeps it in its own sandbox for 30 days after it last
  connects, and positions watched offline come back with it. Live TV, IPTV
  and streamed titles can never be saved. Admins turn downloads off, or off
  for one member, under Settings, Downloads; either takes the copies off
  devices at their next connection. A copy being made gives its GPU slot to
  anyone who starts watching.

New settings: `REELTINEE_DOWNLOADS_*` (on by default; see the README).

Smaller fixes:

- **Picture subtitles use less memory in the browser:** a PGS, DVD or DVB
  subtitle's cues were held about three times over (the cue's text, its
  picture and the key that spots a cue read twice). Each picture is now
  kept once.
- The first play in a browser measures the device's profile while the new
  player loads, instead of after it.
- The guide's Record buttons no longer ask for the whole recordings and
  series lists each time the hero moves to another program: one answer
  serves for 30 seconds, and scheduling or canceling a recording (here or on
  the Recordings page) asks again.
- The server reuses one HTTP client for an extra guide's channel logos,
  instead of making a new connection pool for each logo it fetches.

## 1.16.1 (2026-12-09)

No migration and no new setting; rolls back by digest to 1.16.0.

- **Auto-skip on a converted play:** in the browser, an intro that started
  converting (an E-AC-3 episode in Chrome, say) is now really skipped. The
  skip came half a second in, before the conversion had written the intro's
  end, so the jump stopped at 0:08, the rest of the intro played, and the
  "Skipped intro" notice showed anyway. A jump to a place the server is about
  to write now waits for it (up to 20 seconds), and the notice shows only
  once the jump has landed. This also fixes the Skip intro button and short
  seeks just ahead early in a converted play.

## 1.16.0 (2026-12-09)

Ready for more than one server on Postgres. Migration 20 adds the
`cluster_lease` table and a column to `cluster_plays` on both backends
(additive, so 1.15 runs on it too). Migration 21 adds the profile PIN
column (additive). Both roll back by digest to 1.15.0.

New setting: `REELTINEE_AUTO_SKIP_INTROS` (default `false`).

- **Auto-skip intros:** a new server setting, Skip intros automatically
  (`REELTINEE_AUTO_SKIP_INTROS`, also under Settings → Server), makes the
  players skip an episode's intro when playback reaches it, with a short
  "Skipped intro · Undo" notice, instead of the Skip intro button. Each
  person can turn it on or off for themselves in Settings → Playback, or
  follow the server. Seeking into an intro never skips it, and a series'
  first episode keeps its intro. The ticket says what to skip (`auto_skip`),
  so the iOS, tvOS and Android apps can follow the same setting.
- Seeking during a converted play in the browser's built-in player (an
  E-AC-3 episode in Chrome, say) no longer fails with "media sequence
  mismatch" or a 404 for the old run's segment: the player stops loading
  while the server restarts FFmpeg, and reloads the new run's playlist even
  when a second quick seek lands in it.
- A stopped play's last position is the one kept: a regular progress write
  still waiting on a slow library no longer lands after it and takes the
  viewer back, or undoes "played".
- Servers sharing a Postgres database: a server that lost the lead without
  noticing stops recording at its next write instead of writing over the new
  leader's; a change to the sources, the playback or agents settings or the
  lineup's guides reaches every server at once (and within a minute if the
  wake is lost); the admin's sessions list shows every server's plays, and
  Stop ends one wherever it runs; a play refused as busy ends the same user's
  silent plays on other servers too.
- **"Who's watching?" PINs:** each person can set an optional 4-digit PIN in
  Settings → Account (TV profile PIN). The Apple TV and Android TV apps,
  which can now hold several people's accounts on one TV, ask for it before
  switching to that person. The same PIN works on every TV, and setting it
  again here resets a forgotten one. A kids profile has no PIN and is never
  asked. The API adds `PUT /api/v1/me/pin`, `POST /api/v1/me/pin/verify` and
  `pin_set` in `GET /api/v1/me` (migration 21, additive).

Fixes from a three-model review of the web app (no migration).

- Signing out while the server can't be reached no longer leaves the session
  open behind the sign-in page: the next start ends it on the server before
  restoring anything.
- A list page that arrives after sign-out is no longer kept for the next person
  signed in on that browser.
- Seeking twice quickly in a converted film goes to the second place; an
  earlier seek's answer no longer cancels it.
- A downloaded subtitle file is read once, not again every 10 seconds.
- The subtitle search keeps the focus while it searches, so Back closes the
  search, not the player.
- The guide's Try again asks again for a later page that failed.
- A film's Favorite and Mark played show the latest answer on a revisit.
- The top bar starts clear on Home after passing through Live TV.
- The player draws again once a second rather than four times.
- Now and next builds only the two programs it returns.
- The README's limitations name Reeltinee's own recorder, Chrome's measured
  HEVC and the Android app.
- The Reeltinee engine no longer falls back to the browser's player after a
  channel change on an iPhone because the previous channel still held the
  page's sound. A new play waits up to 5 seconds for the sound to be handed
  over, then takes it (engine archive `5e1534e`).
- A past program (catch-up) starts in about half the time: the provider's
  archive is opened once, not twice, as a play starts. The server's first
  look at the archive is handed on to the play, which used to open it
  again and wait as long a second time (a slow archive took 20 to 50
  seconds to start, and sometimes failed).
- Settings' "Use the browser's built-in player" now switches a past program
  (catch-up) as it plays, at the same position, both ways. It used to change
  the setting and leave the play where it was.
- Library's Favorites lists every favorite, page after page, and the guide
  stars and filters every favorite channel. Both used to read Home's
  favorites row, which holds only the newest twenty of any kind. New
  `GET /api/v1/favorites` (`kind`, `limit`, `cursor`).
- Recent channels are kept for each person signed in on a browser, not for
  the browser, and Home's remembered now-and-next and backdrops end at
  sign-out.
- Home shows each channel's live card as soon as that channel answers, in
  row order, instead of waiting for the slowest.
- Starting a channel no longer waits up to 2 seconds while the server syncs
  with the recorder to offer Watch from the start: the lookup reads what is
  stored (`GET /api/v1/recordings?stored=1`).
- Coming back from the player to the guide finds the channel that was
  playing on a later page (up to 10 more pages).
- The phone's channel list draws only the rows on screen.
- A media request whose sign-in check fails at the database is a 503 to try
  again, not a 404 that ends the play.
- `/home` reads the favorites once rather than twice.
- A timed sign-in refresh that can't reach the server is tried again every
  30 seconds, rather than waiting for a request to fail.
- Preference changes made quickly one after another are saved in that
  order, so the server keeps the last one.
- The guide's grid follows window size changes when it first appears after
  a failed or empty answer.
- Going back to a Library filter or chip returns to where its page was
  scrolled, and a new one starts at the top.
- A guide page from several sources whose guides aren't loaded yet waits for
  the slowest source, not for each one in turn.
- Now and next reads only that channel's recordings and series rules.
- Home's cards asking for the same title's backdrop share one search, and a
  search that failed is tried again later rather than remembered as none.

## 1.15.0 (2026-12-08)

Migration 19 is additive (two new tables, `cluster_plays` and
`rate_limits`): older servers start on the migrated database and ignore
them. On SQLite this rolls back by digest as far as 1.12.1; on Postgres to
1.14.0, the first release that opens it. 1.14.0 reads the server key only
from `secret.key` on the data volume, so a server that moved its key to
`REELTINEE_SECRET_KEY_FILE` needs that file back in place before rolling
back. Nothing changes for a server on SQLite.

- **Servers sharing a Postgres database coordinate**
  (phase 2 of high availability). One leads the background work (catalog indexing, ratings, the
  DVR sync, Reeltinee's recorder, guide writes and matching, sweeps),
  holding a Postgres advisory lock, and another takes over within seconds
  when it stops. Requests on the others wake it. The stream, per-user and
  tuner limits, and the sign-in rate limits, count every server's. A
  user's new play on one server ends their oldest on another
  (`409 ticket_ended`). `REELTINEE_MAX_TRANSCODES` stays per server. One
  play can't move between servers yet, so keep running one server that
  takes requests. See [More than one server](server/README.md#more-than-one-server).
- **`REELTINEE_SECRET_KEY_FILE`:** the server key can come from a file,
  such as a mounted Secret, instead of `secret.key` on the data volume.
  Every server sharing a database needs the same key: copy the existing
  `secret.key` into the Secret, so sign-ins and signed URLs carry over.
- **Health:** on Postgres, `/healthz` (liveness) no longer checks the
  database, so a database failover doesn't restart the server and end its
  plays. `/readyz` now fails while the database doesn't answer, on either
  backend. On SQLite `/healthz` checks the database file as before.
- A recording deleted on one server while another records it stops there
  too, and what it wrote after the delete goes.

## 1.14.0 (2026-12-08)

No migration: SQLite stays at schema 18, so this rolls back to 1.13.0 by
digest. A Postgres database starts at the same version (18) and is migrated
alike from here on. Nothing changes unless `REELTINEE_DATABASE_URL` is set.

- **Postgres:** `REELTINEE_DATABASE_URL` keeps the database in Postgres 16+
  instead of SQLite, groundwork for running more than one server. SQLite
  stays the default and works as before. `reeltinee db copy` moves a
  database into an empty one (SQLite to Postgres, or back) in one
  transaction. CI runs every database test against both.
- Catalog dedup keys now separate their parts with U+001F rather than NUL,
  which Postgres text can't hold; the first index after upgrading rewrites
  those keys once.
- Releasing: database changes now follow expand, then contract. From
  migration 19 on, every migration is marked additive or contract, and a
  test refuses one that is neither, or one marked additive that drops or
  renames. A drop or rename lands a release after the code stopped
  using it, so the previous release can always run on the database.

## 1.13.0 (2026-12-08)

No migration: rolls back to 1.12.1 by digest.

- **Playback picks itself back up after a server restart** (web): when
  the server restarts, or a node fails over, the web player keeps the last
  frame up with "Reconnecting..." and starts again where it was, waiting
  0, 3, 5, 10, 20 and then 30 seconds between tries for up to 5 minutes.
  Before, it showed an error card with Try again. The same happens when a
  segment, the file or a progress report fails once the video has played
  and the server confirms it lost the play, and when the server is
  restarting as a play starts. A paused play the server lost waits for
  play, as after a long pause. The iPhone, Apple TV and Android apps
  recover the same way in their next releases.
- **API:** a playback ticket the server doesn't know (it restarted, or
  the ticket went idle) answers `410 ticket_gone` on every
  `/api/v1/playback/{id}` route, instead of `404 not_found`. Players start
  a new play at their position. A ticket ended on purpose answers
  `409 ticket_ended` for 6 hours, with a message to show, and players
  don't start again: the same account's newer play replaced it, an admin
  stopped it, or the viewer lost access. From shutdown on, the play
  request answers `503 draining` with `Retry-After`. A bad or expired
  signature is still `404`.
- **`/readyz`:** a readiness probe that answers 503 from the moment the
  server starts shutting down. `/healthz` stays the liveness probe. On
  Kubernetes, point readiness at `/readyz` and liveness at `/healthz`. Give
  the pod `terminationGracePeriodSeconds: 75`, since shutdown can take
  about 50 seconds while it writes the last positions and stops FFmpeg.
- **Seek bar previews on streamed copies:** a streamed copy of an owned
  film or episode shows the owned version's preview thumbnails when the
  two are as long, within 2 seconds. Until now a streamed copy, which
  "Prefer streamed" often picks, showed none. A copy whose length is
  further off gets none. The same length doesn't prove the same edit, so
  a release with a longer intro and shorter credits can still show
  previews a little early or late.

## 1.12.1 (2026-12-08)

No migration: rolls back to 1.12.0 by digest.

- The browse preview's `season_count` and `end_year` were missing for every
  show from AIOStreams (Discover), the source most series come from: they
  were only read from Jellyfin and Plex. A Stremio meta now gives the
  numbered seasons from its episode list and the end year from an ended
  run's `releaseInfo` ("2008–2013"). Stremio metas name no network, so
  `network` stays absent for them.
- AIOStreams genres no longer repeat: its metas send both `genres` and
  `genre` with the same names, and the item listed each twice.

## 1.12.0 (2026-12-08)

**Rollback:** migration 0018 runs (additive: it records which migrations
only add things). 1.11.x refuses a database with a newer migration, so
going back from 1.12.0 to 1.11.x means restoring the database from before
the upgrade as well as the old digest. Later releases with only additive
migrations roll back to 1.12.0 by digest.

- **A Stream now shelf for each source:** the Library's Stream now shelves
  add one for each source of a streamed catalog, such as Popular on
  Netflix or Trending, after Top rated to stream. Each is a media server
  collection tagged `reeltinee-stream-now`, shown in the server's order
  and kept out of Collections; the genre shelves make room. Only viewers
  the streamed library is shared with see them. The API adds
  `stream_source_<n>` rows to `stream_now`.
- The item detail adds what the Apple TV browse preview shows: `logo`, the
  title's logo artwork through the image proxy (Jellyfin's Logo image,
  Plex's clearLogo, a Stremio meta's logo; from Jellyfin and AIOStreams a
  season or episode takes its series'), `network` (Jellyfin's first Studio,
  Plex's studio), and, for a series, `season_count` (numbered seasons, not
  specials) and `end_year` (Jellyfin only, once the series has ended). All
  come from the media server; nothing calls TVDB.
- A server now starts, with a warning, on a database whose newer migrations
  are all marked additive, so rolling back past an additive-only migration
  works. Rolling back from 1.11.x to 1.10.x still doesn't work, because
  1.10.x predates this change.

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

Rollback is forward-only: once 0017 has run, 1.10.x and earlier refuse to
start on the database ("newer than this server"), so go back to 1.11.0 or
later, not 1.10.x.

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

- **Home, a fuller layout:** top to bottom,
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

- **Pairing has stricter rules:**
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
  apps show "Harbor Lights · S1 · E3 · Low Tide" instead of "Low Tide" alone.

## 1.3.0 (2026-11-30)

- **Search waits for a slow source:** a streaming catalog that hasn't answered
  a search within 2.5 seconds goes on searching on the server, and the web app
  says "Still searching…" and asks again, so its titles show up instead of "No
  results". The answer says `incomplete` while a source is
  still searching.
- **Server, episodes name their show in Continue Watching:** a Jellyfin or
  Emby episode on Home's Continue Watching now carries its series and
  season (`series`, `series_title`, `season`), as Up Next's do. The apps can
  then show "Harbor Lights · S1 · E3 · Low Tide" instead of "Low Tide" alone.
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
