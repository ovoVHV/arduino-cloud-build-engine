package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func setupMockTFTESPIFixture(t *testing.T) (string, boards.Spec, *FastPathProfile) {
	t.Helper()
	base := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32s3")
	if !ok {
		t.Fatal("missing esp32s3 board spec")
	}

	writeFile := func(rel, content string) {
		t.Helper()
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Bundled ESP32 core libraries: SPI, FS, SPIFFS, LittleFS
	coreLibs := filepath.Join(spec.PlatSubdir, "4.0.0", "libraries")
	for _, cl := range []struct{ dir, hdr string }{
		{"SPI", "SPI.h"},
		{"FS", "FS.h"},
		{"SPIFFS", "SPIFFS.h"},
		{"LittleFS", "LittleFS.h"},
	} {
		writeFile(filepath.Join(coreLibs, cl.dir, "library.properties"), "name="+cl.dir+"\narchitectures=esp32\n")
		writeFile(filepath.Join(coreLibs, cl.dir, "src", cl.hdr), "#pragma once\n")
		writeFile(filepath.Join(coreLibs, cl.dir, "src", cl.dir+".cpp"), "#include \""+cl.hdr+"\"\n")
	}

	// Fake system include dir with Arduino.h / Print.h / pgmspace.h
	sysDir := filepath.Join(base, "sysinc")
	for _, sh := range []string{"Arduino.h", "Print.h", "pgmspace.h"} {
		writeFile(filepath.Join("sysinc", sh), "#pragma once\n")
	}

	// v1.0 layout TFT_eSPI library (no src/ subdir; nested Processors/, Extensions/, User_Setups/)
	writeFile("user/libraries/TFT_eSPI/library.properties", "name=TFT_eSPI\nversion=2.5.43\narchitectures=*\n")
	writeFile("user/libraries/TFT_eSPI/User_Setup.h", "#define ILI9341_DRIVER\n#define SMOOTH_FONT\n")
	writeFile("user/libraries/TFT_eSPI/User_Setup_Select.h", "#ifndef USER_SETUP_LOADED\n#include <User_Setup.h>\n#endif\n")
	writeFile("user/libraries/TFT_eSPI/User_Setups/Setup25_TTGO_T_Display.h", "#define ST7789_DRIVER\n#define TFT_WIDTH 135\n#define TFT_HEIGHT 240\n")
	writeFile("user/libraries/TFT_eSPI/TFT_eSPI.h", `
#ifndef _TFT_eSPIH_
#define _TFT_eSPIH_
#include <Arduino.h>
#include <Print.h>
#include <SPI.h>
#if __has_include(<tft_setup.h>)
  #include <tft_setup.h>
  #define USER_SETUP_LOADED
#endif
#include <User_Setup_Select.h>
#include <pgmspace.h>
#if defined(CONFIG_IDF_TARGET_ESP32S3)
  #include "Processors/TFT_eSPI_ESP32_S3.h"
#elif defined(ARDUINO_ARCH_RP2040)
  #include "Processors/TFT_eSPI_RP2040.h"
#endif
#include "Extensions/Sprite.h"
#endif
`)
	writeFile("user/libraries/TFT_eSPI/TFT_eSPI.cpp", `
#include "TFT_eSPI.h"
#if defined(CONFIG_IDF_TARGET_ESP32S3)
  #include "Processors/TFT_eSPI_ESP32_S3.c"
#endif
#include "Extensions/Sprite.cpp"
`)
	writeFile("user/libraries/TFT_eSPI/Processors/TFT_eSPI_ESP32_S3.h", `
#pragma once
#ifdef SMOOTH_FONT
  #include <FS.h>
  #include "SPIFFS.h"
#endif
`)
	writeFile("user/libraries/TFT_eSPI/Processors/TFT_eSPI_ESP32_S3.c", "void tft_s3_spi_init() {}\n")
	// Inactive RP2040 processor header that must NOT be pulled in on ESP32-S3
	writeFile("user/libraries/TFT_eSPI/Processors/TFT_eSPI_RP2040.h", "#include <LittleFS.h>\n")
	writeFile("user/libraries/TFT_eSPI/Extensions/Sprite.h", "#pragma once\nclass TFT_eSprite {};\n")
	writeFile("user/libraries/TFT_eSPI/Extensions/Sprite.cpp", `
#ifdef BOARD_HAS_PSRAM
void* spriteAlloc(int n) { return ps_calloc(n, 1); }
#endif
`)

	prof := &FastPathProfile{
		SchemaVersion:     2,
		Chip:              "esp32s3",
		BaseFQBN:          "esp32:esp32:esp32s3",
		CompilerBin:       "/bin/g++",
		CCompilerBin:      "/bin/gcc",
		CompileArgs:       []string{"-I{{SKETCH_DIR}}", "-Os", "-DARDUINO=10819"},
		CCompileArgs:      []string{"-I{{SKETCH_DIR}}", "-Os"},
		SystemIncludeDirs: []string{sysDir},
	}
	return base, spec, prof
}

func TestTFTESPINestedProcessorDepsAndPresetResolution(t *testing.T) {
	base, spec, prof := setupMockTFTESPIFixture(t)
	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}

	// 1. Default sketch must transitively discover SPI, FS, and SPIFFS via nested Processors/TFT_eSPI_ESP32_S3.h
	//    while NOT pulling in RP2040's LittleFS!
	res, err := ResolveSketchLibraries(map[string]string{
		"sketch.ino": "#include <TFT_eSPI.h>\nvoid setup(){}\nvoid loop(){}\n",
	}, prof, spec, reg)
	if err != nil {
		t.Fatalf("ResolveSketchLibraries: %v", err)
	}
	if res.HasUnconditionalMiss {
		t.Fatalf("unexpected unresolved includes: %v", res.UnresolvedIncludes)
	}
	gotLibs := make(map[string]bool)
	for _, l := range res.Libs {
		gotLibs[l.Key] = true
	}
	for _, want := range []string{"user:TFT_eSPI", "core:SPI", "core:FS", "core:SPIFFS"} {
		if !gotLibs[want] {
			t.Fatalf("missing expected transitive dep %s; got=%v", want, gotLibs)
		}
	}
	if gotLibs["core:LittleFS"] {
		t.Fatalf("inactive RP2040 branch leaked core:LittleFS into ESP32-S3 deps: %v", gotLibs)
	}

	// 2. ResolveLibraryOwnDeps for TFT_eSPI must include SPI, FS, and SPIFFS include dirs too!
	tftLib := reg.ByKey["user:TFT_eSPI"]
	ownInc, _, err := ResolveLibraryOwnDeps(tftLib, prof, spec, reg)
	if err != nil {
		t.Fatalf("ResolveLibraryOwnDeps: %v", err)
	}
	joinedInc := strings.Join(ownInc, " ")
	for _, dir := range []string{"SPI", "FS", "SPIFFS"} {
		if !strings.Contains(joinedInc, dir) {
			t.Fatalf("ResolveLibraryOwnDeps missing %s include flag: %v", dir, ownInc)
		}
	}

	// 3. Sketch providing custom User_Setup_Select.h referencing built-in User_Setups/Setup25_TTGO_T_Display.h
	//    must NOT be flagged as an unresolved header miss!
	resPreset, err := ResolveSketchLibraries(map[string]string{
		"sketch.ino":          "#include <TFT_eSPI.h>\nvoid setup(){}\nvoid loop(){}\n",
		"User_Setup_Select.h": "#include <User_Setups/Setup25_TTGO_T_Display.h>\n",
	}, prof, spec, reg)
	if err != nil {
		t.Fatalf("ResolveSketchLibraries(preset): %v", err)
	}
	if resPreset.HasUnconditionalMiss {
		t.Fatalf("expected User_Setups/Setup25_TTGO_T_Display.h to resolve inside TFT_eSPI, got unresolved=%v", resPreset.UnresolvedIncludes)
	}
}

