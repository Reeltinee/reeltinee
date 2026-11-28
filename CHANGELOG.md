# Changelog

Reeltinee's releases, newest first. Versions follow
[Semantic Versioning](https://semver.org/): a major release (2.0.0) may change
settings, the API or the database in ways that need attention, and says so here
under **Upgrading**.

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
