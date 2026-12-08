#!/bin/sh
# Вендорит xterm.js и addon-fit в cmd/walrus-web/web/vendor для локальной
# сборки. В Docker этот же шаг выполняется отдельной стадией Dockerfile, так
# что готовый образ работает офлайн.
set -eu

root=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
dest="$root/cmd/walrus-web/web/vendor"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cd "$tmp"
npm init -y >/dev/null 2>&1
npm install --no-audit --no-fund --loglevel=error \
  @xterm/xterm@5.5.0 \
  @xterm/addon-fit@0.10.0

rm -rf "$dest/xterm" "$dest/addon-fit"
mkdir -p "$dest/xterm" "$dest/addon-fit"
cp -R node_modules/@xterm/xterm/css node_modules/@xterm/xterm/lib "$dest/xterm/"
cp -R node_modules/@xterm/addon-fit/lib "$dest/addon-fit/"

echo "xterm.js скопирован в $dest"
