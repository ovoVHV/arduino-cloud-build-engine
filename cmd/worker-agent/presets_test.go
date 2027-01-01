package main

import (
	"context"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
)

func TestPresetPlanIsolatesConfiguredSDKs(t *testing.T) {
	first, second := new(compiler.Runner), new(compiler.Runner)
	fixed := append(append([]hotPreset{}, hotPresets...), oledPreset)
	sdks := []coreSpec{{Version: "3.3.13"}, {Version: "4.0.0"}}
	runners := map[string]*compiler.Runner{"3.3.13": first, "4.0.0": second}
	plan := presetPlan(sdks, runners, first, fixed)
	if len(plan) != 2 || plan[0].runner != first || plan[1].runner != second || plan[1].version != "4.0.0" || plan[1].start <= plan[0].start {
		t.Fatal("wrong SDK schedule")
	}
	if len(plan[0].fixed) != 3 || !strings.Contains(plan[0].fixed[0].code, "NeoPixel") || len(plan[1].fixed) != 2 {
		t.Fatal("default presets overwritten")
	}
	for i, p := range plan[1].fixed {
		input, err := p.input(plan[1].version)
		if err != nil || input == nil || strings.Contains(p.code, "#include") || input.Spec.BaseFQBN != hotPresets[i].fqbn || len(input.BoardOptions) == 0 {
			t.Fatal("bad secondary SDK seed", err)
		}
	}
	if single := presetPlan(nil, nil, first, fixed); len(single) != 1 || single[0].runner != first || single[0].version != "" {
		t.Fatal("lost legacy single core")
	}
}

func TestPresetApprovalAndOptions(t *testing.T) {
	s3, err := hotPresets[0].input("3.3.13")
	if err != nil || s3.FullFQBN != "esp32:esp32:esp32s3:CDCOnBoot=cdc,FlashSize=16M,PSRAM=opi,PartitionScheme=app3M_fat9M_16MB" {
		t.Fatalf("S3 %v %v", s3, err)
	}
	c3, err := hotPresets[1].input("3.3.13")
	if err != nil || c3.FullFQBN != "esp32:esp32:esp32c3:CDCOnBoot=cdc" {
		t.Fatalf("C3 %v %v", c3, err)
	}
	oled, err := oledPreset.input("3.3.13")
	if err != nil || oled.FullFQBN != s3.FullFQBN || oledPreset.id == hotPresets[0].id {
		t.Fatalf("OLED seed must share S3 options, not the refresh slot: %v %v", oled, err)
	}
	r, err := compiler.NewRunner(compiler.RunnerConfig{BaseDir: t.TempDir(), TmpBase: t.TempDir(), EnableSplitLink: true, EnableFastPath: true, SplitLinkBoards: map[string]bool{s3.Spec.BaseFQBN: true}})
	if err != nil {
		t.Fatal(err)
	}
	if r.CanWarmPreset(s3.Spec.BaseFQBN) {
		t.Fatal("missing audit allowed")
	}
	r.BindEnvironment(s3.Spec.BaseFQBN, "s3")
	r.BindEnvironment(c3.Spec.BaseFQBN, "c3")
	if !r.CanWarmPreset(s3.Spec.BaseFQBN) || r.CanWarmPreset(c3.Spec.BaseFQBN) {
		t.Fatal("split allowlist ignored")
	}
	if _, err := r.WarmPreset(context.Background(), s3, func() bool { return false }, false); err != compiler.ErrWarmupBusy {
		t.Fatalf("should defer while busy, got %v", err)
	}
}
