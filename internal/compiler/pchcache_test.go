package compiler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

	// 1. Hold the single background warmup slot -> asyncOnMiss must return immediately without spawning work.
	pchWarmupSem <- struct{}{}
	t0 := time.Now()
	hdr, bind := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files, reg, res, false, true)
	elapsed := time.Since(t0)
	<-pchWarmupSem
	if hdr != "" || bind != "" {
		t.Fatalf("expected immediate miss while warmup busy, got hdr=%q bind=%q", hdr, bind)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("async miss blocked for %v", elapsed)
	}
	runner.WaitPendingMaterializations()

	// 1b. With warmup slot free, asyncOnMiss still returns immediately while running tracked bgWG warmup.
	t1 := time.Now()
	hdrAsync, bindAsync := runner.EnsureDynamicHeavyPCH(context.Background(), prof, spec, files, reg, res, false, true)
	if hdrAsync != "" || bindAsync != "" {
		t.Fatalf("expected immediate miss while async warmup starts, got hdr=%q bind=%q", hdrAsync, bindAsync)
	}
	if time.Since(t1) > 200*time.Millisecond {
		t.Fatalf("async warmup launch blocked caller")
	}
	runner.WaitPendingMaterializations()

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
		SchemaVersion: 1,
		Chip:          prof.Chip,
		Tier:          plan.Tier,
		Headers:       plan.Headers,
		DepDigest:     plan.DepDigest,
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
