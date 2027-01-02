package compiler

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestBluePillCLIArgs(t *testing.T) {
	cache := t.TempDir()
	plain := []string{"compile"}
	withDeps := []string{"compile", "--build-property", "compiler.S.extra_flags=-MMD"}
	if !slices.Equal(bluePillCLIArgs(plain, cache), withDeps) {
		t.Fatal("fresh builds need assembly dependency tracking")
	}
	path := filepath.Join(cache, "sketches", "test", "build.options.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		opts string
		want []string
	}{
		{`{"customBuildProperties":"compiler.S.extra_flags=-MMD"}`, withDeps},
		{`{"customBuildProperties":""}`, plain},
		{`{"customBuildProperties":"other=1"}`, plain},
		{"{", plain},
	} {
		if err := os.WriteFile(path, []byte(tc.opts), 0600); err != nil {
			t.Fatal(err)
		}
		if got := bluePillCLIArgs(plain, cache); !slices.Equal(got, tc.want) {
			t.Errorf("opts %q: got %v want %v", tc.opts, got, tc.want)
		}
	}
}

func TestBluePillAdditionalFileOptions(t *testing.T) {
	in := &boards.NormalizedInput{FullFQBN: "board", Files: map[string]string{
		"sketch.ino": "", "other.ino": "", "x.h": "", "y.cpp": "", "z.c": "",
	}}
	const original = `{"fqbn":"board","additionalFiles":"","compiler.optimization_flags":"-O3","sketchLocation":"/work/sketch"}`
	raw := []byte(original)
	var got map[string]string
	if err := json.Unmarshal(bluePillBuildOptions(raw, in), &got); err != nil {
		t.Fatal(err)
	}
	if string(raw) != original || got["additionalFiles"] != filepath.FromSlash("../..,../..,../..") ||
		got["compiler.optimization_flags"] != "-O3" || got["sketchLocation"] != "/work/sketch" || got["fqbn"] != in.FullFQBN {
		t.Fatalf("incorrect private build options: %v", got)
	}
	for _, invalid := range []string{"{", `{"fqbn":"other","additionalFiles":""}`, `{"fqbn":"board"}`, `{"fqbn":"board","additionalFiles":"existing"}`} {
		if !bytes.Equal(bluePillBuildOptions([]byte(invalid), in), []byte(invalid)) {
			t.Fatal("rewrote incompatible options")
		}
	}
}

func TestSTM32ArchiveScopeAndOrder(t *testing.T) {
	base, wire := &bluePillSeed{}, &bluePillSeed{wire: true}
	inc := &stm32Session{}
	for _, tc := range []struct {
		path       string
		base, wire bool
	}{
		{"core/objs.a", true, true},
		{"libraries/SrcWrapper/HAL/objs.a", true, true},
		{"libraries/Wire/utility/objs.a", false, true},
		{"sketch/objs.a", false, false},
		{"libraries/Other/objs.a", false, false},
		{"libraries/Wire/other.a", false, false},
	} {
		name := filepath.FromSlash("sketches/abc/" + tc.path)
		if base.sdkFile(name) != tc.base || wire.sdkFile(name) != tc.wire || inc.allowed(name) != tc.wire {
			t.Errorf("unexpected archive eligibility: %s", name)
		}
	}
	order := stm32RestoreOrder(map[string]int{"core.a": 0, "objs.a": 0, "x.cpp.o": 0})
	if len(order) != 3 || order[0] != "x.cpp.o" || order[1] != "objs.a" || order[2] != "core.a" {
		t.Fatalf("wrong restore order: %v", order)
	}
}

