#!/usr/bin/env bash
# Generates offline, BoM-v3-auditable Schema v2 Universal Fast-Path profiles,
# multi-tier PCH headers (core.h.gch + wifi_http.h.gch), and precompiled bundled
# library objects/archives under $BASE/precompiled-cores/fastpath/<chip>/
# without modifying ANY existing core, SDK, or library files.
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
import concurrent.futures, glob, hashlib, json, os, re, shlex, shutil, struct, subprocess, sys, time

pool, base, fp_root, tmp = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]

def artifact_digests(entry):
    files = [entry["archive_path"]] if entry.get("dot_a_linkage") else entry["obj_files"]
    if not files:
        raise ValueError("missing precompiled library outputs")
    result = []
    for path in files:
        digest = hashlib.sha256()
        with open(path, "rb") as f:
            for chunk in iter(lambda: f.read(1024 * 1024), b""):
                digest.update(chunk)
            size = f.tell()
        if not size:
            raise ValueError(f"empty precompiled output {path}")
        result.append(dict(name=os.path.basename(path), size=size, sha256=digest.hexdigest()))
    return result

SEED_INO = (
    '#include <Arduino.h>\n'
    'extern "C" int acbe_seed_c(int x);\n'
    'extern "C" int acbe_seed_s(int x);\n'
    'void setup(){Serial.begin(115200);Serial.println(acbe_seed_c(1)+acbe_seed_s(2));}\n'
    'void loop(){delay(250);}\n'
)
SEED_C = 'int acbe_seed_c(int x){return x+1;}\n'
# Minimal valid assembly per architecture (returns first arg unchanged / valid empty fn)
SEED_S_BY_ARCH = {
    "avr": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "avr_nano": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "avr_mega": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "esp32": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  entry a1, 32\n  retw.n\n',
    "esp32s2": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  entry a1, 32\n  retw.n\n',
    "esp32s3": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  entry a1, 32\n  retw.n\n',
    "esp32c3": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "esp32c5": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "esp32c6": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
}

def is_avr_chip(c: str) -> bool:
    return c == "avr" or c.startswith("avr_")

BOARD_TARGETS = {
    "avr": [
        ("avr", "arduino:avr:uno", "avr",
         "data/packages/arduino/hardware/avr", 0, 32256, 2048),
        ("avr_nano", "arduino:avr:nano", "avr",
         "data/packages/arduino/hardware/avr", 0, 30720, 2048),
        ("avr_mega", "arduino:avr:mega", "avr",
         "data/packages/arduino/hardware/avr", 0, 253952, 8192),
    ],
    "esp32_xtensa": [
        ("esp32", "esp32:esp32:esp32", "esp32",
         "data/packages/esp32/hardware/esp32", 0x1000, 1310720, 327680),
        ("esp32s2", "esp32:esp32:esp32s2", "esp32",
         "data/packages/esp32/hardware/esp32", 0x1000, 1310720, 327680),
        ("esp32s3", "esp32:esp32:esp32s3", "esp32",
         "data/packages/esp32/hardware/esp32", 0x0000, 1310720, 327680),
    ],
    "esp32_riscv": [
        ("esp32c3", "esp32:esp32:esp32c3", "esp32",
         "data/packages/esp32/hardware/esp32", 0x0000, 1310720, 327680),
        ("esp32c5", "esp32:esp32:esp32c5", "esp32",
         "data/packages/esp32/hardware/esp32", 0x2000, 1310720, 327680),
        ("esp32c6", "esp32:esp32:esp32c6", "esp32",
         "data/packages/esp32/hardware/esp32", 0x0000, 1310720, 327680),
    ],
}

ALL_BY_CHIP = {t[0]: t for grp in BOARD_TARGETS.values() for t in grp}

targets = []
if pool == "all":
    for k in ("avr", "esp32_xtensa", "esp32_riscv"):
        targets.extend(BOARD_TARGETS[k])
elif pool in BOARD_TARGETS:
    targets.extend(BOARD_TARGETS[pool])
else:
    for item in pool.split(","):
        item = item.strip()
        if item in ALL_BY_CHIP:
            targets.append(ALL_BY_CHIP[item])
        elif item in BOARD_TARGETS:
            targets.extend(BOARD_TARGETS[item])
        else:
            sys.exit(f"unsupported pool or chip: {item}")

BOM_LIB_EXTS = {
    ".h", ".hpp", ".hh", ".hxx",
    ".c", ".cpp", ".cc", ".cxx",
    ".s", ".inc", ".tpp", ".inl", ".a",
}
SRC_EXTS = {".c", ".cpp", ".cc", ".cxx", ".s"}

def find_ctags_bin():
    cands = sorted(glob.glob(os.path.join(base, "data/packages/builtin/tools/ctags/*/ctags")))
    return cands[-1] if cands else ""

def resolve_single_ver_dir(parent):
    dirs = sorted(d for d in os.listdir(parent) if not d.startswith(".") and os.path.isdir(os.path.join(parent, d)))
    assert len(dirs) == 1, f"expected single version dir in {parent}, found {dirs}"
    return os.path.join(parent, dirs[0])

def parse_props(path):
    out = {}
    if not os.path.isfile(path):
        return out
    with open(path, errors="ignore") as f:
        for line in f:
            line = line.strip()
            if not line or line.startswith("#") or "=" not in line:
                continue
            k, v = line.split("=", 1)
            out[k.strip()] = v.strip()
    return out

def match_arch(prop_val, target_arch):
    prop_val = (prop_val or "").strip()
    if not prop_val:
        return True
    parts = [p.strip().lower() for p in prop_val.split(",")]
    return target_arch in parts or "*" in parts

def compute_lib_content_hash(root_dir):
    """Must match Go compiler.ComputeLibraryContentHash bit-for-bit."""
    recs = []
    for cur, dirs, files in os.walk(root_dir):
        dirs[:] = sorted(d for d in dirs if d not in ("examples", "src_cpp_backup") and not d.startswith("."))
        for fn in files:
            if fn.endswith(".orig") or ".bak" in fn:
                continue
            ext = os.path.splitext(fn)[1].lower()
            if fn != "library.properties" and ext not in BOM_LIB_EXTS:
                continue
            full = os.path.join(cur, fn)
            rel = os.path.relpath(full, root_dir).replace(os.sep, "/")
            recs.append((rel, full))
    recs.sort(key=lambda x: x[0])
    h = hashlib.sha256()
    for rel, full in recs:
        fh = hashlib.sha256()
        sz = 0
        with open(full, "rb") as f:
            while True:
                buf = f.read(65536)
                if not buf:
                    break
                sz += len(buf)
                fh.update(buf)
        h.update(f"{rel}:{sz}:{fh.hexdigest()}\n".encode("utf-8"))
    return h.hexdigest()

def sanitize_token(s):
    c = re.sub(r"[^a-zA-Z0-9._-]+", "_", s).strip("._-")
    return (c or "lib")[:32]

def collect_system_includes_and_defines(compiler_bin, norm_compile):
    inc_dirs = []
    seen_inc = set()
    def add_inc(d):
        d = d.strip()
        if not d or "{{" in d:
            return
        if os.path.isdir(d):
            d = os.path.realpath(d)
        if d not in seen_inc:
            seen_inc.add(d)
            inc_dirs.append(d)

    defs = []
    seen_def = set()
    def add_def(tok):
        tok = tok.strip()
        if tok and tok not in seen_def:
            seen_def.add(tok)
            defs.append(tok)

    def expand_tokens(tokens):
        iprefix = ""
        i = 0
        while i < len(tokens):
            a = tokens[i]
            if a == "-iprefix" and i + 1 < len(tokens):
                iprefix = tokens[i + 1]
                i += 2
                continue
            if a.startswith("-I") and len(a) > 2:
                add_inc(a[2:])
            elif a == "-I" and i + 1 < len(tokens):
                add_inc(tokens[i + 1])
                i += 2
                continue
            elif a in ("-iwithprefix", "-iwithprefixbefore") and i + 1 < len(tokens):
                add_inc(os.path.join(iprefix, tokens[i + 1]))
                i += 2
                continue
            elif a.startswith("-iwithprefixbefore") and len(a) > len("-iwithprefixbefore"):
                add_inc(os.path.join(iprefix, a[len("-iwithprefixbefore"):]))
            elif a.startswith("-iwithprefix") and len(a) > len("-iwithprefix"):
                add_inc(os.path.join(iprefix, a[len("-iwithprefix"):]))
            elif a.startswith("-D") and len(a) > 2:
                add_def(a[2:])
            elif a.startswith("@"):
                rsp = a[1:]
                if os.path.isfile(rsp):
                    try:
                        sub = shlex.split(open(rsp, errors="ignore").read())
                        expand_tokens_with_prefix(sub, iprefix)
                    except Exception:
                        pass
            i += 1

    def expand_tokens_with_prefix(tokens, iprefix):
        i = 0
        while i < len(tokens):
            a = tokens[i]
            if a.startswith("-I") and len(a) > 2:
                add_inc(a[2:])
            elif a == "-I" and i + 1 < len(tokens):
                add_inc(tokens[i + 1])
                i += 2
                continue
            elif a in ("-iwithprefix", "-iwithprefixbefore") and i + 1 < len(tokens):
                add_inc(os.path.join(iprefix, tokens[i + 1]))
                i += 2
                continue
            elif a.startswith("-iwithprefixbefore") and len(a) > len("-iwithprefixbefore"):
                add_inc(os.path.join(iprefix, a[len("-iwithprefixbefore"):]))
            elif a.startswith("-iwithprefix") and len(a) > len("-iwithprefix"):
                add_inc(os.path.join(iprefix, a[len("-iwithprefix"):]))
            elif a.startswith("-D") and len(a) > 2:
                add_def(a[2:])
            i += 1

    expand_tokens(norm_compile)

    # Query compiler built-in C/C++ stdlib include search directories
    r = subprocess.run([compiler_bin, "-E", "-x", "c++", "/dev/null", "-v"], capture_output=True, text=True)
    in_search = False
    for line in (r.stderr + "\n" + r.stdout).splitlines():
        if "#include <...> search starts here:" in line:
            in_search = True
            continue
        if in_search:
            if "End of search list" in line:
                break
            cand = line.strip()
            if cand.startswith("/"):
                add_inc(cand)

    return inc_dirs, sorted(defs)

def normalize_compile_cmd(cmd, src_suffix, chip_dir):
    norm = []
    skip_next = False
    for a in cmd[1:]:
        if skip_next:
            skip_next = False
            continue
        if a == "-MMD":
            continue
        if a == "-o":
            norm.extend(["-o", "{{OBJ_FILE}}"])
            skip_next = True
            continue
        if a.endswith(src_suffix):
            norm.append("{{SRC_FILE}}")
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
            norm.append("@" + dst_rsp)
            continue
        if ".." in a and os.path.exists(a):
            a = os.path.realpath(a)
        norm.append(a)
    return ["-I{{SKETCH_DIR}}"] + norm

ctags_bin = find_ctags_bin()
print(f"Detected ctags_bin: {ctags_bin}")

