package bom

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

	writeMockFile(t, base, "bin/arduino-cli", "fake-cli-binary-1.6.0")
	writeMockFile(t, base, "bin/cached-bootloader.sh", "#!/bin/sh\necho bl\n")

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

	writeMockFile(t, base, plat+"/libraries/WiFi/library.properties", "name=WiFi\nversion=4.0.0\nprecompiled=full\n")
	writeMockFile(t, base, plat+"/libraries/WiFi/src/WiFi.h", "#pragma once\nclass WiFiClass{};\n")
	writeMockFile(t, base, plat+"/libraries/WiFi/src/esp32/libWiFi.a", "wifi-archive-bytes")

	writeMockFile(t, base, "user/libraries/ArduinoJson/library.properties", "name=ArduinoJson\nversion=7.2.0\n")
	writeMockFile(t, base, "user/libraries/ArduinoJson/src/ArduinoJson.hpp", "#define ARDUINOJSON_INTERNAL_VER 1\n")
	writeMockFile(t, base, "user/libraries/ArduinoJson/test/helper_test.hpp", "#define TEST_HELPER 1\n")

	sdk := "data/packages/esp32/tools/esp32-libs/4.0.0"
	writeMockFile(t, base, sdk+"/sdkconfig", "CONFIG_IDF_TARGET_ESP32=y\n")
	writeMockFile(t, base, sdk+"/flags/cpp_flags", "-Os\n")
	writeMockFile(t, base, sdk+"/flags/ld_flags_nocref", "-Wl,--gc-sections\n")
	writeMockFile(t, base, sdk+"/ld/memory.ld", "MEMORY { iram : org = 0x40080000, len = 0x20000 }\n")
	writeMockFile(t, base, sdk+"/lib/liblwip.a", "lwip-stripped-archive")
	writeMockFile(t, base, sdk+"/bin/bootloader_qio_80m.elf", "elf-bootloader")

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

	if bm1.SchemaVersion != 3 {
		t.Fatalf("schema_version=%d, want 3", bm1.SchemaVersion)
	}
	if bm1.LibraryAuditPolicy != LibraryAuditPolicy || len(bm1.LibraryExcludedDirs) == 0 {
		t.Fatalf("expected explicit self-declared library audit policy in manifest")
	}

	// Verify test/ headers are now audited (no longer silently skipped!)
	foundTestHPP := false
	for _, lib := range bm1.Libraries {
		if lib.Name == "ArduinoJson" {
			for _, f := range lib.Files {
				if strings.HasSuffix(f.Path, "test/helper_test.hpp") {
					foundTestHPP = true
				}
			}
		}
	}
	if !foundTestHPP {
		t.Fatal("expected test/helper_test.hpp to be audited under declared policy")
	}

	// Mutate ONLY ArduinoJson.hpp while keeping library.properties untouched!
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

	// Verify modifying a fast-path profile asset also invalidates environment_digest & build_hash!
	writeMockFile(t, base, "precompiled-cores/fastpath/esp32/profile.json", `{"schema_version":1,"v":1}`)
	envFP1, err := CollectEnvironment(opts, spec)
	if err != nil || len(envFP1.FastPathAssets) == 0 {
		t.Fatalf("expected FastPathAssets to be audited: len=%d err=%v", len(envFP1.FastPathAssets), err)
	}
	writeMockFile(t, base, "precompiled-cores/fastpath/esp32/profile.json", `{"schema_version":1,"v":2}`)
	envFP2, err := CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment FP2: %v", err)
	}
	if envFP1.EnvironmentDigest == envFP2.EnvironmentDigest {
		t.Fatal("FAIL: editing fastpath profile.json did NOT invalidate environment_digest!")
	}
}

