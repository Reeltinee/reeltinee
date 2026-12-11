# Reeltinee redistributable FFmpeg

A from-source FFmpeg build that Reeltinee may legally redistribute in a public
container image. It is the base image of Reeltinee's server image, built for `linux/amd64`
and `linux/arm64` (§3 says what arm64 leaves out).

The build **never** passes `--enable-nonfree`, so none of FFmpeg's
non-redistributable parts (`libfdk-aac`, CUDA `nvcc`/`libnpp`, the proprietary
DNN backends) are in it. It enables what Reeltinee's FFmpeg command builder
(`server/internal/playback/command.go`) uses, plus a few redistributable
extras that Reeltinee does not use today; §2 says which is which.

```
ffmpeg/
├── Dockerfile   multi-stage BuildKit build (builder + minimal runtime)
├── build.sh     POSIX sh configure/compile script (single source of truth)
├── check.sh     in-image verification (no nonfree; required features present)
└── README.md    this file
```

---

## 1. Version chosen

**FFmpeg `n9.0.2`** (tarball `ffmpeg-9.0.2.tar.xz`).

- Reeltinee drives FFmpeg only through the `ffmpeg`/`ffprobe` CLI, never through
  the libraries.
- nv-codec-headers is `n13.1.15.0` (9.0's configure takes 12.1.14.0 or
  newer). SDK 13 needs NVIDIA driver 570 or newer on the host.
- The AMF headers are `v1.5.3` (9.0 needs 1.5.2 or newer).

The tarball's sha256 is pinned (see §7).

---

## 2. What's included, and why

The "Why" column says what Reeltinee's commands
(`server/internal/playback/command.go`) use each component for; "unused today"
marks what is built in but that no Reeltinee command asks for.

| Component | Why | License | Source |
|---|---|---|---|
| **FFmpeg** `n9.0.2` | the engine | LGPLv2.1+ (libs) / GPLv2+ (binary) | tarball |
| **libx264** (8/10-bit) | `libx264`: Reeltinee's software H.264 encoder | GPLv2+ | built static |
| **libx265** (ARG, default on) | `libx265`: Reeltinee's software HEVC encoder, for a device that plays HEVC but not H.264 | GPLv2 | apt |
| **libdav1d** | fast AV1 *software* decode | BSD-2-Clause | apt |
| **libvpx** (ARG, default on) | VP8/VP9 *encode*; unused today | BSD-3-Clause | apt |
| **native `aac`** | Reeltinee's audio encoder (`-c:a aac`) | built-in | — |
| **libzimg** | `zscale` — Reeltinee's HDR tonemap fallback + high-quality scaling | permissive | apt |
| **libplacebo + Vulkan** (amd64, default ON; `BUILD_LIBPLACEBO=0` drops it) | GPU HDR tonemapping (`libplacebo` filter) on NVENC hosts; Reeltinee falls back to `zscale` when no Vulkan device works | LGPLv2.1+ | built static |
| **Vulkan-Headers** (Khronos, with libplacebo) | Vulkan 1.4 API headers for libplacebo and FFmpeg (newer than trixie's 1.4.309; FFmpeg 9 needs >= 1.3.277) | Apache-2.0 OR MIT (used under MIT) | headers only, nothing linked |
| **glslang** (Khronos, with libplacebo) | libplacebo's GLSL to SPIR-V shader compiler, built with `ENABLE_OPT=OFF` so SPIRV-Tools is not linked (see §4) | BSD-3-Clause, MIT; one GPL-3-with-Bison-exception file | built static, inside libplacebo |
| **libvulkan1** (Vulkan loader, runtime only) | FFmpeg `dlopen()`s it to reach the GPU driver's ICD (`/etc/vulkan/icd.d`, `/usr/share/vulkan/icd.d`); trixie's 1.4.309 is enough because every call goes through `vkGet*ProcAddr` and FFmpeg asks for API 1.3. With it, `libx11-6` and `libxext6` (MIT), which NVIDIA's ICD library needs even headless, and `libegl1`/`libglvnd0` (glvnd, MIT-style), which NVIDIA's Vulkan driver goes through | Apache-2.0 (X libraries MIT) | apt (runtime), not linked |
| **libass + libfreetype + libfontconfig + libfribidi + libharfbuzz** | the `subtitles`/`ass` text burn-in filters and libass's standard companions; unused today. Reeltinee sends text subtitles as WebVTT (FFmpeg's own `webvtt` encoder) and burns in only picture-based subtitles, with the built-in `overlay` filter | ISC / FTL / MIT / LGPL | apt |
| **libmp3lame / libopus** | MP3 / Opus *encode*; unused today (Reeltinee encodes audio only to AAC; audio decode is native) | LGPLv2+ / BSD-3 | apt |
| **GnuTLS** | FFmpeg's `https`/`tls` protocols; unused by Reeltinee's own commands, which read every source through the server's loopback `http://127.0.0.1` relay (the server makes the TLS connection to the source itself) | LGPLv2.1+ | apt |
| **VAAPI** (`libva`) | `h264_vaapi`, `hevc_vaapi` + `scale_vaapi`/`deinterlace_vaapi`/`tonemap_vaapi`/`hwupload` | MIT | apt |
| **QSV** (`libvpl`, amd64) | `h264_qsv`, `hevc_qsv` + `scale_qsv`/`vpp_qsv` | MIT | built static |
| **AMF** (amd64) | `h264_amf`; unused today: `REELTINEE_HWACCEL` is `none`, `nvenc`, `vaapi` or `qsv`, and none of them uses AMF | MIT (headers) | built |
| **NVENC/NVDEC/CUVID** (amd64) | `h264_nvenc`, `hevc_nvenc`, NVDEC decode (`-hwaccel cuda`), via `nv-codec-headers`; the CUVID decoders are built but unused today | MIT (headers) | built |
| **CUDA filters** (amd64) | `scale_cuda`, `yadif_cuda`, `hwupload_cuda` — via **cuda-llvm (clang)**; no CUDA toolkit installed | FFmpeg's own GPL/LGPL code | built |

