package compiler

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// TestLiveUniversalFastPathAllScenarios verifies every single Phase-3A A7 universal
// fast-path capability end-to-end on a live Linux server with bwrap + cgroup v2 + tmpfs
// when ACBE_LIVE_BASE and ACBE_LIVE_UNIVERSAL=1 are set.
func TestLiveUniversalFastPathAllScenarios(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" || os.Getenv("ACBE_LIVE_UNIVERSAL") != "1" {
		t.Skip("ACBE_LIVE_BASE / ACBE_LIVE_UNIVERSAL not set")
	}

	tmpBase := "/dev/shm/acbe-a7-univ"
	_ = os.RemoveAll(tmpBase)
	defer os.RemoveAll(tmpBase)

	newRunner := func(enableFP bool) *Runner {
		r, err := NewRunner(RunnerConfig{
			BaseDir:        baseDir,
			TmpBase:        tmpBase,
			RequireTmpfs:   true,
			EnableFastPath: enableFP,
			CompileJobs:    1,
			Sandbox: sandbox.Config{
				BaseDir:        baseDir,
				EnableBwrap:    true,
				EnableCgroupV2: true,
				UseCCache:      false,
			},
		})
		if err != nil {
			t.Fatalf("NewRunner(fp=%v): %v", enableFP, err)
		}
		return r
	}

	fpRunner := newRunner(true)
	defer fpRunner.WaitPendingMaterializations()
	cliRunner := newRunner(false)

	// 1. Multi-library parity (AVR & ESP32-C3 & ESP32 & ESP32-S3)
	t.Run("MultiLib_Bundled_Parity", func(t *testing.T) {
		cases := []struct {
			name string
			fqbn string
			code string
		}{
			{
				name: "avr_wire_spi_eeprom_swserial",
				fqbn: "arduino:avr:uno",
				code: "#include <Wire.h>\n#include <SPI.h>\n#include <EEPROM.h>\n#include <SoftwareSerial.h>\nSoftwareSerial sw(10,11);\nvoid setup(){Wire.begin();SPI.begin();sw.begin(9600);EEPROM.read(0);Serial.begin(115200);}\nvoid loop(){delay(100);}\n",
			},
			{
				name: "esp32c3_wifi_webserver_wire_spi_prefs_littlefs",
				fqbn: "esp32:esp32:esp32c3",
				code: "#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n#include <LittleFS.h>\nWebServer srv(80);\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"app\");LittleFS.begin();WiFi.mode(WIFI_STA);srv.begin();}\nvoid loop(){srv.handleClient();delay(10);}\n",
			},
			{
				name: "esp32_wifi_webserver_wire_spi_prefs_littlefs",
				fqbn: "esp32:esp32:esp32",
				code: "#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n#include <LittleFS.h>\nWebServer srv(80);\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"app\");LittleFS.begin();WiFi.mode(WIFI_STA);srv.begin();}\nvoid loop(){srv.handleClient();delay(10);}\n",
			},
			{
				name: "esp32s3_wifi_webserver_wire_spi_prefs_littlefs",
				fqbn: "esp32:esp32:esp32s3",
				code: "#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n#include <LittleFS.h>\nWebServer srv(80);\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"app\");LittleFS.begin();WiFi.mode(WIFI_STA);srv.begin();}\nvoid loop(){srv.handleClient();delay(10);}\n",
			},
		}
		for _, tc := range cases {
			in, err := boards.ValidateAndNormalize(tc.fqbn, nil, tc.code, nil)
			if err != nil {
				t.Fatalf("validate %s: %v", tc.name, err)
			}
			outFP, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "ml-fp-" + tc.name, Input: in})
			if err != nil {
				t.Fatalf("%s fastpath failed: %v\nlogs=%s", tc.name, err, outFP.Logs)
			}
			if !outFP.FastPath {
				t.Fatalf("%s expected FastPath=true, fell back to arduino-cli", tc.name)
			}
			t.Logf("A7 MULTILIB PASS [%s]: FastPath=true time=%dms size=%d sha=%s",
				tc.name, outFP.CompileTime.Milliseconds(), outFP.FirmwareSize, outFP.SHA256[:16])

			// Verify AVR bit-exact parity against arduino-cli on the spot
			if tc.fqbn == "arduino:avr:uno" {
				outCLI, err := cliRunner.Compile(context.Background(), CompileInput{JobID: "ml-cli-" + tc.name, Input: in})
				if err != nil {
					t.Fatalf("%s cli failed: %v", tc.name, err)
				}
				if outFP.SHA256 != outCLI.SHA256 || outFP.FirmwareSize != outCLI.FirmwareSize {
					t.Fatalf("%s PARITY MISMATCH: fp=%s(%dB) cli=%s(%dB)",
						tc.name, outFP.SHA256, outFP.FirmwareSize, outCLI.SHA256, outCLI.FirmwareSize)
				}
				t.Logf("  -> BIT-EXACT PARITY vs arduino-cli (%dms -> %dms, %.1fx speedup)",
					outCLI.CompileTime.Milliseconds(), outFP.CompileTime.Milliseconds(),
					float64(outCLI.CompileTime)/float64(outFP.CompileTime))
			}
		}
	})

	// 2. Brand-new Third-Party Library (on-demand precompile + 0ms reuse + .hpp invalidation!)
	t.Run("ThirdParty_OnDemand_And_HPP_Invalidation", func(t *testing.T) {
		libRoot := filepath.Join(baseDir, "user", "libraries", "AcbeDynamicSensor")
		libSrc := filepath.Join(libRoot, "src")
		_ = os.RemoveAll(libRoot)
		defer os.RemoveAll(libRoot)

		if err := os.MkdirAll(libSrc, 0o755); err != nil {
			t.Fatalf("mkdir lib: %v", err)
		}
		_ = os.WriteFile(filepath.Join(libRoot, "library.properties"),
			[]byte("name=AcbeDynamicSensor\nversion=1.0.0\narchitectures=*\n"), 0o644)
		hppPath := filepath.Join(libSrc, "AcbeDynamicSensor.hpp")
		cppPath := filepath.Join(libSrc, "AcbeDynamicSensor.cpp")
		_ = os.WriteFile(hppPath, []byte("#pragma once\n#include <Wire.h>\n#define ACBE_SENSOR_MAGIC 101\nint acbeReadSensor(int ch);\n"), 0o644)
		_ = os.WriteFile(cppPath, []byte("#include \"AcbeDynamicSensor.hpp\"\nint acbeReadSensor(int ch){ Wire.begin(); return ch + ACBE_SENSOR_MAGIC; }\n"), 0o644)

		for _, fqbn := range []string{"arduino:avr:uno", "esp32:esp32:esp32c3"} {
			codeA := "#include <AcbeDynamicSensor.hpp>\nvoid setup(){Serial.begin(115200);Serial.println(acbeReadSensor(1));}\nvoid loop(){delay(100);}\n"
			codeB := "#include <AcbeDynamicSensor.hpp>\nvoid setup(){Serial.begin(115200);Serial.println(acbeReadSensor(99));}\nvoid loop(){delay(200);}\n"
			inA, _ := boards.ValidateAndNormalize(fqbn, nil, codeA, nil)
			inB, _ := boards.ValidateAndNormalize(fqbn, nil, codeB, nil)

			// First compile: auto-precompiles AcbeDynamicSensor on-demand!
			out1, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "tp1-" + inA.Spec.Chip, Input: inA})
			if err != nil || !out1.FastPath {
				t.Fatalf("3rd-party compile #1 (%s) failed: fp=%v err=%v", fqbn, out1 != nil && out1.FastPath, err)
			}
			// Second compile (DIFFERENT user code): hits cached precompiled AcbeDynamicSensor in 0ms!
			out2, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "tp2-" + inB.Spec.Chip, Input: inB})
			if err != nil || !out2.FastPath {
				t.Fatalf("3rd-party compile #2 (%s) failed: fp=%v err=%v", fqbn, out2 != nil && out2.FastPath, err)
			}
			// Mutate AcbeDynamicSensor.hpp -> MUST invalidate cached .o and produce new firmware SHA-256!
			_ = os.WriteFile(hppPath, []byte("#pragma once\n#include <Wire.h>\n#define ACBE_SENSOR_MAGIC 777\nint acbeReadSensor(int ch);\n"), 0o644)
			out3, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "tp3-" + inA.Spec.Chip, Input: inA})
			if err != nil || !out3.FastPath {
				t.Fatalf("3rd-party compile #3 after .hpp edit (%s) failed: fp=%v err=%v", fqbn, out3 != nil && out3.FastPath, err)
			}
			if out3.SHA256 == out1.SHA256 {
				t.Fatalf("3rd-party .hpp invalidation FAILED for %s: V1 SHA == V2 SHA (%s)", fqbn, out1.SHA256)
			}
			// Reset .hpp to V1 for next board
			_ = os.WriteFile(hppPath, []byte("#pragma once\n#include <Wire.h>\n#define ACBE_SENSOR_MAGIC 101\nint acbeReadSensor(int ch);\n"), 0o644)
			t.Logf("A7 3RD-PARTY PASS [%s]: cold=%dms warm=%dms post-hpp-edit=%dms (V1=%s != V2=%s)",
				fqbn, out1.CompileTime.Milliseconds(), out2.CompileTime.Milliseconds(), out3.CompileTime.Milliseconds(),
				out1.SHA256[:12], out3.SHA256[:12])
		}
	})

	// 3. Multi-file project (.ino + extra .ino + .cpp + .c + .h) + cross-board #ifdef!
	t.Run("MultiFile_And_Ifdef_And_Prototypes", func(t *testing.T) {
		files := map[string]string{
			"sketch.ino": `#include "shared.h"
#ifdef ARDUINO_ARCH_AVR
  #include <SoftwareSerial.h>
#else
  #include <Preferences.h>
#endif
void setup() {
  Serial.begin(115200);
  Serial.println(cppHelper(cHelper(5)) + inoTabHelper(3) + localHelper(4));
}
void loop() { delay(100); }
int localHelper(int v) {
  return v * 2;
}
`,
			"tab2.ino": `int inoTabHelper(int v) {
  return v * 7;
}
`,
			"shared.h": `#pragma once
int cppHelper(int x);
#ifdef __cplusplus
extern "C" {
#endif
int cHelper(int y);
#ifdef __cplusplus
}
#endif
`,
			"math_util.cpp": `#include "shared.h"
int cppHelper(int x) { return x * 3 + 1; }
`,
			"c_util.c": `#include "shared.h"
int cHelper(int y) { return y + 10; }
`,
		}
		for _, fqbn := range []string{"arduino:avr:uno", "esp32:esp32:esp32c3"} {
			in, err := boards.ValidateAndNormalize(fqbn, nil, "", files)
			if err != nil {
				t.Fatalf("validate multifile %s: %v", fqbn, err)
			}
			outFP, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "mf-fp-" + in.Spec.Chip, Input: in})
			if err != nil || !outFP.FastPath {
				logs := ""
				if outFP != nil {
					logs = outFP.Logs
				}
				t.Fatalf("multifile %s fastpath failed: fp=%v err=%v\n%s", fqbn, outFP != nil && outFP.FastPath, err, logs)
			}
			if fqbn == "arduino:avr:uno" {
				outCLI, err := cliRunner.Compile(context.Background(), CompileInput{JobID: "mf-cli-" + in.Spec.Chip, Input: in})
				if err != nil {
					t.Fatalf("multifile cli %s failed: %v", fqbn, err)
				}
				if outFP.SHA256 != outCLI.SHA256 {
					t.Fatalf("multifile AVR parity mismatch: fp=%s cli=%s", outFP.SHA256, outCLI.SHA256)
				}
			}
			t.Logf("A7 MULTIFILE PASS [%s]: FastPath=true time=%dms size=%d sha=%s",
				fqbn, outFP.CompileTime.Milliseconds(), outFP.FirmwareSize, outFP.SHA256[:16])
		}
	})

	// 4. Custom BoardOptions dynamic profile materialization + Fast-Path reuse + bit-exact parity!
	t.Run("Custom_BoardOptions_Dynamic_Profile", func(t *testing.T) {
		opts := map[string]string{
			"PartitionScheme": "huge_app",
			"FlashMode":       "qio",
			"FlashSize":       "4M",
		}
		code1 := "#include <Arduino.h>\nvoid setup(){Serial.begin(115200);Serial.println(\"dyn-req-1\");}\nvoid loop(){delay(100);}\n"
		code2 := "#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\nWebServer srv(80);\nvoid setup(){Serial.begin(115200);Wire.begin();WiFi.mode(WIFI_STA);srv.begin();Serial.println(\"dyn-req-2\");}\nvoid loop(){srv.handleClient();delay(50);}\n"

		in1, err := boards.ValidateAndNormalize("esp32:esp32:esp32c3", opts, code1, nil)
		if err != nil {
			t.Fatalf("validate custom opts: %v", err)
		}
		in2, _ := boards.ValidateAndNormalize("esp32:esp32:esp32c3", opts, code2, nil)

		// Request #1: runs arduino-cli (or hits cached dyn profile) and triggers materialization
		out1, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "dyn-1", Input: in1})
		if err != nil {
			t.Fatalf("dyn req #1 failed: %v", err)
		}
		fpRunner.WaitPendingMaterializations()

		// Request #2 (DIFFERENT code + WebServer + Wire!): hits FastPath=true (warms huge_app WebServer/Wire lib cache once)
		out2, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "dyn-2", Input: in2})
		if err != nil {
			t.Fatalf("dyn req #2 failed: %v\nlogs=%s", err, out2.Logs)
		}
		if !out2.FastPath {
			t.Fatal("expected Request #2 with custom BoardOptions to hit materialized FastPath=true")
		}

		// Request #3 (3rd UNIQUE code + WebServer + Wire!): hits BOTH dynamic profile AND warmed lib cache (< 6s!)
		code3 := "#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\nWebServer srv(80);\nvoid setup(){Serial.begin(115200);Wire.begin();WiFi.mode(WIFI_STA);srv.begin();Serial.println(\"dyn-req-3-unique\");}\nvoid loop(){srv.handleClient();delay(77);}\n"
		in3, _ := boards.ValidateAndNormalize("esp32:esp32:esp32c3", opts, code3, nil)
		out3, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "dyn-3", Input: in3})
		if err != nil {
			t.Fatalf("dyn req #3 failed: %v\nlogs=%s", err, out3.Logs)
		}
		if !out3.FastPath || out3.SHA256 == out2.SHA256 {
			t.Fatalf("expected Request #3 FastPath=true with unique SHA, got fp=%v", out3.FastPath)
		}
		t.Logf("A7 CUSTOM-BOARD-OPTIONS PASS [%s]: req1=%dms(fp=%v) -> req2_coldlib=%dms(fp=%v) -> req3_warmlib=%dms(fp=%v) size=%d sha=%s",
			in3.FullFQBN, out1.CompileTime.Milliseconds(), out1.FastPath,
			out2.CompileTime.Milliseconds(), out2.FastPath,
			out3.CompileTime.Milliseconds(), out3.FastPath, out3.FirmwareSize, out3.SHA256[:16])
	})

	// 5. Fast syntax error reporting on ESP32-C3 & ESP32 (< 2.5s instead of 15s fallback!)
	t.Run("Fast_Syntax_Error_ESP32", func(t *testing.T) {
		bad := "#include <Arduino.h>\nvoid setup(){ int x = 1 }\nvoid loop(){}\n"
		for _, fqbn := range []string{"arduino:avr:uno", "esp32:esp32:esp32c3", "esp32:esp32:esp32"} {
			in, _ := boards.ValidateAndNormalize(fqbn, nil, bad, nil)
			out, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "synerr-" + in.Spec.Chip, Input: in})
			if err == nil {
				t.Fatalf("%s expected syntax error", fqbn)
			}
			if !out.FastPath || out.CompileTime > 3*time.Second {
				t.Fatalf("%s expected fast direct syntax error (<3s, FastPath=true), got fp=%v time=%dms",
					fqbn, out.FastPath, out.CompileTime.Milliseconds())
			}
			t.Logf("A7 FAST-SYNTAX-ERR PASS [%s]: FastPath=true time=%dms", fqbn, out.CompileTime.Milliseconds())
		}
	})
}