func TestVerifyEnvironmentFilesDetectsMutationAfterAudit(t *testing.T) {
	base := buildMockESP32BaseDir(t)
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	env, err := CollectEnvironment(CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment: %v", err)
	}
	if err := VerifyEnvironmentFiles(base, env); err != nil {
		t.Fatalf("VerifyEnvironmentFiles before mutation: %v", err)
	}
	writeMockFile(t, base, "user/libraries/ArduinoJson/src/ArduinoJson.hpp", "#define ARDUINOJSON_INTERNAL_VER 2\n")
	if err := VerifyEnvironmentFiles(base, env); err == nil {
		t.Fatal("expected changed audited input to fail verification")
	}
	env.EnvironmentDigest = strings.Repeat("0", 64)
	if err := VerifyEnvironmentFiles(base, env); err == nil {
		t.Fatal("expected modified manifest digest to fail verification")
	}
}

func TestEnvironmentSnapshotDetectsContentAndDirectoryDrift(t *testing.T) {
	base := buildMockESP32BaseDir(t)
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	env, err := CollectEnvironment(CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment: %v", err)
	}
	snap, err := CaptureEnvironmentSnapshot(base, env)
	if err != nil {
		t.Fatalf("CaptureEnvironmentSnapshot: %v", err)
	}
	if err := VerifyEnvironmentDrift(snap, env); err != nil {
		t.Fatalf("VerifyEnvironmentDrift before mutation: %v", err)
	}

	// 1. Same-size in-place content mutation of an audited library header MUST fail closed.
	hdrPath := filepath.Join(base, "user", "libraries", "ArduinoJson", "src", "ArduinoJson.hpp")
	origHdr, err := os.ReadFile(hdrPath)
	if err != nil {
		t.Fatalf("read hdr: %v", err)
	}
	mutatedHdr := append([]byte(nil), origHdr...)
	mutatedHdr[len(mutatedHdr)-1] ^= 0x01
	if err := os.WriteFile(hdrPath, mutatedHdr, 0o644); err != nil {
		t.Fatalf("mutate hdr: %v", err)
	}
	if err := VerifyEnvironmentDrift(snap, env); err == nil {
		t.Fatal("expected same-size content mutation to fail drift verification")
	}
	// Restore original header and re-snapshot for directory drift check.
	if err := os.WriteFile(hdrPath, origHdr, 0o644); err != nil {
		t.Fatalf("restore hdr: %v", err)
	}
	snap2, err := CaptureEnvironmentSnapshot(base, env)
	if err != nil {
		t.Fatalf("CaptureEnvironmentSnapshot 2: %v", err)
	}

	// 2. Adding a brand-new library directory under user/libraries MUST fail closed via watched-dir mtime!
	writeMockFile(t, base, "user/libraries/RogueLib/src/RogueLib.h", "#pragma once\n")
	// Ensure directory mtime visibly advances even on coarse filesystem clocks.
	future := time.Now().Add(5 * time.Second)
	_ = os.Chtimes(filepath.Join(base, "user", "libraries"), future, future)
	if err := VerifyEnvironmentDrift(snap2, env); err == nil {
		t.Fatal("expected newly added library directory to fail drift verification")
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
				t.Fatalf("FAIL-CLOSED VIOLATION (%s): expected error and nil manifest, got err=%v", tc.name, err)
			}
		})
	}
}

func TestLinkPolicySeparatesESP32CachesAndVerifiesLegacyManifests(t *testing.T) {
	base := buildMockESP32BaseDir(t)
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	env, err := CollectEnvironment(CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}, spec)
	if err != nil {
		t.Fatal(err)
	}
	in, err := boards.ValidateAndNormalize(spec.BaseFQBN, nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	standard, err := ComputeBuildManifest(env, in)
	if err != nil {
		t.Fatal(err)
	}
	split, err := ComputeBuildManifestWithPolicy(env, in, true)
	if err != nil {
		t.Fatal(err)
	}
	legacy := *standard
	legacy.BuildSemanticVersion = 0
	legacy.LinkPolicy = ""
	old := sha256.Sum256([]byte("BOM_V3\nFQBN:" + legacy.FQBN + "\nENV:" + legacy.EnvironmentDigest + "\nSRC:" + legacy.SourceDigest + "\n"))
	legacy.BuildHash = hex.EncodeToString(old[:])
	seen := make(map[string]bool)
	for _, bm := range []*BuildManifest{&legacy, standard, split} {
		if seen[bm.BuildHash] {
			t.Fatal("ESP32 cache namespaces collided")
		}
		seen[bm.BuildHash] = true
		raw, err := json.Marshal(bm)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyRawManifest(bm.BuildHash, raw); err != nil {
			t.Fatal(err)
		}
	}
	split.LinkPolicy = standard.LinkPolicy
	raw, err := json.Marshal(split)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(VerifyRawManifest(split.BuildHash, raw), ErrManifestTampered) {
		t.Fatal("accepted a modified link policy")
	}
}

