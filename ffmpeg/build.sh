#!/bin/sh
# =============================================================================
# build.sh — Reeltinee's redistributable FFmpeg build (configure + compile).
#
# This is the single source of truth for Reeltinee's FFmpeg configure flags. It is
# invoked by ffmpeg/Dockerfile inside the builder stage, but can also be run
# directly on a Debian trixie machine with the build dependencies installed.
#
# Redistribution contract:
#   * We NEVER pass --enable-nonfree.
#   * We use --enable-gpl (needed by libx264/libx265). Result is GPLv2-or-later.
#   * We use GnuTLS (LGPLv2.1+) for TLS instead of OpenSSL (Apache-2.0), which
#     sidesteps the GPLv2 <-> Apache-2.0 incompatibility and avoids --enable-version3.
#   * NVIDIA hardware (NVENC/NVDEC/CUVID + scale_cuda/yadif_cuda) is enabled with
#     cuda-llvm (clang) rather than cuda-nvcc (NVIDIA's proprietary compiler).
#     No CUDA toolkit is installed or linked; the binary
#     dlopen()s the host's libcuda/libnvcuvid at runtime.
#
# POSIX sh, set -eu (no bashisms).
# =============================================================================
set -eu

# ---------------------------------------------------------------------------
# Paths and toolchain
# ---------------------------------------------------------------------------
PREFIX="${PREFIX:-/opt/ffmpeg}"        # final ffmpeg install (copied to runtime)
DEPS="${DEPS:-/opt/ffmpeg_build}"      # external libs install prefix
SRC="${SRC:-/src}"                     # source tarball / build cache
NPROC="${NPROC:-$(nproc 2>/dev/null || echo 4)}"
ARCH="${TARGETARCH:-$(uname -m)}"
# Cross-compiling: BUILDARCH (the machine building) differs from TARGETARCH. Only
# arm64 targets are supported, with Debian's cross toolchain and the arm64 -dev
# packages (multiarch) the Dockerfile installs; amd64 is always built natively.
BUILD_ARCH="${BUILDARCH:-$ARCH}"
case "$BUILD_ARCH" in x86_64) BUILD_ARCH=amd64 ;; aarch64) BUILD_ARCH=arm64 ;; esac
case "$ARCH" in x86_64) ARCH=amd64 ;; aarch64) ARCH=arm64 ;; esac
CROSS=""
DEB_SUFFIX=""
if [ "$BUILD_ARCH" != "$ARCH" ]; then
    case "$ARCH" in
        arm64) CROSS=aarch64-linux-gnu; DEB_SUFFIX=":arm64" ;;
        *) echo "ERROR: cross-compiling for '$ARCH' is not supported (only arm64)" >&2; exit 1 ;;
    esac
    # pkg-config reads only the target's .pc files (and ours in $DEPS), never the build machine's.
    export PKG_CONFIG_LIBDIR="/usr/lib/$CROSS/pkgconfig:/usr/share/pkgconfig"
    echo "==> cross-compiling for $ARCH on $BUILD_ARCH ($CROSS)"
fi

mkdir -p "$PREFIX/bin" "$PREFIX/licenses" "$DEPS/lib/pkgconfig" "$DEPS/include" "$SRC"

export PKG_CONFIG_PATH="$DEPS/lib/pkgconfig:${PKG_CONFIG_PATH:-}"
export PATH="$DEPS/bin:$PATH"

# ---------------------------------------------------------------------------
# Feature switches (overridable from Dockerfile ARGs)
# ---------------------------------------------------------------------------
BUILD_LIBX264="${BUILD_LIBX264:-1}"
BUILD_LIBX265="${BUILD_LIBX265:-1}"
BUILD_LIBVPX="${BUILD_LIBVPX:-1}"
BUILD_LIBPLACEBO="${BUILD_LIBPLACEBO:-auto}" # libplacebo + Vulkan GPU tone mapping (amd64)
ENABLE_VAAPI="${ENABLE_VAAPI:-1}"
ENABLE_QSV="${ENABLE_QSV:-auto}"            # Intel QuickSync (amd64 only)
ENABLE_AMF="${ENABLE_AMF:-auto}"            # AMD AMF (amd64 only)
ENABLE_NVENC="${ENABLE_NVENC:-auto}"        # NVIDIA NVENC/NVDEC/CUVID (amd64)
ENABLE_CUDA="${ENABLE_CUDA:-auto}"          # CUDA filters via clang (amd64)

