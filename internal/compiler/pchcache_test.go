package compiler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestHasDefineBeforeInclude(t *testing.T) {
	cases := []struct {
		name  string
		src   string
		files map[string]string
		want  bool
	}{
		{
			name: "standard_pin_macros_after_includes_allowed",
			src: `#include <Wire.h>
#include <OneWire.h>
#include <Adafruit_SSD1306.h>

#define ONE_WIRE_BUS 4
#define SCREEN_WIDTH 128
void setup() {}`,
			files: map[string]string{"sketch.ino": ""},
			want:  false,
		},
		{
			name: "config_macro_before_include_blocked",
			src: `#define ARDUINOJSON_ENABLE_COMMENTS 1
#include <ArduinoJson.h>
void setup() {}`,
			files: map[string]string{"sketch.ino": ""},
			want:  true,
		},
		{
			name: "macro_between_two_includes_blocked",
			src: `#include <Wire.h>
#define BLYNK_PRINT Serial
#include <BlynkSimpleEsp32.h>
void setup() {}`,
			files: map[string]string{"sketch.ino": ""},
			want:  true,
		},
		{
			name: "undef_before_include_blocked",
			src: `#undef FOO
#include <U8g2lib.h>
void setup() {}`,
			files: map[string]string{"sketch.ino": ""},
			want:  true,
		},
		{
			name: "local_header_before_system_include_blocked",
			src: `#include "config.h"
#include <U8g2lib.h>
void setup() {}`,
			files: map[string]string{"sketch.ino": "", "config.h": "#define X 1\n"},
			want:  true,
		},
		{
			name: "local_header_only_allowed",
			src: `#include "math_helper.h"
void setup() {}`,
			files: map[string]string{"sketch.ino": "", "math_helper.h": "#pragma once\n"},
			want:  false,
		},
		{
			name: "define_in_comment_ignored",
			src: `// #define FOO 1
/* #define BAR 2 */
#include <U8g2lib.h>
#define LED_PIN 2
void setup() {}`,
			files: map[string]string{"sketch.ino": ""},
			want:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasDefineBeforeInclude(tc.src, tc.files); got != tc.want {
				t.Fatalf("hasDefineBeforeInclude() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHasIncludeGuard(t *testing.T) {
	td := t.TempDir()
	mk := func(name, body string) string {
		p := filepath.Join(td, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if !hasIncludeGuard(mk("pragma.h", "// banner\n#pragma once\nint x;\n")) {
		t.Fatal("expected #pragma once to pass")
	}
	if !hasIncludeGuard(mk("ifndef.h", "/* license */\n#ifndef U8G2LIB_HH\n#define U8G2LIB_HH\nclass U8G2 {};\n#endif\n")) {
		t.Fatal("expected #ifndef/#define guard to pass")
	}
	if !hasIncludeGuard(mk("ifnotdef.h", "#if !defined(FOO_H)\n#define FOO_H\n#endif\n")) {
		t.Fatal("expected #if !defined() guard to pass")
	}
	if hasIncludeGuard(mk("unguarded.h", "extern int unguarded_x;\n")) {
		t.Fatal("expected unguarded header to fail")
	}
}

func TestPlanDynamicHeavyPCH_SupersetReuseAndOneHop(t *testing.T) {
	base := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32c3")
	if !ok {
		t.Fatal("missing esp32c3 spec")
	}
	writeFile := func(rel, content string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Minimal bundled core libraries
	coreRoot := filepath.Join(spec.PlatSubdir, "4.0.0", "libraries")
	for _, cl := range []struct{ dir, hdr string }{
		{"Wire", "Wire.h"},
		{"SPI", "SPI.h"},
		{"Preferences", "Preferences.h"},
		{"WiFi", "WiFi.h"},
		{"HTTPClient", "HTTPClient.h"},
		{"WebServer", "WebServer.h"},
	} {
		writeFile(filepath.Join(coreRoot, cl.dir, "src", cl.hdr), "#pragma once\n")
	}

	// Heavy third-party display lib (>64 KiB non-font header)
	bigPad := strings.Repeat("extern int sym_placeholder;\n", 3000) // ~84 KiB
	writeFile("user/libraries/FakeU8g2/library.properties", "name=FakeU8g2\narchitectures=*\n")
	writeFile("user/libraries/FakeU8g2/src/FakeU8g2.h", "#ifndef FAKE_U8G2_H\n#define FAKE_U8G2_H\n"+bigPad+"#endif\n")

	// Heavy GFX base lib (>64 KiB) + lightweight wrapper display lib (SSD1306-style 1-hop)
	writeFile("user/libraries/FakeGFX/library.properties", "name=FakeGFX\narchitectures=*\n")
	writeFile("user/libraries/FakeGFX/src/FakeGFX.h", "#pragma once\n"+bigPad)
	writeFile("user/libraries/FakeOLED/library.properties", "name=FakeOLED\narchitectures=*\n")
	writeFile("user/libraries/FakeOLED/src/FakeOLED.h", "/* banner */\n#ifndef _FAKE_OLED_H_\n#define _FAKE_OLED_H_\n#include <FakeGFX.h>\n#endif\n")
	writeFile("user/libraries/FakeTFT/library.properties", "name=FakeTFT\narchitectures=*\n")
	writeFile("user/libraries/FakeTFT/src/FakeTFT.h", "#ifndef _FAKE_TFT_H_\n#define _FAKE_TFT_H_\n#include <FakeGFX.h>\n#ifdef NEVER_DEFINED_MACRO\n#include <FakeU8g2.h>\n#endif\n#endif\n")

	// Lightweight sensor libs (<64 KiB) that must NOT fragment the heavy PCH key
	writeFile("user/libraries/FakeDHT/library.properties", "name=FakeDHT\narchitectures=*\n")
	writeFile("user/libraries/FakeDHT/src/FakeDHT.h", "#pragma once\nint readDHT();\n")
	writeFile("user/libraries/FakeBME/library.properties", "name=FakeBME\narchitectures=*\n")
	writeFile("user/libraries/FakeBME/src/FakeBME.h", "#pragma once\nint readBME();\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatalf("DiscoverLibraries: %v", err)
	}
	prof := &FastPathProfile{Chip: "esp32c3", CompilerBin: "/usr/bin/g++", CompileArgs: []string{"-Os"}}

	planFor := func(src string) *dynamicPCHPlan {
		files := map[string]string{"sketch.ino": src}
		res, err := ResolveSketchLibraries(files, prof, spec, reg)
		if err != nil {
			t.Fatalf("ResolveSketchLibraries: %v", err)
		}
		return planDynamicHeavyPCH(prof, spec, files, reg, res, hasDefineBeforeInclude(src, files))
	}

	// 1. Different lightweight sensor paired with FakeU8g2 -> IDENTICAL cacheKey!
	pA := planFor("#include <Wire.h>\n#include <FakeU8g2.h>\n#include <FakeDHT.h>\n#define PIN 4\nvoid setup(){}\n")
	pB := planFor("#include <FakeBME.h>\n#include <FakeU8g2.h>\n#include <Wire.h>\nvoid setup(){}\n")
	if pA == nil || pB == nil {
		t.Fatalf("expected non-nil plans, got pA=%v pB=%v", pA, pB)
	}
	if pA.CacheKey != pB.CacheKey {
		t.Fatalf("expected identical superset PCH cacheKey across lightweight sensors: %s vs %s", pA.CacheKey, pB.CacheKey)
	}
	if pA.Tier != "core" {
		t.Fatalf("expected tier=core, got %s", pA.Tier)
	}

	// 2. 1-hop promotion: FakeOLED and FakeTFT share ONE FakeGFX PCH!
	pOLED := planFor("#include <WiFi.h>\n#include <FakeOLED.h>\nvoid setup(){}\n")
	pTFT := planFor("#include <WiFi.h>\n#include <FakeTFT.h>\n#include <FakeDHT.h>\nvoid setup(){}\n")
	if pOLED == nil || pTFT == nil {
		t.Fatalf("expected non-nil 1-hop GFX plans, got pOLED=%v pTFT=%v", pOLED, pTFT)
	}
	if pOLED.CacheKey != pTFT.CacheKey || pOLED.Tier != "wifi" {
		t.Fatalf("expected shared wifi FakeGFX PCH: %+v vs %+v", pOLED, pTFT)
	}

	// 3. Lightweight-only sketch must NOT build a dynamic PCH.
	if pTiny := planFor("#include <FakeDHT.h>\n#include <FakeBME.h>\nvoid setup(){}\n"); pTiny != nil {
		t.Fatalf("expected nil plan for lightweight-only sketch, got %+v", pTiny)
	}

	// 4. Pre-include #define must disable dynamic PCH (fail-closed).
	if pDef := planFor("#define CUSTOM_CFG 1\n#include <FakeU8g2.h>\nvoid setup(){}\n"); pDef != nil {
		t.Fatalf("expected nil plan when #define precedes #include, got %+v", pDef)
	}

	// 5. Updating FakeU8g2.h must rotate cacheKey immediately.
	writeFile("user/libraries/FakeU8g2/src/FakeU8g2.h", "#ifndef FAKE_U8G2_H\n#define FAKE_U8G2_H\nint v2;\n"+bigPad+"#endif\n")
	reg2, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	filesA := map[string]string{"sketch.ino": "#include <FakeU8g2.h>\nvoid setup(){}\n"}
	res2, _ := ResolveSketchLibraries(filesA, prof, spec, reg2)
	pAfter := planDynamicHeavyPCH(prof, spec, filesA, reg2, res2, false)
	if pAfter == nil || pAfter.CacheKey == pA.CacheKey {
		t.Fatalf("expected cacheKey to rotate after header edit: before=%s after=%v", pA.CacheKey, pAfter)
	}
}

func TestPrunePCHCacheLRU(t *testing.T) {
	parent := t.TempDir()
	mkEntry := func(name string, size int, age time.Duration) string {
		d := filepath.Join(parent, name)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		gch := filepath.Join(d, "combo.h.gch")
		meta := filepath.Join(d, "meta.json")
		_ = os.WriteFile(gch, make([]byte, size), 0o644)
		_ = os.WriteFile(meta, []byte(`{}`), 0o644)
		ts := time.Now().Add(-age)
		_ = os.Chtimes(gch, ts, ts)
		_ = os.Chtimes(meta, ts, ts)
		return d
	}

	old1 := mkEntry("old1", 1000, 30*time.Minute)
	old2 := mkEntry("old2", 1000, 10*time.Minute)
	fresh := mkEntry("fresh", 1000, 30*time.Second) // protected by minPCHEvictAge

	prunePCHCacheLRU(parent, 1500, "fresh")

	if _, err := os.Stat(old1); !os.IsNotExist(err) {
		t.Fatalf("expected oldest entry old1 to be evicted")
	}
	if _, err := os.Stat(old2); !os.IsNotExist(err) {
		t.Fatalf("expected second oldest old2 to be evicted to satisfy cap")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("expected fresh entry to be preserved: %v", err)
	}
}

func TestHeaderDefinePropagationToLibrarySources(t *testing.T) {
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
	wf(filepath.Join(coreRoot, "SPI", "src", "SPI.h"), "#pragma once\n")
	wf(filepath.Join(coreRoot, "Wire", "src", "Wire.h"), "#pragma once\n")

	// Mirror U8g2's exact pattern: header defines U8X8_HAVE_HW_SPI / U8X8_HAVE_HW_I2C,
	// .cpp guards #include <SPI.h> / #include <Wire.h> behind those macros!
	wf("user/libraries/MiniU8/library.properties", "name=MiniU8\narchitectures=*\n")
	wf("user/libraries/MiniU8/src/MiniU8.h", "#ifndef MINI_U8_H\n#define MINI_U8_H\n#ifndef MINI_NO_SPI\n#define MINI_HAVE_SPI\n#endif\n#ifndef MINI_NO_I2C\n#define MINI_HAVE_I2C\n#endif\n#endif\n")
	wf("user/libraries/MiniU8/src/MiniU8.cpp", "#include \"MiniU8.h\"\n#ifdef MINI_HAVE_SPI\n#include <SPI.h>\n#endif\n#ifdef MINI_HAVE_I2C\n#include <Wire.h>\n#endif\n")

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{Chip: "esp32s3", CompilerBin: "/usr/bin/g++", CompileArgs: []string{"-Os"}}
	files := map[string]string{"sketch.ino": "#include <MiniU8.h>\nvoid setup(){}\n"}
	res, err := ResolveSketchLibraries(files, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, l := range res.Libs {
		got[l.Key] = true
	}
	if !got["core:SPI"] || !got["core:Wire"] {
		t.Fatalf("expected core:SPI and core:Wire propagated from MiniU8.h -> MiniU8.cpp, got %v", got)
	}
	ownInc, _, err := ResolveLibraryOwnDeps(reg.ByKey["user:MiniU8"], prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(ownInc, " ")
	if !strings.Contains(joined, "SPI") || !strings.Contains(joined, "Wire") {
		t.Fatalf("expected ResolveLibraryOwnDeps to include SPI & Wire, got %v", ownInc)
	}
}

func TestEnsureDynamicHeavyPCHAsyncMissIsNonBlockingAndBounded(t *testing.T) {
	base := t.TempDir()
	tmp := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32")
	if !ok {
		t.Fatal("missing esp32 spec")
	}
	wf := func(rel, content string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	coreRoot := filepath.Join(spec.PlatSubdir, "4.0.0", "libraries")
	wf(filepath.Join(coreRoot, "WiFi", "src", "WiFi.h"), "#pragma once\n")
	bigPad := strings.Repeat("extern int sym_placeholder;\n", 3000)
	wf("user/libraries/FakeHeavy/library.properties", "name=FakeHeavy\narchitectures=*\n")
	wf("user/libraries/FakeHeavy/src/FakeHeavy.h", "#pragma once\n"+bigPad)

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{Chip: "esp32", CompilerBin: "/nonexistent/g++", CompileArgs: []string{"-Os"}}
	files := map[string]string{"sketch.ino": "#include <WiFi.h>\n#include <FakeHeavy.h>\nvoid setup(){}\n"}
	res, err := ResolveSketchLibraries(files, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	plan := planDynamicHeavyPCH(prof, spec, files, reg, res, false)
	if plan == nil {
		t.Fatal("expected non-nil dynamic PCH plan")
	}

	runner, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: false})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Enqueue 3 distinct heavy PCH warmups + 1 duplicate concurrently while the 1st task blocks:
	//    all callers must return immediately (<200ms), execute strictly serially (maxConcurrent==1),
	//    NEVER drop queued items, deduplicate identical CacheKeys, and drain via WaitPendingMaterializations().
	wf("user/libraries/FakeHeavy2/library.properties", "name=FakeHeavy2\narchitectures=*\n")
	wf("user/libraries/FakeHeavy2/src/FakeHeavy2.h", "#pragma once\n"+bigPad)
	wf("user/libraries/FakeHeavy3/library.properties", "name=FakeHeavy3\narchitectures=*\n")
	wf("user/libraries/FakeHeavy3/src/FakeHeavy3.h", "#pragma once\n"+bigPad)
	reg, err = DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	files2 := map[string]string{"sketch.ino": "#include <WiFi.h>\n#include <FakeHeavy2.h>\nvoid setup(){}\n"}
	files3 := map[string]string{"sketch.ino": "#include <WiFi.h>\n#include <FakeHeavy3.h>\nvoid setup(){}\n"}
	res, _ = ResolveSketchLibraries(files, prof, spec, reg)
	res2, _ := ResolveSketchLibraries(files2, prof, spec, reg)
	res3, _ := ResolveSketchLibraries(files3, prof, spec, reg)
	plan = planDynamicHeavyPCH(prof, spec, files, reg, res, false)

	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	var active atomic.Int32
	var maxActive atomic.Int32
	var mu sync.Mutex
	var executed []string
	var once sync.Once

	pchQueueMu.Lock()
	pchWarmupExecFunc = func(task *pchWarmupTask) {
		cur := active.Add(1)
		for {
			prev := maxActive.Load()
			if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
				break
			}
		}
		once.Do(func() {
			close(firstStarted)
			<-releaseFirst
		})
		mu.Lock()
		executed = append(executed, task.plan.CacheKey)
		mu.Unlock()
		active.Add(-1)
	}
	pchQueueMu.Unlock()
	defer func() {
		pchQueueMu.Lock()
		pchWarmupExecFunc = nil
		pchQueueMu.Unlock()
	}()

	t0 := time.Now()
	hdr1, bind1 := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files, reg, res, false, true)
	<-firstStarted
	// Enqueue 2nd, 3rd, and duplicate of 2nd while 1st is running!
	hdrDup, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files2, reg, res2, false, true)
	_, _ = runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files2, reg, res2, false, true)
	_, _ = runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files3, reg, res3, false, true)
	elapsed := time.Since(t0)
	if hdr1 != "" || bind1 != "" || hdrDup != "" {
		t.Fatalf("expected immediate miss while warming, got hdr1=%q bind1=%q hdrDup=%q", hdr1, bind1, hdrDup)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("async misses blocked for %v", elapsed)
	}
	close(releaseFirst)
	runner.WaitPendingMaterializations()

	if maxActive.Load() != 1 {
		t.Fatalf("expected strictly serial PCH warmup (maxActive=1), got %d", maxActive.Load())
	}
	if len(executed) != 3 {
		t.Fatalf("expected all 3 distinct PCH warmups to execute without drops (deduped duplicate), got %d: %v", len(executed), executed)
	}

	// 2. Once a valid cached dynamic PCH exists on disk, EnsureDynamicHeavyPCH returns it immediately.
	cacheRoot, _ := runner.resolveRuntimeCacheRoot()
	finalDir := filepath.Join(cacheRoot, "pch", plan.CacheKey)
	if err := os.MkdirAll(finalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	comboH := filepath.Join(finalDir, "combo.h")
	comboGCH := filepath.Join(finalDir, "combo.h.gch")
	_ = os.WriteFile(comboH, []byte("#include <FakeHeavy.h>\n"), 0o644)
	_ = os.WriteFile(comboGCH, []byte("gch-bytes"), 0o644)
	metaBytes, _ := json.Marshal(dynamicPCHMeta{
		SchemaVersion: 2,
		Chip:          prof.Chip,
		Tier:          plan.Tier,
		ProfileSig:    plan.ProfileSig,
		Headers:       plan.Headers,
		DepDigest:     plan.DepDigest,
		LibHashes:     plan.DepMap,
		HeaderPath:    comboH,
		GCHPath:       comboGCH,
		SizeBytes:     9,
	})
	_ = os.WriteFile(filepath.Join(finalDir, "meta.json"), metaBytes, 0o644)

	pchFlightMu.Lock()
	delete(pchFailedKeys, plan.CacheKey)
	pchFlightMu.Unlock()

	hdr2, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files, reg, res, false, true)
	if hdr2 != comboH {
		t.Fatalf("expected warm dynamic PCH hit %q, got %q", comboH, hdr2)
	}
}

func TestEnsureDynamicHeavyPCH_StrictSubsetFallbackAndInvalidation(t *testing.T) {
	base := t.TempDir()
	tmp := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32s3")
	if !ok {
		t.Fatal("missing esp32s3 spec")
	}
	wf := func(rel, content string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	coreRoot := filepath.Join(spec.PlatSubdir, "3.3.13", "libraries")
	for _, cl := range []struct{ dir, hdr string }{
		{"Wire", "Wire.h"},
		{"SPI", "SPI.h"},
		{"Preferences", "Preferences.h"},
		{"WiFi", "WiFi.h"},
		{"HTTPClient", "HTTPClient.h"},
		{"WebServer", "WebServer.h"},
		{"FS", "FS.h"},
		{"Network", "Network.h"},
	} {
		wf(filepath.Join(coreRoot, cl.dir, "src", cl.hdr), "#pragma once\n")
	}

	hugePad := strings.Repeat("extern int u8g2_sym_placeholder;\n", 7500) // ~247 KiB (>= 192 KiB cross-tier threshold)
	medPad := strings.Repeat("extern int gfx_sym_placeholder;\n", 2600)   // ~83 KiB (>= 64 KiB, < 192 KiB)
	wf("user/libraries/FakeU8g2/library.properties", "name=FakeU8g2\narchitectures=*\n")
	wf("user/libraries/FakeU8g2/src/FakeU8g2.h", "#pragma once\n"+hugePad)
	wf("user/libraries/FakeGFX/library.properties", "name=FakeGFX\narchitectures=*\n")
	wf("user/libraries/FakeGFX/src/FakeGFX.h", "#pragma once\n"+medPad)
	wf("user/libraries/FakeJSON/library.properties", "name=FakeJSON\narchitectures=*\n")
	wf("user/libraries/FakeJSON/src/FakeJSON.h", "#pragma once\n"+medPad)

	// Static iot_full.h.gch exists so cross-tier threshold (<192 KiB) is active.
	iotStaticH := filepath.Join(base, "iot_full.h")
	_ = os.WriteFile(iotStaticH, []byte("#include <WiFi.h>\n"), 0o644)
	_ = os.WriteFile(iotStaticH+".gch", []byte("static-iot-gch"), 0o644)

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{
		Chip:             "esp32s3",
		CompilerBin:      "/nonexistent/g++",
		CompileArgs:      []string{"-Os", "-DARDUINO_ESP32S3_DEV"},
		IOTFullPCHHeader: iotStaticH,
	}

	runner, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: false})
	if err != nil {
		t.Fatal(err)
	}
	// Intercept background exact-combo warmups so they don't spawn a nonexistent compiler.
	pchQueueMu.Lock()
	pchWarmupExecFunc = func(task *pchWarmupTask) {}
	pchQueueMu.Unlock()
	defer func() {
		pchQueueMu.Lock()
		pchWarmupExecFunc = nil
		pchQueueMu.Unlock()
	}()

	cacheRoot, _ := runner.resolveRuntimeCacheRoot()
	pchParent := filepath.Join(cacheRoot, "pch")
	seedPCH := func(src string, gchSize int64) (string, *dynamicPCHPlan) {
		files := map[string]string{"sketch.ino": src}
		res, rerr := ResolveSketchLibraries(files, prof, spec, reg)
		if rerr != nil {
			t.Fatal(rerr)
		}
		p := planDynamicHeavyPCH(prof, spec, files, reg, res, false)
		if p == nil {
			t.Fatalf("expected plan for %q", src)
		}
		dir := filepath.Join(pchParent, p.CacheKey)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		hp := filepath.Join(dir, "combo.h")
		gp := filepath.Join(dir, "combo.h.gch")
		_ = os.WriteFile(hp, []byte("// combo\n"), 0o644)
		_ = os.WriteFile(gp, []byte("gch"), 0o644)
		mb, _ := json.Marshal(dynamicPCHMeta{
			SchemaVersion: 2,
			Chip:          prof.Chip,
			Tier:          p.Tier,
			ProfileSig:    p.ProfileSig,
			Headers:       p.Headers,
			DepDigest:     p.DepDigest,
			LibHashes:     p.DepMap,
			HeaderPath:    hp,
			GCHPath:       gp,
			SizeBytes:     gchSize,
		})
		_ = os.WriteFile(filepath.Join(dir, "meta.json"), mb, 0o644)
		invalidatePCHMetaIndex(pchParent)
		return hp, p
	}

	coreU8Hdr, _ := seedPCH("#include <FakeU8g2.h>\nvoid setup(){}\n", 55_000_000)
	coreGFXHdr, _ := seedPCH("#include <FakeGFX.h>\nvoid setup(){}\n", 42_000_000)
	_ = coreGFXHdr

	// 1. Unseen combo WiFi + FakeU8g2 + FakeJSON immediately hits core_FakeU8g2 subset PCH on Request #1!
	comboFiles := map[string]string{"sketch.ino": "#include <WiFi.h>\n#include <FakeU8g2.h>\n#include <FakeJSON.h>\nvoid setup(){}\n"}
	comboRes, _ := ResolveSketchLibraries(comboFiles, prof, spec, reg)
	gotHdr, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, comboFiles, reg, comboRes, false, true)
	runner.WaitPendingMaterializations()
	if gotHdr != coreU8Hdr {
		t.Fatalf("expected unseen WiFi+U8g2+JSON to reuse subset core_FakeU8g2 (%q), got %q", coreU8Hdr, gotHdr)
	}

	// 2. Unseen WiFi + FakeGFX (< 192 KiB) must NOT downgrade from static iot_full.h.gch to core_FakeGFX!
	wifiGFXFiles := map[string]string{"sketch.ino": "#include <WiFi.h>\n#include <FakeGFX.h>\nvoid setup(){}\n"}
	wifiGFXRes, _ := ResolveSketchLibraries(wifiGFXFiles, prof, spec, reg)
	gotWiFiGFX, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, wifiGFXFiles, reg, wifiGFXRes, false, true)
	runner.WaitPendingMaterializations()
	if gotWiFiGFX != "" {
		t.Fatalf("expected light <192KiB core_FakeGFX NOT to override static iot_full for WiFi+GFX, got %q", gotWiFiGFX)
	}

	// 2b. Once wifi_FakeGFX exists, unseen WiFi + FakeGFX + FakeJSON immediately hits same-tier wifi_FakeGFX!
	wifiGFXSeedHdr, _ := seedPCH("#include <WiFi.h>\n#include <FakeGFX.h>\nvoid setup(){}\n", 65_000_000)
	wifiGFXJSONFiles := map[string]string{"sketch.ino": "#include <WiFi.h>\n#include <FakeGFX.h>\n#include <FakeJSON.h>\nvoid setup(){}\n"}
	wifiGFXJSONRes, _ := ResolveSketchLibraries(wifiGFXJSONFiles, prof, spec, reg)
	gotSameTier, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, wifiGFXJSONFiles, reg, wifiGFXJSONRes, false, true)
	runner.WaitPendingMaterializations()
	if gotSameTier != wifiGFXSeedHdr {
		t.Fatalf("expected WiFi+GFX+JSON to reuse same-tier wifi_FakeGFX (%q), got %q", wifiGFXSeedHdr, gotSameTier)
	}

	// 3. Non-WiFi core sketch (FakeGFX + FakeJSON) must NEVER reuse wifi_FakeGFX (superset contains WiFi.h)!
	coreGFXJSONFiles := map[string]string{"sketch.ino": "#include <FakeGFX.h>\n#include <FakeJSON.h>\nvoid setup(){}\n"}
	coreGFXJSONRes, _ := ResolveSketchLibraries(coreGFXJSONFiles, prof, spec, reg)
	gotCoreSubset, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, coreGFXJSONFiles, reg, coreGFXJSONRes, false, true)
	runner.WaitPendingMaterializations()
	if gotCoreSubset != coreGFXHdr {
		t.Fatalf("expected core GFX+JSON to reuse core_FakeGFX (%q), never wifi_FakeGFX; got %q", coreGFXHdr, gotCoreSubset)
	}

	// 4. Different ProfileSig (e.g. PSRAM compile define) must NEVER reuse cached subset PCH!
	psramProf := *prof
	psramProf.CompileArgs = []string{"-Os", "-DARDUINO_ESP32S3_DEV", "-DBOARD_HAS_PSRAM"}
	gotPSRAM, _ := runner.EnsureDynamicHeavyPCH(context.Background(), &psramProf, spec, comboFiles, reg, comboRes, false, true)
	runner.WaitPendingMaterializations()
	if gotPSRAM != "" {
		t.Fatalf("expected mismatched ProfileSig to reject subset PCH, got %q", gotPSRAM)
	}

	// 5. Mutating FakeU8g2.h content hash must IMMEDIATELY invalidate core_FakeU8g2 subset reuse!
	wf("user/libraries/FakeU8g2/src/FakeU8g2.h", "#pragma once\nint mutated_v2;\n"+hugePad)
	regMut, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	comboResMut, _ := ResolveSketchLibraries(comboFiles, prof, spec, regMut)
	gotAfterMut, _ := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, comboFiles, regMut, comboResMut, false, true)
	runner.WaitPendingMaterializations()
	if gotAfterMut != "" {
		t.Fatalf("expected mutated FakeU8g2.h to invalidate subset PCH reuse, got %q", gotAfterMut)
	}
}

