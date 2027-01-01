package compiler

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestLiveSoloSketch(t *testing.T) {
	base := os.Getenv("ACBE_TEST_SOLO_BASE")
	if base == "" {
		t.Skip("requires an audited AVR and ESP32 SDK with sandbox support")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-solo-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	r, err := NewRunner(RunnerConfig{
		Incremental: true, BaseDir: base, TmpBase: tmp, RequireTmpfs: true, ManagedCache: true, EnableFastPath: true,
		Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true, Background: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, board := range []string{"arduino:avr:nano", "esp32:esp32:esp32c3"} {
		t.Run(board, func(t *testing.T) {
			r.BindEnvironment(board, "solo-test")
			files := map[string]string{
				"sketch.ino": "#include \"local.h\"\n#include <Arduino.h>\nvoid setup(){}\nvoid loop(){delay(PAUSE_MS);}\n",
				"local.h":    "#include \"interval.h\"\n" + strings.Repeat("static_assert(true, \"ok\");\n", 350),
			}
			build := func(owner, value, want string) string {
				t.Helper()
				files["interval.h"] = "#define PAUSE_MS " + value + "\n"
				in, err := boards.ValidateAndNormalize(board, nil, "", files)
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.Compile(context.Background(), CompileInput{OwnerID: owner, JobID: "solo-" + randomHex(6), Input: in})
				r.WaitPendingMaterializations()
				if err != nil || out == nil || !out.FastPath || out.SHA256 == "" || !strings.Contains(out.Logs, "units="+want) {
					t.Fatalf("unexpected build for %s %s, expected %s: %v", owner, value, want, err)
				}
				t.Logf("%s %s units=%s time=%s sha256=%s", owner, value, want, out.CompileTime, out.SHA256)
				return out.SHA256
			}
			base := build("first", "200", "0/1")
			if build("first", "301", "0/1") == base || build("first", "200", "1/1") != base || build("second", "200", "0/1") != base {
				t.Fatal("stale or inconsistent single-unit firmware")
			}
		})
	}
}

// Opt-in only. Run against a disposable S3 SDK runtime cache with ccache 4,
// bubblewrap and systemd cgroups, without starting an API or storing firmware.
func TestLiveIncrementalS3(t *testing.T) {
	base := os.Getenv("ACBE_TEST_INCREMENTAL_BASE")
	if base == "" {
		t.Skip("set ACBE_TEST_INCREMENTAL_BASE to an isolated S3 SDK")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-units-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	r, err := NewRunner(RunnerConfig{Incremental: true, Idle: func() bool { return false }, BaseDir: base, TmpBase: tmp, ManagedCache: true, RequireTmpfs: true, EnableFastPath: true, EnableSplitLink: true, CompileJobs: 1, Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true}})
	if err != nil {
		t.Fatal(err)
	}
	const board = "esp32:esp32:esp32s3"
	r.BindEnvironment(board, "isolated-test-only")
	files := map[string]string{
		"sketch.ino": "#include \"main.h\"\n#include <Arduino.h>\nint color();\nvoid setup(){ Serial.begin(115200); Serial.print(color()+BIAS); } void loop(){delay(100);}",
		"main.h":     "#include \"config.h\"\n",
		"config.h":   "#define BIAS 7\n",
		"pixel.cpp":  "#include <Arduino.h>\n#include \"pixel.h\"\nextern \"C\" int scale(int);\nint color(){return scale(millis()+OFFSET);}",
		"pixel.h":    "#define OFFSET 5\n",
		"util.c":     "int scale(int val){return val*2;}",
	}
	var baseline, previous string
	// The local header preceding Arduino.h keeps this sketch off the PCH path.
	for i, want := range []string{"0/3", "2/3", "2/3", "2/3", "2/3", "0/3", "3/3", ""} {
		switch i {
		case 1:
			files["sketch.ino"] = strings.Replace(files["sketch.ino"], "delay(100)", "delay(200)", 1)
		case 2:
			files["pixel.h"] = "#define OFFSET 42\n"
		case 3:
			files["util.c"] = "int scale(int val){return val*3;}"
		case 4:
			files["config.h"] = "#define BIAS 19\n"
		case 7:
			r.cfg.Incremental = false
		}
		owner := "first"
		if i == 5 {
			owner = "second"
		}
		in, err := boards.ValidateAndNormalize(board, nil, "", files)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		fw, err := r.Compile(ctx, CompileInput{OwnerID: owner, JobID: fmt.Sprintf("units%d", i), Input: in})
		cancel()
		r.WaitPendingMaterializations()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("step=%d time=%s sha256=%s", i, fw.CompileTime, fw.SHA256)
		if want != "" && !strings.Contains(fw.Logs, "units="+want) {
			t.Fatalf("expected %s: %s", want, fw.Logs)
		}
		if i >= 1 && i <= 4 {
			if previous == fw.SHA256 {
				t.Fatalf("step %d ignored changed input", i)
			}
		}
		if i == 4 {
			baseline = fw.SHA256
		}
		if i >= 5 && fw.SHA256 != baseline {
			t.Fatal("incremental and clean firmware differ")
		}
		previous = fw.SHA256
	}
}
