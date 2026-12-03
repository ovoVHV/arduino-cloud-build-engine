#!/usr/bin/env bash
# Start the Phase-2 Go Cloud Compiler Server v2 on Linux
set -euo pipefail

BASE="${BASE:-/opt/arduino-cloud-bench}"
ADDR="${ADDR:-127.0.0.1:18080}"
WORKERS="${WORKERS:-$(nproc)}"
JOBS="${JOBS:-1}"
QUEUE="${QUEUE:-2000}"
TIMEOUT="${TIMEOUT:-120}"
CACHE="${CACHE:-true}"
SANDBOX="${SANDBOX:-true}"

ulimit -n 65535 || true
mkdir -p "$BASE/artifacts" /dev/shm/arduino-jobs

exec "$BASE/bin/cloud-compiler-linux" \
  -addr "$ADDR" \
  -base "$BASE" \
  -tmp /dev/shm/arduino-jobs \
  -workers "$WORKERS" \
  -jobs "$JOBS" \
  -queue "$QUEUE" \
  -timeout "$TIMEOUT" \
  -sandbox="$SANDBOX" \
  -ccache=false \
  -cache="$CACHE"
