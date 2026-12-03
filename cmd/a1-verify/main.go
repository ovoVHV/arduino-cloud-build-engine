package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// a1-verify validates decoupled A0 (compiler + bwrap + cgroup v2 + bounded logs)
// together with A1 (Fail-Closed BoM v3 + audit store) on live Linux hardware.
func main() {
	baseDir := flag.String("base", "/opt/arduino-cloud-bench", "arduino-cli base dir")
	tmpDir := flag.String("tmp", "/dev/shm/arduino-jobs-a1", "tmpfs work dir")
	manifestDir := flag.String("manifests", "/tmp/bom-v3-manifests", "bom store dir")
	enableCgroup := flag.Bool("cgroup", true, "enable cgroup v2 systemd-run --scope")
	enableBwrap := flag.Bool("bwrap", true, "enable bubblewrap sandbox")
	mode := flag.String("mode", "all", "audit | compile | hpp-test | serve | all")
	fqbnFlag := flag.String("fqbn", "esp32:esp32:esp32", "target fqbn for compile/hpp-test")
	addr := flag.String("addr", "127.0.0.1:18081", "listen addr for serve mode")
	flag.Parse()

	store, err := bom.NewStore(*manifestDir)
	if err != nil {
		log.Fatalf("init bom store: %v", err)
	}

	if *mode == "audit" || *mode == "all" {
		fmt.Println("=== [1] A1 BoM v3 Fail-Closed Audit across all 4 frozen boards ===")
		for _, fqbn := range boards.SupportedFQBNs() {
			spec, _ := boards.Lookup(fqbn)
			t0 := time.Now()
			env, err := bom.CollectEnvironment(bom.CollectorOptions{
				BaseDir:                *baseDir,
				RequirePrecompiledCore: true,
			}, spec)
			if err != nil {
				log.Fatalf("FAIL-CLOSED BoM collection failed for %s: %v", fqbn, err)
			}
			if err := store.SaveEnvironment(env); err != nil {
				log.Fatalf("save env manifest %s: %v", fqbn, err)
			}
			libFileCount := 0
			for _, l := range env.Libraries {
				libFileCount += len(l.Files)
			}
			fmt.Printf("  %-20s pool=%-12s core=%-6s env_digest=%s collect=%dms | cfgs=%d coreSrc=%d vars=%d flags=%d ld=%d sdkA=%d libs=%d(%d files) pch=%d bl=%d\n",
				fqbn, env.ArchPool, env.CoreVersion, env.EnvironmentDigest[:16], time.Since(t0).Milliseconds(),
				len(env.PlatformConfigs), len(env.CoreSources), len(env.Variants),
				len(env.SDKFlags), len(env.LinkerScripts), len(env.SDKArchives),
				len(env.Libraries), libFileCount, len(env.PrecompiledHeaders), len(env.Bootloaders))
		}
	}

	runner, err := compiler.NewRunner(compiler.RunnerConfig{
		BaseDir:     *baseDir,
		TmpBase:     *tmpDir,
		CompileJobs: 1,
		Sandbox: sandbox.Config{
			BaseDir:        *baseDir,
			EnableBwrap:    *enableBwrap,
			EnableCgroupV2: *enableCgroup,
			UseCCache:      false,
		},
	})
	if err != nil {
		log.Fatalf("init runner: %v", err)
	}

	if *mode == "compile" || *mode == "all" {
		fmt.Printf("\n=== [2] A0+A1 Decoupled Compile Regression (bwrap=%v cgroupv2=%v) ===\n", *enableBwrap, *enableCgroup)
		targets := []struct {
			fqbn string
			code string
		}{
			{"arduino:avr:uno", `void setup(){pinMode(LED_BUILTIN,OUTPUT);Serial.begin(115200);Serial.println("a0-avr");} void loop(){digitalWrite(LED_BUILTIN,HIGH);delay(200);}`},
			{"esp32:esp32:esp32", `#include <Arduino.h>
#include <WiFi.h>
#include <HTTPClient.h>
void setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println("a0-esp32");}
void loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin("http://example.com");h.end();}delay(200);}`},
			{"esp32:esp32:esp32c3", `#include <Arduino.h>
#include <WiFi.h>
#include <HTTPClient.h>
void setup(){Serial.begin(115200);WiFi.mode(WIFI_STA);Serial.println("a0-c3");}
void loop(){if(WiFi.status()==WL_CONNECTED){HTTPClient h;h.begin("http://example.com");h.end();}delay(200);}`},
		}
		for i, tc := range targets {
			in, err := boards.ValidateAndNormalize(tc.fqbn, nil, tc.code, nil)
			if err != nil {
				log.Fatalf("validate %s: %v", tc.fqbn, err)
			}
			env, err := bom.CollectEnvironment(bom.CollectorOptions{BaseDir: *baseDir, RequirePrecompiledCore: true}, in.Spec)
			if err != nil {
				log.Fatalf("bom %s: %v", tc.fqbn, err)
			}
			bm, err := bom.ComputeBuildManifest(env, in)
			if err != nil {
				log.Fatalf("build manifest %s: %v", tc.fqbn, err)
			}
			_ = store.SaveBuild(bm)

			out, err := runner.Compile(context.Background(), compiler.CompileInput{
				JobID: fmt.Sprintf("a1reg-%d-%s", i, bm.BuildHash[:8]),
				Input: in,
			})
			if err != nil {
				log.Fatalf("compile %s failed: %v\nlogs:\n%s", tc.fqbn, err, out.Logs)
			}
			fmt.Printf("  PASS %-20s build_hash=%s compile=%dms fw=%s(%dB) sha256=%s flash=%d/%d ram=%d/%d logTrunc=%v\n",
				tc.fqbn, bm.BuildHash[:12], out.CompileTime.Milliseconds(),
				out.FirmwareName, out.FirmwareSize, out.SHA256[:12],
				out.Usage.FlashBytes, out.Usage.FlashMaxBytes,
				out.Usage.RAMBytes, out.Usage.RAMMaxBytes, out.LogTruncated)
		}
	}

	if *mode == "hpp-test" || *mode == "all" {
		fmt.Println("\n=== [3] Live Third-Party .hpp Edit Invalidation Proof ===")
		libDir := filepath.Join(*baseDir, "user", "libraries", "ThirdPartyHeaderTest")
		srcDir := filepath.Join(libDir, "src")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			log.Fatalf("mkdir test lib: %v", err)
		}
		defer os.RemoveAll(libDir)

		propsPath := filepath.Join(libDir, "library.properties")
		hppPath := filepath.Join(srcDir, "ThirdPartyHeaderTest.hpp")
		if err := os.WriteFile(propsPath, []byte("name=ThirdPartyHeaderTest\nversion=1.0.0\narchitectures=*\n"), 0o644); err != nil {
			log.Fatalf("write props: %v", err)
		}
		if err := os.WriteFile(hppPath, []byte("#pragma once\n#define TP_MAGIC_STR \"THIRDPARTY_V1_ALPHA\"\n"), 0o644); err != nil {
			log.Fatalf("write hpp v1: %v", err)
		}

		sketch := "#include <ThirdPartyHeaderTest.hpp>\nvoid setup(){Serial.begin(115200);Serial.println(TP_MAGIC_STR);}\nvoid loop(){delay(100);}\n"
		in, err := boards.ValidateAndNormalize(*fqbnFlag, nil, sketch, nil)
		if err != nil {
			log.Fatalf("validate: %v", err)
		}

		env1, err := bom.CollectEnvironment(bom.CollectorOptions{BaseDir: *baseDir, RequirePrecompiledCore: true}, in.Spec)
		if err != nil {
			log.Fatalf("bom v1: %v", err)
		}
		bm1, _ := bom.ComputeBuildManifest(env1, in)
		out1, err := runner.Compile(context.Background(), compiler.CompileInput{
			JobID: "hpp-v1-" + bm1.BuildHash[:8],
			Input: in,
		})
		if err != nil {
			log.Fatalf("compile v1 failed: %v\n%s", err, out1.Logs)
		}

		// Modify ONLY the .hpp file; keep library.properties byte-identical!
		if err := os.WriteFile(hppPath, []byte("#pragma once\n#define TP_MAGIC_STR \"THIRDPARTY_V2_BETA_UPDATED\"\n"), 0o644); err != nil {
			log.Fatalf("write hpp v2: %v", err)
		}
		env2, err := bom.CollectEnvironment(bom.CollectorOptions{BaseDir: *baseDir, RequirePrecompiledCore: true}, in.Spec)
		if err != nil {
			log.Fatalf("bom v2: %v", err)
		}
		bm2, _ := bom.ComputeBuildManifest(env2, in)
		out2, err := runner.Compile(context.Background(), compiler.CompileInput{
			JobID: "hpp-v2-" + bm2.BuildHash[:8],
			Input: in,
		})
		if err != nil {
			log.Fatalf("compile v2 failed: %v\n%s", err, out2.Logs)
		}

		if env1.EnvironmentDigest == env2.EnvironmentDigest || bm1.BuildHash == bm2.BuildHash || out1.SHA256 == out2.SHA256 {
			log.Fatalf("HPP INVALIDATION FAILED: env1=%s env2=%s bh1=%s bh2=%s fw1=%s fw2=%s",
				env1.EnvironmentDigest, env2.EnvironmentDigest, bm1.BuildHash, bm2.BuildHash, out1.SHA256, out2.SHA256)
		}
		fmt.Printf("  V1: env=%s build_hash=%s fw_sha=%s size=%dB\n", env1.EnvironmentDigest[:12], bm1.BuildHash[:12], out1.SHA256[:12], out1.FirmwareSize)
		fmt.Printf("  V2: env=%s build_hash=%s fw_sha=%s size=%dB\n", env2.EnvironmentDigest[:12], bm2.BuildHash[:12], out2.SHA256[:12], out2.FirmwareSize)
		fmt.Println("  PASS: Editing ONLY third-party .hpp invalidated env_digest & build_hash and produced new firmware!")

		// Verify GET /v1/bom/{digest} returns valid JSON
		_ = store.SaveBuild(bm2)
		raw, err := store.Get(bm2.BuildHash)
		if err != nil {
			log.Fatalf("store.Get failed: %v", err)
		}
		var check map[string]any
		if err := json.Unmarshal(raw, &check); err != nil {
			log.Fatalf("invalid manifest json: %v", err)
		}
		fmt.Printf("  PASS: Persisted & verified Schema v%v BoM manifest (%d bytes) for build_hash=%s\n",
			check["schema_version"], len(raw), bm2.BuildHash[:16])
	}

	if *mode == "serve" {
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/bom/", store.HandleGetBoM)
		log.Printf("BoM v3 audit API listening on %s", *addr)
		log.Fatal(http.ListenAndServe(*addr, mux))
	}
}
