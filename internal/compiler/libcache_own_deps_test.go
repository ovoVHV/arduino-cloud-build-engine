package compiler

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestResolveLibraryOwnDepsCombinationIndependentAndInvalidatesOnRealDepChange(t *testing.T) {
	base := t.TempDir()
	userLibs := filepath.Join(base, "user", "libraries")

	writeLib := func(dir, props, hdrName, hdrBody, cppName, cppBody string) {
		t.Helper()
		root := filepath.Join(userLibs, dir)
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(root, "library.properties"), []byte(props), 0o644)
		_ = os.WriteFile(filepath.Join(root, hdrName), []byte(hdrBody), 0o644)
		if cppName != "" {
			_ = os.WriteFile(filepath.Join(root, cppName), []byte(cppBody), 0o644)
		}
	}

	// LibDep: real dependency of LibMain
	writeLib("LibDep", "name=LibDep\narchitectures=*\n", "LibDep.h", "#pragma once\nint depVal();\n", "LibDep.cpp", "#include \"LibDep.h\"\nint depVal(){return 1;}\n")
	// LibMain: depends on LibDep
	writeLib("LibMain", "name=LibMain\narchitectures=*\ndepends=LibDep\n", "LibMain.h", "#pragma once\n#include <LibDep.h>\nint mainVal();\n", "LibMain.cpp", "#include \"LibMain.h\"\nint mainVal(){return depVal()+1;}\n")
	// LibUnrelated: totally unrelated library in user/libraries
	writeLib("LibUnrelated", "name=LibUnrelated\narchitectures=*\n", "LibUnrelated.h", "#pragma once\nint otherVal();\n", "LibUnrelated.cpp", "#include \"LibUnrelated.h\"\nint otherVal(){return 9;}\n")

	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	prof := &FastPathProfile{Chip: "esp32s3"}

	reg1, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	libMain := reg1.pickBestLibrary("LibMain.h")
	if libMain == nil {
		t.Fatal("LibMain not found")
	}
	inc1, hash1, err := ResolveLibraryOwnDeps(libMain, prof, spec, reg1)
	if err != nil {
		t.Fatal(err)
	}
	if len(inc1) != 2 {
		t.Fatalf("expected exactly 2 include flags (LibMain + LibDep), got %v", inc1)
	}

	// Mutating LibUnrelated MUST NOT change LibMain's ownDepHash!
	_ = os.WriteFile(filepath.Join(userLibs, "LibUnrelated", "LibUnrelated.h"), []byte("#pragma once\nint otherVal2();\n"), 0o644)
	reg2, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	_, hash2, err := ResolveLibraryOwnDeps(reg2.pickBestLibrary("LibMain.h"), prof, spec, reg2)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 != hash2 {
		t.Fatalf("LibMain dep hash changed when unrelated library changed: %s != %s", hash1, hash2)
	}

	// Mutating LibDep (real dependency) MUST immediately invalidate LibMain's ownDepHash!
	_ = os.WriteFile(filepath.Join(userLibs, "LibDep", "LibDep.h"), []byte("#pragma once\nint depVal(); // changed\n"), 0o644)
	reg3, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	_, hash3, err := ResolveLibraryOwnDeps(reg3.pickBestLibrary("LibMain.h"), prof, spec, reg3)
	if err != nil {
		t.Fatal(err)
	}
	if hash1 == hash3 {
		t.Fatalf("LibMain dep hash FAILED to invalidate when real dependency LibDep.h changed: %s", hash3)
	}
}