# Resolve "auto" hardware switches from the target architecture.
case "$ARCH" in
    amd64|x86_64)
        [ "$ENABLE_QSV"   = "auto" ] && ENABLE_QSV=1
        [ "$ENABLE_AMF"   = "auto" ] && ENABLE_AMF=1
        [ "$ENABLE_NVENC" = "auto" ] && ENABLE_NVENC=1
        [ "$ENABLE_CUDA"  = "auto" ] && ENABLE_CUDA=1
        [ "$BUILD_LIBPLACEBO" = "auto" ] && BUILD_LIBPLACEBO=1
        ;;
    arm64|aarch64)
        # QSV is Intel-only; NVENC/NVDEC/CUVID on arm64 (Jetson) is out of scope.
        [ "$ENABLE_QSV"   = "auto" ] && ENABLE_QSV=0
        [ "$ENABLE_AMF"   = "auto" ] && ENABLE_AMF=0
        [ "$ENABLE_NVENC" = "auto" ] && ENABLE_NVENC=0
        [ "$ENABLE_CUDA"  = "auto" ] && ENABLE_CUDA=0
        # The Dockerfile installs libplacebo's build dependencies on amd64 only.
        [ "$BUILD_LIBPLACEBO" = "auto" ] && BUILD_LIBPLACEBO=0
        ;;
    *)
        echo "ERROR: unsupported architecture '$ARCH'" >&2
        exit 1
        ;;
esac

# ---------------------------------------------------------------------------
# Version / source pins: sha256 of the exact archive fetched below. Keep in
# step with the ARGs in ffmpeg/Dockerfile (see ffmpeg/README.md §7).
# ---------------------------------------------------------------------------
FFMPEG_VERSION="${FFMPEG_VERSION:-9.0.2}"
FFMPEG_SHA256="${FFMPEG_SHA256:-8c3850283eb25fa026482078a04051e0be17347b09ef81a0849bec15a96e002e}"
X264_REF="${X264_REF:-b35605ace3ddf7c1a5d67a2eb553f034aef41d55}"  # "stable" branch commit
X264_SHA256="${X264_SHA256:-6eeb82934e69fd51e043bd8c5b0d152839638d1ce7aa4eea65a3fedcf83ff224}"
NVCODEC_REF="${NVCODEC_REF:-n13.1.15.0}"  # nv-codec-headers tag
NVCODEC_SHA256="${NVCODEC_SHA256:-2255bc74d038b95aa4be30f5f66322c2176acbdb90ada1851db6993536fbeaf7}"
AMF_REF="${AMF_REF:-v1.5.3}"
AMF_SHA256="${AMF_SHA256:-eb7d7d14c239117478f229cf174dc359fa2ba1e0817a7cb16277cc5251709f0f}"
LIBVPL_REF="${LIBVPL_REF:-v2.17.0}"
LIBVPL_SHA256="${LIBVPL_SHA256:-4de3e2faf1e8307fb282e4a43f443191810f6a6b0a484fffa7995ba1c814c6ec}"
LIBPLACEBO_REF="${LIBPLACEBO_REF:-v7.387.0}"
LIBPLACEBO_SHA256="${LIBPLACEBO_SHA256:-3bf5d72786682c194387c33d563872f6bfe202a9816f9dde6535a31a9b2e0d74}"
VULKAN_HEADERS_REF="${VULKAN_HEADERS_REF:-vulkan-sdk-1.4.363.0}"  # Khronos Vulkan-Headers tag
VULKAN_HEADERS_SHA256="${VULKAN_HEADERS_SHA256:-4a078be12bef21cfebc09d878b77a63cff9d68f899254a0b00d0e37ef73e7f7e}"
GLSLANG_REF="${GLSLANG_REF:-vulkan-sdk-1.4.363.0}"  # Khronos glslang tag (16.2.0)
GLSLANG_SHA256="${GLSLANG_SHA256:-cda24ec765e6d2845d106b7caa593f34127195a88524cf87821ff0088fb6edec}"
ALLOW_UNPINNED="${ALLOW_UNPINNED:-0}"    # 1 = accept TODO-PIN/empty hashes (local only)

# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------
# fetch URL OUT SHA256
# Downloads and verifies. Fails closed: an empty or TODO-PIN hash is an error
# unless ALLOW_UNPINNED=1, and any mismatch is always an error.
fetch() {
    url="$1"; out="$2"; want="${3:-}"
    echo "==> fetching $url"
    rm -f "$out"
    curl -fsSL --retry 3 -o "$out" "$url"
    case "$want" in
        ""|TODO-PIN)
            if [ "$ALLOW_UNPINNED" != "1" ]; then
                echo "ERROR: no sha256 pin for $url (set ALLOW_UNPINNED=1 to override)" >&2
                exit 1
            fi
            echo "    WARNING: ALLOW_UNPINNED=1 — download NOT verified" >&2
            return 0
            ;;
    esac
    got=$(sha256sum "$out" | awk '{print $1}')
    if [ "$got" != "$want" ]; then
        echo "ERROR: sha256 mismatch for $out" >&2
        echo "  expected: $want" >&2
        echo "  got:      $got" >&2
        exit 1
    fi
    echo "    sha256 verified"
    # The Dockerfile's source-bundle target publishes these exact archives
    # beside the image (the GPL's corresponding source).
    if [ -n "${KEEP_SOURCES:-}" ]; then
        mkdir -p "$KEEP_SOURCES"
        cp "$out" "$KEEP_SOURCES/"
    fi
}

# ---------------------------------------------------------------------------
# Build external libraries that are NOT available (or too old) in Debian
# trixie, and the header-only NVIDIA/AMD SDKs. Everything built here is
# static so it is folded into the ffmpeg/ffprobe binaries.
# ---------------------------------------------------------------------------

