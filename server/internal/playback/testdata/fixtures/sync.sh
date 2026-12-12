#!/bin/sh
# Copies these playback fixtures into a client's checkout (README.md):
#   sync.sh <client checkout> <directory in it>
# The directory is replaced, and SOURCE in it names the server commit the
# fixtures came from.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <client checkout> <directory in it>" >&2; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)
dest="$1/$2"
[ -d "$1" ] || { echo "$1: no such checkout" >&2; exit 1; }
commit=$(git -C "$here" log -1 --format='%H %cs' -- . 2>/dev/null || echo unknown)
rm -rf "$dest"
mkdir -p "$dest"
cp -R "$here"/. "$dest"/
rm -f "$dest/sync.sh"
printf 'Reeltinee server/internal/playback/testdata/fixtures at %s\n' "$commit" >"$dest/SOURCE"
echo "copied $(find "$dest" -type f | wc -l | tr -d ' ') files to $dest ($commit)"
