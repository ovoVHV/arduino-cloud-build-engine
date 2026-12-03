package bom

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func writeMockFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", full, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", full, err)
	}
	return full
}

func buildMockESP32BaseDir(t *testing.T) string {
	t.Helper()
	base := t.TempDir()

	// Core tools & binaries
	writeMockFile(t, base, "bin/arduino-cli", "fake-cli-binary-1.6.0")
	writeMockFile(t, base, "bin/cached-bootloader.sh", "#!/bin/sh\necho bl\n")

	// Platform configs, core sources, PCH, variants, tools
	plat := "data/packages/esp32/hardware/esp32/4.0.0"
	writeMockFile(t, base, plat+"/boards.txt", "esp32.name=ESP32 Dev Module\n")
	writeMockFile(t, base, plat+"/platform.txt", "name=ESP32\n")
	writeMockFile(t, base, plat+"/platform.local.txt", "compiler.cpp.extra_flags=-ftemplate-depth=128\n")
	writeMockFile(t, base, plat+"/cores/esp32/Arduino.h", "#pragma once\nvoid setup(); void loop();\n")
	writeMockFile(t, base, plat+"/cores/esp32/Arduino.h.gch/esp32.gch", "fake-pch-bytes")
	writeMockFile(t, base, plat+"/variants/esp32/pins_arduino.h", "#define LED_BUILTIN 2\n")
	writeMockFile(t, base, plat+"/tools/gen_esp32part.py", "# partition generator\n")
	writeMockFile(t, base, plat+"/tools/configure_link_libs.sh", "#!/bin/sh\n")
	writeMockFile(t, base, plat+"/tools/partitions/boot_app0.bin", "boot_app0_bytes")
	writeMockFile(t, base, plat+"/tools/partitions/default.csv", "nvs,data,nvs,0x9000,0x5000\n")

	// Core library (WiFi)
	writeMockFile(t, base, plat+"/libraries/WiFi/library.properties", "name=WiFi\nversion=4.0.0\nprecompiled=full\n")
	writeMockFile(t, base, plat+"/libraries/WiFi/src/WiFi.h", "#pragma once\nclass WiFiClass{};\n")
	writeMockFile(t, base, plat+"/libraries/WiFi/src/esp32/libWiFi.a", "wifi-archive-bytes")

	// User third-party library (ArduinoJson) — critical test target!
	writeMockFile(t, base, "user/libraries/ArduinoJson/library.properties", "name=ArduinoJson\nversion=7.2.0\n")
	writeMockFile(t, base, "user/libraries/ArduinoJson/src/ArduinoJson.hpp", "#define ARDUINOJSON_INTERNAL_VER 1\n")

	// SDK flags, ld scripts, archives, bootloaders
	sdk := "data/packages/esp32/tools/esp32-libs/4.0.0"
	writeMockFile(t, base, sdk+"/sdkconfig", "CONFIG_IDF_TARGET_ESP32=y\n")
	writeMockFile(t, base, sdk+"/flags/cpp_flags", "-Os\n")
	writeMockFile(t, base, sdk+"/flags/ld_flags_nocref", "-Wl,--gc-sections\n")
	writeMockFile(t, base, sdk+"/ld/memory.ld", "MEMORY { iram : org = 0x40080000, len = 0x20000 }\n")
	writeMockFile(t, base, sdk+"/lib/liblwip.a", "lwip-stripped-archive")
	writeMockFile(t, base, sdk+"/bin/bootloader_qio_80m.elf", "elf-bootloader")

	// Compiler, linker, esptool, precompiled core & bootloader
	writeMockFile(t, base, "data/packages/esp32/tools/esp-x32/2512/bin/xtensa-esp32-elf-g++", "g++-bin")
	writeMockFile(t, base, "data/packages/esp32/tools/esp-x32/2512/bin/xtensa-esp32-elf-ld", "ld-bin")
	writeMockFile(t, base, "data/packages/esp32/tools/esptool_py/5.3.1/esptool", "esptool-bin")
	writeMockFile(t, base, "precompiled-cores/cores/esp32_esp32_esp32_e660e0a3/core.a", "precompiled-core-a")
	writeMockFile(t, base, "precompiled-cores/bootloaders/esp32_dio_80m_4MB_qio_80m.bin", "cached-bl-bin")

	return base
}

