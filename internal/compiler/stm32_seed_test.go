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
	r.bluePill.Store(seed)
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
	in.Files["hal_conf_extra.h"] = "// custom HAL"
	check(false)
	delete(in.Files, "hal_conf_extra.h")
	r.BindEnvironment(boards.BluePillF103C8, "two")
	check(false)
}