# libx264 — GPLv2+. Debian's is 8-bit only; we build 8+10-bit from source.
build_x264() {
    echo "====> building libx264 ($X264_REF)"
    fetch "https://code.videolan.org/videolan/x264/-/archive/${X264_REF}/x264-${X264_REF}.tar.bz2" \
        "$SRC/x264.tar.bz2" "$X264_SHA256"
    rm -rf "$SRC/x264-$X264_REF"
    tar xjf "$SRC/x264.tar.bz2" -C "$SRC"
    cd "$SRC/x264-$X264_REF"
    # shellcheck disable=SC2086
    ./configure --prefix="$DEPS" --enable-static --disable-shared \
        --enable-pic --disable-cli --bit-depth=all \
        ${CROSS:+--host=$CROSS --cross-prefix=$CROSS-}
    make -j "$NPROC"
    make install
    cp COPYING "$PREFIX/licenses/x264-COPYING"
}

# nv-codec-headers (ffnvcodec) — MIT. Header-only; enables nvenc/nvdec/cuvid.
build_nvcodec() {
    echo "====> installing nv-codec-headers ($NVCODEC_REF)"
    fetch "https://github.com/FFmpeg/nv-codec-headers/archive/refs/tags/${NVCODEC_REF}.tar.gz" \
        "$SRC/nvcodec.tar.gz" "$NVCODEC_SHA256"
    rm -rf "$SRC/nv-codec-headers-$NVCODEC_REF"
    tar xzf "$SRC/nvcodec.tar.gz" -C "$SRC"
    cd "$SRC/nv-codec-headers-$NVCODEC_REF"
    make
    make PREFIX="$DEPS" install
    # No LICENSE file upstream; the MIT notice is the header's leading comment.
    sed -n '1,/\*\//p' include/ffnvcodec/nvEncodeAPI.h > "$PREFIX/licenses/nv-codec-headers-LICENSE"
}

# AMD AMF — MIT. Header-only; enables h264_amf/hevc_amf encoders.
build_amf() {
    echo "====> installing AMF headers ($AMF_REF)"
    fetch "https://github.com/GPUOpen-LibrariesAndSDKs/AMF/archive/refs/tags/${AMF_REF}.tar.gz" \
        "$SRC/amf.tar.gz" "$AMF_SHA256"
    amf_dir="$SRC/AMF-${AMF_REF#v}"   # GitHub drops the tag's leading "v"
    rm -rf "$amf_dir"
    tar xzf "$SRC/amf.tar.gz" -C "$SRC"
    mkdir -p "$DEPS/include/AMF"
    cp -r "$amf_dir/amf/public/include/." "$DEPS/include/AMF/"
    cp "$amf_dir/LICENSE.txt" "$PREFIX/licenses/AMF-LICENSE.txt"
}

# oneVPL (libvpl) — MIT. Intel QuickSync dispatch library (amd64 only).
build_libvpl() {
    echo "====> building libvpl ($LIBVPL_REF)"
    fetch "https://github.com/intel/libvpl/archive/refs/tags/${LIBVPL_REF}.tar.gz" \
        "$SRC/libvpl.tar.gz" "$LIBVPL_SHA256"
    vpl_dir="$SRC/libvpl-${LIBVPL_REF#v}"   # GitHub drops the tag's leading "v"
    rm -rf "$vpl_dir" "$SRC/libvpl-build"
    tar xzf "$SRC/libvpl.tar.gz" -C "$SRC"
    cmake -S "$vpl_dir" -B "$SRC/libvpl-build" \
        -DCMAKE_BUILD_TYPE=Release \
        -DCMAKE_INSTALL_PREFIX="$DEPS" \
        -DCMAKE_INSTALL_LIBDIR=lib \
        -DBUILD_SHARED_LIBS=OFF \
        -DBUILD_EXAMPLES=OFF \
        -DBUILD_PREVIEW=OFF \
        -DBUILD_TOOLS=OFF
    cmake --build "$SRC/libvpl-build" -j "$NPROC"
    cmake --install "$SRC/libvpl-build"
    # FFmpeg's configure (7.1 through 9.0) looks up pkg-config module "vpl >= 2.6".
    test -f "$DEPS/lib/pkgconfig/vpl.pc"
    cp "$vpl_dir/LICENSE" "$PREFIX/licenses/libvpl-LICENSE"
}

