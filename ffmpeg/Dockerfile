# syntax=docker/dockerfile:1.7
# =============================================================================
# Reeltinee's redistributable FFmpeg base image.
#
# Multi-stage BuildKit build on a pinned Debian trixie (13) base, for linux/amd64
# and linux/arm64. The builder runs on the build machine's own architecture: on
# an amd64 machine, arm64 is cross-compiled (Debian's aarch64 toolchain and arm64
# -dev packages), so only the short runtime stage runs under emulation.
# Produces a minimal runtime image that carries:
#   /opt/ffmpeg/{bin,licenses,SOURCES,check.sh}
#   /usr/local/bin/{ffmpeg,ffprobe}
#
# Redistribution contract (enforced by ffmpeg/check.sh):
#   * NEVER --enable-nonfree (no libfdk-aac, no CUDA nvcc/libnpp, no DNN
#     TensorRT/LibTorch backends).
#   * GPLv2+ via --enable-gpl (libx264/libx265). GnuTLS (not OpenSSL) for TLS.
#   * NVIDIA NVENC/NVDEC/CUVID + scale_cuda/yadif_cuda via cuda-llvm (clang),
#     never cuda-nvcc; nothing from NVIDIA's toolchain is installed or linked.
#
# Every source and base image is pinned by sha256 (see ffmpeg/README.md §7).
# build.sh refuses an unpinned (TODO-PIN/empty) hash unless ALLOW_UNPINNED=1.
# =============================================================================

# ---- Base image pins -------------------------------------------------------
# Multi-arch OCI index digests, read from registry-1.docker.io on 2026-11-08.
ARG DEBIAN_BUILDER=debian:trixie@sha256:9c6e381421d0f48d1b8133e573f33c185ee16cbf505eda9c4a8a4791b25ea8a6
ARG DEBIAN_RUNTIME=debian:trixie-slim@sha256:a72b4433de1cf7d6bae0c4cee74d0547f58601a643b3375f070c51600d63b6b2

# =============================================================================
# Builder stage
# =============================================================================
FROM --platform=$BUILDPLATFORM ${DEBIAN_BUILDER} AS builder

ARG TARGETARCH
ARG BUILDARCH

# Source pins: sha256 of the exact archive build.sh downloads (see README §7).
ARG FFMPEG_VERSION=9.0.2
ARG FFMPEG_SHA256=8c3850283eb25fa026482078a04051e0be17347b09ef81a0849bec15a96e002e
# x264 has no releases: a commit on code.videolan.org's "stable" branch.
ARG X264_REF=b35605ace3ddf7c1a5d67a2eb553f034aef41d55
ARG X264_SHA256=6eeb82934e69fd51e043bd8c5b0d152839638d1ce7aa4eea65a3fedcf83ff224
ARG NVCODEC_REF=n13.1.15.0
ARG NVCODEC_SHA256=2255bc74d038b95aa4be30f5f66322c2176acbdb90ada1851db6993536fbeaf7
ARG AMF_REF=v1.5.3
ARG AMF_SHA256=eb7d7d14c239117478f229cf174dc359fa2ba1e0817a7cb16277cc5251709f0f
ARG LIBVPL_REF=v2.17.0
ARG LIBVPL_SHA256=4de3e2faf1e8307fb282e4a43f443191810f6a6b0a484fffa7995ba1c814c6ec
# libplacebo >= 7.365 (API): NVIDIA's driver makes FFmpeg create its Vulkan
# queues with flags, which older libplacebo can't import (silent EINVAL).
ARG LIBPLACEBO_REF=v7.387.0
ARG LIBPLACEBO_SHA256=3bf5d72786682c194387c33d563872f6bfe202a9816f9dde6535a31a9b2e0d74
# Khronos Vulkan-Headers: FFmpeg 9.0 needs >= 1.3.277, libplacebo 7 needs 1.4.
ARG VULKAN_HEADERS_REF=vulkan-sdk-1.4.363.0
ARG VULKAN_HEADERS_SHA256=4a078be12bef21cfebc09d878b77a63cff9d68f899254a0b00d0e37ef73e7f7e
# Khronos glslang, libplacebo's shader compiler, built without SPIRV-Tools.
ARG GLSLANG_REF=vulkan-sdk-1.4.363.0
ARG GLSLANG_SHA256=cda24ec765e6d2845d106b7caa593f34127195a88524cf87821ff0088fb6edec
# Escape hatch for local experiments only: accept a TODO-PIN/empty hash.
ARG ALLOW_UNPINNED=0

