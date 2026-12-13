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
	if len(compileOpts) != 0 {
		t.Fatalf("expected S3 qio120 + 16M + PartitionScheme to have zero compileOpts, got %v", compileOpts)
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
	}
	for _, tc := range validCases {
		name, val, ok := pureMacroOverrideFlag(tc.k, tc.v)
		if !ok || name != tc.wantName || val != tc.wantVal {
			t.Fatalf("pureMacroOverrideFlag(%q,%q) = (%q,%q,%v), want (%q,%q,true)",
				tc.k, tc.v, name, val, ok, tc.wantName, tc.wantVal)
		}
	}

	// SDK/codegen options MUST NEVER be classified as pure-macro options.
	for _, tc := range [][2]string{
		{"PSRAM", "opi"},
		{"PSRAM", "enabled"},
		{"ZigbeeMode", "ed_debug"},
		{"MatterNetwork", "thread"},
		{"DebugLevel", "verbose"},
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
		"PSRAM":     "opi",
		"CPUFreq":   "160",
		"CDCOnBoot": "cdc",
	})
	if !reflect.DeepEqual(sdkOpts, map[string]string{"PSRAM": "opi"}) {
		t.Fatalf("unexpected sdkOpts: %v", sdkOpts)
	}
	if !reflect.DeepEqual(macroOpts, map[string]string{"CPUFreq": "160", "CDCOnBoot": "cdc"}) {
		t.Fatalf("unexpected macroOpts: %v", macroOpts)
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
