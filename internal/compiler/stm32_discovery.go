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
		Object string `json:"object_path,omitempty"`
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
	args := task.Args
	if src == "" {
		return step, false
	}
	task.Args = slices.Clone(args)
	// Linux CLI dependency probes write only a .libsdetect.d file. The
	// merged .ino uses a different filename from the eventual sketch object.
	detect := file.Object == "" && file.Dep == src+".libsdetect.d"
	i := len(args) - 3
	if detect {
		i -= 3
		if i <= 0 || args[i+2] != "/dev/null" || args[i+3] != "-MMD" || args[i+4] != "-MF" || args[i+5] != file.Dep {
			return step, false
		}
		if name == "sketch.ino.cpp" && filepath.Base(src) == "sketch.ino.cpp.merged" {
			name += ".merged"
		}
	} else if file.Object != src+".o" || file.Dep != src+".d" {
		return step, false
	}
	if i <= 0 || args[i] != src || args[i+1] != "-o" {
		return step, false
	}
	path := filepath.Join(filepath.Dir(src), name)
	if detect {
		file.Dep = path + ".libsdetect.d"
		task.Args[i+5] = file.Dep
	} else {
		file.Object, file.Dep = path+".o", path+".d"
	}
	file.Source = path
	task.Args[i] = path
	step.Compile, step.Task = &file, &task
	return step, true
}

func lateWireUnit(name string) bool {
	return name != "sketch.ino.cpp" && name > "requiredLibraries.cpp"
}

func bluePillDiscovery(raw []byte, units []string, wireUnit string) []byte {
	const required = "requiredLibraries.cpp"
	late := lateWireUnit(wireUnit)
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
	if late {
		count += 2 // extra successful probe for the trusted late Wire .cpp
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
	if wireUnit != "" && !late {
		main += 3
	}
	wrapper := main + 2
	matches := func(i int, want string) bool {
		return seed[i+1].Missing != nil && *seed[i+1].Missing == want && (want == "" || seed[i+2].Include != "")
	}
	wire := 2
	if late {
		wire = wrapper + 5
	}
	if (wireUnit != "" && !matches(wire, "Wire.h")) || (late && !matches(wire+3, "")) ||
		!matches(main, "") || !matches(wrapper, "SrcWrapper.h") || !matches(wrapper+3, "") {
		return raw
	}
	// A library adds one include directory and retries the same source.
	// Other units at that point use exactly the same search path.
	current := 2
	for _, name := range units {
		if name == wireUnit || name == required {
			if name == required {
				current = wrapper
			} else {
				current = wire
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
