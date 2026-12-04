package compiler

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

func TestCheckFastPathEligibilityAndCommentStripping(t *testing.T) {
	prof := &FastPathProfile{
		SchemaVersion:       1,
		Chip:                "esp32",
		BaseFQBN:            "esp32:esp32:esp32",
		CompilerBin:         "/bin/g++",
		LinkerBin:           "/bin/g++",
		PCHHeader:           "/opt/fp/wifi_http.h",
		PCHTriggerHeaders:   []string{"WiFi.h", "HTTPClient.h"},
		AllowedAngleHeaders: []string{"Arduino.h", "WiFi.h", "HTTPClient.h", "stdint.h"},
	}

	// 1. Plain WiFi+HTTP sketch -> eligible AND triggers composite PCH
	inWiFi, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){} void loop(){}\n", nil)
	if ok, pch := checkFastPathEligibility(inWiFi, prof); !ok || !pch {
		t.Fatalf("expected WiFi+HTTP eligible=true pch=true, got ok=%v pch=%v", ok, pch)
	}

	// 2. Simple Blink sketch with commented-out third-party header -> eligible, pch=false
	inBlink, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"// #include <ArduinoJson.hpp>\n/* #include <Wire.h> */\nvoid setup(){pinMode(2,OUTPUT);} void loop(){}\n", nil)
	if ok, pch := checkFastPathEligibility(inBlink, prof); !ok || pch {
		t.Fatalf("expected Blink eligible=true pch=false, got ok=%v pch=%v", ok, pch)
	}

	// 3. Third-party library header -> NOT eligible (must fall back to arduino-cli)
	inTP, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil,
		"#include <ArduinoJson.hpp>\nvoid setup(){} void loop(){}\n", nil)
	if ok, _ := checkFastPathEligibility(inTP, prof); ok {
		t.Fatal("expected third-party library sketch to fall back to arduino-cli")
	}

	// 4. Custom BoardOptions -> NOT eligible (must fall back to arduino-cli)
	inOpt, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", map[string]string{"PartitionScheme": "huge_app"},
		"void setup(){} void loop(){}\n", nil)
	if ok, _ := checkFastPathEligibility(inOpt, prof); ok {
		t.Fatal("expected custom board_options sketch to fall back to arduino-cli")
	}

	// 5. Sketch + local helper.h header -> eligible!
	inLocalH, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil, "", map[string]string{
		"sketch.ino": "#include \"helper.h\"\nvoid setup(){} void loop(){}\n",
		"helper.h":   "#pragma once\n#include <stdint.h>\nstatic inline int add1(int x){return x+1;}\n",
	})
	if ok, pch := checkFastPathEligibility(inLocalH, prof); !ok || pch {
		t.Fatalf("expected sketch + local .h eligible=true pch=false, got ok=%v pch=%v", ok, pch)
	}

	// 6. Multi-.cpp sketch -> NOT eligible (must fall back to arduino-cli)
	inMultiCPP, _ := boards.ValidateAndNormalize("esp32:esp32:esp32", nil, "", map[string]string{
		"sketch.ino": "void setup(){} void loop(){}\n",
		"extra.cpp":  "int helper(){return 42;}\n",
	})
	if ok, _ := checkFastPathEligibility(inMultiCPP, prof); ok {
		t.Fatal("expected multi-.cpp sketch to fall back to arduino-cli")
	}
}

