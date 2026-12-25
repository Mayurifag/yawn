#!/bin/sh
set -e

echo "==> Installing latest release of yawn via mise..."
current_tag=$(sh "$(dirname "$0")/release-tag.sh")
if [ -z "$current_tag" ]; then
  echo "Error: no release tag found"
  exit 1
fi

timeout=${RELEASE_WAIT_SECONDS-600}
interval=${RELEASE_WAIT_INTERVAL-10}
if ! printf '%s:%s\n' "$timeout" "$interval" | grep -Eq '^[0-9]+:[1-9][0-9]*$'; then
  echo "Use a nonnegative RELEASE_WAIT_SECONDS and a positive RELEASE_WAIT_INTERVAL." >&2
  exit 1
fi
elapsed=0
echo "==> Waiting for GitHub release assets for $current_tag..."
until curl -fsSL "https://api.github.com/repos/Mayurifag/yawn/releases/tags/$current_tag" | grep -q '"browser_download_url"'; do
  if [ "$elapsed" -ge "$timeout" ]; then
    echo "Error: release assets for $current_tag were not available after ${timeout}s"
    exit 1
  fi
  sleep "$interval"
  elapsed=$((elapsed + interval))
done

config=$HOME/.config/mise/config.toml
config_file=$(chezmoi source-path "$config")
if [ ! -f "$config_file" ]; then
  echo "Error: $config_file not found"
  exit 1
fi
setting='^([[:blank:]]*"github:Mayurifag/yawn"[[:blank:]]*=[[:blank:]]*")[^"]+(")'
if [ "$(grep -Ec "$setting" "$config_file")" != 1 ]; then
  echo "Expected one yawn version in mise config" >&2
  exit 1
fi
version=${current_tag#v}
mise cache clear github:Mayurifag/yawn
mise install "github:Mayurifag/yawn@$version"
SETTING="$setting" VERSION="$version" perl -0pi -e '
  $updated = s/$ENV{SETTING}/${1}$ENV{VERSION}${2}/m;
  END { die "Missing yawn version in mise config\n" unless $updated }
' "$config_file"
chezmoi apply "$config"
