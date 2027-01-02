package compiler

import (
	"context"
	"errors"
	"fmt"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

type variantSeed struct {
	env   string
	entry *unitEntry
}

func (r *Runner) variantSeedFor(in *boards.NormalizedInput, env string) *unitEntry {
	if in.FullFQBN != in.Spec.BaseFQBN || env == "" {
		return nil
	}
	v, ok := r.variantSeeds.Load(in.FullFQBN)
	if !ok || v.(variantSeed).env != env {
		return nil
	}
	return v.(variantSeed).entry
}

// Only a fresh runner compiling this fixed sketch can publish shared results.
// The CLI still discovers libraries, preprocesses every source, and links and
// packages normally. No user cache, manifest, or writable directory is shared.
func (r *Runner) WarmVariant(ctx context.Context, id string) (int, error) {
	switch id {
	case boards.Pico, boards.Minima, boards.UnoR4WiFi:
	default:
		return 0, errors.New("unsupported variant")
	}
	value, _ := r.environment.Load(id)
	env, _ := value.(string)
	cfg := r.cfg
	if env == "" || !cfg.Incremental || !cfg.Sandbox.EnableBwrap || !cfg.Sandbox.EnableCgroupV2 {
		return 0, errors.New("variant warmup requires audited, isolated incremental builds")
	}
	in, err := boards.ValidateAndNormalize(id, nil, "void setup(){}\nvoid loop(){}\n", nil)
	if err != nil {
		return 0, err
	}
	cfg.CompileJobs = 1
	cfg.Sandbox.Background = true
	warm, err := NewRunner(cfg)
	if err != nil {
		return 0, err
	}
	defer warm.WaitPendingMaterializations()
	warm.BindEnvironment(id, env)
	const owner = "fixed-variant"
	if _, err := warm.Compile(ctx, CompileInput{
		JobID: "variant-" + randomHex(8), OwnerID: owner, Input: in,
	}); err != nil {
		return 0, err
	}
	entry := warm.units.load(unitScope(owner, env, in))
	if entry == nil || entry.bytes > 2<<20 || len(entry.files) < 2 {
		return 0, fmt.Errorf("missing or oversized variant snapshot for %s", id)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	r.variantSeeds.Store(id, variantSeed{env, entry})
	return entry.bytes, nil
}
