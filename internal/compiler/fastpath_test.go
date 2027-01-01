package compiler

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestPCHFollowsMergedSketch(t *testing.T) {
	dir := t.TempDir()
	p := &FastPathProfile{CorePCHHeader: filepath.Join(dir, "core.h"), IOTFullPCHHeader: filepath.Join(dir, "iot.h"), IOTFullPCHTriggerHeaders: []string{"Wire.h"}}
	for _, path := range []string{p.CorePCHHeader, p.IOTFullPCHHeader} {
		if err := os.WriteFile(path+".gch", []byte("pch"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"sketch.ino": "#include \"Pulse.h\"", "Pulse.h": "int pulse();", "Pulse.cpp": "#include <Wire.h>", "unused.h": "#include <Wire.h>"}
	if got := selectBestPCH(p, files, nil, false); got != p.CorePCHHeader {
		t.Fatalf("unrelated unit triggered a heavy PCH: %q", got)
	}
	files["extra.ino"] = "#include <Wire.h>"
	if got := selectBestPCH(p, files, nil, false); got != p.IOTFullPCHHeader {
		t.Fatalf("missed additional .ino: %q", got)
	}
}

func TestLocalHeaderCorePCH(t *testing.T) {
	dir := t.TempDir()
	prof := &FastPathProfile{CorePCHHeader: filepath.Join(dir, "core.h"), SystemIncludeDirs: []string{dir}}
	for _, file := range []string{prof.CorePCHHeader + ".gch", filepath.Join(dir, "sdk.h")} {
		if err := os.WriteFile(file, []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		ino  string
		want bool
	}{
		{"#include \"Pulse.h\"\n#include <Wire.h>", true}, // Arduino.h auto-injected
		{"#include <Arduino.h>\n#include \"Pulse.h\"\n#include <Wire.h>", true},
		{"#include \"Pulse.h\"\n#include <Arduino.h>", false},
		{"#define CONFIG_MODE 1\n#include <Arduino.h>\n#include \"Pulse.h\"\n#include <Wire.h>", false},
	} {
		files := map[string]string{"sketch.ino": tc.ino, "Pulse.h": "#define WIRE_CFG 1"}
		prep, err := PreprocessSketchFiles(context.Background(), files, "", dir)
		if err != nil || !prep.HasLocalHeaderBeforeInclude {
			t.Fatalf("preprocessing %q: %v", tc.ino, err)
		}
		if got := localHeaderCorePCH(prof, prep.SketchCPPContent, files); (got == prof.CorePCHHeader) != tc.want {
			t.Errorf("%q: got %q, want core=%t", tc.ino, got, tc.want)
		}
		files["sdk.h"] = "// local override"
		if localHeaderCorePCH(prof, prep.SketchCPPContent, files) != "" {
			t.Fatal("shadowed SDK header allowed")
		}
	}
}

func TestADCLinkGuard(t *testing.T) {
	files := map[string]string{"sketch.ino": "void setup(){}", "Pulse.cpp": "int pulse(){return analogRead(1);}"}
	objs := []string{"/work/out/sketch.o", "/work/out/Pulse.cpp.o"}
	for _, chip := range []string{"esp32s3", "esp32c6", "esp32", "esp32c3", "esp32s2"} {
		guard := adcLinkGuard(chip, "/sdk/tool-ld", files, objs)
		if chip == "esp32s3" || chip == "esp32c6" {
			if !strings.Contains(guard, "/sdk/tool-nm") || !strings.Contains(guard, objs[1]) {
				t.Errorf("%s: %s", chip, guard)
			}
		} else if guard != "" {
			t.Errorf("%s: unexpected ADC probe", chip)
		}
	}
	delete(files, "Pulse.cpp")
	if adcLinkGuard("esp32s3", "/sdk/tool-ld", files, objs) != "" {
		t.Fatal("extra tool process for non-ADC sketch")
	}
}

// Exercise the actual shell predicate with cross-compiled C++ objects.
func TestADCLinkGuardToolchain(t *testing.T) {
	prefix := os.Getenv("ACBE_TEST_ADC_TOOL_PREFIX")
	if prefix == "" {
		t.Skip("set ACBE_TEST_ADC_TOOL_PREFIX to a GCC tool prefix")
	}
	obj := filepath.ToSlash(filepath.Join(t.TempDir(), "Pulse.cpp.o"))
	for _, expr := range []string{"analogRead(1)", "analogReadMilliVolts(1)", "42 /* analogRead(1) */"} {
		src := "extern \"C\" int analogRead(int), analogReadMilliVolts(int); int readPulse(){return " + expr + ";}"
		cmd := exec.Command(prefix+"g++", "-x", "c++", "-c", "-", "-o", obj)
		cmd.Stdin = strings.NewReader(src)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		for _, chip := range []string{"esp32s3", "esp32c6"} {
			guard := adcLinkGuard(chip, prefix+"ld", map[string]string{"Pulse.cpp": src}, []string{obj})
			if guard == "" {
				t.Fatalf("%s: expected guard for tool prefix %q", chip, prefix)
			}
			out, err := exec.Command("sh", "-c", "if "+guard+"; then echo adc; else echo split; fi").CombinedOutput()
			if err != nil || (strings.TrimSpace(string(out)) == "adc") != strings.HasPrefix(expr, "analogRead") {
				t.Fatalf("%s %s: %s, %v", chip, expr, out, err)
			}
		}
	}
}

func TestLinkFallbackReason(t *testing.T) {
	for log, want := range map[string]string{
		"ld: /private/Foo.cpp.o: multiple definition of 'privateName'": "multiple definition",
		"ld: /private/foo: undefined reference to 'privateName'":       "undefined reference",
		"ld: region 'privateName' overflowed by 3 bytes":               "region overflow",
		"/private/other diagnostic":                                    "fast-path link failed",
	} {
		got := linkFallbackReason(log).Error()
		if !strings.Contains(got, want) || strings.Contains(got, "private") {
			t.Errorf("unexpected fallback reason: %s", got)
		}
	}
}

func TestCheckFastPathEligibilityAndCommentStripping(t *testing.T) {
	prof := &FastPathProfile{
		SchemaVersion:       1,
		Chip:                "esp32",
		BaseFQBN:            "esp32:esp32:esp32",
		CompilerBin:         "/bin/g++",
		LinkerBin:           "/bin/g++",
		PCHHeader:           "/opt/fp/wifi_http.h",
		PCHTriggerHeaders:   []string{"WiFi.h", "HTTPClient.h"},
		AllowedAngleHeaders: []string{"Arduino.h", "WiFi.h", "HTTPClient.h", "stdint.h"},
	}

	// 1. Plain WiFi+HTTP sketch -> eligible AND triggers composite PCH
	inWiFi, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){} void loop(){}\n", nil)
	if ok, pch := checkFastPathEligibility(inWiFi, prof); !ok || !pch {
		t.Fatalf("expected WiFi+HTTP eligible=true pch=true, got ok=%v pch=%v", ok, pch)
	}

	// 2. Simple Blink sketch with commented-out third-party header -> eligible, pch=false
	inBlink, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"// #include <ArduinoJson.hpp>\n/* #include <Wire.h> */\nvoid setup(){pinMode(2,OUTPUT);} void loop(){}\n", nil)
	if ok, pch := checkFastPathEligibility(inBlink, prof); !ok || pch {
		t.Fatalf("expected Blink eligible=true pch=false, got ok=%v pch=%v", ok, pch)
	}

	// 3. Third-party library header -> NOT eligible in v1
	inTP, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"#include <ArduinoJson.hpp>\nvoid setup(){} void loop(){}\n", nil)
	if ok, _ := checkFastPathEligibility(inTP, prof); ok {
		t.Fatal("expected third-party library sketch to fall back in v1")
	}

	// 4. Custom BoardOptions -> NOT eligible in v1
	inOpt, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", map[string]string{"PartitionScheme": "huge_app"},
		"void setup(){} void loop(){}\n", nil)
	if ok, _ := checkFastPathEligibility(inOpt, prof); ok {
		t.Fatal("expected custom board_options sketch to fall back in v1")
	}

	// 5. Sketch + local helper.h header -> eligible in v1
	inLocalH, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil, "", map[string]string{
		"sketch.ino": "#include \"helper.h\"\nvoid setup(){} void loop(){}\n",
		"helper.h":   "#pragma once\n#include <stdint.h>\nstatic inline int add1(int x){return x+1;}\n",
	})
	if ok, pch := checkFastPathEligibility(inLocalH, prof); !ok || pch {
		t.Fatalf("expected sketch + local .h eligible=true pch=false, got ok=%v pch=%v", ok, pch)
	}

	// 6. Multi-.cpp sketch -> NOT eligible in v1
	inMultiCPP, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil, "", map[string]string{
		"sketch.ino": "void setup(){} void loop(){}\n",
		"extra.cpp":  "int helper(){return 42;}\n",
	})
	if ok, _ := checkFastPathEligibility(inMultiCPP, prof); ok {
		t.Fatal("expected multi-.cpp sketch to fall back in v1")
	}
}