`ffprobe` is always built (Reeltinee probes every stream with it). `ffplay` is
deliberately disabled (Reeltinee never invokes it; omitting SDL2 keeps the image
small).

---

## 3. What's deliberately excluded, and what Reeltinee loses

### Non-free / non-redistributable (never enabled)

| Left out | Why non-redistributable | Reeltinee impact |
|---|---|---|
| **`libfdk-aac`** | Fraunhofer FDK AAC license = `nonfree` | **None.** Reeltinee encodes with native `aac` (`server/internal/playback/command.go`), never `libfdk_aac`. |
| **TensorRT DNN backend** (`--enable-libtensorrt`) | NVIDIA TensorRT SDK is proprietary | **None.** Reeltinee uses no DNN filter. |
| **LibTorch DNN backend** (`--enable-libtorch`) | its GPU build depends on proprietary CUDA libraries | **None**, as above. |
| **`cuda-nvcc`** (`--enable-cuda-nvcc`) | compiles with NVIDIA's proprietary `nvcc` | **None** — replaced by `cuda-llvm` (clang). |
| **`libnpp`** (`scale_npp`/`*_npp` filters) | NVIDIA Performance Primitives = `nonfree` | **None.** Reeltinee uses `scale_cuda` (kept), never `scale_npp`. |
| **`decklink`, `libndi_newtek`** | proprietary SDKs = `nonfree` | **None** — not used by Reeltinee. |

### Dropped for scope (not used by Reeltinee, all redistributable anyway)

`libaom`, `libsvtav1` (AV1 *encode* — Reeltinee encodes only H.264 and HEVC; AV1 *decode* is
handled by dav1d + hardware), `libvmaf`, `libbluray`, `librubberband`,
`libvidstab`, OpenCL filters, `libsrt`, `libwebp`, `libjxl`, SDL2/`ffplay`.
Re-adding any of them is a one-line `--enable-*` plus the matching `-dev`
package; none would affect the license outcome except AV1 encoders (which are
BSD/permissive and stay GPL-compatible).

### ARM64 differences

On `linux/arm64` the build skips QSV
(`libvpl`), AMF, NVENC/NVDEC/CUVID, the CUDA filters and libplacebo/Vulkan
(NVIDIA Jetson is out of scope). VAAPI and all software codecs stay.

---

## 4. License of the result

**GPL v2 or later (GPLv2+).**

Reasoning, deliberately:

