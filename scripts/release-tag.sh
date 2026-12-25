#!/bin/sh
set -e

tag=$(git describe --tags --abbrev=0 2>/dev/null || true)
if [ -n "$tag" ] && ! printf '%s\n' "$tag" | grep -Eq '^v(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}$'; then
  echo "Expected a vMAJOR.MINOR.PATCH tag, got $tag" >&2
  exit 1
fi
printf '%s\n' "$tag"
