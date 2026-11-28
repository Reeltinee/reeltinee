# Roadmap

What is planned, roughly in order. Nothing here has a date, and the order
changes with what people run into. The [changelog](CHANGELOG.md) has what is
already released.

## Next

- **The Reeltinee engine everywhere.** It is the standard player, and the
  browser's own player takes over where it can't start. Before the browser
  player can stop being the fallback, the engine needs to play reliably on
  iPhone and iPad, and then in each other browser.
- **HDR10 HEVC films in the Reeltinee engine.** Today they play in the browser's
  player, tone mapped on the server.
- **Matroska files whose audio is compressed inside the container**
  (content-encoded tracks) in the Reeltinee engine.
- **A live session that only receives.** When everyone watching a channel
  uses the Reeltinee engine, the server would relay the broadcast and convert
  nothing.
- **Rewind live TV, and a Live button.** Skip back and scrub inside the
  few minutes the server already keeps of a live channel, see how far behind
  live you are, and jump back to live, on the web, iPhone, iPad and Apple TV.
- **Start over.** Play the programme on now from its start, from the
  provider's catch-up archive, on channels that have one. It depends on the
  provider serving a programme that hasn't ended yet, which is tested first.
- **Apps for iPhone and Apple TV.** One native app for both, sharing everything
  but the screens, that plays with the device's own decoders (AetherEngine).
  It is in internal testing with live TV, the guide, catch-up, the library,
  Home and picture-in-picture on iPhone. Still to come before it matches the
  web app: Chromecast, and skipping intros and recaps.

## Later

- **HEVC and HDR without conversion in the browser's player**, on Chrome and Edge
  where the hardware can decode and show them, found by asking the browser
  rather than by its name.
- **An arm64 image**, so Reeltinee runs on a Raspberry Pi 5, an ARM server or
  Docker on Apple silicon.

## Not planned

- Downloads for offline viewing.
- Native apps for TVs other than Apple TV. On those, Reeltinee is its web app.
- Providing channels, playlists or guide data.