func TestPlanDynamicHeavyPCH_IncludesHeavyCoreLibraryLikeBLE(t *testing.T) {
	base := t.TempDir()
	spec, _ := boards.Lookup("esp32:esp32:esp32")

	// Core BLE library with >= 64 KiB headers (mirrors ESP32 3.3.13 classic BLE)
	bleSrc := filepath.Join(base, "data", "packages", "esp32", "hardware", "esp32", "3.3.13", "libraries", "BLE", "src")
	if err := os.MkdirAll(bleSrc, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(filepath.Dir(bleSrc), "library.properties"), []byte("name=BLE\narchitectures=esp32\n"), 0o644)
	pad := strings.Repeat("// pad\n", 10000)
	_ = os.WriteFile(filepath.Join(bleSrc, "BLEDevice.h"), []byte("#ifndef BLE_DEVICE_H\n#define BLE_DEVICE_H\n"+pad+"#endif\n"), 0o644)
	_ = os.WriteFile(filepath.Join(bleSrc, "BLEServer.h"), []byte("#pragma once\nclass BLEServer{};\n"), 0o644)

	// User heavy GFX library
	gfxDir := filepath.Join(base, "user", "libraries", "FakeGFX")
	if err := os.MkdirAll(gfxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(gfxDir, "library.properties"), []byte("name=FakeGFX\narchitectures=*\n"), 0o644)
	_ = os.WriteFile(filepath.Join(gfxDir, "FakeGFX.h"), []byte("#pragma once\n"+pad), 0o644)

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{Chip: "esp32"}
	files := map[string]string{
		"sketch.ino": "#include <BLEDevice.h>\n#include <BLEServer.h>\n#include <FakeGFX.h>\nvoid setup(){}\nvoid loop(){}\n",
	}
	res, err := ResolveSketchLibraries(files, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	plan := planDynamicHeavyPCH(prof, spec, files, reg, res, false)
	if plan == nil {
		t.Fatal("expected dynamic PCH plan covering heavy core:BLE + user:FakeGFX, got nil")
	}
	joined := strings.Join(plan.Headers, ",")
	for _, want := range []string{"BLEDevice.h", "BLEServer.h", "FakeGFX.h"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %s in dynamic PCH headers, got %v", want, plan.Headers)
		}
	}
}

