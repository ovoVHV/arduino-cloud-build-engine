package compiler

import (
	"context"
	"encoding/binary"
	"os"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// Opt in on a provisioned Linux host; exercise the production CLI sandbox, not a mock compiler.
func TestBluePillSandbox(t *testing.T) {
	base := os.Getenv("ACBE_TEST_STM32_BASE")
	if base == "" {
		t.Skip("set ACBE_TEST_STM32_BASE to a dedicated STM32 SDK")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-stm32-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	runner, err := NewRunner(RunnerConfig{
		BaseDir: base, TmpBase: tmp, RequireTmpfs: true, CompileJobs: 2,
		Sandbox: sandbox.Config{EnableBwrap: true, EnableCgroupV2: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, `void setup() { pinMode(PC13, OUTPUT); }
void loop() {
  digitalWrite(PC13, LOW);
  delay(250);
  digitalWrite(PC13, HIGH);
  delay(750);
}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := runner.Compile(context.Background(), CompileInput{JobID: "bluepill-smoke", Input: in})
	if err != nil {
		if out != nil {
			t.Log(out.Logs)
		}
		t.Fatal(err)
	}
	b := out.FirmwareBytes
	if out.FirmwareExt != ".bin" || len(b) < 64 || len(b) > 64*1024 || out.FastPath || out.SplitLink {
		t.Fatalf("unexpected output %s (%d bytes)", out.FirmwareName, len(b))
	}
	sp := binary.LittleEndian.Uint32(b)
	reset := binary.LittleEndian.Uint32(b[4:])
	if sp <= 0x20000000 || sp > 0x20005000 || sp%8 != 0 || reset&1 == 0 || reset < 0x08000040 || reset >= 0x08000000+uint32(len(b)) {
		t.Fatalf("invalid Blue Pill vectors: %#x %#x", sp, reset)
	}
	t.Logf("BIN %d bytes, SP %#x, reset %#x, SHA256 %s, compile %s", len(b), sp, reset, out.SHA256, out.CompileTime)
	runner.BindEnvironment(boards.BluePillF103C8, "sandbox-test")
	if err := runner.PrepareBluePill(context.Background()); err != nil {
		t.Fatal(err)
	}
	warm, err := runner.Compile(context.Background(), CompileInput{JobID: "bluepill-warm", Input: in})
	if err != nil {
		t.Fatal(err)
	}
	if warm.SHA256 != out.SHA256 {
		t.Fatalf("warm firmware differs: %s", warm.SHA256)
	}
	t.Logf("seeded BIN identical, compile %s", warm.CompileTime)
	in.Files["sketch.ino"] = "#include <Wire.h>\nvoid setup(){Wire.begin();}\nvoid loop(){delay(253);}\n"
	wire, err := runner.Compile(context.Background(), CompileInput{JobID: "bluepill-wire", Input: in})
	if err != nil {
		t.Fatal(err)
	}
	seeds := runner.bluePill.Swap(nil)
	baseline, err := runner.Compile(context.Background(), CompileInput{JobID: "bluepill-wire-baseline", Input: in})
	if err != nil {
		t.Fatal(err)
	}
	if wire.SHA256 != baseline.SHA256 || wire.SHA256 == warm.SHA256 {
		t.Fatal("Wire build mismatch or stale sketch")
	}
	t.Logf("Wire BIN identical, cold %s seeded %s", baseline.CompileTime, wire.CompileTime)
	runner.bluePill.Store(seeds)
	in.Files["sketch.ino"] = "#include <Wire.h>\nvoid setup(){Wire.begin();}\nvoid loop(){Wire.requestFrom(0x48, 1); delay(254);}\n"
	edited, err := runner.Compile(context.Background(), CompileInput{JobID: "bluepill-wire-edited", Input: in})
	if err != nil {
		t.Fatal(err)
	}
	if edited.SHA256 == wire.SHA256 {
		t.Fatal("Wire edit returned stale firmware")
	}
	t.Logf("Wire edit compile %s SHA256 %s", edited.CompileTime, edited.SHA256)
}
