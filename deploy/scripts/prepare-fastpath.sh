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
import concurrent.futures, glob, hashlib, json, os, re, shlex, shutil, subprocess, sys, time

pool, base, fp_root, tmp = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]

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
    "esp32": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  entry a1, 32\n  retw.n\n',
    "esp32s2": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  entry a1, 32\n  retw.n\n',
    "esp32s3": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  entry a1, 32\n  retw.n\n',
    "esp32c3": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "esp32c5": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
    "esp32c6": '.text\n.global acbe_seed_s\nacbe_seed_s:\n  ret\n',
}

BOARD_TARGETS = {
    "avr": [
        ("avr", "arduino:avr:uno", "avr",
         "data/packages/arduino/hardware/avr", 0, 32256, 2048),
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
    if chip != "avr":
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

        def build_pch(hdr_name, hdr_body, extra_inc):
            hdr_path = os.path.join(chip_dir, hdr_name)
            gch_path = hdr_path + ".gch"
            open(hdr_path, "w").write(hdr_body)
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
            rp = subprocess.run(pch_cmd, capture_output=True, text=True)
            if rp.returncode != 0:
                sys.exit(f"PCH build failed for {chip}/{hdr_name}:\n{rp.stderr}")
            print(f"  built {hdr_name}.gch ({os.path.getsize(gch_path)/1048576:.1f} MB)")
            return hdr_path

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

        profile.update({
            "core_pch_header": core_pch,
            "pch_header": wifi_pch,
            "pch_trigger_headers": ["WiFi.h", "HTTPClient.h", "WiFiClient.h", "NetworkClient.h", "WebServer.h"],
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
                    elif entry.get("dot_a_linkage") and entry.get("archive_path") and os.path.isfile(entry["archive_path"]):
                        reused = True
                    elif entry.get("obj_files") and all(os.path.isfile(p) for p in entry["obj_files"]):
                        reused = True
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
        with open(done_meta_path, "w") as f:
            json.dump({"content_hash": item["content_hash"], "compile_sig": compile_sig, "entry": entry}, f)
        precompiled_libs["core:" + dir_name] = entry

    ok_libs = sum(1 for v in precompiled_libs.values() if not v.get("incompatible"))
    incompat_libs = [v["dir_name"] for v in precompiled_libs.values() if v.get("incompatible")]
    profile["precompiled_libs"] = dict(sorted(precompiled_libs.items()))
    print(f"  precompiled {ok_libs}/{len(discovered)} bundled libraries in {time.monotonic()-t_board:.1f}s (chip-incompatible skipped: {incompat_libs})")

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
