#!/usr/bin/env python3
"""Build trusted offline probes, then check externally captured serial logs."""
import argparse
import json
import re
from pathlib import Path

from regress import CORES, MODES, build, dump, project, sha, verify_board


def probe(board, version, mode, memory):
    tag = "memtest" if memory else "probe-s2-" + version
    p = project(board, version, mode, tag)
    if memory:
        p["boardOptions"] = {"PSRAM": "enabled"}
        src = p["files"]["sketch.ino"]
        anchor = "  delay(500);"
        if src.count(anchor) != 1:
            raise ValueError("unexpected probe")
        p["files"]["sketch.ino"] = src.replace(anchor, '''  delay(500);
  PORT.print("REGISTERED=");PORT.println(psramFound());PORT.print("BYTES=");PORT.println(ESP.getPsramSize());
  volatile unsigned int* buf=(volatile unsigned int*)ps_malloc(16384);
  if(buf){
    for(unsigned i=0;i<4096;i++)buf[i]=i*17+1;
    unsigned cnt=0;
    for(unsigned i=0;i<4096;i++)if(buf[i]==i*17+1)cnt++;
    PORT.print("RAM_OK=");PORT.println(cnt);
    free((void*)buf);
  }
  PORT.flush();''')
    return tag, p


def check(folder, board, version, mode, memory):
    tag, p = probe(board, version, mode, memory)
    meta = json.loads((folder / "meta.json").read_text())
    data = (folder / "fw.bin").read_bytes()
    if (sha(data) != meta["sha256"] or len(data) != meta["firmware_size"]
            or meta.get("split_link", False) != (mode == "split-link")
            or meta["fqbn"].split(":")[:3] != p["fqbn"].split(":")[:3]):
        raise ValueError("artifact, target or mode mismatch")
    raw = (folder / "uart.log").read_bytes()
    if b"ESP-ROM:" + board.encode() not in raw or re.search(rb"^[EW] \(", raw, re.M):
        raise ValueError("wrong ROM or unexpected SDK diagnostics")
    markers = verify_board(board, raw, tag, memory)
    print(version, board, mode, sha(data)[:16], "PASS")
    return markers


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("command", choices=["build", "verify"])
    ap.add_argument("--builder", type=Path)
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--board", choices=["esp32s2", "esp32c5"], required=True)
    args = ap.parse_args()
    if args.command == "build" and not args.builder:
        ap.error("build requires --builder")
    memory = args.board == "esp32c5"
    for version in CORES:
        base = Path("/opt/arduino-cloud-bench" + ("-esp32-3.3.13" if version == "3.3.13" else ""))
        pair = []
        for mode in (("standard",) if memory else MODES):
            folder = args.out / version / mode
            if args.command == "build":
                folder.mkdir(parents=True, exist_ok=False)
                _, p = probe(args.board, version, mode, memory)
                with (folder / "build.log").open("wb") as log:
                    meta = build(args.builder.resolve(), base, p, mode, folder / "fw.bin", log)
                (folder / "meta.json").write_text(dump(meta))
            else:
                pair.append(check(folder, args.board, version, mode, memory))
        if len(pair) == 2 and pair[0] != pair[1]:
            raise ValueError("different boot markers")


if __name__ == "__main__":
    main()
