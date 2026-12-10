package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/bom"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/compiler"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

type goldenFixture struct {
	SchemaVersion int          `json:"schema_version"`
	BaselineRef   string       `json:"baseline_ref"`
	CapturedOn    string       `json:"captured_on"`
	Cases         []goldenCase `json:"cases"`
}

type environmentGoldenFixture struct {
	SchemaVersion int                       `json:"schema_version"`
	CapturedOn    string                    `json:"captured_on"`
	EnvironmentID string                    `json:"environment_id"`
	Targets       []environmentGoldenTarget `json:"targets"`
}

type environmentGoldenTarget struct {
	FQBN              string          `json:"fqbn"`
	ArchPool          boards.ArchPool `json:"arch_pool"`
	CoreVersion       string          `json:"core_version"`
	EnvironmentDigest string          `json:"environment_digest"`
}

func loadEnvironmentGolden(path string) (*environmentGoldenFixture, map[string]environmentGoldenTarget, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read environment golden %s: %w", path, err)
	}
	var fx environmentGoldenFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		return nil, nil, fmt.Errorf("parse environment golden %s: %w", path, err)
	}
	if fx.SchemaVersion != 1 || strings.TrimSpace(fx.CapturedOn) == "" || strings.TrimSpace(fx.EnvironmentID) == "" {
		return nil, nil, fmt.Errorf("environment golden %s has invalid metadata", path)
	}
	targets := make(map[string]environmentGoldenTarget, len(fx.Targets))
	for _, target := range fx.Targets {
		sum, decodeErr := hex.DecodeString(target.EnvironmentDigest)
		spec, supported := boards.Lookup(target.FQBN)
		if decodeErr != nil || !supported || len(sum) != 32 || string(spec.ArchPool) != string(target.ArchPool) || target.CoreVersion == "" {
			return nil, nil, fmt.Errorf("environment golden %s has invalid target %q", path, target.FQBN)
		}
		if _, duplicate := targets[target.FQBN]; duplicate {
			return nil, nil, fmt.Errorf("environment golden %s repeats target %s", path, target.FQBN)
		}
		targets[target.FQBN] = target
	}
	for _, fqbn := range boards.SupportedFQBNs() {
		if _, ok := targets[fqbn]; !ok {
			return nil, nil, fmt.Errorf("environment golden %s is missing supported target %s", path, fqbn)
		}
	}
	return &fx, targets, nil
}

func verifyEnvironmentGoldenMatch(expected environmentGoldenTarget, actual *bom.EnvironmentManifest) error {
	if actual == nil {
		return errors.New("nil EnvironmentManifest")
	}
	if actual.BaseFQBN != expected.FQBN || actual.ArchPool != expected.ArchPool || actual.CoreVersion != expected.CoreVersion || actual.EnvironmentDigest != expected.EnvironmentDigest {
		return fmt.Errorf("environment golden mismatch for %s: pool=%s core=%s digest=%s", actual.BaseFQBN, actual.ArchPool, actual.CoreVersion, actual.EnvironmentDigest)
	}
	return nil
}

type goldenCase struct {
	Name                 string `json:"name"`
	FQBN                 string `json:"fqbn"`
	Code                 string `json:"code"`
	ExpectedFirmwareName string `json:"expected_firmware_name"`
	ExpectedSize         int64  `json:"expected_size"`
	ExpectedSHA256       string `json:"expected_sha256"`
}

func loadGoldenFixture(path string) (*goldenFixture, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read golden fixture %s: %w", path, err)
	}
	var fx goldenFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		return nil, fmt.Errorf("parse golden fixture %s: %w", path, err)
	}
	if len(fx.Cases) == 0 {
		return nil, fmt.Errorf("golden fixture %s contains no cases", path)
	}
	covered := make(map[string]bool, len(fx.Cases))
	for _, c := range fx.Cases {
		if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.FQBN) == "" || strings.TrimSpace(c.Code) == "" {
			return nil, fmt.Errorf("golden fixture case %+v has empty required fields", c)
		}
		if len(c.ExpectedSHA256) != 64 || c.ExpectedSize <= 0 || strings.TrimSpace(c.ExpectedFirmwareName) == "" {
			return nil, fmt.Errorf("golden fixture case %s has invalid expected firmware metadata", c.Name)
		}
		covered[c.FQBN] = true
	}
	phase2FrozenBoards := []string{
		"arduino:avr:uno",
		"esp32:esp32:esp32",
		"esp32:esp32:esp32s3",
		"esp32:esp32:esp32c3",
	}
	for _, requiredFQBN := range phase2FrozenBoards {
		if !covered[requiredFQBN] {
			return nil, fmt.Errorf("golden fixture %s is missing required Phase-2 frozen board %s", path, requiredFQBN)
		}
	}
	for fqbn := range covered {
		if _, ok := boards.Lookup(fqbn); !ok {
			return nil, fmt.Errorf("golden fixture %s references unsupported board %s", path, fqbn)
		}
	}
	return &fx, nil
}

