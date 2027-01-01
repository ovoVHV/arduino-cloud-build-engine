package compiler

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestSplitBoardOptionsAndResolvePackaging_S3QIO120(t *testing.T) {
	compileOpts, packOpts := splitBoardOptions("esp32s3", map[string]string{
		"FlashMode":       "qio120",
		"FlashSize":       "16M",
		"PartitionScheme": "app3M_fat9M_16MB",
		"UploadSpeed":     "921600",
	})
	if len(compileOpts) != 2 || compileOpts["PartitionScheme"] != "app3M_fat9M_16MB" || compileOpts["FlashSize"] != "16M" {
		t.Fatalf("expected partition-specific profile, got %v", compileOpts)
	}
	if packOpts["FlashMode"] != "qio120" || packOpts["FlashSize"] != "16M" || packOpts["PartitionScheme"] != "app3M_fat9M_16MB" {
		t.Fatalf("unexpected packOpts: %v", packOpts)
	}

	prof := &FastPathProfile{
		Chip:      "esp32s3",
		BootMode:  "qio",
		BootFreq:  "80m",
		FlashMode: "dio",
		FlashFreq: "80m",
		FlashSize: "4MB",
	}
	bootMode, bootFreq, flashMode, flashFreq, flashSize := resolveESPPackagingParams(prof, packOpts)
	if bootMode != "qio" || bootFreq != "120m" || flashMode != "dio" || flashFreq != "80m" || flashSize != "16MB" {
		t.Fatalf("resolveESPPackagingParams(qio120) = (%s,%s,%s,%s,%s), want (qio,120m,dio,80m,16MB)",
			bootMode, bootFreq, flashMode, flashFreq, flashSize)
	}

	// dio and opi on S3 change SDK memory_type and must stay in compileOpts.
	for _, mode := range []string{"dio", "opi"} {
		cOpts, pOpts := splitBoardOptions("esp32s3", map[string]string{"FlashMode": mode})
		if cOpts["FlashMode"] != mode || len(pOpts) != 0 {
			t.Fatalf("S3 FlashMode=%s: compileOpts=%v packOpts=%v, want FlashMode in compileOpts only", mode, cOpts, pOpts)
		}
	}

	// Combining S3 qio120 with PSRAM=opi routes PSRAM to compileOpts and qio120 to packOpts.
	cOpts, pOpts := splitBoardOptions("esp32s3", map[string]string{"FlashMode": "qio120", "PSRAM": "opi"})
	if len(cOpts) != 1 || cOpts["PSRAM"] != "opi" || pOpts["FlashMode"] != "qio120" {
		t.Fatalf("S3 qio120+PSRAM=opi split mismatch: compileOpts=%v packOpts=%v", cOpts, pOpts)
	}
}

