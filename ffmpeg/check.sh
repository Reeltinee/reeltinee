#!/bin/sh
# =============================================================================
# check.sh — verify a Reeltinee FFmpeg image is redistributable and complete.
#
# Run inside the built image (or on a machine with the built ffmpeg on PATH):
#   /opt/ffmpeg/check.sh
#
# Checks:
#   1. `ffmpeg -buildconf` has NO --enable-nonfree and none of the nonfree /
#      nonredistributable feature flags.
#   2. Every encoder/decoder/filter/muxer/demuxer/protocol Reeltinee actually uses
#      (derived from server/internal/playback/command.go) is present; hardware
#      ones are only
#      required when the matching --enable-* flag is in the buildconf.
#   3. ldd: no unresolved shared library, and no OpenSSL (libssl/libcrypto)
#      linked alongside the GPLv2 code.
#
# POSIX sh, set -eu.
# =============================================================================
set -eu

FFMPEG="${FFMPEG:-ffmpeg}"
FFPROBE="${FFPROBE:-ffprobe}"
FAIL=0

say_ok()   { echo "  ok      $*"; }
say_bad()  { echo "  MISSING $*" >&2; FAIL=$((FAIL + 1)); }

echo "== Reeltinee FFmpeg redistributability + feature check =="
echo

# ---------------------------------------------------------------------------
# 1. Build configuration — no nonfree, no proprietary backends.
# ---------------------------------------------------------------------------
buildconf=$("$FFMPEG" -hide_banner -buildconf 2>/dev/null || true)
if [ -z "$buildconf" ]; then
    echo "ERROR: could not run '$FFMPEG -buildconf' (is ffmpeg installed / on PATH?)" >&2
    exit 1
fi
echo "--- buildconf (first line) ---"
echo "$buildconf" | sed -n '1p'

echo
echo "--- forbidden flags (must all be absent) ---"
for f in \
    --enable-nonfree \
    --enable-openssl \
    --enable-libtls \
    --enable-libfdk-aac \
    --enable-cuda-nvcc \
    --enable-libnpp \
    --enable-libtensorrt \
    --enable-libtorch \
    --enable-libndi_newtek \
    --enable-decklink; do
    if echo "$buildconf" | grep -qF -- "$f"; then
        say_bad "forbidden flag present: $f"
    else
        say_ok "absent: $f"
    fi
done

# ---------------------------------------------------------------------------
# 2. Feature lists. Pull each once.
# ---------------------------------------------------------------------------
encoders=$("$FFMPEG" -hide_banner -encoders 2>/dev/null || true)
decoders=$("$FFMPEG" -hide_banner -decoders 2>/dev/null || true)
filters=$("$FFMPEG" -hide_banner -filters 2>/dev/null || true)
muxers=$("$FFMPEG" -hide_banner -muxers 2>/dev/null || true)
demuxers=$("$FFMPEG" -hide_banner -demuxers 2>/dev/null || true)
protocols=$("$FFMPEG" -hide_banner -protocols 2>/dev/null || true)

require() {
    # require <name> <kind> <list>
    if echo "$3" | grep -qw -- "$1"; then
        say_ok "$2: $1"
    else
        say_bad "$2: $1"
    fi
}

# --- Always required (all architectures) -------------------------------------
echo
echo "--- video/audio/subtitle encoders (software path) ---"
require libx264 encoder "$encoders"
require aac     encoder "$encoders"
require webvtt  encoder "$encoders"
# HEVC goes to a device that plays it but not H.264 (decide.go).
if echo "$buildconf" | grep -qF -- "--enable-libx265"; then
    require libx265 encoder "$encoders"
else
    echo "  (skipped: --enable-libx265 not in buildconf; no software HEVC)"
fi

echo
echo "--- decoders for every codec Reeltinee's probe/transcode can receive ---"
for d in h264 hevc mpeg2video vp8 vp9 vc1 av1; do
    require "$d" decoder "$decoders"
done
for d in aac ac3 eac3 mp3 opus vorbis flac; do
    require "$d" decoder "$decoders"
done

echo
echo "--- filters used by server/internal/playback/command.go ---"
for f in scale yadif tonemap zscale format pad aformat hwdownload overlay; do
    require "$f" filter "$filters"
done

echo
echo "--- muxers / demuxers / protocols ---"
require hls       muxer "$muxers"
require mpegts    muxer "$muxers"
require segment   muxer "$muxers"
require webvtt    muxer "$muxers"
require hls       demuxer "$demuxers"
require mpegts    demuxer "$demuxers"
require mov,mp4,m4a      demuxer "$demuxers"
require matroska,webm    demuxer "$demuxers"
for p in http https file tcp crypto; do
    require "$p" protocol "$protocols"
