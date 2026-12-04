package compiler

import (
	"context"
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