# Feature switches ("auto" resolves to the target arch in build.sh).
ARG BUILD_LIBX264=1
ARG BUILD_LIBX265=1
ARG BUILD_LIBVPX=1
ARG BUILD_LIBPLACEBO=auto
ARG ENABLE_VAAPI=1
ARG ENABLE_QSV=auto
ARG ENABLE_AMF=auto
ARG ENABLE_NVENC=auto
ARG ENABLE_CUDA=auto

ENV DEBIAN_FRONTEND=noninteractive
ENV TZ=Etc/UTC

# Common build toolchain + all -dev libraries we link (installed unconditionally
# in the builder for simplicity; the ARGs above only control what gets *linked*).
# NOTE: we install libx265-dev/libvpx-dev even when disabled; harmless.
# libx264-dev is deliberately NOT installed: x264 is built static from the
# pinned commit, and a second (Debian) x264 must not be able to win the link.
# Cross-compiling (BUILDARCH != TARGETARCH): the target's -dev packages
# (name:arm64) and crossbuild-essential-arm64 instead of the build machine's.
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    set -eu; \
    host=""; cross=""; \
    if [ "$TARGETARCH" != "$BUILDARCH" ]; then \
        dpkg --add-architecture "$TARGETARCH"; host=":$TARGETARCH"; cross="crossbuild-essential-$TARGETARCH"; \
    fi; \
    libs=""; \
    for p in libx265-dev libdav1d-dev libvpx-dev libzimg-dev libass-dev libfreetype-dev \
        libfontconfig1-dev libfribidi-dev libharfbuzz-dev libgnutls28-dev libmp3lame-dev \
        libopus-dev libva-dev libdrm-dev libnuma-dev zlib1g-dev liblzma-dev libzstd-dev; do \
        libs="$libs $p$host"; \
    done; \
    apt-get update && apt-get install -y --no-install-recommends $cross $libs \
        build-essential \
        pkg-config \
        curl \
        ca-certificates \
        make \
        cmake \
        meson \
        ninja-build \
        nasm \
        yasm \
        autoconf \
        automake \
        libtool \
        perl \
        python3 \
        xxd \
        xz-utils \
        bzip2

# amd64-only extras:
#   * clang for --enable-cuda-llvm. FFmpeg compiles its CUDA filters with
#     `clang -nocudainc -nocudalib` against its own compat/cuda headers, so no
#     CUDA toolkit is needed (and Debian's lives in non-free: never enabled here).
#   * libplacebo (GPU tone mapping): Jinja2 for its code generators. Its
#     Vulkan headers and its shader compiler, glslang, come from Khronos
#     (build.sh): newer than trixie's, and Debian's glslang carries
#     SPIRV-Tools (Apache-2.0, not for a GPLv2 binary). No glslang/glslc
#     program is installed, so FFmpeg's own Vulkan filters, which would need
#     one, are left out; Reeltinee uses only libplacebo.
RUN --mount=type=cache,target=/var/cache/apt,sharing=locked \
    --mount=type=cache,target=/var/lib/apt,sharing=locked \
    if [ "$TARGETARCH" = "amd64" ]; then \
        apt-get update; \
        if [ "$ENABLE_CUDA" = "1" ] || [ "$ENABLE_CUDA" = "auto" ]; then \
            apt-get install -y --no-install-recommends clang; \
        fi; \
        if [ "$BUILD_LIBPLACEBO" = "1" ] || [ "$BUILD_LIBPLACEBO" = "auto" ]; then \
            apt-get install -y --no-install-recommends python3-jinja2; \
        fi; \
    fi

