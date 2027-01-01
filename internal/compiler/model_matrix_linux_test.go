package compiler

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Run against a staged SDK after prepare-fastpath.sh esp32_models.
func TestESPModelMatrix(t *testing.T) {
	base := os.Getenv("ACBE_TEST_ESP_MODEL_BASE")
	if base == "" {
		t.Skip("requires staged ESP32 board profiles")
	}
	r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: t.TempDir(), Incremental: true, EnableFastPath: true, EnableSplitLink: true})
	if err != nil {
		t.Fatal(err)
	}
	defer r.WaitPendingMaterializations()
	for _, tc := range []struct {
		id, guard     string
		boot, appSize int
	}{
		{"esp32cam", "defined(BOARD_HAS_PSRAM) && defined(ARDUINO_PARTITION_huge_app)", 4096, 3145728},
		{"esp32wrover", "defined(BOARD_HAS_PSRAM) && defined(ARDUINO_PARTITION_default)", 4096, 1310720},
		{"esp32doit-devkit-v1", "defined(ARDUINO_ESP32_DEV) && defined(LED_BUILTIN)", 4096, 1310720},
		{"nodemcu-32s", "defined(ARDUINO_NODEMCU_32S)", 4096, 1310720},
		{"lolin32", "defined(ARDUINO_LOLIN32)", 4096, 1310720},
		{"XIAO_ESP32C3", "defined(ARDUINO_XIAO_ESP32C3)", 0, 1310720},
		{"XIAO_ESP32S3", "defined(ARDUINO_XIAO_ESP32S3) && defined(ARDUINO_PARTITION_default_8MB)", 0, 3342336},
		{"XIAO_ESP32C6", "defined(ARDUINO_XIAO_ESP32C6)", 0, 1310720},
	} {
		t.Run(tc.id, func(t *testing.T) {
			id := "esp32:esp32:" + tc.id
			spec, ok := boards.Lookup(id)
			if !ok || r.AllowsSplitLink(id) {
				t.Fatal("unregistered or using generic split-link image")
			}
			profile, err := loadFastPathProfile(base, spec)
			if err != nil {
				t.Fatal(err)
			}
			files := map[string]string{
				"sketch.ino": "#include \"Pulse.h\"\nvoid setup(){Serial.begin(115200);}\nvoid loop(){Serial.println(readPulse());delay(250);}\n",
				"Pulse.cpp": "#include <Arduino.h>\n#include <Wire.h>\n#include \"Pulse.h\"\n#if !(" + tc.guard + ")\n#error wrong target\n#endif\n" +
					"static_assert(__builtin_strcmp(ARDUINO_VARIANT, \"" + spec.VariantName + "\")==0, \"wrong variant\");\nint readPulse(){Wire.begin();return analogRead(SDA)+PULSE_BASE;}\n",
			}
			var prev []byte
			for _, value := range []int{13, 24} {
				files["Pulse.h"] = fmt.Sprintf("#pragma once\nint readPulse();\n#define PULSE_BASE %d\n", value)
				input, err := boards.ValidateAndNormalize(id, nil, "", files)
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.Compile(context.Background(), CompileInput{OwnerID: "model-matrix", JobID: "model-" + tc.id, Input: input})
				if err != nil || out == nil || !out.FastPath || out.SplitLink || out.FirmwareExt != ".merged.bin" || out.FQBN != id {
					if out != nil {
						t.Log(out.Logs)
					}
					t.Fatalf("expected model-specific fast compile: %v", err)
				}
				fw := out.FirmwareBytes
				if len(fw) <= 0x10000 || fw[tc.boot] != 0xe9 || fw[0x10000] != 0xe9 || bytes.Equal(prev, fw) {
					t.Fatal("missing bootloader, application or stale output")
				}
				found := false
				for i := 0x8000; i < 0x8c00; i += 32 {
					if binary.LittleEndian.Uint16(fw[i:]) == 0x50aa && fw[i+2] == 0 && binary.LittleEndian.Uint32(fw[i+4:]) == 0x10000 {
						found = int(binary.LittleEndian.Uint32(fw[i+8:])) == tc.appSize
					}
				}
				if !found || int(profile.FlashMaxBytes) != tc.appSize {
					t.Fatal("application limit does not match the board partition")
				}
				t.Logf("%s %d: %v, %d bytes", tc.id, value, out.CompileTime, len(fw))
				prev = fw
			}
		})
	}
}
