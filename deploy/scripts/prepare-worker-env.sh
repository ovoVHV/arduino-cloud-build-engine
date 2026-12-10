#!/usr/bin/env bash
# Builds a lean, architecture-isolated Arduino build environment for one Phase-3A Worker pool
# (avr | esp32_xtensa | esp32_riscv) while preserving 100% of verified Phase-2 optimizations.
set -euo pipefail

POOL="${1:?usage: prepare-worker-env.sh <avr|esp32_xtensa|esp32_riscv>}"
BASE="${BASE:-/opt/arduino-cloud-bench}"
CFG_ROOT="${CFG_ROOT:-/src/phase2-baseline}"
CLI_VER="${ARDUINO_CLI_VERSION:-1.6.0}"

mkdir -p "$BASE"/{bin,data,downloads,user/libraries,precompiled-cores/bootloaders,precompiled-cores/cores}

if [ ! -x "$BASE/bin/arduino-cli" ]; then
  curl -fsSL "https://downloads.arduino.cc/arduino-cli/arduino-cli_${CLI_VER}_Linux_64bit.tar.gz" \
    | tar -xz -C "$BASE/bin" arduino-cli
  chmod +x "$BASE/bin/arduino-cli"
fi

cp "$CFG_ROOT/configs/arduino-cli/arduino-cli-install.yaml" "$BASE/arduino-cli-install.yaml"
cp "$CFG_ROOT/scripts/cached-bootloader.sh" "$BASE/bin/cached-bootloader.sh"
chmod +x "$BASE/bin/cached-bootloader.sh"

CLI="$BASE/bin/arduino-cli --config-file $BASE/arduino-cli-install.yaml"
$CLI core update-index

TMP="/tmp/acbe_worker_warm"
rm -rf "$TMP" && mkdir -p "$TMP"/{avr,esp_wifi,build}

cat > "$TMP/avr/avr.ino" << 'EOF'
void setup() { pinMode(LED_BUILTIN, OUTPUT); Serial.begin(115200); }
void loop() { digitalWrite(LED_BUILTIN, HIGH); delay(500); digitalWrite(LED_BUILTIN, LOW); delay(500); }
EOF

cat > "$TMP/esp_wifi/esp_wifi.ino" << 'EOF'
#include <Arduino.h>
#include <WiFi.h>
#include <HTTPClient.h>
void setup() { Serial.begin(115200); WiFi.mode(WIFI_STA); }
void loop() { if (WiFi.status() == WL_CONNECTED) { HTTPClient h; h.begin("http://example.com"); h.end(); } delay(100); }
EOF

