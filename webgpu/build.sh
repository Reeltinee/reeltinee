#!/bin/sh
# Builds the new player's files, which Reeltinee serves at /webgpu/, into one archive.
#
# Usage: webgpu/build.sh <engine checkout> <archive.tgz>
#
# The engine checkout is a clone of alchemyyy/WebGPU-Player at ENGINE_COMMIT with webgpu/engine.patch
# applied, its vendor/mediabunny submodule (the engine's Mediabunny fork, at the commit ENGINE_COMMIT
# pins) with webgpu/mediabunny.patch applied, and nothing else changed. It needs Node 22 or newer, make,
# Python 3, and Rust with the wasm32-unknown-unknown target on PATH; the engine installs its pinned
# Emscripten into bin/emsdk.
#
# ENGINE_WASM_ARCHIVE=<earlier archive.tgz> takes the engine's own WebAssembly (the Dolby Vision RPU
# parser and the audio output stage, built from wasm/ at ENGINE_COMMIT, which neither patch touches)
# from an earlier archive instead of building it, for a host without Rust's wasm target or Emscripten's
# download. Rust and Emscripten are then not needed.
# The archive holds the host module (reeltinee-webgpu.js and .css), the engine's libraries, the MPEG-2,
# HEVC, VC-1, MPEG-4 Part 2, E-AC-3 (with AC-3), TrueHD, DTS and WMA decoder packages of the pinned decoders release, the licenses
# of everything in it and build-info.json.
set -eu

ENGINE_COMMIT=0d97a0f
DECODERS_RELEASE=https://github.com/alchemyyy/webgpu-player-decoders/releases/download/v0.1.1
DECODERS="mpeg2 hevc vc1 mpeg4 eac3 truehd dts wma"
# The packages' SHA-256, as the engine's tools/pinned-releases.json pins them at ENGINE_COMMIT
DECODERS_SHA256="8513413531b1dd409cf681510c03ffe7679db9d5cdf9e26b3ce34795893aeff0  mpeg2.wasm
fac88bb851c8ae7ca58cae0c70f96733882ecc15cf3667e5aee167ce9f2aed8c  eac3.wasm
af594a327e706205d3da60050398d34e0cfa0d45c9de809c648c6661df3d8273  truehd.wasm
cc8454c5a6c7672f47c3a4b6ef7e2e4bf412805ab11491687d6f8fbc2bc005db  dts.wasm
c6ded8713db199bfaa268ed3e3d0be8997c4f593d2d382d55086a6b97ed21f11  hevc.wasm
e8582f18b79ff9bc7382fed7ce37d05dbda763433a9dfbd988933da49b479e04  vc1.wasm
e2f7a52f98ab89983a6dd7a14c797841baa4f640caf2908d1274e0c2bb82c5c9  mpeg4.wasm
42c7d0ed7a9d110c3fdbded1a6e9a1cb45c99fddb84c32d5cdfb7ae174f7ffea  wma.wasm"
FFMPEG_LICENSE_SHA256=246041b6ecf9bc32d718a62c57877c78b5eb397b6467e74ed7ae2626ab189c30
DCADEC_LICENSE_SHA256=dc626520dcd53a22f727af3ee42c770e56c97a64fe3adb063799d8ab032fe551
# The decoders release carries no license file, so it comes from the repository at the release tag
DECODERS_LICENSE=https://raw.githubusercontent.com/alchemyyy/webgpu-player-decoders/v0.1.1/LICENSE
DECODERS_LICENSE_SHA256=f9315b834f2db15a72152338803f00a349b9ed076cc04d1f6779eab1323e581c

engine=$(cd "$1" && pwd)
archive=$(cd "$(dirname "$2")" && pwd)/$(basename "$2")
host=$(cd "$(dirname "$0")" && pwd)