- FFmpeg's own libraries are LGPLv2.1+; enabling `--enable-gpl` (required by
  **libx264/libx265**) makes the linked binary **GPL v2 or later** — this is
  exactly what FFmpeg's configure reports.
- **TLS: we chose GnuTLS, not OpenSSL.** Reeltinee's own commands never use
  FFmpeg's TLS (§2), but the binary has it for anyone else who runs it.
  OpenSSL 3 is Apache-2.0, which is
  GPL-compatible *only* with GPLv3, not GPLv2 — linking it would force
  `--enable-version3` and clash with the GPLv2 codecs. GnuTLS is LGPLv2.1+ and
  compatible with GPLv2 and v3, so it sidesteps the question entirely. We do
  **not** pass `--enable-version3`.
- Every other linked library is GPL-compatible (permissive or LGPLv2.1+):
  dav1d (BSD-2), zimg (permissive), libass (ISC), freetype (FTL/GPLv2),
  fontconfig (MIT), fribidi (LGPLv2.1+), harfbuzz (MIT), mp3lame (LGPLv2+),
  opus (BSD-3), vpx (BSD-3), libva (MIT), libdrm (MIT), libvpl (MIT), AMF
  (MIT), nv-codec-headers (MIT), libplacebo (LGPLv2.1+), glslang (BSD-3,
  MIT, and GPL-3 with the Bison exception for its generated parser, which
  allows any license for the parser), Vulkan-Headers (MIT; headers only),
  GnuTLS (LGPLv2.1+).
- **libplacebo's shader compiler: glslang without SPIRV-Tools.** Debian's
  glslang is built with its optimizer, which links SPIRV-Tools, and
  SPIRV-Tools is Apache-2.0 only: the same GPLv2 problem as OpenSSL. So
  `build.sh` builds Khronos glslang from source with `ENABLE_OPT=OFF` (its
  only Apache-2.0 file is a build script, not linked) and fails if a
  SPIRV-Tools archive turns up. The Vulkan loader (`libvulkan1`, Apache-2.0)
  is not linked: FFmpeg `dlopen()`s it at run time like the NVIDIA libraries.

**FFmpeg's configure license rule for the hardware stack** (stated for the
record): FFmpeg only requires `--enable-nonfree` for components whose configure
metadata declares `_license="nonfree"` — `libfdk_aac`, `libnpp`,
`libndi_newtek`, and `decklink`. NVENC/NVDEC/CUVID (`ffnvcodec`) and the CUDA
filters (`cuda_llvm`/`cuda_nvcc`) are **not** tagged nonfree: they compile
FFmpeg's own LGPL/GPL source and `dlopen()` the host's `libcuda`/`libnvcuvid`
at runtime, so nothing from NVIDIA's toolchain is linked into the binary. We
still use `cuda-llvm` (clang) rather than `cuda-nvcc` (proprietary compiler) so
the whole toolchain stays open source.

---

## 5. Exact configure flags

`ffmpeg/build.sh` is the single source of truth; the flags are grouped and
commented there. Effective set for **amd64** (defaults):

```
./configure
  --prefix=/opt/ffmpeg
  --bindir=/opt/ffmpeg/bin

  # License / baseline
  --enable-static --disable-shared     # embed libav* into ffmpeg/ffprobe
  --disable-debug --enable-stripping
  --disable-doc --disable-ffplay
  --enable-gpl                         # GPLv2+ (libx264/libx265)
  --disable-nonfree                    # explicit; NEVER enable
  --disable-autodetect                 # link only what is named here
  --enable-zlib --enable-lzma --enable-iconv

  # TLS
  --enable-gnutls                      # https (not openssl); unused by Reeltinee

  # Video — software encoders
  --enable-libx264                     # GPLv2+
  --enable-libx265                     # ARG, default on (GPLv2)
  --enable-libvpx                      # ARG, default on (BSD)

  # Video — software AV1 decode
  --enable-libdav1d

  # Scaling / HDR
  --enable-libzimg                     # zscale
  --enable-libplacebo --enable-vulkan  # amd64 default (BUILD_LIBPLACEBO=0 drops)

  # Subtitles / text
  --enable-libass --enable-libfontconfig --enable-libfreetype
  --enable-libfribidi --enable-libharfbuzz

  # Audio (native aac always built; no libfdk-aac)
  --enable-libmp3lame --enable-libopus

  # Hardware
  --enable-vaapi --enable-libdrm       # libva, libdrm (MIT)
  --enable-libvpl                      # QSV, amd64
  --enable-amf                         # amd64
  --enable-ffnvcodec --enable-cuda     # nv-codec-headers (MIT) + CUDA hwcontext, amd64
  --enable-nvenc --enable-nvdec --enable-cuvid   # amd64
  --enable-cuda-llvm                   # scale_cuda/yadif_cuda via clang, amd64
                                       # (never --enable-cuda-nvcc)

  # Toolchain
  --extra-cflags="-O3 -I/opt/ffmpeg_build/include"
  --extra-ldflags="-L/opt/ffmpeg_build/lib"
  --extra-libs="-lpthread -lm -ldl"
  --ld="g++"                           # link C++ (static libvpl / x265)
```