func TestThirdPartyHPPModificationInvalidatesBuildHash(t *testing.T) {
	base := buildMockESP32BaseDir(t)
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	in, err := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"#include <ArduinoJson.hpp>\nvoid setup(){}\nvoid loop(){}\n", nil)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}

	opts := CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}
	env1, err := CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment #1 failed: %v", err)
	}
	bm1, err := ComputeBuildManifest(env1, in)
	if err != nil {
		t.Fatalf("ComputeBuildManifest #1 failed: %v", err)
	}

	// Verify Schema v3 fields are populated with per-file SHA256
	if bm1.SchemaVersion != 3 {
		t.Fatalf("schema_version=%d, want 3", bm1.SchemaVersion)
	}
	if len(bm1.LinkerScripts) == 0 || len(bm1.Variants) == 0 || len(bm1.PrecompiledHeaders) == 0 || len(bm1.Libraries) < 2 {
		t.Fatalf("incomplete manifest sections: ld=%d var=%d pch=%d libs=%d",
			len(bm1.LinkerScripts), len(bm1.Variants), len(bm1.PrecompiledHeaders), len(bm1.Libraries))
	}

	// CRITICAL REVIEW TEST: Mutate ONLY ArduinoJson.hpp while keeping library.properties 100% untouched!
	writeMockFile(t, base, "user/libraries/ArduinoJson/src/ArduinoJson.hpp", "#define ARDUINOJSON_INTERNAL_VER 2\n")

	env2, err := CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment #2 failed: %v", err)
	}
	bm2, err := ComputeBuildManifest(env2, in)
	if err != nil {
		t.Fatalf("ComputeBuildManifest #2 failed: %v", err)
	}

	if env1.EnvironmentDigest == env2.EnvironmentDigest {
		t.Fatal("FAIL: editing third-party ArduinoJson.hpp did NOT change environment_digest!")
	}
	if bm1.BuildHash == bm2.BuildHash {
		t.Fatal("FAIL: editing third-party ArduinoJson.hpp did NOT change build_hash!")
	}
	// Verify ArduinoJson.hpp relative path appears in audited libraries list
	foundHPP := false
	for _, lib := range bm2.Libraries {
		if lib.Name == "ArduinoJson" && lib.Scope == "user" {
			for _, f := range lib.Files {
				if strings.HasSuffix(f.Path, "ArduinoJson.hpp") && len(f.SHA256) == 64 {
					foundHPP = true
				}
			}
		}
	}
	if !foundHPP {
		t.Fatal("expected user/libraries/ArduinoJson/src/ArduinoJson.hpp in audited Libraries manifest")
	}
}

func TestFailClosedOnMissingRequiredFiles(t *testing.T) {
	spec, _ := boards.Lookup("esp32:esp32:esp32")

	cases := []struct {
		name       string
		removePath string
	}{
		{"missing platform.txt", "data/packages/esp32/hardware/esp32/4.0.0/platform.txt"},
		{"missing linker script memory.ld", "data/packages/esp32/tools/esp32-libs/4.0.0/ld/memory.ld"},
		{"missing variant pins_arduino.h", "data/packages/esp32/hardware/esp32/4.0.0/variants/esp32/pins_arduino.h"},
		{"missing esptool binary", "data/packages/esp32/tools/esptool_py/5.3.1/esptool"},
		{"missing sdkconfig", "data/packages/esp32/tools/esp32-libs/4.0.0/sdkconfig"},
		{"missing precompiled core.a when required", "precompiled-cores/cores/esp32_esp32_esp32_e660e0a3/core.a"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := buildMockESP32BaseDir(t)
			if err := os.Remove(filepath.Join(base, filepath.FromSlash(tc.removePath))); err != nil {
				t.Fatalf("remove %s: %v", tc.removePath, err)
			}
			env, err := CollectEnvironment(CollectorOptions{
				BaseDir:                base,
				RequirePrecompiledCore: true,
				SkipVersionExec:        true,
			}, spec)
			if err == nil || env != nil {
				t.Fatalf("FAIL-CLOSED VIOLATION (%s): expected error and nil manifest, got err=%v env=%v", tc.name, err, env)
			}
		})
	}
}

func TestStoreAndHTTPGetBoM(t *testing.T) {
	base := buildMockESP32BaseDir(t)
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	env, err := CollectEnvironment(CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}, spec)
	if err != nil {
		t.Fatalf("collect: %v", err)
	}
	in, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil, "void setup(){} void loop(){}", nil)
	bm, err := ComputeBuildManifest(env, in)
	if err != nil {
		t.Fatalf("compute build manifest: %v", err)
	}

	store, err := NewStore(filepath.Join(t.TempDir(), "bom"))
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	if err := store.SaveEnvironment(env); err != nil {
		t.Fatalf("save env: %v", err)
	}
	if err := store.SaveBuild(bm); err != nil {
		t.Fatalf("save build: %v", err)
	}

	// Query by build_hash via GET /v1/bom/{digest}
	req := httptest.NewRequest(http.MethodGet, "/v1/bom/"+bm.BuildHash, nil)
	rec := httptest.NewRecorder()
	store.HandleGetBoM(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-BoM-Schema-Version") != "3" {
		t.Fatalf("missing X-BoM-Schema-Version=3 header")
	}
	var decoded BuildManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if decoded.BuildHash != bm.BuildHash || decoded.EnvironmentDigest != env.EnvironmentDigest {
		t.Fatalf("decoded manifest mismatch")
	}

	// Invalid digest -> 400
	recBad := httptest.NewRecorder()
	store.HandleGetBoM(recBad, httptest.NewRequest(http.MethodGet, "/v1/bom/not-a-hash", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad digest, got %d", recBad.Code)
	}

	// Unknown valid-format digest -> 404
	rec404 := httptest.NewRecorder()
	store.HandleGetBoM(rec404, httptest.NewRequest(http.MethodGet, "/v1/bom/"+strings.Repeat("0", 64), nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown digest, got %d", rec404.Code)
	}
}
