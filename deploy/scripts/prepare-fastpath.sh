#!/usr/bin/env bash
# Generates offline, BoM-v3-auditable Direct Fast-Path profiles and composite PCH headers
# under $BASE/precompiled-cores/fastpath/<chip>/ without modifying any existing core or SDK files.
#
# Usage:
#   prepare-fastpath.sh [all|avr|esp32_xtensa|esp32_riscv]
set -euo pipefail

POOL="${1:-all}"
BASE="${BASE:-/opt/arduino-cloud-bench}"
FP_ROOT="$BASE/precompiled-cores/fastpath"
TMP="/tmp/acbe_fp_gen_$$"
trap 'rm -rf "$TMP"' EXIT

mkdir -p "$FP_ROOT" "$TMP"

python3 -u - "$POOL" "$BASE" "$FP_ROOT" "$TMP" << 'PYEOF'
import json, os, shlex, shutil, subprocess, sys

pool, base, fp_root, tmp = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]

BOARD_TARGETS = {
    "avr": [
        ("avr", "arduino:avr:uno",
         'void setup(){pinMode(LED_BUILTIN,OUTPUT);Serial.begin(115200);Serial.println("fp-seed-avr");}\nvoid loop(){digitalWrite(LED_BUILTIN,HIGH);delay(250);}\n',
         0, 32256, 2048)
    ],
    "esp32_xtensa": [
        ("esp32", "esp32:esp32:esp32",
         '#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin("http://example.com");h.end();}delay(250);}\n',
         0x1000, 1310720, 327680),
        ("esp32s3", "esp32:esp32:esp32s3",
         '#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin("http://example.com");h.end();}delay(250);}\n',
         0x0000, 1310720, 327680),
    ],
    "esp32_riscv": [
        ("esp32c3", "esp32:esp32:esp32c3",
         '#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin("http://example.com");h.end();}delay(250);}\n',
         0x0000, 1310720, 327680),
    ],
}

targets = []
if pool == "all":
    for k in ("avr", "esp32_xtensa", "esp32_riscv"):
        targets.extend(BOARD_TARGETS[k])
elif pool in BOARD_TARGETS:
    targets.extend(BOARD_TARGETS[pool])
else:
    sys.exit(f"unsupported pool: {pool}")

AVR_ALLOWED = [
    "Arduino.h", "HardwareSerial.h", "Print.h", "Printable.h", "Stream.h", "WString.h",
    "WCharacter.h", "pins_arduino.h", "binary.h", "USBAPI.h",
    "stdint.h", "stdlib.h", "stdio.h", "string.h", "math.h", "ctype.h", "stdbool.h",
    "stddef.h", "inttypes.h", "limits.h", "float.h", "errno.h", "assert.h", "stdarg.h",
]
ESP32_ALLOWED = AVR_ALLOWED + [
    "WiFi.h", "WiFiType.h", "WiFiGeneric.h", "WiFiSTA.h", "WiFiAP.h", "WiFiScan.h",
    "WiFiMulti.h", "WiFiClient.h", "WiFiServer.h", "WiFiUdp.h",
    "HTTPClient.h", "Network.h", "NetworkClient.h", "NetworkClientSecure.h",
    "NetworkEvents.h", "NetworkInterface.h", "NetworkManager.h", "NetworkServer.h",
    "NetworkUdp.h", "WiFiClientSecure.h", "Esp.h", "esp32-hal.h", "esp32-hal-gpio.h",
    "esp32-hal-ledc.h", "esp32-hal-adc.h", "esp32-hal-timer.h", "esp32-hal-uart.h",
    "esp32-hal-cpu.h", "time.h",
    "algorithm", "array", "cassert", "cctype", "cerrno", "cfloat", "climits", "cmath",
    "cstdarg", "cstddef", "cstdint", "cstdio", "cstdlib", "cstring", "ctime",
    "functional", "limits", "memory", "new", "numeric", "string", "tuple", "type_traits",
    "utility", "vector",
]

