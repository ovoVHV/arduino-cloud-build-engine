package compiler

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

// Run fixed, trusted fixtures against an isolated developer SDK. Unlike the
// production sandbox test, this also exercises seed parity on Windows.
func TestBluePillMultiFileCLI(t *testing.T) {
	base := os.Getenv("ACBE_TEST_BLUEPILL_CLI_BASE")
	if base == "" {
		t.Skip("set ACBE_TEST_BLUEPILL_CLI_BASE to a dedicated Arduino CLI + STM32 SDK")
	}
	cli := filepath.Join(base, "bin", "arduino-cli")
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	root := t.TempDir()
	sketch := filepath.Join(root, "sketch")
	cache := filepath.Join(root, "cache")
	config := filepath.Join(root, "arduino-cli.yaml")
	if err := os.Mkdir(sketch, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(RenderCLIConfig(filepath.ToSlash(base), filepath.ToSlash(root))), 0600); err != nil {
		t.Fatal(err)
	}
	r := new(Runner)
	r.cfg.Sandbox.EnableBwrap = true
	r.BindEnvironment(boards.BluePillF103C8, "fixture")
	const warmup = "#include <Wire.h>\nvoid setup(){Wire.begin();}\nvoid loop(){}\n"
	seed := &bluePillSeed{digest: "fixture", wire: true}
	seeds := &bluePillSeeds{wire: seed, sdkNames: bluePillSDKNames(base)}
	r.bluePill.Store(seeds)
	if seeds.sdkNames == nil {
		t.Fatal("cannot index the STM32 SDK")
	}
	build := func(label string, files map[string]string, warm bool) []byte {
		t.Helper()
		in, err := boards.ValidateAndNormalize(boards.BluePillF103C8, nil, "", files)
		if err != nil {
			t.Fatal(err)
		}
		for name, source := range files {
			if err := os.WriteFile(filepath.Join(sketch, name), []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
		}
		start := time.Now()
		objects := map[string]time.Time{}
		archives := map[string]time.Time{}
		if warm {
			if err := r.restoreBluePill(in, cache); err != nil {
				t.Fatal(err)
			}
			for name := range seed.files {
				// Linux may link objects directly without intermediate objs.a files.
				// Check the shared core archive and every intermediate archive present.
				isArchive := filepath.Base(name) == "objs.a" || filepath.Base(name) == "core.a" && strings.HasPrefix(filepath.ToSlash(name), "cores/")
				if filepath.Ext(name) == ".o" || isArchive {
					path := filepath.Join(cache, name)
					st, err := os.Stat(path)
					if err != nil {
						t.Fatal(err)
					}
					if isArchive {
						archives[path] = st.ModTime()
					} else {
						objects[path] = st.ModTime()
					}
				}
			}
			if len(objects) == 0 {
				t.Fatal("missing Wire seed objects")
			}
		}
		out := filepath.Join(root, label)
		args := []string{"compile", "--config-file", config, "--fqbn", in.FullFQBN, "--jobs", "4", "--output-dir", out, "--no-color", "--verbose"}
		// Leave cold controls on the unmodified STM32duino recipe.
		if warm || label == "warmup" {
			args = bluePillCLIArgs(args, cache)
		}
		cmd := exec.Command(cli, append(args, sketch)...)
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stage, since := "restore", start
		mark := func(next string) {
			t.Logf("%s: %s %s", label, stage, time.Since(since).Round(time.Millisecond))
			stage, since = next, time.Now()
		}
		mark("CLI + prebuild")
		scan := bufio.NewScanner(stdout)
		scan.Buffer(nil, 4<<20)
		probes, archivesBuilt := 0, 0
		for scan.Scan() {
			line := scan.Text()
			switch {
			case strings.HasPrefix(line, "Detecting libraries"), strings.HasPrefix(line, "Generating function prototypes"),
				strings.HasPrefix(line, "Compiling sketch"), strings.HasPrefix(line, "Compiling libraries"),
				strings.HasPrefix(line, "Compiling core"), strings.HasPrefix(line, "Linking everything"):
				mark(line)
			case strings.Contains(line, " -E "):
				probes++
			case strings.Contains(line, "ar") && strings.Contains(line, " rcs "):
				archivesBuilt++
			}
		}
		if err := scan.Err(); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, stderr.String())
		}
		mark("done")
		t.Logf("%s: %d preprocessor calls, %d archive calls", label, probes, archivesBuilt)
		bin, err := os.ReadFile(filepath.Join(out, "sketch.ino.bin"))
		if err != nil || len(bin) < 64 {
			t.Fatalf("%s: invalid BIN: %v", label, err)
		}
		t.Logf("%s: %s, %d bytes", label, time.Since(start), len(bin))
		if warm {
			if probes < 4 || probes > 12 {
				t.Fatalf("%s: expected only sketch and prototype probes, got %d", label, probes)
			}
			reused := 0
			for path, mod := range objects {
				if st, err := os.Stat(path); err == nil && st.ModTime().Equal(mod) {
					reused++
				} else if strings.HasSuffix(path, ".S.o") {
					t.Logf("%s: rebuilt %s", label, filepath.Base(path))
				}
			}
			t.Logf("%s: reused %d/%d SDK objects", label, reused, len(objects))
			if reused != len(objects) {
				t.Fatal("CLI rebuilt SDK objects")
			}
			saved := 0
			for path, mod := range archives {
				if st, err := os.Stat(path); err == nil && st.ModTime().Equal(mod) {
					saved++
				}
			}
			t.Logf("%s: reused %d/%d SDK archives", label, saved, len(archives))
			if saved == 0 || saved != len(archives) || runtime.GOOS == "windows" && len(archives) == 1 {
				t.Fatal("CLI rebuilt SDK archives")
			}
		}
		if label == "warmup" {
			seed.fqbn = in.FullFQBN
			if err := seed.collect(cache); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Rename(cache, filepath.Join(out, "cache")); err != nil {
			t.Fatal(err)
		}
		return bin
	}
	files := make(map[string]string)
	files["sketch.ino"] = "#include \"Pulse.h\"\n#include <Arduino.h>\nvoid setup(){Serial.begin(115200);Serial.println(readPulse()+offsetValue());}\nvoid loop(){delay(321);}\n"
	files["Pulse.h"] = "#pragma once\nint readPulse();\nint offsetValue();\n#define PULSE_BASE 13\n"
	files["Pulse.cpp"] = "#include <Arduino.h>\n#include <Wire.h>\n#include \"Pulse.h\"\nint readPulse(){Wire.begin();return analogRead(1)+PULSE_BASE;}\n"
	files["Offset.cpp"] = "#include <Arduino.h>\nint offsetValue(){return millis()%17;}\n"
	if _, unit := bluePillUnits(files); !seeds.compatible(files, "") || unit != "Pulse.cpp" {
		t.Fatalf("incorrect profile eligibility: compatible=%t, wire=%q", seeds.compatible(files, ""), unit)
	}
	build("warmup", map[string]string{"sketch.ino": warmup}, false)
	first := build("seeded", files, true)
	cold := build("cold", files, false)
	if !bytes.Equal(cold, first) {
		t.Fatal("multi-file BIN differs from cold build")
	}
	files["Pulse.h"] = "#pragma once\nint readPulse();\nint offsetValue();\n#define PULSE_BASE 24\n"
	edited := build("edited", files, true)
	if bytes.Equal(edited, cold) || !bytes.Equal(edited, build("edited-cold", files, false)) {
		t.Fatal("edited header produced stale or mismatched BIN")
	}
}