# Pass ARGs into build.sh via environment.
ENV FFMPEG_VERSION=${FFMPEG_VERSION} \
    FFMPEG_SHA256=${FFMPEG_SHA256} \
    X264_REF=${X264_REF} \
    X264_SHA256=${X264_SHA256} \
    NVCODEC_REF=${NVCODEC_REF} \
    NVCODEC_SHA256=${NVCODEC_SHA256} \
    AMF_REF=${AMF_REF} \
    AMF_SHA256=${AMF_SHA256} \
    LIBVPL_REF=${LIBVPL_REF} \
    LIBVPL_SHA256=${LIBVPL_SHA256} \
    LIBPLACEBO_REF=${LIBPLACEBO_REF} \
    LIBPLACEBO_SHA256=${LIBPLACEBO_SHA256} \
    VULKAN_HEADERS_REF=${VULKAN_HEADERS_REF} \
    VULKAN_HEADERS_SHA256=${VULKAN_HEADERS_SHA256} \
    GLSLANG_REF=${GLSLANG_REF} \
    GLSLANG_SHA256=${GLSLANG_SHA256} \
    BUILD_LIBX264=${BUILD_LIBX264} \
    BUILD_LIBX265=${BUILD_LIBX265} \
    BUILD_LIBVPX=${BUILD_LIBVPX} \
    BUILD_LIBPLACEBO=${BUILD_LIBPLACEBO} \
    ENABLE_VAAPI=${ENABLE_VAAPI} \
    ENABLE_QSV=${ENABLE_QSV} \
    ENABLE_AMF=${ENABLE_AMF} \
    ENABLE_NVENC=${ENABLE_NVENC} \
    ENABLE_CUDA=${ENABLE_CUDA} \
    ALLOW_UNPINNED=${ALLOW_UNPINNED} \
    TARGETARCH=${TARGETARCH} \
    BUILDARCH=${BUILDARCH}

COPY ffmpeg/build.sh /tmp/build.sh
RUN chmod +x /tmp/build.sh && KEEP_SOURCES=/opt/ffmpeg-src/upstream /tmp/build.sh

# =============================================================================
# Source bundle: the corresponding source of this exact build, for the GPL's
# source offer (README §8). Not part of the image: build it on its own with
#   docker buildx build -f ffmpeg/Dockerfile --target source-bundle \
#     -o type=local,dest=ffmpeg-source .
# It holds the upstream archives build.sh fetched (sha256-verified, as named
# in SOURCES) and the Debian source packages of every library FFmpeg links,
# at the versions it was built against.
# =============================================================================
FROM builder AS sources
ARG TARGETARCH
# The packages the runtime stage installs beyond the linked libraries' (VA-API drivers,
# Intel's oneVPL runtime, the Vulkan loader and what it needs): their source too.
ARG RUNTIME_SOURCE_PACKAGES="mesa-va-drivers libva2 libvulkan1 libx11-6 libxext6 libegl1"
ARG RUNTIME_SOURCE_PACKAGES_AMD64="intel-media-va-driver libmfx-gen1.2"
# Reeltinee's own build files: how the binary was configured and built from these sources.
COPY ffmpeg/Dockerfile ffmpeg/build.sh ffmpeg/check.sh ffmpeg/README.md /opt/ffmpeg-src/build/
RUN set -eu; \
    sed -i 's/^Types: deb$/Types: deb deb-src/' /etc/apt/sources.list.d/debian.sources; \
    apt-get update; \
    mkdir -p /opt/ffmpeg-src/debian; cd /opt/ffmpeg-src/debian; \
    xargs -r apt-get source --download-only < /opt/ffmpeg/DEBIAN_PACKAGES; \
    extra="$RUNTIME_SOURCE_PACKAGES"; \
    if [ "$TARGETARCH" = "amd64" ]; then extra="$extra $RUNTIME_SOURCE_PACKAGES_AMD64"; fi; \
    apt-get source --download-only $extra; \
    cp /opt/ffmpeg/SOURCES /opt/ffmpeg-src/SOURCES; \
    cd /opt/ffmpeg-src; find . -type f ! -name SHA256SUMS -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS

FROM scratch AS source-bundle
COPY --from=sources /opt/ffmpeg-src/ /

# =============================================================================
# Runtime stage — minimal image with ffmpeg, ffprobe, shared libs, licenses.
# =============================================================================
FROM ${DEBIAN_RUNTIME} AS runtime

ARG TARGETARCH
ARG BUILD_LIBX265=1
ARG BUILD_LIBVPX=1
ARG BUILD_LIBPLACEBO=auto
ARG ENABLE_VAAPI=1
ARG ENABLE_QSV=auto
ARG FFMPEG_VERSION=9.0.2

ENV DEBIAN_FRONTEND=noninteractive

