package compiler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestLibraryWarmupGuards(t *testing.T) {
	r, err := NewRunner(RunnerConfig{BaseDir: t.TempDir(), EnableFastPath: true})
	if err != nil {
		t.Fatal(err)
	}
	const board = "esp32:esp32:esp32s3"
	if _, err := r.WarmLibrary(context.Background(), board, "lvgl.h", func() bool { return true }); err == nil {
		t.Fatal("accepted unaudited board")
	}
	r.BindEnvironment(board, "test")
	if _, err := r.WarmLibrary(context.Background(), board, "lvgl.h", func() bool { return false }); err != ErrWarmupBusy {
		t.Fatal("did not yield to foreground")
	}
	lib := &LibraryInfo{Scope: "user", DirName: "lvgl"}
	if len(sketchLibraryOverrideFiles(map[string]string{"lv_conf.h": ""}, lib)) != 1 ||
		len(sketchLibraryOverrideFiles(map[string]string{"other.h": ""}, lib)) != 0 {
		t.Fatal("LVGL configuration was not isolated")
	}
}

func TestStageMarkers(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().Truncate(time.Second)
	for name, offset := range map[string]time.Duration{"begin": time.Second, "end": 1500 * time.Millisecond} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, now.Add(offset), now.Add(offset)); err != nil {
			t.Fatal(err)
		}
	}
	end := now.Add(2 * time.Second)
	if ms := markerMS(dir, now, end, "begin", "end"); ms == nil || *ms != 500 ||
		markerMS(dir, now, end, "end", "begin") != nil || markerMS(dir, now, end, "", "missing") != nil {
		t.Fatal("invalid timing window")
	}
}

// Run after -prepare-libraries, with isolated mounts for the staged SDK.
func TestPreparedLibraries(t *testing.T) {
	esp, avr := os.Getenv("ACBE_TEST_HEAVY_ESP"), os.Getenv("ACBE_TEST_HEAVY_AVR")
	if esp == "" || avr == "" {
		t.Skip("requires prepared ESP32 and AVR SDKs")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-heavy-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	const oled = "#include <U8g2lib.h>\nU8G2_SSD1306_128X64_NONAME_1_HW_I2C oled(U8G2_R0);\nvoid setup(){oled.begin();} void loop(){}"
	const led = "#include <FastLED.h>\nCRGB leds[2];\nvoid setup(){FastLED.addLeds<WS2812, 5, GRB>(leds, 2); FastLED.show();} void loop(){}"
	const lv = "#include <lvgl.h>\nstatic_assert(LV_COLOR_DEPTH == 16, \"depth\");\nvoid setup(){lv_init();} void loop(){lv_timer_handler();}"
	for _, chip := range []string{"esp32s3", "esp32", "esp32c3", "nano"} {
		base, board := esp, "esp32:esp32:"+chip
		if chip == "nano" {
			base, board = avr, "arduino:avr:nano"
		}
		r, err := NewRunner(RunnerConfig{
			BaseDir: base, TmpBase: tmp, RequireTmpfs: true, EnableFastPath: true, ManagedCache: true,
			EnableSplitLink: true, Idle: func() bool { return false },
			Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer r.WaitPendingMaterializations()
		test := func(t *testing.T, name, code, status string, files map[string]string) {
			t.Helper()
			if files != nil {
				files["sketch.ino"] = code
				code = ""
			}
			in, err := boards.ValidateAndNormalize(board, nil, code, files)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(context.Background(), 3*time.Minute)
			defer stop()
			out, err := r.Compile(ctx, CompileInput{JobID: "heavy-" + randomHex(6), Input: in, OnLogLine: func(line string) {
				if strings.Contains(line, "fallback to arduino-cli") {
					t.Log(line)
					stop()
				}
			}})
			if err != nil {
				if out != nil {
					t.Log(out.Logs)
				}
				t.Fatal(err)
			}
			raw, _ := json.Marshal(out.Stages)
			t.Logf("%s %s %s %d bytes %v %s", chip, name, out.CompileTime, out.FirmwareSize, out.Libraries, raw)
			if name == "U8g2" && !strings.HasPrefix(out.PCH, "dyn:") {
				t.Errorf("missing U8g2 PCH: %s", out.PCH)
			}
			i := slices.Index(out.Libraries, name)
			if !out.FastPath || out.FirmwareSize == 0 || out.Stages == nil || out.Stages.LinkMS == nil ||
				i < 0 || i >= len(out.Stages.Libraries) || out.Stages.Libraries[i].Status != status {
				t.Fatalf("expected %s via %s", name, status)
			}
		}
		t.Run(chip+"/U8g2", func(t *testing.T) { test(t, "U8g2", oled, "hit", nil) })
		t.Run(chip+"/FastLED", func(t *testing.T) { test(t, "FastLED", led, "hit", nil) })
		if chip != "nano" {
			t.Run(chip+"/lvgl", func(t *testing.T) { test(t, "lvgl", lv, "hit", nil) })
		}
		if chip == "esp32s3" {
			t.Run(chip+"/custom", func(t *testing.T) {
				conf := map[string]string{"lv_conf.h": "#define LV_CONF_H\n#define LV_COLOR_DEPTH 32\n"}
				code := strings.Replace(lv, "== 16", "== 32", 1)
				test(t, "lvgl", code, "override", conf)
				test(t, "lvgl", code+"\n// edit", "override_hit", conf)
				test(t, "lvgl", lv, "hit", nil)
			})
		}
	}
}
