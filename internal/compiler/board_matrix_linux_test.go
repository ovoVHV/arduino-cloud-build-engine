package compiler

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// Opt in with a single isolated SDK and a comma-separated list of its FQBNs.
// Each board gets its own audited environment and private incremental cache.
func TestLiveBoardEdits(t *testing.T) {
	base := os.Getenv("ACBE_MATRIX_SDK")
	if base == "" {
		t.Skip("requires an isolated Linux SDK, bwrap and systemd cgroups")
	}
	batch := bom.NewAuditBatch("")
	for _, id := range strings.Split(os.Getenv("ACBE_MATRIX_BOARDS"), ",") {
		t.Run(id, func(t *testing.T) {
			spec, ok := boards.Lookup(id)
			if !ok {
				t.Fatalf("unknown board: %q", id)
			}
			stm := spec.ArchPool == boards.PoolSTM32
			env, err := bom.CollectEnvironment(bom.CollectorOptions{
				BaseDir: base, Batch: batch, RequirePrecompiledCore: !stm,
				EnableModels: true, EnableAVR32U4: true,
			}, spec)
			if err != nil {
				t.Fatal(err)
			}
			if want := os.Getenv("ACBE_MATRIX_CORE"); want != "" && env.CoreVersion != want {
				t.Fatalf("core %q, expected %q", env.CoreVersion, want)
			}
			tmp, err := os.MkdirTemp("/dev/shm", "acbe-matrix-")
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(tmp)
			r, err := NewRunner(RunnerConfig{
				BaseDir: base, TmpBase: tmp, ManagedCache: true, RequireTmpfs: true,
				EnableFastPath: !stm && spec.ArchPool != boards.PoolExtended,
				Incremental:    true, CompileJobs: 2, Idle: func() bool { return false },
				PresetDir: os.Getenv("ACBE_MATRIX_PRESETS"),
				Sandbox:   sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true, Background: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer r.WaitPendingMaterializations()
			r.BindEnvironment(id, env.EnvironmentDigest)
			if stm && r.cfg.PresetDir != "" {
				if err := r.PrepareBluePill(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string]string{
				"sketch.ino": "#include \"Pulse.h\"\n#include <Arduino.h>\nvoid setup(){}\nvoid loop(){delay(pulse()+offset());}\n",
				"Pulse.h":    "#pragma once\nint pulse();\nint offset();\n",
				"Pulse.cpp":  "#include \"Pulse.h\"\n#include \"Config.h\"\nint pulse(){return PERIOD_MS;}\n",
				"Offset.cpp": "#include \"Pulse.h\"\nint offset(){return 5;}\n",
			}
			type image struct {
				sha   string
				usage MemoryUsage
			}
			build := func(step, owner string) image {
				t.Helper()
				input, err := boards.ValidateAndNormalize(id, nil, "", files)
				if err != nil {
					t.Fatal(err)
				}
				if stm && step == "header" {
					session := r.stm32Session(owner, input, "")
					if session == nil || r.units.load(session.key) == nil {
						t.Fatal("no private STM32 snapshot for header edit")
					}
				}
				out, err := r.Compile(context.Background(), CompileInput{
					OwnerID: owner, JobID: "matrix-" + randomHex(8), Input: input, CoreVersion: env.CoreVersion,
				})
				if err != nil {
					if out != nil {
						t.Log(out.Logs)
					}
					t.Fatal(err)
				}
				if out == nil || out.Stages == nil || out.FQBN != input.FullFQBN || out.FirmwareExt != spec.Ext || out.SplitLink ||
					len(out.FirmwareBytes) == 0 || fmt.Sprintf("%x", sha256.Sum256(out.FirmwareBytes)) != out.SHA256 {
					t.Fatal("unexpected firmware target, link mode or checksum")
				}
				t.Logf("matrix %s %s %s ms=%d fast=%t hits=%d/%d bytes=%d sha=%s",
					id, env.CoreVersion, step, out.CompileTime.Milliseconds(), out.FastPath,
					out.Stages.UnitHits, out.Stages.Units, len(out.FirmwareBytes), out.SHA256)
				if out.FastPath != r.cfg.EnableFastPath {
					t.Fatal("unexpected compile path")
				}
				t.Logf("usage=%+v cli=%d", out.Usage, out.Stages.CLIMS)
				if !stm && (step == "header" || step == "seeded") {
					if out.Stages.UnitHits == 0 || out.Stages.UnitHits >= out.Stages.Units {
						t.Fatal("expected both reused and rebuilt units for a private header edit")
					}
				} else if out.Stages.UnitHits != 0 {
					t.Fatal("unexpected cache hit")
				}
				return image{out.SHA256, out.Usage}
			}
			files["Config.h"] = "#define PERIOD_MS 111\n"
			first := build("first", "matrix")
			owner := "matrix"
			if id == boards.Pico || id == boards.Minima || id == boards.UnoR4WiFi {
				size, err := r.WarmVariant(context.Background(), id)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("variant bytes=%d", size)
				owner = "new-project"
				if first != build("seeded", owner) {
					t.Fatal("variant changed firmware or resource usage")
				}
			}
			files["Config.h"] = "#define PERIOD_MS 567\n"
			edit := build("header", owner)
			if first.sha == edit.sha {
				t.Fatal("header edit not reflected in firmware")
			}
			if os.Getenv("ACBE_MATRIX_CLEAN") == "1" {
				r.bluePill.Store(nil)
				if edit != build("clean", "") {
					t.Fatal("header edit differs from a build without private cache or STM32 seed")
				}
			}
		})
	}
}