for chip, fqbn, target_arch, plat_subdir, bl_off, flash_max, ram_max in targets:
    t_board = time.monotonic()
    print(f"\n=== Preparing Schema v2 Universal Fast-Path for {chip} ({fqbn}) ===")
    d = os.path.join(tmp, chip)
    sketch_dir = os.path.join(d, "sketch")
    out_dir = os.path.join(d, "out")
    cache_dir = os.path.join(d, "cache")
    os.makedirs(sketch_dir, exist_ok=True)
    os.makedirs(out_dir, exist_ok=True)
    os.makedirs(cache_dir, exist_ok=True)

    open(os.path.join(sketch_dir, "sketch.ino"), "w").write(SEED_INO)
    open(os.path.join(sketch_dir, "seed_c.c"), "w").write(SEED_C)
    open(os.path.join(sketch_dir, "seed_s.S"), "w").write(SEED_S_BY_ARCH[chip])

    cli_cfg = os.path.join(d, "cli.yaml")
    open(cli_cfg, "w").write(
        f"directories:\n  data: {base}/data\n  downloads: {d}/dl\n  user: {base}/user\n"
        f"build_cache:\n  path: {cache_dir}\n  extra_paths:\n    - {base}/precompiled-cores\n"
        f"  compilations_before_purge: 0\n"
    )

    plat_ver_dir = resolve_single_ver_dir(os.path.join(base, plat_subdir))
    plat_libs_root = os.path.join(plat_ver_dir, "libraries")
    sdk_dir = ""
    if not is_avr_chip(chip):
        sdk_dir = resolve_single_ver_dir(os.path.join(base, f"data/packages/esp32/tools/{chip}-libs"))
        # Ensure Phase-2 ld_flags_nocref exists for newly enabled chips (NEVER touch existing files).
        ld_flags_src = os.path.join(sdk_dir, "flags", "ld_flags")
        ld_flags_nocref = os.path.join(sdk_dir, "flags", "ld_flags_nocref")
        if os.path.isfile(ld_flags_src) and not os.path.isfile(ld_flags_nocref):
            raw_ld = open(ld_flags_src, errors="ignore").read()
            patched_ld = raw_ld.replace("-Wl,--cref", "")
            with open(ld_flags_nocref, "w") as f:
                f.write(patched_ld)
            print(f"  created {ld_flags_nocref} (stripped -Wl,--cref)")

    r = subprocess.run([
        os.path.join(base, "bin", "arduino-cli"), "compile",
        "--config-file", cli_cfg, "--fqbn", fqbn, "--jobs", "1",
        "--output-dir", out_dir, "--no-color", "-v", sketch_dir
    ], capture_output=True, text=True)
    if r.returncode != 0:
        sys.exit(f"arduino-cli seed compile failed for {fqbn}:\n{r.stdout}\n{r.stderr}")

    # Persist freshly compiled core.a from cache_dir/cores/<fqbn_hash>/core.a into
    # $BASE/precompiled-cores/cores/<fqbn_hash>/core.a so both BoM v3 and arduino-cli reuse it.
    expected_core_prefix = fqbn.replace(":", "_") + "_"
    perm_core_a = ""
    for cached_core in sorted(glob.glob(os.path.join(cache_dir, "cores", "*", "core.a"))):
        core_hash_dir = os.path.basename(os.path.dirname(cached_core))
        if not core_hash_dir.startswith(expected_core_prefix):
            continue
        perm_core_dir = os.path.join(base, "precompiled-cores", "cores", core_hash_dir)
        os.makedirs(perm_core_dir, exist_ok=True)
        cand_perm = os.path.join(perm_core_dir, "core.a")
        if not os.path.isfile(cand_perm):
            tmp_core_a = cand_perm + f".tmp.{os.getpid()}"
            shutil.copy2(cached_core, tmp_core_a)
            os.replace(tmp_core_a, cand_perm)
            print(f"  persisted precompiled core.a -> {cand_perm} ({os.path.getsize(cand_perm)/1048576:.2f} MB)")
        perm_core_a = cand_perm
        break
    if not perm_core_a:
        existing_cores = sorted(glob.glob(os.path.join(base, "precompiled-cores", "cores", expected_core_prefix + "*", "core.a")))
        if existing_cores:
            perm_core_a = existing_cores[0]

    cpp_cmd = c_cmd = s_cmd = link_cmd = objcopy_cmd = elf2img_cmd = merge_cmd = None
    boot_mode, boot_freq = "qio", "80m"
    bl_elf_re = re.compile(r"bootloader_([a-z0-9]+)_([0-9]+m)\.elf")
    for line in (r.stdout + "\n" + r.stderr).splitlines():
        s = line.strip()
        m_bl = bl_elf_re.search(s)
        if m_bl:
            boot_mode, boot_freq = m_bl.group(1), m_bl.group(2)
        if not s.startswith("/"):
            continue
        parts = shlex.split(s)
        exe = os.path.basename(parts[0])
        if exe == "avr-objcopy" and "-R" in parts and ".eeprom" in parts:
            objcopy_cmd = parts
        elif exe.endswith("g++") and "-c" in parts and any("sketch.ino.cpp.o" in p for p in parts):
            cpp_cmd = parts
        elif exe.endswith("gcc") and "-c" in parts and any("seed_c.c.o" in p for p in parts):
            c_cmd = parts
        elif exe.endswith("gcc") and "-c" in parts and any("seed_s.S.o" in p for p in parts):
            s_cmd = parts
        elif (exe == "avr-gcc" or exe.endswith("g++")) and any("sketch.ino.elf" in p for p in parts) and "-c" not in parts:
            link_cmd = parts
        elif "esptool" in exe and "elf2image" in parts and any("sketch.ino.elf" in p for p in parts):
            elf2img_cmd = parts
        elif "esptool" in exe and ("merge-bin" in parts or "merge_bin" in parts):
            merge_cmd = parts

    assert cpp_cmd and c_cmd and s_cmd and link_cmd, (
        f"failed to capture recipes for {chip}: cpp={bool(cpp_cmd)} c={bool(c_cmd)} s={bool(s_cmd)} link={bool(link_cmd)}"
    )

    chip_dir = os.path.join(fp_root, chip)
    os.makedirs(chip_dir, exist_ok=True)

    norm_cpp = normalize_compile_cmd(cpp_cmd, "sketch.ino.cpp", chip_dir)
    norm_c = normalize_compile_cmd(c_cmd, "seed_c.c", chip_dir)
    norm_s = normalize_compile_cmd(s_cmd, "seed_s.S", chip_dir)

    # Locate archiver (ar) alongside compiler
    comp_dir = os.path.dirname(cpp_cmd[0])
    comp_base = os.path.basename(cpp_cmd[0])
    ar_prefix = comp_base[:-3]  # strip "g++"
    ar_bin = ""
    for cand in (ar_prefix + "gcc-ar", ar_prefix + "ar"):
        p = os.path.join(comp_dir, cand)
        if os.path.isfile(p):
            ar_bin = p
            break

    # Normalize link args with {{SKETCH_OBJS}}, {{LIB_OBJS}}, {{PRECOMPILED_LIB_FLAGS}}
    norm_link = []
    skip_next = False
    inserted_sketch = False
    inserted_prelibs = False
    for a in link_cmd[1:]:
        if skip_next:
            skip_next = False
            continue
        if a == "-o":
            norm_link.extend(["-o", "{{ELF}}"])
            skip_next = True
            continue
        if a.endswith("sketch.ino.cpp.o") or a.endswith("seed_c.c.o") or a.endswith("seed_s.S.o"):
            if not inserted_sketch:
                norm_link.extend(["{{SKETCH_OBJS}}", "{{LIB_OBJS}}"])
                inserted_sketch = True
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
        if a.endswith("/core.a") and (tmp in a):
            if not perm_core_a or not os.path.isfile(perm_core_a):
                sys.exit(f"FAIL-CLOSED: could not locate permanent precompiled core.a for {fqbn} (saw {a})")
            norm_link.append(perm_core_a)
            continue
        if a.startswith("-Wl,-Map=") or a.endswith(".map"):
            continue
        if a == "-Wl,--end-group" and not inserted_prelibs:
            norm_link.extend(["{{PRECOMPILED_LIB_FLAGS}}", a])
            inserted_prelibs = True
            continue
        if ".." in a and os.path.exists(a):
            a = os.path.realpath(a)
        if a.startswith("@") and a.endswith("/flags/ld_flags"):
            nocref = a[1:] + "_nocref"
            if os.path.isfile(nocref):
                a = "@" + nocref
        norm_link.append(a)
    if not inserted_prelibs:
        norm_link.append("{{PRECOMPILED_LIB_FLAGS}}")

    sys_inc_dirs, defs = collect_system_includes_and_defines(cpp_cmd[0], norm_cpp)
    print(f"  captured {len(sys_inc_dirs)} system include dirs, {len(defs)} defines, ar={os.path.basename(ar_bin)}")

    profile = {
        "schema_version": 2,
        "chip": chip,
        "base_fqbn": fqbn,
        "full_fqbn": fqbn,
        "compiler_bin": cpp_cmd[0],
        "compile_args": norm_cpp,
        "c_compiler_bin": c_cmd[0],
        "c_compile_args": norm_c,
        "s_compiler_bin": s_cmd[0],
        "s_compile_args": norm_s,
        "ar_bin": ar_bin,
        "ctags_bin": ctags_bin,
        "linker_bin": link_cmd[0],
        "link_args": norm_link,
        "flash_max_bytes": flash_max,
        "ram_max_bytes": ram_max,
        "system_include_dirs": sys_inc_dirs,
        "defines": defs,
    }

    def build_pch(hdr_name, hdr_body, extra_inc):
        hdr_path = os.path.join(chip_dir, hdr_name)
        gch_path = hdr_path + ".gch"
        sig_path = hdr_path + ".sig"
        pch_cmd = [cpp_cmd[0]]
        skip = False
        for a in norm_cpp:
            if skip:
                skip = False
                continue
            if a == "-I{{SKETCH_DIR}}":
                continue
            if a == "-c":
                pch_cmd.extend(["-x", "c++-header"])
                continue
            if a == "-o":
                pch_cmd.extend(["-o", gch_path])
                skip = True
                continue
            if a == "{{SRC_FILE}}":
                pch_cmd.append(hdr_path)
                continue
            pch_cmd.append(a)
        pch_cmd.extend(extra_inc)
        want_sig = hashlib.sha256(json.dumps([hdr_body, pch_cmd]).encode()).hexdigest()
        if (
            os.path.isfile(hdr_path)
            and os.path.isfile(gch_path)
            and os.path.isfile(sig_path)
            and open(sig_path, "r").read().strip() == want_sig
        ):
            print(f"  reused {hdr_name}.gch ({os.path.getsize(gch_path)/1048576:.1f} MB)")
            return hdr_path
        open(hdr_path, "w").write(hdr_body)
        rp = subprocess.run(pch_cmd, capture_output=True, text=True)
        if rp.returncode != 0:
            sys.exit(f"PCH build failed for {chip}/{hdr_name}:\n{rp.stderr}")
        open(sig_path, "w").write(want_sig + "\n")
        print(f"  built {hdr_name}.gch ({os.path.getsize(gch_path)/1048576:.1f} MB)")
        return hdr_path

    if is_avr_chip(chip):
        assert objcopy_cmd, "missing avr-objcopy command"
        norm_oc = []
        for a in objcopy_cmd[1:]:
            if a.endswith("sketch.ino.elf"):
                norm_oc.append("{{ELF}}")
            elif a.endswith("sketch.ino.hex"):
                norm_oc.append("{{HEX}}")
            else:
                norm_oc.append(a)
        avr_core_pch = build_pch("core.h", "#pragma once\n#include <Arduino.h>\n", [])
        profile["core_pch_header"] = avr_core_pch
        profile["objcopy_bin"] = objcopy_cmd[0]
        profile["objcopy_args"] = norm_oc
    else:
        bl_dst = os.path.join(chip_dir, "bootloader.bin")
        part_dst = os.path.join(chip_dir, "partitions.bin")
        app0_dst = os.path.join(chip_dir, "boot_app0.bin")
        shutil.copy2(os.path.join(out_dir, "sketch.ino.bootloader.bin"), bl_dst)
        shutil.copy2(os.path.join(out_dir, "sketch.ino.partitions.bin"), part_dst)
        shutil.copy2(os.path.join(plat_ver_dir, "tools/partitions/boot_app0.bin"), app0_dst)

        flash_mode, flash_freq, flash_size = "dio", "80m", "4MB"
        if elf2img_cmd:
            for i in range(len(elf2img_cmd) - 1):
                if elf2img_cmd[i] in ("--flash-mode", "--flash_mode"):
                    flash_mode = elf2img_cmd[i + 1]
                elif elf2img_cmd[i] in ("--flash-freq", "--flash_freq"):
                    flash_freq = elf2img_cmd[i + 1]
                elif elf2img_cmd[i] in ("--flash-size", "--flash_size"):
                    flash_size = elf2img_cmd[i + 1]

        # Also populate $BASE/precompiled-cores/bootloaders cache for arduino-cli fallback if absent
        bl_cache_dir = os.path.join(base, "precompiled-cores", "bootloaders")
        os.makedirs(bl_cache_dir, exist_ok=True)
        bl_cache_file = os.path.join(bl_cache_dir, f"{chip}_{flash_mode}_{flash_freq}_{flash_size}_{boot_mode}_{boot_freq}.bin")
        if not os.path.isfile(bl_cache_file):
            shutil.copy2(bl_dst, bl_cache_file)

        # Ensure Phase-2 vendor precompiled=full libraries (WiFi, Network, HTTPClient, NetworkClientSecure)
        # have src/<chip>/lib<Lib>.a built for newly supported chips (NEVER overwrite existing chip archives!).
        all_plat_inc_flags = []
        for dn in sorted(os.listdir(plat_libs_root)):
            ld = os.path.join(plat_libs_root, dn)
            if dn.startswith(".") or not os.path.isdir(ld):
                continue
            sdir = os.path.join(ld, "src")
            all_plat_inc_flags.append("-I" + (sdir if os.path.isdir(sdir) else ld))

        for pre_lib in ("WiFi", "Network", "HTTPClient", "NetworkClientSecure"):
            lib_dir = os.path.join(plat_libs_root, pre_lib)
            backup_dir = os.path.join(lib_dir, "src_cpp_backup")
            props = parse_props(os.path.join(lib_dir, "library.properties"))
            if props.get("precompiled", "").strip().lower() != "full" or not os.path.isdir(backup_dir):
                continue
            target_chip_dir = os.path.join(lib_dir, "src", chip)
            target_archive = os.path.join(target_chip_dir, f"lib{pre_lib}.a")
            if os.path.isfile(target_archive):
                continue
            backup_srcs = sorted(
                os.path.join(cur, fn)
                for cur, _, files in os.walk(backup_dir)
                for fn in files
                if os.path.splitext(fn)[1].lower() in SRC_EXTS
            )
            if not backup_srcs:
                continue
            os.makedirs(target_chip_dir, exist_ok=True)
            pre_obj_dir = os.path.join(d, f"prelib_{pre_lib}")
            os.makedirs(pre_obj_dir, exist_ok=True)
            pre_objs = []
            def compile_pre_src(idx_sp):
                idx, sp = idx_sp
                obj_p = os.path.join(pre_obj_dir, f"{idx:03d}_{sanitize_token(os.path.basename(sp))}.o")
                ext = os.path.splitext(sp)[1].lower()
                bin_exe, tmpl = (c_cmd[0], norm_c) if ext == ".c" else (cpp_cmd[0], norm_cpp)
                args = [
                    a.replace("{{SRC_FILE}}", sp).replace("{{OBJ_FILE}}", obj_p)
                    for a in tmpl if a != "-I{{SKETCH_DIR}}"
                ]
                cmd = [bin_exe, f"-I{os.path.join(lib_dir, 'src')}"] + all_plat_inc_flags + args
                rc = subprocess.run(cmd, capture_output=True, text=True)
                if rc.returncode != 0:
                    sys.exit(f"failed precompiling {pre_lib} ({sp}) for {chip}:\n{rc.stderr}")
                return obj_p
            pre_workers = max(1, min(os.cpu_count() or 2, 4))
            with concurrent.futures.ThreadPoolExecutor(max_workers=pre_workers) as ex:
                pre_objs = list(ex.map(compile_pre_src, enumerate(backup_srcs)))
            tmp_arc = target_archive + f".tmp.{os.getpid()}"
            subprocess.run([ar_bin, "rcs", tmp_arc] + pre_objs, check=True)
            os.replace(tmp_arc, target_archive)
            print(f"  built precompiled vendor archive {target_archive} ({os.path.getsize(target_archive)/1024:.1f} KiB, {len(pre_objs)} objs)")

        part_off, app0_off, app_off = 0x8000, 0xE000, 0x10000
        if merge_cmd:
            for i in range(len(merge_cmd) - 1):
                if merge_cmd[i].lower().startswith("0x"):
                    val = int(merge_cmd[i], 16)
                    fn = merge_cmd[i + 1]
                    if fn.endswith("bootloader.bin"):
                        bl_off = val
                    elif fn.endswith("partitions.bin"):
                        part_off = val
                    elif fn.endswith("boot_app0.bin"):
                        app0_off = val
                    elif fn.endswith("sketch.ino.bin"):
                        app_off = val

        core_pch = build_pch("core.h", "#pragma once\n#include <Arduino.h>\n", [])
        wifi_incs = [
            f"-I{os.path.join(plat_libs_root, lib, 'src')}"
            for lib in ("WiFi", "Network", "HTTPClient", "NetworkClientSecure")
            if os.path.isdir(os.path.join(plat_libs_root, lib, "src"))
        ]
        wifi_pch = build_pch(
            "wifi_http.h",
            "#pragma once\n#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\n",
            wifi_incs,
        )
        iot_full_incs = [
            f"-I{os.path.join(plat_libs_root, lib, 'src')}"
            for lib in ("WiFi", "Network", "HTTPClient", "NetworkClientSecure", "WebServer", "FS", "Wire", "SPI", "Preferences")
            if os.path.isdir(os.path.join(plat_libs_root, lib, "src"))
        ]
        iot_full_pch = build_pch(
            "iot_full.h",
            "#pragma once\n#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\n"
            "#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n",
            iot_full_incs,
        )

        profile.update({
            "core_pch_header": core_pch,
            "pch_header": wifi_pch,
            "pch_trigger_headers": ["WiFi.h", "HTTPClient.h", "WiFiClient.h", "NetworkClient.h", "WebServer.h"],
            "iot_full_pch_header": iot_full_pch,
            "iot_full_pch_trigger_headers": ["WebServer.h", "Wire.h", "SPI.h", "Preferences.h", "FS.h"],
            "bootloader_path": bl_dst,
            "bootloader_offset": bl_off,
            "partitions_path": part_dst,
            "partitions_offset": part_off,
            "boot_app0_path": app0_dst,
            "boot_app0_offset": app0_off,
            "app_offset": app_off,
            "sdk_dir": sdk_dir,
            "partitions_dir": os.path.join(plat_ver_dir, "tools", "partitions"),
            "boot_mode": boot_mode,
            "boot_freq": boot_freq,
            "flash_mode": flash_mode,
            "flash_freq": flash_freq,
            "flash_size": flash_size,
        })

    # --- Precompile ALL compatible bundled platform libraries with per-file parallelism & incremental hash reuse ---
    libs_out_root = os.path.join(chip_dir, "libs")
    os.makedirs(libs_out_root, exist_ok=True)
    compile_sig = hashlib.sha256(json.dumps([cpp_cmd[0], norm_cpp, c_cmd[0], norm_c, s_cmd[0], norm_s]).encode()).hexdigest()[:16]

    discovered = []
    all_bundled_inc_dirs = []
    for dir_name in sorted(os.listdir(plat_libs_root)):
        lib_dir = os.path.join(plat_libs_root, dir_name)
        if dir_name.startswith(".") or not os.path.isdir(lib_dir):
            continue
        props = parse_props(os.path.join(lib_dir, "library.properties"))
        if not match_arch(props.get("architectures", ""), target_arch):
            continue
        src_sub = os.path.join(lib_dir, "src")
        is_v15 = os.path.isdir(src_sub)
        inc_dir = src_sub if is_v15 else lib_dir
        all_bundled_inc_dirs.append((dir_name, inc_dir))

        pre_val = props.get("precompiled", "").strip().lower()
        if pre_val == "full" and os.path.isdir(os.path.join(inc_dir, chip)):
            continue  # vendor already supplies precompiled .a

        srcs = []
        for cur, dirs, files in os.walk(inc_dir):
            if cur == inc_dir:
                if not is_v15:
                    dirs[:] = sorted(dd for dd in dirs if dd == "utility")
                else:
                    dirs[:] = sorted(dd for dd in dirs if dd not in ("examples", "extras", "src_cpp_backup") and not dd.startswith("."))
            else:
                dirs[:] = sorted(dd for dd in dirs if dd not in ("examples", "extras", "src_cpp_backup") and not dd.startswith("."))
            for fn in sorted(files):
                if fn.endswith(".orig") or ".bak" in fn:
                    continue
                if os.path.splitext(fn)[1].lower() in SRC_EXTS:
                    srcs.append(os.path.join(cur, fn))
        srcs.sort()
        if not srcs:
            continue
        discovered.append({
            "dir_name": dir_name,
            "lib_dir": lib_dir,
            "inc_dir": inc_dir,
            "dot_a": props.get("dot_a_linkage", "").strip().lower() == "true",
            "srcs": srcs,
            "content_hash": compute_lib_content_hash(lib_dir),
        })

    precompiled_libs = {}
    to_compile_libs = []
    reused_libs = 0
    for item in discovered:
        dir_name = item["dir_name"]
        lib_out_dir = os.path.join(libs_out_root, sanitize_token(dir_name))
        done_meta_path = os.path.join(lib_out_dir, ".done.json")
        reused = False
        if os.path.isfile(done_meta_path):
            try:
                dm = json.load(open(done_meta_path))
                if dm.get("content_hash") == item["content_hash"] and dm.get("compile_sig") == compile_sig:
                    entry = dm["entry"]
                    if entry.get("incompatible"):
                        reused = True
                    elif entry.get("artifacts"):
                        reused = entry["artifacts"] == artifact_digests(entry)
                    if reused:
                        precompiled_libs["core:" + dir_name] = entry
                        reused_libs += 1
            except Exception:
                reused = False
        if not reused:
            shutil.rmtree(lib_out_dir, ignore_errors=True)
            os.makedirs(lib_out_dir, exist_ok=True)
            to_compile_libs.append(item)

    # Flatten ALL source files across all uncached libraries into one shared per-file worker pool
    # so heavy libraries (Matter 30 files, BLE 58 files) utilize ALL CPU cores instead of running serially!
    file_tasks = []
    lib_inc_map = {}
    for item in to_compile_libs:
        dir_name = item["dir_name"]
        inc_dir = item["inc_dir"]
        lib_out_dir = os.path.join(libs_out_root, sanitize_token(dir_name))
        inc_flags = [f"-I{inc_dir}"]
        if os.path.isdir(os.path.join(inc_dir, "utility")):
            inc_flags.append(f"-I{os.path.join(inc_dir, 'utility')}")
        for other_name, other_inc in all_bundled_inc_dirs:
            if other_name != dir_name:
                inc_flags.append(f"-I{other_inc}")
        lib_inc_map[dir_name] = inc_flags
        for idx, sp in enumerate(item["srcs"]):
            obj_name = f"{idx:03d}_{sanitize_token(os.path.basename(sp))}.o"
            obj_path = os.path.join(lib_out_dir, obj_name)
            file_tasks.append((dir_name, idx, sp, obj_path))

    failed_libs = set()
    lib_objs_by_name = {item["dir_name"]: {} for item in to_compile_libs}

    def compile_one_src(task):
        dir_name, idx, sp, obj_path = task
        if dir_name in failed_libs:
            return (dir_name, idx, obj_path, False)
        ext = os.path.splitext(sp)[1].lower()
        if ext == ".c":
            bin_exe, tmpl = c_cmd[0], norm_c
        elif ext == ".s":
            bin_exe, tmpl = s_cmd[0], norm_s
        else:
            bin_exe, tmpl = cpp_cmd[0], norm_cpp
        args = []
        for a in tmpl:
            if a == "-I{{SKETCH_DIR}}":
                continue
            args.append(a.replace("{{SRC_FILE}}", sp).replace("{{OBJ_FILE}}", obj_path))
        cmd = [bin_exe] + lib_inc_map[dir_name] + args
        rc = subprocess.run(cmd, capture_output=True, text=True)
        if rc.returncode != 0:
            failed_libs.add(dir_name)
            return (dir_name, idx, obj_path, False)
        return (dir_name, idx, obj_path, True)

    workers = max(1, min(os.cpu_count() or 2, 4))
    if file_tasks:
        print(f"  compiling {len(file_tasks)} source files across {len(to_compile_libs)} libs on {workers} workers (reused {reused_libs} libs)...")
        with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as ex:
            for dir_name, idx, obj_path, ok in ex.map(compile_one_src, file_tasks):
                if ok:
                    lib_objs_by_name[dir_name][idx] = obj_path

    for item in to_compile_libs:
        dir_name = item["dir_name"]
        lib_out_dir = os.path.join(libs_out_root, sanitize_token(dir_name))
        done_meta_path = os.path.join(lib_out_dir, ".done.json")
        if dir_name in failed_libs or len(lib_objs_by_name[dir_name]) != len(item["srcs"]):
            shutil.rmtree(lib_out_dir, ignore_errors=True)
            os.makedirs(lib_out_dir, exist_ok=True)
            entry = {
                "scope": "core",
                "dir_name": dir_name,
                "content_hash": item["content_hash"],
                "incompatible": True,
            }
        else:
            obj_paths = [lib_objs_by_name[dir_name][i] for i in range(len(item["srcs"]))]
            entry = {
                "scope": "core",
                "dir_name": dir_name,
                "content_hash": item["content_hash"],
            }
            if item["dot_a"] and ar_bin:
                arc_path = os.path.join(lib_out_dir, f"lib{sanitize_token(dir_name)}.a")
                subprocess.run([ar_bin, "rcs", arc_path] + obj_paths, check=True)
                for op in obj_paths:
                    os.remove(op)
                entry["dot_a_linkage"] = True
                entry["archive_path"] = arc_path
            else:
                entry["obj_files"] = obj_paths
            entry["artifacts"] = artifact_digests(entry)
        with open(done_meta_path, "w") as f:
            json.dump({"content_hash": item["content_hash"], "compile_sig": compile_sig, "entry": entry}, f)
        precompiled_libs["core:" + dir_name] = entry

    ok_libs = sum(1 for v in precompiled_libs.values() if not v.get("incompatible"))
    incompat_libs = [v["dir_name"] for v in precompiled_libs.values() if v.get("incompatible")]
    profile["precompiled_libs"] = dict(sorted(precompiled_libs.items()))
    print(f"  precompiled {ok_libs}/{len(discovered)} bundled libraries in {time.monotonic()-t_board:.1f}s (chip-incompatible skipped: {incompat_libs})")

    # --- A10: Offline Split-Link Base+Overlay Runtimes (core + wifi tiers) for all 6 ESP32 chips ---
    # Builds private sections.ld with +192 KiB IROM / +128 KiB DROM virtual reservations (0 bytes
    # wasted in flash, 0 SDK mutations, strictly 1 IROM + 1 DROM for stock ESP-IDF bootloader).
    if not is_avr_chip(chip):
        ESP_FLASH_RANGES = {
            "esp32":   ((0x400D0000, 0x40400000), (0x3F400000, 0x3F800000)),
            "esp32s2": ((0x40080000, 0x40800000), (0x3F000000, 0x3F3F0000)),
            "esp32s3": ((0x42000000, 0x44000000), (0x3C000000, 0x3E000000)),
            "esp32c3": ((0x42000000, 0x42800000), (0x3C000000, 0x3C800000)),
            "esp32c5": ((0x42000000, 0x43000000), (0x42000000, 0x43000000)),
            "esp32c6": ((0x42000000, 0x43000000), (0x42000000, 0x43000000)),
        }
        def is_flash_addr(c, addr):
            (i0, i1), (d0, d1) = ESP_FLASH_RANGES[c]
            return (i0 <= addr < i1) or (d0 <= addr < d1)

        def parse_elf32_segments(elf_path, chip_name):
            raw = open(elf_path, "rb").read()
            assert raw[:4] == b"\x7fELF" and raw[4] == 1 and raw[5] == 1, f"not ELF32-LE: {elf_path}"
            entry = struct.unpack_from("<I", raw, 24)[0]
            e_shoff = struct.unpack_from("<I", raw, 32)[0]
            e_shentsize, e_shnum, e_shstrndx = struct.unpack_from("<HHH", raw, 46)
            shstr_hdr = e_shoff + e_shstrndx * e_shentsize
            shstr_off, shstr_sz = struct.unpack_from("<II", raw, shstr_hdr + 16)
            shstr = raw[shstr_off:shstr_off + shstr_sz]
            def sname(idx):
                end = shstr.find(b"\x00", idx)
                return shstr[idx:end].decode("utf-8", errors="ignore")
            raw_segs = []
            ram_total = 0
            for i in range(e_shnum):
                off = e_shoff + i * e_shentsize
                sh_name, sh_type, sh_flags, sh_addr, sh_offset, sh_size = struct.unpack_from("<IIIIII", raw, off)
                if (sh_flags & 0x2) == 0 or sh_size == 0:  # SHF_ALLOC
                    continue
                nm = sname(sh_name)
                if not is_flash_addr(chip_name, sh_addr):
                    if sh_addr < 0x40000000 or (chip_name in ("esp32c5", "esp32c6") and 0x40800000 <= sh_addr < 0x40900000):
                        ram_total += sh_size
                if sh_type == 8:  # SHT_NOBITS
                    continue
                sec_data = raw[sh_offset:sh_offset + sh_size]
                rem = len(sec_data) % 4
                if rem:
                    sec_data = sec_data + b"\x00" * (4 - rem)
                raw_segs.append({
                    "addr": sh_addr,
                    "data": sec_data,
                    "has_desc": nm in (".flash.appdesc", ".dram0.bootdesc"),
                })
            raw_segs.sort(key=lambda s: s["addr"])
            merged = []
            for s in raw_segs:
                if merged:
                    last = merged[-1]
                    if last["addr"] + len(last["data"]) == s["addr"] and is_flash_addr(chip_name, last["addr"]) == is_flash_addr(chip_name, s["addr"]):
                        last["data"] = last["data"] + s["data"]
                        last["has_desc"] = last["has_desc"] or s["has_desc"]
                        continue
                merged.append(dict(s))
            return entry, merged, ram_total

        ld_bin = link_cmd[0].replace("-g++", "-ld")
        nm_bin = link_cmd[0].replace("-g++", "-nm")
        objcopy_bin = link_cmd[0].replace("-g++", "-objcopy")
        core_a_path = next((tok for tok in norm_link if tok.endswith("/core.a")), "")

        # Resolve exact multilib libm.a & libgcc.a matching this chip's ABI flags
        abi_flags = [a for a in norm_cpp if a.startswith(("-march=", "-mabi=", "-mcpu=", "-mlongcalls", "-mtext-section-literals"))]
        def resolve_compiler_lib(name):
            rp = subprocess.run([cpp_cmd[0]] + abi_flags + [f"-print-file-name={name}"], capture_output=True, text=True, check=True).stdout.strip()
            return os.path.realpath(rp) if os.path.isfile(rp) else ""
        libstdcpp_path = resolve_compiler_lib("libstdc++.a")
        libm_path = resolve_compiler_lib("libm.a")
        libc_path = resolve_compiler_lib("libc.a")
        libgcc_path = resolve_compiler_lib("libgcc.a")

        # Locate stock sections.ld (qio_qspi on S3, ld/ on all other chips) and build private patched copy in tmp!
        stock_sections_ld = os.path.join(sdk_dir, "ld", "sections.ld")
        if not os.path.isfile(stock_sections_ld):
            stock_sections_ld = os.path.join(sdk_dir, "qio_qspi", "sections.ld")
        assert os.path.isfile(stock_sections_ld), f"missing sections.ld for {chip}"
        raw_sec_ld = open(stock_sections_ld, errors="ignore").read()
        def make_split_sections_ld(iram_bytes, dest_dir):
            p_sec = raw_sec_ld.replace(
                "_instruction_reserved_end = ABSOLUTE(.);",
                "_instruction_reserved_end = ABSOLUTE(. + 0x30000);",
                1,
            )
            p_sec = p_sec.replace(
                ". = ALIGN(ALIGNOF(.flash.text)) + SIZEOF(.flash.text);",
                ". = ALIGN(ALIGNOF(.flash.text)) + SIZEOF(.flash.text) + 0x30000;",
                1,
            )
            if "_rodata_reserved_end = ABSOLUTE(.);" in p_sec:
                p_sec = p_sec.replace(
                    "_rodata_reserved_end = ABSOLUTE(.);",
                    "_rodata_reserved_end = ABSOLUTE(. + 0x20000);",
                    1,
                )
            else:
                p_sec = p_sec.replace(
                    "_rodata_reserved_end = .;",
                    "_rodata_reserved_end = ABSOLUTE(. + 0x20000);",
                    1,
                )
            # A13: Reserve NOLOAD executable USER_IRAM window strictly inside [_iram_start .. _iram_text_end)
            # so hardware PMP/PMS grants execute permission AND _iram_end / .dram0_reserved_for_iram / heap
            # automatically stay 100% disjoint from user IRAM_ATTR functions (0 wasted bytes in base image!).
            iram_snippet = (
                "\n    . = ALIGN(16);\n"
                "    __acbe_user_iram_start = ABSOLUTE(.);\n"
                f"    . += 0x{iram_bytes:x};\n"
                "    __acbe_user_iram_end = ABSOLUTE(.);\n"
            )
            if chip == "esp32s2":
                s2_anchor = "    /* Padding for possible CPU prefetch + alignment for PMS split lines */"
                assert s2_anchor in p_sec, "esp32s2 sections.ld missing PMS padding anchor"
                p_sec = p_sec.replace(
                    s2_anchor,
                    "  } > iram0_0_seg\n  .acbe.user_iram (NOLOAD) :\n  {" + iram_snippet + s2_anchor,
                    1,
                )
            else:
                m_iram_end = re.search(r"\.iram0\.text_end\s*\(NOLOAD\)\s*:\s*\{", p_sec)
                assert m_iram_end, f"{chip} sections.ld missing .iram0.text_end (NOLOAD)"
                p_sec = p_sec[:m_iram_end.end()] + iram_snippet + p_sec[m_iram_end.end():]
            os.makedirs(dest_dir, exist_ok=True)
            open(os.path.join(dest_dir, "sections.ld"), "w").write(p_sec)
            return dest_dir

        OVERLAY_ENTRY_SRC = """#include <stdint.h>
extern void setup();
extern void loop();
extern "C" {
  extern const uint8_t __acbe_data_load[];
  extern uint8_t __acbe_data_start[];
  extern uint8_t __acbe_data_end[];
  extern void (*__acbe_init_start[])(void);
  extern void (*__acbe_init_end[])(void);
}
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
__attribute__((section(".acbe_hdr"), used))
extern const AcbeUserHeader __acbe_user_hdr = {
  0x41434245u, &setup, &loop,
  __acbe_data_load, __acbe_data_start, __acbe_data_end,
  __acbe_init_start, __acbe_init_end
};
"""

        CORE_STUB_BODY = """#include <Arduino.h>
#include <Wire.h>
#include <SPI.h>
#include <FS.h>
#include <SPIFFS.h>
#include <Preferences.h>
#include <EEPROM.h>
#include <driver/spi_master.h>
#include <esp_timer.h>
#include <esp_sleep.h>
#include <esp_task_wdt.h>
#include <esp_idf_version.h>
#include <soc/soc_caps.h>
#include <time.h>
#include <unistd.h>
#include <string.h>
#include <stdio.h>
#include <stdlib.h>
#include <strings.h>
#include <stdint.h>
#include <ctype.h>
#include <freertos/FreeRTOS.h>
#include <freertos/event_groups.h>
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
extern "C" alignas(16) uint8_t __acbe_user_ram[32768];
alignas(16) uint8_t __acbe_user_ram[32768];
extern "C" volatile uint32_t __acbe_user_hdr_addr = 0xDEADBEEFu;
static volatile int __acbe_never_true = 0;
extern "C" __attribute__((noinline, used)) void __acbe_keep_refs() {
  if (__acbe_never_true == 1234567) {
    __acbe_user_ram[0] = 1;
    char sb[24]; int si = __acbe_never_true; const char * volatile sp = "1"; sprintf(sb, "%d", si); snprintf(sb, sizeof(sb), "%d", si); sscanf(sp, "%d", &si); (void)atoi(sp); (void)atol(sp); (void)atof(sp); (void)strtol(sp, nullptr, 10); (void)strtoul(sp, nullptr, 10); (void)strtof(sp, nullptr); (void)strtod(sp, nullptr); (void)strtok(sb, ","); (void)strrchr(sp, '1'); (void)strstr(sp, "1"); (void)strcasecmp(sp, "1"); (void)strncasecmp(sp, "1", 1); (void)abs(si); (void)labs((long)si); (void)bsearch(&si, sb, 1, 1, nullptr);
    Serial.begin(115200); Serial.print("a"); Serial.print(si); Serial.print((long)si, 10); Serial.print((unsigned long)si, 10); Serial.print(1.5, 2); Serial.println("a"); Serial.println(si); Serial.println((long)si, 10); Serial.println((unsigned long)si, 16); Serial.println(1.5); Serial.println(); Serial.printf("%d %s %f\\n", si, sb, 1.5); Serial.available(); Serial.read(); Serial.write((uint8_t)1); Serial.write((const uint8_t*)sb, 1);
    String s("x"); s += String(123); s += String(1.5f); s.toInt(); s.toFloat();
    uint8_t tb[2] = {0, 0};
    Wire.begin(); Wire.setClock(400000); Wire.getClock(); Wire.beginTransmission(0x40); Wire.write((uint8_t)1); Wire.write((const uint8_t*)tb, 1); Wire.endTransmission(); Wire.endTransmission(false); Wire.requestFrom(0x40, 1); Wire.requestFrom((uint8_t)0x40, (uint8_t)1, (uint8_t)1); Wire.available(); Wire.read(); Wire.flush();
    SPI.begin(); SPI.beginTransaction(SPISettings(1000000, MSBFIRST, SPI_MODE0)); SPI.transfer(0); SPI.transfer((void*)tb, (uint32_t)2); SPI.transfer16(0); SPI.transfer32(0); SPI.write(0); SPI.write16(0); SPI.write32(0); SPI.writeBytes((const uint8_t*)"a", 1); SPI.transferBytes((const uint8_t*)"a", tb, 1); SPI.endTransaction(); SPI.end();
    if (SPIFFS.begin(false)) {
      (void)SPIFFS.exists("/a");
      fs::File f = SPIFFS.open("/a", "r");
      if (f) {
        (void)f.isDirectory(); (void)f.size(); (void)f.available(); (void)f.read(); (void)f.read(tb, 1);
        (void)f.seek(0, fs::SeekSet); (void)f.position(); (void)f.write(tb, 1); f.close();
      }
      SPIFFS.end();
    }
    spi_bus_config_t buscfg = {}; spi_device_interface_config_t devcfg = {}; spi_device_handle_t dh = nullptr; spi_transaction_t *rt = nullptr;
    (void)spi_bus_initialize(SPI2_HOST, &buscfg, SPI_DMA_CH_AUTO);
    (void)spi_bus_add_device(SPI2_HOST, &devcfg, &dh);
    (void)spi_device_queue_trans(dh, rt, 0);
    (void)spi_device_get_trans_result(dh, &rt, 0);
    (void)spi_bus_remove_device(dh);
    (void)spi_bus_free(SPI2_HOST);
    Preferences p; p.begin("a", false); p.getInt("k", 0); p.putInt("k", 1); p.getUInt("u", 0); p.putUInt("u", 1); p.getBool("b", false); p.putBool("b", true); p.getString("s", ""); p.putString("s", "v"); p.end();
    EEPROM.begin(64); EEPROM.read(0); EEPROM.write(0, 1); EEPROM.commit();
    pinMode(2, OUTPUT); digitalWrite(2, HIGH); digitalRead(2); analogWrite(2, 128); attachInterrupt(0, nullptr, RISING); attachInterruptArg(0, nullptr, nullptr, RISING); detachInterrupt(0); ledcAttach(2, 5000, 8); ledcWrite(2, 128); shiftOut(2, 3, MSBFIRST, 0); shiftIn(2, 3, MSBFIRST); pulseIn(2, HIGH, 1000); tone(2, 440, 10); noTone(2); delay(1); delayMicroseconds(1); millis(); micros();
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    analogRead(0);
#endif
    (void)tolower(si); (void)toupper(si); randomSeed((unsigned long)si); (void)random((long)(si + 10)); srand((unsigned int)si); (void)rand();
    // Arduino uses the new RMT driver. Retaining the legacy driver too causes
    // IDF 5.x to abort before setup(), even for sketches that never use RMT.
    // Leave legacy symbols unresolved so those sketches take the full linker.
    rmtInit(2, RMT_TX_MODE, RMT_MEM_NUM_BLOCKS_1, 10000000); rmtWrite(2, nullptr, 0, 0); rmtDeinit(2);
    (void)esp_timer_is_active((esp_timer_handle_t)nullptr);
    (void)esp_timer_restart((esp_timer_handle_t)nullptr, 1000);
    (void)esp_sleep_enable_timer_wakeup(1000);
    (void)esp_light_sleep_start();
    esp_deep_sleep(1000);
    (void)esp_task_wdt_delete(nullptr);
    (void)esp_task_wdt_status(nullptr);
    (void)esp_task_wdt_deinit();
    (void)esp_task_wdt_reconfigure((const esp_task_wdt_config_t *)nullptr);
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    (void)analogReadMilliVolts(0);
#endif
    (void)ESP.getFreeHeap(); (void)ESP.getEfuseMac(); (void)ESP.getChipModel(); ESP.restart();
    hw_timer_t *__acbe_tmr = timerBegin(1000000); timerAttachInterrupt(__acbe_tmr, nullptr); timerAlarm(__acbe_tmr, 1000, true, 0); timerEnd(__acbe_tmr);
    struct timespec __acbe_ts = {}; (void)clock_gettime(CLOCK_MONOTONIC, &__acbe_ts); (void)sleep(0); (void)usleep(0);
    BaseType_t __acbe_hpw = 0; xEventGroupSetBitsFromISR((EventGroupHandle_t)nullptr, (EventBits_t)1, &__acbe_hpw);
    static volatile uint8_t __acbe_ab = 0; (void)__atomic_exchange_n(&__acbe_ab, (uint8_t)si, __ATOMIC_SEQ_CST);
    static volatile uint32_t __acbe_au32 = 0; uint32_t __acbe_exp = 0; (void)__atomic_compare_exchange_n(&__acbe_au32, &__acbe_exp, 1u, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); (void)__atomic_fetch_add(&__acbe_au32, 1u, __ATOMIC_SEQ_CST);
    void *m = operator new(16); operator delete(m);
    char * volatile __acbe_arr = new char[8]; operator delete[](__acbe_arr, (size_t)8);
    char * volatile __acbe_arr2 = new char[8]; operator delete[](__acbe_arr2);
  }
}
static const AcbeUserHeader *g_acbe_hdr = nullptr;
static bool g_acbe_user_inited = false;
static void __acbe_init_user_once() {
  if (g_acbe_user_inited) return;
  g_acbe_user_inited = true;
  const AcbeUserHeader *hdr = reinterpret_cast<const AcbeUserHeader *>(static_cast<uintptr_t>(__acbe_user_hdr_addr));
  g_acbe_hdr = hdr;
  if (hdr && hdr->magic == 0x41434245u) {
    size_t dlen = static_cast<size_t>(hdr->data_end - hdr->data_start);
    if (dlen > 0) memcpy(hdr->data_start, hdr->data_load, dlen);
    for (void (**fn)(void) = hdr->init_start; fn < hdr->init_end; ++fn) { if (*fn) (*fn)(); }
  }
}
__attribute__((constructor(65535))) static void __acbe_early_user_init() {
  __acbe_init_user_once();
}
void setup() {
  __acbe_keep_refs();
  __acbe_init_user_once();
  if (g_acbe_hdr && g_acbe_hdr->magic == 0x41434245u && g_acbe_hdr->setup_fn) {
    g_acbe_hdr->setup_fn();
  }
}
void loop() { if (g_acbe_hdr && g_acbe_hdr->loop_fn) g_acbe_hdr->loop_fn(); }
"""

        WIFI_STUB_BODY = """#include <Arduino.h>
#include <WiFi.h>
#include <WiFiUdp.h>
#include <HTTPClient.h>
#include <WebServer.h>
#include <Wire.h>
#include <SPI.h>
#include <FS.h>
#include <Preferences.h>
#include <esp_timer.h>
#include <esp_sleep.h>
#include <esp_task_wdt.h>
#include <esp_netif.h>
#include <lwip/dns.h>
#include <lwip/tcp.h>
#include <time.h>
#include <unistd.h>
#if __has_include(<sha/sha_dma.h>)
#include <sha/sha_dma.h>
#define __ACBE_HAS_ESP_SHA 1
#elif __has_include(<sha/sha_parallel_engine.h>)
#include <sha/sha_parallel_engine.h>
#define __ACBE_HAS_ESP_SHA 1
#endif
#include <string.h>
#include <strings.h>
#include <stdlib.h>
#include <stdint.h>
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
extern "C" alignas(16) uint8_t __acbe_user_ram[32768];
alignas(16) uint8_t __acbe_user_ram[32768];
extern "C" volatile uint32_t __acbe_user_hdr_addr = 0xDEADBEEFu;
static volatile int __acbe_never_true = 0;
extern "C" __attribute__((noinline, used)) void __acbe_keep_refs() {
  if (__acbe_never_true == 1234567) {
    __acbe_user_ram[0] = 1;
    uint8_t tb[2] = {0, 0};
    Serial.begin(115200); Serial.print("a"); Serial.println("a"); Serial.println(1); Serial.printf("%d %s\\n", 1, "a"); Serial.available(); Serial.read(); Serial.write((uint8_t)1);
    String s("x"); s += String(123); s.toInt();
    Wire.begin(); Wire.beginTransmission(0x40); Wire.write((uint8_t)1); Wire.endTransmission(); Wire.requestFrom(0x40, 1); Wire.available(); Wire.read();
    SPI.begin(); SPI.beginTransaction(SPISettings(1000000, MSBFIRST, SPI_MODE0)); SPI.transfer(0); SPI.transfer((void*)tb, (uint32_t)2); SPI.endTransaction(); SPI.end();
    Preferences p; p.begin("a", false); p.getInt("k", 0); p.putInt("k", 1); p.getUInt("u", 0); p.putUInt("u", 1); p.getBool("b", false); p.putBool("b", true); p.getString("s", ""); p.putString("s", "v"); p.end();
    WiFi.mode(WIFI_STA); WiFi.begin("a", "b"); WiFi.disconnect(); WiFi.status(); WiFi.localIP(); WiFi.RSSI(); WiFi.macAddress();
    WiFi.softAP("ap", "12345678"); (void)WiFi.softAPIP(); (void)WiFi.scanNetworks(); (void)WiFi.SSID(0); (void)WiFi.channel();
    WiFiClient wc; (void)wc.remoteIP(); wc.setNoDelay(true); (void)wc.connect("127.0.0.1", 80); wc.stop();
    WiFiServer ws(80); ws.begin(); ws.end();
    WiFiUDP udp; udp.begin(1234); udp.beginPacket("127.0.0.1", 1234); udp.write((uint8_t)1); udp.endPacket(); udp.parsePacket(); udp.read(); udp.stop();
    HTTPClient h; h.begin("http://127.0.0.1/"); h.addHeader("X-A", "1"); h.GET(); h.POST("x"); h.getString(); h.end();
    WebServer srv(80); srv.on("/", [](){}); srv.onNotFound([](){}); srv.send(200, "text/plain", "ok"); srv.arg("x"); srv.hasArg("x"); (void)srv.uri(); srv.begin(); srv.handleClient();
    ip_addr_t __acbe_ip = {}; (void)dns_gethostbyname("a", &__acbe_ip, nullptr, nullptr);
    (void)tcp_listen_with_backlog((struct tcp_pcb *)nullptr, 1);
    (void)esp_netif_get_netif_impl_index(nullptr);
    (void)esp_timer_is_active((esp_timer_handle_t)nullptr);
    (void)esp_timer_restart((esp_timer_handle_t)nullptr, 1000);
#ifdef __ACBE_HAS_ESP_SHA
    unsigned char __acbe_sha_out[32];
    esp_sha(SHA1, tb, 1, __acbe_sha_out);
#endif
    static volatile uint32_t __acbe_au32 = 0; uint32_t __acbe_exp = 0; (void)__atomic_compare_exchange_n(&__acbe_au32, &__acbe_exp, 1u, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); (void)__atomic_fetch_add(&__acbe_au32, 1u, __ATOMIC_SEQ_CST);
    pinMode(2, OUTPUT); digitalWrite(2, HIGH); digitalRead(2); analogWrite(2, 128); attachInterrupt(0, nullptr, RISING); attachInterruptArg(0, nullptr, nullptr, RISING); detachInterrupt(0); ledcAttach(2, 5000, 8); ledcWrite(2, 128); tone(2, 440, 10); noTone(2); delay(1); delayMicroseconds(1); millis(); micros();
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    analogRead(0); analogReadMilliVolts(0);
#endif
    (void)esp_sleep_enable_timer_wakeup(1000); (void)esp_light_sleep_start(); esp_deep_sleep(1000);
    (void)esp_task_wdt_delete(nullptr); (void)esp_task_wdt_status(nullptr);
    (void)ESP.getFreeHeap(); (void)ESP.getEfuseMac(); (void)ESP.getChipModel(); ESP.restart();
    hw_timer_t *__acbe_tmr = timerBegin(1000000); timerAttachInterrupt(__acbe_tmr, nullptr); timerAlarm(__acbe_tmr, 1000, true, 0); timerEnd(__acbe_tmr);
    struct timespec __acbe_ts = {}; (void)clock_gettime(CLOCK_MONOTONIC, &__acbe_ts); (void)sleep(0); (void)usleep(0);
    int si = __acbe_never_true; char sb[8] = "1"; sb[0] = (char)si; const char * volatile sp = "1"; randomSeed((unsigned long)si); (void)random(10); srand((unsigned int)si); (void)rand(); (void)atoi(sp); (void)strtok(sb, ","); (void)strrchr(sp, '1'); (void)strstr(sp, "1"); (void)strcasecmp(sp, "1"); (void)abs(si); (void)labs((long)si);
    void *m = operator new(16); operator delete(m);
    char * volatile __acbe_arr = new char[8]; operator delete[](__acbe_arr, (size_t)8);
    char * volatile __acbe_arr2 = new char[8]; operator delete[](__acbe_arr2);
  }
}
static const AcbeUserHeader *g_acbe_hdr = nullptr;
static bool g_acbe_user_inited = false;
static void __acbe_init_user_once() {
  if (g_acbe_user_inited) return;
  g_acbe_user_inited = true;
  const AcbeUserHeader *hdr = reinterpret_cast<const AcbeUserHeader *>(static_cast<uintptr_t>(__acbe_user_hdr_addr));
  g_acbe_hdr = hdr;
  if (hdr && hdr->magic == 0x41434245u) {
    size_t dlen = static_cast<size_t>(hdr->data_end - hdr->data_start);
    if (dlen > 0) memcpy(hdr->data_start, hdr->data_load, dlen);
    for (void (**fn)(void) = hdr->init_start; fn < hdr->init_end; ++fn) { if (*fn) (*fn)(); }
  }
}
__attribute__((constructor(65535))) static void __acbe_early_user_init() {
  __acbe_init_user_once();
}
void setup() {
  __acbe_keep_refs();
  __acbe_init_user_once();
  if (g_acbe_hdr && g_acbe_hdr->magic == 0x41434245u && g_acbe_hdr->setup_fn) {
    g_acbe_hdr->setup_fn();
  }
}
void loop() { if (g_acbe_hdr && g_acbe_hdr->loop_fn) g_acbe_hdr->loop_fn(); }
"""

        def chip_has_ble_support():
            ent_ble = precompiled_libs.get("core:BLE")
            if not ent_ble or ent_ble.get("incompatible"):
                return False
            if not os.path.isdir(os.path.join(plat_libs_root, "BLE", "src")):
                return False
            has_soc_ble = False
            has_cfg_bt = False
            for idir in sys_inc_dirs:
                p_soc = os.path.join(idir, "soc", "soc_caps.h")
                if not has_soc_ble and os.path.isfile(p_soc):
                    if re.search(r"^\s*#\s*define\s+SOC_BLE_SUPPORTED\b", open(p_soc, errors="ignore").read(), re.M):
                        has_soc_ble = True
                p_cfg = os.path.join(idir, "sdkconfig.h")
                if not has_cfg_bt and os.path.isfile(p_cfg):
                    if re.search(r"^\s*#\s*define\s+CONFIG_BT_ENABLED\b", open(p_cfg, errors="ignore").read(), re.M):
                        has_cfg_bt = True
            return has_soc_ble and has_cfg_bt

        def collect_keep_symbols(lib_names, exclude_substrs=()):
            objs = []
            # Always include ESP-IDF libpthread.a (~7 KiB total!) across every Split-Link tier
            # so C++11/17/20 STL threading/sync (std::mutex, std::condition_variable, std::call_once,
            # std::thread, std::shared_ptr, std::function, ESPAsyncWebServer, BLE C++ wrappers)
            # NEVER falls back with undef(pthread_cond_init / pthread_mutex_*)!
            if sdk_dir:
                pthr_arc = os.path.join(sdk_dir, "lib", "libpthread.a")
                if os.path.isfile(pthr_arc):
                    objs.append(pthr_arc)
            for ln in lib_names:
                vendor_arc = os.path.join(plat_libs_root, ln, "src", chip, f"lib{ln}.a")
                ent = precompiled_libs.get("core:" + ln)
                if ent and not ent.get("incompatible") and (ent.get("archive_path") or ent.get("obj_files")):
                    if ent.get("archive_path"):
                        objs.append(ent["archive_path"])
                    for of in ent.get("obj_files", []):
                        bn = os.path.basename(of)
                        if exclude_substrs and any(sub in bn for sub in exclude_substrs):
                            continue
                        objs.append(of)
                elif os.path.isfile(vendor_arc):
                    objs.append(vendor_arc)
            if not objs:
                return []
            r_nm = subprocess.run([nm_bin, "--defined-only", "-g", "-f", "posix"] + objs, capture_output=True, text=True, check=True)
            syms = set()
            for line in r_nm.stdout.splitlines():
                p = line.split()
                if len(p) >= 2 and p[1] in ("T", "W", "V", "D", "R", "B"):
                    sym = p[0]
                    if (
                        sym
                        and not sym.startswith(".")
                        and not sym.startswith("_GLOBAL__sub_I_")
                        and "WhiteList" not in sym
                        and "whiteList" not in sym
                    ):
                        syms.add(sym)
            return sorted(syms)

        BLE_LEAN_STUB_BODY = """#include <Arduino.h>
#include <Wire.h>
#include <SPI.h>
#include <Preferences.h>
#include <esp_timer.h>
#include <esp_sleep.h>
#include <esp_task_wdt.h>
#include <time.h>
#include <unistd.h>
#include <string.h>
#include <stdio.h>
#include <stdlib.h>
#include <strings.h>
#include <stdint.h>
#include <ctype.h>
struct AcbeUserHeader {
  uint32_t magic;
  void (*setup_fn)(void);
  void (*loop_fn)(void);
  const uint8_t *data_load;
  uint8_t *data_start;
  uint8_t *data_end;
  void (**init_start)(void);
  void (**init_end)(void);
};
extern "C" alignas(16) uint8_t __acbe_user_ram[32768];
alignas(16) uint8_t __acbe_user_ram[32768];
extern "C" volatile uint32_t __acbe_user_hdr_addr = 0xDEADBEEFu;
static volatile int __acbe_never_true = 0;
extern "C" __attribute__((noinline, used)) void __acbe_keep_refs() {
  if (__acbe_never_true == 1234567) {
    __acbe_user_ram[0] = 1;
    char sb[24]; int si = __acbe_never_true; const char * volatile sp = "1"; uint8_t tb[2] = {0, 0};
    sprintf(sb, "%d", si); snprintf(sb, sizeof(sb), "%d", si);
    (void)atoi(sp); (void)atol(sp); (void)atof(sp); (void)strtol(sp, nullptr, 10); (void)strtoul(sp, nullptr, 10);
    (void)strtok(sb, ","); (void)strrchr(sp, '1'); (void)strstr(sp, "1"); (void)strcasecmp(sp, "1"); (void)abs(si); (void)labs((long)si);
    Serial.begin(115200); Serial.print("a"); Serial.print(si); Serial.print((long)si, 10); Serial.print(1.5, 2);
    Serial.println("a"); Serial.println(si); Serial.println(); Serial.printf("%d %s\\n", si, sb);
    Serial.available(); Serial.read(); Serial.write((uint8_t)1); Serial.write((const uint8_t*)sb, 1);
    String s("x"); s += String(123); s += String(1.5f); s.toInt(); s.toFloat();
    Wire.begin(); Wire.setClock(400000); Wire.beginTransmission(0x40); Wire.write((uint8_t)1); Wire.write((const uint8_t*)tb, 1);
    Wire.endTransmission(); Wire.endTransmission(false); Wire.requestFrom(0x40, 1); Wire.available(); Wire.read(); Wire.flush();
    SPI.begin(); SPI.beginTransaction(SPISettings(1000000, MSBFIRST, SPI_MODE0)); SPI.transfer(0); SPI.transfer((void*)tb, (uint32_t)2);
    SPI.transfer16(0); SPI.write(0); SPI.write16(0); SPI.writeBytes((const uint8_t*)"a", 1); SPI.endTransaction(); SPI.end();
    Preferences p; p.begin("a", false); p.getInt("k", 0); p.putInt("k", 1); p.end();
    pinMode(2, OUTPUT); digitalWrite(2, HIGH); digitalRead(2); analogWrite(2, 128);
#if !defined(CONFIG_IDF_TARGET_ESP32S3) && !defined(CONFIG_IDF_TARGET_ESP32C6)
    analogRead(0); analogReadMilliVolts(0);
#endif
    attachInterrupt(0, nullptr, RISING); attachInterruptArg(0, nullptr, nullptr, RISING); detachInterrupt(0); ledcAttach(2, 5000, 8); ledcWrite(2, 128); tone(2, 440, 10); noTone(2);
    delay(1); delayMicroseconds(1); millis(); micros();
    (void)esp_timer_is_active((esp_timer_handle_t)nullptr); (void)esp_timer_restart((esp_timer_handle_t)nullptr, 1000);
    (void)esp_sleep_enable_timer_wakeup(1000); (void)esp_light_sleep_start(); esp_deep_sleep(1000);
    (void)esp_task_wdt_delete(nullptr); (void)esp_task_wdt_status(nullptr);
    (void)ESP.getFreeHeap(); (void)ESP.getEfuseMac(); (void)ESP.getChipModel(); ESP.restart();
    struct timespec __acbe_ts = {}; (void)clock_gettime(CLOCK_MONOTONIC, &__acbe_ts); (void)sleep(0); (void)usleep(0);
    randomSeed((unsigned long)si); (void)random((long)(si + 10)); srand((unsigned int)si); (void)rand();
    static volatile uint32_t __acbe_au32 = 0; uint32_t __acbe_exp = 0; (void)__atomic_compare_exchange_n(&__acbe_au32, &__acbe_exp, 1u, false, __ATOMIC_SEQ_CST, __ATOMIC_SEQ_CST); (void)__atomic_fetch_add(&__acbe_au32, 1u, __ATOMIC_SEQ_CST);
    void *m = operator new(16); operator delete(m);
    char * volatile __acbe_arr = new char[8]; operator delete[](__acbe_arr, (size_t)8);
    char * volatile __acbe_arr2 = new char[8]; operator delete[](__acbe_arr2);
  }
}
static const AcbeUserHeader *g_acbe_hdr = nullptr;
static bool g_acbe_user_inited = false;
static void __acbe_init_user_once() {
  if (g_acbe_user_inited) return;
  g_acbe_user_inited = true;
  const AcbeUserHeader *hdr = reinterpret_cast<const AcbeUserHeader *>(static_cast<uintptr_t>(__acbe_user_hdr_addr));
  g_acbe_hdr = hdr;
  if (hdr && hdr->magic == 0x41434245u) {
    size_t dlen = static_cast<size_t>(hdr->data_end - hdr->data_start);
    if (dlen > 0) memcpy(hdr->data_start, hdr->data_load, dlen);
    for (void (**fn)(void) = hdr->init_start; fn < hdr->init_end; ++fn) { if (*fn) (*fn)(); }
  }
}
__attribute__((constructor(65535))) static void __acbe_early_user_init() {
  __acbe_init_user_once();
}
void setup() {
  __acbe_keep_refs();
  __acbe_init_user_once();
  if (g_acbe_hdr && g_acbe_hdr->magic == 0x41434245u && g_acbe_hdr->setup_fn) {
    g_acbe_hdr->setup_fn();
  }
}
void loop() { if (g_acbe_hdr && g_acbe_hdr->loop_fn) g_acbe_hdr->loop_fn(); }
"""

        SPLIT_TIERS = [
            ("core", CORE_STUB_BODY, ["Wire", "SPI", "FS", "SPIFFS", "Preferences", "EEPROM", "Hash"], [], ["Preferences", "FS", "Wire", "SPI", "EEPROM", "Hash"], ("HMAC", "PBKDF2", "SHA2", "SHA3")),
            ("wifi", WIFI_STUB_BODY, ["WebServer", "FS", "Wire", "SPI", "Preferences", "Hash"], ["WiFi", "Network", "HTTPClient", "NetworkClientSecure"], ["Preferences", "FS", "Wire", "SPI", "Hash", "Network"], ("HMAC", "PBKDF2", "SHA2", "SHA3", "NetworkManager")),
        ]
        if chip_has_ble_support():
            SPLIT_TIERS.append(
                (
                    "ble",
                    BLE_LEAN_STUB_BODY,
                    ["Wire", "SPI", "Preferences", "BLE"],
                    [],
                    ["Preferences", "BLE"],
                    ("BLEClient", "BLERemote", "BLEScan", "BLEAdvertisedDevice", "BLEHID", "BLEBeacon", "BLEEddystone", "BLEIso", "BLEL2CAP", "BLEStream", "BLESecurity", "BLE2904"),
                )
            )
        for tier, stub_body, obj_libs, pre_libs, keep_sym_libs, keep_exclude in SPLIT_TIERS:
            t_sp = time.monotonic()
            tier_dir = os.path.join(chip_dir, "split", tier)
            os.makedirs(tier_dir, exist_ok=True)
            tier_tmp = os.path.join(d, f"split_{tier}")
            os.makedirs(tier_tmp, exist_ok=True)

            stub_cpp = os.path.join(tier_tmp, "base_stub.cpp")
            stub_obj = os.path.join(tier_tmp, "base_stub.o")
            open(stub_cpp, "w").write(stub_body)
            tier_incs = [f"-I{os.path.join(plat_libs_root, ln, 'src')}" for ln in (obj_libs + pre_libs) if os.path.isdir(os.path.join(plat_libs_root, ln, "src"))]
            c_args = [a.replace("{{SKETCH_DIR}}", tier_tmp).replace("{{SRC_FILE}}", stub_cpp).replace("{{OBJ_FILE}}", stub_obj) for a in norm_cpp] + tier_incs
            subprocess.run([cpp_cmd[0]] + c_args, check=True)

            entry_cpp = os.path.join(tier_tmp, "overlay_entry.cpp")
            entry_obj = os.path.join(tier_dir, "overlay_entry.o")
            open(entry_cpp, "w").write(OVERLAY_ENTRY_SRC)
            e_args = [a.replace("{{SKETCH_DIR}}", tier_tmp).replace("{{SRC_FILE}}", entry_cpp).replace("{{OBJ_FILE}}", entry_obj) for a in norm_cpp]
            subprocess.run([cpp_cmd[0]] + e_args, check=True)

            tier_lib_objs = []
            for ln in obj_libs:
                ent = precompiled_libs.get("core:" + ln)
                if ent and not ent.get("incompatible"):
                    if ent.get("archive_path"):
                        tier_lib_objs.append(ent["archive_path"])
                    tier_lib_objs.extend(ent.get("obj_files", []))
            tier_pre_flags = []
            for ln in pre_libs:
                vendor_arc = os.path.join(plat_libs_root, ln, "src", chip, f"lib{ln}.a")
                if os.path.isfile(vendor_arc):
                    tier_pre_flags.extend([f"-L{os.path.join(plat_libs_root, ln, 'src', chip)}", f"-l{ln}", f"-l{ln}"])
                else:
                    ent = precompiled_libs.get("core:" + ln)
                    if ent and not ent.get("incompatible"):
                        if ent.get("archive_path"):
                            tier_lib_objs.append(ent["archive_path"])
                        tier_lib_objs.extend(ent.get("obj_files", []))

            tier_iram_max = 0x1000 if tier == "ble" else 0x2000
            split_ld_tmp_dir = make_split_sections_ld(tier_iram_max, os.path.join(tier_tmp, "split_ld_override"))

            base_elf = os.path.join(tier_tmp, "base.elf")
            # Insert -L<split_ld_tmp_dir> FIRST so GNU ld picks up our private virtual-offset sections.ld!
            b_link = [f"-L{split_ld_tmp_dir}"]
            for a in norm_link:
                if a == "{{SKETCH_OBJS}}":
                    b_link.append(stub_obj)
                elif a == "{{LIB_OBJS}}":
                    b_link.extend(tier_lib_objs)
                elif a == "{{PRECOMPILED_LIB_FLAGS}}":
                    b_link.extend(tier_pre_flags)
                else:
                    b_link.append(a.replace("{{ELF}}", base_elf).replace("{{OUT_DIR}}", tier_tmp))
            b_link.extend(["-Wl,-u,__acbe_user_ram", "-Wl,-u,__acbe_user_hdr_addr"])
            keep_syms = collect_keep_symbols(keep_sym_libs, keep_exclude)
            if keep_syms:
                keep_rsp = os.path.join(tier_tmp, "keep_syms.rsp")
                with open(keep_rsp, "w") as kf:
                    for sym in keep_syms:
                        kf.write(f"-u\n{sym}\n")
                b_link.append(f"-Wl,@{keep_rsp}")
            subprocess.run([link_cmd[0]] + b_link, check=True)

            entry_pt, segs, ram_total = parse_elf32_segments(base_elf, chip)
            flash_indices = [idx for idx, s in enumerate(segs) if is_flash_addr(chip, s["addr"])]
            assert len(flash_indices) == 2, f"{chip}/{tier}: expected 2 flash segments (DROM+IROM), got {len(flash_indices)}"
            drom_idx = next(idx for idx in flash_indices if segs[idx]["has_desc"])
            irom_idx = next(idx for idx in flash_indices if idx != drom_idx)

            drom_end = segs[drom_idx]["addr"] + len(segs[drom_idx]["data"])
            irom_end = segs[irom_idx]["addr"] + len(segs[irom_idx]["data"])
            user_drom_vma = (drom_end + 15) & ~15
            user_irom_vma = (irom_end + 15) & ~15
            user_drom_max = 0x1E000  # 120 KiB (inside +128 KiB reserved DROM virtual window)
            user_irom_max = 0x28000  # 160 KiB (inside +192 KiB reserved IROM virtual window)
            user_ram_max = 32768     # 32 KiB static __acbe_user_ram arena

            # Fail-closed virtual MMU non-overlap proof for shared-offset chips (S3/C3/C5/C6)!
            if chip in ("esp32s3", "esp32c3", "esp32c5", "esp32c6"):
                irom_virt_limit = (user_irom_vma & 0x00FFFFFF) + user_irom_max
                drom_virt_start = segs[drom_idx]["addr"] & 0x00FFFFFF
                assert irom_virt_limit <= drom_virt_start, (
                    f"FAIL-CLOSED MMU OVERLAP on {chip}/{tier}: irom_end+160KB=0x{irom_virt_limit:x} > drom_start=0x{drom_virt_start:x}"
                )

            nm_out = subprocess.run([nm_bin, base_elf], capture_output=True, text=True, check=True).stdout
            defined = {fields[2] for line in nm_out.splitlines()
                       if len(fields := line.split()) >= 3 and fields[1] in ("T", "t", "W")}
            legacy = {"rmt_config", "rmt_driver_install", "check_rmt_legacy_driver_conflict"}
            if defined & legacy and defined & {"rmt_new_tx_channel", "rmt_new_rx_channel"}:
                raise RuntimeError(f"{chip}/{tier}: mixed legacy and modern RMT drivers")
            syms = {}
            for l in nm_out.splitlines():
                p = l.split()
                if len(p) >= 3 and p[2] in (
                    "__acbe_user_ram", "__acbe_user_hdr_addr",
                    "__acbe_user_iram_start", "__acbe_user_iram_end", "_iram_text_end",
                ):
                    syms[p[2]] = int(p[0], 16)
            user_ram_addr = syms["__acbe_user_ram"]
            hdr_ptr_vma = syms["__acbe_user_hdr_addr"]
            user_iram_addr = syms["__acbe_user_iram_start"]
            user_iram_max = syms["__acbe_user_iram_end"] - user_iram_addr
            assert user_iram_max == tier_iram_max, f"{chip}/{tier}: unexpected user_iram_max=0x{user_iram_max:x} != 0x{tier_iram_max:x}"
            assert syms["__acbe_user_iram_end"] <= syms["_iram_text_end"], (
                f"{chip}/{tier}: user_iram_end 0x{syms['__acbe_user_iram_end']:x} > _iram_text_end 0x{syms['_iram_text_end']:x}"
            )

            # Pack logical segments into base_segments.bin and verify 0xDEADBEEF placeholder exists at hdr_ptr_vma!
            seg_descs = []
            blob_parts = []
            cur_off = 0
            verified_hdr_slot = False
            for s in segs:
                data = bytearray(s["data"])
                if s["addr"] <= hdr_ptr_vma and hdr_ptr_vma + 4 <= s["addr"] + len(data):
                    rel = hdr_ptr_vma - s["addr"]
                    val = struct.unpack_from("<I", data, rel)[0]
                    assert val == 0xDEADBEEF, f"{chip}/{tier}: expected 0xDEADBEEF at hdr_ptr_vma, got 0x{val:08x}"
                    verified_hdr_slot = True
                seg_descs.append({
                    "addr": s["addr"],
                    "offset": cur_off,
                    "length": len(data),
                    "has_desc": bool(s["has_desc"]),
                })
                blob_parts.append(bytes(data))
                cur_off += len(data)
            assert verified_hdr_slot, f"{chip}/{tier}: __acbe_user_hdr_addr not found in base segments"

            base_segs_blob = b"".join(blob_parts)
            base_segs_path = os.path.join(tier_dir, "base_segments.bin")
            open(base_segs_path, "wb").write(base_segs_blob)
            base_segs_sha = hashlib.sha256(base_segs_blob).hexdigest()

            sym_elf_path = os.path.join(tier_dir, "base.sym.elf")
            subprocess.run([objcopy_bin, "--strip-symbol=_Z5setupv", "--strip-symbol=_Z4loopv", base_elf, sym_elf_path], check=True)

            overlay_ld_path = os.path.join(tier_dir, "overlay.ld")
            open(overlay_ld_path, "w").write(f"""MEMORY {{
  user_drom (R)  : ORIGIN = 0x{user_drom_vma:08x}, LENGTH = 0x{user_drom_max:x}
  user_irom (RX) : ORIGIN = 0x{user_irom_vma:08x}, LENGTH = 0x{user_irom_max:x}
  user_iram (RX) : ORIGIN = 0x{user_iram_addr:08x}, LENGTH = 0x{user_iram_max:x}
  user_ram  (RW) : ORIGIN = 0x{user_ram_addr:08x}, LENGTH = 0x{user_ram_max:x}
}}
SECTIONS {{
  .acbe_hdr : {{ KEEP(*(.acbe_hdr)) }} > user_drom
  .rodata : ALIGN(16) {{
    *(.rodata .rodata.* .srodata .srodata.* .gnu.linkonce.r.* .rodata1 .gcc_except_table .gcc_except_table.*)
  }} > user_drom
  .init_array : ALIGN(4) {{
    __acbe_init_start = .;
    KEEP(*(SORT_BY_INIT_PRIORITY(.init_array.*) SORT_BY_INIT_PRIORITY(.ctors.*)))
    KEEP(*(.init_array .ctors))
    __acbe_init_end = .;
  }} > user_drom
  .eh_frame : ALIGN(4) {{ KEEP(*(.eh_frame*)) }} > user_drom
  __acbe_data_load = ALIGN(16);
  .data : AT(__acbe_data_load) {{
    __acbe_data_start = .;
    *(.data .data.* .sdata .sdata.* .dram1 .dram1.* .dram0.data .dram0.data.* .gnu.linkonce.d.* .data1)
    __acbe_data_end = .;
  }} > user_ram
  .iram1 : ALIGN(16) {{
    *(.iram1.literal .iram1.*.literal .iram1 .iram1.* .iram0.text .iram0.text.*)
  }} > user_iram
  .text : ALIGN(16) {{
    *(.literal .literal.* .text .text.* .stub .gnu.warning .gnu.linkonce.literal.* .gnu.linkonce.t.*)
  }} > user_irom
  .bss (NOLOAD) : ALIGN(16) {{
    *(.bss .bss.* .sbss .sbss.* .gnu.linkonce.b.* COMMON)
  }} > user_ram
  /DISCARD/ : {{ *(.comment .note* .xtensa* .riscv.attributes .eh_frame_hdr .fini_array* .dtors*) }}
}}
""")

            meta = {
                "schema_version": 1,
                "chip": chip,
                "tier": tier,
                "entry": entry_pt,
                "ld_bin": ld_bin,
                "core_a_path": core_a_path,
                "libstdcpp_path": libstdcpp_path,
                "libm_path": libm_path,
                "libc_path": libc_path,
                "libgcc_path": libgcc_path,
                "sym_elf_path": sym_elf_path,
                "overlay_ld_path": overlay_ld_path,
                "overlay_entry_obj": entry_obj,
                "base_segments_path": base_segs_path,
                "base_segments_sha256": base_segs_sha,
                "base_flash_bytes": len(base_segs_blob),
                "base_ram_bytes": max(0, ram_total - user_ram_max),
                "drom_seg_idx": drom_idx,
                "irom_seg_idx": irom_idx,
                "user_drom_vma": user_drom_vma,
                "user_drom_max": user_drom_max,
                "user_irom_vma": user_irom_vma,
                "user_irom_max": user_irom_max,
                "user_iram_addr": user_iram_addr,
                "user_iram_max": user_iram_max,
                "user_ram_addr": user_ram_addr,
                "user_ram_max": user_ram_max,
                "hdr_ptr_vma": hdr_ptr_vma,
                "baked_libs": sorted(obj_libs + pre_libs),
                "segments": seg_descs,
            }
            open(os.path.join(tier_dir, "meta.json"), "w").write(json.dumps(meta, indent=2))
            print(f"  built split/{tier}: base={len(base_segs_blob)/1024:.0f}KiB user_irom=0x{user_irom_vma:08x} user_drom=0x{user_drom_vma:08x} user_iram=0x{user_iram_addr:08x} user_ram=0x{user_ram_addr:08x} ({time.monotonic()-t_sp:.1f}s)")

    # Fail-closed self-check: ZERO temporary directory paths may leak into profile.json!
    for field in ("compile_args", "c_compile_args", "s_compile_args", "link_args", "objcopy_args"):
        for tok in profile.get(field, []):
            if tmp in tok or "/../" in tok:
                sys.exit(f"FAIL-CLOSED: leaked ephemeral or unnormalized path in {chip}.{field}: {tok}")

    prof_path = os.path.join(chip_dir, "profile.json")
    with open(prof_path, "w") as f:
        json.dump(profile, f, indent=2)
    print(f"  wrote {prof_path}")

print("\nFASTPATH_V2_PROFILES_READY")
PYEOF