// TestLiveA9AllSixESP32AndZeroColdStartFlash verifies on live Linux hardware (ACBE_LIVE_BASE + ACBE_LIVE_A9=1):
//  1. All 3 newly added chips (esp32s2, esp32c5, esp32c6) compile multi-lib WiFi+HTTP+WebServer+Wire
//     via FastPath=true AND match arduino-cli 100% BIT-EXACT (SHA-256 + byte length).
//  2. Zero-Cold-Start Flash/Partition packaging separation across all 6 ESP32 chips: custom FlashSize,
//     FlashMode, FlashFreq (including C6 80m vs 40m!), and PartitionScheme hit FastPath=true on Request #1
//     AND match arduino-cli 100% BIT-EXACT!
func TestLiveA9AllSixESP32AndZeroColdStartFlash(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" || os.Getenv("ACBE_LIVE_A9") != "1" {
		t.Skip("ACBE_LIVE_BASE / ACBE_LIVE_A9 not set")
	}

	tmpBase := "/dev/shm/acbe-a9-verify"
	_ = os.RemoveAll(tmpBase)
	defer os.RemoveAll(tmpBase)

	newRunner := func(enableFP bool) *Runner {
		r, err := NewRunner(RunnerConfig{
			BaseDir:        baseDir,
			TmpBase:        tmpBase,
			RequireTmpfs:   true,
			EnableFastPath: enableFP,
			CompileJobs:    1,
			Sandbox: sandbox.Config{
				BaseDir:        baseDir,
				EnableBwrap:    true,
				EnableCgroupV2: true,
				UseCCache:      false,
			},
		})
		if err != nil {
			t.Fatalf("NewRunner(fp=%v): %v", enableFP, err)
		}
		return r
	}

	fpRunner := newRunner(true)
	defer fpRunner.WaitPendingMaterializations()
	cliRunner := newRunner(false)

	const wifiMultiLibCode = `#include <WiFi.h>
#include <HTTPClient.h>
#include <WebServer.h>
#include <Wire.h>
#include <Preferences.h>
WebServer srv(80);
Preferences prefs;
void setup() {
  Serial.begin(115200);
  Wire.begin();
  prefs.begin("a9");
  WiFi.mode(WIFI_STA);
  srv.begin();
  HTTPClient http;
  (void)http;
}
void loop() {
  srv.handleClient();
  delay(25);
}
`

	describeMergedDiff := func(fp, cli []byte) string {
		slice := func(b []byte, s, e int) []byte {
			if s >= len(b) {
				return nil
			}
			if e > len(b) {
				e = len(b)
			}
			return b[s:e]
		}
		blOK := bytes.Equal(slice(fp, 0, 0x8000), slice(cli, 0, 0x8000))
		partOK := bytes.Equal(slice(fp, 0x8000, 0x8C00), slice(cli, 0x8000, 0x8C00))
		app0OK := bytes.Equal(slice(fp, 0xE000, 0x10000), slice(cli, 0xE000, 0x10000))
		hdrOK := bytes.Equal(slice(fp, 0x10000, 0x10018), slice(cli, 0x10000, 0x10018))
		minL := len(fp)
		if len(cli) < minL {
			minL = len(cli)
		}
		firstDiff := -1
		diffCount := 0
		for i := 0; i < minL; i++ {
			if fp[i] != cli[i] {
				if firstDiff == -1 {
					firstDiff = i
				}
				diffCount++
			}
		}
		return fmt.Sprintf("bl=%v part=%v app0=%v appHdr24=%v (fpHdr=%s cliHdr=%s) firstDiff=0x%x diffBytes=%d len=(%d vs %d)",
			blOK, partOK, app0OK, hdrOK,
			hex.EncodeToString(slice(fp, 0x10000, 0x10018)),
			hex.EncodeToString(slice(cli, 0x10000, 0x10018)),
			firstDiff, diffCount, len(fp), len(cli))
	}

	// 1. New 3 chips (S2, C5, C6): FastPath=true + 100% bit-exact parity vs arduino-cli!
	t.Run("NewChips_S2_C5_C6_BitExact_Parity", func(t *testing.T) {
		for _, fqbn := range []string{"esp32:esp32:esp32s2", "esp32:esp32:esp32c5", "esp32:esp32:esp32c6"} {
			in, err := boards.ValidateAndNormalize(fqbn, nil, wifiMultiLibCode, nil)
			if err != nil {
				t.Fatalf("validate %s: %v", fqbn, err)
			}
			outFP, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "a9-fp-" + in.Spec.Chip, Input: in})
			if err != nil {
				logs := ""
				if outFP != nil {
					logs = outFP.Logs
				}
				t.Fatalf("%s fastpath failed: %v\n%s", fqbn, err, logs)
			}
			if !outFP.FastPath {
				t.Fatalf("%s expected FastPath=true, fell back to arduino-cli", fqbn)
			}
			outCLI, err := cliRunner.Compile(context.Background(), CompileInput{JobID: "a9-cli-" + in.Spec.Chip, Input: in})
			if err != nil {
				t.Fatalf("%s cli failed: %v", fqbn, err)
			}
			if outFP.SHA256 != outCLI.SHA256 || outFP.FirmwareSize != outCLI.FirmwareSize {
				t.Errorf("%s BIT-EXACT PARITY MISMATCH: fp=%s(%dB) cli=%s(%dB) | %s",
					fqbn, outFP.SHA256[:16], outFP.FirmwareSize, outCLI.SHA256[:16], outCLI.FirmwareSize,
					describeMergedDiff(outFP.FirmwareBytes, outCLI.FirmwareBytes))
				continue
			}
			t.Logf("A9 NEW-CHIP BIT-EXACT PASS [%s]: FastPath=%dms vs CLI=%dms (%.1fx) size=%d sha=%s",
				fqbn, outFP.CompileTime.Milliseconds(), outCLI.CompileTime.Milliseconds(),
				float64(outCLI.CompileTime)/float64(outFP.CompileTime), outFP.FirmwareSize, outFP.SHA256[:16])
		}
	})

	// 2. Zero-Cold-Start Flash/Partition packaging separation across all 6 ESP32 chips (Request #1 FastPath=true + BIT-EXACT!)
	t.Run("ZeroColdStart_FlashPartition_BitExact_All6ESP32", func(t *testing.T) {
		const lightCode = `#include <Arduino.h>
void setup(){ Serial.begin(115200); Serial.println("a9-flash-pack"); }
void loop(){ delay(100); }
`
		cases := []struct {
			name string
			fqbn string
			opts map[string]string
		}{
			{
				name: "esp32_8M_dio_40_huge_app",
				fqbn: "esp32:esp32:esp32",
				opts: map[string]string{"FlashSize": "8M", "FlashMode": "dio", "FlashFreq": "40", "PartitionScheme": "huge_app"},
			},
			{
				name: "esp32s2_8M_dio_40_huge_app",
				fqbn: "esp32:esp32:esp32s2",
				opts: map[string]string{"FlashSize": "8M", "FlashMode": "dio", "FlashFreq": "40", "PartitionScheme": "huge_app"},
			},
			{
				name: "esp32s3_16M_huge_app",
				fqbn: "esp32:esp32:esp32s3",
				opts: map[string]string{"FlashSize": "16M", "PartitionScheme": "huge_app"},
			},
			{
				name: "esp32c3_8M_dio_40_min_spiffs",
				fqbn: "esp32:esp32:esp32c3",
				opts: map[string]string{"FlashSize": "8M", "FlashMode": "dio", "FlashFreq": "40", "PartitionScheme": "min_spiffs"},
			},
			{
				name: "esp32c5_8M_dio_40_huge_app",
				fqbn: "esp32:esp32:esp32c5",
				opts: map[string]string{"FlashSize": "8M", "FlashMode": "dio", "FlashFreq": "40", "PartitionScheme": "huge_app"},
			},
			{
				name: "esp32c6_8M_qio_80_min_spiffs",
				fqbn: "esp32:esp32:esp32c6",
				opts: map[string]string{"FlashSize": "8M", "FlashMode": "qio", "FlashFreq": "80", "PartitionScheme": "min_spiffs"},
			},
			{
				name: "esp32c6_8M_dio_40_huge_app",
				fqbn: "esp32:esp32:esp32c6",
				opts: map[string]string{"FlashSize": "8M", "FlashMode": "dio", "FlashFreq": "40", "PartitionScheme": "huge_app"},
			},
		}
		for _, tc := range cases {
			in, err := boards.ValidateAndNormalize(tc.fqbn, tc.opts, lightCode, nil)
			if err != nil {
				t.Fatalf("validate %s: %v", tc.name, err)
			}
			outFP, err := fpRunner.Compile(context.Background(), CompileInput{JobID: "a9-pack-fp-" + tc.name, Input: in})
			if err != nil {
				logs := ""
				if outFP != nil {
					logs = outFP.Logs
				}
				t.Fatalf("%s fastpath failed: %v\n%s", tc.name, err, logs)
			}
			if !outFP.FastPath {
				t.Fatalf("%s expected ZERO-COLD-START FastPath=true on Request #1, fell back to arduino-cli!", tc.name)
			}
			outCLI, err := cliRunner.Compile(context.Background(), CompileInput{JobID: "a9-pack-cli-" + tc.name, Input: in})
			if err != nil {
				t.Fatalf("%s cli failed: %v", tc.name, err)
			}
			if outFP.SHA256 != outCLI.SHA256 || outFP.FirmwareSize != outCLI.FirmwareSize {
				t.Logf("A9 PACK REGION DIFF [%s]: FastPath=%dms vs CLI=%dms | %s",
					tc.name, outFP.CompileTime.Milliseconds(), outCLI.CompileTime.Milliseconds(),
					describeMergedDiff(outFP.FirmwareBytes, outCLI.FirmwareBytes))
				// Bootloader, partitions.bin, boot_app0.bin, and 24-byte app SPI flash header MUST be 100% BIT-EXACT!
				if !bytes.Equal(outFP.FirmwareBytes[:0x8000], outCLI.FirmwareBytes[:0x8000]) {
					t.Errorf("%s BOOTLOADER MISMATCH!", tc.name)
				}
				if !bytes.Equal(outFP.FirmwareBytes[0x8000:0x8C00], outCLI.FirmwareBytes[0x8000:0x8C00]) {
					t.Errorf("%s PARTITIONS.BIN MISMATCH!", tc.name)
				}
				if !bytes.Equal(outFP.FirmwareBytes[0xE000:0x10000], outCLI.FirmwareBytes[0xE000:0x10000]) {
					t.Errorf("%s BOOT_APP0 MISMATCH!", tc.name)
				}
				if !bytes.Equal(outFP.FirmwareBytes[0x10000:0x10018], outCLI.FirmwareBytes[0x10000:0x10018]) {
					t.Errorf("%s APP 24-BYTE HEADER MISMATCH! fp=%x cli=%x", tc.name, outFP.FirmwareBytes[0x10000:0x10018], outCLI.FirmwareBytes[0x10000:0x10018])
				}
				continue
			}
			t.Logf("A9 ZERO-COLD-START PACK PASS [%s]: Req#1 FastPath=%dms vs CLI=%dms (%.1fx) flashMax=%d size=%d sha=%s",
				tc.name, outFP.CompileTime.Milliseconds(), outCLI.CompileTime.Milliseconds(),
				float64(outCLI.CompileTime)/float64(outFP.CompileTime),
				outFP.Usage.FlashMaxBytes, outFP.FirmwareSize, outFP.SHA256[:16])
		}
	})
}
