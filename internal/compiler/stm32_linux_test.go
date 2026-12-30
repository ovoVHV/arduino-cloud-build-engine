package compiler

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// Exercise a combination not covered by any fixed warmup. Check both changes
// against clean builds with the same approved board options and no owner.
func TestBluePillIncrementalSandbox(t *testing.T) {
	base := os.Getenv("ACBE_TEST_STM32_BASE")
	if base == "" {
		t.Skip("set ACBE_TEST_STM32_BASE to a dedicated STM32 SDK")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-incr-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	runner, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: tmp, RequireTmpfs: true, Incremental: true, CompileJobs: 2, Sandbox: sandbox.Config{EnableBwrap: true, EnableCgroupV2: true}})
	if err != nil {
		t.Fatal(err)
	}
	runner.BindEnvironment(boards.BluePillF103C8, "sandbox-test")
	options := map[string]string{"opt": "o2std", "rtlib": "nanofp"}
	files := map[string]string{
		"app.h":   "#pragma once\nint waitTime();\n#define VALUE 32\n",
		"app.cpp": "#include \"app.h\"\nint waitTime(){return VALUE;}\n",
	}
	build := func(owner, job, delay string) *CompileOutput {
		t.Helper()
		files["sketch.ino"] = "#include <Wire.h>\n#include <SPI.h>\n#include \"app.h\"\nvoid setup(){Wire.begin();SPI.begin();}\nvoid loop(){delay(waitTime()+" + delay + ");}\n"
		in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, options, "", files)
		if err != nil {
			t.Fatal(err)
		}
		out, err := runner.Compile(context.Background(), CompileInput{OwnerID: owner, JobID: job, Input: in})
		if err != nil {
			if out != nil {
				t.Log(out.Logs)
			}
			t.Fatal(err)
		}
		t.Logf("%s: %s SHA256 %s", job, out.CompileTime, out.SHA256)
		return out
	}
	initial := build("sess:A", "multi-initial", "251")
	if len(runner.units.entries) != 1 {
		t.Fatal("missing snapshot")
	}
	edited := build("sess:A", "multi-edit", "252")
	if edited.SHA256 == initial.SHA256 || edited.SHA256 != build("", "multi-clean", "252").SHA256 {
		t.Fatal("sketch edit differs from cold build")
	}
	files["app.h"] = "#pragma once\nint waitTime();\n#define VALUE 43\n"
	header := build("sess:A", "multi-header", "252")
	if header.SHA256 == edited.SHA256 || header.SHA256 != build("", "multi-header-clean", "252").SHA256 {
		t.Fatal("header edit differs from cold build")
	}
	options = map[string]string{"usb": "CDCgen", "xserial": "none", "opt": "oslto", "dbg": "enable_sym"}
	build("sess:A", "multi-usb", "252")
}

const pc13Blink = `void setup() { pinMode(PC13, OUTPUT); }
void loop() {
  digitalWrite(PC13, LOW);
  delay(250);
  digitalWrite(PC13, HIGH);
  delay(750);
}
`

// Use a separately prepared, read-only store. No owner or result cache: this
// measures the first build for a new session, not an incremental rebuild.
func TestBluePillPresetsSandbox(t *testing.T) {
	base, dir := os.Getenv("ACBE_TEST_STM32_BASE"), os.Getenv("ACBE_TEST_STM32_PRESETS")
	if base == "" || dir == "" {
		t.Skip("set ACBE_TEST_STM32_BASE and ACBE_TEST_STM32_PRESETS after -prepare-presets")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-presets-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	r, err := NewRunner(RunnerConfig{BaseDir: base, PresetDir: dir, TmpBase: tmp, RequireTmpfs: true, CompileJobs: 2,
		Sandbox: sandbox.Config{EnableBwrap: true, EnableCgroupV2: true}})
	if err != nil {
		t.Fatal(err)
	}
	spec, _ := boards.Lookup(boards.BluePillF103C8)
	env, err := bom.CollectEnvironment(bom.CollectorOptions{BaseDir: base}, spec)
	if err != nil {
		t.Fatal(err)
	}
	r.BindEnvironment(spec.BaseFQBN, env.EnvironmentDigest)
	ctx := context.Background()
	if err := r.PrepareBluePill(ctx); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		opt  string
		wire bool
	}{{"o3std", false}, {"o0std", false}, {"o2lto", true}} {
		code := pc13Blink
		if tc.wire {
			code = "#include <Wire.h>\n" + strings.Replace(code, "pinMode", "Wire.begin(); pinMode", 1)
		}
		in, err := boards.ValidateAndNormalize(spec.BaseFQBN, map[string]string{"opt": tc.opt}, code, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !r.loadBluePillSeed(&bluePillSeed{digest: env.EnvironmentDigest, fqbn: in.FullFQBN, wire: tc.wire}) {
			t.Fatalf("missing preset %s Wire=%t", tc.opt, tc.wire)
		}
		build := func(mode string) *CompileOutput {
			t.Helper()
			out, err := r.Compile(ctx, CompileInput{JobID: "preset-" + tc.opt + "-" + mode, Input: in})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s Wire=%t %s %s BIN=%d SHA256=%s", tc.opt, tc.wire, mode, out.CompileTime, len(out.FirmwareBytes), out.SHA256)
			return out
		}
		warm := build("seeded")
		seeds := r.bluePill.Swap(nil)
		cold := build("clean")
		r.bluePill.Store(seeds)
		if !bytes.Equal(warm.FirmwareBytes, cold.FirmwareBytes) {
			t.Fatalf("%s clean and seeded firmware differ", tc.opt)
		}
		in.Files["sketch.ino"] = strings.Replace(code, "delay(250)", "delay(319)", 1)
		if build("edit").SHA256 == warm.SHA256 {
			t.Fatalf("%s returned stale sketch", tc.opt)
		}
	}
}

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
	in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, pc13Blink, nil)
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
