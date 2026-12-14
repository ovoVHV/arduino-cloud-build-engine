package compiler

import (
	"context"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler/cache"
)

// A lease spans a whole foreground build or background task. Use separate open
// descriptions so independent processes can safely share a runtime cache.
func (r *Runner) pinRuntime() (func(), error) {
	if !r.cfg.EnableFastPath {
		return func() {}, nil
	}
	root, _ := r.resolveRuntimeCacheRoot()
	return cache.Pin(root)
}
func (r *Runner) allowWarmup() bool {
	if r.cfg.Idle != nil && !r.cfg.Idle() {
		return false
	}
	return !cache.Pressure(r.cfg.BaseDir)
}
func (r *Runner) pinWarmup() (func(), bool) {
	if cache.Pressure(r.cfg.BaseDir) {
		return nil, false
	}
	unlock, err := r.pinRuntime()
	return unlock, err == nil
}

// Sleep outside the foreground gate. Saturated hosts discard speculative work
// after a bounded wait; another request can trigger it later.
func (r *Runner) waitForIdle() bool {
	if r.cfg.Idle == nil {
		return r.allowWarmup()
	}
	for n := 0; n < 100; n++ {
		if r.cfg.Stopping != nil {
			select {
			case <-r.cfg.Stopping:
				return false
			default:
			}
		}
		if r.cfg.Idle() {
			return r.allowWarmup()
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func touchCache(path string) {
	if st, err := os.Stat(path); err == nil && time.Since(st.ModTime()) > 5*time.Minute {
		now := time.Now()
		_ = os.Chtimes(path, now, now)
	}
}

func ManageCaches(ctx context.Context, runners []*Runner, policy cache.Policy, observe func(cache.Report)) {
	var roots []string
	for _, r := range runners {
		root, tmp := r.resolveRuntimeCacheRoot()
		if !tmp {
			roots = append(roots, root)
		}
	}
	if len(roots) == 0 {
		return
	}
	policy.PCHLimit = configuredMaxPCHCacheBytes()
	policy.OverrideLimit = maxOverrideLibCacheBytes
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		report, err := cache.Sweep(roots, policy)
		if err != nil {
			log.Printf("runtime cache sweep deferred: %v", err)
			timer.Reset(30 * time.Second)
			continue
		} else {
			if report.Reclaimed > 0 {
				for _, root := range roots {
					invalidatePCHMetaIndex(filepath.Join(root, "pch"))
				}
			}
			observe(report)
			log.Printf("runtime cache disk=%d%% before=%d planned=%d reclaimed=%d dry=%t", report.UsedPercent, report.Bytes, report.Planned, report.Reclaimed, report.DryRun)
		}
		timer.Reset(5 * time.Minute)
	}
}