func TestPureMacroOverrideAndSplit(t *testing.T) {
	validCases := []struct {
		k, v, wantName, wantVal string
	}{
		{"CPUFreq", "80", "F_CPU", "80000000L"},
		{"CPUFreq", "120", "F_CPU", "120000000L"},
		{"LoopCore", "0", "ARDUINO_RUNNING_CORE", "0"},
		{"EventsCore", "0", "ARDUINO_EVENT_RUNNING_CORE", "0"},
		{"CDCOnBoot", "cdc", "ARDUINO_USB_CDC_ON_BOOT", "1"},
		{"CDCOnBoot", "default", "ARDUINO_USB_CDC_ON_BOOT", "0"},
		{"USBMode", "default", "ARDUINO_USB_MODE", "0"},
		{"USBMode", "hwcdc", "ARDUINO_USB_MODE", "1"},
		{"MSCOnBoot", "msc", "ARDUINO_USB_MSC_ON_BOOT", "1"},
		{"DFUOnBoot", "dfu", "ARDUINO_USB_DFU_ON_BOOT", "1"},
		{"DebugLevel", "none", "CORE_DEBUG_LEVEL", "0"},
		{"DebugLevel", "warn", "CORE_DEBUG_LEVEL", "2"},
		{"DebugLevel", "info", "CORE_DEBUG_LEVEL", "3"},
		{"DebugLevel", "verbose", "CORE_DEBUG_LEVEL", "5"},
	}
	for _, tc := range validCases {
		name, val, ok := pureMacroOverrideFlag(tc.k, tc.v)
		if !ok || name != tc.wantName || val != tc.wantVal {
			t.Fatalf("pureMacroOverrideFlag(%q,%q) = (%q,%q,%v), want (%q,%q,true)",
				tc.k, tc.v, name, val, ok, tc.wantName, tc.wantVal)
		}
	}

	// SDK/codegen options and invalid values MUST NEVER be classified as pure-macro options.
	for _, tc := range [][2]string{
		{"PSRAM", "opi"},
		{"PSRAM", "enabled"},
		{"ZigbeeMode", "ed_debug"},
		{"MatterNetwork", "thread"},
		{"DebugLevel", "invalid"},
		{"FlashMode", "opi"},
		{"cpu", "atmega168"},
		{"CPUFreq", "0"},
		{"CPUFreq", "fast"},
	} {
		if _, _, ok := pureMacroOverrideFlag(tc[0], tc[1]); ok {
			t.Fatalf("pureMacroOverrideFlag(%q,%q) unexpectedly returned true", tc[0], tc[1])
		}
	}

	sdkOpts, macroOpts := splitSDKAndMacroOpts(map[string]string{
		"PSRAM":      "opi",
		"CPUFreq":    "160",
		"CDCOnBoot":  "cdc",
		"DebugLevel": "info",
	})
	if !reflect.DeepEqual(sdkOpts, map[string]string{"PSRAM": "opi"}) {
		t.Fatalf("unexpected sdkOpts: %v", sdkOpts)
	}
	if !reflect.DeepEqual(macroOpts, map[string]string{"CPUFreq": "160", "CDCOnBoot": "cdc", "DebugLevel": "info"}) {
		t.Fatalf("unexpected macroOpts: %v", macroOpts)
	}

	specS3, _ := boards.Lookup("esp32:esp32:esp32s3")
	specClassic, _ := boards.Lookup("esp32:esp32:esp32")
	if !canIncrementalDeriveLibraries(specS3, map[string]string{"PSRAM": "opi", "CDCOnBoot": "cdc"}) {
		t.Fatal("expected S3 PSRAM=opi+CDCOnBoot=cdc to allow incremental library derivation")
	}
	if canIncrementalDeriveLibraries(specClassic, map[string]string{"PSRAM": "enabled"}) {
		t.Fatal("expected Classic ESP32 PSRAM=enabled to stay blocked from incremental library derivation")
	}
	if canIncrementalDeriveLibraries(specS3, map[string]string{"FlashMode": "opi"}) {
		t.Fatal("expected S3 FlashMode=opi to stay blocked from incremental library derivation")
	}
}

func TestPatchMacroCompilerArgsAndDefines(t *testing.T) {
	orig := []string{
		"-I{{SKETCH_DIR}}",
		"-DF_CPU=240000000L",
		`-DARDUINO_FQBN="esp32:esp32:esp32s3"`,
		"-DARDUINO_USB_CDC_ON_BOOT=0",
		"-c", "{{SRC_FILE}}", "-o", "{{OBJ_FILE}}",
	}
	overrides := map[string]string{
		"F_CPU":                   "160000000L",
		"ARDUINO_USB_CDC_ON_BOOT": "1",
		"ARDUINO_RUNNING_CORE":    "0",
	}
	fqbn := "esp32:esp32:esp32s3:CDCOnBoot=cdc,CPUFreq=160,LoopCore=0"
	patched := patchMacroCompilerArgs(orig, overrides, fqbn)

	joined := strings.Join(patched, " ")
	for _, want := range []string{
		"-DF_CPU=160000000L",
		`-DARDUINO_FQBN="` + fqbn + `"`,
		"-DARDUINO_USB_CDC_ON_BOOT=1",
		"-DARDUINO_RUNNING_CORE=0",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("patched args missing %s: %v", want, patched)
		}
	}
	if strings.Contains(joined, "240000000L") {
		t.Fatalf("old F_CPU value leaked into patched args: %v", patched)
	}
	// Inserted missing macro must appear before -c / {{SRC_FILE}}.
	cIdx, rcIdx := -1, -1
	for i, a := range patched {
		if a == "-c" {
			cIdx = i
		}
		if a == "-DARDUINO_RUNNING_CORE=0" {
			rcIdx = i
		}
	}
	if rcIdx < 0 || cIdx < 0 || rcIdx > cIdx {
		t.Fatalf("expected inserted macro before -c: rcIdx=%d cIdx=%d args=%v", rcIdx, cIdx, patched)
	}

	defs := patchDefinesList([]string{
		"ESP32",
		"F_CPU=240000000L",
		`ARDUINO_FQBN="esp32:esp32:esp32s3"`,
		"ARDUINO_USB_CDC_ON_BOOT=0",
	}, overrides, fqbn)
	wantDefs := []string{
		`ARDUINO_FQBN="` + fqbn + `"`,
		"ARDUINO_RUNNING_CORE=0",
		"ARDUINO_USB_CDC_ON_BOOT=1",
		"ESP32",
		"F_CPU=160000000L",
	}
	if !reflect.DeepEqual(defs, wantDefs) {
		t.Fatalf("patchDefinesList() = %v, want %v", defs, wantDefs)
	}
}