`-O3` without `-march=native` so the binary runs on any CPU of the target arch.
**arm64** drops `--enable-libvpl`, `--enable-amf`, `--enable-ffnvcodec --enable-cuda`,
`--enable-nvenc --enable-nvdec --enable-cuvid`, and `--enable-cuda-llvm`.

---

## 6. Building and using the image

All sources are pinned (§7). The published image is
`ghcr.io/reeltinee/reeltinee-ffmpeg`, built by `.github/workflows/ffmpeg-image.yml`
for `linux/amd64` and `linux/arm64` (each on a runner of its own architecture, then
joined into one multi-arch tag) and tagged `tree-<hash>` by the git tree of `ffmpeg/`, so it
is rebuilt only when this directory changes (`latest` is the newest). Each release
of the server builds it first if that tag doesn't exist yet; the build takes one to
three hours. The workflow runs `ffmpeg` and `ffprobe` from the pushed image as an
unprivileged user on a read-only root filesystem on each architecture, and
publishes the image's corresponding source beside it (§8), also per architecture. `check.sh` runs inside the build itself.

To build it yourself, from the repository root:

```bash
docker buildx build \
  --platform linux/amd64 \
  -t <registry>/reeltinee-ffmpeg:sha-<commit> \
  --push \
  -f ffmpeg/Dockerfile .
```

Useful overrides (any of the ARGs in `Dockerfile`):

```bash
# skip clang and the CUDA filters (drops scale_cuda/yadif_cuda but keeps NVENC)
docker buildx build --platform linux/amd64 --build-arg ENABLE_CUDA=0 ...

# drop libplacebo/Vulkan GPU tonemapping (on by default on amd64; it brings
# Khronos Vulkan-Headers and a static glslang, built from pinned sources)
docker buildx build --platform linux/amd64 --build-arg BUILD_LIBPLACEBO=0 ...

# drop libvpx, which Reeltinee does not use
docker buildx build --platform linux/amd64 --build-arg BUILD_LIBVPX=0 ...
```

`BUILD_LIBX265=0` also builds, but removes Reeltinee's software HEVC encoder: with
`REELTINEE_HWACCEL=none`, a device that plays HEVC and not H.264 then has nothing
Reeltinee can encode for it. `check.sh` does not catch that; it requires no HEVC
encoder.

`--platform linux/arm64` builds natively on an arm64 host. On an amd64 host the
builder stage cross-compiles it (Debian's `crossbuild-essential-arm64` and the
arm64 `-dev` packages, `build.sh`'s `CROSS`), and only the runtime stage's
package install and `check.sh` run under QEMU, which the host must have
registered (`docker run --privileged tonistiigi/binfmt --install arm64`).
Cross-compiling the other way, amd64 on arm64, is not supported (libplacebo,
CUDA and QSV need a native build). The hardware switches resolve from
`TARGETARCH` in `build.sh`, so the amd64-only parts (CUDA/QSV/AMF/NVENC,
libplacebo) are skipped. Reeltinee's server image is built for both.

### How Reeltinee's server image uses it

`server/Dockerfile` ends in this image:

```dockerfile
ARG RUN_IMAGE=ghcr.io/reeltinee/reeltinee-ffmpeg:latest
...
FROM ${RUN_IMAGE}
```

The server binary is copied on top, and `ffmpeg` and `ffprobe` are on `PATH`.
A release build passes the exact FFmpeg image by digest
(`--build-arg RUN_IMAGE=ghcr.io/reeltinee/reeltinee-ffmpeg@sha256:<digest>`), so
each published server image carries exactly one known FFmpeg build, which its
release notes name. To use an image you built, pass your own the same way.

The playback package's real-FFmpeg tests (`TestReal*`: live sessions, library
playback, subtitle burn-in and WebVTT, and libplacebo tone mapping on a
software Vulkan device) run when `REELTINEE_TEST_FFMPEG=1` and the image's
`ffmpeg` and `ffprobe` are on `PATH`; run them inside the image to test the
build you ship.

