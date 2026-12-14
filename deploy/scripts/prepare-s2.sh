#!/usr/bin/env bash
# Relink only the S2 split tiers, keeping the original installation intact.
set -euo pipefail
[[ $# == 2 && $1 == /* && $2 == /* && ! -e $2 && $2 != "$1"/* ]]
[[ $(realpath "$1") == "$1" && $(realpath -m "$2") == "$2" ]]
base=$1
dest=$2
here=$(cd "$(dirname "$0")" && pwd)
mkdir -m700 "$dest"
mkdir "$dest/split"
unshare -m --propagation private bash -seu -- "$base" "$dest" "$here" <<'BUILD'
set -o pipefail
[[ $(findmnt -n -o PROPAGATION /) == private ]]
mount --bind "$2/split" "$1/precompiled-cores/fastpath/esp32s2/split"
BASE=$1 ACBE_RELINK_ONLY=1 bash "$3/prepare-fastpath.sh" esp32s2
BUILD
cd "$dest"
test -s split/core/integrity.json
test -s split/wifi/integrity.json
printf '%s\n' "$base" >base
find split -type f -print0 | sort -z | xargs -0 sha256sum >SHA256SUMS
