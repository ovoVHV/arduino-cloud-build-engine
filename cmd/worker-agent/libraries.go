package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/worker"
)

type libraryTarget struct {
	runner *compiler.Runner
	fqbn   string
	header string
}

func libraryPlan(esp, avr *compiler.Runner, core string) []libraryTarget {
	if core == "" {
		return nil
	}
	var plan []libraryTarget
	for _, header := range []string{"U8g2lib.h", "FastLED.h", "lvgl.h"} {
		// The installed FastLED 3.7.x RMT backend requires ESP-IDF 5.x.
		if header != "FastLED.h" || core == "3.3.13" {
			for _, chip := range []string{"esp32s3", "esp32", "esp32c3"} {
				plan = append(plan, libraryTarget{esp, "esp32:esp32:" + chip, header})
			}
		}
		if header != "lvgl.h" {
			plan = append(plan, libraryTarget{avr, "arduino:avr:nano", header})
		}
	}
	return plan
}

func (target libraryTarget) build(ctx context.Context, quiet func() bool) error {
	work, stop := context.WithTimeout(ctx, 4*time.Minute)
	defer stop()
	start := time.Now()
	hit, err := target.runner.WarmLibrary(work, target.fqbn, target.header, quiet)
	if err == nil {
		log.Printf("SDK library %s %s archive_hit=%t elapsed_ms=%d", target.fqbn, target.header, hit, time.Since(start).Milliseconds())
	}
	return err
}

// At most one target per tick. Never queue behind or consume the final
// foreground slot, and back off on a missing/incompatible SDK package.
func refreshLibraries(ctx context.Context, plan []libraryTarget, gate *worker.PriorityCompileGate) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	due := make([]time.Time, len(plan))
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			for i, target := range plan {
				if now.Before(due[i]) {
					continue
				}
				release, quiet, ok := gate.TryReserveWarmup()
				if !ok {
					break
				}
				err := target.build(ctx, quiet)
				release()
				due[i] = time.Now().Add(6 * time.Hour)
				if errors.Is(err, compiler.ErrWarmupBusy) {
					due[i] = time.Now().Add(10 * time.Minute)
				} else if err != nil {
					log.Printf("SDK library %s %s deferred: %v", target.fqbn, target.header, err)
				}
				break
			}
		}
	}
}