The binaries are mostly static (libav*, x264, libvpl folded in); the remaining
shared libs are the Debian trixie packages listed in the runtime stage.

---

## 7. Pins

Each sha256 was computed on 2026-11-06 (the libplacebo, Vulkan-Headers and
glslang pins on 2026-11-08) from the exact archive URL `build.sh`
downloads (fetched twice for the GitLab-generated archives; identical).
`build.sh` fails closed: a mismatching hash is always an error, and an empty or
`TODO-PIN` hash is an error unless `ALLOW_UNPINNED=1` (local experiments only).

| Pin | Value | Source |
|---|---|---|
| `DEBIAN_BUILDER` | `debian:trixie@sha256:9c6e381421d0f48d1b8133e573f33c185ee16cbf505eda9c4a8a4791b25ea8a6` | OCI image index (multi-arch) from `registry-1.docker.io` |
| `DEBIAN_RUNTIME` | `debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2` | OCI image index (multi-arch) from `registry-1.docker.io` |
| `FFMPEG_VERSION` / `FFMPEG_SHA256` | `9.0.2` / `8c3850283eb25fa026482078a04051e0be17347b09ef81a0849bec15a96e002e` | `ffmpeg.org/releases/ffmpeg-9.0.2.tar.xz`; contents match git tag `n9.0.2` (plus `VERSION`) |
| `X264_REF` / `X264_SHA256` | `b35605ace3ddf7c1a5d67a2eb553f034aef41d55` / `6eeb82934e69fd51e043bd8c5b0d152839638d1ce7aa4eea65a3fedcf83ff224` | head of `stable` on code.videolan.org (2025-06-08); GitLab `.tar.bz2` archive |
| `NVCODEC_REF` / `NVCODEC_SHA256` | `n13.1.15.0` / `2255bc74d038b95aa4be30f5f66322c2176acbdb90ada1851db6993536fbeaf7` | GitHub tag archive |
| `AMF_REF` / `AMF_SHA256` | `v1.5.3` / `eb7d7d14c239117478f229cf174dc359fa2ba1e0817a7cb16277cc5251709f0f` | GitHub tag archive (~165 MB) |
| `LIBVPL_REF` / `LIBVPL_SHA256` | `v2.17.0` / `4de3e2faf1e8307fb282e4a43f443191810f6a6b0a484fffa7995ba1c814c6ec` | GitHub tag archive |
| `LIBPLACEBO_REF` / `LIBPLACEBO_SHA256` | `v7.387.0` / `3bf5d72786682c194387c33d563872f6bfe202a9816f9dde6535a31a9b2e0d74` | GitLab tag archive (`.tar.gz`); 2026-11-08. Needs API >= 365 to import FFmpeg's Vulkan device on NVIDIA (queue flags) |
| `VULKAN_HEADERS_REF` / `VULKAN_HEADERS_SHA256` | `vulkan-sdk-1.4.363.0` / `4a078be12bef21cfebc09d878b77a63cff9d68f899254a0b00d0e37ef73e7f7e` | GitHub tag archive (KhronosGroup/Vulkan-Headers); 2026-11-08 |
| `GLSLANG_REF` / `GLSLANG_SHA256` | `vulkan-sdk-1.4.363.0` / `cda24ec765e6d2845d106b7caa593f34127195a88524cf87821ff0088fb6edec` | GitHub tag archive (KhronosGroup/glslang); 2026-11-08 |

GitHub/GitLab generate tag archives on demand; they have been stable in
practice, but if one ever changes its hash the build stops rather than proceed.
To re-pin, download the archive, `sha256sum` it, and update the ARG in
`Dockerfile` and the default in `build.sh` together.

---

## 8. Publishing an image: licenses and source (GPL §3)

The binary is GPLv2+ (§4), so whoever publishes an image must also give its
recipients the license texts and access to the corresponding source. This
section is the maintainer's procedure for that.