# Self-contained /opt/ffmpeg tree (binaries + licenses + SOURCES + check.sh).
COPY --from=builder /opt/ffmpeg /opt/ffmpeg

# Binaries on PATH.
RUN ln -sf /opt/ffmpeg/bin/ffmpeg /usr/local/bin/ffmpeg && \
    ln -sf /opt/ffmpeg/bin/ffprobe /usr/local/bin/ffprobe

# Runtime shared libraries (dynamically linked, redistributable). The codec
# libraries we build from source (x264, libvpl) are static and already inside
# the binaries; everything else below is linked from Debian trixie.
# libvpl is only a dispatcher: it dlopen()s an Intel runtime, libmfx-gen1.2
# (oneVPL, Tiger Lake / gen12 and newer; trixie has no Media SDK libmfx1).
# With libplacebo, FFmpeg dlopen()s the Vulkan loader (libvulkan1, 1.4.309:
# the loader passes newer API through to the driver), and the loader reads
# the GPU driver's manifest from /etc/vulkan/icd.d or /usr/share/vulkan/icd.d,
# which the host's container runtime provides (NVIDIA: nvidia_icd.json).
# NVIDIA's ICD library (libGLX_nvidia.so.0, mounted from the host) links
# libX11 and libXext even headless; without libXext the loader skips it and
# Vulkan reports VK_ERROR_INCOMPATIBLE_DRIVER, as NVIDIA's own images avoid
# by installing libxext6. Its Vulkan driver also goes through glvnd's EGL
# (libegl1, which brings libglvnd0), with the vendor file the runtime mounts
# in /usr/share/glvnd/egl_vendor.d; without either, the same error.
RUN set -eux; \
    APT_PKGS="ca-certificates \
        libass9 libfreetype6 libfontconfig1 libfribidi0 libharfbuzz0b \
        libgnutls30t64 \
        libmp3lame0 libopus0 libzimg2 libdav1d7 \
        libva2 libva-drm2 libdrm2 \
        libnuma1 libstdc++6 zlib1g liblzma5 libzstd1"; \
    if [ "$BUILD_LIBX265" = "1" ]; then APT_PKGS="$APT_PKGS libx265-215"; fi; \
    if [ "$BUILD_LIBVPX" = "1" ]; then APT_PKGS="$APT_PKGS libvpx9"; fi; \
    if [ "$TARGETARCH" = "amd64" ] && { [ "$BUILD_LIBPLACEBO" = "1" ] || [ "$BUILD_LIBPLACEBO" = "auto" ]; }; then \
        APT_PKGS="$APT_PKGS libvulkan1 libx11-6 libxext6 libegl1"; \
    fi; \
    apt-get update && apt-get install -y --no-install-recommends $APT_PKGS; \
    if [ -f /usr/share/doc/libvulkan1/copyright ]; then \
        cp /usr/share/doc/libvulkan1/copyright /opt/ffmpeg/licenses/debian/libvulkan1.copyright; \
    fi; \
    if [ "$TARGETARCH" = "amd64" ]; then \
        apt-get install -y --no-install-recommends intel-media-va-driver mesa-va-drivers; \
        if [ "$ENABLE_QSV" = "1" ] || [ "$ENABLE_QSV" = "auto" ]; then \
            apt-get install -y --no-install-recommends libmfx-gen1.2; \
        fi; \
    else \
        apt-get install -y --no-install-recommends mesa-va-drivers; \
    fi; \
    dpkg-query -W -f '${binary:Package} ${Version} ${source:Package} ${source:Version}\n' | sort > /opt/ffmpeg/RUNTIME_PACKAGES; \
    rm -rf /var/lib/apt/lists/*

# Verification (fails the build if nonfree leaked in or a required feature is missing).
COPY ffmpeg/check.sh /opt/ffmpeg/check.sh
RUN chmod +x /opt/ffmpeg/check.sh && /opt/ffmpeg/check.sh

ENV PATH=/usr/local/bin:/opt/ffmpeg/bin:$PATH

LABEL org.opencontainers.image.title="reeltinee-ffmpeg" \
      org.opencontainers.image.description="Redistributable FFmpeg (GPLv2+, no nonfree) for Reeltinee" \
      org.opencontainers.image.version="${FFMPEG_VERSION}" \
      org.opencontainers.image.licenses="GPL-2.0-or-later"

CMD ["ffmpeg", "-version"]