func TestBluePillSeedIsolation(t *testing.T) {
	r := new(Runner)
	if r.PrepareBluePill(context.Background()) == nil {
		t.Fatal("unaudited seed")
	}
	r.BindEnvironment(boards.BluePillF103C8, "one")
	if r.PrepareBluePill(context.Background()) == nil {
		t.Fatal("unsandboxed seed")
	}
	r.cfg.Sandbox.EnableBwrap = true
	in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, "void setup() {}\nvoid loop() {}", nil)
	if err != nil {
		t.Fatal(err)
	}
	seed := &bluePillSeed{digest: "one", fqbn: in.FullFQBN}
	cache := t.TempDir()
	const object = "sketches/abc/libraries/SrcWrapper/hal.c.o"
	for _, key := range []string{object, "cores/def/core.a", "sketches/abc/core/foo.d", "sketches/abc/includes.cache", "sketches/abc/sketch/sketch.ino.cpp.o", "sketches/abc/libraries/Wire/foo.o", "sketches/abc/core/foo.ino", "sketch.ino"} {
		dst := filepath.Join(cache, key)
		if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte("seed"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := seed.collect(cache); err != nil || len(seed.files) != 4 {
		t.Fatalf("collect: %v, count=%d", err, len(seed.files))
	}
	r.bluePill.Store(&bluePillSeeds{base: seed})
	check := func(enabled bool) {
		t.Helper()
		dst := t.TempDir()
		if err := r.restoreBluePill(in, dst); err != nil {
			t.Fatal(err)
		}
		name := filepath.Join(dst, object)
		b, err := os.ReadFile(name)
		if !enabled {
			if !os.IsNotExist(err) {
				t.Fatal("unexpected cache reuse")
			}
			return
		}
		if err != nil || string(b) != "seed" {
			t.Fatalf("unexpected object %s: %v", b, err)
		}
		if err := os.WriteFile(name, []byte("job"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	check(true)
	check(true)
	in.Files["sketch.ino"] = "#include <Wire.h>\nvoid setup(){}\nvoid loop(){}"
	check(true) // Without a Wire profile, ordinary CLI discovery still works.
	wire := &bluePillSeed{digest: "one", fqbn: in.FullFQBN, wire: true}
	if err := wire.collect(cache); err != nil || len(wire.files) != 5 {
		t.Fatalf("Wire collect: %v, count=%d", err, len(wire.files))
	}
	if wire.sdkFile("sketches/abc/libraries/Other/spi.o") {
		t.Fatal("unrelated library allowed in Wire profile")
	}
	r.bluePill.Store(&bluePillSeeds{base: seed, wire: wire})
	for _, tc := range []struct {
		source   string
		wantWire bool
	}{
		{"#include <Wire.h>\n", true},
		{"# include \"Wire.h\"\n", true},
		{"// #include <Wire.h>\n", false},
		{"#if 0\n#include <Wire.h>\n#endif\n", false},
		{"#include <SPI.h>\n", false},
	} {
		in.Files["sketch.ino"] = tc.source + "void setup(){}\nvoid loop(){}"
		dst := t.TempDir()
		if err := r.restoreBluePill(in, dst); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(filepath.Join(dst, "sketches/abc/libraries/Wire/foo.o"))
		if (err == nil) != tc.wantWire {
			t.Errorf("%q: Wire profile want %t, stat: %v", tc.source, tc.wantWire, err)
		}
	}
	in.Files["sketch.ino"] = "#include <Wire.h>\nvoid setup(){}\nvoid loop(){}"
	in.Files["hal_conf_extra.h"] = "// custom HAL"
	check(false)
	delete(in.Files, "hal_conf_extra.h")
	r.BindEnvironment(boards.BluePillF103C8, "two")
	check(false)
}

func TestBluePillCaseCollision(t *testing.T) {
	dir := t.TempDir()
	seeds := &bluePillSeeds{sdkNames: map[string]string{"config.h": "config.h", "hal_conf_extra.h": ""}}
	files := map[string]string{"Config.h": ""}
	if seeds.compatible(files, dir) {
		t.Fatal("missing sketch file cannot establish case sensitivity")
	}
	if err := os.WriteFile(filepath.Join(dir, "Config.h"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, "config.h"))
	if seeds.compatible(files, dir) != os.IsNotExist(err) {
		t.Fatal("seed eligibility does not match sketch filesystem case sensitivity")
	}
	if err := os.WriteFile(filepath.Join(dir, "config.h"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if seeds.compatible(files, dir) || seeds.compatible(map[string]string{"config.h": ""}, dir) {
		t.Fatal("SDK spelling reachable in sketch directory")
	}
	if err := os.WriteFile(filepath.Join(dir, "HAL_CONF_EXTRA.h"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if seeds.compatible(map[string]string{"HAL_CONF_EXTRA.h": ""}, dir) {
		t.Fatal("reserved HAL hook must be protected in all cases")
	}
}

func TestBluePillMultiFileSeed(t *testing.T) {
	root := t.TempDir()
	if bluePillSDKNames(root) != nil {
		t.Fatal("missing SDK must not enable multi-file seeding")
	}
	for _, name := range []string{"cores/Arduino.h", "libraries/Wire.h", "system/stm32f1xx_hal_conf.h", "tools/stdlib.h", "variant/variant.h"} {
		path := filepath.Join(root, "data/packages/STMicroelectronics", name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0644); err != nil {
			t.Fatal(err)
		}
	}
	in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, "void setup(){}\nvoid loop(){}", nil)
	if err != nil {
		t.Fatal(err)
	}
	r := new(Runner)
	r.cfg.Sandbox.EnableBwrap = true
	r.BindEnvironment(boards.BluePillF103C8, "sdk")
	const obj = "sketches/abc/libraries/SrcWrapper/hal.c.o"
	base := &bluePillSeed{digest: "sdk", fqbn: in.FullFQBN, files: map[string][]byte{obj: []byte("base")}}
	wire := &bluePillSeed{digest: "sdk", fqbn: in.FullFQBN, wire: true, files: map[string][]byte{obj: []byte("wire")}}
	seeds := &bluePillSeeds{base: base, wire: wire, sdkNames: bluePillSDKNames(root)}
	r.bluePill.Store(seeds)
	check := func(want string) {
		t.Helper()
		dir := t.TempDir()
		if err := r.restoreBluePill(in, dir); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(dir, obj))
		if want == "" && os.IsNotExist(err) {
			return
		}
		if err != nil || string(got) != want {
			t.Fatalf("seed: got %q, %v; want %q", got, err, want)
		}
	}
	in.Files["Pulse.h"] = "#pragma once\n#include \"Bus.hpp\""
	in.Files["Bus.hpp"] = "#pragma once\n#include \"Pulse.h\"\n#include <Wire.h>"
	in.Files["Pulse.cpp"] = "#if 0\n#include <Wire.h>\n#endif"
	check("base")
	in.Files["Pulse.cpp"] = "#include \"Pulse.h\""
	check("wire")
	in.Files["Bus.hpp"] = "#pragma once\n#include \"Pulse.h\""
	check("base")
	in.Files["extra.ino"] = "#include <Wire.h>"
	check("wire")
	for _, name := range []string{"hal_conf_extra.h", "HAL_CONF_CUSTOM.H", "PinNamesVar.h", "variant.h", "Arduino.h", "Wire.h", "stdlib.h", "stm32f1xx_hal_conf.h"} {
		in.Files[name] = "// override"
		check("")
		delete(in.Files, name)
	}
	r.bluePill.Store(&bluePillSeeds{base: base, wire: wire})
	check("")
	link := filepath.Join(root, "data/packages/STMicroelectronics/linked")
	if err := os.Symlink(t.TempDir(), link); err == nil && bluePillSDKNames(root) != nil {
		t.Fatal("incomplete SDK index accepted")
	}
}
