#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
dest="${1:-$HOME/.local/bin}"
case "$dest" in
    /*) ;;
    *) echo "Expected an absolute directory." >&2; exit 2 ;;
esac
if [ -e "$dest/svcs" ] || [ -L "$dest/svcs" ]; then
    echo "Already exists: $dest/svcs" >&2
    exit 1
fi
mkdir -p "$dest"
stage=$(mktemp -d "$dest/.svcs-build.XXXXXXXX")
trap 'unlink "$stage/svcs" 2>/dev/null || true; rmdir "$stage"' EXIT
go build -o "$stage/svcs" ./cmd/svcs
ln -h "$stage/svcs" "$dest/svcs"
printf 'Installed %s/svcs\n' "$dest"
