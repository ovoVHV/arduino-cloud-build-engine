package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMergeESP32BinBasicAndOverlapRejection(t *testing.T) {
	merged, err := MergeESP32Bin([]FlashSegment{
		{Offset: 0x10, Data: []byte{0xAA, 0xBB}},
		{Offset: 0x00, Data: []byte{0x11, 0x22, 0x33}},
	})
	if err != nil {
		t.Fatalf("MergeESP32Bin: %v", err)
	}
	if len(merged) != 0x12 {
		t.Fatalf("len=%d want 18", len(merged))
	}
	if !bytes.Equal(merged[0:3], []byte{0x11, 0x22, 0x33}) {
		t.Fatalf("seg0 mismatch")
	}
	for i := 3; i < 0x10; i++ {
		if merged[i] != 0xFF {
			t.Fatalf("gap byte %d = 0x%x, want 0xFF", i, merged[i])
		}
	}
	if !bytes.Equal(merged[0x10:0x12], []byte{0xAA, 0xBB}) {
		t.Fatalf("seg1 mismatch")
	}

	if _, err := MergeESP32Bin([]FlashSegment{
		{Offset: 0x00, Data: []byte{1, 2, 3, 4}},
		{Offset: 0x02, Data: []byte{5, 6}},
	}); err == nil {
		t.Fatal("expected error on overlapping flash segments")
	}
}

func TestESPImageOptionEncodings(t *testing.T) {
	if b, err := encodeESPFlashMode("qio"); err != nil || b != 0x00 {
		t.Fatalf("qio=%x err=%v", b, err)
	}
	if b, err := encodeESPFlashMode("dio"); err != nil || b != 0x02 {
		t.Fatalf("dio=%x err=%v", b, err)
	}
	if b, err := encodeESPFlashFreq("40m"); err != nil || b != 0x00 {
		t.Fatalf("40m=%x err=%v", b, err)
	}
	if b, err := encodeESPFlashFreq("80m"); err != nil || b != 0x0F {
		t.Fatalf("80m=%x err=%v", b, err)
	}
	if b, err := encodeESPFlashSize("8MB"); err != nil || b != 0x30 {
		t.Fatalf("8MB=%x err=%v", b, err)
	}
	if b, err := encodeESPFlashSize("16M"); err != nil || b != 0x40 {
		t.Fatalf("16M=%x err=%v", b, err)
	}
	if _, err := encodeESPFlashMode("bogus"); err == nil {
		t.Fatal("expected error for invalid flash mode")
	}
	if _, err := encodeESPFlashSize("99MB"); err == nil {
		t.Fatal("expected error for invalid flash size")
	}
}