func TestResolveSketchLibrariesReadsSDKConfigAndSocCapsMacros(t *testing.T) {
	base := t.TempDir()
	platLibs := filepath.Join(base, "data", "packages", "esp32", "hardware", "esp32", "3.3.13", "libraries")
	writeCoreLib := func(dir, hdrName, hdrBody, cppName, cppBody string) {
		t.Helper()
		srcDir := filepath.Join(platLibs, dir, "src")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(platLibs, dir, "library.properties"), []byte("name="+dir+"\narchitectures=esp32\n"), 0o644)
		_ = os.WriteFile(filepath.Join(srcDir, hdrName), []byte(hdrBody), 0o644)
		if cppName != "" {
			_ = os.WriteFile(filepath.Join(srcDir, cppName), []byte(cppBody), 0o644)
		}
	}

	writeCoreLib("Preferences", "Preferences.h", "#pragma once\nclass Preferences{};\n", "Preferences.cpp", "#include \"Preferences.h\"\n")
	writeCoreLib("BLE", "BLE2902.h", "#pragma once\nclass BLE2902{};\n", "BLE2902.cpp", `#include "soc/soc_caps.h"
#include "sdkconfig.h"
#if defined(SOC_BLE_SUPPORTED) || defined(CONFIG_ESP_HOSTED_ENABLE_BT_NIMBLE)
#if defined(CONFIG_BLUEDROID_ENABLED) || defined(CONFIG_NIMBLE_ENABLED)
#if defined(CONFIG_BLUEDROID_ENABLED)
#include <Preferences.h>
#endif
#endif
#endif
`)

	// Chip with BLE enabled (mirrors ESP32 Classic on core 3.3.13)
	incBLE := filepath.Join(base, "sdk-esp32-inc")
	_ = os.MkdirAll(filepath.Join(incBLE, "soc"), 0o755)
	_ = os.WriteFile(filepath.Join(incBLE, "sdkconfig.h"), []byte("#define CONFIG_BT_ENABLED 1\n#define CONFIG_BLUEDROID_ENABLED 1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(incBLE, "soc", "soc_caps.h"), []byte("#define SOC_BLE_SUPPORTED (1)\n"), 0o644)

	specESP32, _ := boards.Lookup("esp32:esp32:esp32")
	regESP32, err := DiscoverLibraries(base, specESP32)
	if err != nil {
		t.Fatal(err)
	}
	profESP32 := &FastPathProfile{Chip: "esp32", SystemIncludeDirs: []string{incBLE}}
	resBLE, err := ResolveSketchLibraries(map[string]string{
		"sketch.ino": "#include <BLE2902.h>\nvoid setup(){}\nvoid loop(){}\n",
	}, profESP32, specESP32, regESP32)
	if err != nil {
		t.Fatal(err)
	}
	gotKeys := make(map[string]bool)
	for _, lib := range resBLE.Libs {
		gotKeys[lib.Key] = true
	}
	if !gotKeys["core:BLE"] || !gotKeys["core:Preferences"] {
		t.Fatalf("expected BLE + transitive Preferences via sdkconfig.h/soc_caps.h, got %v", gotKeys)
	}

	// Chip WITHOUT BLE (mirrors ESP32-S2): SOC_BLE_SUPPORTED absent -> Preferences MUST NOT be pulled in
	incNoBLE := filepath.Join(base, "sdk-esp32s2-inc")
	_ = os.MkdirAll(filepath.Join(incNoBLE, "soc"), 0o755)
	_ = os.WriteFile(filepath.Join(incNoBLE, "sdkconfig.h"), []byte("#define CONFIG_IDF_TARGET_ESP32S2 1\n"), 0o644)
	_ = os.WriteFile(filepath.Join(incNoBLE, "soc", "soc_caps.h"), []byte("#define SOC_USB_OTG_SUPPORTED 1\n"), 0o644)

	specS2, _ := boards.Lookup("esp32:esp32:esp32s2")
	regS2, err := DiscoverLibraries(base, specS2)
	if err != nil {
		t.Fatal(err)
	}
	profS2 := &FastPathProfile{Chip: "esp32s2", SystemIncludeDirs: []string{incNoBLE}}
	resS2, err := ResolveSketchLibraries(map[string]string{
		"sketch.ino": "#include <BLE2902.h>\nvoid setup(){}\nvoid loop(){}\n",
	}, profS2, specS2, regS2)
	if err != nil {
		t.Fatal(err)
	}
	gotS2 := make(map[string]bool)
	for _, lib := range resS2.Libs {
		gotS2[lib.Key] = true
	}
	if gotS2["core:Preferences"] {
		t.Fatalf("did not expect Preferences when SOC_BLE_SUPPORTED is absent, got %v", gotS2)
	}
}
