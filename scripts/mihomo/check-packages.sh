#!/usr/bin/env bash
# Check the artifacts CI will upload, without installing or launching them.
set -euo pipefail
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
IFS=, read -ra platforms <<< "$1"
for platform in "${platforms[@]}"; do
  os=${platform%/*}
  arch=${platform#*/}
  target="$os-$arch"
  echo "Checking $target"
  dir="$tmp/$target"
  mkdir "$dir"
  suffix=
  if [[ $os == windows ]]; then
    suffix=.exe
    sevenzip=$(command -v 7zz || command -v 7z)
    "$sevenzip" x "-o$dir" "build/$target"/*-setup-*.exe >/dev/null
  else
    tar -xzf "build/$target"/*.tar.gz -C "$dir"
  fi
  if [[ $os == darwin ]]; then
    dir="$dir/nelan.app/Contents/Resources"
  else
    # MyGo replaces these top-level entries together during an update.
    for entry in bin skills mihomo.LICENSE; do
      grep -Fxq "$entry" "$dir/.mygo-files"
    done
  fi
  for name in mihomo nelan-mcp; do
    file="$dir/bin/$name$suffix"
    [[ $os == windows || -x $file ]]
    info=$(go version -m "$file")
    grep -Eq "^[[:space:]]*path[[:space:]]+.*/$name$" <<< "$info"
    grep -q "GOOS=$os$" <<< "$info"
    grep -q "GOARCH=$arch$" <<< "$info"
  done
  cmp "resources/$target/mihomo.LICENSE" "$dir/mihomo.LICENSE"
  for skill in nelan-explain-route nelan-diagnose-connection nelan-review-change; do
    cmp "skills/$skill/SKILL.md" "$dir/skills/$skill/SKILL.md"
  done
done
