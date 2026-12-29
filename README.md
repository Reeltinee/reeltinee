<p align="center"><img src="docs/reeltinee-banner.jpg" alt="Reeltinee" width="100%"></p>

# Reeltinee

Reeltinee is a self-hosted TV server for a household. It puts live TV, a program
guide, movies and shows from the sources you already have behind one web app,
and plays them in any modern browser, converting on the server only what the
browser in front of it can't play.

It reads:

- **Live TV**: HDHomeRun tuners, Xtream providers and M3U playlists, with
  XMLTV guides and catch-up where the source has it.
- **Addons** (optional, off unless you add one): a self-hosted AIOStreams
  instance, as a Stremio addon, for movies and shows it finds streams for.
- **Libraries**: Jellyfin, Emby and Plex, with each movie's versions, resume
  points and saved titles. Plex is supported but untested by the maintainers,
  who run Jellyfin: it is built to Plex's API documentation, and reports and
  pull requests from Plex users are welcome.

Reeltinee provides no content. You bring your own tuner, subscriptions and
libraries. See [Your sources and the law](#your-sources-and-the-law).

## Finding your way around

Home fits up to seven tiles on one screen. On a TV, select Live TV to
open the guide on your last channel, or press Play/Pause to watch it
right away. On a phone, tablet or computer, tap or click Live TV to play.
With no history, the tile shows your first saved channel or the first
available channel. Hold it or right-click for Channels, Guide, Sports
and Recordings.

Continue watching has your next episodes. Suggestions has new arrivals and
personal picks. Movies and Shows open on the full library. Saved keeps titles,
channels and available recordings together. Search works as you type.

While watching live TV on a TV or computer, press Up or Down to browse
three channels over the picture. Left and Right move through time.
Press Select to watch or Back to keep watching your channel. Channel
Up and Channel Down still change channels right away.

Press Select on the picture to open the channel list beside it. On an
upright phone or tablet, Channels and Guide sit below the picture. Swipe across the
video to change channels or pull it down to keep watching in a small player.

Use the arrow keys and Enter with a remote or keyboard. Back returns to your
place. On a phone, use the dock or pull down from the top of a page. See the
[web navigation guide](docs/web-navigation.md) for individual controls.

## Status

Reeltinee is new to the public, though not to use: it has been used daily by one household
on one kind of hardware. Expect rough edges, read the
[changelog](CHANGELOG.md) before you upgrade, and keep a backup.

## What it does

- One library across sources: the same film in two libraries is listed once.
- Plays the original file when the browser can, copies the video and
  converts only the audio when that is enough, and transcodes otherwise, on
  the CPU or a GPU (NVIDIA NVENC, VAAPI, Intel QSV), with HDR tone mapping.
- Live channels start in a few seconds, and several people watching one
  channel share one session and one tuner.
- Chooses among a film's versions for the device in front of it, in the
  film's original language unless you have set your own, and lets you switch.
- Accounts with a password, OpenID Connect, or a code typed on another device
  for a TV's browser. Groups decide who sees which source.
- Ratings (IMDb, Rotten Tomatoes, TMDb) on movies and shows, from the library
  and, with a free [MDBList](https://mdblist.com) API key, MDBList; trailers
  from YouTube in its privacy-enhanced player, or the library's own trailer
  files in Reeltinee's player.
- Installs to a phone's home screen, casts to Chromecast and AirPlay, and has
  keyboard and remote-control navigation.
- **The Reeltinee engine**: the player decodes broadcast video (MPEG-2, AC-3)
  and original film files in the browser with WebGPU and WebAssembly, so the
  server converts nothing. It plays wherever the browser can run it; the
  browser's built-in player takes over anywhere else and when it can't play
  something, and **Playback: Reeltinee / Browser** in the player's settings
  switches between them.

## Apps

Reeltinee is a web app first: everything works in a browser, and it installs to
a phone's home screen. There are also native apps, in beta:

- **iPhone, iPad and Apple TV**: [join the TestFlight beta](https://testflight.apple.com/join/jB6ynhxJ)
  ([source](https://github.com/reeltinee/reeltinee-ios)).
- **Android phones and tablets, Google TV and Android TV**: one signed APK for
  all of them, from
  [the latest release](https://github.com/reeltinee/reeltinee-android/releases/latest)
  ([source and install steps](https://github.com/reeltinee/reeltinee-android#installing)).

Each app asks for your server's address the first time it opens, then shows a
code to approve from a device that is already signed in to Reeltinee.

## Requirements

- A Linux host on x86-64 (amd64) or 64-bit ARM (arm64: a Raspberry Pi 4 or 5
  on a 64-bit OS, an ARM NAS) with Docker or another container runtime. The
  image is multi-arch, so the same tag pulls the right one.
- For transcoding in real time above 1080p, or for several viewers at once, a
  GPU the host exposes to the container. Without one Reeltinee converts on the
  CPU and limits itself to 1080p.
- A browser from the last couple of years: Chrome, Edge, Safari (macOS, iOS,
  iPadOS) or Firefox. The Reeltinee engine also needs WebGPU and an `https://`
  address.

## Quick start


```yaml
# compose.yaml
services:
  reeltinee:
    image: ghcr.io/reeltinee/reeltinee:1.25.0
    restart: unless-stopped
    ports:
      - "127.0.0.1:8080:8080"   # this machine only, until it is behind https
    volumes:
      - ./data:/data
    environment:
      REELTINEE_BASE_URL: "http://localhost:8080"
      REELTINEE_ADMIN_USERNAME: "admin"
      REELTINEE_ADMIN_PASSWORD: "${REELTINEE_ADMIN_PASSWORD:?set REELTINEE_ADMIN_PASSWORD (8 or more characters)}"
    read_only: true
```

```sh
mkdir data && sudo chown 65532:65532 data   # the image runs as user 65532
REELTINEE_ADMIN_PASSWORD='a password of your own' docker compose up -d
```

[`compose.example.yaml`](compose.example.yaml) is the same with the GPU,
reverse-proxy and sign-in settings ready to uncomment.

Open <http://localhost:8080>, sign in as the admin, and add your sources under
**Settings, Sources**. The first index of a large library takes a few minutes.
A Jellyfin or Emby library shows each person only once their account is linked,
admins included: see [docs/media-server-accounts.md](docs/media-server-accounts.md).
A source on the same machine is not `localhost` from inside the container: use
the host's LAN address. A private address the source's own URL names is
reached as it is; list loopback, or other private hosts its streams and
images come from, in the source's `allow_hosts` (server/README.md, "Sources
and access"). If you forget the admin
password, `reeltinee reset-admin` sets a new one ([docs/sign-in.md](docs/sign-in.md)).
`REELTINEE_ADMIN_USERNAME` and `REELTINEE_ADMIN_PASSWORD` are read only while the
server has no users; remove them after the first start.

### On your network, and outside it

Set `REELTINEE_BASE_URL` to the address people type, and put Reeltinee behind a
reverse proxy that terminates TLS (Caddy, Traefik, nginx) for anything beyond
`localhost`, publishing the port only to the proxy (the quick start's
`127.0.0.1:8080` keeps it to the machine itself): sign-in cookies are only marked `Secure` on an `https://` base
URL, and the Reeltinee engine, installing to a home screen and casting all
need https. Name the proxy in `REELTINEE_TRUSTED_PROXIES`. The proxy must not
buffer responses or cut long requests short; live streams run for hours.
[docs/reverse-proxy.md](docs/reverse-proxy.md) has Caddy, nginx and Traefik
examples.

To sign people in with Pocket ID, Authentik, Keycloak or another OpenID
Connect provider, see [docs/sign-in.md](docs/sign-in.md). Jellyfin and Emby
show each person their own library, so each person's account is linked once:
[docs/media-server-accounts.md](docs/media-server-accounts.md).

### With a GPU

| GPU | Container | Setting |
|---|---|---|
| NVIDIA | the NVIDIA Container Toolkit and `gpus: all` (host driver 570 or newer, Compose 2.30 or newer) | `REELTINEE_HWACCEL=nvenc`, `NVIDIA_DRIVER_CAPABILITIES=compute,video,utility,graphics` |
| Intel, AMD (VAAPI) | `devices: ["/dev/dri:/dev/dri"]`, and the render group as a supplementary group | `REELTINEE_HWACCEL=vaapi` |
| Intel (Quick Sync), 12th-gen and newer | as VAAPI | `REELTINEE_HWACCEL=qsv` (older Intel GPUs: `vaapi`) |

**Settings, Server** in the web app shows which encoder and tone mapping the
server found at startup.

### Upgrading and backing up

Everything Reeltinee keeps is under `/data`: the database (`reeltinee.db`), which
holds your sources' credentials in the clear, and `secret.key`, which seals the
sign-in provider's stored tokens and signs sessions. Treat both, and every backup,
as secrets, and back them up together: stop the container first
(`docker compose stop`), copy `reeltinee.db` and `secret.key`, then start it
again. `images/` and other caches under `/data` can be left out. To upgrade, read the
[changelog](CHANGELOG.md), change the image tag and start the container again:
the database is migrated at startup, and an older Reeltinee will not open a newer
database, so keep the backup until you are happy.

### SQLite or Postgres

The database is SQLite, a file under `/data`, and that is the right choice for
a home server: nothing else to run or back up. Reeltinee can also keep it in
Postgres (`REELTINEE_DATABASE_URL`), the groundwork for running more than one
server, and `reeltinee db copy` moves an existing database across. Servers
sharing a Postgres database already share background work and limits; serving
one play from either of two servers comes later, so run one server for now.
See [Database](server/README.md#database).

## Documentation

- [`docs/sign-in.md`](docs/sign-in.md), [`docs/reverse-proxy.md`](docs/reverse-proxy.md),
  [`docs/media-server-accounts.md`](docs/media-server-accounts.md): setting up
  an identity provider, a reverse proxy, and Jellyfin or Emby accounts.
- [`server/README.md`](server/README.md): every setting, the API, how playback
  decides, and each kind of source. It also covers building from source.
- [`server/docs/client-api.md`](server/docs/client-api.md): the API contract native apps
  depend on, its versioning rules, and each app's minimum server version.
- [`docs/quality.md`](docs/quality.md): Auto, how Reeltinee picks a stream, and choosing a quality.
- [`webgpu/README.md`](webgpu/README.md): the Reeltinee engine.
- [`ffmpeg/README.md`](ffmpeg/README.md): the FFmpeg build inside the image.
- [`CHANGELOG.md`](CHANGELOG.md), [`ROADMAP.md`](ROADMAP.md),
  [`CONTRIBUTING.md`](CONTRIBUTING.md), [`SECURITY.md`](SECURITY.md).

## Known limitations

- On arm64, FFmpeg has VAAPI and the software encoders but none of the
  NVIDIA, Intel Quick Sync, AMD AMF or libplacebo (Vulkan tone mapping)
  support; a Raspberry Pi converts on the CPU, so expect one 1080p
  conversion at a time at most.
- The Reeltinee engine tone maps HDR10 and HLG to SDR in the page; a 4K HDR
  HEVC film on an iPhone or iPad plays in the browser's player instead. The
  engine does not AirPlay. Its
  picture-in-picture needs Chrome or Edge (Document Picture-in-Picture), or a
  browser that can pop out a stream of its canvas (Safari); Firefox has
  neither, and on iPhone and iPad the window holds its last frame once you
  leave Safari, and never opens from a Home Screen web app.
- Chrome and Edge play HEVC and HDR films as they are only where the browser
  says it can decode them; elsewhere they are converted.
- Recording (DVR) needs storage for Reeltinee's own recorder
  (`REELTINEE_DVR_STORAGE`, for Xtream, M3U and HDHomeRun sources) or a
  Dispatcharr source with its DVR key.
- Offline downloads are for the iPhone and iPad app only, and only films and
  episodes from your own Jellyfin or Emby library: never live TV, IPTV or
  streamed titles.
- It is built for a household, not for a service with thousands of users.

## Your sources and the law

Reeltinee is a player and a program guide for sources you add yourself. It
ships with no channels, playlists, addons, guide data or media, and it points
to none. It has no torrent client, no scrapers and no DRM circumvention
(HDHomeRun channels marked as protected are left out), and it sends nothing to
its authors: the only outside services it calls are the ones you configure,
YouTube's privacy-enhanced player for trailers, MDBList if you give it a key,
and Google's Cast library in Chromium browsers.

- **You are responsible for having the right to watch what you add.** An
  HDHomeRun tuner, your own Jellyfin, Emby or Plex library, and a TV service
  you subscribe to that offers Xtream or M3U access are the uses it is built
  for. Many IPTV services sold online carry channels they have no license to
  resell, and watching or relaying them is illegal in many countries.
  Reeltinee can't tell the difference, and its maintainers won't help you find
  sources: issues asking for them are closed.
- **AIOStreams sources** (off unless you add one) read a self-hosted AIOStreams
  addon, which finds streams through services you configure in it, such as
  debrid services. Whether that is lawful depends on what those services
  serve and where you live; the same responsibility applies. Its streams are
  fetched by the server, so they leave from the server's address.
- **Sharing.** Reeltinee is built for one household. Opening a server to the
  public, or to people outside the household, can turn private viewing into
  redistribution, which the terms of most sources forbid even where the
  viewing itself is allowed.
- **Codecs.** The image's FFmpeg includes encoders and decoders (H.264, HEVC,
  AC-3 and others) that third parties' patents may cover in some countries.
  Reeltinee's licenses give you the software; they can't grant rights to those
  patents, which may need separate permission where you use it.

Reeltinee is not affiliated with or endorsed by Jellyfin, Emby, Plex,
SiliconDust (HDHomeRun), AIOStreams, Dispatcharr, Seerr or any TV provider;
their names are used only to say what Reeltinee works with.

## How it's made

Reeltinee is written by AI coding agents (Anthropic's Claude) under its
maintainer's direction. The maintainer decides what Reeltinee does and how it
looks and behaves, and uses it at home every day; the agents write the code and
review each other's changes, and nothing merges until the tests pass in CI (Go
unit and integration tests, the database ones against both SQLite and Postgres,
and the web app's tests; every public image is
also checked to start unprivileged on a read-only root). Bug reports and pull requests are
read and answered the same way.

## Origins

Reeltinee began as a fork of [neTV](https://github.com/jvdillon/netv) by Joshua V.
Dillon and its contributors, and is named for the reel and the matinee. Its server and web app have since been rewritten, and none of
neTV's code remains, but Reeltinee owes neTV its start and many of its ideas.
This README, too, is Reeltinee's own, rewritten from neTV's.
Reeltinee is a separate project: neTV's authors do not endorse or support it.
[ACKNOWLEDGEMENTS.md](ACKNOWLEDGEMENTS.md) credits neTV and every other project
Reeltinee is built on.

## License

Reeltinee is licensed under the Apache License 2.0; see [`LICENSE`](LICENSE). The
container image also carries FFmpeg under the GPL (version 2 or later) and the
Reeltinee engine's decoders under their own licenses, each as a separate program;
see [ACKNOWLEDGEMENTS.md](ACKNOWLEDGEMENTS.md).
