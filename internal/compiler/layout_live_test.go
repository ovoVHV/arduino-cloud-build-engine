package compiler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// Exercise the SDK's own default and huge_app layouts with the same valid
// executable. Changing only the selected scheme must reject the old bytes.
func TestSDKPartitionSwap(t *testing.T) {
	base := os.Getenv("ACBE_TEST_LAYOUT_SDK")
	if base == "" {
		t.Skip("requires staged ESP32 SDK")
	}
	r := &Runner{cfg: RunnerConfig{BaseDir: base}}
	input := func(scheme string) *boards.NormalizedInput {
		in, err := boards.ValidateAndNormalize("esp32:esp32:esp32s3", map[string]string{"FlashSize": "4M", "PartitionScheme": scheme}, "void setup(){} void loop(){}", nil)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	version := os.Getenv("ACBE_TEST_LAYOUT_CORE")
	image := bytes.Repeat([]byte{0xff}, 0x11000)
	for _, start := range []int{0, 0x10000} {
		clear(image[start : start+48])
		image[start], image[start+1], image[start+3], image[start+12] = 0xe9, 1, 0x20, 9
		image[start+28], image[start+47] = 4, 0xef
	}
	for _, pair := range [][2]string{{"default", "huge_app"}, {"huge_app", "default"}} {
		target := input(pair[0])
		raw, err := r.expectedPartitions(target, version)
		if err != nil {
			t.Fatal(err)
		}
		copy(image[0x8000:], raw)
		if digest, err := r.ValidateFirmware(target, version, image); err != nil || digest != fmt.Sprintf("%x", sha256.Sum256(raw)) {
			t.Fatalf("expected %s: %s %v", pair[0], digest, err)
		}
		if _, err := r.ValidateFirmware(input(pair[1]), version, image); err == nil {
			t.Fatalf("accepted %s as %s", pair[0], pair[1])
		}
	}
}

func TestSDKRetentionSketch(t *testing.T) {
	base := os.Getenv("ACBE_TEST_LAYOUT_SDK")
	if base == "" {
		t.Skip("requires staged ESP32 SDK")
	}
	src, err := os.ReadFile("../../docs/esp-retention/esp-retention.ino")
	if err != nil {
		t.Fatal(err)
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-retention-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: true, EnableFastPath: true, ManagedCache: true, Incremental: true,
		Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true}})
	if err != nil {
		t.Fatal(err)
	}
	defer r.WaitPendingMaterializations()
	var previous *CompileOutput
	for _, phase := range []string{"1", "2"} {
		code := bytes.Replace(src, []byte("#define PHASE 1"), []byte("#define PHASE "+phase), 1)
		in, err := boards.ValidateAndNormalize("esp32:esp32:esp32s3", map[string]string{"FlashSize": "4M", "PartitionScheme": "huge_app"}, string(code), nil)
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.Compile(context.Background(), CompileInput{OwnerID: "retention", JobID: "retention-" + phase, Input: in, CoreVersion: os.Getenv("ACBE_TEST_LAYOUT_CORE")})
		if err != nil {
			if out != nil {
				t.Log(out.Logs)
			}
			t.Fatal(err)
		}
		if out.PartitionSHA256 == "" || previous != nil && (previous.SHA256 == out.SHA256 || previous.PartitionSHA256 != out.PartitionSHA256) {
			t.Fatal("retention probe requires different applications and identical partition tables")
		}
		previous = out
	}
}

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
			for _, path := range []string{"cli", "standard", "warmup", "split"} {
				enableSplit := path == "warmup" || path == "split"
				r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: true, EnableFastPath: path != "cli", EnableSplitLink: enableSplit, ManagedCache: true, Incremental: true,
					Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true}})
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.Compile(context.Background(), CompileInput{OwnerID: "layout-regression", JobID: fmt.Sprintf("layout-%s-%s", tc.chip, path), Input: input})
				r.WaitPendingMaterializations()
				if err != nil || out == nil || out.FastPath != (path != "cli") || (path != "warmup" && out.SplitLink != enableSplit) {
					if out != nil {
						t.Logf("fast=%t split=%t logs=%s", out.FastPath, out.SplitLink, out.Logs)
					}
					t.Fatalf("path %s failed or unexpected fallback: %v", path, err)
				}
				image := out.FirmwareBytes
				if len(image) < 0x10018 || out.PartitionSHA256 != fmt.Sprintf("%x", sha256.Sum256(image[0x8000:0x8c00])) || (path != "cli" && !bytes.Equal(table, image[0x8000:0x8c00])) {
					t.Fatal("partition mismatch")
				}
				table = image[0x8000:0x8c00]
				if dir := os.Getenv("ACBE_TEST_LAYOUT_EXPORT"); dir != "" {
					if err := os.WriteFile(filepath.Join(dir, tc.scheme+"-"+path+".merged.bin"), image, 0600); err != nil {
						t.Fatal(err)
					}
				}
				t.Logf("%s %s fast=%t split=%t sha=%s elapsed=%s", path, input.FullFQBN, out.FastPath, out.SplitLink, out.SHA256, out.CompileTime)
			}
		})
	}
}