for chip, fqbn, code, bl_off, flash_max, ram_max in targets:
    print(f"=== Preparing fast-path profile for {chip} ({fqbn}) ===")
    d = os.path.join(tmp, chip)
    sketch_dir = os.path.join(d, "sketch")
    out_dir = os.path.join(d, "out")
    cache_dir = os.path.join(d, "cache")
    os.makedirs(sketch_dir, exist_ok=True)
    os.makedirs(out_dir, exist_ok=True)
    os.makedirs(cache_dir, exist_ok=True)

    with open(os.path.join(sketch_dir, "sketch.ino"), "w") as f:
        f.write(code)
    cli_cfg = os.path.join(d, "cli.yaml")
    with open(cli_cfg, "w") as f:
        f.write(
            f"directories:\n  data: {base}/data\n  downloads: {d}/dl\n  user: {base}/user\n"
            f"build_cache:\n  path: {cache_dir}\n  extra_paths:\n    - {base}/precompiled-cores\n"
            f"  compilations_before_purge: 0\n"
        )

    r = subprocess.run([
        os.path.join(base, "bin", "arduino-cli"), "compile",
        "--config-file", cli_cfg, "--fqbn", fqbn, "--jobs", "1",
        "--output-dir", out_dir, "--no-color", "-v", sketch_dir
    ], capture_output=True, text=True)
    if r.returncode != 0:
        sys.exit(f"arduino-cli seed compile failed for {fqbn}:\n{r.stdout}\n{r.stderr}")

    compile_cmd = link_cmd = objcopy_cmd = None
    for line in (r.stdout + "\n" + r.stderr).splitlines():
        s = line.strip()
        if not s.startswith("/"):
            continue
        parts = shlex.split(s)
        exe = os.path.basename(parts[0])
        if exe == "avr-objcopy" and "-R" in parts and ".eeprom" in parts:
            objcopy_cmd = parts
        elif exe.endswith("g++") and "-c" in parts and any("sketch.ino.cpp.o" in p for p in parts):
            compile_cmd = parts
        elif (exe == "avr-gcc" or exe.endswith("g++")) and any("sketch.ino.elf" in p for p in parts) and "-c" not in parts:
            link_cmd = parts

    assert compile_cmd and link_cmd, f"failed to capture compile/link commands for {chip}"

    chip_dir = os.path.join(fp_root, chip)
    os.makedirs(chip_dir, exist_ok=True)

    # Normalize compile args: resolve .. paths, copy any @response files under tmp into chip_dir,
    # drop tmp -I dirs and -MMD, and substitute canonical placeholders.
    norm_compile = []
    skip_next = False
    for a in compile_cmd[1:]:
        if skip_next:
            skip_next = False
            continue
        if a == "-MMD":
            continue
        if a == "-o":
            norm_compile.extend(["-o", "{{SKETCH_OBJ}}"])
            skip_next = True
            continue
        if a.endswith("sketch.ino.cpp"):
            norm_compile.append("{{SKETCH_CPP}}")
            continue
        if a.startswith("-I") and (tmp in a):
            continue
        if a.startswith("@") and (tmp in a):
            src_rsp = a[1:]
            dst_rsp = os.path.join(chip_dir, os.path.basename(src_rsp))
            if os.path.isfile(src_rsp):
                shutil.copy2(src_rsp, dst_rsp)
            else:
                open(dst_rsp, "w").close()
            norm_compile.append("@" + dst_rsp)
            continue
        if ".." in a and os.path.exists(a):
            a = os.path.realpath(a)
        norm_compile.append(a)
    norm_compile = ["-I{{SKETCH_DIR}}"] + norm_compile

    # Normalize link args
    norm_link = []
    skip_next = False
    for a in link_cmd[1:]:
        if skip_next:
            skip_next = False
            continue
        if a == "-o":
            norm_link.extend(["-o", "{{ELF}}"])
            skip_next = True
            continue
        if a.endswith("sketch.ino.cpp.o"):
            norm_link.append("{{SKETCH_OBJ}}")
            continue
        if a.startswith("@") and (tmp in a):
            src_ll = a[1:]
            dst_ll = os.path.join(chip_dir, os.path.basename(src_ll))
            shutil.copy2(src_ll, dst_ll)
            norm_link.append("@" + dst_ll)
            continue
        if a.startswith("-L") and (tmp in a):
            norm_link.append("-L{{OUT_DIR}}")
            continue
        if a.startswith("-Wl,-Map=") or a.endswith(".map"):
            continue
        if ".." in a and os.path.exists(a):
            a = os.path.realpath(a)
        norm_link.append(a)

    profile = {
        "schema_version": 1,
        "chip": chip,
        "base_fqbn": fqbn,
        "compiler_bin": compile_cmd[0],
        "compile_args": norm_compile,
        "linker_bin": link_cmd[0],
        "link_args": norm_link,
        "flash_max_bytes": flash_max,
        "ram_max_bytes": ram_max,
        "allowed_angle_headers": AVR_ALLOWED if chip == "avr" else ESP32_ALLOWED,
    }

    if chip == "avr":
        assert objcopy_cmd, "missing avr-objcopy command"
        norm_oc = []
        for a in objcopy_cmd[1:]:
            if a.endswith("sketch.ino.elf"):
                norm_oc.append("{{ELF}}")
            elif a.endswith("sketch.ino.hex"):
                norm_oc.append("{{HEX}}")
            else:
                norm_oc.append(a)
        profile["objcopy_bin"] = objcopy_cmd[0]
        profile["objcopy_args"] = norm_oc
    else:
        # Copy immutable bootloader, partitions, and boot_app0 binaries
        bl_dst = os.path.join(chip_dir, "bootloader.bin")
        part_dst = os.path.join(chip_dir, "partitions.bin")
        app0_dst = os.path.join(chip_dir, "boot_app0.bin")
        shutil.copy2(os.path.join(out_dir, "sketch.ino.bootloader.bin"), bl_dst)
        shutil.copy2(os.path.join(out_dir, "sketch.ino.partitions.bin"), part_dst)
        shutil.copy2(os.path.join(base, "data/packages/esp32/hardware/esp32/4.0.0/tools/partitions/boot_app0.bin"), app0_dst)

        # Build composite WiFi+HTTP PCH (wifi_http.h.gch) using the cleaned, persistent norm_compile flags!
        pch_hdr = os.path.join(chip_dir, "wifi_http.h")
        pch_gch = pch_hdr + ".gch"
        with open(pch_hdr, "w") as f:
            f.write("#pragma once\n#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\n")
        pch_cmd = [compile_cmd[0]]
        skip_next = False
        for a in norm_compile:
            if skip_next:
                skip_next = False
                continue
            if a == "-I{{SKETCH_DIR}}":
                continue
            if a == "-c":
                pch_cmd.extend(["-x", "c++-header"])
                continue
            if a == "-o":
                pch_cmd.extend(["-o", pch_gch])
                skip_next = True
                continue
            if a == "{{SKETCH_CPP}}":
                pch_cmd.append(pch_hdr)
                continue
            pch_cmd.append(a)
        rp = subprocess.run(pch_cmd, capture_output=True, text=True)
        if rp.returncode != 0:
            sys.exit(f"composite PCH build failed for {chip}:\n{rp.stderr}")
        pch_mb = os.path.getsize(pch_gch) / (1024 * 1024)
        print(f"  built {pch_gch} ({pch_mb:.1f} MB)")

        profile.update({
            "pch_header": pch_hdr,
            "pch_trigger_headers": ["WiFi.h", "HTTPClient.h", "WiFiClient.h", "NetworkClient.h"],
            "bootloader_path": bl_dst,
            "bootloader_offset": bl_off,
            "partitions_path": part_dst,
            "partitions_offset": 0x8000,
            "boot_app0_path": app0_dst,
            "boot_app0_offset": 0xE000,
            "app_offset": 0x10000,
        })

    # Fail-closed self-check: ZERO temporary directory paths may leak into profile.json!
    for field in ("compile_args", "link_args", "objcopy_args"):
        for tok in profile.get(field, []):
            if tmp in tok or "/../" in tok:
                sys.exit(f"FAIL-CLOSED: leaked ephemeral or unnormalized path in {chip}.{field}: {tok}")

    prof_path = os.path.join(chip_dir, "profile.json")
    with open(prof_path, "w") as f:
        json.dump(profile, f, indent=2)
    print(f"  wrote {prof_path}")

print("FASTPATH_PROFILES_READY")
PYEOF