# Khronos Vulkan-Headers — Apache-2.0 OR MIT. Header-only. FFmpeg 9.0 needs
# Vulkan headers >= 1.3.277 and libplacebo 7 needs 1.4; trixie ships 1.4.309, pinned newer here.
# Installed into $DEPS with a vulkan.pc of their own that names no library
# (nothing links the loader: FFmpeg dlopen()s libvulkan.so.1 at run time); it
# wins over any system vulkan.pc because $DEPS is first on PKG_CONFIG_PATH.
build_vulkan_headers() {
    echo "====> installing Vulkan-Headers ($VULKAN_HEADERS_REF)"
    fetch "https://github.com/KhronosGroup/Vulkan-Headers/archive/refs/tags/${VULKAN_HEADERS_REF}.tar.gz" \
        "$SRC/vulkan-headers.tar.gz" "$VULKAN_HEADERS_SHA256"
    vkh_dir="$SRC/Vulkan-Headers-$VULKAN_HEADERS_REF"
    rm -rf "$vkh_dir"
    tar xzf "$SRC/vulkan-headers.tar.gz" -C "$SRC"
    # What the project's CMake install does: the headers, and the XML
    # registry (libplacebo generates code from vk.xml).
    cp -r "$vkh_dir/include/vulkan" "$vkh_dir/include/vk_video" "$DEPS/include/"
    mkdir -p "$DEPS/share/vulkan"
    rm -rf "$DEPS/share/vulkan/registry"
    cp -r "$vkh_dir/registry" "$DEPS/share/vulkan/registry"
    core="$DEPS/include/vulkan/vulkan_core.h"
    vk_patch=$(sed -n 's/^#define VK_HEADER_VERSION \([0-9][0-9]*\)$/\1/p' "$core")
    vk_minor=$(sed -n 's/^#define VK_HEADER_VERSION_COMPLETE VK_MAKE_API_VERSION(0, 1, \([0-9]\), VK_HEADER_VERSION)$/\1/p' "$core")
    if [ -z "$vk_patch" ] || [ -z "$vk_minor" ]; then
        echo "ERROR: no VK_HEADER_VERSION in $core" >&2
        exit 1
    fi
    {
        echo "prefix=$DEPS"
        echo 'includedir=${prefix}/include'
        echo
        echo "Name: Vulkan-Headers"
        echo "Description: Khronos Vulkan headers $VULKAN_HEADERS_REF (no loader linked)"
        echo "Version: 1.$vk_minor.$vk_patch"
        echo 'Cflags: -I${includedir}'
    } > "$DEPS/lib/pkgconfig/vulkan.pc"
    mkdir -p "$PREFIX/licenses/Vulkan-Headers"
    cp "$vkh_dir/LICENSE.md" "$vkh_dir/LICENSES/Apache-2.0.txt" "$vkh_dir/LICENSES/MIT.txt" \
        "$PREFIX/licenses/Vulkan-Headers/"
}

# glslang — BSD-3-Clause, with MIT and Apple-MIT files and a Bison parser
# under GPL-3 with the Bison exception: all fine in a GPLv2+ binary.
# libplacebo's GLSL -> SPIR-V compiler, built static from source without
# its optimizer (ENABLE_OPT=OFF), because the optimizer is SPIRV-Tools,
# Apache-2.0 only, which a GPLv2 binary can't include (the reason this
# build uses GnuTLS, not OpenSSL). Debian's glslang has the optimizer
# built in, and its shaderc wraps both.
build_glslang() {
    echo "====> building glslang ($GLSLANG_REF)"
    fetch "https://github.com/KhronosGroup/glslang/archive/refs/tags/${GLSLANG_REF}.tar.gz" \
        "$SRC/glslang.tar.gz" "$GLSLANG_SHA256"
    rm -rf "$SRC/glslang-$GLSLANG_REF"
    tar xzf "$SRC/glslang.tar.gz" -C "$SRC"
    cmake -S "$SRC/glslang-$GLSLANG_REF" -B "$SRC/glslang-$GLSLANG_REF/build" \
        -DCMAKE_BUILD_TYPE=Release \
        -DCMAKE_INSTALL_PREFIX="$DEPS" \
        -DCMAKE_INSTALL_LIBDIR=lib \
        -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
        -DBUILD_SHARED_LIBS=OFF \
        -DENABLE_OPT=OFF \
        -DENABLE_HLSL=OFF \
        -DENABLE_SPVREMAPPER=OFF \
        -DENABLE_GLSLANG_BINARIES=OFF \
        -DGLSLANG_TESTS=OFF \
        -DGLSLANG_ENABLE_INSTALL=ON
    cmake --build "$SRC/glslang-$GLSLANG_REF/build" -j "$NPROC"
    cmake --install "$SRC/glslang-$GLSLANG_REF/build"
    if ls "$DEPS"/lib/libSPIRV-Tools*.a >/dev/null 2>&1; then
        echo "ERROR: SPIRV-Tools (Apache-2.0) in $DEPS/lib" >&2
        exit 1
    fi
    cp "$SRC/glslang-$GLSLANG_REF/LICENSE.txt" "$PREFIX/licenses/glslang-LICENSE.txt"
}

