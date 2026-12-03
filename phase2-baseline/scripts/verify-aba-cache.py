#!/usr/bin/env python3
"""
Phase-2 Cache Correctness Verification Suite:
A (cold) -> B (source/GPIO change) -> C (same source, BoardOption PartitionScheme=huge_app)
-> D1/D2 (multi-file header change) -> A (byte-exact L0 cache hit)
"""
import hashlib
import json
import sys
import urllib.request

URL = sys.argv[1] if len(sys.argv) > 1 else "http://127.0.0.1:18080"


def build_and_fetch(payload):
    req = urllib.request.Request(
        URL + "/v1/builds",
        data=json.dumps(payload).encode(),
        headers={"Content-Type": "application/json"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=120) as resp:
        res = json.loads(resp.read().decode())
    with urllib.request.urlopen(URL + res["firmware_url"], timeout=60) as fresp:
        fw = fresp.read()
    got_sha = hashlib.sha256(fw).hexdigest()
    assert got_sha == res["sha256"], f"SHA mismatch: {got_sha} != {res['sha256']}"
    return res, fw


def main():
    code_a = (
        '#include <Arduino.h>\n'
        'void setup(){pinMode(2,OUTPUT);Serial.begin(115200);Serial.println("STATE_A");}\n'
        'void loop(){digitalWrite(2,HIGH);delay(250);}\n'
    )
    code_b = (
        '#include <Arduino.h>\n'
        'void setup(){pinMode(4,OUTPUT);Serial.begin(115200);Serial.println("STATE_B");}\n'
        'void loop(){digitalWrite(4,HIGH);delay(500);}\n'
    )

    r_a1, fw_a1 = build_and_fetch({"fqbn": "esp32:esp32:esp32", "code": code_a})
    print(f"[A1] hash={r_a1['build_hash'][:12]} env={r_a1['env_digest'][:12]} hit={r_a1['cache_hit']} ms={r_a1['compile_ms']} size={len(fw_a1)} sha={r_a1['sha256'][:12]}")
    assert not r_a1["cache_hit"]

    r_b, fw_b = build_and_fetch({"fqbn": "esp32:esp32:esp32", "code": code_b})
    print(f"[B ] hash={r_b['build_hash'][:12]} env={r_b['env_digest'][:12]} hit={r_b['cache_hit']} ms={r_b['compile_ms']} size={len(fw_b)} sha={r_b['sha256'][:12]}")
    assert not r_b["cache_hit"] and r_b["build_hash"] != r_a1["build_hash"] and fw_b != fw_a1

    r_c, fw_c = build_and_fetch({"fqbn": "esp32:esp32:esp32", "board_options": {"PartitionScheme": "huge_app"}, "code": code_a})
    print(f"[C ] hash={r_c['build_hash'][:12]} fqbn={r_c['fqbn']} hit={r_c['cache_hit']} ms={r_c['compile_ms']} size={len(fw_c)} sha={r_c['sha256'][:12]}")
    assert not r_c["cache_hit"] and r_c["build_hash"] != r_a1["build_hash"] and fw_c != fw_a1

    r_d1, fw_d1 = build_and_fetch({
        "fqbn": "arduino:avr:uno",
        "files": {
            "sketch.ino": '#include "helper.h"\nvoid setup(){Serial.begin(115200);Serial.println(MSG);}\nvoid loop(){delay(100);}\n',
            "helper.h": '#define MSG "HEADER_V1"\n',
        },
    })
    r_d2, fw_d2 = build_and_fetch({
        "fqbn": "arduino:avr:uno",
        "files": {
            "sketch.ino": '#include "helper.h"\nvoid setup(){Serial.begin(115200);Serial.println(MSG);}\nvoid loop(){delay(100);}\n',
            "helper.h": '#define MSG "HEADER_V2"\n',
        },
    })
    print(f"[D1] hash={r_d1['build_hash'][:12]} sha={r_d1['sha256'][:12]} | [D2] hash={r_d2['build_hash'][:12]} sha={r_d2['sha256'][:12]}")
    assert r_d1["build_hash"] != r_d2["build_hash"] and fw_d1 != fw_d2

    r_a2, fw_a2 = build_and_fetch({"fqbn": "esp32:esp32:esp32", "code": code_a})
    print(f"[A2] hash={r_a2['build_hash'][:12]} hit={r_a2['cache_hit']} byte_exact={fw_a2 == fw_a1}")
    assert r_a2["cache_hit"] is True and r_a2["build_hash"] == r_a1["build_hash"] and fw_a2 == fw_a1

    print("ALL CACHE CORRECTNESS CHECKS PASSED!")


if __name__ == "__main__":
    main()