func TestSketchLibraryOverrideFilesAndIncludeOrder(t *testing.T) {
	tftLib := &LibraryInfo{Scope: "user", DirName: "TFT_eSPI", IncludeDir: "/opt/libs/TFT_eSPI"}
	otherLib := &LibraryInfo{Scope: "user", DirName: "Adafruit_GFX", IncludeDir: "/opt/libs/Adafruit_GFX"}

	if got := sketchLibraryOverrideFiles(map[string]string{"sketch.ino": ""}, tftLib); len(got) != 0 {
		t.Fatalf("default sketch should have no override files, got %v", got)
	}
	for _, fn := range []string{"User_Setup.h", "User_Setup_Select.h", "tft_setup.h"} {
		got := sketchLibraryOverrideFiles(map[string]string{"sketch.ino": "", fn: "#define ST7789_DRIVER\n"}, tftLib)
		if len(got) != 1 || got[0] != fn {
			t.Fatalf("expected [%s] override match, got %v", fn, got)
		}
		if gotOther := sketchLibraryOverrideFiles(map[string]string{"sketch.ino": "", fn: ""}, otherLib); len(gotOther) != 0 {
			t.Fatalf("unrelated library should not match %s, got %v", fn, gotOther)
		}
	}

	inc := buildOverriddenLibIncludeFlags("/work/sketch", tftLib,
		[]string{"-I/opt/libs/TFT_eSPI", "-I/opt/core/SPI"},
		[]string{"-I/opt/libs/TFT_eSPI", "-I/opt/core/FS"})
	if len(inc) < 2 || inc[0] != "-I/work/sketch" || inc[1] != "-I/opt/libs/TFT_eSPI" {
		t.Fatalf("expected -I/work/sketch strictly before -I/opt/libs/TFT_eSPI, got %v", inc)
	}

	args := ensureSketchDirFirst([]string{"-Os", "-I/opt/libs/TFT_eSPI", "-I/work/sketch"}, "/work/sketch")
	if len(args) != 3 || args[0] != "-I/work/sketch" || args[1] != "-Os" || args[2] != "-I/opt/libs/TFT_eSPI" {
		t.Fatalf("ensureSketchDirFirst unexpected order: %v", args)
	}
}

