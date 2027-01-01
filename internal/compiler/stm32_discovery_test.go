package compiler

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func TestBluePillDiscovery(t *testing.T) {
	const main = "sketch.ino.cpp"
	const required = "requiredLibraries.cpp"
	seed := func(wire bool) []byte {
		entries := []any{
			map[string]string{"added_include_path": "core"},
			map[string]string{"added_include_path": "variant"},
		}
		probe := func(name, phase, missing string) {
			src := filepath.Join("sketch", name)
			entries = append(entries, map[string]any{
				"compile":      map[string]string{"source_path": src, "object_path": src + ".o", "depfile_path": src + ".d"},
				"compile_task": map[string]any{"args": []string{"g++", phase, src, "-o", "nul"}},
			}, map[string]string{"missing_include_h": missing})
			if missing != "" {
				entries = append(entries, map[string]string{"added_include_path": missing + "/src"})
			}
		}
		phase := "base"
		if wire {
			probe(main, phase, "Wire.h")
			phase = "wire"
		}
		probe(main, phase, "")
		probe(required, phase, "SrcWrapper.h")
		probe(required, "sdk", "")
		raw, err := json.Marshal(append(entries, map[string]int{"sdk_tail": 123}))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	for _, tc := range []struct {
		wire, want string
		probes     []string
	}{
		{"", "", []string{main + ":base", "A.c:base", "B.cpp:base", required + ":base", required + ":sdk", "z.cpp:sdk"}},
		{"B.cpp", "B.cpp", []string{main + ":base", "A.c:base", "B.cpp:base", "B.cpp:wire", required + ":wire", required + ":sdk", "z.cpp:sdk"}},
		{"extra.ino", main, []string{main + ":base", main + ":wire", "A.c:wire", "B.cpp:wire", required + ":wire", required + ":sdk", "z.cpp:sdk"}},
	} {
		files := map[string]string{"sketch.ino": "", "B.cpp": "", "A.c": "", "z.cpp": "", "extra.ino": "", "Bus.h": "#include <Wire.h>"}
		if tc.wire != "" {
			files[tc.wire] = "#include \"Bus.h\""
		}
		units, first := bluePillUnits(files)
		if first != tc.want {
			t.Fatalf("first Wire unit: got %q want %q", first, tc.want)
		}
		raw := seed(first != "")
		original := bytes.Clone(raw)
		result := bluePillDiscovery(raw, units, first)
		var steps []stm32DiscoveryStep
		if !bytes.Equal(raw, original) || !bytes.HasSuffix(result, []byte(`{"sdk_tail":123}]`)) || json.Unmarshal(result, &steps) != nil {
			t.Fatalf("modified SDK or invalid output: %s", result)
		}
		var got []string
		for _, step := range steps {
			if step.Compile == nil {
				continue
			}
			src := step.Compile.Source
			if step.Compile.Dep != src+".d" || step.Compile.Object != src+".o" || step.Task.Args[2] != src {
				t.Fatal("mismatched probe paths")
			}
			got = append(got, filepath.Base(src)+":"+step.Task.Args[1])
		}
		if !slices.Equal(got, tc.probes) {
			t.Fatalf("got %v want %v", got, tc.probes)
		}
	}
	units := []string{main, "A.c", required, "z.cpp"}
	for _, raw := range [][]byte{nil, []byte("["), seed(false), bytes.ReplaceAll(seed(true), []byte("Wire.h"), []byte("SPI.h")), bytes.ReplaceAll(seed(true), []byte("-o"), []byte("-other"))} {
		if !bytes.Equal(raw, bluePillDiscovery(raw, units, "A.c")) {
			t.Fatal("rewrote an incompatible discovery cache")
		}
	}
	if raw := seed(true); !bytes.Equal(raw, bluePillDiscovery(raw, units, "z.cpp")) {
		t.Fatal("changed include directory order")
	}
}
