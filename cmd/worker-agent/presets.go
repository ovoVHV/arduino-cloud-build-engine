package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/jobs"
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

var oledPreset = hotPreset{"s3_n16r8/u8g2", "esp32:esp32:esp32s3", `#include <Wire.h>
#include <U8g2lib.h>
U8G2_SH1106_128X64_NONAME_F_HW_I2C oled(U8G2_R0, U8X8_PIN_NONE);
void setup(){ oled.begin(); oled.clearBuffer(); oled.setFont(u8g2_font_6x10_tr); oled.drawStr(0, 10, "CK"); oled.sendBuffer(); }
void loop(){ delay(100); }`}

func (p hotPreset) input(version string) (*boards.NormalizedInput, error) {
	boardPreset, _, _ := strings.Cut(p.id, "/")
	_, presets := boards.OptionsSchemaForCore(p.fqbn, version)
	for _, option := range presets {
		if option.ID == boardPreset {
			return boards.ValidateAndNormalize(p.fqbn, option.Options, p.code, nil)
		}
	}
	return nil, fmt.Errorf("unknown preset %s", p.id)
}

type presetTarget struct {
	runner  *compiler.Runner
	version string
	fixed   []hotPreset
	start   time.Duration
}

// Other SDKs may not ship the default SDK's NeoPixel or display libraries.
// Seed just the two board profiles there. Each runner persists under its own
// SDK key; staggered refreshes still have to acquire the one shared idle slot.
func presetPlan(specs []coreSpec, runners map[string]*compiler.Runner, fallback *compiler.Runner, fixed []hotPreset) []presetTarget {
	if len(specs) == 0 {
		return []presetTarget{{fallback, "", fixed, 3 * time.Second}}
	}
	plan := make([]presetTarget, 0, len(specs))
	for i, spec := range specs {
		presets := fixed
		if i != 0 {
			presets = append([]hotPreset(nil), hotPresets...)
			for k := range presets {
				presets[k].code = "void setup(){Serial.begin(115200);} void loop(){delay(100);}"
			}
		}
		plan = append(plan, presetTarget{runners[spec.Version], spec.Version, presets, 3*time.Second + time.Duration(i)*20*time.Second})
	}
	return plan
}

// Never create a user job or publish a seed firmware. Refresh by normal use
// within GC's one-hour grace period. The pressure policy still takes priority.
func refreshPresets(ctx context.Context, target presetTarget, gate *worker.PriorityCompileGate, repo *jobs.PostgresRepository) {
	r, version, fixedPresets := target.runner, target.version, target.fixed
	var learnAt time.Time
	var learned []*boards.NormalizedInput
	next := make(map[string]time.Time)
	timer := time.NewTimer(target.start)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if !time.Now().Before(learnAt) && gate.WarmupAllowed() && version != "" {
			query, stop := context.WithTimeout(ctx, 2*time.Second)
			rows, err := repo.PopularOptions(query, version)
			stop()
			if err == nil {
				learned = choosePopular(rows, version, r.CanWarmPreset)
				learnAt = time.Now().Add(30 * time.Minute)
			} else {
				learnAt = time.Now().Add(5 * time.Minute)
			}
			for id, due := range next {
				if time.Now().After(due) {
					delete(next, id)
				}
			}
		}
		for i := 0; i < len(fixedPresets)+len(learned); i++ {
			if ctx.Err() != nil {
				return
			}
			fixed := i < len(fixedPresets)
			var id string
			var in *boards.NormalizedInput
			if fixed {
				p := fixedPresets[i]
				id = p.id
				if !r.CanWarmPreset(p.fqbn) {
					continue
				}
				var err error
				in, err = p.input(version)
				if err != nil {
					continue
				}
			} else {
				in = learned[i-len(fixedPresets)]
				id = "learned/" + in.FullFQBN
			}
			if time.Now().Before(next[id]) {
				continue
			}
			release, quiet, ok := gate.TryReserveWarmup()
			if !ok {
				break
			}
			start := time.Now()
			work, cancel := context.WithTimeout(ctx, 4*time.Minute)
			ms, err := r.WarmPreset(work, in, quiet, fixed)
			cancel()
			release()
			if errors.Is(err, compiler.ErrWarmupBusy) {
				break
			}
			if err != nil {
				log.Printf("preset %s core=%s deferred: %v", id, version, err)
				next[id] = time.Now().Add(10 * time.Minute)
				continue
			}
			log.Printf("preset %s core=%s ready compile_ms=%d total_ms=%d", id, version, ms.Milliseconds(), time.Since(start).Milliseconds())
			next[id] = time.Now().Add(30 * time.Minute)
		}
		timer.Reset(time.Minute)
	}
}

func preparePresets(ctx context.Context, r *compiler.Runner, version string, fixedPresets []hotPreset) error {
	for _, p := range fixedPresets {
		in, err := p.input(version)
		if err != nil {
			return err
		}
		if !r.CanWarmPreset(p.fqbn) {
			return fmt.Errorf("preset %s requires an audited fast-path board", p.id)
		}
		work, stop := context.WithTimeout(ctx, 4*time.Minute)
		d, err := r.WarmPreset(work, in, func() bool { return ctx.Err() == nil }, true)
		stop()
		if err != nil {
			return fmt.Errorf("prebuild %s: %w", p.id, err)
		}
		log.Printf("prebuilt preset %s core=%s compile_ms=%d", p.id, version, d.Milliseconds())
	}
	return nil
}

func choosePopular(rows []jobs.PopularOptions, version string, allowed func(string) bool) []*boards.NormalizedInput {
	const seed = "void setup(){ Serial.begin(115200); } void loop(){ delay(100); }"
	var out []*boards.NormalizedInput
	seen := map[string]bool{}
	for _, row := range rows {
		if !allowed(row.Board) || !strings.HasPrefix(row.Board, "esp32:esp32:") {
			continue
		}
		opts := map[string]string{}
		for k, v := range row.Options {
			switch k {
			case "PSRAM", "CDCOnBoot", "CPUFreq", "USBMode":
				opts[k] = v
			}
		}
		if len(opts) == 0 || boards.ValidateOptionsForCore(row.Board, version, opts) != nil {
			continue
		}
		in, e := boards.ValidateAndNormalize(row.Board, opts, seed, nil)
		if e != nil || seen[in.FullFQBN] || in.FullFQBN == "esp32:esp32:esp32s3:CDCOnBoot=cdc,PSRAM=opi" || in.FullFQBN == "esp32:esp32:esp32c3:CDCOnBoot=cdc" {
			continue
		}
		seen[in.FullFQBN] = true
		out = append(out, in)
		if len(out) == 2 {
			break
		}
	}
	return out
}