func verifyGoldenMatch(tc goldenCase, out *compiler.CompileOutput) error {
	if out == nil {
		return errors.New("nil CompileOutput")
	}
	if out.FirmwareName != tc.ExpectedFirmwareName {
		return fmt.Errorf("PARITY MISMATCH [%s/%s]: firmware_name=%q, want %q", tc.Name, tc.FQBN, out.FirmwareName, tc.ExpectedFirmwareName)
	}
	if out.FirmwareSize != tc.ExpectedSize {
		return fmt.Errorf("PARITY MISMATCH [%s/%s]: firmware_size=%d, want %d", tc.Name, tc.FQBN, out.FirmwareSize, tc.ExpectedSize)
	}
	if !strings.EqualFold(out.SHA256, tc.ExpectedSHA256) {
		return fmt.Errorf("PARITY MISMATCH [%s/%s]: sha256=%s, want %s", tc.Name, tc.FQBN, out.SHA256, tc.ExpectedSHA256)
	}
	return nil
}

// a1-verify validates decoupled A0 (compiler + bwrap + cgroup v2 + tmpfs + bounded logs)
// together with A1/A1.1 (Fail-Closed BoM v3 + immutable re-verified audit store + 4-board Phase-2 parity)
// on live Linux hardware.
func main() {
	baseDir := flag.String("base", "/opt/arduino-cloud-bench", "arduino-cli base dir")
	tmpDir := flag.String("tmp", "/dev/shm/arduino-jobs-a1", "tmpfs work dir")
	manifestDir := flag.String("manifests", "/tmp/bom-v3-manifests", "bom store dir")
	goldenPath := flag.String("golden", "testdata/phase2_regression_golden.json", "path to frozen Phase-2 golden parity JSON")
	environmentGoldenPath := flag.String("environment-golden", "", "optional full supported-board environment digest golden JSON")
	enableCgroup := flag.Bool("cgroup", true, "enable cgroup v2 systemd-run --scope")
	enableBwrap := flag.Bool("bwrap", true, "enable bubblewrap sandbox")
	enableFastPath := flag.Bool("fastpath", true, "enable direct sandboxed fast-path with automatic arduino-cli fallback")
	requireTmpfs := flag.Bool("require-tmpfs", true, "enforce that -tmp resides on a Linux tmpfs mount")
	mode := flag.String("mode", "all", "audit | compile | hpp-test | serve | all")
	fqbnFlag := flag.String("fqbn", "esp32:esp32:esp32", "target fqbn for hpp-test")
	addr := flag.String("addr", "127.0.0.1:18081", "listen addr for serve mode")
	flag.Parse()
	var environmentGoldenTargets map[string]environmentGoldenTarget
	if *environmentGoldenPath != "" {
		_, targets, err := loadEnvironmentGolden(*environmentGoldenPath)
		if err != nil {
			log.Fatalf("load environment golden: %v", err)
		}
		environmentGoldenTargets = targets
		fmt.Printf("Environment golden: %s (%d targets)\n", *environmentGoldenPath, len(targets))
	}

	store, err := bom.NewStore(*manifestDir)
	if err != nil {
		log.Fatalf("init bom store: %v", err)
	}

	if *mode == "audit" || *mode == "all" {
		fmt.Println("=== [1] A1.1 BoM v3 Fail-Closed Audit across all supported boards ===")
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
			if environmentGoldenTargets != nil {
				expected := environmentGoldenTargets[fqbn]
				if err := verifyEnvironmentGoldenMatch(expected, env); err != nil {
					log.Fatalf("%v", err)
				}
			}
			if err := store.SaveEnvironment(env); err != nil {
				log.Fatalf("save env manifest %s: %v", fqbn, err)
			}
			// Re-verify persisted EnvironmentManifest directly from disk via Store.Get
			if _, err := store.Get(env.EnvironmentDigest); err != nil {
				log.Fatalf("re-verify env manifest %s: %v", fqbn, err)
			}
			libFileCount := 0
			for _, l := range env.Libraries {
				libFileCount += len(l.Files)
			}
			fmt.Printf("  %-20s pool=%-12s core=%-6s env_digest=%s collect=%dms policy=%s excl=%v | cfgs=%d coreSrc=%d vars=%d flags=%d ld=%d sdkA=%d libs=%d(%d files) pch=%d bl=%d\n",
				fqbn, env.ArchPool, env.CoreVersion, env.EnvironmentDigest[:16], time.Since(t0).Milliseconds(),
				env.LibraryAuditPolicy, env.LibraryExcludedDirs,
				len(env.PlatformConfigs), len(env.CoreSources), len(env.Variants),
				len(env.SDKFlags), len(env.LinkerScripts), len(env.SDKArchives),
				len(env.Libraries), libFileCount, len(env.PrecompiledHeaders), len(env.Bootloaders))
		}
	}

	if *mode == "audit" {
		return
	}

	runner, err := compiler.NewRunner(compiler.RunnerConfig{
		BaseDir:        *baseDir,
		TmpBase:        *tmpDir,
		RequireTmpfs:   *requireTmpfs,
		EnableFastPath: *enableFastPath,
		CompileJobs:    1,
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
		fx, err := loadGoldenFixture(*goldenPath)
		if err != nil {
			log.Fatalf("load golden fixture: %v", err)
		}
		fmt.Printf("\n=== [2] A0+A1.1 4-Board Phase-2 Strict Golden Parity Regression (bwrap=%v cgroupv2=%v tmpfs=%v) ===\n",
			*enableBwrap, *enableCgroup, *requireTmpfs)
		fmt.Printf("  Golden fixture: %s (baseline=%s, cases=%d)\n", *goldenPath, fx.BaselineRef, len(fx.Cases))

		for i, tc := range fx.Cases {
			in, err := boards.ValidateAndNormalize(tc.FQBN, nil, tc.Code, nil)
			if err != nil {
				log.Fatalf("validate %s: %v", tc.FQBN, err)
			}
			env, err := bom.CollectEnvironment(bom.CollectorOptions{BaseDir: *baseDir, RequirePrecompiledCore: true}, in.Spec)
			if err != nil {
				log.Fatalf("bom %s: %v", tc.FQBN, err)
			}
			bm, err := bom.ComputeBuildManifest(env, in)
			if err != nil {
				log.Fatalf("build manifest %s: %v", tc.FQBN, err)
			}
			if err := store.SaveBuild(bm); err != nil {
				log.Fatalf("save build manifest %s: %v", tc.FQBN, err)
			}
			// Idempotent retry must succeed
			if err := store.SaveBuild(bm); err != nil {
				log.Fatalf("idempotent SaveBuild retry failed for %s: %v", tc.FQBN, err)
			}
			if _, err := store.Get(bm.BuildHash); err != nil {
				log.Fatalf("re-verify persisted build manifest %s: %v", tc.FQBN, err)
			}

			out, err := runner.Compile(context.Background(), compiler.CompileInput{
				JobID: fmt.Sprintf("a1reg-%d-%s", i, bm.BuildHash[:8]),
				Input: in,
			})
			if err != nil {
				log.Fatalf("compile %s failed: %v\nlogs:\n%s", tc.FQBN, err, out.Logs)
			}
			if err := verifyGoldenMatch(tc, out); err != nil {
				log.Fatalf("STRICT PHASE-2 PARITY FAILED: %v", err)
			}
			fmt.Printf("  PASS %-20s case=%-24s build_hash=%s compile=%dms fastpath=%v fw=%s(%dB) sha256=%s == PHASE2_GOLDEN flash=%d/%d ram=%d/%d logTrunc=%v\n",
				tc.FQBN, tc.Name, bm.BuildHash[:12], out.CompileTime.Milliseconds(), out.FastPath,
				out.FirmwareName, out.FirmwareSize, out.SHA256[:16],
				out.Usage.FlashBytes, out.Usage.FlashMaxBytes,
				out.Usage.RAMBytes, out.Usage.RAMMaxBytes, out.LogTruncated)
		}
	}

	if *mode == "hpp-test" || *mode == "all" {
		fmt.Println("\n=== [3] Live Third-Party .hpp Edit Invalidation & Immutable Store Proof ===")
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

		// Verify immutable store save, idempotent retry, and full cryptographic Get re-verification
		if err := store.SaveBuild(bm2); err != nil {
			log.Fatalf("store.SaveBuild failed: %v", err)
		}
		if err := store.SaveBuild(bm2); err != nil {
			log.Fatalf("store.SaveBuild idempotent retry failed: %v", err)
		}
		raw, err := store.Get(bm2.BuildHash)
		if err != nil {
			log.Fatalf("store.Get cryptographic verification failed: %v", err)
		}
		var check map[string]any
		if err := json.Unmarshal(raw, &check); err != nil {
			log.Fatalf("invalid manifest json: %v", err)
		}
		fmt.Printf("  PASS: Persisted & cryptographically re-verified Schema v%v BoM manifest (%d bytes) for build_hash=%s\n",
			check["schema_version"], len(raw), bm2.BuildHash[:16])
	}

	if *mode == "serve" {
		mux := http.NewServeMux()
		mux.HandleFunc("/v1/bom/", store.HandleGetBoM)
		log.Printf("BoM v3 audit API listening on %s", *addr)
		log.Fatal(http.ListenAndServe(*addr, mux))
	}
}
