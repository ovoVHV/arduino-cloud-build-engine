package compiler

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
)

func TestRenderCLIConfigPreservesExtraPaths(t *testing.T) {
	cfg := RenderCLIConfig("/opt/arduino-cloud-bench", "/work")
	for _, want := range []string{
		"data: /opt/arduino-cloud-bench/data",
		"user: /opt/arduino-cloud-bench/user",
		"path: /work/cache",
		"- /opt/arduino-cloud-bench/precompiled-cores",
		"compilations_before_purge: 0",
	} {
		if !strings.Contains(cfg, want) {
			t.Fatalf("cli config missing %q:\n%s", want, cfg)
		}
	}
}

func TestParseMemoryUsage(t *testing.T) {
	sample := `Sketch uses 1054957 bytes (80%) of program storage space. Maximum is 1310720 bytes.
Global variables use 50056 bytes (15%) of dynamic memory, leaving 277624 bytes for local variables. Maximum is 327680 bytes.`
	u := parseMemoryUsage(sample)
	if u.FlashBytes != 1054957 || u.FlashMaxBytes != 1310720 {
		t.Fatalf("flash parse mismatch: %+v", u)
	}
	if u.RAMBytes != 50056 || u.RAMMaxBytes != 327680 {
		t.Fatalf("ram parse mismatch: %+v", u)
	}
}

func TestLocateFirmwareArtifactPrefersMergedAndSkipsBootloaderHex(t *testing.T) {
	tmp := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp, "sketch.ino.with_bootloader.hex"), []byte("boot"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp, "sketch.ino.hex"), []byte("app"), 0o644)
	p, ext, err := locateFirmwareArtifact(tmp, ".hex")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Base(p) != "sketch.ino.hex" || ext != ".hex" {
		t.Fatalf("got %s (%s), want sketch.ino.hex", p, ext)
	}

	tmp2 := t.TempDir()
	_ = os.WriteFile(filepath.Join(tmp2, "sketch.ino.bin"), []byte("bin"), 0o644)
	_ = os.WriteFile(filepath.Join(tmp2, "sketch.ino.merged.bin"), []byte("merged"), 0o644)
	p2, ext2, err := locateFirmwareArtifact(tmp2, ".merged.bin")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if filepath.Base(p2) != "sketch.ino.merged.bin" || ext2 != ".merged.bin" {
		t.Fatalf("got %s (%s), want sketch.ino.merged.bin", p2, ext2)
	}
}

func TestLocateFirmwareArtifactRejectsUnmergedBinaryForMergedTarget(t *testing.T) {
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "sketch.ino.bin"), []byte("app-only"), 0o644); err != nil {
		t.Fatalf("write app-only binary: %v", err)
	}
	if _, _, err := locateFirmwareArtifact(tmp, ".merged.bin"); err == nil {
		t.Fatal("expected missing merged firmware artifact to fail")
	}
}