# libplacebo — LGPLv2.1+. GPU (Vulkan) HDR tone mapping: FFmpeg's libplacebo
# filter. Static, with glslang (build_glslang) as its shader compiler, and
# none of the optional parts that would add a runtime library (lcms2,
# libdovi, libunwind, xxhash).
# vk-proc-addr is off, so libplacebo doesn't link the Vulkan loader either:
# it runs on the device FFmpeg creates (-init_hw_device vulkan), whose loader
# FFmpeg dlopen()s.
build_libplacebo() {
    echo "====> building libplacebo ($LIBPLACEBO_REF)"
    fetch "https://code.videolan.org/videolan/libplacebo/-/archive/${LIBPLACEBO_REF}/libplacebo-${LIBPLACEBO_REF}.tar.gz" \
        "$SRC/libplacebo.tar.gz" "$LIBPLACEBO_SHA256"
    rm -rf "$SRC/libplacebo-$LIBPLACEBO_REF"
    tar xzf "$SRC/libplacebo.tar.gz" -C "$SRC"
    cd "$SRC/libplacebo-$LIBPLACEBO_REF"
    # meson finds glslang's headers and some of its libraries only on the
    # compiler's search paths (-Dvulkan-sdk covers the rest).
    export CPATH="$DEPS/include" LIBRARY_PATH="$DEPS/lib"
    meson setup build \
        --buildtype=release \
        --default-library=static \
        --prefer-static \
        --prefix="$DEPS" \
        --libdir="$DEPS/lib" \
        -Dvulkan=enabled \
        -Dvk-proc-addr=disabled \
        -Dvulkan-registry="$DEPS/share/vulkan/registry/vk.xml" \
        -Dglslang=enabled \
        -Dvulkan-sdk="$DEPS" \
        -Dshaderc=disabled \
        -Dopengl=disabled \
        -Dd3d11=disabled \
        -Dlcms=disabled \
        -Dlibdovi=disabled \
        -Dunwind=disabled \
        -Dxxhash=disabled \
        -Ddemos=false \
        -Dtests=false
    meson compile -C build
    meson install -C build
    # FFmpeg's configure asks pkg-config for libplacebo's libraries without
    # --static, which would leave out Libs.private, so fold Libs.private
    # and Requires.private into Libs and Requires. Meson names glslang's
    # static archives by path, which FFmpeg's configure moves ahead of
    # -lplacebo (it keeps only -l flags in order, after the objects), so
    # they become -l flags, found in $DEPS/lib (only static archives
    # there), listed twice for archives that need each other. FFmpeg links
    # with g++ (--ld), which brings libstdc++ for glslang's C++.
    pc="$DEPS/lib/pkgconfig/libplacebo.pc"
    echo "--- $pc as installed:"
    cat "$pc"
    unset CPATH LIBRARY_PATH
    if ! grep -qx 'pl_has_glslang=1' "$pc" || ! grep -qx 'pl_has_vulkan=1' "$pc"; then
        echo "ERROR: libplacebo was built without glslang or Vulkan" >&2
        exit 1
    fi
    # FFmpeg refuses (silently, EINVAL) to hand libplacebo a Vulkan device
    # whose queues were made with flags, as on NVIDIA, below API 365.
    pl_api=$(sed -n 's/^Version: *[0-9]*\.\([0-9]*\)\..*/\1/p' "$pc")
    if [ -z "$pl_api" ] || [ "$pl_api" -lt 365 ]; then
        echo "ERROR: libplacebo API ${pl_api:-unknown} < 365" >&2
        exit 1
    fi
    priv_libs=$(sed -n 's/^Libs\.private: *//p' "$pc")
    priv_reqs=$(sed -n 's/^Requires\.private: *//p' "$pc")
    libs="$(sed -n 's/^Libs: *//p' "$pc") $priv_libs"
    archives=""
    others=""
    depslib=$(cd "$DEPS/lib" && pwd -P)
    for l in $libs; do
        case "$l" in
            *.a)
                # Meson may write $DEPS/lib/../lib/libX.a.
                name=$(basename "$l" .a)
                if [ "$(cd "$(dirname "$l")" && pwd -P)" != "$depslib" ] || [ "${name#lib}" = "$name" ]; then
                    echo "ERROR: libplacebo needs $l, outside $DEPS/lib" >&2
                    exit 1
                fi
                archives="$archives -l${name#lib}"
                ;;
            *) others="$others $l" ;;
        esac
    done
    libs="$others$archives$archives"
    sed -i -e '/^Libs\.private:/d' -e '/^Requires\.private:/d' -e '/^Libs:/d' "$pc"
    echo "Libs: $libs" >> "$pc"
    if [ -n "$priv_reqs" ]; then
        if grep -q '^Requires:' "$pc"; then
            sed -i "s|^Requires: \(.*\)|Requires: \1, $priv_reqs|" "$pc"
        else
            echo "Requires: $priv_reqs" >> "$pc"
        fi
    fi
    echo "--- $pc for FFmpeg's configure:"
    cat "$pc"
    cp LICENSE "$PREFIX/licenses/libplacebo-LICENSE"
}

if [ "$BUILD_LIBX264" = "1" ]; then
    build_x264
fi

# ffnvcodec headers are needed by NVENC/NVDEC/CUVID and by the CUDA filters.
if [ "$ENABLE_NVENC" = "1" ] || [ "$ENABLE_CUDA" = "1" ]; then
    build_nvcodec
fi

if [ "$ENABLE_AMF" = "1" ]; then
    build_amf
fi

