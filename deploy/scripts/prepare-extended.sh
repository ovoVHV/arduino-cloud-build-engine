#!/usr/bin/env bash
# Prepare an offline, inactive worker root. Never update a running compiler's SDK.
set -euo pipefail
base=${EXTENDED_BASE:-/opt/acbe-boards-20270101}
source_base=${BASE:-/opt/arduino-cloud-bench}
if systemctl is-active --quiet acbe-worker-extended; then
  echo "Extended worker is running; refusing to modify the SDK." >&2
  exit 1
fi
test -x "$source_base/bin/arduino-cli"
test -d "$source_base/user/libraries"
test -s "$source_base/sketches/avr_blink/avr_blink.ino"
mkdir -p "$base"/{bin,data,user/libraries,dl,precompiled-cores/cores}
install -m755 "$source_base/bin/arduino-cli" "$base/bin/arduino-cli"
cp -a "$source_base/user/libraries/." "$base/user/libraries/"
export ARDUINO_DIRECTORIES_USER="$base/user" ARDUINO_DIRECTORIES_DATA="$base/data"
export ARDUINO_DIRECTORIES_DOWNLOADS="$base/dl"
export ARDUINO_BOARD_MANAGER_ADDITIONAL_URLS=https://arduino.esp8266.com/stable/package_esp8266com_index.json
cli="$base/bin/arduino-cli"
if [[ ! -d "$base/data/packages/esp8266/hardware/esp8266/3.1.2" ||
      ! -d "$base/data/packages/arduino/hardware/renesas_uno/1.6.0" ||
      ! -d "$base/data/packages/arduino/hardware/mbed_rp2040/4.6.0" ]]; then
  "$cli" core update-index
  for core in esp8266:esp8266@3.1.2 arduino:renesas_uno@1.6.0 arduino:mbed_rp2040@4.6.0; do
    "$cli" core install "$core" --skip-post-install --skip-pre-uninstall
  done
fi
for id in esp8266:esp8266:{generic,nodemcuv2,d1_mini} arduino:renesas_uno:{minima,unor4wifi} arduino:mbed_rp2040:pico; do
  # The CLI hashes the sketch path independently of FQBN. Never share a seed directory.
  cache="$base/prep/${id##*:}"
  if compgen -G "$base/precompiled-cores/cores/${id//:/_}_*/core.a" >/dev/null; then
    continue
  fi
  ARDUINO_BUILD_CACHE_PATH="$cache" "$cli" compile --jobs 2 --fqbn "$id" "$source_base/sketches/avr_blink"
  cp -a "$cache"/cores/"${id//:/_}"_* "$base/precompiled-cores/cores/"
done
