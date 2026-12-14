#!/usr/bin/env python3
"""Offline board qualification. No API, device I/O, credentials or network required."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import secrets
import subprocess
import sys
import tempfile
import time
import zipfile

HERE = Path(__file__).resolve().parent
ESP = ("esp32", "esp32s2", "esp32s3", "esp32c3", "esp32c5", "esp32c6")
MACHINES = {"esp32": "xtensa", "esp32s3": "xtensa", "esp32c3": "riscv32",
            "esp32c5": "riscv32", "esp32c6": "riscv32"}
AVR = {"uno": ("uno", ""), "nano": ("nano", "atmega328"),
       "nano-old": ("nano", "atmega328old"), "mega2560": ("mega", "atmega2560")}
CORES = ("3.3.13", "4.0.0")
MODES = ("standard", "split-link")
FLASH = 4 * 1024 * 1024
LOG_LIMIT = 256 * 1024
FATAL = r"(?i)guru meditation|panic(?:'ed|\b)|abort\(\)|assert(?:ion)? failed|backtrace:|brownout|watchdog|invalid header|core dump|conflict!|rebooting"


def sha(data):
    return hashlib.sha256(data).hexdigest()


def dump(data):
    return json.dumps(data, ensure_ascii=False, indent=2) + "\n"


def expected(tag):
    return [f"CK BEGIN {tag}", "CK CTOR 12", "CK DATA 1234ABCD", "CK BSS 0",
            "CK IRQ 1", "CK TIMER 1", "CK CLOCK 1", f"CK END {tag}"]


def verify(raw, tag):
    if len(raw) > LOG_LIMIT:
        raise ValueError("oversize UART log")
    text = raw.decode("utf-8", "replace")
    fatal = re.search(FATAL, text)
    if fatal:
        raise ValueError("boot failure: " + fatal.group())
    if text.count("rst:0x") > 1:
        raise ValueError("multiple boots")
    if "CK BEGIN " in text and "rst:0x" in text.split("CK BEGIN ", 1)[1]:
        raise ValueError("reset during probe")
    markers = [s for s in text.splitlines() if s.startswith("CK ")]
    if markers != expected(tag):
        raise ValueError(f"wrong or incomplete probe: {markers[:9]!r}"[:300])
    return markers


def project(board, core, mode, tag):
    if board in AVR:
        model, cpu = AVR[board]
        fqbn = "arduino:avr:" + model
        options = {"cpu": cpu} if cpu else {}
    else:
        fqbn = "esp32:esp32:" + board
        options = {}
    sketch = (HERE / "probe.ino").read_text(encoding="utf-8").replace("@@TAG@@", tag)
    return dict(format="ck-arduino-project", version=1, name=tag, fqbn=fqbn,
                coreVersion=core, boardOptions=options, standardLink=bool(core and mode == "standard"),
                activeFile="sketch.ino", files={"sketch.ino": sketch})


def build(builder, base, proj, mode, output, log):
    result = subprocess.run([builder, "-base", str(base.resolve()), "-out", output],
                            input=dump(proj).encode(), stdout=subprocess.PIPE, stderr=log,
                            timeout=150, check=True)
    info = json.loads(result.stdout)
    data = output.read_bytes()
    if not data or sha(data) != info["sha256"] or len(data) != info["firmware_size"]:
        raise ValueError("firmware readback mismatch")
    if info.get("split_link", False) is not (mode == "split-link"):
        raise ValueError("link mode mismatch")
    return info


def emulate(board, image, folder, tag, timeout, record):
    exe = "qemu-system-" + MACHINES[board]
    record["qemu"] = subprocess.check_output(
        [exe, "--version"], timeout=5, text=True).splitlines()[0]
    data = image.read_bytes()
    if not 0 < len(data) <= FLASH:
        raise ValueError("invalid flash length")
    # Each invocation starts with a new erased flash, including NVS and OTA data.
    flash = image.parent / "flash.raw"
    flash.write_bytes(data.ljust(FLASH, b"\xff"))
    uart = folder / "uart.log"
    args = [exe, "-machine", board, "-nographic", "-monitor", "none",
            "-serial", "file:uart.log", "-nic", "none", "-no-reboot",
            "-drive", f"file={flash},if=mtd,format=raw"]
    limit = time.monotonic() + timeout
    done_at = None
    with (folder / "qemu.log").open("wb") as diag, subprocess.Popen(
            args, cwd=folder, stdin=subprocess.DEVNULL, stdout=diag, stderr=diag) as vm:
        try:
            while True:
                if vm.poll() is not None:
                    raise ValueError(f"QEMU exited before stable completion ({vm.returncode})")
                now = time.monotonic()
                if now > limit:
                    raise ValueError("QEMU timeout")
                if diag.tell() > LOG_LIMIT:
                    raise ValueError("QEMU diagnostic limit reached")
                if uart.exists():
                    if uart.stat().st_size > LOG_LIMIT:
                        raise ValueError("QEMU log limit reached")
                    raw = uart.read_bytes()
                    if re.search(FATAL, raw.decode("utf-8", "replace")):
                        verify(raw, tag)
                    if f"CK END {tag}".encode() in raw:
                        if done_at is None:
                            done_at = now
                        if now - done_at >= 0.75:
                            break
                time.sleep(0.05)
        finally:
            if vm.poll() is None:
                vm.terminate()
                try:
                    vm.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    vm.kill()
    raw = uart.read_bytes()
    # Preserve SDK errors and warnings, ignoring only the variable boot timestamp.
    record["diagnostics"] = [
        re.sub(r"^([EW]) \(\d+\)", r"\1", line)
        for line in raw.decode(errors="replace").splitlines()
        if line.startswith(("E (", "W ("))]
    return verify_board(board, raw, tag)


def verify_board(board, raw, tag, memory=False):
    if board == "esp32c5" and b"Failed to allocate dummy cacheline for PSRAM" in raw:
        raise ValueError("C5 external heap registered too late for the MSPI barrier")
    if memory:
        if board != "esp32c5":
            raise ValueError("memory test requires ESP32-C5")
        lines = raw.splitlines()
        for marker in (b"REGISTERED=1", b"BYTES=4194304", b"RAM_OK=4096"):
            if lines.count(marker) != 1:
                raise ValueError("missing C5 PSRAM marker: " + marker.decode())
    return verify(raw, tag)


def matrix(boards, cores):
    for board in boards:
        if board in AVR:
            yield board, "", "standard"
        else:
            for core in cores:
                for mode in MODES:
                    yield board, core, mode


def write_kit(folder, results):
    cases = []
    with zipfile.ZipFile(folder / "board-kit.zip", "x", zipfile.ZIP_DEFLATED) as archive:
        for row in results:
            tag = row["tag"]
            proj = project(row["board"], row["core"], row["mode"], tag)
            if sha(proj["files"]["sketch.ino"].encode()) != row["source_sha256"]:
                raise ValueError("probe changed during compilation")
            archive.writestr("projects/" + tag + ".ckproj.json", dump(proj))
            cases.append(dict(project=proj, board=row["board"], mode=row["mode"],
                              expected=expected(tag)))
        template = (HERE / "bench.html").read_text(encoding="utf-8")
        # Only trusted probe source is included. Escape literal '<' in inline JSON.
        html = template.replace("__FATAL__", FATAL.removeprefix("(?i)"))
        html = html.replace("__CASES__", dump(cases).replace("<", r"\u003c"))
        archive.writestr("index.html", html)
        archive.write(HERE / "HARDWARE.md", "HARDWARE.md")
        archive.writestr("checks.csv", "\ufeffboard,core,requested,actual,device,flash,reset,"
                         "probe,wifi_http,ble,i2c,spi,gpio_irq,neopixel,sleep,notes\n" + "".join(
                             f"{r['board']},{r['core']},{r['mode']},,,,,UNTESTED,,,,,,,,\n"
                             for r in results))


def execute(args):
    results = []
    folder = args.out.resolve()
    folder.mkdir(parents=True, exist_ok=False)
    simulate = args.action == "qemu"
    for board, core, mode in matrix(args.boards, args.cores):
        key = board + ("-" + core if core else "")
        tag = key if simulate else f"{key}-{mode}-{args.run_id}"
        proj = project(board, core, mode, tag)
        case = folder / key / mode
        case.mkdir(parents=True)
        row = dict(board=board, core=core, mode=mode, tag=tag, status="FAIL",
                   source_sha256=sha(proj["files"]["sketch.ino"].encode()))
        results.append(row)
        try:
            with tempfile.TemporaryDirectory(prefix="ck-probe-") as temp:
                image = Path(temp) / "firmware"
                base = args.base3 if core == "3.3.13" else args.base4
                with (case / "build.log").open("wb") as log:
                    row["build"] = build(args.builder.resolve(), base, proj, mode, image, log)
                if simulate:
                    markers = emulate(board, image, case, tag, args.timeout, row)
                    row["markers"] = markers
                    if mode == "split-link":
                        std = results[-2]
                        if std.get("diagnostics") != row["diagnostics"]:
                            raise ValueError("different boot diagnostics")
                        if (std.get("markers") != markers or std["source_sha256"] != row["source_sha256"]
                                or std["status"] != "PASS"):
                            raise ValueError("no equivalent successful standard run")
                    row["status"] = "PASS"
                else:
                    row["status"] = "COMPILED"
        except (OSError, subprocess.SubprocessError, ValueError, KeyError) as exc:
            row["error"] = str(exc)
        print(key, mode, row["status"], row.get("error", ""), flush=True)
        (folder / "results.json").write_text(dump(results), encoding="utf-8")
    if any(r["status"] == "FAIL" for r in results):
        return 1
    if not simulate:
        write_kit(folder, results)
    return 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["qemu", "kit"])
    parser.add_argument("--builder", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True, help="new directory")
    parser.add_argument("--base3", type=Path, default=Path("/opt/arduino-cloud-bench-esp32-3.3.13"))
    parser.add_argument("--base4", type=Path, default=Path("/opt/arduino-cloud-bench"),
                        help="4.0.0 and AVR environment")
    parser.add_argument("--cores", choices=CORES, nargs="+", default=CORES)
    parser.add_argument("--boards", nargs="+", choices=(*ESP, *AVR))
    parser.add_argument("--timeout", type=int, default=20)
    args = parser.parse_args()
    supported = tuple(MACHINES) if args.action == "qemu" else (*ESP, *AVR)
    args.boards = args.boards or supported
    if any(b not in supported for b in args.boards):
        parser.error("no QEMU machine defined for that board; use kit")
    if len(set(args.boards)) != len(args.boards) or len(set(args.cores)) != len(args.cores):
        parser.error("duplicate board or core")
    if args.timeout < 2:
        parser.error("timeout must be at least two seconds")
    args.run_id = secrets.token_hex(4)
    return execute(args)


if __name__ == "__main__":
    sys.exit(main())