func TestExtractActiveIncludesConditionals(t *testing.T) {
	src := `
#include <Arduino.h>
#ifdef ARDUINO_ARCH_AVR
  #include <SoftwareSerial.h>
#elif defined(ESP32)
  #include <WiFi.h>
#else
  #include <OtherBoard.h>
#endif
#if 0
  #include <DisabledLib.h>
#endif
// #include <CommentedOut.h>
/* #include <BlockCommented.h> */
#define USE_EXTRA
#ifdef USE_EXTRA
  #include <Wire.h>
#endif
`
	avrRefs := extractActiveIncludes(src, map[string]bool{"ARDUINO_ARCH_AVR": true})
	var avrHdrs []string
	for _, r := range avrRefs {
		avrHdrs = append(avrHdrs, r.Header)
	}
	gotAVR := strings.Join(avrHdrs, ",")
	if gotAVR != "Arduino.h,SoftwareSerial.h,Wire.h" {
		t.Fatalf("AVR active includes = %q, want Arduino.h,SoftwareSerial.h,Wire.h", gotAVR)
	}

	espRefs := extractActiveIncludes(src, map[string]bool{"ESP32": true})
	var espHdrs []string
	for _, r := range espRefs {
		espHdrs = append(espHdrs, r.Header)
	}
	gotESP := strings.Join(espHdrs, ",")
	if gotESP != "Arduino.h,WiFi.h,Wire.h" {
		t.Fatalf("ESP32 active includes = %q, want Arduino.h,WiFi.h,Wire.h", gotESP)
	}
}