// TestLiveFastPathConcurrencyBench benchmarks real 4-slot zero-cache throughput through
// Runner (bwrap + cgroup v2 + tmpfs + fastpath) and verifies automatic fallback on
// forward-referenced Arduino functions when ACBE_LIVE_BASE & ACBE_LIVE_BENCH=1 are set.
func TestLiveFastPathConcurrencyBench(t *testing.T) {
	baseDir := strings.TrimSpace(os.Getenv("ACBE_LIVE_BASE"))
	if baseDir == "" || os.Getenv("ACBE_LIVE_BENCH") != "1" {
		t.Skip("ACBE_LIVE_BASE / ACBE_LIVE_BENCH not set")
	}
	tmpBase := "/dev/shm/acbe-fp-bench"
	_ = os.RemoveAll(tmpBase)
	defer os.RemoveAll(tmpBase)

	runner, err := NewRunner(RunnerConfig{
		BaseDir:        baseDir,
		TmpBase:        tmpBase,
		RequireTmpfs:   true,
		EnableFastPath: true,
		CompileJobs:    1,
		Sandbox: sandbox.Config{
			BaseDir:        baseDir,
			EnableBwrap:    true,
			EnableCgroupV2: true,
			UseCCache:      false,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// 1. Verify automatic fallback to arduino-cli on a sketch calling a function defined BELOW setup() without prototype!
	fwdSketch := "void setup(){Serial.begin(115200);helperBelow();}\nvoid loop(){delay(100);}\nvoid helperBelow(){pinMode(LED_BUILTIN,OUTPUT);}\n"
	inFwd, err := boards.ValidateAndNormalize("arduino:avr:uno", nil, fwdSketch, nil)
	if err != nil {
		t.Fatalf("validate fwd: %v", err)
	}
	outFwd, err := runner.Compile(context.Background(), CompileInput{JobID: "fp-fallback-fwd", Input: inFwd})
	if err != nil {
		t.Fatalf("expected forward-ref fallback to succeed, got err=%v logs=%s", err, outFwd.Logs)
	}
	if outFwd.FastPath {
		t.Fatal("expected forward-ref sketch without prototype to fall back to arduino-cli (FastPath=false)")
	}
	t.Logf("FALLBACK PASS: forward-ref sketch auto-fell-back to arduino-cli cleanly (%dms, %dB)", outFwd.CompileTime.Milliseconds(), outFwd.FirmwareSize)

	// 2. 4-slot zero-cache unique-code saturation benchmarks across AVR, ESP32-C3, and ESP32 Classic!
	suites := []struct {
		name  string
		fqbn  string
		count int
		slots int
		tmpl  func(i int) string
	}{
		{
			name:  "AVR_Uno_40_Unique",
			fqbn:  "arduino:avr:uno",
			count: 40,
			slots: 4,
			tmpl: func(i int) string {
				return fmt.Sprintf("void setup(){pinMode(LED_BUILTIN,OUTPUT);Serial.begin(115200);Serial.println(\"avr-fp-%d\");}\nvoid loop(){digitalWrite(LED_BUILTIN,HIGH);delay(%d);digitalWrite(LED_BUILTIN,LOW);delay(%d);}\n", i, 100+i, 150+i)
			},
		},
		{
			name:  "ESP32C3_WiFiHTTP_20_Unique",
			fqbn:  "esp32:esp32:esp32c3",
			count: 20,
			slots: 4,
			tmpl: func(i int) string {
				return fmt.Sprintf("#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println(\"c3-fp-%d\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/c3/%d\");h.end();}delay(%d);}\n", i, i, 100+i)
			},
		},
		{
			name:  "ESP32_Classic_WiFiHTTP_12_Unique",
			fqbn:  "esp32:esp32:esp32",
			count: 12,
			slots: 4,
			tmpl: func(i int) string {
				return fmt.Sprintf("#include <Arduino.h>\n#include <WiFi.h>\n#include <HTTPClient.h>\nvoid setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println(\"esp32-fp-%d\");}\nvoid loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin(\"http://example.com/e32/%d\");h.end();}delay(%d);}\n", i, i, 100+i)
			},
		},
	}

	for _, s := range suites {
		t.Run(s.name, func(t *testing.T) {
			jobsCh := make(chan int, s.count)
			for i := 0; i < s.count; i++ {
				jobsCh <- i
			}
			close(jobsCh)

			var (
				wg        sync.WaitGroup
				mu        sync.Mutex
				durations []int64
				uniqueSHA = make(map[string]bool)
				fpHits    atomic.Int32
				errs      atomic.Int32
			)

			wallStart := time.Now()
			for w := 0; w < s.slots; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for idx := range jobsCh {
						in, err := boards.ValidateAndNormalize(s.fqbn, nil, s.tmpl(idx), nil)
						if err != nil {
							errs.Add(1)
							continue
						}
						out, err := runner.Compile(context.Background(), CompileInput{
							JobID: fmt.Sprintf("bench-%s-%03d", in.Spec.Chip, idx),
							Input: in,
						})
						if err != nil {
							t.Errorf("compile %s #%d failed: %v", s.name, idx, err)
							errs.Add(1)
							continue
						}
						if out.FastPath {
							fpHits.Add(1)
						}
						mu.Lock()
						durations = append(durations, out.CompileTime.Milliseconds())
						uniqueSHA[out.SHA256] = true
						mu.Unlock()
					}
				}()
			}
			wg.Wait()
			wall := time.Since(wallStart)

			if errs.Load() != 0 {
				t.Fatalf("%s had %d failures", s.name, errs.Load())
			}
			if int(fpHits.Load()) != s.count {
				t.Fatalf("%s expected %d fastpath hits, got %d", s.name, s.count, fpHits.Load())
			}
			if len(uniqueSHA) != s.count {
				t.Fatalf("%s expected %d unique firmware SHA-256s, got %d", s.name, s.count, len(uniqueSHA))
			}

			sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
			p50 := durations[len(durations)/2]
			p95 := durations[(len(durations)*95)/100]
			throughput := float64(s.count) / wall.Seconds()
			t.Logf("BENCH PASS [%s]: %d/%d unique | fastpath=%d | wall=%.2fs | throughput=%.2f/s (%.1f/min) | P50=%dms P95=%dms",
				s.name, s.count, s.count, fpHits.Load(), wall.Seconds(), throughput, throughput*60, p50, p95)
		})
	}
}
