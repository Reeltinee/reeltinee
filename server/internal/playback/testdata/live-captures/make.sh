#!/bin/sh
# Regenerates the synthetic MPEG-TS clips in this directory (README.md says what each is for).
# Needs ffmpeg with libx264, and Python 3. The bytes depend on the FFmpeg and x264 versions; the
# quirks do not.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
ff() { ffmpeg -hide_banner -loglevel error -y "$@"; }
x264='-preset veryfast -x264-params keyint=60:bframes=2:scenecut=0:aud=1'
tone() { # tone <left Hz> <right Hz> <sample rate>
    echo "-f lavfi -i sine=frequency=$1:sample_rate=$3 -f lavfi -i sine=frequency=$2:sample_rate=$3"
}

# h264-ps-before-aud.ts: H.264 High 4.0 720p59.94 and AAC-LC 48 kHz. x264 writes each access unit as
# AUD, SPS, PPS, SEI, IDR; nal.py moves the parameter sets ahead of the delimiter.
# shellcheck disable=SC2046
ff -f lavfi -i testsrc2=size=1280x720:rate=60000/1001 $(tone 440 660 48000) \
    -filter_complex '[1][2]amerge=inputs=2[a]' -map 0 -map '[a]' -t 0.27 \
    -pix_fmt yuv420p -c:v libx264 -profile:v high -level:v 4.0 -b:v 5M $x264 \
    -c:a aac -b:a 128k -f mpegts "$tmp/720.ts"
python3 "$here/nal.py" ps-before-aud "$tmp/720.ts" "$here/h264-ps-before-aud.ts"

# aac-main-24k.ts: H.264 High 4.2 1080p59.94, and AAC at 24 kHz whose ADTS headers signal AAC Main
# (encoded as LC, then the headers' profile bits rewritten).
# shellcheck disable=SC2046
ff $(tone 330 550 24000) -filter_complex '[0][1]amerge=inputs=2' -t 0.27 \
    -c:a aac -b:a 64k -f adts "$tmp/24k-lc.aac"
python3 "$here/nal.py" adts-main "$tmp/24k-lc.aac" "$tmp/24k-main.aac"
ff -f lavfi -i smptehdbars=size=1920x1080:rate=60000/1001 -i "$tmp/24k-main.aac" -map 0 -map 1 -t 0.27 \
    -pix_fmt yuv420p -c:v libx264 -profile:v high -level:v 4.2 -b:v 6M $x264 \
    -c:a copy -f mpegts "$here/aac-main-24k.ts"