func TestEnsureDynamicPCHDeferredHoldsUntilTriggered(t *testing.T) {
	base := t.TempDir()
	tmp := t.TempDir()
	spec, ok := boards.Lookup("esp32:esp32:esp32c3")
	if !ok {
		t.Fatal("missing esp32c3 spec")
	}
	wf := func(rel, content string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bigPad := strings.Repeat("extern int sym_def_pad;\n", 3000)
	wf("user/libraries/FakeDeferred/library.properties", "name=FakeDeferred\narchitectures=*\n")
	wf("user/libraries/FakeDeferred/src/FakeDeferred.h", "#pragma once\n"+bigPad)

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{Chip: "esp32c3", CompilerBin: "/nonexistent/g++", CompileArgs: []string{"-Os"}}
	files := map[string]string{"sketch.ino": "#include <FakeDeferred.h>\nvoid setup(){}\n"}
	res, err := ResolveSketchLibraries(files, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: false})
	if err != nil {
		t.Fatal(err)
	}

	var executed atomic.Int32
	pchQueueMu.Lock()
	pchWarmupExecFunc = func(task *pchWarmupTask) {
		executed.Add(1)
	}
	pchQueueMu.Unlock()
	defer func() {
		runner.WaitPendingMaterializations()
		pchQueueMu.Lock()
		pchWarmupExecFunc = nil
		pchQueueMu.Unlock()
	}()

	var deferred []func()
	hdr, _, scheduled := runner.EnsureDynamicHeavyPCHDeferred(context.Background(), prof, spec, files, reg, res, false, func(fn func()) {
		deferred = append(deferred, fn)
	})
	if hdr != "" {
		t.Fatalf("expected cache miss on fresh dir, got %q", hdr)
	}
	if !scheduled || len(deferred) != 1 {
		t.Fatalf("expected exactly 1 deferred heavy PCH warmup, scheduled=%v len=%d", scheduled, len(deferred))
	}
	// Calling EnsureDynamicBasePCHDeferred with skipWarmup=true must not enqueue a redundant base warmup.
	runner.EnsureDynamicBasePCHDeferred(context.Background(), prof, spec, files, reg, res, false, scheduled, func(fn func()) {
		deferred = append(deferred, fn)
	})
	if len(deferred) != 1 {
		t.Fatalf("expected skipWarmup=true to suppress redundant base PCH warmup, got len=%d", len(deferred))
	}
	// Before explicit trigger, background worker must NOT have run anything.
	time.Sleep(40 * time.Millisecond)
	if got := executed.Load(); got != 0 {
		t.Fatalf("expected 0 executions before deferred trigger, got %d", got)
	}
	// Triggering deferred warmups post-compile must execute cleanly.
	for _, fn := range deferred {
		fn()
	}
	runner.WaitPendingMaterializations()
	if got := executed.Load(); got != 1 {
		t.Fatalf("expected 1 execution after deferred trigger, got %d", got)
	}
}

