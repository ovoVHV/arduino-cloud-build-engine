package compiler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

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
