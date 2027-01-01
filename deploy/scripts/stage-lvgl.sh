#!/usr/bin/env bash
# Stage an audited Arduino library outside the running SDK. The caller owns rollout.
set -euo pipefail
dest=${1:?usage: stage-lvgl.sh NEW_DIRECTORY [verified-download.zip]}
[[ ! -e $dest && ! -L $dest ]]
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
if [[ -n ${2:-} ]]; then
  cp -- "$2" "$tmp/library.zip"
else
  curl -fsSL --proto '=https' --proto-redir '=https' --max-time 120 \
    https://downloads.arduino.cc/libraries/github.com/lvgl/lvgl-8.4.0.zip -o "$tmp/library.zip"
fi
echo "0487821684e1ab7c8bebbf83c7ce45722a596b189ff53ef4471c2e3129abe21e  $tmp/library.zip" | sha256sum -c -
python3 -m zipfile -e "$tmp/library.zip" "$tmp/unpack"
src="$tmp/unpack/lvgl-8.4.0"
mkdir "$tmp/lvgl"
cp -R "$src"/{src,library.properties,LICENCE.txt,lvgl.h,lv_conf_template.h} "$tmp/lvgl/"
# Keep the fallback inside the hashed library. Upstream's __has_include branch
# still gives a sketch-local lv_conf.h priority over this default.
sed 's/^#if 0 \/\*Set it to/#if 1 \/*Set it to/' "$src/lv_conf_template.h" > "$tmp/lvgl/lv_conf.h"
sed -i 's|"../../lv_conf.h"|"../lv_conf.h"|' "$tmp/lvgl/src/lv_conf_internal.h"
grep -Fq '#if 1 /*Set it to' "$tmp/lvgl/lv_conf.h"
grep -Fq '#include "../lv_conf.h"' "$tmp/lvgl/src/lv_conf_internal.h"
chmod -R a+rX "$tmp/lvgl"
mv -T "$tmp/lvgl" "$dest"
