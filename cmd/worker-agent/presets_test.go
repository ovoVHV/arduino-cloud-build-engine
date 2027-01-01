package main

import (
	"context"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
)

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