if [ "$ENABLE_QSV" = "1" ]; then
    build_libvpl
fi

if [ -n "$CROSS" ] && { [ "$BUILD_LIBPLACEBO" = "1" ] || [ "$ENABLE_CUDA" = "1" ] || [ "$ENABLE_QSV" = "1" ]; }; then
    echo "ERROR: libplacebo, CUDA and QSV are not cross-compiled; build those natively" >&2
    exit 1
fi

if [ "$BUILD_LIBPLACEBO" = "1" ]; then
    build_vulkan_headers
    # FFmpeg 9.0's Vulkan code needs headers >= 1.3.277: stop here, not late
    # in FFmpeg's configure, if the pin ever goes below that.
    if ! pkg-config --atleast-version=1.3.277 vulkan; then
        echo "ERROR: BUILD_LIBPLACEBO=1 needs Vulkan headers >= 1.3.277 (have $(pkg-config --modversion vulkan 2>/dev/null || echo none))" >&2
        exit 1
    fi
    build_glslang
    build_libplacebo
fi

# ---------------------------------------------------------------------------
# FFmpeg itself
# ---------------------------------------------------------------------------
echo "====> building FFmpeg $FFMPEG_VERSION"
fetch "https://ffmpeg.org/releases/ffmpeg-${FFMPEG_VERSION}.tar.xz" \
    "$SRC/ffmpeg.tar.xz" "$FFMPEG_SHA256"
rm -rf "$SRC/ffmpeg-$FFMPEG_VERSION"
tar xJf "$SRC/ffmpeg.tar.xz" -C "$SRC"
cd "$SRC/ffmpeg-$FFMPEG_VERSION"

# Optional feature flags (empty string when disabled). These are controlled
# strings (no glob characters), so they are intentionally unquoted below.
X264_FLAG=""; [ "$BUILD_LIBX264" = "1" ] && X264_FLAG="--enable-libx264"
X265_FLAG=""; [ "$BUILD_LIBX265" = "1" ] && X265_FLAG="--enable-libx265"
VPX_FLAG="";  [ "$BUILD_LIBVPX"  = "1" ] && VPX_FLAG="--enable-libvpx"
VAAPI_FLAG="";[ "$ENABLE_VAAPI" = "1" ] && VAAPI_FLAG="--enable-vaapi"
QSV_FLAG="";  [ "$ENABLE_QSV"    = "1" ] && QSV_FLAG="--enable-libvpl"
AMF_FLAG="";  [ "$ENABLE_AMF"    = "1" ] && AMF_FLAG="--enable-amf"
NV_FLAG="";   [ "$ENABLE_NVENC"  = "1" ] && NV_FLAG="--enable-nvenc --enable-nvdec --enable-cuvid"
CUDA_FLAG=""; [ "$ENABLE_CUDA"   = "1" ] && CUDA_FLAG="--enable-cuda-llvm"
FFNV_FLAG=""
if [ "$ENABLE_NVENC" = "1" ] || [ "$ENABLE_CUDA" = "1" ]; then
    # --enable-cuda builds hwcontext_cuda (-hwaccel cuda, hwupload_cuda, scale_cuda);
    # it is autodetected by default, so --disable-autodetect needs it named.
    FFNV_FLAG="--enable-ffnvcodec --enable-cuda"
fi
DRM_FLAG="";  [ "$ENABLE_VAAPI"  = "1" ] && DRM_FLAG="--enable-libdrm"
PLACEBO_FLAG=""
if [ "$BUILD_LIBPLACEBO" = "1" ]; then
    PLACEBO_FLAG="--enable-libplacebo --enable-vulkan"
fi

# Cross-compiling: FFmpeg's own cross mode, with the target's tools
# (aarch64-linux-gnu-gcc, -strip, ...) and pkg-config reading the target's
# .pc files (PKG_CONFIG_LIBDIR, above).
CROSS_FLAGS=""
LINKER="g++"
if [ -n "$CROSS" ]; then
    CROSS_FLAGS="--enable-cross-compile --arch=aarch64 --target-os=linux --cross-prefix=$CROSS- --pkg-config=pkg-config"
    LINKER="$CROSS-g++"
fi

# Portable optimization: -O3 but NO -march=native, so the binary runs on any
# CPU of the same architecture (important for redistributing a public image).
EXTRA_CFLAGS="-O3 -I$DEPS/include"
EXTRA_LDFLAGS="-L$DEPS/lib"

# cuda-llvm needs only clang: FFmpeg compiles its CUDA filters with
# `clang -nocudainc -nocudalib` against its own compat/cuda headers, so no CUDA
# SDK is installed, searched for, or put on any include/library path.
if [ "$ENABLE_CUDA" = "1" ] && ! command -v clang >/dev/null 2>&1; then
    echo "ERROR: ENABLE_CUDA=1 needs clang (or set ENABLE_CUDA=0)" >&2
    exit 1
fi