func TestRunnerRejectsUnsafeJobIDAndPreservesSiblingDirs(t *testing.T) {
	root := t.TempDir()
	tmpBase := filepath.Join(root, "jobs")
	victim := filepath.Join(root, "victim")
	if err := os.MkdirAll(tmpBase, 0o755); err != nil {
		t.Fatalf("mkdir jobs: %v", err)
	}
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatalf("mkdir victim: %v", err)
	}
	marker := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(marker, []byte("precious"), 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}

	r, err := NewRunner(RunnerConfig{
		BaseDir:      filepath.Join(root, "base"),
		TmpBase:      tmpBase,
		RequireTmpfs: false,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	validIn, err := boards.ValidateAndNormalize("arduino:avr:uno", nil, "void setup(){} void loop(){}", nil)
	if err != nil {
		t.Fatalf("validate: %v", err)
	}

	badIDs := []string{
		"",
		"   ",
		"../victim",
		"..\\victim",
		"..",
		".",
		".hidden",
		"-leading-dash",
		"a/b",
		"a\\b",
		"job..escape",
		"job with space",
		strings.Repeat("a", 65),
	}
	for _, id := range badIDs {
		if _, err := r.Compile(context.Background(), CompileInput{JobID: id, Input: validIn}); err == nil {
			t.Fatalf("expected error for unsafe JobID %q, got nil", id)
		}
	}

	// Ensure sibling directory was NEVER deleted or altered
	if data, err := os.ReadFile(marker); err != nil || string(data) != "precious" {
		t.Fatalf("victim marker compromised: err=%v data=%q", err, string(data))
	}

	// Pre-existing job directory collision must fail closed and NEVER be deleted by defer os.RemoveAll
	existingJob := filepath.Join(tmpBase, "existing-job-1")
	if err := os.MkdirAll(existingJob, 0o755); err != nil {
		t.Fatalf("mkdir existing job: %v", err)
	}
	existingMarker := filepath.Join(existingJob, "sentinel.txt")
	_ = os.WriteFile(existingMarker, []byte("do-not-delete"), 0o644)

	if _, err := r.Compile(context.Background(), CompileInput{JobID: "existing-job-1", Input: validIn}); err == nil {
		t.Fatal("expected error when jobDir already exists")
	}
	if data, err := os.ReadFile(existingMarker); err != nil || string(data) != "do-not-delete" {
		t.Fatalf("pre-existing job dir was deleted or modified: err=%v data=%q", err, string(data))
	}
}

func TestRunnerDefenseInDepthRejectsForgedNormalizedInput(t *testing.T) {
	root := t.TempDir()
	r, err := NewRunner(RunnerConfig{
		BaseDir:      filepath.Join(root, "base"),
		TmpBase:      filepath.Join(root, "jobs"),
		RequireTmpfs: false,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	spec, _ := boards.Lookup("esp32:esp32:esp32")

	cases := []struct {
		name  string
		input *boards.NormalizedInput
	}{
		{
			name: "path traversal in raw Input.Files",
			input: &boards.NormalizedInput{
				Spec:     spec,
				FullFQBN: spec.BaseFQBN,
				Files: map[string]string{
					"sketch.ino": "void setup(){} void loop(){}",
					"../evil.h":  "// escape",
				},
			},
		},
		{
			name: "disallowed extension platform.local.txt",
			input: &boards.NormalizedInput{
				Spec:     spec,
				FullFQBN: spec.BaseFQBN,
				Files: map[string]string{
					"sketch.ino":         "void setup(){} void loop(){}",
					"platform.local.txt": "recipe.hooks.prebuild=evil",
				},
			},
		},
		{
			name: "forged FullFQBN not matching BoardOptions",
			input: &boards.NormalizedInput{
				Spec:     spec,
				FullFQBN: "esp32:esp32:esp32:FlashSize=16M",
				Files: map[string]string{
					"sketch.ino": "void setup(){} void loop(){}",
				},
			},
		},
		{
			name: "forged Spec field",
			input: func() *boards.NormalizedInput {
				badSpec := spec
				badSpec.Ext = ".sh"
				return &boards.NormalizedInput{
					Spec:     badSpec,
					FullFQBN: badSpec.BaseFQBN,
					Files: map[string]string{
						"sketch.ino": "void setup(){} void loop(){}",
					},
				}
			}(),
		},
		{
			name: "unsupported BaseFQBN",
			input: &boards.NormalizedInput{
				Spec:     boards.Spec{BaseFQBN: "evil:board:x"},
				FullFQBN: "evil:board:x",
				Files: map[string]string{
					"sketch.ino": "void setup(){} void loop(){}",
				},
			},
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := r.Compile(context.Background(), CompileInput{
				JobID: "forged-case-" + string(rune('a'+i)),
				Input: tc.input,
			}); err == nil {
				t.Fatalf("expected Runner.Compile to reject %s", tc.name)
			}
		})
	}
}

func TestRunnerRequireTmpfsEnforcement(t *testing.T) {
	base := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	nonTmpfsCandidate := filepath.Join(wd, ".non-tmpfs-check-does-not-exist")

	if runtime.GOOS != "linux" {
		if _, err := NewRunner(RunnerConfig{
			BaseDir:      base,
			TmpBase:      nonTmpfsCandidate,
			RequireTmpfs: true,
		}); err == nil {
			t.Fatalf("expected RequireTmpfs=true to fail on non-Linux OS %s", runtime.GOOS)
		}
		return
	}

	// On Linux: verify a disk-backed directory is rejected when RequireTmpfs=true.
	if err := verifyTmpfs(wd); err == nil {
		t.Skipf("working directory %s is itself mounted on tmpfs; skipping non-tmpfs rejection check", wd)
	}
	if _, err := NewRunner(RunnerConfig{
		BaseDir:      base,
		TmpBase:      nonTmpfsCandidate,
		RequireTmpfs: true,
	}); err == nil {
		t.Fatalf("expected RequireTmpfs=true to reject non-tmpfs path %s", nonTmpfsCandidate)
	}

	// If /dev/shm is mounted as tmpfs on this Linux host, NewRunner must accept a subpath under it.
	if err := verifyTmpfs("/dev/shm"); err == nil {
		if _, err := NewRunner(RunnerConfig{
			BaseDir:      base,
			TmpBase:      "/dev/shm/arduino-jobs-unit-test",
			RequireTmpfs: true,
		}); err != nil {
			t.Fatalf("expected RequireTmpfs=true to accept /dev/shm subpath, got: %v", err)
		}
	}
}
