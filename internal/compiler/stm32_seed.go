package compiler

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// A process-local snapshot, populated only by a fixed, trusted sketch. No job
// ever gets a writable mapping or link to another job's compiler cache.
type bluePillSeed struct {
	digest, fqbn string
	files        map[string][]byte
}

func (r *Runner) PrepareBluePill(ctx context.Context) error {
	digest, _ := r.environment.Load(boards.BluePillF103C8)
	if !r.cfg.Sandbox.EnableBwrap || digest == nil || digest == "" {
		return errors.New("Blue Pill prewarm requires an audited bwrap environment")
	}
	input, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, "void setup() {}\nvoid loop() {}\n", nil)
	if err != nil {
		return err
	}
	seed := &bluePillSeed{digest: digest.(string), fqbn: input.FullFQBN}
	if _, err := r.compile(ctx, CompileInput{JobID: "bluepill-prewarm", Input: input}, seed); err != nil {
		return err
	}
	r.bluePill.Store(seed)
	return nil
}

// CLI dependency indexes use stable /work paths inside bwrap. Preserve the
// indexes alongside the SDK objects, never the sketch or its build products.
func sdkFile(name string) bool {
	parts := strings.Split(filepath.ToSlash(name), "/")
	if len(parts) < 3 {
		return false
	}
	if parts[0] == "cores" {
		return len(parts) == 3 && parts[2] == "core.a"
	}
	if parts[0] != "sketches" {
		return false
	}
	switch parts[2] {
	case "includes.cache", "libraries.cache", "build.options.json":
		return len(parts) == 3
	case "core", "libraries":
		if parts[2] == "libraries" && (len(parts) < 5 || parts[3] != "SrcWrapper") {
			return false
		}
		ext := filepath.Ext(name)
		return ext == ".o" || ext == ".d" || filepath.Base(name) == "core.a"
	}
	return false
}

func (s *bluePillSeed) collect(cache string) error {
	s.files = make(map[string][]byte)
	var size int64
	err := filepath.WalkDir(cache, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		name, err := filepath.Rel(cache, path)
		if err != nil || !sdkFile(name) {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if !info.Mode().IsRegular() || size > 32<<20 || len(s.files) >= 4096 {
			return errors.New("invalid STM32 SDK cache")
		}
		s.files[name], err = os.ReadFile(path)
		return err
	})
	if err == nil && len(s.files) == 0 {
		return errors.New("empty STM32 SDK cache")
	}
	return err
}

func (r *Runner) restoreBluePill(in *boards.NormalizedInput, cache string) error {
	// Extra project headers may override HAL configuration. Let CLI rebuild
	// those projects from scratch instead of assuming the SDK is unchanged.
	s := r.bluePill.Load()
	if s == nil || !r.cfg.Sandbox.EnableBwrap || len(in.Files) != 1 || in.FullFQBN != s.fqbn {
		return nil
	}
	if digest, _ := r.environment.Load(in.Spec.BaseFQBN); digest != s.digest {
		return nil
	}
	for name, data := range s.files {
		dst := filepath.Join(cache, name)
		if os.MkdirAll(filepath.Dir(dst), 0755) != nil || os.WriteFile(dst, data, 0644) != nil {
			// A partial seed must never be consumed.
			if err := os.RemoveAll(cache); err != nil {
				return err
			}
			return os.Mkdir(cache, 0755)
		}
	}
	return nil
}