# ---------------------------------------------------------------------------
# Configure flag list, grouped.
#
# License / baseline:
#   --enable-gpl        GPLv2+ (required by libx264/libx265).
#   --disable-nonfree   Explicit; NEVER enable it. Keeps fdk-aac/npp/etc. out.
#   (no --enable-version3; GnuTLS avoids the GPLv3/OpenSSL question.)
#   --enable-static --disable-shared   embed libav* into ffmpeg/ffprobe.
#   --disable-autodetect   nothing is linked just because a -dev package was
#                       pulled in transitively (e.g. X11/xcb via libva-dev,
#                       which the runtime image would not have); every
#                       external library below is named explicitly instead.
#   --enable-zlib --enable-lzma --enable-iconv   autodetected by default;
#                       re-enabled explicitly (png/zlib streams, tiff, sub charenc).
#
# TLS / network:
#   --enable-gnutls     https:// (LGPLv2.1+). Chosen over openssl deliberately.
#
# Video — software encoders:
#   --enable-libx264 (GPLv2+)          H.264, used by Reeltinee's software path.
#   --enable-libx265 (GPLv2, opt)       HEVC encode; unused today, for parity.
#   --enable-libvpx  (BSD, opt)        VP8/VP9 encode; unused today.
#
# Video — software AV1 decode:
#   --enable-libdav1d (BSD-2)          Fast AV1 software decode.
#
# Scaling / HDR tonemapping:
#   --enable-libzimg (permissive)      zscale (Reeltinee's HDR tonemap fallback).
#   --enable-libplacebo --enable-vulkan (LGPL, amd64)  GPU tone mapping; FFmpeg
#                       dlopen()s the Vulkan loader at run time, never links it.
#
# Subtitles / text rendering:
#   --enable-libass (ISC) + fontconfig/freetype/fribidi/harfbuzz  burn-in.
#
# Audio:
#   --enable-libmp3lame (LGPL)         MP3 encode.
#   --enable-libopus (BSD)             Opus encode.
#   native "aac" is always built; libfdk-aac is deliberately excluded.
#
# Hardware — VAAPI (Intel/AMD, MIT):
#   --enable-vaapi --enable-libdrm
#
# Hardware — Intel QSV (MIT, amd64):
#   --enable-libvpl
#
# Hardware — AMD AMF (MIT headers, amd64):
#   --enable-amf
#
# Hardware — NVIDIA (MIT ffnvcodec headers, amd64):
#   --enable-ffnvcodec --enable-cuda --enable-nvenc --enable-nvdec --enable-cuvid
#                        (no CUDA SDK needed; libcuda/libnvcuvid are dlopen()ed)
#
# Hardware — NVIDIA CUDA filters (amd64):
#   --enable-cuda-llvm   scale_cuda/yadif_cuda/hwupload_cuda compiled by clang.
#                        We do NOT use --enable-cuda-nvcc (proprietary nvcc).
# ---------------------------------------------------------------------------
./configure \
    --prefix="$PREFIX" \
    --bindir="$PREFIX/bin" \
    --enable-static \
    --disable-shared \
    --disable-debug \
    --enable-stripping \
    --disable-doc \
    --disable-ffplay \
    --enable-gpl \
    --disable-nonfree \
    --disable-autodetect \
    --enable-zlib \
    --enable-lzma \
    --enable-iconv \
    --enable-gnutls \
    $X264_FLAG \
    $X265_FLAG \
    $VPX_FLAG \
    --enable-libdav1d \
    --enable-libzimg \
    $PLACEBO_FLAG \
    --enable-libass \
    --enable-libfontconfig \
    --enable-libfreetype \
    --enable-libfribidi \
    --enable-libharfbuzz \
    --enable-libmp3lame \
    --enable-libopus \
    $VAAPI_FLAG \
    $DRM_FLAG \
    $QSV_FLAG \
    $AMF_FLAG \
    $FFNV_FLAG \
    $NV_FLAG \
    $CUDA_FLAG \
    --extra-cflags="$EXTRA_CFLAGS" \
    --extra-ldflags="$EXTRA_LDFLAGS" \
    --extra-libs="-lpthread -lm -ldl" \
    $CROSS_FLAGS \
    --ld="$LINKER" || {
    # configure says only "not found"; the reason is in its log.
    echo "--- configure failed; the end of ffbuild/config.log:" >&2
    tail -n 60 ffbuild/config.log >&2
    exit 1
}

make -j "$NPROC"
make install

# ---------------------------------------------------------------------------
# Licenses + SOURCES (source-offer compliance). See ffmpeg/README.md checklist.
# ---------------------------------------------------------------------------
mkdir -p "$PREFIX/licenses/ffmpeg"
cp COPYING.GPLv2 COPYING.GPLv3 COPYING.LGPLv2.1 COPYING.LGPLv3 "$PREFIX/licenses/ffmpeg/"

# License texts for the Debian-linked libraries (authoritative per-package
# copyright files shipped by Debian).
mkdir -p "$PREFIX/licenses/debian"
for pkg in \
    libass9 libfreetype6 libfontconfig1 libfribidi0 libharfbuzz0b \
    libgnutls30t64 libmp3lame0 libopus0 libvpx9 libzimg2 libdav1d7 \
    libx265-215 libva2 libva-drm2 libdrm2 libnuma1 libstdc++6 \
    zlib1g liblzma5 libzstd1; do
    cp "/usr/share/doc/$pkg/copyright" "$PREFIX/licenses/debian/$pkg.copyright" 2>/dev/null || true