func TestCanInheritBaseThirdPartyLibScansV10SubdirsForPSRAM(t *testing.T) {
	base, spec, baseProf := setupMockTFTESPIFixture(t)
	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	tftLib := reg.ByKey["user:TFT_eSPI"]

	dynProf := *baseProf
	dynProf.CompileArgs = append(append([]string(nil), baseProf.CompileArgs...), "-DBOARD_HAS_PSRAM")

	// Extensions/Sprite.cpp lives in a v1.0 subdir and checks BOARD_HAS_PSRAM / ps_calloc:
	// canInheritBaseThirdPartyLib MUST return false so PSRAM=opi builds compile TFT_eSPI with PSRAM!
	if canInheritBaseThirdPartyLib(baseProf, &dynProf, spec, map[string]string{"PSRAM": "opi"}, tftLib, nil, reg) {
		t.Fatal("expected TFT_eSPI NOT to inherit non-PSRAM object when Extensions/Sprite.cpp references BOARD_HAS_PSRAM/ps_calloc")
	}
}

func TestOverrideLibCacheKeyStabilityAndSaveLookup(t *testing.T) {
	h1 := computeSketchHeadersHash(map[string]string{
		"sketch.ino":   "void setup(){}\nvoid loop(){}\n",
		"User_Setup.h": "#define ST7789_DRIVER\n",
	})
	h2 := computeSketchHeadersHash(map[string]string{
		"sketch.ino":   "void setup(){ Serial.begin(115200); }\nvoid loop(){ delay(100); }\n",
		"User_Setup.h": "#define ST7789_DRIVER\n",
	})
	h3 := computeSketchHeadersHash(map[string]string{
		"sketch.ino":   "void setup(){ Serial.begin(115200); }\nvoid loop(){ delay(100); }\n",
		"User_Setup.h": "#define GC9A01_DRIVER\n",
	})
	if h1 != h2 {
		t.Fatalf("editing sketch.ino must not change override header hash: %s != %s", h1, h2)
	}
	if h1 == h3 {
		t.Fatalf("editing User_Setup.h must invalidate override header hash: %s", h3)
	}

	base := t.TempDir()
	tmpBase := t.TempDir()
	r := &Runner{cfg: RunnerConfig{BaseDir: base, TmpBase: tmpBase}}
	prof := &FastPathProfile{SchemaVersion: 2, Chip: "esp32s3", BaseFQBN: "esp32:esp32:esp32s3", CompilerBin: "/bin/g++"}
	lib := &LibraryInfo{Key: "user:TFT_eSPI", Scope: "user", DirName: "TFT_eSPI", ContentHash: "deadbeef1234"}

	if _, hit := r.lookupOverrideLibCache(prof, lib, "dep1", h1); hit {
		t.Fatal("expected initial override cache miss")
	}

	// Simulate freshly compiled object file and promote to cache
	srcObj := filepath.Join(tmpBase, "override_TFT_eSPI_000_TFT_eSPI.cpp.o")
	if err := os.WriteFile(srcObj, []byte("ELF_MOCK_OBJ"), 0o644); err != nil {
		t.Fatal(err)
	}
	parent, finalDir, key, _ := r.overrideLibCacheLocation(prof, lib, "dep1", h1)
	saveOverrideLibCache(pendingOverrideCacheSave{
		lib:          lib,
		cacheParent:  parent,
		finalDir:     finalDir,
		cacheKey:     key,
		hostObjPaths: []string{srcObj},
		relObjNames:  []string{"override_TFT_eSPI_000_TFT_eSPI.cpp.o"},
	})

	art, hit := r.lookupOverrideLibCache(prof, lib, "dep1", h2)
	if !hit || art == nil || len(art.ObjFiles) != 1 || !art.FromCache {
		t.Fatalf("expected override cache hit for unchanged User_Setup.h, got hit=%v art=%+v", hit, art)
	}
	if _, hit3 := r.lookupOverrideLibCache(prof, lib, "dep1", h3); hit3 {
		t.Fatal("expected cache miss when User_Setup.h changed")
	}

	args := prependPipeFlag([]string{"-Os", "-c"})
	if len(args) != 3 || args[0] != "-pipe" {
		t.Fatalf("prependPipeFlag unexpected: %v", args)
	}
	if args2 := prependPipeFlag(args); len(args2) != 3 {
		t.Fatalf("prependPipeFlag should not duplicate -pipe: %v", args2)
	}
}
