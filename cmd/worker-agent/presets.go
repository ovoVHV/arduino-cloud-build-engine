package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/worker"
)

type hotPreset struct{ id, fqbn, code string }

var hotPresets = []hotPreset{
	{"s3_n16r8", "esp32:esp32:esp32s3", `#include <Adafruit_NeoPixel.h>
Adafruit_NeoPixel led(1, 48, NEO_GRB + NEO_KHZ800);
void setup(){ Serial.begin(115200); led.begin(); led.show(); }
void loop(){ delay(100); }`},
	{"c3_supermini", "esp32:esp32:esp32c3", "void setup(){ Serial.begin(115200); } void loop(){ delay(100); }"},
}

func (p hotPreset) input(version string) (*boards.NormalizedInput, error) {
	_, presets := boards.OptionsSchemaForCore(p.fqbn, version)
	for _, option := range presets {
		if option.ID == p.id {
			return boards.ValidateAndNormalize(p.fqbn, option.Options, p.code, nil)
		}
	}
	return nil, fmt.Errorf("unknown preset %s", p.id)
}

// Never create a user job or publish a seed firmware. Refresh by normal use
// within GC's one-hour grace period. The pressure policy still takes priority.
func refreshPresets(ctx context.Context, r *compiler.Runner, version string, gate *worker.PriorityCompileGate) {
	next := make(map[string]time.Time)
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		for _, p := range hotPresets {
			if ctx.Err() != nil {
				return
			}
			if time.Now().Before(next[p.id]) || !r.CanWarmPreset(p.fqbn) {
				continue
			}
			in, err := p.input(version)
			if err != nil {
				log.Printf("preset %s unavailable: %v", p.id, err)
				next[p.id] = time.Now().Add(time.Hour)
				continue
			}
			release, quiet, ok := gate.TryReserveWarmup()
			if !ok {
				break
			}
			start := time.Now()
			work, cancel := context.WithTimeout(ctx, 4*time.Minute)
			ms, err := r.WarmPreset(work, in, quiet)
			cancel()
			release()
			if errors.Is(err, compiler.ErrWarmupBusy) {
				break
			}
			if err != nil {
				log.Printf("preset %s core=%s deferred: %v", p.id, version, err)
				next[p.id] = time.Now().Add(10 * time.Minute)
				continue
			}
			log.Printf("preset %s core=%s ready split_ms=%d total_ms=%d", p.id, version, ms.Milliseconds(), time.Since(start).Milliseconds())
			next[p.id] = time.Now().Add(30 * time.Minute)
		}
		timer.Reset(time.Minute)
	}
}
