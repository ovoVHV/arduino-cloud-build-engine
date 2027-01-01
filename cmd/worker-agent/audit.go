package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/worker"
)

type coreSpec struct{ Version, BaseDir string }
type auditResult struct {
	pool    boards.ArchPool
	envs    map[string]*bom.EnvironmentManifest
	targets map[string]worker.RuntimeTarget
	err     error
}

// A pool is eligible to consume jobs only after every configured core has passed.
// A digest cache is shared by these goroutines, then discarded at the end of startup.
func auditPools(ctx context.Context, pools []boards.ArchPool, base string, cores []coreSpec, runner *compiler.Runner, versions map[string]*compiler.Runner, require, enableAVR32U4, enableModels bool, parallel int) <-chan auditResult {
	out := make(chan auditResult, len(pools))
	batch := bom.NewAuditBatch(os.Getenv("ACBE_AUDIT_CACHE_DIR"))
	if parallel < 1 {
		parallel = 1
	}
	if parallel > 4 {
		parallel = 4
	}
	limit := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	var failed atomic.Bool
	for _, pool := range pools {
		wg.Add(1)
		go func(pool boards.ArchPool) {
			defer wg.Done()
			result := auditResult{pool: pool}
			start := time.Now()
			defer func() {
				if result.err != nil {
					failed.Store(true)
				}
				out <- result
			}()
			targets := cores
			multi := pool.IsESP32() && len(cores) > 0
			if !multi {
				targets = []coreSpec{{BaseDir: base}}
			} else {
				result.targets = make(map[string]worker.RuntimeTarget)
			}
			for _, c := range targets {
				select {
				case limit <- struct{}{}:
				case <-ctx.Done():
					result.err = ctx.Err()
					return
				}
				envs, err := worker.CollectPoolEnvironments(bom.CollectorOptions{BaseDir: c.BaseDir, RequirePrecompiledCore: require, EnableAVR32U4: enableAVR32U4, EnableModels: enableModels, Batch: batch}, pool)
				<-limit
				if err != nil {
					result.err = fmt.Errorf("audit %s/%s: %w", pool, c.Version, err)
					return
				}
				r := runner
				if multi {
					r = versions[c.Version]
				}
				for fqbn, env := range envs {
					if multi && env.CoreVersion != c.Version {
						result.err = fmt.Errorf("wrong core for %s", fqbn)
						return
					}
					r.BindEnvironment(fqbn, env.EnvironmentDigest)
					log.Printf("audited %s pool=%s core=%s env_digest=%s", fqbn, pool, env.CoreVersion, env.EnvironmentDigest[:16])
				}
				if multi {
					result.targets[c.Version] = worker.RuntimeTarget{CoreVersion: c.Version, BaseDir: c.BaseDir, Compiler: r, Envs: envs}
				} else {
					result.envs = envs
				}
			}
			log.Printf("audit complete pool=%s duration=%s", pool, time.Since(start))
		}(pool)
	}
	go func() {
		wg.Wait()
		if !failed.Load() {
			if err := batch.Save(); err != nil {
				log.Printf("audit index write failed: %v", err)
			}
		}
		close(out)
	}()
	return out
}
