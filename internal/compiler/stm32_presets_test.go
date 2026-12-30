package compiler

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestBluePillPresetIsolation(t *testing.T) {
	r := new(Runner)
	r.cfg.PresetDir = t.TempDir()
	r.cfg.BaseDir = t.TempDir()
	if r.PrepareBluePillPresets(context.Background()) == nil {
		t.Fatal("offline preparation allowed without audit")
	}
	r.BindEnvironment(boards.BluePillF103C8, "sdk")
	if r.PrepareBluePillPresets(context.Background()) == nil {
		t.Fatal("offline preparation allowed without sandbox")
	}
	r.cfg.Sandbox.EnableBwrap = true
	object := filepath.FromSlash("sketches/abc/libraries/SrcWrapper/hal.c.o")
	input := func(opt string) *boards.NormalizedInput {
		t.Helper()
		var opts map[string]string
		if opt != "" {
			opts = map[string]string{"opt": opt}
		}
		in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, opts, "void setup(){}\nvoid loop(){}", nil)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	save := func(opt string, wire bool, content string) *bluePillSeed {
		t.Helper()
		s := &bluePillSeed{digest: "sdk", fqbn: input(opt).FullFQBN, wire: wire, files: map[string][]byte{object: []byte(content)}}
		if err := r.saveBluePillSeed(s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	check := func(in *boards.NormalizedInput, want string) {
		t.Helper()
		cache := t.TempDir()
		if err := r.restoreBluePill(in, cache); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(cache, object))
		if want == "" && os.IsNotExist(err) {
			return
		}
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, %v; want %q", in.FullFQBN, got, err, want)
		}
	}
	save("", false, "base")
	save("", true, "wire")
	seed := save("o3std", false, "o3")
	in := input("o3std")
	check(in, "") // No prewarm opt-in.
	if err := r.PrepareBluePill(context.Background()); err != nil {
		t.Fatal(err)
	}
	check(input(""), "base")
	check(in, "o3")
	check(input("o3lto"), "")
	in.Files["hal_conf_extra.h"] = "// custom"
	check(in, "")
	delete(in.Files, "hal_conf_extra.h")
	in.Files["sketch.ino"] = "#include <Wire.h>\nvoid setup(){}\nvoid loop(){}"
	check(in, "")
	save("o3std", true, "o3-wire")
	check(in, "o3-wire")
	in = input("o3std")
	check(in, "o3")
	path, _ := r.bluePillPreset(seed)
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := r.bluePillPreset(&bluePillSeed{digest: "sdk", fqbn: input("o0std").FullFQBN})
	if err := os.WriteFile(other, payload, 0600); err != nil {
		t.Fatal(err)
	}
	check(input("o0std"), "") // Renaming cannot change the target bound to the digest.
	payload[len(payload)/2] ^= 1
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	check(in, "")
	for _, name := range []string{"sketches/abc/core/../../../escape.o", "sketches/abc/sketch/sketch.ino.cpp.o", "sketches/abc/libraries/Wire/foo.o"} {
		name = filepath.FromSlash(name)
		seed.files[name] = []byte("bad")
		if err := r.saveBluePillSeed(seed); err != nil {
			t.Fatal(err)
		}
		check(in, "")
		delete(seed.files, name)
	}
	save("o3std", false, "new")
	check(in, "new")
	r.BindEnvironment(boards.BluePillF103C8, "other")
	check(in, "")
}
