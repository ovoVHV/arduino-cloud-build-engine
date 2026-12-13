#!/usr/bin/env bash
# Offline post-prewarm gate. Exit nonzero on any unsupported/failed pair.
# Run in a prepared Linux build environment with the Espressif QEMU tools in PATH.
set -euo pipefail
here="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$here"
temp="$(mktemp -d)"
trap 'rm -f "$temp/probe-build"; rmdir "$temp"' EXIT
go build -o "$temp/probe-build" ./tools/board-regress
python3 -B tools/board-regress/regress.py qemu --builder "$temp/probe-build" "$@"