func TestFindAffectedCoreSources(t *testing.T) {
	coreDir := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(coreDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Umbrella headers (excluded from seeding)
	write("Arduino.h", "#pragma once\n#include \"esp32-hal.h\"\n#include \"HardwareSerial.h\"\n")
	write("esp32-hal.h", "#ifndef F_CPU\n#define F_CPU 240000000L\n#endif\n#ifndef ARDUINO_RUNNING_CORE\n#define ARDUINO_RUNNING_CORE 1\n#endif\n")
	// Specific subsystem headers
	write("HardwareSerial.h", "#if ARDUINO_USB_CDC_ON_BOOT\n#define Serial USBSerial\n#endif\n")
	write("HWCDC.h", "#include \"HardwareSerial.h\"\n")
	write("USB.h", "#if ARDUINO_USB_MODE == 0\nextern int usb_on;\n#endif\n")
	// Core sources
	write("main.cpp", "#include \"Arduino.h\"\nvoid app_main(){ int f = F_CPU; int c = ARDUINO_RUNNING_CORE; }\n")
	write("chip-debug-report.cpp", "#include \"Arduino.h\"\nconst char* fqbn = ARDUINO_FQBN;\n")
	write("wiring_pulse.c", "#include \"Arduino.h\"\nunsigned long f(){ return clockCyclesToMicroseconds(10); }\n")
	write("HWCDC.cpp", "#include \"HWCDC.h\"\n")
	write("HardwareSerial.cpp", "#include \"HardwareSerial.h\"\n")
	write("USB.cpp", "#include \"USB.h\"\n")
	write("uses_serial_only_via_arduino.cpp", "#include \"Arduino.h\"\nvoid dbg(){ Serial.println(1); }\n")
	write("unrelated.cpp", "#include \"Arduino.h\"\nint add(int a, int b){ return a + b; }\n")

	members := map[string]bool{
		"main.cpp.o":                         true,
		"chip-debug-report.cpp.o":            true,
		"wiring_pulse.c.o":                   true,
		"HWCDC.cpp.o":                        true,
		"HardwareSerial.cpp.o":               true,
		"USB.cpp.o":                          true,
		"uses_serial_only_via_arduino.cpp.o": true,
		"unrelated.cpp.o":                    true,
	}

	// Case 1: CPUFreq (F_CPU) hits ONLY main.cpp, chip-debug-report.cpp, wiring_pulse.c.
	aff, ok := findAffectedCoreSources(coreDir, []string{"F_CPU"}, members)
	if !ok {
		t.Fatal("findAffectedCoreSources(F_CPU) returned ok=false")
	}
	gotNames := make([]string, len(aff))
	for i, p := range aff {
		gotNames[i] = filepath.Base(p)
	}
	wantFCPU := []string{"chip-debug-report.cpp", "main.cpp", "wiring_pulse.c"}
	if !reflect.DeepEqual(gotNames, wantFCPU) {
		t.Fatalf("F_CPU affected = %v, want %v", gotNames, wantFCPU)
	}

	// Case 2: CDCOnBoot hits HardwareSerial/HWCDC/uses_serial_only_via_arduino + chip-debug-report,
	// without dragging unrelated.cpp or wiring_pulse.c.
	affUSB, ok := findAffectedCoreSources(coreDir, []string{"ARDUINO_USB_CDC_ON_BOOT"}, members)
	if !ok {
		t.Fatal("findAffectedCoreSources(CDCOnBoot) returned ok=false")
	}
	gotUSB := make([]string, len(affUSB))
	for i, p := range affUSB {
		gotUSB[i] = filepath.Base(p)
	}
	for _, mustInclude := range []string{"HWCDC.cpp", "HardwareSerial.cpp", "chip-debug-report.cpp", "uses_serial_only_via_arduino.cpp"} {
		if !containsStr(gotUSB, mustInclude) {
			t.Fatalf("CDCOnBoot affected missing %s: %v", mustInclude, gotUSB)
		}
	}
	for _, mustExclude := range []string{"unrelated.cpp", "wiring_pulse.c"} {
		if containsStr(gotUSB, mustExclude) {
			t.Fatalf("CDCOnBoot affected unexpectedly dragged in %s: %v", mustExclude, gotUSB)
		}
	}

	// Case 3: Fail-closed when core.a has an unknown member outside cores/esp32.
	membersWithExtra := make(map[string]bool, len(members)+1)
	for k, v := range members {
		membersWithExtra[k] = v
	}
	membersWithExtra["variant_extra.cpp.o"] = true
	if _, ok := findAffectedCoreSources(coreDir, []string{"F_CPU"}, membersWithExtra); ok {
		t.Fatal("expected fail-closed ok=false when archive has member outside cores/esp32")
	}
}

func TestPlanDynamicBasePCH(t *testing.T) {
	base := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32c5")
	if !ok {
		t.Fatal("missing esp32c5 spec")
	}
	coreRoot := filepath.Join(base, spec.PlatSubdir, "3.3.13", "libraries")
	for _, cl := range []struct{ dir, hdr string }{
		{"Wire", "Wire.h"},
		{"SPI", "SPI.h"},
		{"Preferences", "Preferences.h"},
		{"WiFi", "WiFi.h"},
		{"HTTPClient", "HTTPClient.h"},
		{"WebServer", "WebServer.h"},
	} {
		p := filepath.Join(coreRoot, cl.dir, "src", cl.hdr)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#pragma once\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	resolved := &ResolvedLibraries{}

	// 1. Static profile with CorePCHHeader already present -> returns nil (uses static core.h.gch).
	staticProf := &FastPathProfile{
		Chip:          "esp32c5",
		CompilerBin:   "/bin/g++",
		CompileArgs:   []string{"-DF_CPU=240000000L", "-c", "{{SRC_FILE}}", "-o", "{{OBJ_FILE}}"},
		CorePCHHeader: "/opt/core.h",
	}
	if p := planDynamicBasePCH(staticProf, spec, map[string]string{"sketch.ino": "void setup(){} void loop(){}"}, reg, resolved, false); p != nil {
		t.Fatalf("expected nil plan when static CorePCHHeader is set, got %+v", p)
	}

	// 2. Dynamic profile (CorePCHHeader == "") with basic sketch -> core tier Arduino.h PCH.
	dynProf80 := &FastPathProfile{
		Chip:        "esp32c5",
		CompilerBin: "/bin/g++",
		CompileArgs: []string{"-DF_CPU=80000000L", "-c", "{{SRC_FILE}}", "-o", "{{OBJ_FILE}}"},
	}
	dynProf120 := &FastPathProfile{
		Chip:        "esp32c5",
		CompilerBin: "/bin/g++",
		CompileArgs: []string{"-DF_CPU=120000000L", "-c", "{{SRC_FILE}}", "-o", "{{OBJ_FILE}}"},
	}
	plainFiles := map[string]string{"sketch.ino": "#include <Arduino.h>\nvoid setup(){} void loop(){}"}
	plan80 := planDynamicBasePCH(dynProf80, spec, plainFiles, reg, resolved, false)
	if plan80 == nil || plan80.Tier != "core" || !reflect.DeepEqual(plan80.Headers, []string{"Arduino.h"}) {
		t.Fatalf("unexpected core plan80: %+v", plan80)
	}
	plan120 := planDynamicBasePCH(dynProf120, spec, plainFiles, reg, resolved, false)
	if plan120 == nil || plan120.CacheKey == plan80.CacheKey {
		t.Fatalf("expected distinct dynamic base PCH cache keys per profile sig: %q vs %q", plan80.CacheKey, plan120.CacheKey)
	}

	// 3. Dynamic profile with WiFi.h sketch -> wifi tier PCH.
	wifiFiles := map[string]string{"sketch.ino": "#include <WiFi.h>\nvoid setup(){} void loop(){}"}
	planWifi := planDynamicBasePCH(dynProf80, spec, wifiFiles, reg, resolved, false)
	if planWifi == nil || planWifi.Tier != "wifi" || !containsStr(planWifi.Headers, "WiFi.h") || !containsStr(planWifi.Headers, "WebServer.h") {
		t.Fatalf("unexpected wifi plan: %+v", planWifi)
	}

	// 4. Pre-include macro guard still suppresses dynamic base PCH.
	macroFiles := map[string]string{"sketch.ino": "#define MY_CFG 1\n#include <WiFi.h>\nvoid setup(){} void loop(){}"}
	if p := planDynamicBasePCH(dynProf80, spec, macroFiles, reg, resolved, false); p != nil {
		t.Fatalf("expected nil plan when pre-include macro present, got %+v", p)
	}
}

func TestInheritSafeBasePrecompiledLibs_USBExcludesSerialLibs(t *testing.T) {
	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	baseProf := &FastPathProfile{
		Chip: spec.Chip,
		PrecompiledLibs: map[string]PrecompiledLibEntry{
			"core:Wire":     {Scope: "core", DirName: "Wire"},
			"core:SPI":      {Scope: "core", DirName: "SPI"},
			"core:LittleFS": {Scope: "core", DirName: "LittleFS"},
			"core:BLE":      {Scope: "core", DirName: "BLE"},
			"core:WiFi":     {Scope: "core", DirName: "WiFi"},
			"core:Console":  {Scope: "core", DirName: "Console"},
			"core:USB":      {Scope: "core", DirName: "USB"},
			"core:Network":  {Scope: "core", DirName: "Network"},
		},
	}

	// 1. CDCOnBoot=cdc must exclude every Serial/HWCDC-referencing core lib while keeping Wire/SPI/LittleFS.
	gotUSB := inheritSafeBasePrecompiledLibs(baseProf, &boards.NormalizedInput{
		Spec:         spec,
		BoardOptions: map[string]string{"CDCOnBoot": "cdc"},
	})
	for _, mustDrop := range []string{"core:BLE", "core:WiFi", "core:Console", "core:USB"} {
		if _, exists := gotUSB[mustDrop]; exists {
			t.Fatalf("CDCOnBoot=cdc must exclude %s from inherited base precompiled libs", mustDrop)
		}
	}
	for _, mustKeep := range []string{"core:Wire", "core:SPI", "core:LittleFS", "core:Network"} {
		if _, exists := gotUSB[mustKeep]; !exists {
			t.Fatalf("CDCOnBoot=cdc unexpectedly dropped %s", mustKeep)
		}
	}

	// 2. CPUFreq + LoopCore safely keep BLE, WiFi, Wire, SPI, Network.
	gotFreq := inheritSafeBasePrecompiledLibs(baseProf, &boards.NormalizedInput{
		Spec:         spec,
		BoardOptions: map[string]string{"CPUFreq": "160", "LoopCore": "0"},
	})
	if len(gotFreq) != len(baseProf.PrecompiledLibs) {
		t.Fatalf("CPUFreq+LoopCore inherited %d libs, want %d", len(gotFreq), len(baseProf.PrecompiledLibs))
	}

	// 3. EventsCore=0 must exclude core:Network.
	gotEv := inheritSafeBasePrecompiledLibs(baseProf, &boards.NormalizedInput{
		Spec:         spec,
		BoardOptions: map[string]string{"EventsCore": "0"},
	})
	if _, exists := gotEv["core:Network"]; exists {
		t.Fatal("EventsCore=0 must exclude core:Network")
	}
}

func TestCanInheritBaseThirdPartyLib_TransitiveCoreDep(t *testing.T) {
	base := t.TempDir()
	spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	write := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Core lib referencing ARDUINO_EVENT_RUNNING_CORE in its header
	write(filepath.Join(spec.PlatSubdir, "4.0.0", "libraries", "Network", "src", "Network.h"),
		"#pragma once\nstatic inline int netCore(){ return ARDUINO_EVENT_RUNNING_CORE; }\n")
	// User lib clean itself, but depends on core:Network via include flags
	write("user/libraries/MyNetWrapper/library.properties", "name=MyNetWrapper\narchitectures=*\n")
	write("user/libraries/MyNetWrapper/src/MyNetWrapper.h", "#pragma once\n#include <Network.h>\nint wrapNet();\n")
	write("user/libraries/MyNetWrapper/src/MyNetWrapper.cpp", "#include \"MyNetWrapper.h\"\nint wrapNet(){ return netCore(); }\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	userLib := reg.ByKey["user:MyNetWrapper"]
	coreNet := reg.ByKey["core:Network"]
	if userLib == nil || coreNet == nil {
		t.Fatalf("missing test libs: user=%v core=%v", userLib, coreNet)
	}

	baseProf := &FastPathProfile{
		Chip:         spec.Chip,
		CompilerBin:  "/bin/g++",
		CCompilerBin: "/bin/gcc",
		CompileArgs:  []string{"-Os", "-DARDUINO_EVENT_RUNNING_CORE=1", "-DF_CPU=240000000L"},
		CCompileArgs: []string{"-Os", "-DARDUINO_EVENT_RUNNING_CORE=1", "-DF_CPU=240000000L"},
	}
	dynEvProf := &FastPathProfile{
		Chip:         spec.Chip,
		CompilerBin:  "/bin/g++",
		CCompilerBin: "/bin/gcc",
		CompileArgs:  []string{"-Os", "-DARDUINO_EVENT_RUNNING_CORE=0", "-DF_CPU=240000000L"},
		CCompileArgs: []string{"-Os", "-DARDUINO_EVENT_RUNNING_CORE=0", "-DF_CPU=240000000L"},
	}
	dynFreqProf := &FastPathProfile{
		Chip:         spec.Chip,
		CompilerBin:  "/bin/g++",
		CCompilerBin: "/bin/gcc",
		CompileArgs:  []string{"-Os", "-DARDUINO_EVENT_RUNNING_CORE=1", "-DF_CPU=160000000L"},
		CCompileArgs: []string{"-Os", "-DARDUINO_EVENT_RUNNING_CORE=1", "-DF_CPU=160000000L"},
	}

	ownInc := []string{"-I" + userLib.IncludeDir, "-I" + coreNet.IncludeDir}
	// Under EventsCore=0, transitive core:Network mentions ARDUINO_EVENT_RUNNING_CORE -> MUST NOT inherit!
	if canInheritBaseThirdPartyLib(baseProf, dynEvProf, spec, map[string]string{"EventsCore": "0"}, userLib, ownInc, reg) {
		t.Fatal("expected fail-closed false when transitive core dep references ARDUINO_EVENT_RUNNING_CORE")
	}
	// Under CPUFreq=160, neither userLib nor core:Network references F_CPU -> safe to inherit!
	if !canInheritBaseThirdPartyLib(baseProf, dynFreqProf, spec, map[string]string{"CPUFreq": "160"}, userLib, ownInc, reg) {
		t.Fatal("expected safe true when neither userLib nor its core dep references F_CPU")
	}
}

func TestPerObjectLibraryAnalysisAndHeaderOnlyDepScan(t *testing.T) {
	base := t.TempDir()
	spec, _ := boards.Lookup("esp32:esp32:esp32c3")
	write := func(rel, body string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Dependency library BusIO: header is clean, ONLY its .cpp references F_CPU!
	write("user/libraries/FakeBusIO/library.properties", "name=FakeBusIO\narchitectures=*\n")
	write("user/libraries/FakeBusIO/src/FakeBusIO.h", "#pragma once\nint busInit();\n")
	write("user/libraries/FakeBusIO/src/FakeBusIO_I2C.cpp", "#include \"FakeBusIO.h\"\nint busInit(){ return (int)F_CPU; }\n")
	write("user/libraries/FakeBusIO/src/FakeBusIO_SPI.cpp", "#include \"FakeBusIO.h\"\nint busSpi(){ return 1; }\n")

	// Dependent library GFX: includes FakeBusIO.h, zero F_CPU references anywhere!
	write("user/libraries/FakeGFX2/library.properties", "name=FakeGFX2\narchitectures=*\n")
	write("user/libraries/FakeGFX2/src/FakeGFX2.h", "#pragma once\n#include <FakeBusIO.h>\nvoid draw();\n")
	write("user/libraries/FakeGFX2/src/FakeGFX2.cpp", "#include \"FakeGFX2.h\"\nvoid draw(){ busInit(); }\n")

	// U8g2-style multi-file library: ONLY 1 of 4 source files references F_CPU!
	write("user/libraries/FakeU8/library.properties", "name=FakeU8\narchitectures=*\n")
	write("user/libraries/FakeU8/src/FakeU8.h", "#pragma once\nvoid u8init();\n")
	write("user/libraries/FakeU8/src/a_u8x8lib.cpp", "#include \"FakeU8.h\"\nvoid u8init(){ volatile long x = F_CPU; (void)x; }\n")
	write("user/libraries/FakeU8/src/b_font1.c", "const unsigned char f1[] = {1,2,3};\n")
	write("user/libraries/FakeU8/src/c_font2.c", "const unsigned char f2[] = {4,5,6};\n")
	write("user/libraries/FakeU8/src/d_drv.c", "int drv(){ return 7; }\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	busLib := reg.ByKey["user:FakeBusIO"]
	gfxLib := reg.ByKey["user:FakeGFX2"]
	u8Lib := reg.ByKey["user:FakeU8"]

	baseProf := &FastPathProfile{
		Chip: spec.Chip, CompilerBin: "/bin/g++", CCompilerBin: "/bin/gcc",
		CompileArgs: []string{"-Os", "-DF_CPU=160000000L"}, CCompileArgs: []string{"-Os", "-DF_CPU=160000000L"},
	}
	dynProf := &FastPathProfile{
		Chip: spec.Chip, CompilerBin: "/bin/g++", CCompilerBin: "/bin/gcc",
		CompileArgs: []string{"-Os", "-DF_CPU=40000000L"}, CCompileArgs: []string{"-Os", "-DF_CPU=40000000L"},
	}
	opts := map[string]string{"CPUFreq": "40"}

	// 1. GFX depends on BusIO whose .cpp (not .h) uses F_CPU -> GFX MUST still be 100% safe to inherit!
	gfxInc := []string{"-I" + gfxLib.IncludeDir, "-I" + busLib.IncludeDir}
	if !canInheritBaseThirdPartyLib(baseProf, dynProf, spec, opts, gfxLib, gfxInc, reg) {
		t.Fatal("expected FakeGFX2 to inherit cleanly when dependency FakeBusIO only uses F_CPU in its .cpp")
	}
	affGFX, ok := findAffectedLibrarySources(baseProf, dynProf, spec, opts, gfxLib, gfxInc, reg)
	if !ok || len(affGFX) != 0 {
		t.Fatalf("expected 0 affected sources for FakeGFX2, got ok=%v idx=%v", ok, affGFX)
	}

	// 2. BusIO itself has 1/2 files affected -> NOT full inherit, returns exact index of FakeBusIO_I2C.cpp!
	affBus, ok := findAffectedLibrarySources(baseProf, dynProf, spec, opts, busLib, []string{"-I" + busLib.IncludeDir}, reg)
	if !ok || len(affBus) != 1 || filepath.Base(busLib.SourceFiles[affBus[0]]) != "FakeBusIO_I2C.cpp" {
		t.Fatalf("expected only FakeBusIO_I2C.cpp affected, got ok=%v idx=%v", ok, affBus)
	}

	// 3. U8g2-style library has 1/4 files affected (a_u8x8lib.cpp), leaving 3/4 untouched!
	affU8, ok := findAffectedLibrarySources(baseProf, dynProf, spec, opts, u8Lib, []string{"-I" + u8Lib.IncludeDir}, reg)
	if !ok || len(affU8) != 1 || filepath.Base(u8Lib.SourceFiles[affU8[0]]) != "a_u8x8lib.cpp" {
		t.Fatalf("expected only a_u8x8lib.cpp affected, got ok=%v idx=%v", ok, affU8)
	}

	// 4. Member matching handles numbered archive/obj names uniquely and rejects duplicates.
	m, ok := matchLibSourceToMember("/src/U8x8lib.cpp", 0, []string{"000_U8x8lib.cpp.o", "001_u8g2_fonts.c.o"})
	if !ok || m != "000_U8x8lib.cpp.o" {
		t.Fatalf("matchLibSourceToMember exact = (%q,%v)", m, ok)
	}
	m2, ok := matchLibSourceToMember("/src/BLEUtils.cpp", 5, []string{"001_BLE2902.cpp.o", "019_BLEUtils.cpp.o"})
	if !ok || m2 != "019_BLEUtils.cpp.o" {
		t.Fatalf("matchLibSourceToMember stripped = (%q,%v)", m2, ok)
	}
	if _, ok := matchLibSourceToMember("/src/dup.cpp", 9, []string{"001_dup.cpp.o", "002_dup.cpp.o"}); ok {
		t.Fatal("expected matchLibSourceToMember to reject duplicate basenames")
	}
}

func TestDynamicSplitLinkHelpers(t *testing.T) {
	// 1. patchSplitSectionsLD injects +0x30000 IROM, +0x20000 DROM, and USER_IRAM window cleanly.
	sampleLD := `
  .flash.text : {
    *(.text)
    _instruction_reserved_end = ABSOLUTE(.);
  } > default_code_seg
  .flash.rodata : {
    _rodata_reserved_end = ABSOLUTE(.);
  } > default_rodata_seg
  .iram0.text_end (NOLOAD) : {
    _iram_text_end = ABSOLUTE(.);
  } > iram0_0_seg
`
	patched, err := patchSplitSectionsLD(sampleLD, "esp32s3", 0x2000)
	if err != nil {
		t.Fatalf("patchSplitSectionsLD(esp32s3): %v", err)
	}
	for _, want := range []string{
		"_instruction_reserved_end = ABSOLUTE(. + 0x30000);",
		"_rodata_reserved_end = ABSOLUTE(. + 0x20000);",
		"__acbe_user_iram_start = ABSOLUTE(.);",
		". += 0x2000;",
		"__acbe_user_iram_end = ABSOLUTE(.);",
	} {
		if !strings.Contains(patched, want) {
			t.Fatalf("patched sections.ld missing %q:\n%s", want, patched)
		}
	}

	// 2. locateStockSectionsLD prefers -L<mem_type> (e.g. qio_opi) over default qio_qspi!
	td := t.TempDir()
	qspiDir := filepath.Join(td, "qio_qspi")
	opiDir := filepath.Join(td, "qio_opi")
	_ = os.MkdirAll(qspiDir, 0o755)
	_ = os.MkdirAll(opiDir, 0o755)
	_ = os.WriteFile(filepath.Join(qspiDir, "sections.ld"), []byte("qspi"), 0o644)
	_ = os.WriteFile(filepath.Join(opiDir, "sections.ld"), []byte("opi"), 0o644)
	opiProf := &FastPathProfile{
		SDKDir:   td,
		LinkArgs: []string{"-L" + opiDir, "-Tsections.ld"},
	}
	if got := locateStockSectionsLD(opiProf); got != filepath.Join(opiDir, "sections.ld") {
		t.Fatalf("locateStockSectionsLD(opi) = %q, want qio_opi/sections.ld", got)
	}

	// 3. Eligibility & tier selection
	s3Spec, _ := boards.Lookup("esp32:esp32:esp32s3")
	if !canBuildDynamicSplitLink(s3Spec, map[string]string{"PSRAM": "opi", "CPUFreq": "160"}, "core") {
		t.Fatal("expected S3 PSRAM=opi+CPUFreq=160 eligible for dynamic splitlink")
	}
	if canBuildDynamicSplitLink(s3Spec, map[string]string{"ZigbeeMode": "ed"}, "core") {
		t.Fatal("expected ZigbeeMode ineligible for dynamic splitlink")
	}
	if got := desiredDynamicSplitTier(&ResolvedLibraries{Libs: []*LibraryInfo{{Scope: "core", DirName: "BLE"}}}); got != "ble" {
		t.Fatalf("desiredDynamicSplitTier(BLE) = %q, want ble", got)
	}
	if got := desiredDynamicSplitTier(&ResolvedLibraries{Libs: []*LibraryInfo{{Scope: "core", DirName: "WiFi"}}}); got != "wifi" {
		t.Fatalf("desiredDynamicSplitTier(WiFi) = %q, want wifi", got)
	}
}