func TestLibraryRegistryDiscoveryResolutionAndInvalidation(t *testing.T) {
	base := t.TempDir()
	// Core AVR bundled Wire + SPI + EEPROM
	wireSrc := filepath.Join(base, "data/packages/arduino/hardware/avr/1.8.8/libraries/Wire/src")
	_ = os.MkdirAll(filepath.Join(wireSrc, "utility"), 0o755)
	_ = os.WriteFile(filepath.Join(base, "data/packages/arduino/hardware/avr/1.8.8/libraries/Wire/library.properties"),
		[]byte("name=Wire\narchitectures=avr\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wireSrc, "Wire.h"), []byte("#pragma once\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wireSrc, "Wire.cpp"), []byte("#include \"Wire.h\"\n#include \"utility/twi.h\"\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wireSrc, "utility/twi.h"), []byte("#pragma once\n"), 0o644)
	_ = os.WriteFile(filepath.Join(wireSrc, "utility/twi.c"), []byte("void twi_init(){}\n"), 0o644)

	// User third-party library MySensor depending on Wire
	mySrc := filepath.Join(base, "user/libraries/MySensor/src")
	_ = os.MkdirAll(mySrc, 0o755)
	_ = os.WriteFile(filepath.Join(base, "user/libraries/MySensor/library.properties"),
		[]byte("name=MySensor\narchitectures=*\n"), 0o644)
	hppPath := filepath.Join(mySrc, "MySensor.hpp")
	_ = os.WriteFile(hppPath, []byte("#pragma once\n#include <Wire.h>\nint readVal();\n"), 0o644)
	_ = os.WriteFile(filepath.Join(mySrc, "MySensor.cpp"), []byte("#include \"MySensor.hpp\"\nint readVal(){return 1;}\n"), 0o644)

	// Fake system include dir with Arduino.h
	sysDir := filepath.Join(base, "sysinc")
	_ = os.MkdirAll(sysDir, 0o755)
	_ = os.WriteFile(filepath.Join(sysDir, "Arduino.h"), []byte("#pragma once\n"), 0o644)

	spec, _ := boards.Lookup("arduino:avr:uno")
	prof := &FastPathProfile{
		SchemaVersion:     2,
		Chip:              "avr",
		BaseFQBN:          "arduino:avr:uno",
		SystemIncludeDirs: []string{sysDir},
	}

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	res1, err := ResolveSketchLibraries(map[string]string{
		"sketch.ino": "#include <Arduino.h>\n#include <MySensor.hpp>\nvoid setup(){readVal();}\nvoid loop(){}\n",
	}, prof, spec, reg)
	if err != nil {
		t.Fatalf("ResolveSketchLibraries: %v", err)
	}
	if res1.HasUnconditionalMiss {
		t.Fatalf("unexpected unresolved includes: %v", res1.UnresolvedIncludes)
	}
	if len(res1.Libs) != 2 || res1.Libs[0].DirName != "MySensor" || res1.Libs[1].DirName != "Wire" {
		t.Fatalf("expected transitive [MySensor, Wire], got %d libs", len(res1.Libs))
	}
	h1 := res1.Libs[0].ContentHash
	if len(h1) != 64 {
		t.Fatalf("expected 64-hex ContentHash, got %q", h1)
	}

	// Mutate MySensor.hpp by 1 byte -> ContentHash MUST change immediately!
	_ = os.WriteFile(hppPath, []byte("#pragma once\n#include <Wire.h>\nint readVal(); // v2\n"), 0o644)
	reg2, _ := DiscoverLibraries(base, spec)
	res2, err := ResolveSketchLibraries(map[string]string{
		"sketch.ino": "#include <Arduino.h>\n#include <MySensor.hpp>\nvoid setup(){readVal();}\nvoid loop(){}\n",
	}, prof, spec, reg2)
	if err != nil {
		t.Fatalf("ResolveSketchLibraries after edit: %v", err)
	}
	if res2.Libs[0].ContentHash == h1 {
		t.Fatal("expected library ContentHash to invalidate after editing MySensor.hpp")
	}
}

func TestPreprocessSketchFilesMultiInoAndPrototypes(t *testing.T) {
	files := map[string]string{
		"sketch.ino": `struct Point { int x; };
void setup() {
  sayHi("ok");
  int r = addNums(1, 2);
  (void)r;
}
void loop() {}
void sayHi(const char* msg, int count = 1) {
  (void)msg; (void)count;
}
`,
		"helpers.ino": `static int addNums(int a, int b) {
  return a + b;
}
`,
		"util.cpp": "int utilFn(){ return 7; }\n",
		"low.c":    "int cFn(void){ return 3; }\n",
	}
	prep, err := PreprocessSketchFiles(context.Background(), files, "", t.TempDir())
	if err != nil {
		t.Fatalf("PreprocessSketchFiles: %v", err)
	}
	if len(prep.ExtraCPPFiles) != 1 || prep.ExtraCPPFiles[0] != "util.cpp" {
		t.Fatalf("ExtraCPPFiles=%v", prep.ExtraCPPFiles)
	}
	if len(prep.ExtraCFiles) != 1 || prep.ExtraCFiles[0] != "low.c" {
		t.Fatalf("ExtraCFiles=%v", prep.ExtraCFiles)
	}
	if !strings.Contains(prep.SketchCPPContent, "void sayHi(const char* msg, int count = 1);") {
		t.Fatalf("missing sayHi prototype with default arg in:\n%s", prep.SketchCPPContent)
	}
	if !strings.Contains(prep.SketchCPPContent, "void sayHi(const char* msg, int count) {") {
		t.Fatalf("expected default arg stripped from sayHi definition in:\n%s", prep.SketchCPPContent)
	}
	if !strings.Contains(prep.SketchCPPContent, "static int addNums(int a, int b);") {
		t.Fatalf("missing static addNums prototype in:\n%s", prep.SketchCPPContent)
	}
	// Prototypes must appear AFTER struct Point and BEFORE void setup()
	idxStruct := strings.Index(prep.SketchCPPContent, "struct Point")
	idxProto := strings.Index(prep.SketchCPPContent, "void sayHi(const char* msg, int count = 1);")
	idxSetup := strings.Index(prep.SketchCPPContent, "void setup()")
	if !(idxStruct < idxProto && idxProto < idxSetup) {
		t.Fatalf("prototype placement wrong: struct=%d proto=%d setup=%d", idxStruct, idxProto, idxSetup)
	}
}

func TestIsDefinitiveUserCompileError(t *testing.T) {
	files := map[string]string{"sketch.ino": "void setup(){ int x = 1 }\nvoid loop(){}\n"}
	if !isDefinitiveUserCompileError("sketch.ino:1:25: error: expected ';' before '}' token\n", files, true) {
		t.Fatal("expected syntax error to be classified as definitive")
	}
	if isDefinitiveUserCompileError("sketch.ino:1:10: fatal error: Foo.h: No such file or directory\n", files, true) {
		t.Fatal("missing header must fall back to arduino-cli, not return fast error")
	}
	if isDefinitiveUserCompileError("sketch.ino:2:3: error: 'MyType' does not name a type\n", files, true) {
		t.Fatal("unknown type must fall back to arduino-cli")
	}
	if isDefinitiveUserCompileError("sketch.ino.cpp.o: undefined reference to `foo'\ncollect2: error: ld returned 1 exit status\n", files, true) {
		t.Fatal("linker error must fall back to arduino-cli")
	}

	// 1. Genuine undeclared board constant / typo (e.g. LED_BUILTIN on ESP32 Dev Module) -> fast-fail (<1s)!
	esp32Files := map[string]string{
		"sketch.ino": "#include <Adafruit_ADXL345_U.h>\nconst int LED_PIN = LED_BUILTIN;\nvoid setup(){ pinMode(LED_PIN, OUTPUT); }\nvoid loop(){}\n",
	}
	if !isDefinitiveUserCompileError("sketch.ino:2:21: error: 'LED_BUILTIN' was not declared in this scope\n", esp32Files, true) {
		t.Fatal("undeclared LED_BUILTIN not defined anywhere in sketch should fast-fail without 25s arduino-cli fallback")
	}
	if !isDefinitiveUserCompileError("sketch.ino:3:15: error: 'led_pn' was not declared in this scope; did you mean 'LED_PIN'?\n", esp32Files, true) {
		t.Fatal("misspelled identifier should fast-fail")
	}

	// 2. When allowUndeclared=false (e.g. under dynamic PCH or pre-include macros), retry PCH first!
	if isDefinitiveUserCompileError("sketch.ino:2:21: error: 'LED_BUILTIN' was not declared in this scope\n", esp32Files, false) {
		t.Fatal("allowUndeclared=false must NOT fast-fail undeclared identifier before PCH retry")
	}

	// 3. Potential missed forward function prototype defined later in .ino -> MUST fall back to arduino-cli!
	fwdFiles := map[string]string{
		"sketch.ino": "void setup(){ helperBelow(); }\nvoid loop(){}\nvoid helperBelow(\n  int x\n)\n{\n}\n",
	}
	if isDefinitiveUserCompileError("sketch.ino:1:15: error: 'helperBelow' was not declared in this scope\n", fwdFiles, true) {
		t.Fatal("identifier matching function definition later in sketch MUST fall back to arduino-cli")
	}

	// 4. Macro/type defined in sketch files -> MUST fall back!
	macroFiles := map[string]string{
		"sketch.ino": "int x = MY_FLAG;\nvoid setup(){}\nvoid loop(){}\n",
		"defs.h":     "#define MY_FLAG 1\n",
	}
	if isDefinitiveUserCompileError("sketch.ino:1:9: error: 'MY_FLAG' was not declared in this scope\n", macroFiles, true) {
		t.Fatal("identifier defined as #define in user file MUST fall back")
	}

	// 5. Error originating inside a third-party/core library header -> MUST fall back!
	libErrLog := "In file included from sketch.ino:1:\n/opt/arduino-cloud-bench/user/libraries/Foo/Foo.h:10:5: error: 'BAR' was not declared in this scope\n"
	if isDefinitiveUserCompileError(libErrLog, esp32Files, true) {
		t.Fatal("undeclared error inside library header MUST fall back")
	}
	for _, allow := range []bool{false, true} {
		if isDefinitiveUserCompileError("/user/libraries/Foo/sketch.ino:1:2: error: expected ';'\n", files, allow) {
			t.Fatal("same basename outside the sketch is not a user diagnostic")
		}
		if !isDefinitiveUserCompileError("/work/sketch/sketch.ino:1:2: error: expected ';'\n", files, allow) {
			t.Fatal("sandbox path must be recognized")
		}
	}

	// 6. Qualified C++ name not matching simple identifier -> fail-closed fallback!
	if isDefinitiveUserCompileError("sketch.ino:2:5: error: 'ns::foo' was not declared in this scope\n", esp32Files, true) {
		t.Fatal("qualified undeclared expression MUST fall back fail-closed")
	}

	// 7. Mutually exclusive cross-library header conflict (e.g. U8g2 + U8g2_for_Adafruit_GFX) -> fast-fail (<1s)!
	conflictLog := `In file included from /opt/arduino-cloud-bench/user/libraries/U8g2/src/U8g2lib.h:44,
                 from sketch.ino:2:
/opt/arduino-cloud-bench/user/libraries/U8g2/src/clib/u8g2.h:231:8: error: redefinition of 'struct _u8g2_font_info_t'
In file included from sketch.ino:1:
/opt/arduino-cloud-bench/user/libraries/U8g2_for_Adafruit_GFX/src/U8g2_for_Adafruit_GFX.h:49:8: note: previous definition of 'struct _u8g2_font_info_t'
`
	if !isDefinitiveUserCompileError(conflictLog, esp32Files, true) {
		t.Fatal("distinct cross-library struct redefinition should fast-fail instead of 50s arduino-cli fallback")
	}
	if isDefinitiveUserCompileError(conflictLog, esp32Files, false) {
		t.Fatal("allowUndeclared=false must still retry without PCH before fast-failing")
	}
	// Single-library redefinition MUST still fall back!
	sameLibLog := `In file included from sketch.ino:1:
/opt/arduino-cloud-bench/user/libraries/Foo/src/a.h:10:8: error: redefinition of 'struct Foo'
/opt/arduino-cloud-bench/user/libraries/Foo/src/b.h:5:8: note: previous definition of 'struct Foo'
`
	if isDefinitiveUserCompileError(sameLibLog, esp32Files, true) {
		t.Fatal("same-library redefinition MUST still fall back to arduino-cli")
	}

	// 8. General user-file C++ errors (overload mismatch, void value, break outside loop) -> fast-fail when allowUndeclared=true!
	for _, msg := range []string{
		"sketch.ino:5:12: error: no matching function for call to 'HardwareSerial::begin(const char [4], int, int, int, int)'\n",
		"sketch.ino:6:10: error: void value not ignored as it ought to be\n",
		"sketch.ino:7:3: error: break statement not within loop or switch\n",
	} {
		if !isDefinitiveUserCompileError(msg, esp32Files, true) {
			t.Fatalf("expected user-file C++ error to fast-fail: %s", msg)
		}
	}
	// Conflicting declaration in sketch (could be ctags prototype signature clash) MUST still fall back!
	if isDefinitiveUserCompileError("sketch.ino:4:5: error: conflicting declaration 'int foo(int)'\n", esp32Files, true) {
		t.Fatal("conflicting declaration inside sketch MUST fall back to arduino-cli")
	}
}

func TestDuplicateSketchEntryPoint(t *testing.T) {
	const duplicate = "sketch.ino:3:6: error: redefinition of 'void setup()'\n"
	const previous = "sketch.ino:1:6: note: 'void setup()' previously defined here\n"
	const source = "void setup() {}\nvoid loop() {}\nvoid setup() {}\n"
	const member = "sketch.ino:2:17: error: 'struct Device' has no member named 'missing'\n"
	for _, tc := range []struct {
		name, sketch, logs string
		want               bool
	}{
		{"mixed errors", source, member + duplicate + previous, true},
		{"extra tab", "void setup() {}\nvoid loop() {}\n", "extra.ino:1:6: error: redefinition of 'void loop()'\nsketch.ino:2:6: note: 'void loop()' previously defined here\n", true},
		{"curly quotes", source, strings.NewReplacer("'void", "\u2018void", ")'", ")\u2019").Replace(duplicate + previous), true},
		{"missing note", source, duplicate, false},
		{"wrong symbol", source, duplicate + strings.Replace(previous, "setup", "loop", 1), false},
		{"same location", source, duplicate + strings.Replace(previous, ":1:", ":3:", 1), false},
		{"external note", source, duplicate + "/user/libraries/Foo/" + previous, false},
		{"external definition", source, "/user/libraries/Foo/" + duplicate + previous, false},
		{"mixed library error", source, duplicate + previous + "Foo.h:1:1: error: invalid type\n", false},
		{"same library basename", source, duplicate + previous + "/user/libraries/Foo/" + member, false},
		{"blank line", "\nvoid setup() {}\nvoid setup() {}\n", duplicate + previous, false},
		{"prototype", "void setup();\nvoid loop() {}\nvoid setup() {}\n", duplicate + previous, false},
		{"conditional", "#if FEATURE\nvoid loop() {}\nvoid setup() {}\n#endif\nvoid setup() {}\n", duplicate + strings.Replace(previous, ":1:", ":5:", 1), false},
		{"comment", "// void setup() {}\nvoid loop() {}\nvoid setup() {}\n", duplicate + previous, false},
		{"out of range", "void setup() {}\n", duplicate + previous, false},
		{"missing header", source, duplicate + previous + "sketch.ino:4:1: fatal error: Foo.h: No such file or directory\n", false},
		{"invalid PCH", source, duplicate + previous + "warning: invalid-pch\n", false},
		{"link error", source, duplicate + previous + "collect2: error: ld returned 1 exit status\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"sketch.ino": tc.sketch, "extra.ino": "void loop(void) /* body */\r\n{\r\n}\r\n"}
			for _, allow := range []bool{false, true} {
				if got := isDefinitiveUserCompileError(tc.logs, files, allow); got != tc.want {
					t.Errorf("allowUndeclared=%v: got %v, want %v", allow, got, tc.want)
				}
			}
		})
	}
}

func TestLiveFirstError(t *testing.T) {
	base := os.Getenv("ACBE_LIVE_BASE")
	if base == "" || os.Getenv("ACBE_LIVE_FIRST_ERROR") != "1" {
		t.Skip("ACBE_LIVE_BASE / ACBE_LIVE_FIRST_ERROR not set")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-first-error-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	runner, err := NewRunner(RunnerConfig{
		BaseDir: base, TmpBase: tmp, RequireTmpfs: true, EnableFastPath: true,
		Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.WaitPendingMaterializations()

	valid := "#define TEST_SKETCH 1\n#include <Arduino.h>\nstruct Device {};\nvoid setup() {}\nvoid loop() {}\n"
	// Only enable with an isolated, initially empty fastpath-runtime mount.
	cold := os.Getenv("ACBE_LIVE_FIRST_ERROR_COLD") == "1"
	if cold {
		valid = "#include <Adafruit_NeoPixel.h>\nAdafruit_NeoPixel pixels(1, 4);\n" + valid
	}
	const member = "void run() { Device d; d.missing(); }\n"
	for _, tc := range []struct {
		name, sketch   string
		wantDuplicates int32
		maxMembers     int32
	}{
		{"duplicate", valid + member + "void setup() {}\nvoid loop() {}\n", 2, 1},
		{"member", valid + member, 0, 2},
		{"fixed", valid, 0, 0},
		{"warm", valid, 0, 0},
	} {
		if !cold && tc.name == "warm" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			input, err := boards.ValidateAndNormalize("esp32:esp32:esp32s3", nil, tc.sketch, nil)
			if err != nil {
				t.Fatal(err)
			}
			var duplicates, members, fallbacks atomic.Int32
			out, err := runner.Compile(context.Background(), CompileInput{
				JobID: fmt.Sprintf("first-error-%d-%s", os.Getpid(), tc.name), Input: input,
				OnLogLine: func(line string) {
					if strings.Contains(line, "error: redefinition of") {
						duplicates.Add(1)
					}
					if strings.Contains(line, "has no member named") {
						members.Add(1)
					}
					if strings.Contains(line, "fallback to arduino-cli") {
						fallbacks.Add(1)
					}
				},
			})
			if out == nil {
				t.Fatalf("no output: %v", err)
			}
			t.Logf("fast=%v elapsed=%v duplicates=%d members=%d fallbacks=%d firmware=%d", out.FastPath, out.CompileTime, duplicates.Load(), members.Load(), fallbacks.Load(), out.FirmwareSize)
			wantErrors := tc.maxMembers > 0
			if !out.FastPath || fallbacks.Load() != 0 || (err != nil) != wantErrors {
				t.Fatalf("unexpected result: %v\n%s", err, out.Logs)
			}
			if wantErrors {
				if duplicates.Load() != tc.wantDuplicates || members.Load() < 1 || members.Load() > tc.maxMembers ||
					!strings.Contains(out.Logs, "has no member named") || (tc.wantDuplicates > 0 && !strings.Contains(out.Logs, "previously defined here")) {
					t.Fatalf("unexpected repeated or missing user diagnostics:\n%s", out.Logs)
				}
			} else if out.FirmwareSize == 0 {
				t.Fatal("fixed sketch produced no firmware")
			} else if cold {
				want := "libs=1(cache:0,inherit:0,cold:1)"
				if tc.name == "warm" {
					want = "libs=1(cache:1,inherit:0,cold:0)"
				}
				if !strings.Contains(out.Logs, want) {
					t.Fatalf("want %s:\n%s", want, out.Logs)
				}
			}
		})
	}
}

func TestExpandLinkArgsAndSplitShellWords(t *testing.T) {
	got := expandLinkArgs(
		[]string{"-Wl,--start-group", "{{SKETCH_OBJS}}", "{{LIB_OBJS}}", "core.a", "{{PRECOMPILED_LIB_FLAGS}}", "-Wl,--end-group", "-o", "{{ELF}}"},
		map[string]string{"{{ELF}}": "/work/out/sketch.ino.elf"},
		map[string][]string{
			"{{SKETCH_OBJS}}":           {"/work/out/sketch.ino.cpp.o", "/work/out/util.cpp.o"},
			"{{LIB_OBJS}}":              nil,
			"{{PRECOMPILED_LIB_FLAGS}}": {"-L/libs/WiFi", "-lWiFi"},
		},
	)
	want := "-Wl,--start-group /work/out/sketch.ino.cpp.o /work/out/util.cpp.o core.a -L/libs/WiFi -lWiFi -Wl,--end-group -o /work/out/sketch.ino.elf"
	if strings.Join(got, " ") != want {
		t.Fatalf("expandLinkArgs:\ngot:  %s\nwant: %s", strings.Join(got, " "), want)
	}

	words := splitShellWords(`/usr/bin/g++ -DARDUINO_BOARD="ESP32 DEV" -I'/opt/a b' -o sketch.o`)
	if len(words) != 5 || words[1] != `-DARDUINO_BOARD=ESP32 DEV` || words[2] != `-I/opt/a b` {
		t.Fatalf("splitShellWords=%#v", words)
	}
}

// TestLiveFastPathConcurrencyBench benchmarks real 4-slot zero-cache throughput through
// Runner (bwrap + cgroup v2 + tmpfs + Schema v2 Universal Fast-Path) and verifies ALL
// universal scenarios when ACBE_LIVE_BASE & ACBE_LIVE_BENCH=1 are set.
func TestLiveFastPathConcurrencyBench(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" || os.Getenv("ACBE_LIVE_BENCH") != "1" {
		t.Skip("ACBE_LIVE_BASE / ACBE_LIVE_BENCH not set")
	}
	tmpBase := "/dev/shm/acbe-fp-bench"
	_ = os.RemoveAll(tmpBase)
	defer os.RemoveAll(tmpBase)

	runner, err := NewRunner(RunnerConfig{
		BaseDir:        baseDir,
		TmpBase:        tmpBase,
		RequireTmpfs:   true,
		EnableFastPath: true,
		CompileJobs:    1,
		Sandbox: sandbox.Config{
			BaseDir:        baseDir,
			EnableBwrap:    true,
			EnableCgroupV2: true,
			UseCCache:      false,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	defer runner.WaitPendingMaterializations()

	// 1. Forward-referenced functions + default args + struct above setup() -> FastPath=true via ctags!
	fwdSketch := "struct Pair { int a; int b; };\nvoid setup(){Serial.begin(115200);Pair p{1,2};sayPair(p);helperBelow();}\nvoid loop(){delay(100);}\nvoid sayPair(Pair p, int scale = 2){Serial.println((p.a+p.b)*scale);}\nstatic void helperBelow(){pinMode(LED_BUILTIN,OUTPUT);}\n"
	inFwd, err := boards.ValidateAndNormalize("arduino:avr:uno", nil, fwdSketch, nil)
	if err != nil {
		t.Fatalf("validate fwd: %v", err)
	}
	outFwd, err := runner.Compile(context.Background(), CompileInput{JobID: "fp-v2-fwd", Input: inFwd})
	if err != nil {
		t.Fatalf("forward-ref fastpath failed: %v\nlogs=%s", err, outFwd.Logs)
	}
	if !outFwd.FastPath {
		t.Fatal("expected Schema v2 ctags preprocessor to handle forward-ref sketch on FastPath=true")
	}
	t.Logf("A7 PASS [forward-ref + default-arg]: FastPath=true (%dms, %dB)", outFwd.CompileTime.Milliseconds(), outFwd.FirmwareSize)

	// 2. Fast syntax error reporting (< 1s, FastPath=true without fallback)
	badSketch := "void setup(){ int x = 1 }\nvoid loop(){}\n"
	inBad, _ := boards.ValidateAndNormalize("arduino:avr:uno", nil, badSketch, nil)
	outBad, err := runner.Compile(context.Background(), CompileInput{JobID: "fp-v2-syntaxerr", Input: inBad})
	if err == nil {
		t.Fatal("expected syntax error to fail")
	}
	if !outBad.FastPath || outBad.CompileTime > 2*time.Second {
		t.Fatalf("expected fast syntax error on FastPath=true <2s, got FastPath=%v time=%dms", outBad.FastPath, outBad.CompileTime.Milliseconds())
	}
	t.Logf("A7 PASS [fast syntax error]: FastPath=true (%dms)", outBad.CompileTime.Milliseconds())

	// 3. 4-slot zero-cache saturation benchmarks (including MULTI-LIBRARY real sketches!)
	suites := []struct {
		name  string
		fqbn  string
		count int
		slots int
		tmpl  func(i int) string
	}{
		{
			name:  "AVR_MultiLib_40_Unique",
			fqbn:  "arduino:avr:uno",
			count: 40,
			slots: 4,
			tmpl: func(i int) string {
				return fmt.Sprintf("#include <Wire.h>\n#include <SPI.h>\n#include <EEPROM.h>\n#include <SoftwareSerial.h>\nSoftwareSerial sw(10,11);\nvoid setup(){Wire.begin();SPI.begin();sw.begin(9600);EEPROM.read(%d);Serial.begin(115200);Serial.println(\"avr-ml-%d\");}\nvoid loop(){delay(%d);}\n", i%16, i, 100+i)
			},
		},
		{
			name:  "ESP32C3_MultiLib_WebServer_20_Unique",
			fqbn:  "esp32:esp32:esp32c3",
			count: 20,
			slots: 4,
			tmpl: func(i int) string {
				return fmt.Sprintf("#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n#include <LittleFS.h>\nWebServer srv(80);\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"app%d\");LittleFS.begin();WiFi.mode(WIFI_STA);srv.begin();}\nvoid loop(){srv.handleClient();delay(%d);}\n", i, 10+i)
			},
		},
		{
			name:  "ESP32_Classic_MultiLib_WebServer_12_Unique",
			fqbn:  "esp32:esp32:esp32",
			count: 12,
			slots: 4,
			tmpl: func(i int) string {
				return fmt.Sprintf("#include <WiFi.h>\n#include <WebServer.h>\n#include <Wire.h>\n#include <SPI.h>\n#include <Preferences.h>\n#include <LittleFS.h>\nWebServer srv(80);\nPreferences prefs;\nvoid setup(){Serial.begin(115200);Wire.begin();SPI.begin();prefs.begin(\"app%d\");LittleFS.begin();WiFi.mode(WIFI_STA);srv.begin();}\nvoid loop(){srv.handleClient();delay(%d);}\n", i, 10+i)
			},
		},
	}

	for _, s := range suites {
		t.Run(s.name, func(t *testing.T) {
			jobsCh := make(chan int, s.count)
			for i := 0; i < s.count; i++ {
				jobsCh <- i
			}
			close(jobsCh)

			var (
				wg        sync.WaitGroup
				mu        sync.Mutex
				durations []int64
				uniqueSHA = make(map[string]bool)
				fpHits    atomic.Int32
				errs      atomic.Int32
			)

			wallStart := time.Now()
			for w := 0; w < s.slots; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for idx := range jobsCh {
						in, err := boards.ValidateAndNormalize(s.fqbn, nil, s.tmpl(idx), nil)
						if err != nil {
							errs.Add(1)
							continue
						}
						out, err := runner.Compile(context.Background(), CompileInput{
							JobID: fmt.Sprintf("bench-%s-%03d", in.Spec.Chip, idx),
							Input: in,
						})
						if err != nil {
							t.Errorf("compile %s #%d failed: %v", s.name, idx, err)
							errs.Add(1)
							continue
						}
						if out.FastPath {
							fpHits.Add(1)
						}
						mu.Lock()
						durations = append(durations, out.CompileTime.Milliseconds())
						uniqueSHA[out.SHA256] = true
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			wall := time.Since(wallStart)

			if errs.Load() != 0 {
				t.Fatalf("%s had %d failures", s.name, errs.Load())
			}
			if int(fpHits.Load()) != s.count {
				t.Fatalf("%s expected %d fastpath hits, got %d", s.name, s.count, fpHits.Load())
			}
			if len(uniqueSHA) != s.count {
				t.Fatalf("%s expected %d unique firmware SHA-256s, got %d", s.name, s.count, len(uniqueSHA))
			}

			sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
			p50 := durations[len(durations)/2]
			p95 := durations[(len(durations)*95)/100]
			throughput := float64(s.count) / wall.Seconds()
			t.Logf("BENCH PASS [%s]: %d/%d unique | fastpath=%d | wall=%.2fs | throughput=%.2f/s (%.1f/min) | P50=%dms P95=%dms",
				s.name, s.count, s.count, fpHits.Load(), wall.Seconds(), throughput, throughput*60, p50, p95)
		})
	}
}

func TestCompletionVisibleWithoutSSEAndBounded(t *testing.T) {
	r := &Runner{cfg: RunnerConfig{MaxLogBytes: 64}}
	var event string
	in := CompileInput{OnLogLine: func(s string) { event = s }}
	res := sandbox.ExecResult{Logs: "warning", LogTotalBytes: 7}
	r.recordCompletion(in, &res, "Split-Link", "[pch=warm]")
	if event != "Split-Link [pch=warm]" || res.Logs != "warning\n"+event+"\n" || res.LogTruncated || int64(len(res.Logs)) != res.LogTotalBytes {
		t.Fatalf("event %q result %+v", event, res)
	}
	previous := res.Logs
	in.Limits.MaxLogBytes = len(previous)
	r.recordCompletion(in, &res, "summary", "")
	if !res.LogTruncated || res.Logs != previous || event != "summary" || res.LogTotalBytes != int64(len(previous)+8) {
		t.Fatal("diagnostics exceeded log limit")
	}
}