done

# SOURCES file: component, version, URL, sha256 (or Debian package info).
write_sources() {
    {
        echo "Reeltinee redistributable FFmpeg — SOURCES"
        echo "=========================================="
        echo
        echo "The corresponding source of this build (these archives, sha256-verified, and the"
        echo "Debian source packages of the libraries below) is published beside the image"
        echo "Reeltinee releases: ghcr.io/reeltinee/reeltinee-ffmpeg-source, with the same tag as"
        echo "ghcr.io/reeltinee/reeltinee-ffmpeg (ffmpeg/README.md, \"Getting the source\")."
        echo
        echo "Built from source:"
        echo "  ffmpeg           $FFMPEG_VERSION   https://ffmpeg.org/releases/ffmpeg-$FFMPEG_VERSION.tar.xz   sha256:$FFMPEG_SHA256   (LGPLv2.1+/GPLv2+)"
        echo "  x264             $X264_REF         https://code.videolan.org/videolan/x264   sha256:$X264_SHA256   (GPLv2+)"
        if [ "$ENABLE_NVENC" = "1" ]; then
            echo "  nv-codec-headers $NVCODEC_REF      https://github.com/FFmpeg/nv-codec-headers   sha256:$NVCODEC_SHA256   (MIT)"
        fi
        if [ "$ENABLE_AMF" = "1" ]; then
            echo "  AMF              $AMF_REF          https://github.com/GPUOpen-LibrariesAndSDKs/AMF   sha256:$AMF_SHA256   (MIT)"
        fi
        if [ "$ENABLE_QSV" = "1" ]; then
            echo "  libvpl           $LIBVPL_REF       https://github.com/intel/libvpl   sha256:$LIBVPL_SHA256   (MIT)"
        fi
        if [ "$BUILD_LIBPLACEBO" = "1" ]; then
            echo "  libplacebo       $LIBPLACEBO_REF   https://code.videolan.org/videolan/libplacebo   sha256:$LIBPLACEBO_SHA256   (LGPLv2.1+)"
            echo "  Vulkan-Headers   $VULKAN_HEADERS_REF   https://github.com/KhronosGroup/Vulkan-Headers   sha256:$VULKAN_HEADERS_SHA256   (Apache-2.0 OR MIT; headers only)"
            echo "  glslang          $GLSLANG_REF   https://github.com/KhronosGroup/glslang   sha256:$GLSLANG_SHA256   (BSD-3-Clause, MIT; GPL-3 with Bison exception; static, inside libplacebo, no SPIRV-Tools)"
        fi
        echo
        echo "Linked from Debian trixie (source available from Debian + upstream):"
        for pkg in \
            libass-dev libfreetype-dev libfontconfig-dev libfribidi-dev libharfbuzz-dev \
            libgnutls28-dev libmp3lame-dev libopus-dev libzimg-dev libdav1d-dev \
            zlib1g-dev liblzma-dev libzstd-dev; do
            ver=$(dpkg-query -W -f='${Version}' "$pkg$DEB_SUFFIX" 2>/dev/null || echo "?")
            echo "  $pkg   $ver"
        done
        if [ "$BUILD_LIBX265" = "1" ]; then
            echo "  libx265-dev   $(dpkg-query -W -f='${Version}' libx265-dev$DEB_SUFFIX 2>/dev/null || echo '?')"
        fi
        if [ "$BUILD_LIBVPX" = "1" ]; then
            echo "  libvpx-dev    $(dpkg-query -W -f='${Version}' libvpx-dev$DEB_SUFFIX 2>/dev/null || echo '?')"
        fi
        if [ "$ENABLE_VAAPI" = "1" ]; then
            echo "  libva-dev     $(dpkg-query -W -f='${Version}' libva-dev$DEB_SUFFIX 2>/dev/null || echo '?')"
            echo "  libdrm-dev    $(dpkg-query -W -f='${Version}' libdrm-dev$DEB_SUFFIX 2>/dev/null || echo '?')"
        fi
        if [ "$ALLOW_UNPINNED" = "1" ]; then
            echo
            echo "WARNING: built with ALLOW_UNPINNED=1; not for public release."
        fi
    } > "$PREFIX/SOURCES"
    # The Debian packages above, as name=version, for the source bundle.
    sed -n 's/^  \(lib[a-z0-9.+-]*-dev\|zlib1g-dev\) *\([^ ]*\)$/\1=\2/p' "$PREFIX/SOURCES" |
        sed 's/+b[0-9]*$//' > "$PREFIX/DEBIAN_PACKAGES" # a binNMU shares its source's version
}
write_sources

echo "====> build complete: $PREFIX/bin/ffmpeg"
if [ -z "$CROSS" ]; then "$PREFIX/bin/ffmpeg" -version 2>&1 | sed -n '1,3p' || true; fi