// TestLiveESPImageParityAgainstEsptool verifies that pure-Go ConvertESP32ELFToAppBin and
// MergeESP32Bin produce 100% bit-for-bit identical output to esptool v5.3.1 across
// ESP32 Classic, ESP32-S3, and ESP32-C3 when ACBE_LIVE_BASE is set.
func TestLiveESPImageParityAgainstEsptool(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" {
		t.Skip("ACBE_LIVE_BASE not set")
	}

	cases := []struct {
		chip     string
		fqbn     string
		blOffset int
		code     string
		wantSHA  string
		wantSize int
	}{
		{
			chip:     "esp32",
			fqbn:     "esp32:esp32:esp32",
			blOffset: 0x1000,
			code:     "#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println(\"phase2-golden-esp32\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/golden\");h.end();}delay(250);}\n",
			wantSHA:  "da1e6f04047132fada02ff13dc4514501d7655d32957e70ff4ecf90401dafcd8",
			wantSize: 1120672,
		},
		{
			chip:     "esp32s3",
			fqbn:     "esp32:esp32:esp32s3",
			blOffset: 0x0000,
			code:     "#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println(\"phase2-golden-esp32s3\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/golden-s3\");h.end();}delay(250);}\n",
			wantSHA:  "430806fed666b01e9dd585c0b52814e6c94236550c89fc4a2f955293ac8d5cf1",
			wantSize: 1087536,
		},
		{
			chip:     "esp32c3",
			fqbn:     "esp32:esp32:esp32c3",
			blOffset: 0x0000,
			code:     "#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println(\"phase2-golden-esp32c3\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/golden-c3\");h.end();}delay(250);}\n",
			wantSHA:  "4ee96e31c8932a9223136dfdc6c99ea447a4e334f30fab59f2e2f64d6b9836bc",
			wantSize: 1186704,
		},
	}

	bootApp0, err := os.ReadFile(filepath.Join(baseDir, "data/packages/esp32/hardware/esp32/4.0.0/tools/partitions/boot_app0.bin"))
	if err != nil {
		t.Fatalf("read boot_app0.bin: %v", err)
	}

	for _, tc := range cases {
		t.Run(tc.chip, func(t *testing.T) {
			work := t.TempDir()
			sketchDir := filepath.Join(work, "sketch")
			outDir := filepath.Join(work, "out")
			_ = os.MkdirAll(sketchDir, 0o755)
			_ = os.MkdirAll(outDir, 0o755)
			_ = os.WriteFile(filepath.Join(sketchDir, "sketch.ino"), []byte(tc.code), 0o644)
			cfgPath := filepath.Join(work, "cli.yaml")
			_ = os.WriteFile(cfgPath, []byte(RenderCLIConfig(baseDir, work)), 0o644)

			cmd := exec.Command(filepath.Join(baseDir, "bin", "arduino-cli"),
				"compile", "--config-file", cfgPath, "--fqbn", tc.fqbn, "--jobs", "1",
				"--output-dir", outDir, "--no-color", sketchDir)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("arduino-cli failed: %v\n%s", err, string(out))
			}

			elfPath := filepath.Join(outDir, "sketch.ino.elf")
			esptoolBin, err := os.ReadFile(filepath.Join(outDir, "sketch.ino.bin"))
			if err != nil {
				t.Fatalf("read esptool app bin: %v", err)
			}
			blBytes, err := os.ReadFile(filepath.Join(outDir, "sketch.ino.bootloader.bin"))
			if err != nil {
				t.Fatalf("read bootloader bin: %v", err)
			}
			partBytes, err := os.ReadFile(filepath.Join(outDir, "sketch.ino.partitions.bin"))
			if err != nil {
				t.Fatalf("read partitions bin: %v", err)
			}

			t0 := time.Now()
			goAppBin, err := ConvertESP32ELFToAppBin(tc.chip, elfPath)
			if err != nil {
				t.Fatalf("ConvertESP32ELFToAppBin(%s): %v", tc.chip, err)
			}
			goMerged, err := MergeESP32Bin([]FlashSegment{
				{Offset: tc.blOffset, Data: blBytes},
				{Offset: 0x8000, Data: partBytes},
				{Offset: 0xE000, Data: bootApp0},
				{Offset: 0x10000, Data: goAppBin},
			})
			dt := time.Since(t0)
			if err != nil {
				t.Fatalf("MergeESP32Bin(%s): %v", tc.chip, err)
			}

			if !bytes.Equal(goAppBin, esptoolBin) {
				firstDiff := -1
				minL := len(goAppBin)
				if len(esptoolBin) < minL {
					minL = len(esptoolBin)
				}
				for i := 0; i < minL; i++ {
					if goAppBin[i] != esptoolBin[i] {
						firstDiff = i
						break
					}
				}
				t.Fatalf("app.bin MISMATCH for %s: goLen=%d esptoolLen=%d firstDiff=0x%x", tc.chip, len(goAppBin), len(esptoolBin), firstDiff)
			}

			sum := sha256.Sum256(goMerged)
			gotSHA := hex.EncodeToString(sum[:])
			if len(goMerged) != tc.wantSize || gotSHA != tc.wantSHA {
				t.Fatalf("merged.bin GOLDEN MISMATCH for %s: size=%d(want %d) sha=%s(want %s)",
					tc.chip, len(goMerged), tc.wantSize, gotSHA, tc.wantSHA)
			}
			t.Logf("PURE-GO ELF2IMAGE+MERGE PASS [%s]: %dms | app.bin==esptool (100%% bit-exact) | merged.bin==PHASE2_GOLDEN (%s)",
				tc.chip, dt.Milliseconds(), gotSHA[:16])
		})
	}
}
