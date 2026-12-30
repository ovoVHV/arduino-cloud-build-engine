package compiler

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Adding Wire changes the CLI's include search path, invalidating even the
// SrcWrapper objects. Keep each profile's objects and discovery indexes together.
type bluePillSeeds struct {
	base, wire *bluePillSeed
}

// An immutable snapshot, populated only by a fixed, trusted sketch. No job
// ever gets a writable mapping or link to another job's compiler cache.
type bluePillSeed struct {
	digest, fqbn string
	wire         bool
	files        map[string][]byte
}

const (
	bluePillSeedBytes = 32 << 20
	bluePillSeedFiles = 4096
)

func (r *Runner) bluePillDigest() (string, error) {
	value, _ := r.environment.Load(boards.BluePillF103C8)
	digest, _ := value.(string)
	if !r.cfg.Sandbox.EnableBwrap || digest == "" {
		return "", errors.New("Blue Pill prewarm requires an audited bwrap environment")
	}
	return digest, nil
}

func (r *Runner) PrepareBluePill(ctx context.Context) error {
	digest, err := r.bluePillDigest()
	if err != nil {
		return err
	}
	base := &bluePillSeed{digest: digest}
	if err := r.prepareBluePillSeed(ctx, base, nil, false); err != nil {
		return fmt.Errorf("base: %w", err)
	}
	wire := &bluePillSeed{digest: digest, wire: true}
	if err := r.prepareBluePillSeed(ctx, wire, nil, false); err != nil {
		r.bluePill.Store(&bluePillSeeds{base: base})
		return fmt.Errorf("Wire (base still available): %w", err)
	}
	r.bluePill.Store(&bluePillSeeds{base: base, wire: wire})
	return nil
}

func (r *Runner) prepareBluePillSeed(ctx context.Context, seed *bluePillSeed, opts map[string]string, persist bool) error {
	id, code := "bluepill-prewarm", "void setup() {}\nvoid loop() {}\n"
	if seed.wire {
		id, code = "bluepill-wire-prewarm", "#include <Wire.h>\nvoid setup(){Wire.begin();}\nvoid loop(){}\n"
	}
	input, err := boards.ValidateAndNormalize(boards.BluePillF103C8, opts, code, nil)
	if err != nil {
		return err
	}
	seed.fqbn = input.FullFQBN
	if r.loadBluePillSeed(seed) {
		return nil
	}
	_, err = r.compile(ctx, CompileInput{JobID: id, Input: input}, seed)
	if err == nil && persist {
		return r.saveBluePillSeed(seed)
	}
	return err
}

// CLI dependency indexes use stable /work paths inside bwrap. Preserve the
// indexes alongside the SDK objects, never the sketch or its build products.
func (s *bluePillSeed) sdkFile(name string) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != filepath.FromSlash(name) {
		return false
	}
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
		if parts[2] == "libraries" {
			if len(parts) < 5 || !(parts[3] == "SrcWrapper" || s.wire && parts[3] == "Wire") {
				return false
			}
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
		if err != nil || !s.sdkFile(name) {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		size += info.Size()
		if !info.Mode().IsRegular() || size > bluePillSeedBytes || len(s.files) >= bluePillSeedFiles {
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
	seeds := r.bluePill.Load()
	if seeds == nil || !r.cfg.Sandbox.EnableBwrap || len(in.Files) != 1 {
		return nil
	}
	s := seeds.base
	// A hint only: CLI still resolves all includes and builds the sketch afresh.
	if seeds.wire != nil {
		for _, ref := range extractActiveIncludes(in.Files["sketch.ino"], nil) {
			if !ref.Conditional && ref.Header == "Wire.h" {
				s = seeds.wire
				break
			}
		}
	}
	if s == nil {
		return nil
	}
	if digest, _ := r.environment.Load(in.Spec.BaseFQBN); digest != s.digest {
		return nil
	}
	// Only the two defaults stay resident. Other exact menu combinations are
	// loaded on demand, never generated on the request path.
	if in.FullFQBN != s.fqbn {
		s = &bluePillSeed{digest: s.digest, fqbn: in.FullFQBN, wire: s.wire}
		if !r.loadBluePillSeed(s) {
			return nil
		}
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
