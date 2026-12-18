#!/bin/sh
set -e

current_tag=$(git describe --tags --abbrev=0 2>/dev/null || true)
if [ "${1:-}" = --replace ] && [ -n "$current_tag" ]; then
  echo "Removing previous tag: $current_tag"
  git tag -d "$current_tag" 2>/dev/null || true
  git push origin ":refs/tags/$current_tag" 2>/dev/null || true
  echo "Re-creating the same tag: $current_tag"
  exec "$MAKE" _create_tag TAG="$current_tag"
fi

echo "==> Creating new release..."
current_tag=${current_tag:-v0.0.0}
version=${current_tag#v}
patch=${current_tag##*.}
new_tag="v${version%.*}.$((patch + 1))"
echo "Current tag: $current_tag, New tag: $new_tag"
"$MAKE" _create_tag TAG="$new_tag"
printf "Run make install-release now? [y/N] "
read -r answer || answer=
case "$answer" in
[Yy] | [Yy][Ee][Ss]) "$MAKE" install-release ;;
*) echo "Skipping install-release." ;;
esac
