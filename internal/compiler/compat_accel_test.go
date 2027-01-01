package compiler

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestAuditedLibraryReuse(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "display.cpp")
	if err := os.WriteFile(src, []byte("int pin;"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := NewRunner(RunnerConfig{BaseDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	base, dyn := &FastPathProfile{}, &FastPathProfile{}
	lib := &LibraryInfo{Key: "user:Display", Scope: "user", ContentHash: "a", SourceFiles: []string{src}}
	opts := map[string]string{"CDCOnBoot": "cdc", "PSRAM": "opi"}
	deps := "wire"
	check := func(want bool) {
		t.Helper()
		indices, ok := r.affectedLibrarySources(base, dyn, spec, opts, lib, nil, deps, &LibraryRegistry{})
		if ok != want || len(indices) != 0 {
			t.Fatalf("ok=%v indices=%v want=%v", ok, indices, want)
		}
	}
	check(true)
	if len(r.libReuse.keys) != 0 {
		t.Fatal("memoized without audit")
	}
	r.BindEnvironment(spec.BaseFQBN, "sdk1")
	check(true)
	// A missing source makes every fresh scan fail, distinguishing real memo hits.
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	check(true)
	lib.ContentHash = "b"
	check(false)
	lib.ContentHash, deps = "a", "spi"
	check(false)
	deps, opts["PSRAM"] = "wire", "qspi"
	check(false)
	opts["PSRAM"], dyn.CompileArgs = "opi", []string{"-DCHANGED"}
	check(false)
	dyn.CompileArgs = nil
	check(true)
	r.BindEnvironment(spec.BaseFQBN, "sdk2")
	check(false)
	if err := os.WriteFile(src, []byte("Serial.begin(9600);"), 0600); err != nil {
		t.Fatal(err)
	}
	got, ok := r.affectedLibrarySources(base, dyn, spec, opts, lib, nil, deps, &LibraryRegistry{})
	if !ok || len(got) != 1 || got[0] != 0 || len(r.libReuse.keys) != 2 {
		t.Fatalf("affected unit not memoized: %v, %v", got, ok)
	}
	got[0] = 99
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	got, ok = r.affectedLibrarySources(base, dyn, spec, opts, lib, nil, deps, &LibraryRegistry{})
	if !ok || len(got) != 1 || got[0] != 0 {
		t.Fatalf("memoized indices mutated: %v", got)
	}
	lib.SourceFiles = []string{src + ".new", src}
	check(false)
}

func TestCheckPreIncludePCHConflict_StudentCodePatterns(t *testing.T) {
	base := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32s3")
	if !ok {
		t.Fatal("missing esp32s3 spec")
	}
	wf := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	coreRoot := filepath.Join(spec.PlatSubdir, "4.0.0", "libraries")
	wf(filepath.Join(coreRoot, "Wire", "src", "Wire.h"), "#pragma once\nextern int Wire;\n")

	wf("user/libraries/FakeJson/library.properties", "name=FakeJson\narchitectures=*\n")
	wf("user/libraries/FakeJson/src/FakeJson.h", "#pragma once\n#ifdef FAKEJSON_COMMENTS\nint allowComments();\n#endif\n")
	wf("user/libraries/FakeU8/library.properties", "name=FakeU8\narchitectures=*\n")
	wf("user/libraries/FakeU8/src/FakeU8.h", "#pragma once\n#ifndef U8X8_NO_HW_SPI\n#define U8X8_HAVE_HW_SPI\n#endif\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{Chip: "esp32s3", CompilerBin: "/usr/bin/g++", CompileArgs: []string{"-Os"}}

	run := func(files map[string]string) (bool, string) {
		prep, err := PreprocessSketchFiles(context.Background(), files, "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		res, err := ResolveSketchLibraries(files, prof, spec, reg)
		if err != nil {
			t.Fatal(err)
		}
		return checkPreIncludePCHConflict(prep, reg, res)
	}

	// 1. Common student pattern: `int pin_led = 5;` at top of file BEFORE `#include` -> keeps PCH!
	if skip, reason := run(map[string]string{
		"sketch.ino": "int pin_led = 5;\nconst char* ssid = \"lab\";\n#include <FakeU8.h>\nvoid setup(){}\n",
	}); skip {
		t.Fatalf("expected top-of-file int var before #include to keep PCH, got skip (%s)", reason)
	}

	// 2. Common student pattern: `#define led_pin 5` / `#define MY_BAUD 115200` BEFORE `#include` -> keeps PCH!
	if skip, reason := run(map[string]string{
		"sketch.ino": "#define led_pin 5\n#define MY_BAUD 115200\n#include <FakeU8.h>\n#include <FakeJson.h>\nvoid setup(){}\n",
	}); skip {
		t.Fatalf("expected benign #define led_pin 5 before #include to keep PCH, got skip (%s)", reason)
	}

	// 3. Real library config macro BEFORE `#include` -> MUST skip PCH (fail-closed)!
	if skip, reason := run(map[string]string{
		"sketch.ino": "#define FAKEJSON_COMMENTS 1\n#include <FakeJson.h>\nvoid setup(){}\n",
	}); !skip || reason != "macro:FAKEJSON_COMMENTS" {
		t.Fatalf("expected skip macro:FAKEJSON_COMMENTS, got skip=%v reason=%q", skip, reason)
	}

	// 4. Library macro appearing in FakeU8.h (`U8X8_NO_HW_SPI`) -> MUST skip PCH!
	if skip, reason := run(map[string]string{
		"sketch.ino": "#define U8X8_NO_HW_SPI\n#include <FakeU8.h>\nvoid setup(){}\n",
	}); !skip || reason != "macro:U8X8_NO_HW_SPI" {
		t.Fatalf("expected skip macro:U8X8_NO_HW_SPI, got skip=%v reason=%q", skip, reason)
	}

	// 5. Underscore internal macro (e.g. `_ACBE_WARM_LIB_ONLY`) -> MUST skip PCH!
	if skip, reason := run(map[string]string{
		"sketch.ino": "#define _ACBE_WARM_LIB_ONLY 1\n#include <FakeU8.h>\nvoid setup(){}\n",
	}); !skip || reason != "macro:_ACBE_WARM_LIB_ONLY" {
		t.Fatalf("expected skip macro:_ACBE_WARM_LIB_ONLY, got skip=%v reason=%q", skip, reason)
	}

	// 6. Local header `#include "cfg.h"` BEFORE `#include <FakeJson.h>` -> MUST skip PCH!
	if skip, reason := run(map[string]string{
		"sketch.ino": "#include \"cfg.h\"\n#include <FakeJson.h>\nvoid setup(){}\n",
		"cfg.h":      "#define FAKEJSON_COMMENTS 1\n",
	}); !skip || reason != "local_hdr_pre_include" {
		t.Fatalf("expected skip local_hdr_pre_include, got skip=%v reason=%q", skip, reason)
	}

	// 7. Reserved Arduino identifier override (`#define Serial MySer`) -> MUST skip PCH!
	if skip, _ := run(map[string]string{
		"sketch.ino": "#define Serial MySer\n#include <FakeU8.h>\nvoid setup(){}\n",
	}); !skip {
		t.Fatalf("expected skip when overriding Serial")
	}

	// 8. Very short macro (`#define N 8`) before `#include` -> conservatively skip PCH!
	if skip, _ := run(map[string]string{
		"sketch.ino": "#define N 8\n#include <FakeU8.h>\nvoid setup(){}\n",
	}); !skip {
		t.Fatalf("expected conservative skip for 1-letter macro N")
	}
}

func TestAnalyzePreIncludePCHConflicts_PerHeaderIsolation(t *testing.T) {
	base := t.TempDir()
	spec, ok := boards.Lookup("arduino:avr:nano")
	if !ok {
		t.Fatal("missing avr nano spec")
	}
	wf := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	coreRoot := filepath.Join(spec.PlatSubdir, "1.8.8", "libraries")
	wf(filepath.Join(coreRoot, "Wire", "src", "Wire.h"), "#pragma once\nextern int Wire;\n")
	wf(filepath.Join(coreRoot, "SPI", "src", "SPI.h"), "#pragma once\nextern int SPI;\n")

	wf("user/libraries/FakeU8/library.properties", "name=FakeU8\narchitectures=*\n")
	wf("user/libraries/FakeU8/src/FakeU8.h", "#pragma once\n#include <Wire.h>\n#include <SPI.h>\nclass FakeU8 {};\n")
	wf("user/libraries/FakeIR/library.properties", "name=FakeIR\narchitectures=*\n")
	wf("user/libraries/FakeIR/src/FakeIR.hpp", "#pragma once\n#ifdef DECODE_NEC\nint decodeNEC();\n#endif\n#ifndef RAW_BUFFER_LENGTH\n#define RAW_BUFFER_LENGTH 100\n#endif\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{Chip: "avr_nano", CompilerBin: "/usr/bin/avr-g++", CompileArgs: []string{"-Os"}}

	analyze := func(src string) (bool, string, map[string]bool) {
		files := map[string]string{"sketch.ino": src}
		prep, err := PreprocessSketchFiles(context.Background(), files, "", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		res, err := ResolveSketchLibraries(files, prof, spec, reg)
		if err != nil {
			t.Fatal(err)
		}
		return analyzePreIncludePCHConflicts(prep, reg, res)
	}

	// 1. Exact real-world Nano pattern: #include <FakeU8.h> FIRST, then IRremote config macros
	//    (including NO_LED_FEEDBACK_CODE which matches reserved prefix NO_) right before #include <FakeIR.hpp>.
	//    Must isolate ONLY FakeIR while keeping FakeU8 eligible for dynamic PCH!
	skipAll, _, excluded := analyze(`#include "Arduino.h"
#include <FakeU8.h>
#include <Wire.h>
#define DECODE_NEC
#define RAW_BUFFER_LENGTH 76
#define NO_LED_FEEDBACK_CODE
#include <FakeIR.hpp>
void setup() {}
`)
	if skipAll {
		t.Fatalf("expected skipAll=false when IR macros appear after FakeU8/Wire/Arduino")
	}
	if !excluded["user:FakeIR"] {
		t.Fatalf("expected user:FakeIR to be excluded, got %v", excluded)
	}
	if excluded["user:FakeU8"] {
		t.Fatalf("expected user:FakeU8 NOT to be excluded, got %v", excluded)
	}

	// 2. Non-reserved library macro (#define DECODE_NEC) placed BEFORE #include <FakeU8.h> still
	//    excludes ONLY FakeIR (since neither Arduino/Wire/SPI nor FakeU8 mention DECODE_NEC).
	skipAll, _, excluded = analyze(`#define DECODE_NEC
#include <FakeU8.h>
#include <FakeIR.hpp>
void setup() {}
`)
	if skipAll || !excluded["user:FakeIR"] || excluded["user:FakeU8"] {
		t.Fatalf("expected only FakeIR excluded for top-level DECODE_NEC, got skipAll=%v excluded=%v", skipAll, excluded)
	}

	// 3. Reserved-prefix macro (#define NO_LED_FEEDBACK_CODE) BEFORE the very first #include
	//    MUST fail closed across all PCHs because it could alter Arduino.h / base headers.
	skipAll, reason, _ := analyze(`#define NO_LED_FEEDBACK_CODE
#include <FakeU8.h>
#include <FakeIR.hpp>
void setup() {}
`)
	if !skipAll || reason != "macro:NO_LED_FEEDBACK_CODE" {
		t.Fatalf("expected fail-closed skipAll for NO_LED_FEEDBACK_CODE before first include, got skipAll=%v reason=%q", skipAll, reason)
	}

	// 4. Reserved-prefix macro appearing BEFORE a base PCH header (#include <Wire.h>)
	//    MUST fail closed across all PCHs because Wire.h is baked into the base PCH.
	skipAll, reason, _ = analyze(`#include <FakeU8.h>
#define NO_WIRE_EXTRA 1
#include <Wire.h>
void setup() {}
`)
	if !skipAll || reason != "macro:NO_WIRE_EXTRA" {
		t.Fatalf("expected fail-closed skipAll when reserved macro precedes Wire.h, got skipAll=%v reason=%q", skipAll, reason)
	}
}

func TestCanInheritBaseThirdPartyLib_BoardOptions(t *testing.T) {
	base := t.TempDir()
	specS3, _ := boards.Lookup("esp32:esp32:esp32s3")
	specClassic, _ := boards.Lookup("esp32:esp32:esp32")

	wf := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	wf("user/libraries/PureDisplay/library.properties", "name=PureDisplay\narchitectures=*\n")
	wf("user/libraries/PureDisplay/src/PureDisplay.h", "#pragma once\nvoid drawPixel(int x, int y);\n")
	wf("user/libraries/PureDisplay/src/PureDisplay.cpp", "#include \"PureDisplay.h\"\nvoid drawPixel(int x, int y) {}\n")

	wf("user/libraries/SerialLogger/library.properties", "name=SerialLogger\narchitectures=*\n")
	wf("user/libraries/SerialLogger/src/SerialLogger.h", "#pragma once\nvoid logMsg();\n")
	wf("user/libraries/SerialLogger/src/SerialLogger.cpp", "#include <Arduino.h>\nvoid logMsg() { Serial.println(\"hi\"); }\n")

	wf("user/libraries/PsramBuf/library.properties", "name=PsramBuf\narchitectures=*\n")
	wf("user/libraries/PsramBuf/src/PsramBuf.h", "#pragma once\nvoid* allocBuf(int n);\n")
	wf("user/libraries/PsramBuf/src/PsramBuf.cpp", "#ifdef BOARD_HAS_PSRAM\nvoid* allocBuf(int n){return ps_malloc(n);}\n#endif\n")

	wf("user/libraries/TimingLib/library.properties", "name=TimingLib\narchitectures=*\n")
	wf("user/libraries/TimingLib/src/TimingLib.h", "#pragma once\nint ticks();\n")
	wf("user/libraries/TimingLib/src/TimingLib.cpp", "int ticks(){ return F_CPU / 1000; }\n")

	reg, err := DiscoverLibraries(base, specS3)
	if err != nil {
		t.Fatal(err)
	}

	baseProf := &FastPathProfile{
		Chip:         "esp32s3",
		CompilerBin:  "/bin/xtensa-esp32s3-elf-g++",
		CCompilerBin: "/bin/xtensa-esp32s3-elf-gcc",
		CompileArgs:  []string{"-Os", "-mlongcalls", "-std=gnu++2b", "-DARDUINO_USB_CDC_ON_BOOT=0", "-DF_CPU=240000000L"},
		CCompileArgs: []string{"-Os", "-mlongcalls", "-DARDUINO_USB_CDC_ON_BOOT=0", "-DF_CPU=240000000L"},
	}
	dynCDCPSRAM := &FastPathProfile{
		Chip:         "esp32s3",
		CompilerBin:  "/bin/xtensa-esp32s3-elf-g++",
		CCompilerBin: "/bin/xtensa-esp32s3-elf-gcc",
		CompileArgs:  []string{"-Os", "-mlongcalls", "-std=gnu++2b", "-DARDUINO_USB_CDC_ON_BOOT=1", "-DBOARD_HAS_PSRAM", "-DF_CPU=240000000L"},
		CCompileArgs: []string{"-Os", "-mlongcalls", "-DARDUINO_USB_CDC_ON_BOOT=1", "-DBOARD_HAS_PSRAM", "-DF_CPU=240000000L"},
	}

	optsS3 := map[string]string{"CDCOnBoot": "cdc", "PSRAM": "opi", "FlashMode": "dio", "LoopCore": "0"}
	if !canInheritBaseThirdPartyLib(baseProf, dynCDCPSRAM, specS3, optsS3, reg.ByKey["user:PureDisplay"], nil, reg) {
		t.Fatal("expected PureDisplay to inherit baseProf under S3 CDC+OPI+dio+LoopCore")
	}
	if canInheritBaseThirdPartyLib(baseProf, dynCDCPSRAM, specS3, optsS3, reg.ByKey["user:SerialLogger"], nil, reg) {
		t.Fatal("expected SerialLogger (uses Serial) NOT to inherit under CDCOnBoot=cdc")
	}
	if canInheritBaseThirdPartyLib(baseProf, dynCDCPSRAM, specS3, optsS3, reg.ByKey["user:PsramBuf"], nil, reg) {
		t.Fatal("expected PsramBuf (uses BOARD_HAS_PSRAM/ps_malloc) NOT to inherit under PSRAM=opi")
	}
	// SerialLogger DOES safely inherit when only LoopCore / FlashMode / PSRAM change (not CDCOnBoot)!
	if !canInheritBaseThirdPartyLib(baseProf, dynCDCPSRAM, specS3, map[string]string{"LoopCore": "0", "PSRAM": "opi"}, reg.ByKey["user:SerialLogger"], nil, reg) {
		t.Fatal("expected SerialLogger to inherit when only PSRAM+LoopCore differ")
	}
	// TimingLib (uses F_CPU) must NOT inherit when CPUFreq changes!
	dyn80 := &FastPathProfile{
		Chip:         "esp32s3",
		CompilerBin:  baseProf.CompilerBin,
		CCompilerBin: baseProf.CCompilerBin,
		CompileArgs:  []string{"-Os", "-mlongcalls", "-std=gnu++2b", "-DARDUINO_USB_CDC_ON_BOOT=0", "-DF_CPU=80000000L"},
		CCompileArgs: []string{"-Os", "-mlongcalls", "-DARDUINO_USB_CDC_ON_BOOT=0", "-DF_CPU=80000000L"},
	}
	if canInheritBaseThirdPartyLib(baseProf, dyn80, specS3, map[string]string{"CPUFreq": "80"}, reg.ByKey["user:TimingLib"], nil, reg) {
		t.Fatal("expected TimingLib (uses F_CPU) NOT to inherit under CPUFreq=80")
	}
	if !canInheritBaseThirdPartyLib(baseProf, dyn80, specS3, map[string]string{"CPUFreq": "80"}, reg.ByKey["user:PureDisplay"], nil, reg) {
		t.Fatal("expected PureDisplay to inherit under CPUFreq=80")
	}

	// Classic ESP32 PSRAM adds -mfix-esp32-psram-cache-issue -> MUST reject even PureDisplay!
	if canInheritBaseThirdPartyLib(baseProf, dynCDCPSRAM, specClassic, map[string]string{"PSRAM": "enabled"}, reg.ByKey["user:PureDisplay"], nil, reg) {
		t.Fatal("expected Classic ESP32 PSRAM=enabled to disable inheritance")
	}
}

func TestArduino10UtilityNonRecursive(t *testing.T) {
	base := t.TempDir()
	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	wf := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Mimic RF24 Arduino 1.0 layout with Linux utility/wiringPi/ subdir.
	wf("user/libraries/FakeRF24/library.properties", "name=FakeRF24\narchitectures=*\n")
	wf("user/libraries/FakeRF24/RF24.h", "#pragma once\n")
	wf("user/libraries/FakeRF24/RF24.cpp", "#include \"RF24.h\"\n")
	wf("user/libraries/FakeRF24/utility/helper.c", "int h(){return 1;}\n")
	wf("user/libraries/FakeRF24/utility/wiringPi/spi.cpp", "#include <wiringPi.h>\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	lib := reg.ByKey["user:FakeRF24"]
	if lib == nil {
		t.Fatal("missing FakeRF24")
	}
	joined := strings.Join(lib.SourceFiles, "|")
	if !strings.Contains(joined, "RF24.cpp") || !strings.Contains(joined, "helper.c") {
		t.Fatalf("expected RF24.cpp and utility/helper.c to be included, got %v", lib.SourceFiles)
	}
	if strings.Contains(joined, "wiringPi") {
		t.Fatalf("expected nested utility/wiringPi/spi.cpp to be excluded per Arduino 1.0 spec, got %v", lib.SourceFiles)
	}
}

func TestLibraryPropertiesIncludesDoesNotHijackExternalHeader(t *testing.T) {
	base := t.TempDir()
	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	wf := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	coreRoot := filepath.Join(spec.PlatSubdir, "4.0.0", "libraries")
	wf(filepath.Join(coreRoot, "SPI", "src", "SPI.h"), "#pragma once\n")

	// Exact MD_MAX72XX pattern: library.properties declares `includes=MD_MAX72xx.h,SPI.h`
	// even though SPI.h belongs to core:SPI (not MD_MAX72XX/src/).
	wf("user/libraries/MD_MAX72XX/library.properties", "name=MD_MAX72XX\narchitectures=*\nincludes=MD_MAX72xx.h,SPI.h\n")
	wf("user/libraries/MD_MAX72XX/src/MD_MAX72xx.h", "#pragma once\n#include <SPI.h>\n")
	wf("user/libraries/MD_MAX72XX/src/MD_MAX72xx.cpp", "#include \"MD_MAX72xx.h\"\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	md := reg.ByKey["user:MD_MAX72XX"]
	if md == nil {
		t.Fatal("missing MD_MAX72XX")
	}
	if md.Headers["SPI.h"] {
		t.Fatalf("MD_MAX72XX must NOT claim ownership of non-existent external header SPI.h")
	}
	if best := reg.pickBestLibrary("SPI.h"); best == nil || best.Key != "core:SPI" {
		t.Fatalf("expected SPI.h to resolve to core:SPI, got %v", best)
	}

	prof := &FastPathProfile{Chip: "esp32s3", CompilerBin: "/usr/bin/g++", CompileArgs: []string{"-Os"}}
	files := map[string]string{"sketch.ino": "#include <MD_MAX72xx.h>\nvoid setup(){}\n"}
	res, err := ResolveSketchLibraries(files, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	hasSPI := false
	for _, l := range res.Libs {
		if l.Key == "core:SPI" {
			hasSPI = true
		}
	}
	if !hasSPI {
		t.Fatalf("expected ResolveSketchLibraries to include core:SPI when sketch only includes <MD_MAX72xx.h>")
	}
	ownInc, _, err := ResolveLibraryOwnDeps(md, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(ownInc, " "), "SPI") {
		t.Fatalf("expected ResolveLibraryOwnDeps(MD_MAX72XX) to include SPI, got %v", ownInc)
	}
}
