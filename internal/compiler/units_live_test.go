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
		"sketch.ino": "int color();\nvoid setup(){ Serial.begin(115200); Serial.print(color()); } void loop(){delay(100);}",
		"pixel.cpp":  "#include <Arduino.h>\n#include \"pixel.h\"\nextern \"C\" int scale(int);\nint color(){return scale(millis()+OFFSET);}",
		"pixel.h":    "#define OFFSET 5\n",
		"util.c":     "int scale(int val){return val*2;}",
	}
	var baseline, previous string
	for i, want := range []string{"0/2", "2/2", "1/2", "1/2", "0/2", "2/2", ""} {
		switch i {
		case 1:
			files["sketch.ino"] += "\n// edit only the main file"
		case 2:
			files["pixel.h"] = "#define OFFSET 42\n"
		case 3:
			files["util.c"] = "int scale(int val){return val*3;}"
		case 6:
			r.cfg.Incremental = false
		}
		owner := "first"
		if i == 4 {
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
		if i == 2 || i == 3 {
			if previous == fw.SHA256 {
				t.Fatalf("step %d ignored changed input", i)
			}
		}
		if i == 3 {
			baseline = fw.SHA256
		}
		if i >= 4 && fw.SHA256 != baseline {
			t.Fatal("incremental and clean firmware differ")
		}
		previous = fw.SHA256
	}
}
