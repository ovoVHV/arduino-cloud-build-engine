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
	return ok && digest != "" && r.AllowsSplitLink(fqbn)
}

// WarmPreset runs a trusted seed through the normal sandbox and cache keys.
// A separate runner owns its pending materializations. Waiting on the live
// runner here would race with new foreground calls to WaitGroup.Add.
func (r *Runner) WarmPreset(ctx context.Context, input *boards.NormalizedInput, quiet func() bool, persist bool) (time.Duration, error) {
	if input == nil || !r.CanWarmPreset(input.Spec.BaseFQBN) || quiet == nil {
		return 0, errors.New("preset missing audit or split-link permission")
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
		if out.SplitLink && len(out.FirmwareBytes) > 0 {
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
		// A cold first pass schedules the dynamic base. Confirm with a real
		// overlay before reporting a warm preset. Never force split-link.
	}
	return 0, errors.New("preset still using standard link after warmup")
}

var ErrWarmupBusy = errors.New("foreground work or disk pressure")
