package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderCLIConfigPreservesExtraPaths(t *testing.T) {
	cfg := RenderCLIConfig("/opt/arduino-cloud-bench", "/work")
	for _, want := range []string{
		"data: /opt/arduino-cloud-bench/data",
		"user: /opt/arduino-cloud-bench/user",
		"path: /work/cache",
		"- /opt/arduino-cloud-bench/precompiled-cores",
		"compilations_before_purge: 0",
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("cli config missing %q:\n%s", want, cfg)
		}
	}
}

func TestParseMemoryUsage(t *testing.T) {
	sample := `Sketch uses 1054957 bytes (80%) of program storage space. Maximum is 1310720 bytes.
Global variables use 50056 bytes (15%) of dynamic memory, leaving 277624 bytes for local variables. Maximum is 327680 bytes.`
	u := parseMemoryUsage(sample)
	if u.FlashBytes != 1054957 || u.FlashMaxBytes != 1310720 {
		t.Fatalf("flash parse mismatch: %+v", u)
	}
	if u.RAMBytes != 50056 || u.RAMMaxBytes != 327680 {
		t.Fatalf("ram parse mismatch: %+v", u)
	}
}

func TestLocateFirmwareArtifactPrefersMergedAndSkipsBootloaderHex(t *testing.T) {
	tmp := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp, "sketch.ino.with_bootloader.hex"), []byte("boot"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "sketch.ino.hex"), []byte("app"), 0o644)
	p, ext, err := locateFirmwareArtifact(tmp, ".hex")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Base(p) != "sketch.ino.hex" || ext != ".hex" {
		t.Fatalf("got %s (%s), want sketch.ino.hex", p, ext)
	}

	tmp2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp2, "sketch.ino.bin"), []byte("bin"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp2, "sketch.ino.merged.bin"), []byte("merged"), 0o644)
	p2, ext2, err := locateFirmwareArtifact(tmp2, ".merged.bin")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Base(p2) != "sketch.ino.merged.bin" || ext2 != ".merged.bin" {
		t.Fatalf("got %s (%s), want sketch.ino.merged.bin", p2, ext2)
	}
}
