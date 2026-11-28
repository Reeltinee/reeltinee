#!/bin/sh
# Prints the licence texts of everything compiled into the server binary: the Go
# standard library and each module ./cmd/reeltinee imports (LICENSE, COPYING and
# NOTICE files from the module cache). server/Dockerfile ships the result in the image
# as /usr/share/doc/reeltinee/THIRD_PARTY_LICENSES-server.txt.
#
#   ./third-party-licenses.sh [go build tags] > out.txt     (from server/)
set -eu
tags=${1:-}
echo "Reeltinee server: licences of the Go code compiled into it"
echo "=========================================================="
echo
echo "## Go standard library ($(go env GOVERSION))"
echo
cat "$(go env GOROOT)/LICENSE"
go list -tags "$tags" -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/reeltinee |
  sort -u | while read -r path version dir; do
    files=$(find "$dir" -maxdepth 1 -type f \( -iname 'LICEN[CS]E*' -o -iname 'COPYING*' -o -iname 'NOTICE*' \) | sort)
    [ -n "$files" ] || { echo "no licence file in $path $version" >&2; exit 1; }
    for f in $files; do
      echo
      echo "## $path $version: $(basename "$f")"
      echo
      cat "$f"
    done
  done
