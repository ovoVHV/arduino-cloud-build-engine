package compiler

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"slices"
)

// Arduino CLI 1.4.1's detector invalidates the rest of includes.cache on
// the first mismatch. Only reshape the sketch prefix of a trusted SDK seed.
// There are no sketch objects in the seed: CLI always runs these probes,
// compares their actual results and discards the suffix on any difference.
type stm32DiscoveryStep struct {
	Include string  `json:"added_include_path,omitempty"`
	Missing *string `json:"missing_include_h,omitempty"`
	Compile *struct {
		Source string `json:"source_path"`
		Object string `json:"object_path"`
		Dep    string `json:"depfile_path"`
	} `json:"compile,omitempty"`
	Task *struct {
		Args []string `json:"args"`
	} `json:"compile_task,omitempty"`
}

func (step stm32DiscoveryStep) forUnit(name string) (stm32DiscoveryStep, bool) {
	if step.Compile == nil || step.Task == nil || !filepath.IsLocal(name) || filepath.Base(name) != name {
		return step, false
	}
	file, task := *step.Compile, *step.Task
	src := file.Source
	i := len(task.Args) - 3
	if i <= 0 || task.Args[i] != src || task.Args[i+1] != "-o" || file.Object != src+".o" || file.Dep != src+".d" {
		return step, false
	}
	path := filepath.Join(filepath.Dir(src), name)
	file.Source, file.Object, file.Dep = path, path+".o", path+".d"
	task.Args = slices.Clone(task.Args)
	task.Args[i] = path
	step.Compile, step.Task = &file, &task
	return step, true
}

func bluePillDiscovery(raw []byte, units []string, wireUnit string) []byte {
	const required = "requiredLibraries.cpp"
	// A different library order also changes -I flags, so retain normal discovery.
	if wireUnit != "" && wireUnit != "sketch.ino.cpp" && wireUnit > required {
		return raw
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if start, err := dec.Token(); err != nil || start != json.Delim('[') {
		return raw
	}
	// Core and variant paths, optional Wire resolution, then successful main
	// probe, SrcWrapper resolution and successful requiredLibraries probe.
	count := 2 + 2 + 3 + 2
	if wireUnit != "" {
		count += 3
	}
	seed := make([]stm32DiscoveryStep, count)
	for i := range seed {
		if dec.Decode(&seed[i]) != nil {
			return raw
		}
	}
	if seed[0].Include == "" || seed[1].Include == "" || !dec.More() {
		return raw
	}
	out := slices.Clone(seed[:2])
	main := 2
	if wireUnit != "" {
		main += 3
	}
	wrapper := main + 2
	matches := func(i int, want string) bool {
		return seed[i+1].Missing != nil && *seed[i+1].Missing == want && (want == "" || seed[i+2].Include != "")
	}
	if (wireUnit != "" && !matches(2, "Wire.h")) || !matches(main, "") || !matches(wrapper, "SrcWrapper.h") || !matches(wrapper+3, "") {
		return raw
	}
	// A library adds one include directory and retries the same source.
	// Other units at that point use exactly the same search path.
	current := 2
	for _, name := range units {
		if name == wireUnit || name == required {
			if name == required {
				current = wrapper
			}
			probe, ok := seed[current].forUnit(name)
			if !ok {
				return raw
			}
			out = append(out, probe, seed[current+1], seed[current+2])
			current += 3
		}
		probe, ok := seed[current].forUnit(name)
		if !ok {
			return raw
		}
		out = append(out, probe, seed[main+1])
	}
	prefix, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	// Keep the much larger SDK portion byte-for-byte, including its leading comma.
	return append(prefix[:len(prefix)-1], raw[dec.InputOffset():]...)
}
