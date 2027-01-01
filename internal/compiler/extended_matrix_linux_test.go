package compiler

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestExtendedMatrix(t *testing.T) {
	base := os.Getenv("ACBE_TEST_EXTENDED_BASE")
	if base == "" {
		t.Skip("requires isolated extended SDK and systemd sandbox")
	}
	r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: "/dev/shm/acbe-extended-test", RequireTmpfs: true, CompileJobs: 2,
		Sandbox: sandbox.Config{EnableBwrap: true, EnableCgroupV2: true, Background: true}})
	if err != nil {
		t.Fatal(err)
	}
	for id, macro := range map[string]string{
		boards.Pico: "RASPBERRY_PI_PICO", boards.Minima: "MINIMA", boards.UnoR4WiFi: "UNOWIFIR4",
		"esp8266:esp8266:generic": "ESP8266_GENERIC", "esp8266:esp8266:nodemcuv2": "ESP8266_NODEMCU_ESP12E",
		"esp8266:esp8266:d1_mini": "ESP8266_WEMOS_D1MINI",
	} {
		t.Run(macro, func(t *testing.T) {
			files := map[string]string{
				"sketch.ino": "#include \"Pulse.h\"\nvoid setup(){Serial.begin(115200);}\nvoid loop(){Serial.println(readPulse());delay(250);}\n",
				"Pulse.cpp":  "#include <Arduino.h>\n#include <Wire.h>\n#include \"Pulse.h\"\n#ifndef ARDUINO_" + macro + "\n#error wrong board\n#endif\nint readPulse(){Wire.begin();return PULSE_BASE;}\n",
			}
			if os.Getenv("ACBE_TEST_EXTENDED_LIBS") == "1" {
				files["Pulse.cpp"] = "#include <ArduinoJson.h>\n" + files["Pulse.cpp"]
			}
			var prev []byte
			for _, n := range []int{13, 24} {
				files["Pulse.h"] = fmt.Sprintf("#pragma once\nint readPulse();\n#define PULSE_BASE %d\n", n)
				input, err := boards.ValidateAndNormalize(id, nil, "", files)
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.Compile(context.Background(), CompileInput{OwnerID: "extended-matrix", JobID: fmt.Sprintf("extended-%s-%d", macro, n), Input: input})
				if err != nil || out == nil || out.FirmwareExt != input.Spec.Ext || out.FQBN != id || len(out.FirmwareBytes) < 512 || bytes.Equal(prev, out.FirmwareBytes) {
					if out != nil {
						t.Log(out.Logs)
					}
					t.Fatalf("incorrect or stale output: %v", err)
				}
				b := out.FirmwareBytes
				switch id {
				case boards.Pico:
					if len(b)%512 != 0 || binary.LittleEndian.Uint32(b[28:]) != 0xe48bff56 {
						t.Fatal("bad Pico UF2")
					}
				case boards.Minima, boards.UnoR4WiFi:
					pc := binary.LittleEndian.Uint32(b[4:])
					if b[3] != 0x20 || pc < 0x4001 || pc >= 0x4000+uint32(len(b)) || len(b) > 240*1024 {
						t.Fatal("incorrect RA4M1 vectors")
					}
				default:
					if len(b) <= 4096 || b[0] != 0xe9 || b[4096] != 0xe9 {
						t.Fatal("bad ESP8266 image")
					}
				}
				t.Logf("%s %d bytes in %s", id, len(b), out.CompileTime)
				prev = b
			}
		})
	}
}
