package compiler

import (
	"bytes"
	"context"
	"fmt"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
	"os"
	"testing"
)

func TestPartitionParity(t *testing.T) {
	base := os.Getenv("ACBE_TEST_LAYOUT_SDK")
	if base == "" {
		t.Skip("requires staged ESP32 SDK")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-layout-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	for _, tc := range []struct{ chip, scheme, macro, size, cpu string }{
		{"esp32s3", "app3M_fat9M_16MB", "app3M_fat9M_16MB", "16M", "240"},
		{"esp32c3", "huge_app", "huge_app", "4M", "20"},
		{"esp32s3", "defaultffat", "default_ffat", "4M", "240"},
	} {
		t.Run(tc.scheme, func(t *testing.T) {
			guard := fmt.Sprintf("#include <Arduino.h>\n#if !defined(ARDUINO_PARTITION_%s) || defined(ARDUINO_PARTITION_default) || F_CPU != %s000000L\n#error incorrect target flags\n#endif\n", tc.macro, tc.cpu)
			opts := map[string]string{"PartitionScheme": tc.scheme, "FlashSize": tc.size, "CPUFreq": tc.cpu}
			if tc.size == "16M" {
				opts["PSRAM"] = "opi"
				opts["CDCOnBoot"] = "cdc"
			}
			input, err := boards.ValidateAndNormalize("esp32:esp32:"+tc.chip, opts, "", map[string]string{
				"sketch.ino": guard + "#include <Wire.h>\n#include \"Probe.h\"\nvoid setup(){Wire.begin();probe();} void loop(){}",
				"Probe.h":    "#pragma once\nvoid probe();\n", "Probe.cpp": guard + "void probe(){pinMode(2,OUTPUT);}\n",
			})
			if err != nil {
				t.Fatal(err)
			}
			var table []byte
			for i := 0; i < 3; i++ {
				r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: true, EnableFastPath: i != 0, EnableSplitLink: i == 2, ManagedCache: true, Incremental: true,
					Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true}})
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.Compile(context.Background(), CompileInput{OwnerID: "layout-regression", JobID: fmt.Sprintf("layout-%s-%d", tc.chip, i), Input: input})
				r.WaitPendingMaterializations()
				if err != nil || out == nil || out.FastPath != (i != 0) {
					if out != nil {
						t.Log(out.Logs)
					}
					t.Fatalf("path %d compile: %v", i, err)
				}
				image := out.FirmwareBytes
				if len(image) < 0x10018 || (i > 0 && !bytes.Equal(table, image[0x8000:0x8c00])) {
					t.Fatal("partition mismatch")
				}
				table = image[0x8000:0x8c00]
				t.Logf("%s fast=%t split=%t sha=%s elapsed=%s", input.FullFQBN, out.FastPath, out.SplitLink, out.SHA256, out.CompileTime)
			}
		})
	}
}
