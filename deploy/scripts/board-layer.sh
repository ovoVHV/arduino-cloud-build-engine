#!/usr/bin/env bash
# Emit a systemd Service drop-in for two previously qualified, root-owned layers.
# Usage: bash board-layer.sh /opt/acbe-board-layers/RELEASE > .../70-board-layer.conf
set -euo pipefail
[[ $# == 1 && $1 =~ ^/opt/acbe-board-layers/[a-zA-Z0-9._-]+$ && $(realpath "$1") == "$1" ]]
root=$1
echo '[Service]'
for v in 3 4; do
    base=/opt/arduino-cloud-bench
    [[ $v != 3 ]] || base=$base-esp32-3.3.13
    fp=$base/precompiled-cores/fastpath
    sdk=("$base"/data/packages/esp32/tools/esp32c5-libs/*)
    [[ ${#sdk[@]} == 1 && -d $sdk/flags ]]
    for chip in esp32c5 esp32s2; do
        d=$root/$v/$chip
        [[ $(cat "$d/base") == "$base" && -d $fp/$chip/split ]]
        [[ -z $(find "$d" \( -type l -o ! -user root -o -perm /022 \) -print -quit) ]]
        (cd "$d" && sha256sum -c --quiet SHA256SUMS)
        for tier in core wifi; do
            test -s "$d/split/$tier/integrity.json"
        done
        if [[ $chip == esp32c5 ]]; then
            [[ $(cat "$d/sdk") == "$sdk" && -s $d/flags/acbe_psram_order.o ]]
            test -s "$d/split/ble/integrity.json"
            echo "BindReadOnlyPaths=$d/flags:$sdk/flags"
        fi
        echo "BindReadOnlyPaths=$d/split:$fp/$chip/split"
    done
done
test -s "$root/qualified.env"
test "$(wc -l <"$root/qualified.env")" = 1
grep -Eq '^ACBE_SPLIT_LINK_BOARDS=esp32:esp32:esp32(s[23]|c[356])?(,esp32:esp32:esp32(s[23]|c[356])?)*$' "$root/qualified.env"
echo "EnvironmentFile=$root/qualified.env"
