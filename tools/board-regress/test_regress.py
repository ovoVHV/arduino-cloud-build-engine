import io
import json
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import regress as r


class ProbeTests(unittest.TestCase):
    tag = "esp32c3-3.3.13"

    def test_reject_even_identical_bad_output(self):
        good = "\r\n".join(r.expected(self.tag)).encode()
        self.assertEqual(r.verify(b"ROM\r\n" + good, self.tag), r.expected(self.tag))
        for bad in (b"", good[:-1], good.replace(b"CTOR 12", b"CTOR 21"),
                    good.replace(b"BSS 0", b"BSS 1"), good.replace(b"IRQ 1", b"IRQ 0"),
                    good.replace(b"TIMER 1", b"TIMER 2"), good.replace(b"DATA", b"BAD"),
                    good + b"\nrst:0x1", good + b"\n" + good, good + b"\nGuru Meditation Error",
                    b"abort() was called\n" + good, good + b" " * r.LOG_LIMIT):
            with self.subTest(data=bad[:40]), self.assertRaises(ValueError):
                r.verify(bad, self.tag)
        with self.assertRaises(ValueError):
            r.verify(good, "stale")

    def test_qemu_uses_identical_source(self):
        for board in r.MACHINES:
            a, b = [r.project(board, "4.0.0", mode, board) for mode in r.MODES]
            self.assertTrue(a.pop("standardLink"))
            self.assertFalse(b.pop("standardLink"))
            self.assertEqual(a, b)
        self.assertNotIn("esp32s2", r.MACHINES)

    def test_no_silent_fallback_or_corrupt_image(self):
        with tempfile.TemporaryDirectory() as temp:
            out = Path(temp) / "fw"
            out.write_bytes(b"abc")
            for split, digest in ((False, r.sha(b"abc")), (True, r.sha(b"xyz"))):
                info = dict(sha256=digest, firmware_size=3, split_link=split)
                cp = subprocess.CompletedProcess([], 0, json.dumps(info))
                with patch.object(subprocess, "run", return_value=cp), self.assertRaises(ValueError):
                    r.build("unused", Path(temp), {}, "split-link", out, io.BytesIO())

    def test_external_boot_gates(self):
        ok = ("\r\n".join(r.expected("test")) + "\r\n").encode()
        self.assertEqual(r.verify_board("esp32s2", ok, "test"), r.expected("test"))
        for bad in (b"E (6) rmt(legacy): CONFLICT!", b"Rebooting..."):
            with self.assertRaises(ValueError):
                r.verify_board("esp32s2", bad + b"\n" + ok, "test")
        mem = b"REGISTERED=1\r\nBYTES=4194304\r\nRAM_OK=4096\r\n" + ok
        self.assertTrue(r.verify_board("esp32c5", mem, "test", True))
        for bad in (b"E (1) MSPI Timing: Failed to allocate dummy cacheline for PSRAM memory barrier!\n" + mem,
                    mem.replace(b"4096", b"4095"), mem.replace(b"4194304", b"0"), ok):
            with self.assertRaises(ValueError):
                r.verify_board("esp32c5", bad, "test", True)

    def test_kit_inventory_and_unique_ids(self):
        rows = []
        for board, core, mode in r.matrix((*r.ESP, *r.AVR), r.CORES):
            tag = f"{board}-{core}-{mode}-test"
            proj = r.project(board, core, mode, tag)
            rows.append(dict(board=board, core=core, mode=mode, tag=tag,
                             source_sha256=r.sha(proj["files"]["sketch.ino"].encode())))
        with tempfile.TemporaryDirectory() as temp:
            r.write_kit(Path(temp), rows)
            with zipfile.ZipFile(Path(temp) / "board-kit.zip") as z:
                projects = [n for n in z.namelist() if n.endswith(".ckproj.json")]
                self.assertEqual(len(set(projects)), 28)
                self.assertNotIn(b"__CASES__", z.read("index.html"))
                for name in projects:
                    proj = json.loads(z.read(name))
                    self.assertIn(proj["name"], proj["files"]["sketch.ino"])
                    if name.startswith("projects/nano-old"):
                        self.assertEqual(proj["boardOptions"], {"cpu": "atmega328old"})


if __name__ == "__main__":
    unittest.main()