done

# --- Hardware features, gated on what was compiled in ------------------------
has_flag() { echo "$buildconf" | grep -qF -- "$1"; }

echo
echo "--- VAAPI (libva) ---"
if has_flag "--enable-vaapi"; then
    require h264_vaapi         encoder "$encoders"
    require hevc_vaapi         encoder "$encoders"
    require scale_vaapi        filter  "$filters"
    require deinterlace_vaapi  filter  "$filters"
    require tonemap_vaapi      filter  "$filters"
    require hwupload           filter  "$filters"
else
    echo "  (skipped: --enable-vaapi not in buildconf)"
fi

echo
echo "--- Intel QSV (libvpl) ---"
if has_flag "--enable-libvpl"; then
    require h264_qsv  encoder "$encoders"
    require hevc_qsv  encoder "$encoders"
    require scale_qsv filter  "$filters"
    require vpp_qsv   filter  "$filters"
else
    echo "  (skipped: --enable-libvpl not in buildconf)"
fi

echo
echo "--- AMD AMF ---"
if has_flag "--enable-amf"; then
    require h264_amf encoder "$encoders"
else
    echo "  (skipped: --enable-amf not in buildconf)"
fi

echo
echo "--- NVIDIA NVENC (ffnvcodec) ---"
if has_flag "--enable-nvenc"; then
    require h264_nvenc encoder "$encoders"
    require hevc_nvenc encoder "$encoders"
else
    echo "  (skipped: --enable-nvenc not in buildconf)"
fi

echo
echo "--- NVIDIA CUDA filters (cuda-llvm / clang) ---"
if has_flag "--enable-cuda-llvm"; then
    require scale_cuda    filter "$filters"
    require yadif_cuda    filter "$filters"
    require hwupload_cuda filter "$filters"
else
    echo "  (skipped: --enable-cuda-llvm not in buildconf)"
fi

echo
echo "--- AV1 software decode ---"
if has_flag "--enable-libdav1d"; then
    require libdav1d decoder "$decoders"
fi

echo
echo "--- libplacebo (Vulkan GPU tone mapping, amd64) ---"
if has_flag "--enable-libplacebo"; then
    require libplacebo filter "$filters"
    require hwupload   filter "$filters"
    if "$FFMPEG" -hide_banner -hwaccels 2>/dev/null | grep -qx vulkan; then
        say_ok "hwaccel: vulkan"
    else
        say_bad "hwaccel: vulkan"
    fi
    # Informational: a build host has no GPU driver manifest, so this
    # normally fails with VK_ERROR_INCOMPATIBLE_DRIVER. It shows the loader
    # is found and dlopen()ed.
    echo "  (Vulkan device here, informational:)"
    "$FFMPEG" -hide_banner -v error -init_hw_device vulkan=vk -f lavfi -i nullsrc=s=64x64:d=0.04 \
        -f null - 2>&1 | sed -n '1,3s/^/    /p' || true
else
    echo "  (skipped: --enable-libplacebo not in buildconf)"
fi

# ---------------------------------------------------------------------------
# 3. ldd. Hardware runtimes (libcuda, libnvcuvid, libmfx*, AMF) are dlopen()ed
#    and never appear here, so any "not found" is a real packaging bug.
# ---------------------------------------------------------------------------
echo
echo "--- shared library dependencies ---"
if command -v ldd >/dev/null 2>&1; then
    for bin in "$FFMPEG" "$FFPROBE"; do
        deps=$(ldd "$(command -v "$bin")" 2>&1 || true)
        if echo "$deps" | grep -q "not found"; then
            echo "$deps" | grep "not found" >&2
            say_bad "$bin: unresolved shared libraries"
        else
            say_ok "$bin: all shared libraries resolve"
        fi
        if echo "$deps" | grep -qE 'libssl\.so|libcrypto\.so'; then
            say_bad "$bin: links OpenSSL (incompatible with GPLv2)"
        else
            say_ok "$bin: no OpenSSL"
        fi
    done
else
    say_bad "ldd not available; cannot verify shared libraries"
fi

echo
if [ "$FAIL" -eq 0 ]; then
    echo "== ALL CHECKS PASSED =="
    exit 0
else
    echo "== $FAIL CHECK(S) FAILED ==" >&2
    exit 1
fi
