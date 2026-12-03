#!/usr/bin/env bash
# Reproducible setup script for the Phase-2 Frozen Baseline environment
# Target OS: Ubuntu 22.04 / 24.04 x86_64
set -euo pipefail

BASE="${BASE:-/opt/arduino-cloud-bench}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq bubblewrap ccache time jq tar gzip curl python3 >/dev/null

mkdir -p "$BASE"/{bin,data,downloads,user,precompiled-cores/bootloaders,ccache,artifacts,sketches,scripts}

# 1. Install arduino-cli (Phase-2 verified: v1.6.0)
if [ ! -x "$BASE/bin/arduino-cli" ]; then
  curl -fsSL https://downloads.arduino.cc/arduino-cli/arduino-cli_latest_Linux_64bit.tar.gz \
    | tar -xz -C "$BASE/bin" arduino-cli
fi

cp "$REPO_ROOT/configs/arduino-cli/arduino-cli-install.yaml" "$BASE/arduino-cli-install.yaml"
cp "$REPO_ROOT/configs/arduino-cli/cli-sandbox.yaml" "$BASE/cli-sandbox.yaml"
cp "$REPO_ROOT/scripts/cached-bootloader.sh" "$BASE/bin/cached-bootloader.sh"
chmod +x "$BASE/bin/cached-bootloader.sh"

CLI="$BASE/bin/arduino-cli --config-file $BASE/arduino-cli-install.yaml"
$CLI core update-index
$CLI core install arduino:avr@1.8.8
$CLI core install esp32:esp32@4.0.0
rm -rf "$BASE/downloads"/*

ESP_DIR="$BASE/data/packages/esp32/hardware/esp32/4.0.0"
SDK_BASE="$BASE/data/packages/esp32/tools"
ESPTOOL="$SDK_BASE/esptool_py/5.3.1/esptool"
AR_X32="$SDK_BASE/esp-x32/2512/bin/xtensa-esp-elf-ar"
STRIP_X32="$SDK_BASE/esp-x32/2512/bin/xtensa-esp-elf-strip"
AR_RV32="$SDK_BASE/esp-rv32/2512/bin/riscv32-esp-elf-ar"
STRIP_RV32="$SDK_BASE/esp-rv32/2512/bin/riscv32-esp-elf-strip"

# 2. Create ld_flags_nocref (removes -Wl,--cref; preserves exact ld_libs order!)
for chip in esp32 esp32s3 esp32c3; do
  FDIR="$SDK_BASE/${chip}-libs/4.0.0/flags"
  sed 's/-Wl,--cref//g' "$FDIR/ld_flags" > "$FDIR/ld_flags_nocref"
done

# 3. Install platform.local.txt (-g0 after cpp_flags, -Wl,-S, ld_flags_nocref, cached bootloader, unpadded merge-bin)
cp "$REPO_ROOT/configs/esp32-4.0.0/platform.local.txt" "$ESP_DIR/platform.local.txt"

# 4. Pre-generate cached bootloaders
for chip in esp32 esp32s3 esp32c3; do
  "$ESPTOOL" --chip "$chip" elf2image --flash-mode dio --flash-freq 80m --flash-size 4MB \
    -o "$BASE/precompiled-cores/bootloaders/${chip}_dio_80m_4MB_qio_80m.bin" \
    "$SDK_BASE/${chip}-libs/4.0.0/bin/bootloader_qio_80m.elf" >/dev/null
done

# 5. Strip DWARF debug info from ESP32 / S3 / C3 SDK static archives (byte-for-byte identical .bin output)
for pair in "esp32:$STRIP_X32" "esp32s3:$STRIP_X32" "esp32c3:$STRIP_RV32"; do
  chip="${pair%%:*}"; strip_bin="${pair#*:}"
  for a in "$SDK_BASE/${chip}-libs/4.0.0/lib"/*.a; do
    "$strip_bin" --strip-debug "$a" 2>/dev/null || true
  done
done

# 6. Pre-warm core.a for AVR Uno, ESP32, ESP32-S3, ESP32-C3 + build precompiled=full WiFi/HTTP static archives
TMP="/dev/shm/phase2_setup_warm"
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

$CLI compile --fqbn arduino:avr:uno --jobs 4 "$TMP/avr" >/dev/null
for spec in "esp32:esp32:esp32|esp32|$AR_X32|$STRIP_X32" "esp32:esp32:esp32s3|esp32s3|$AR_X32|$STRIP_X32" "esp32:esp32:esp32c3|esp32c3|$AR_RV32|$STRIP_RV32"; do
  IFS='|' read -r fqbn chip ar_bin strip_bin <<< "$spec"
  # Warm global core.a cache into precompiled-cores
  $CLI compile --fqbn "$fqbn" --jobs 4 "$TMP/esp_wifi" >/dev/null
  # Build isolated library .o for archiving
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

# 7. Enable precompiled=full on WiFi/Network/HTTPClient/NetworkClientSecure and move .cpp out of libsdetect path
for lib in WiFi Network HTTPClient NetworkClientSecure; do
  mkdir -p "$ESP_DIR/libraries/$lib/src_cpp_backup"
  find "$ESP_DIR/libraries/$lib/src" -maxdepth 1 \( -name '*.cpp' -o -name '*.c' \) -exec mv {} "$ESP_DIR/libraries/$lib/src_cpp_backup/" \;
  cp "$REPO_ROOT/configs/esp32-4.0.0/libraries/$lib/library.properties" "$ESP_DIR/libraries/$lib/library.properties"
done

# 8. Build GCC Precompiled Header (Arduino.h.gch/esp32.gch)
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

# 9. CRITICAL: Ensure precompiled core.a timestamps are newer than modified platform/library files
touch "$BASE/precompiled-cores/cores/"*/core.a
rm -rf "$TMP"
echo "Phase-2 baseline environment ready at $BASE"
