package compiler

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// Run with a disposable runtime cache and the display and both touch drivers installed.
func TestLiveS3DisplayDeps(t *testing.T) {
	base := os.Getenv("ACBE_TEST_DISPLAY_BASE")
	if base == "" {
		t.Skip("set ACBE_TEST_DISPLAY_BASE to an isolated ESP32 SDK")
	}
	tmp, err := os.MkdirTemp("/dev/shm", "acbe-display-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	r, err := NewRunner(RunnerConfig{
		BaseDir: base, TmpBase: tmp, RequireTmpfs: true, EnableFastPath: true,
		EnableSplitLink: true, Idle: func() bool { return false },
		Sandbox: sandbox.Config{BaseDir: base, EnableBwrap: true, EnableCgroupV2: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer r.WaitPendingMaterializations()
	const board = "esp32:esp32:esp32s3"
	const display = `#include <SPI.h>
#include <WiFi.h>
#include <WebServer.h>
#include <ESP32Servo.h>
#include <Adafruit_GFX.h>
#include <Adafruit_ILI9341.h>
Adafruit_ILI9341 display(10, 9);
WebServer server(80);
Servo arm;
void setup() {
  SPI.begin();
  display.begin();
  display.fillScreen(ILI9341_BLACK);
  arm.attach(5);
  WiFi.mode(WIFI_AP);
  server.begin();
}
void loop() { server.handleClient(); delay(10); }
`
	const stmpe, tsc = "Adafruit_STMPE610", "Adafruit_TSC2007"
	for _, tc := range []struct {
		name, driver string
	}{
		{"display", ""}, {"stmpe", stmpe}, {"tsc", tsc}, {"display-again", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code := display
			if tc.driver != "" {
				code = "#include <" + tc.driver + ".h>\n" + tc.driver + " touch;\n" +
					strings.Replace(code, "SPI.begin();", "SPI.begin(); touch.begin();", 1)
			}
			in, err := boards.ValidateAndNormalize(board, nil, code, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			out, err := r.Compile(ctx, CompileInput{JobID: "s3-deps-" + tc.name, Input: in, OnLogLine: func(line string) {
				if strings.Contains(line, "fallback to arduino-cli") {
					t.Errorf("unexpected %s", line)
					cancel()
				}
			}})
			if err != nil {
				if out != nil {
					t.Log(out.Logs)
				}
				t.Fatal(err)
			}
			t.Logf("%s %d bytes, libraries=%v", out.CompileTime, out.FirmwareSize, out.Libraries)
			if !out.FastPath || out.FirmwareSize == 0 || !slices.Contains(out.Libraries, "Adafruit_ILI9341") {
				t.Fatal("display did not build on the fast path")
			}
			for _, driver := range []string{stmpe, tsc} {
				if slices.Contains(out.Libraries, driver) != (tc.driver == driver) {
					t.Errorf("unexpected dependency list for %s", driver)
				}
			}
		})
	}

	// A real duplicate across translation units must not silently succeed,
	// nor should the CLI retry erase the first link diagnostic on timeout.
	t.Run("duplicate", func(t *testing.T) {
		in, err := boards.ValidateAndNormalize(board, nil, "", map[string]string{
			"sketch.ino": "int sharedValue = 1;\nvoid setup(){}\nvoid loop(){}\n",
			"extra.cpp":  "int sharedValue = 2;\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		const budget = 10 * time.Second
		out, err := r.Compile(context.Background(), CompileInput{
			JobID: "s3-deps-duplicate", Input: in, StandardLink: true,
			Limits: sandbox.Limits{Timeout: budget},
		})
		if err == nil || out == nil || len(out.FirmwareBytes) != 0 {
			t.Fatalf("expected link failure, got %v", err)
		}
		t.Logf("%s: %v", out.CompileTime, err)
		if strings.Contains(err.Error(), "timeout") {
			if !strings.Contains(err.Error(), "multiple definition") || strings.Contains(err.Error(), "sharedValue") || out.CompileTime > budget+time.Second {
				t.Fatal("lost link diagnosis or exceeded retry budget")
			}
		} else if !strings.Contains(out.Logs, "multiple definition") {
			t.Fatal("missing duplicate symbol diagnostic")
		}
	})
}
