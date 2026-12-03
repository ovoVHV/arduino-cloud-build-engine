#!/bin/sh
set -e
MCU="$1"; FMODE="$2"; FFREQ="$3"; FSIZE="$4"; BOOT="$5"; BFREQ="$6"; OUT="$7"; ESPTOOL="$8"; ELF="$9"
CACHE="/opt/arduino-cloud-bench/precompiled-cores/bootloaders/${MCU}_${FMODE}_${FFREQ}_${FSIZE}_${BOOT}_${BFREQ}.bin"
if [ -f "$CACHE" ]; then
  exec cp -f "$CACHE" "$OUT"
fi
exec "$ESPTOOL" --chip "$MCU" elf2image --flash-mode "$FMODE" --flash-freq "$FFREQ" --flash-size "$FSIZE" -o "$OUT" "$ELF"
