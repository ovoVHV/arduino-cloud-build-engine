package compiler

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// CanWarmPreset only permits boards bound by this process's environment audit.
func (r *Runner) CanWarmPreset(fqbn string) bool {
	digest, ok := r.environment.Load(fqbn)
	spec, known := boards.Lookup(fqbn)
	return ok && digest != "" && known && spec.ArchPool.IsESP32() && !boards.IsModelBoard(fqbn) &&
		r.cfg.EnableFastPath && (!r.cfg.EnableSplitLink || r.AllowsSplitLink(fqbn))
}

// WarmPreset runs a trusted seed through the normal sandbox and cache keys.
// A separate runner owns its pending materializations. Waiting on the live
// runner here would race with new foreground calls to WaitGroup.Add.
func (r *Runner) WarmPreset(ctx context.Context, input *boards.NormalizedInput, quiet func() bool, persist bool) (time.Duration, error) {
	if input == nil || !r.CanWarmPreset(input.Spec.BaseFQBN) || quiet == nil {
		return 0, errors.New("preset requires an eligible audited fast-path board")
	}
	cfg := r.cfg
	cfg.Sandbox.Background = true
	cfg.Idle = quiet
	cfg.Stopping = ctx.Done()
	seed, err := NewRunner(cfg)
	if err != nil {
		return 0, err
	}
	digest, _ := r.environment.Load(input.Spec.BaseFQBN)
	seed.libReuse = r.libReuse
	seed.BindEnvironment(input.Spec.BaseFQBN, digest.(string))
	for pass := 0; pass < 2; pass++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if !seed.allowWarmup() {
			return 0, ErrWarmupBusy
		}
		out, err := seed.Compile(ctx, CompileInput{JobID: "preset-" + randomHex(8), Input: input})
		seed.WaitPendingMaterializations()
		if err != nil {
			return 0, fmt.Errorf("preset compile: %w", err)
		}
		if out.FastPath && out.SplitLink == cfg.EnableSplitLink && len(out.FirmwareBytes) > 0 {
			if persist && r.cfg.PresetDir != "" {
				if pass == 0 && out.seedPCH == "" {
					continue
				}
				unpin, e := r.pinRuntime()
				if e != nil {
					return 0, e
				}
				defer unpin()
				// The display PCH exceeds the snapshot limit. Save only the archive
				// in its own slot; never replace the basic board PCH or NeoPixel.
				if oledArchive(input.Spec.Chip, out.seedLib) {
					return out.CompileTime, r.auxSeed(input.Spec.Chip, out.seedLib, true)
				}
				for _, dir := range []string{out.seedPCH, out.seedLib} {
					if err := r.auxSeed(input.Spec.Chip, dir, true); err != nil {
						return 0, err
					}
				}
				if err := r.SavePreset(input); err != nil {
					return 0, err
				}
			}
			return out.CompileTime, nil
		}
		// The first pass can materialize a profile or an experimental base.
	}
	return 0, errors.New("preset did not reach the configured fast path after warmup")
}

var ErrWarmupBusy = errors.New("foreground work or disk pressure")

// WarmLibrary only resolves an installed SDK header on an audited default
// profile. No sketch, firmware or split-link base is needed for this path.
func (r *Runner) WarmLibrary(ctx context.Context, fqbn, header string, quiet func() bool) (bool, error) {
	digest, ok := r.environment.Load(fqbn)
	spec, known := boards.Lookup(fqbn)
	if !known || !ok || digest == "" || !r.cfg.EnableFastPath || quiet == nil {
		return false, errors.New("library warmup requires an audited fast-path board")
	}
	if !quiet() {
		return false, ErrWarmupBusy
	}
	unpin, ok := r.pinWarmup()
	if !ok {
		return false, ErrWarmupBusy
	}
	defer unpin()
	prof, err := loadFastPathProfile(r.cfg.BaseDir, spec)
	if err != nil {
		return false, err
	}
	if prof.SchemaVersion < 2 {
		return false, errors.New("library warmup requires v2 profiles")
	}
	reg, err := DiscoverLibraries(r.cfg.BaseDir, spec)
	if err != nil {
		return false, err
	}
	lib := reg.pickBestLibrary(header)
	if lib == nil || lib.Scope != "user" || lib.ArchScore == 0 || len(lib.SourceFiles) == 0 || lib.PrecompiledFull {
		return false, fmt.Errorf("no compatible SDK sources for %s", header)
	}
	inc, deps, err := ResolveLibraryOwnDeps(lib, prof, spec, reg)
	if err != nil {
		return false, err
	}
	cfg := r.cfg
	cfg.Sandbox.Background = true
	cfg.Idle = quiet
	cfg.Stopping = ctx.Done()
	seed, err := NewRunner(cfg)
	if err != nil {
		return false, err
	}
	if !seed.allowWarmup() {
		return false, ErrWarmupBusy
	}
	art, err := seed.EnsureLibraryCompiled(ctx, prof, spec, lib, inc, deps)
	if err != nil {
		return false, err
	}
	// The 3 MiB U8g2 header still costs several seconds per sketch when the
	// archive hits. Use exactly the same planner as foreground builds.
	if header == "U8g2lib.h" && configuredMaxPCHCacheBytes() > 0 {
		if !seed.allowWarmup() {
			return art.FromCache, ErrWarmupBusy
		}
		files := map[string]string{"sketch.ino": "#include <U8g2lib.h>\n"}
		resolved, err := ResolveSketchLibraries(files, prof, spec, reg)
		if err != nil {
			return art.FromCache, err
		}
		hp, _ := seed.EnsureDynamicHeavyPCH(ctx, prof, spec, files, reg, resolved, false, false)
		if hp == "" {
			return art.FromCache, errors.New("U8g2 archive ready but PCH unavailable")
		}
	}
	return art.FromCache, nil
}