func TestPreparedManifestMatchesLegacyBytes(t *testing.T) {
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	env, err := CollectEnvironment(CollectorOptions{
		BaseDir: buildMockESP32BaseDir(t), RequirePrecompiledCore: true, SkipVersionExec: true,
	}, spec)
	if err != nil {
		t.Fatal(err)
	}
	env.LibraryExcludedDirs = append(env.LibraryExcludedDirs, "a\nb<>&\u2028")
	legacy, err := json.Marshal(normalizeEnvSlices(env))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(legacy)
	env.EnvironmentDigest = hex.EncodeToString(sum[:])
	check := func(p *PreparedManifest, input any, digest string) {
		t.Helper()
		want, err := json.MarshalIndent(input, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(want)
		for i := 0; i < 2; i++ {
			got, err := io.ReadAll(p.Reader())
			if err != nil || !bytes.Equal(got, want) || p.Size() != int64(len(want)) || p.SHA256() != hex.EncodeToString(sum[:]) {
				t.Fatal("prepared bytes or metadata differ from legacy encoding")
			}
			if err := VerifyRawManifest(digest, got); err != nil {
				t.Fatal(err)
			}
		}
	}
	p, err := PrepareEnvironment(env)
	if err != nil {
		t.Fatal(err)
	}
	check(p, env, env.EnvironmentDigest)
	in, err := boards.ValidateAndNormalize(spec.BaseFQBN, nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	bm, err := ComputeBuildManifest(env, in)
	if err != nil {
		t.Fatal(err)
	}
	p, err = PrepareBuild(bm)
	if err != nil {
		t.Fatal(err)
	}
	check(p, bm, bm.BuildHash)
	for _, change := range []func(*BuildManifest){
		func(m *BuildManifest) { m.SchemaVersion++ },
		func(m *BuildManifest) { m.LinkPolicy = "other" },
		func(m *BuildManifest) { m.FQBN += ":bad" },
		func(m *BuildManifest) { m.CoreVersion += "-modified" },
		func(m *BuildManifest) { m.Sources = nil },
	} {
		bad := *bm
		change(&bad)
		if _, err := PrepareBuild(&bad); !errors.Is(err, ErrManifestTampered) {
			t.Fatalf("expected tamper error, got %v", err)
		}
	}
	env.CoreVersion += "-modified"
	if _, err := PrepareEnvironment(env); !errors.Is(err, ErrManifestTampered) {
		t.Fatalf("modified SDK: %v", err)
	}
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SavePrepared(&PreparedManifest{}); err == nil {
		t.Fatal("empty prepared manifest accepted")
	}
	bm.Sources[0].Size++
	if err := store.SavePrepared(p); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(bm.BuildHash); err != nil {
		t.Fatal("published bytes changed with input:", err)
	}
}

func TestStoreImmutabilityTamperingAndConcurrency(t *testing.T) {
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

	storeDir := filepath.Join(t.TempDir(), "bom")
	store, err := NewStore(storeDir)
	if err != nil {
		t.Fatalf("new store: %v", err)
	}

	// 1. Concurrent writes of the exact same digest (must be race-free & idempotent)
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for i := 0; i < 32; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := store.SaveEnvironment(env); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := store.SaveBuild(bm); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent idempotent write failed: %v", e)
	}

	// 2. Duplicate write with identical content succeeds idempotently
	if err := store.SaveBuild(bm); err != nil {
		t.Fatalf("idempotent duplicate SaveBuild failed: %v", err)
	}

	// 3. Same digest with different payload MUST be rejected with ErrImmutableConflict (never overwrite!)
	origBytes, err := store.Get(bm.BuildHash)
	if err != nil {
		t.Fatalf("Get before conflict test: %v", err)
	}
	alteredRaw := append(append([]byte(nil), origBytes...), '\n')
	if err := store.putImmutable(bm.BuildHash, alteredRaw); !errors.Is(err, ErrImmutableConflict) {
		t.Fatalf("expected ErrImmutableConflict on same-digest different content, got: %v", err)
	}
	afterBytes, err := os.ReadFile(filepath.Join(storeDir, bm.BuildHash+".json"))
	if err != nil || !bytes.Equal(origBytes, afterBytes) {
		t.Fatal("immutable file on disk was modified after conflict!")
	}

	if err := store.SaveBuildRaw(bm.BuildHash, origBytes); err != nil {
		t.Fatalf("idempotent SaveBuildRaw failed: %v", err)
	}
	origSum := sha256.Sum256(origBytes)
	origSHA := hex.EncodeToString(origSum[:])
	if !store.VerifyFileSHA(bm.BuildHash, origSHA, int64(len(origBytes))) {
		t.Fatal("VerifyFileSHA returned false for intact manifest")
	}
	if store.VerifyFileSHA(bm.BuildHash, origSHA, int64(len(origBytes))+1) {
		t.Fatal("VerifyFileSHA returned true for wrong expectedSize")
	}

	// 4. Valid HTTP GET /v1/bom/{digest} works for both build_hash and environment_digest
	for _, digest := range []string{bm.BuildHash, env.EnvironmentDigest} {
		rec := httptest.NewRecorder()
		store.HandleGetBoM(rec, httptest.NewRequest(http.MethodGet, "/v1/bom/"+digest, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /v1/bom/%s status=%d: %s", digest, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("X-BoM-Schema-Version") != "3" {
			t.Fatalf("missing X-BoM-Schema-Version=3")
		}
	}

	// 5. TAMPERING TEST: subtly tamper a single field inside persisted BuildManifest on disk
	// while keeping the top-level build_hash string intact!
	// Because Get() ALWAYS reads disk and recomputes full cryptographic digests, this MUST fail!
	var tamperedObj BuildManifest
	if err := json.Unmarshal(origBytes, &tamperedObj); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	tamperedObj.Variants[0].Size += 1 // subtle 1-byte tamper in audited file metadata
	tamperedBytes, _ := json.MarshalIndent(&tamperedObj, "", "  ")
	if err := os.WriteFile(filepath.Join(storeDir, bm.BuildHash+".json"), tamperedBytes, 0o644); err != nil {
		t.Fatalf("write tampered file: %v", err)
	}

	if _, err := store.Get(bm.BuildHash); !errors.Is(err, ErrManifestTampered) {
		t.Fatalf("TAMPER DETECTION FAILED: expected ErrManifestTampered, got %v", err)
	}
	if store.VerifyFileSHA(bm.BuildHash, origSHA, int64(len(origBytes))) {
		t.Fatal("VerifyFileSHA returned true after disk tamper!")
	}
	recTamper := httptest.NewRecorder()
	store.HandleGetBoM(recTamper, httptest.NewRequest(http.MethodGet, "/v1/bom/"+bm.BuildHash, nil))
	if recTamper.Code != http.StatusInternalServerError {
		t.Fatalf("expected HTTP 500 on tampered manifest, got %d", recTamper.Code)
	}

	// 6. Also test tampering of an EnvironmentManifest on disk, unknown JSON field injection,
	// and BoardOptions/FQBN mismatch tampering on BuildManifest.
	envOrig, err := store.Get(env.EnvironmentDigest)
	if err != nil {
		t.Fatalf("Get env: %v", err)
	}
	var tamperedEnv EnvironmentManifest
	_ = json.Unmarshal(envOrig, &tamperedEnv)
	tamperedEnv.Compiler.Version = "evil-compiler-9.9"
	tamperedEnvBytes, _ := json.MarshalIndent(&tamperedEnv, "", "  ")
	_ = os.WriteFile(filepath.Join(storeDir, env.EnvironmentDigest+".json"), tamperedEnvBytes, 0o644)
	if _, err := store.Get(env.EnvironmentDigest); !errors.Is(err, ErrManifestTampered) {
		t.Fatalf("ENV TAMPER DETECTION FAILED: expected ErrManifestTampered, got %v", err)
	}

	// Unknown field injection into otherwise valid BuildManifest must be rejected
	var mapDoc map[string]any
	_ = json.Unmarshal(origBytes, &mapDoc)
	mapDoc["injected_field"] = "evil"
	injectedBytes, _ := json.MarshalIndent(mapDoc, "", "  ")
	if err := VerifyRawManifest(bm.BuildHash, injectedBytes); !errors.Is(err, ErrManifestTampered) {
		t.Fatalf("UNKNOWN FIELD DETECTION FAILED: expected ErrManifestTampered, got %v", err)
	}

	// Mutating BoardOptions without changing FQBN must be rejected
	var optTamper BuildManifest
	_ = json.Unmarshal(origBytes, &optTamper)
	optTamper.BoardOptions = map[string]string{"FlashSize": "16M"}
	optTamperBytes, _ := json.MarshalIndent(&optTamper, "", "  ")
	if err := VerifyRawManifest(bm.BuildHash, optTamperBytes); !errors.Is(err, ErrManifestTampered) {
		t.Fatalf("BOARD OPTIONS TAMPER DETECTION FAILED: expected ErrManifestTampered, got %v", err)
	}

	// 7. Invalid digest -> 400, unknown digest -> 404
	recBad := httptest.NewRecorder()
	store.HandleGetBoM(recBad, httptest.NewRequest(http.MethodGet, "/v1/bom/not-a-hash", nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for bad digest, got %d", recBad.Code)
	}
	rec404 := httptest.NewRecorder()
	store.HandleGetBoM(rec404, httptest.NewRequest(http.MethodGet, "/v1/bom/"+strings.Repeat("0", 64), nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown digest, got %d", rec404.Code)
	}
}

func TestCollectEnvironmentSupportsESP32Core3xWithoutConfigureLinkLibs(t *testing.T) {
	base := buildMockESP32BaseDir(t)
	spec, _ := boards.Lookup("esp32:esp32:esp32")
	opts := CollectorOptions{BaseDir: base, RequirePrecompiledCore: true, SkipVersionExec: true}

	envWithScript, err := CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment (with configure_link_libs.sh): %v", err)
	}

	// Remove configure_link_libs.sh to mirror esp32:esp32@3.3.13 layout.
	scriptPath := filepath.Join(base, filepath.FromSlash("data/packages/esp32/hardware/esp32/4.0.0/tools/configure_link_libs.sh"))
	if err := os.Remove(scriptPath); err != nil {
		t.Fatalf("remove configure_link_libs.sh: %v", err)
	}

	envWithoutScript, err := CollectEnvironment(opts, spec)
	if err != nil {
		t.Fatalf("CollectEnvironment (3.x layout without configure_link_libs.sh): %v", err)
	}
	if envWithoutScript.EnvironmentDigest == envWithScript.EnvironmentDigest {
		t.Fatal("expected removing configure_link_libs.sh to change environment_digest")
	}
	if err := VerifyEnvironmentFiles(base, envWithoutScript); err != nil {
		t.Fatalf("VerifyEnvironmentFiles without configure_link_libs.sh: %v", err)
	}
}
