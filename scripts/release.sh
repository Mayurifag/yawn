#!/bin/sh
set -e

current_tag=$(sh "$(dirname "$0")/release-tag.sh")

old=
if [ "${1:-}" = --replace ] && [ -n "$current_tag" ]; then
  tag=$current_tag
  old=$(git rev-parse --verify "refs/tags/$tag")
  git tag -fa "$tag" -m "Release $tag"
else
  current_tag=${current_tag:-v0.0.0}
  patch=${current_tag##*.}
  tag="${current_tag%.*}.$((patch + 1))"
  git tag -a "$tag" -m "Release $tag"
fi

ref=refs/tags/$tag
new=$(git rev-parse --verify "$ref")
if ! git push --no-follow-tags --force-with-lease="$ref:$old" origin "$new:$ref"; then
  if [ -n "$old" ]; then
    git update-ref "$ref" "$old" "$new"
  else
    git update-ref -d "$ref" "$new"
  fi
  exit 1
fi
[ -z "$old" ] || exit 0

printf "Run make install-release now? [y/N] "
read -r answer || answer=
case "$answer" in
[Yy] | [Yy][Ee][Ss]) "$MAKE" install-release ;;
*) echo "Skipping install-release." ;;
esac
