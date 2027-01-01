package compiler

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Only fixed, trusted fixtures on a disposable Linux SDK, never user inputs.
func TestAVRMatrixCLI(t *testing.T) {
	base := os.Getenv("ACBE_TEST_AVR_MATRIX_BASE")
	if base == "" {
		t.Skip("set ACBE_TEST_AVR_MATRIX_BASE after prepare-fastpath.sh avr")
	}
	for _, board := range []string{"uno", "nano", "mega", "leonardo", "micro", "pro"} {
		t.Run(board, func(t *testing.T) {
			fqbn := "arduino:avr:" + board
			var guard string
			if fqbn == boards.ProMini {
				guard = "#if !defined(ARDUINO_AVR_PRO) || !defined(__AVR_ATmega328P__) || F_CPU != 16000000L\n#error incorrect Pro Mini target\n#endif\n"
			}
			if boards.IsAVR32U4(fqbn) {
				macro := map[string]string{"leonardo": "ARDUINO_AVR_LEONARDO", "micro": "ARDUINO_AVR_MICRO"}[board]
				guard = fmt.Sprintf("#if !defined(__AVR_ATmega32U4__) || !defined(%s)\n#error incorrect target\n#endif\n", macro)
			}
			files := map[string]string{
				"sketch.ino": "#include \"Pulse.h\"\nvoid setup(){Serial.begin(115200);}\nvoid loop(){Serial.println(readPulse()+offsetValue());delay(250);}\n",
				"Pulse.cpp":  "#include <Arduino.h>\n#include <Wire.h>\n#include \"Pulse.h\"\n" + guard + "int readPulse(){Wire.begin();return analogRead(1)+PULSE_BASE;}\n",
				"Offset.cpp": "#include <Arduino.h>\nint offsetValue(){return millis()%17;}\n",
			}
			build := func(fast bool, value int) []byte {
				t.Helper()
				files["Pulse.h"] = fmt.Sprintf("#pragma once\nint readPulse();\nint offsetValue();\n#define PULSE_BASE %d\n", value)
				in, err := boards.ValidateAndNormalize(fqbn, nil, "", files)
				if err != nil {
					t.Fatal(err)
				}
				r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: t.TempDir(), CompileJobs: 2, EnableFastPath: fast})
				if err != nil {
					t.Fatal(err)
				}
				defer r.WaitPendingMaterializations()
				out, err := r.Compile(context.Background(), CompileInput{JobID: "avr-" + board, Input: in})
				if err != nil || out == nil || out.FastPath != fast || out.FirmwareExt != ".hex" || !bytes.HasPrefix(out.FirmwareBytes, []byte(":")) {
					if out != nil {
						t.Log(out.Logs)
					}
					t.Fatalf("%s fast=%t: missing or invalid AVR output: %v", board, fast, err)
				}
				t.Logf("fast=%t value=%d time=%s bytes=%d", fast, value, out.CompileTime, out.FirmwareSize)
				return out.FirmwareBytes
			}
			first := build(true, 13)
			edited := build(true, 24)
			if bytes.Equal(first, edited) || !bytes.Equal(edited, build(false, 24)) {
				t.Fatal("edited firmware stale or different from CLI")
			}
		})
	}
}
