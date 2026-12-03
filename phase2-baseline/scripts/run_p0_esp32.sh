#!/usr/bin/env bash
set -eu
BASE="/opt/arduino-cloud-bench"
SRV="$BASE/bin/cloud-compiler-linux"
LT="$BASE/bin/loadtest-linux"

rm -rf "$BASE/artifacts"/* /dev/shm/arduino-jobs
mkdir -p "$BASE/artifacts" /dev/shm/arduino-jobs
ulimit -n 65535 || true

rm -f /tmp/p0_esp32_sys.log /tmp/p0_esp32.done
(
  max_used=0
  min_avail=999999
  samples=0
  while true; do
    read -r used avail < <(free -m | awk '/^Mem:/ {print $3, $7}')
    load1=$(awk '{print $1}' /proc/loadavg)
    if [ "$used" -gt "$max_used" ]; then max_used=$used; fi
    if [ "$avail" -lt "$min_avail" ]; then min_avail=$avail; fi
    samples=$((samples + 1))
    echo "$max_used $min_avail $used $avail $load1 $samples" > /tmp/p0_esp32_sys.log
    sleep 2
  done
) &
MON_PID=$!

"$SRV" -addr 127.0.0.1:18080 -base "$BASE" -tmp /dev/shm/arduino-jobs \
  -workers 4 -jobs 1 -queue 2000 -timeout 180 -sandbox=true -ccache=false -cache=false \
  >/tmp/p0_esp32_srv.log 2>&1 &
SRV_PID=$!

cleanup() {
  kill "$SRV_PID" "$MON_PID" 2>/dev/null || true
  wait "$SRV_PID" "$MON_PID" 2>/dev/null || true
  touch /tmp/p0_esp32.done
}
trap cleanup EXIT
sleep 1

echo "================================================================="
echo "P0-2A: 25 UNIQUE ESP32-C3 (RISC-V) WiFi+HTTP (25 Conc, 0% Cache, 0 Singleflight)"
echo "================================================================="
"$LT" -url http://127.0.0.1:18080 -fqbn esp32:esp32:esp32c3 -sketch esp32-wifi \
  -total 25 -concurrency 25 -unique 25 -offset 20000 -download=true
echo "Peak/MinAvail/Cur/Avail/Load/Samples: $(cat /tmp/p0_esp32_sys.log)"

echo ""
echo "================================================================="
echo "P0-2B: 100 UNIQUE ESP32 Classic WiFi+HTTP (100 Conc, 0% Cache, 0 Singleflight)"
echo "================================================================="
"$LT" -url http://127.0.0.1:18080 -fqbn esp32:esp32:esp32 -sketch esp32-wifi \
  -total 100 -concurrency 100 -unique 100 -offset 30000 -download=true
echo "Peak/MinAvail/Cur/Avail/Load/Samples: $(cat /tmp/p0_esp32_sys.log)"

echo ""
echo "=== FINAL P0-2 SERVER METRICS ==="
curl -s http://127.0.0.1:18080/v1/metrics | jq '{total_requests, l0_cache_hits, singleflight_hits, compiled_ok, compiled_err, avg_compile_ms, avg_queue_ms, downloads_ok, download_bytes}'
echo "=== /dev/shm residual count ==="
ls -A /dev/shm/arduino-jobs | wc -l
echo "=== Distinct artifact dirs ==="
ls -1 "$BASE/artifacts" | wc -l
rm -rf "$BASE/artifacts"/*
