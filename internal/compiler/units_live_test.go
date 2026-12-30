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
