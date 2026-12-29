#!/usr/bin/env bash
# MyGo's custom signCommand owns nested code too. Sign the actual copies in
# Resources before sealing the app and before MyGo writes the update archive.
set -euo pipefail
app=$1
for code in "$app/Contents/Resources/bin/mihomo" "$app/Contents/Resources/bin/nelan-mcp" "$app"; do
  test -x "$code"
  /usr/bin/codesign --force --sign - --options runtime "$code"
  /usr/bin/codesign --verify --strict "$code"
done