cd "$engine"
git merge-base --is-ancestor "$ENGINE_COMMIT" HEAD
# The patch adds files, which a diff shows only once git knows of them
git add -N src test
git diff "$ENGINE_COMMIT" -- src test sandbox/src/contracts sandbox/src/session | cmp -s - "$host/engine.patch" || {
    echo "the engine checkout differs from $ENGINE_COMMIT with webgpu/engine.patch" >&2
    exit 1
}
git submodule update --init --depth 1
mediabunny_commit=$(git ls-tree "$ENGINE_COMMIT" vendor/mediabunny | awk '{print $3}')
[ "$(git -C vendor/mediabunny rev-parse HEAD)" = "$mediabunny_commit" ] &&
    git -C vendor/mediabunny diff "$mediabunny_commit" | cmp -s - "$host/mediabunny.patch" || {
    echo "vendor/mediabunny differs from $mediabunny_commit with webgpu/mediabunny.patch" >&2
    exit 1
}
npm ci
# npm ci's prepare step skips a Mediabunny build already stamped with the pinned commit, which may predate the patch
node scripts/mediabunny.mjs --force
# Clips of live channels' bitstream quirks must read (server/internal/playback/testdata/live-captures)
node "$host/check-captures.mjs" vendor/mediabunny
npm run pinned-releases
if [ -n "${ENGINE_WASM_ARCHIVE:-}" ]; then
    rm -rf bin/wasm
    mkdir -p bin/wasm/libdovi bin/wasm/audio-output-stage
    tar -xzf "$ENGINE_WASM_ARCHIVE" -O ./libraries/libdovi/dovi-rpu-parser.wasm > bin/wasm/libdovi/dovi-rpu-parser.wasm
    tar -xzf "$ENGINE_WASM_ARCHIVE" -O ./libraries/audio-output-stage/audio-output-stage.wasm \
        > bin/wasm/audio-output-stage/audio-output-stage.wasm
else
    make -C wasm emsdk
    make -C wasm all
fi
npm run build

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
ENGINE_DIR=$engine OUT_DIR=$out npx vite build --config "$host/vite.config.mjs"
cp -R bin/libraries "$out/libraries"
cp bin/build-info.json "$out/"
mkdir "$out/wgpud" "$out/licenses"
for name in $DECODERS; do
    cp "bin/wgpud/$name.wasm" "$out/wgpud/"
done
(cd "$out/wgpud" && echo "$DECODERS_SHA256" | sha256sum -c -)
cp LICENSE "$out/licenses/WebGPU-Player.txt"
# Mediabunny (MPL-2.0) is bundled into reeltinee-webgpu.js and the engine's workers
cp vendor/mediabunny/LICENSE "$out/licenses/Mediabunny-MPL-2.0.txt"
curl -fsSL "$DECODERS_LICENSE" -o "$out/licenses/webgpu-player-decoders.txt"
(cd "$out/licenses" && echo "$DECODERS_LICENSE_SHA256  webgpu-player-decoders.txt" | sha256sum -c -)
# FFmpeg's AC-3, E-AC-3, MLP and WMA decoders in eac3.wasm, truehd.wasm and wma.wasm, and libdcadec in dts.wasm, are
# LGPL-2.1-or-later; the release carries their source
curl -fsSL "$DECODERS_RELEASE/FFmpeg-COPYING.LGPLv2.1" -o "$out/licenses/FFmpeg-COPYING.LGPLv2.1"
(cd "$out/licenses" && echo "$FFMPEG_LICENSE_SHA256  FFmpeg-COPYING.LGPLv2.1" | sha256sum -c -)
curl -fsSL "$DECODERS_RELEASE/libdcadec-COPYING.LGPLv2.1" -o "$out/licenses/libdcadec-COPYING.LGPLv2.1"
(cd "$out/licenses" && echo "$DCADEC_LICENSE_SHA256  libdcadec-COPYING.LGPLv2.1" | sha256sum -c -)
cp "$host/NOTICE" "$out/licenses/NOTICE"
# The image's server runs as a non-root user, so everything is world-readable (mktemp -d makes $out 0700)
chmod -R u=rwX,go=rX "$out"
tar -C "$out" --sort=name --owner=0 --group=0 --numeric-owner --mtime=@0 -czf "$archive" .
sha256sum "$archive"
