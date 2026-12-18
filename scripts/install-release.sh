#!/bin/sh
set -e

echo "==> Installing latest release of yawn via mise..."
current_tag=$(git describe --tags --abbrev=0 2>/dev/null || true)
if [ -z "$current_tag" ]; then
  echo "Error: no release tag found"
  exit 1
fi

timeout=${RELEASE_WAIT_SECONDS-600}
interval=${RELEASE_WAIT_INTERVAL-10}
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
version=${current_tag#v}
VERSION="$version" perl -0pi -e 's/("github:Mayurifag\/yawn"\s*=\s*")[^"]+(")/${1}$ENV{VERSION}${2}/' "$config_file"
chezmoi apply "$config"
mise cache clear
mise install "github:Mayurifag/yawn@$version"
