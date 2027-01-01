package compiler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestBluePillLinuxDiscovery(t *testing.T) {
	const main = "sketch.ino.cpp.merged"
	const required = "requiredLibraries.cpp"
	units := []string{"sketch.ino.cpp", "Pulse.cpp", required, "user.cpp"}
	for _, late := range []bool{false, true} {
		steps := []any{map[string]string{"added_include_path": "core"}, map[string]string{"added_include_path": "variant"}}
		probe := func(name, phase, missing string) {
			src := filepath.Join("sketch", name)
			dep := src + ".libsdetect.d"
			steps = append(steps, map[string]any{
				"compile":      map[string]string{"source_path": src, "depfile_path": dep},
				"compile_task": map[string]any{"args": []string{"g++", phase, src, "-o", "/dev/null", "-MMD", "-MF", dep}},
			}, map[string]string{"missing_include_h": missing})
			if missing != "" {
				steps = append(steps, map[string]string{"added_include_path": missing + "/src"})
			}
		}
		wire := "Pulse.cpp"
		if late {
			wire = "user.cpp"
			probe(main, "base", "")
			probe(required, "base", "SrcWrapper.h")
			probe(required, "wrapper", "")
			probe("zz.cpp", "wrapper", "Wire.h")
			probe("zz.cpp", "both", "")
		} else {
			probe(main, "base", "Wire.h")
			probe(main, "wire", "")
			probe(required, "wire", "SrcWrapper.h")
			probe(required, "both", "")
		}
		raw, err := json.Marshal(append(steps, map[string]int{"sdk_tail": 1}))
		if err != nil {
			t.Fatal(err)
		}
		got := bluePillDiscovery(raw, units, wire)
		var parsed []stm32DiscoveryStep
		if err := json.Unmarshal(got, &parsed); err != nil || !bytes.HasSuffix(got, []byte(`{"sdk_tail":1}]`)) {
			t.Fatalf("invalid index %v", err)
		}
		var order []string
		for _, p := range parsed {
			if p.Compile == nil {
				continue
			}
			c, a := p.Compile, p.Task.Args
			if c.Object != "" || c.Dep != c.Source+".libsdetect.d" || a[2] != c.Source || a[7] != c.Dep {
				t.Fatalf("wrong dependency probe: %v %v", c, a)
			}
			order = append(order, fmt.Sprintf("%s:%s", filepath.Base(c.Source), a[1]))
		}
		want := []string{main + ":base", "Pulse.cpp:base", "Pulse.cpp:wire", required + ":wire", required + ":both", "user.cpp:both"}
		if late {
			want = []string{main + ":base", "Pulse.cpp:base", required + ":base", required + ":wrapper", "user.cpp:wrapper", "user.cpp:both"}
		}
		if !slices.Equal(order, want) {
			t.Fatalf("got %v want %v", order, want)
		}
		for _, bad := range []string{"-MF", "-MMD", "/dev/null", ".libsdetect.d"} {
			changed := bytes.ReplaceAll(raw, []byte(bad), []byte("unexpected"))
			if !bytes.Equal(bluePillDiscovery(changed, units, wire), changed) {
				t.Fatalf("changed incompatible probe %s", bad)
			}
		}
	}
}

func TestBluePillGuardedWire(t *testing.T) {
	for _, tc := range []struct {
		header string
		want   string
	}{
		{"// Bus\r\n#ifndef BUS_H\r\n#define BUS_H\r\n#include <Wire.h>\r\n#endif // BUS_H", "sketch.ino.cpp"},
		{"#ifndef BUS_H\n#define BUS_H\n#if ENABLE_BUS\n#include <Wire.h>\n#endif\n#endif", ""},
		{"#ifndef BUS_H\n#define OTHER_H\n#include <Wire.h>\n#endif", ""},
		{"#ifndef BUS_H\n#define BUS_H\n#else\n#include <Wire.h>\n#endif", ""},
		{"#ifndef BUS_H\n#define BUS_H\n#include <Wire.h>", ""},
	} {
		_, got := bluePillUnits(map[string]string{"sketch.ino": "#include \"bus.h\"", "bus.h": tc.header})
		if got != tc.want {
			t.Fatalf("header %q: got %q, want %q", tc.header, got, tc.want)
		}
	}
}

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
