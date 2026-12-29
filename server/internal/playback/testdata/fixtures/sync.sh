#!/bin/sh
# Copies these playback fixtures into a client's checkout (README.md):
#   sync.sh <client checkout> <directory in it>
# The directory is replaced once the copy is complete, and SOURCE in it holds
# a SHA-256 digest of the files copied and the date they last changed.
set -eu
[ $# -eq 2 ] || { echo "usage: $0 <client checkout> <directory in it>" >&2; exit 2; }
here=$(cd "$(dirname "$0")" && pwd)
dest="$1/$2"
[ -d "$1" ] || { echo "$1: no such checkout" >&2; exit 1; }
changed=$(git -C "$here" log -1 --format=%cs -- . 2>/dev/null || echo unknown)
mkdir -p "$(dirname "$dest")"
work=$(mktemp -d "$(dirname "$dest")/.fixtures.XXXXXX")
installed=
# The previous copy is deleted only once the new one is in its place.
cleanup() {
	if [ -e "$work/old" ] && [ -z "$installed" ]; then
		echo "the previous copy could not be put back: it is in $work/old" >&2
	else
		rm -rf "$work"
	fi
}
trap cleanup EXIT
mkdir "$work/new"
cp -R "$here"/. "$work/new"/
rm -f "$work/new/sync.sh" "$work/new/SOURCE"
# Each step by itself: a pipe would hide a failed one. The digest is that of
# the files' sha256sum lines in the order of their paths.
(cd "$work/new" && find . -type f -exec sha256sum {} +) >"$work/sums"
files=$(find "$work/new" -type f -exec printf x \; | wc -c)
[ "$files" -gt 0 ] && [ "$(wc -l <"$work/sums")" -eq "$files" ] || { echo "not every file has a digest" >&2; exit 1; }
LC_ALL=C sort -k 2 "$work/sums" >"$work/sorted"
sha256sum <"$work/sorted" >"$work/digest"
digest=$(cut -d ' ' -f 1 "$work/digest")
[ ${#digest} -eq 64 ] || { echo "no digest" >&2; exit 1; }
printf 'Reeltinee server/internal/playback/testdata/fixtures, content sha256 %s %s\n' "$digest" "$changed" >"$work/new/SOURCE"
if [ -e "$dest" ]; then mv "$dest" "$work/old"; fi
mv "$work/new" "$dest" || { [ ! -e "$work/old" ] || mv "$work/old" "$dest" || true; exit 1; }
installed=1
echo "copied $((files)) files to $dest ($digest)"