case "$POOL" in
  avr)
    $CLI core install arduino:avr@1.8.8
    $CLI compile --fqbn arduino:avr:uno --jobs 4 "$TMP/avr" >/dev/null
    ;;

  esp32_xtensa|esp32_riscv)
    $CLI core install esp32:esp32@4.0.0

    ESP_DIR="$BASE/data/packages/esp32/hardware/esp32/4.0.0"
    SDK_BASE="$BASE/data/packages/esp32/tools"
    ESPTOOL="$SDK_BASE/esptool_py/5.3.1/esptool"
    AR_X32="$SDK_BASE/esp-x32/2512/bin/xtensa-esp-elf-ar"
    STRIP_X32="$SDK_BASE/esp-x32/2512/bin/xtensa-esp-elf-strip"
    AR_RV32="$SDK_BASE/esp-rv32/2512/bin/riscv32-esp-elf-ar"
    STRIP_RV32="$SDK_BASE/esp-rv32/2512/bin/riscv32-esp-elf-strip"

    cp "$CFG_ROOT/configs/esp32-4.0.0/platform.local.txt" "$ESP_DIR/platform.local.txt"

    if [ "$POOL" = "esp32_xtensa" ]; then
      SPECS=(
        "esp32:esp32:esp32|esp32|$AR_X32|$STRIP_X32"
        "esp32:esp32:esp32s2|esp32s2|$AR_X32|$STRIP_X32"
        "esp32:esp32:esp32s3|esp32s3|$AR_X32|$STRIP_X32"
      )
      PRUNE_TOOLS=(esp-rv32 esp32c2-libs esp32c3-libs esp32c5-libs esp32c6-libs esp32h2-libs esp32p4-libs xtensa-esp-elf-gdb riscv32-esp-elf-gdb openocd-esp32)
    else
      SPECS=(
        "esp32:esp32:esp32c3|esp32c3|$AR_RV32|$STRIP_RV32"
        "esp32:esp32:esp32c5|esp32c5|$AR_RV32|$STRIP_RV32"
        "esp32:esp32:esp32c6|esp32c6|$AR_RV32|$STRIP_RV32"
      )
      PRUNE_TOOLS=(esp-x32 esp32-libs esp32s2-libs esp32s3-libs esp32c2-libs esp32h2-libs esp32p4-libs xtensa-esp-elf-gdb riscv32-esp-elf-gdb openocd-esp32)
    fi

    for spec in "${SPECS[@]}"; do
      IFS='|' read -r fqbn chip ar_bin strip_bin <<< "$spec"
      FDIR="$SDK_BASE/${chip}-libs/4.0.0/flags"
      sed 's/-Wl,--cref//g' "$FDIR/ld_flags" > "$FDIR/ld_flags_nocref"

      "$ESPTOOL" --chip "$chip" elf2image --flash-mode dio --flash-freq 80m --flash-size 4MB \
        -o "$BASE/precompiled-cores/bootloaders/${chip}_dio_80m_4MB_qio_80m.bin" \
        "$SDK_BASE/${chip}-libs/4.0.0/bin/bootloader_qio_80m.elf" >/dev/null

      for a in "$SDK_BASE/${chip}-libs/4.0.0/lib"/*.a; do
        "$strip_bin" --strip-debug "$a" 2>/dev/null || true
      done

      $CLI compile --fqbn "$fqbn" --jobs 4 "$TMP/esp_wifi" >/dev/null
      rm -rf "$TMP/build" && mkdir -p "$TMP/build"
      $CLI compile --fqbn "$fqbn" --jobs 4 --build-path "$TMP/build" "$TMP/esp_wifi" >/dev/null
      for lib in WiFi Network HTTPClient NetworkClientSecure; do
        mkdir -p "$ESP_DIR/libraries/$lib/src/$chip"
        objs=$(find "$TMP/build/libraries/$lib" -name '*.o')
        "$ar_bin" rcs "$ESP_DIR/libraries/$lib/src/$chip/lib${lib}.a" $objs
        "$strip_bin" --strip-debug "$ESP_DIR/libraries/$lib/src/$chip/lib${lib}.a" 2>/dev/null || true
      done
      "$strip_bin" --strip-debug "$BASE/precompiled-cores/cores/$(echo "$fqbn" | tr ':' '_')_"*/core.a 2>/dev/null || true
    done

    for lib in WiFi Network HTTPClient NetworkClientSecure; do
      mkdir -p "$ESP_DIR/libraries/$lib/src_cpp_backup"
      find "$ESP_DIR/libraries/$lib/src" -maxdepth 1 \( -name '*.cpp' -o -name '*.c' \) -exec mv {} "$ESP_DIR/libraries/$lib/src_cpp_backup/" \;
      cp "$CFG_ROOT/configs/esp32-4.0.0/libraries/$lib/library.properties" "$ESP_DIR/libraries/$lib/library.properties"
    done

    if [ "$POOL" = "esp32_xtensa" ]; then
      CORE_DIR="$ESP_DIR/cores/esp32"
      SDK="$SDK_BASE/esp32-libs/4.0.0"
      mkdir -p "$CORE_DIR/Arduino.h.gch"
      "$SDK_BASE/esp-x32/2512/bin/xtensa-esp32-elf-g++" -x c++-header "@$SDK/flags/cpp_flags" -w -Os -Werror=return-type -g0 \
        -ftemplate-depth=128 -fmax-errors=20 -ftrack-macro-expansion=0 \
        -DF_CPU=240000000L -DARDUINO=10607 -DARDUINO_ESP32_DEV -DARDUINO_ARCH_ESP32 \
        '-DARDUINO_BOARD="ESP32_DEV"' '-DARDUINO_VARIANT="esp32"' -DARDUINO_PARTITION_default \
        '-DARDUINO_HOST_OS="linux"' '-DARDUINO_FQBN="esp32:esp32:esp32"' \
        -DESP32=ESP32 -DCORE_DEBUG_LEVEL=0 -DARDUINO_RUNNING_CORE=1 -DARDUINO_EVENT_RUNNING_CORE=1 -DARDUINO_USB_CDC_ON_BOOT=0 \
        "@$SDK/flags/defines" -iprefix "$SDK/include/" "@$SDK/flags/includes" \
        -I"$SDK/qio_qspi/include" -I"$CORE_DIR" -I"$ESP_DIR/variants/esp32" \
        "$CORE_DIR/Arduino.h" -o "$CORE_DIR/Arduino.h.gch/esp32.gch"
    fi

    # Prune all unused toolchains and SDKs to keep this worker pool image lean
    for unused in "${PRUNE_TOOLS[@]}"; do
      rm -rf "$SDK_BASE/$unused"
    done
    ;;

  *)
    echo "unsupported pool: $POOL" >&2
    exit 1
    ;;
esac

# Guarantee precompiled core.a timestamps remain newer than platform/library configs
touch "$BASE/precompiled-cores/cores/"*/core.a
rm -rf "$BASE/downloads"/* "$TMP"
echo "Thin worker environment ready for pool=$POOL at $BASE"
