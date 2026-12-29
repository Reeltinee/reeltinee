# Acknowledgments

Reeltinee is built on other people's work. This page says whose it is, what Reeltinee
takes from each, and under which license. If anything here is wrong or
missing, that is a bug; please report it.

Reeltinee's own code is licensed under the [Apache License 2.0](LICENSE).
The container image carries the full license texts of the Go modules compiled
into the server and of the web app's dependencies in
`/usr/share/doc/reeltinee/THIRD_PARTY_LICENSES-server.txt` and
`THIRD_PARTY_LICENSES-web.txt`, generated at build time
(`server/third-party-licenses.sh`, `web/scripts/third-party-licenses.mjs`); the
web app also serves the latter at `/third-party-licenses.txt`.

## neTV

Reeltinee began as a fork of [neTV](https://github.com/jvdillon/netv), by
**Joshua V. Dillon** and
[neTV's contributors](https://github.com/jvdillon/netv/graphs/contributors),
licensed under the Apache License 2.0. neTV's Python application has since
been replaced entirely: the server is now written in Go (`server/`) and the
web app in Preact (`web/`), and none of neTV's Python code remains in Reeltinee.
Reeltinee owes neTV its starting point and many of the ideas it still follows.

"neTV" is its authors' name. Reeltinee is a separate project with its own name,
and neTV's authors do not endorse or support it. Please do not take Reeltinee's
problems to them.

## The server

The server (`server/`) is a single Go program. These modules are compiled
into it, at the versions in [`server/go.mod`](server/go.mod):

| Module | License |
|---|---|
| [github.com/coreos/go-oidc/v3](https://github.com/coreos/go-oidc) | Apache-2.0 |
| [github.com/go-jose/go-jose/v4](https://github.com/go-jose/go-jose) | Apache-2.0 |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) | BSD-3-Clause |
| [golang.org/x/oauth2](https://pkg.go.dev/golang.org/x/oauth2) | BSD-3-Clause |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | BSD-3-Clause |
| [modernc.org/sqlite](https://pkg.go.dev/modernc.org/sqlite) | BSD-3-Clause; it contains [SQLite](https://sqlite.org/), which is in the public domain |
| [modernc.org/libc](https://pkg.go.dev/modernc.org/libc) | BSD-3-Clause; it contains code from musl libc and other projects under MIT and BSD licenses, listed in its `LICENSE-3RD-PARTY.md` |
| [modernc.org/mathutil](https://pkg.go.dev/modernc.org/mathutil) | BSD-3-Clause |
| [modernc.org/memory](https://pkg.go.dev/modernc.org/memory) | BSD-3-Clause |
| [github.com/dustin/go-humanize](https://github.com/dustin/go-humanize) | MIT |
| [github.com/google/uuid](https://github.com/google/uuid) | BSD-3-Clause |
| [github.com/remyoudompheng/bigfft](https://github.com/remyoudompheng/bigfft) | BSD-3-Clause |

The program also contains the [Go](https://go.dev/) standard library and
runtime (BSD-3-Clause). `server/go.mod` names two more modules,
github.com/mattn/go-isatty and github.com/ncruces/go-strftime (both MIT), as
indirect dependencies; no package of either is compiled into the server.

## The web app

The web app (`web/`) is built into the server and bundles these libraries:

| Library | License |
|---|---|
| [Preact](https://preactjs.com/) | MIT |
| [hls.js](https://github.com/video-dev/hls.js) | Apache-2.0 |
| [Bricolage Grotesque](https://github.com/ateliertriay/bricolage), by The Bricolage Grotesque Project Authors | SIL Open Font License 1.1 |

The two typefaces are served by the server with the web app; their license
texts are in `web/public/licenses/` and are linked from Settings, Appearance.

Its style sheet is generated at build time by
[Tailwind CSS](https://tailwindcss.com/) (MIT) and includes Tailwind's
base styles.

To cast to a Google Cast device, the web app loads Google's Cast sender SDK
from `www.gstatic.com` when a player page asks for it, in Chromium browsers
only. That script is Google's, is not part of Reeltinee and is not bundled with
it.

## The Reeltinee engine

The Reeltinee engine, Reeltinee's own player, decodes video and audio in the browser with WebGPU and
WebAssembly. It is built on these projects:

| Project | What Reeltinee uses | License |
|---|---|---|
| [WebGPU Player](https://github.com/alchemyyy/WebGPU-Player) by **alchemyyy** | The playback engine, its workers and its audio output stage, at commit `0d97a0f`, with Reeltinee's changes in [`webgpu/engine.patch`](webgpu/engine.patch) | MIT |
| [webgpu-player-decoders](https://github.com/alchemyyy/webgpu-player-decoders/releases/tag/v0.1.1) v0.1.1, Copyright (c) 2026 iZack | The MPEG-2, HEVC, VC-1, MPEG-4 Part 2, AC-3/E-AC-3, TrueHD, DTS and WMA decoder packages | MIT |
| [FFmpeg](https://ffmpeg.org/), compiled to WebAssembly | The AC-3 and E-AC-3, MLP and TrueHD, and WMA decoders inside the `eac3.wasm`, `truehd.wasm` and `wma.wasm` packages | LGPL-2.1-or-later |
| [libdcadec](https://github.com/foo86/dcadec) by **foo86**, compiled to WebAssembly | The DTS decoder inside the `dts.wasm` package | LGPL-2.1-or-later |
| [Mediabunny](https://github.com/Vanilagy/mediabunny) by **Vanilagy** | Media parsing, bundled into the player at commit `271703a` with `webgpu/mediabunny.patch` (the patched files stay MPL-2.0) | MPL-2.0 |
| [libdovi](https://github.com/quietvoid/dovi_tool) (the `dolby_vision` crate) by **quietvoid** | Dolby Vision metadata parsing, with WebGPU Player's patches, compiled to WebAssembly | MIT |
| Bill Gardner and Keith Martin, "[HRTF Measurements of a KEMAR Dummy-Head Microphone](https://sound.media.mit.edu/resources/KEMAR.html)", MIT Media Lab, 1994 | Head-related impulse responses, used by `eac3.wasm` and `truehd.wasm` to render Dolby Atmos objects for headphones | Copyright 1994 by the MIT Media Laboratory; free to use provided the authors are cited |

The corresponding source of the LGPL parts (FFmpeg, libdcadec and the decoder
packages that contain them) is published with the webgpu-player-decoders
v0.1.1 release. Reeltinee serves `eac3.wasm`, `truehd.wasm`, `wma.wasm` and
`dts.wasm` as separate files that the player loads, so each can be replaced
with your own build of that source. The player's files carry each license
text, and [`webgpu/NOTICE`](webgpu/NOTICE) says where every part comes from
and where its source is. The web app loads the player from its own files at
`/webgpu/`, served beside it, and does not bundle them.

## FFmpeg

Reeltinee does its server-side video work (probing, deinterlacing, transcoding,
tone mapping, hardware encoding) by running [FFmpeg](https://ffmpeg.org/) as
a separate program. The server image is built on the FFmpeg image defined in
[`ffmpeg/`](ffmpeg/), which compiles FFmpeg 9.0.2 from source on Debian 13
(trixie) with `--enable-gpl` and `--disable-nonfree`. The resulting `ffmpeg`
and `ffprobe` are licensed under the **GNU General Public License, version 2
or later**. The build contains no libfdk-aac and nothing from NVIDIA's CUDA
toolkit.

| Component | License |
|---|---|
| [FFmpeg](https://ffmpeg.org/) 9.0.2 | LGPL-2.1-or-later libraries; GPL-2.0-or-later as built |
| [x264](https://www.videolan.org/developers/x264.html) | GPL-2.0-or-later |
| [x265](https://www.x265.org/) | GPL-2.0 |
| [dav1d](https://code.videolan.org/videolan/dav1d) | BSD-2-Clause |
| [libvpx](https://www.webmproject.org/) | BSD-3-Clause |
| [zimg](https://github.com/sekrit-twc/zimg) | permissive |
| [libplacebo](https://code.videolan.org/videolan/libplacebo) 7.387.0 (amd64) | LGPL-2.1-or-later |
| [glslang](https://github.com/KhronosGroup/glslang) (inside libplacebo) | BSD-3-Clause and MIT; one file under GPL-3 with the Bison exception |
| [Vulkan-Headers](https://github.com/KhronosGroup/Vulkan-Headers) (headers only) | Apache-2.0 or MIT, used under MIT |
| Vulkan loader (`libvulkan1`), with libX11, libXext and libglvnd | Apache-2.0; MIT and MIT-style |
| [libass](https://github.com/libass/libass), FreeType, Fontconfig, FriBidi, HarfBuzz | ISC, FTL, MIT, LGPL |
| [LAME](https://lame.sourceforge.io/), [Opus](https://opus-codec.org/) | LGPL-2.0-or-later, BSD-3-Clause |
| [GnuTLS](https://www.gnutls.org/) | LGPL-2.1-or-later |
| [libva](https://github.com/intel/libva) (VAAPI) | MIT |
| [libvpl](https://github.com/intel/libvpl) 2.17.0 (Quick Sync, amd64) | MIT |
| [AMF](https://github.com/GPUOpen-LibrariesAndSDKs/AMF) 1.5.3 headers (amd64) | MIT |
| [nv-codec-headers](https://github.com/FFmpeg/nv-codec-headers) 13.1.15.0 (NVENC and NVDEC, amd64) | MIT |

x264, libvpl, libplacebo and glslang are built from source and linked
statically; the other libraries are Debian's packages. The image also
installs Debian's VAAPI drivers and, on amd64, Intel's VPL runtime.
[`ffmpeg/README.md`](ffmpeg/README.md) explains each choice and what was left
out.

The image keeps the license texts in `/opt/ffmpeg/licenses` (FFmpeg's
`COPYING` files, each source-built component's license, and the Debian
copyright file of each packaged library) and a record of every source, with
its version, URL and checksum, in `/opt/ffmpeg/SOURCES`. Both are in the
server image as well, because it is built on the FFmpeg image.

## Artwork

The banner, `docs/reeltinee-banner.jpg`, is drawn from the brand's own files below
(the drive-in scene, the wordmark and the tagline in Barlow Condensed).

The Reeltinee brand (the wordmark, the marquee R, the app icons and the
drive-in scenery in `web/public/brand` and `web/public/icons`) is the
author's own kit, made with ChatGPT and finished in the reeltinee-ios
repository's `Branding/` directory. The wordmark's script is outlined from
Lobster Two (SIL Open Font License 1.1); the font itself is not shipped.

The banner, the brand files and the screenshots are Reeltinee's own and are
licensed with the rest of the repository (Apache License 2.0). The names
"Reeltinee" and its logo identify this project: forks should use their own.
The screenshots in `docs/screenshots` show the web app with an invented catalog
(made-up films, channels and people, drawn or gradient art); no real film,
poster or broadcast appears in them. The test clips in
`server/internal/playback/testdata/live-captures` are generated from FFmpeg's
test patterns and tones by the `make.sh` beside them.

## Skip-time data

Where a title's media server has no intro or credits markers, the server
asks two community databases and shows what they know:

- Contains data from IntroDB (introdb.app), available under the
  [ODbL](https://opendatacommons.org/licenses/odbl/1-0/).
- Contains data from SkipDB (skipdb.tv), available under the
  [ODbL](https://opendatacommons.org/licenses/odbl/1-0/).

Only the answers for titles played are kept, in memory, for a day; no
database is built from them or published.

## Guide data and sources

Reeltinee provides no content and no guide data. It plays the IPTV subscriptions,
M3U playlists, antenna tuners and media servers you already have.
