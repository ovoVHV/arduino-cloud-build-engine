#!/usr/bin/env bash
# Build a C5-only layer for a Worker. All writes to flags, split and runtime
# caches happen under a private mount namespace. The vendor SDK stays intact.
set -euo pipefail
if [[ $# != 2 ]]; then echo "usage: bash prepare.sh ABS_BASE NEW_ABS_OUTPUT" >&2; exit 2; fi
base=$1
out=$2
here=$(cd "$(dirname "$0")" && pwd)
[[ $base == /* && $out == /* && $out != "$base"/* && ! -e $out && $(realpath "$base") == "$base" && $(realpath -m "$out") == "$out" ]]
mkdir -m700 "$out"
[[ $(realpath "$out") == "$out" ]]
unshare -m --propagation private bash -seu -- "$base" "$out" "$here" <<'BUILD'
set -o pipefail
base=$1
out=$2
here=$3
[[ $(findmnt -n -o PROPAGATION /) == private ]]
sdk=("$base"/data/packages/esp32/tools/esp32c5-libs/*)
[[ ${#sdk[@]} == 1 && -f "$sdk/versions.txt" ]]
version=$(basename "$sdk")
case $version in
  3.3.13) grep -q '^esp-idf: .* a45de8ccca1$' "$sdk/versions.txt";;
  4.0.0) grep -q '^esp-idf: .* 051e4c4eb20$' "$sdk/versions.txt";;
  *) echo "C5 SDK has not been qualified" >&2; exit 1;;
esac
fp=$base/precompiled-cores/fastpath/esp32c5
[[ -d $fp/split && ! -e $sdk/flags/acbe_psram_order.o ]]
cp -a "$sdk/flags" "$out/flags"
mkdir "$out/split"
mount --bind "$out/flags" "$sdk/flags"
mount --bind "$out/split" "$fp/split"
python3 - "$here" "$fp" "$sdk" <<'PY'
import json, subprocess, sys
from pathlib import Path
here, fp, sdk = map(Path,sys.argv[1:])
flags = sdk / "flags"
obj = flags / "acbe_psram_order.o"
p = json.loads((fp/"profile.json").read_text())
assert p["chip"] == "esp32c5" and "@" + str(flags/"ld_flags_nocref") in p["link_args"]
args = [a.replace("{{SKETCH_DIR}}",str(here)).replace("{{SRC_FILE}}",str(here/"psram_order.c")).replace("{{OBJ_FILE}}",str(obj)) for a in p["c_compile_args"]]
subprocess.run([p["c_compiler_bin"], *args, "-Werror=implicit-function-declaration"],check=True,cwd=flags)
for name in ("ld_flags", "ld_flags_nocref"):
    path = flags / name
    if "esp_psram_mspi_mb_init" in path.read_text():
        sys.exit("SDK already has an initialization override")
    with path.open("a") as f:
        f.write(" -Wl,--wrap=esp_psram_mspi_mb_init -Wl,--wrap=esp_psram_extram_add_to_heap_allocator "+str(obj)+"\n")
PY
BASE=$base ACBE_RELINK_ONLY=1 bash "$here/../prepare-fastpath.sh" esp32c5
nm=("$base"/data/packages/esp32/tools/esp-rv32/*/bin/riscv32-esp-elf-nm)
for tier in core wifi ble; do
  test -s "$out/split/$tier/integrity.json"
  "$nm" "$out/split/$tier/base.sym.elf" | grep -E ' __wrap_esp_psram_mspi_mb_init$'
done
cd "$out"
find flags split -type f -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS
printf '%s\n' "$base" > base
printf '%s\n' "$sdk" > sdk
BUILD
