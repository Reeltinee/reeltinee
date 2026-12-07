# Roadmap

What is planned, roughly in order. Nothing here has a date, and the order
changes with what people run into. The [changelog](CHANGELOG.md) has what is
already released.

## Next

- **The Reeltinee engine everywhere.** It is the standard player, and the
  browser's own player takes over where it can't start. Before the browser
  player can stop being the fallback, the engine needs to play reliably on
  iPhone and iPad, and then in each other browser.
- **Matroska files whose audio is compressed inside the container**
  (content-encoded tracks) in the Reeltinee engine.
- **HE-AAC in the Reeltinee engine where the browser can't decode it**, with
  the engine's own decoder, as AC-3 has. Where the browser's decoder handles
  it (Chrome, Edge), it plays in the engine already.
- **DVB subtitles on live channels in the Reeltinee engine.** Films' picture
  subtitles play in it already; a channel's still need the browser's player.
- **Closed captions in other video (VC-1) and CEA-708 captions** in the
  Reeltinee engine.
- **A live session that only receives.** When everyone watching a channel
  uses the Reeltinee engine, the server would relay the broadcast and convert
  nothing.
- **Start over.** Play the program on now from its start, from the
  provider's catch-up archive, on channels that have one. It depends on the
  provider serving a program that hasn't ended yet, which is tested first.
- **Hide and reorder channel categories, and a favorite channels row.**
  Each person can hide categories and put them in their own order, kept with
  their other preferences so every device follows, and Home gets a row of
  favorite channels with what each is showing now.
- **Report a problem from the player.** When a play fails, one button gathers
  what the player knows (which player, the codecs, the GPU, the last errors)
  with the server's own diagnostics for that play, redacted, into a report for
  the household's admin, who can read it in Settings and export it. Nothing is
  sent anywhere else.
- **The guide inside the player.** While a channel plays, its schedule for
  the day beside or under the picture, with a day picker; a past program
  there opens catch-up, and the full guide scrolls back into the past.
- **A mini player while browsing**, on the web: shrink the player into a
  small one in a corner and keep browsing the guide or the library, then
  bring it back, without the play starting again.
- **Multi-view.** Up to four live channels on one screen, with the sound from
  the one you pick, decoded together by the Reeltinee engine; with the live
  session that only receives, the server relays them and converts nothing. As
  an option, Reeltinee could try to read several channels over one provider
  connection, since IPTV providers limit how many streams an account opens at
  once. The web first, then the apps.
- **Sports view.** Scores, filters (league, team, live now) and quick stats
  beside the channels showing the games: follow teams, see which of your own
  channels carry a game (matched from the guide, with no outside service), and
  a no-spoiler switch that hides scores. Scores and stats come from a sports
  data source the server's admin configures, if any.
- **Faster channel changes.** Measure how long a channel change takes, set a
  target, and get there: keep the previous or next channel ready, and start
  the picture on the first keyframe.
- **Watch history to Trakt or Simkl**, for each person who turns it on: the
  server sends finished films and episodes to their own account, and can read
  their history back. Off by default; no app changes.
- **Apps for iPhone and Apple TV.** One native app for both, sharing everything
  but the screens, that plays with the device's own decoders (AetherEngine).
  It is in testing with live TV (with rewind and a Live button), the guide,
  catch-up, the library, Home, Chromecast and AirPlay, skipping intros and
  recaps, and picture-in-picture on iPhone.
- **An app for Android TV and Google TV.** A native app, with sign-in by
  pairing, Home, live TV and the guide, the library, search, and the player's
  audio, subtitle and quality choices. It is public in early testing; still to
  come are checks on real TV boxes and a signed release to install.

## Later

- **HEVC and HDR without conversion in the browser's player**, on Chrome and Edge
  where the hardware can decode and show them, found by asking the browser
  rather than by its name.
- **An arm64 image**, so Reeltinee runs on a Raspberry Pi 5, an ARM server or
  Docker on Apple silicon.
- **Live TV starting sooner in the Reeltinee engine.** These came from a
  review and each still needs measuring on real channels:
  - Open the channel once rather than probing it and then opening it again,
    and look for captions in the first segment, not in the startup probe.
  - Start at the live edge rather than at the oldest listed segment and then
    seeking.
  - Bound the raw segmenter's probe. It waits out FFmpeg's default of 5 seconds
    (1.1 s instead of 5.0 s on a test stream), but a segmenter that joins
    mid-picture-group needs to see the next parameter sets, so the bound needs
    to know whether it started at a keyframe.
  - Load only the decoder packages a stream needs, not all eight before the
    first picture.
  - Add a converted stream to a running channel without restarting it, so
    engine viewers don't have to rejoin.
  - Shorter encoder lookahead for live conversions on NVIDIA and Intel, after
    measuring latency against picture quality.

## Under consideration

Ideas the project hasn't decided on. Nothing here is being built or promised.

- **An optional paid supporter option in the iPhone and Apple TV apps**, for
  people who want to support the project, perhaps with custom app icons to
  choose from as a thank-you. Everything else stays free, and Reeltinee itself
  stays open source.
- **A phone as the TV's remote**: browse, pick and control what plays on a TV
  app from the Reeltinee app on a phone, with typing on the phone's keyboard
  instead of the TV's on-screen one.
- **Watch together across homes**: start a title in sync with someone in
  another house, with pause, seek and resume shared by everyone watching.

## Not planned

- Downloads for offline viewing.
- Native apps for TVs other than Apple TV, Android TV and Google TV. On those,
  Reeltinee is its web app.
- Providing channels, playlists or guide data.