func TestPlanDynamicHeavyPCH_AVRThresholdAndPerLibExclusion(t *testing.T) {
	base := t.TempDir()
	spec, ok := boards.Lookup("arduino:avr:nano")
	if !ok {
		t.Fatal("missing arduino:avr:nano spec")
	}
	wf := func(rel, content string) {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	coreRoot := filepath.Join(spec.PlatSubdir, "1.8.8", "libraries")
	wf(filepath.Join(coreRoot, "Wire", "src", "Wire.h"), "#pragma once\n")
	wf(filepath.Join(coreRoot, "SPI", "src", "SPI.h"), "#pragma once\n")
	wf("cores/arduino/Arduino.h", "#pragma once\n")

	// Huge AVR library (>= 512 KiB non-font headers, mirroring U8g2 3.1 MiB)
	hugePad := strings.Repeat("extern int avr_u8_sym_placeholder;\n", 17000) // ~595 KiB
	wf("user/libraries/FakeU8g2/library.properties", "name=FakeU8g2\narchitectures=*\n")
	wf("user/libraries/FakeU8g2/src/FakeU8g2.h", "#ifndef FAKE_U8G2_H\n#define FAKE_U8G2_H\n"+hugePad+"#endif\n")

	// Another huge AVR library (mirroring IRremote 709 KiB) with config macros
	wf("user/libraries/FakeIR/library.properties", "name=FakeIR\narchitectures=*\n")
	wf("user/libraries/FakeIR/src/FakeIR.hpp", "#ifndef FAKE_IR_HPP\n#define FAKE_IR_HPP\n#ifdef DECODE_NEC\nint nec();\n#endif\n"+hugePad+"#endif\n")

	// Medium AVR library (~96 KiB: above 64 KiB ESP32 threshold, below 512 KiB AVR threshold)
	medPad := strings.Repeat("extern int avr_med_placeholder;\n", 3000) // ~96 KiB
	wf("user/libraries/FakeMed/library.properties", "name=FakeMed\narchitectures=*\n")
	wf("user/libraries/FakeMed/src/FakeMed.h", "#pragma once\n"+medPad)

	reg, err := DiscoverLibraries(base, spec)
	if err != nil {
		t.Fatal(err)
	}
	prof := &FastPathProfile{
		Chip:              "avr_nano",
		CompilerBin:       "/usr/bin/avr-g++",
		CompileArgs:       []string{"-Os", "-mmcu=atmega328p"},
		SystemIncludeDirs: []string{filepath.Join(base, "cores", "arduino")},
	}

	// 1. Medium (<512 KiB) library on AVR must NOT create a dynamic .gch.
	medFiles := map[string]string{"sketch.ino": "#include <FakeMed.h>\nvoid setup(){}\n"}
	medRes, err := ResolveSketchLibraries(medFiles, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	if p := planDynamicHeavyPCHWithExclusions(prof, spec, medFiles, reg, medRes, false, nil); p != nil {
		t.Fatalf("expected nil AVR PCH plan for <512 KiB library, got %+v", p)
	}

	// 2. Massive U8g2 + macro-configured IRremote on AVR: FakeIR is excluded via analyzePreIncludePCHConflicts,
	//    while FakeU8g2 gets a clean core-tier dynamic AVR PCH covering Arduino.h + Wire.h + SPI.h + FakeU8g2.h!
	nanoSrc := `#include "Arduino.h"
#include <FakeU8g2.h>
#include <Wire.h>
#define DECODE_NEC
#define NO_LED_FEEDBACK_CODE
#include <FakeIR.hpp>
void setup(){}
`
	nanoFiles := map[string]string{"sketch.ino": nanoSrc}
	prep, err := PreprocessSketchFiles(context.Background(), nanoFiles, "", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nanoRes, err := ResolveSketchLibraries(nanoFiles, prof, spec, reg)
	if err != nil {
		t.Fatal(err)
	}
	skipAll, _, excluded := analyzePreIncludePCHConflicts(prep, reg, nanoRes)
	if skipAll {
		t.Fatalf("expected skipAll=false, got true")
	}
	plan := planDynamicHeavyPCHWithExclusions(prof, spec, nanoFiles, reg, nanoRes, skipAll, excluded)
	if plan == nil {
		t.Fatal("expected non-nil AVR dynamic PCH plan for FakeU8g2")
	}
	if plan.Tier != "core" {
		t.Fatalf("expected AVR tier=core, got %s", plan.Tier)
	}
	joined := strings.Join(plan.Headers, ",")
	for _, want := range []string{"Arduino.h", "Wire.h", "SPI.h", "FakeU8g2.h"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %s in AVR PCH headers, got %v", want, plan.Headers)
		}
	}
	if strings.Contains(joined, "FakeIR.hpp") {
		t.Fatalf("expected macro-excluded FakeIR.hpp to be absent from PCH headers, got %v", plan.Headers)
	}
	if !strings.HasPrefix(plan.CacheKey, "avr_nano_core_FakeU8g2_") {
		t.Fatalf("unexpected AVR cacheKey: %s", plan.CacheKey)
	}
}
