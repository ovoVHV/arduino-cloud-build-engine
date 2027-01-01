package compiler

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestExtendedMatrix(t *testing.T) {
	base := os.Getenv("ACBE_TEST_EXTENDED_BASE")
	if base == "" {
		t.Skip("requires isolated extended SDK and systemd sandbox")
	}
	incremental := os.Getenv("ACBE_TEST_EXTENDED_INCREMENTAL") == "1"
	r, err := NewRunner(RunnerConfig{BaseDir: base, TmpBase: "/dev/shm/acbe-extended-test", RequireTmpfs: true, CompileJobs: 2, Incremental: incremental,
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
			r.BindEnvironment(id, "extended-matrix")
			files := map[string]string{
				"sketch.ino": "#include \"Pulse.h\"\nvoid setup(){Serial.begin(115200);}\nvoid loop(){Serial.println(readPulse());delay(250);}\n",
				"Pulse.cpp":  "#include <Arduino.h>\n#include <Wire.h>\n#include \"Pulse.h\"\n#ifndef ARDUINO_" + macro + "\n#error wrong board\n#endif\nint readPulse(){Wire.begin();return PULSE_BASE;}\n",
				"Pulse.h":    "#pragma once\n#include \"Config.h\"\nint readPulse();\n",
				"Config.h":   "#define PULSE_BASE 13\n",
			}
			if os.Getenv("ACBE_TEST_EXTENDED_LIBS") == "1" {
				files["Pulse.cpp"] = "#include <ArduinoJson.h>\n" + files["Pulse.cpp"]
			}
			build := func(step, owner string) *CompileOutput {
				t.Helper()
				input, err := boards.ValidateAndNormalize(id, nil, "", files)
				if err != nil {
					t.Fatal(err)
				}
				out, err := r.Compile(context.Background(), CompileInput{OwnerID: owner, JobID: fmt.Sprintf("extended-%s-%s", macro, step), Input: input})
				if step == "broken" {
					if err == nil || out == nil || len(out.FirmwareBytes) != 0 || !strings.Contains(out.Logs, "invalid_calibration") {
						t.Fatal("broken header did not fail as expected")
					}
					return nil
				}
				if err != nil || out == nil || out.FirmwareExt != input.Spec.Ext || out.FQBN != id || len(out.FirmwareBytes) < 512 {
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
				_, diag, found := strings.Cut(out.Logs, "[cli units=")
				if incremental && owner != "" {
					cold := step == "base" || step == "second"
					if !found || strings.HasPrefix(diag, "0/") != cold {
						t.Fatalf("unexpected cache behavior at %s: %s", step, out.Logs)
					}
				} else if found {
					t.Fatal("unexpected cache session")
				}
				t.Logf("%s %s %d bytes in %s units=%s sha256=%s", id, step, len(b), out.CompileTime, strings.TrimSpace(diag), out.SHA256)
				return out
			}
			const owner = "extended-matrix"
			base := build("base", owner)
			files["Config.h"] = "#define PULSE_BASE 24\n"
			header := build("header", owner)
			if bytes.Equal(base.FirmwareBytes, header.FirmwareBytes) {
				t.Fatal("stale header")
			}
			if !incremental {
				return
			}
			if header.SHA256 != build("second", "other-owner").SHA256 {
				t.Fatal("private session produced different firmware")
			}
			files["Pulse.cpp"] = strings.Replace(files["Pulse.cpp"], "return PULSE_BASE;", "return PULSE_BASE+3;", 1)
			edited := build("cpp", owner)
			if edited.SHA256 == header.SHA256 || edited.SHA256 != build("clean", "").SHA256 {
				t.Fatal("incremental CPP edit differs from clean build")
			}
			files["Config.h"] = "#error invalid_calibration\n"
			build("broken", owner)
			files["Config.h"] = "#define PULSE_BASE 24\n"
			if edited.SHA256 != build("recover", owner).SHA256 {
				t.Fatal("incorrect recovery after a failed build")
			}
		})
	}
}