### What the image already contains

`build.sh` writes these into every image:

- `/opt/ffmpeg/SOURCES`: each source-built component (FFmpeg, x264, and where
  enabled nv-codec-headers, AMF, libvpl, libplacebo, Vulkan-Headers, glslang)
  with its version, upstream URL and the sha256 of the archive it was built
  from, and each Debian library FFmpeg links, by `-dev` package name and
  version. A build made with `ALLOW_UNPINNED=1` says so in a warning at the
  end.
- `/opt/ffmpeg/licenses/ffmpeg/`: FFmpeg's `COPYING.GPLv2`, `COPYING.GPLv3`,
  `COPYING.LGPLv2.1` and `COPYING.LGPLv3`.
- `/opt/ffmpeg/licenses/`: the license text of each source-built library
  (x264, nv-codec-headers, AMF, libvpl, libplacebo, Vulkan-Headers, glslang).
- `/opt/ffmpeg/licenses/debian/`: the Debian `copyright` file of each linked
  library, and of `libvulkan1` where it is installed.
- `/opt/ffmpeg/check.sh`.

The image does **not** contain the source code itself, and `SOURCES` is a
list of where each source came from. It names where Reeltinee publishes the
corresponding source (the source image, below); an image you build yourself and
publish needs its own.

### What must be true of every published image

- `SOURCES` lists **every** source-built component with version, URL and a
  real sha256, and carries no `ALLOW_UNPINNED` warning.
- `SOURCES` lists every Debian-linked library with its package version.
- The license files listed above are all present.
- `check.sh` passes inside the image: no `--enable-nonfree`, and all required
  encoders/decoders/filters present. The Dockerfile runs it, so an image that
  built has passed.
- The **corresponding source** for every GPL/LGPL component is available to
  anyone who receives the binary: either published beside the image (a mirror
  of the exact archives `SOURCES` names, and the Debian source packages for
  the versions it lists), or under a written offer valid for at least three
  years that says whom to ask. Upstream's own download URLs are not enough by
  themselves, because they can go away.
- The place the image is published says where that source is.

### The source bundle

The Dockerfile's `source-bundle` target is that corresponding source, for the
exact build: the upstream archives `build.sh` fetched (each checked against
its pinned sha256, as `SOURCES` names them), the Debian source packages of
every library FFmpeg links at the versions it was built against
(`/opt/ffmpeg/DEBIAN_PACKAGES`), `SOURCES` itself and a `SHA256SUMS` of the
lot. It is not part of the image, and building the image doesn't build it
(`--platform linux/arm64` for the arm64 build's, which links fewer libraries):

```bash
docker buildx build -f ffmpeg/Dockerfile --target source-bundle \
  --build-arg TARGETARCH=amd64 -o type=local,dest=ffmpeg-source .
tar -C ffmpeg-source -czf reeltinee-ffmpeg-source.tar.gz .
```

### Getting the source

`.github/workflows/ffmpeg-image.yml` publishes that bundle beside every FFmpeg
image it pushes, as the image `ghcr.io/reeltinee/reeltinee-ffmpeg-source` with the
same `tree-<hash>` tag (multi-arch like the image: each architecture's bundle is
the source of that architecture's build, so add `--platform linux/arm64` to
`docker create` below for arm64's), and the FFmpeg image's description names it. That keeps
the source available as long as the image is, whatever happens to upstream's
download URLs. To unpack it (the image holds files only and never runs):

```bash
id=$(docker create ghcr.io/reeltinee/reeltinee-ffmpeg-source:tree-<hash> none)
mkdir ffmpeg-source && docker export "$id" | tar -x -C ffmpeg-source
docker rm "$id"
(cd ffmpeg-source && sha256sum -c SHA256SUMS)
```

The tag of the FFmpeg image a server release is built on is in that release's
notes, and `docker inspect` shows it in the image's labels.

### Verifying a built image

```bash
docker run --rm <registry>/reeltinee-ffmpeg:sha-<commit> /opt/ffmpeg/check.sh
docker run --rm <registry>/reeltinee-ffmpeg:sha-<commit> ffmpeg -hide_banner -buildconf
docker run --rm <registry>/reeltinee-ffmpeg:sha-<commit> cat /opt/ffmpeg/SOURCES
```
