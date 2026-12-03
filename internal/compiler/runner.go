package compiler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// RunnerConfig controls the decoupled compilation kernel.
type RunnerConfig struct {
	BaseDir     string         // read-only arduino-cli / data / user / precompiled-cores root
	TmpBase     string         // ephemeral tmpfs job workspace root (e.g. /dev/shm/arduino-jobs)
	CompileJobs int            // arduino-cli --jobs per compile slot (Phase-2 verified optimal: 1)
	Sandbox     sandbox.Config // bwrap + optional cgroup v2 configuration
	MaxLogBytes int            // bounded log memory cap (defaults to 256 KiB)
}

// CompileInput is a single validated compilation task passed into the kernel.
type CompileInput struct {
	JobID     string
	Input     *boards.NormalizedInput
	Limits    sandbox.Limits // zero fields inherit board defaults
	OnLogLine func(string)
}

// MemoryUsage captures flash/RAM telemetry parsed from arduino-cli output.
type MemoryUsage struct {
	FlashBytes    int64 `json:"flash_bytes,omitempty"`
	FlashMaxBytes int64 `json:"flash_max_bytes,omitempty"`
	RAMBytes      int64 `json:"ram_bytes,omitempty"`
	RAMMaxBytes   int64 `json:"ram_max_bytes,omitempty"`
}

// CompileOutput is the immutable result returned by Runner.Compile.
type CompileOutput struct {
	JobID         string        `json:"job_id"`
	FQBN          string        `json:"fqbn"`
	FirmwareName  string        `json:"firmware_name"`
	FirmwareExt   string        `json:"firmware_ext"`
	FirmwareBytes []byte        `json:"-"`
	FirmwareSize  int64         `json:"firmware_size"`
	SHA256        string        `json:"sha256"`
	CompileTime   time.Duration `json:"compile_time"`
	Usage         MemoryUsage   `json:"usage"`
	Logs          string        `json:"logs,omitempty"`
	LogTotalBytes int64         `json:"log_total_bytes"`
	LogTruncated  bool          `json:"log_truncated"`
}

// Runner executes isolated arduino-cli compilations without owning HTTP, queues, or storage.
type Runner struct {
	cfg RunnerConfig
}

func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if strings.TrimSpace(cfg.BaseDir) == "" {
		return nil, errors.New("compiler RunnerConfig.BaseDir is required")
	}
	if strings.TrimSpace(cfg.TmpBase) == "" {
		cfg.TmpBase = "/dev/shm/arduino-jobs"
	}
	if cfg.CompileJobs <= 0 {
		cfg.CompileJobs = 1
	}
	if cfg.MaxLogBytes <= 0 {
		cfg.MaxLogBytes = sandbox.DefaultMaxLogBytes
	}
	if cfg.Sandbox.BaseDir == "" {
		cfg.Sandbox.BaseDir = cfg.BaseDir
	}
	return &Runner{cfg: cfg}, nil
}

// RenderCLIConfig produces the exact Phase-2 verified per-job arduino-cli.yaml.
// Deliberately omits --build-path during compilation so build_cache.extra_paths
// serves precompiled core.a archives (arduino-cli v1.0.4+ semantics).
func RenderCLIConfig(baseDir, workRoot string) string {
	return fmt.Sprintf(`directories:
  data: %s/data
  downloads: %s/downloads-disabled
  user: %s/user
build_cache:
  path: %s/cache
  extra_paths:
    - %s/precompiled-cores
  compilations_before_purge: 0
`, baseDir, workRoot, baseDir, workRoot, baseDir)
}

func resolveLimits(spec boards.Spec, override sandbox.Limits, defaultMaxLog int) sandbox.Limits {
	lim := override
	if lim.Timeout <= 0 {
		lim.Timeout = time.Duration(spec.DefaultTimeoutSec) * time.Second
	}
	if lim.MemoryMaxMB <= 0 {
		lim.MemoryMaxMB = spec.DefaultMemMaxMB
	}
	if lim.CPUQuotaPct <= 0 {
		lim.CPUQuotaPct = spec.DefaultCPUQuota
	}
	if lim.TasksMax <= 0 {
		lim.TasksMax = spec.DefaultTasksMax
	}
	if lim.MaxLogBytes <= 0 {
		lim.MaxLogBytes = defaultMaxLog
	}
	return lim
}

// Compile performs one isolated, stateless compilation and returns immutable firmware bytes + SHA256.
func (r *Runner) Compile(ctx context.Context, in CompileInput) (*CompileOutput, error) {
	if in.Input == nil {
		return nil, errors.New("CompileInput.Input cannot be nil")
	}
	if strings.TrimSpace(in.JobID) == "" {
		return nil, errors.New("CompileInput.JobID cannot be empty")
	}
	if err := os.MkdirAll(r.cfg.TmpBase, 0o755); err != nil {
		return nil, fmt.Errorf("create tmpfs base: %w", err)
	}

	jobDir := filepath.Join(r.cfg.TmpBase, in.JobID)
	sketchDir := filepath.Join(jobDir, "sketch")
	cacheDir := filepath.Join(jobDir, "cache")
	outDir := filepath.Join(jobDir, "out")
	if err := os.MkdirAll(sketchDir, 0o755); err != nil {
		return nil, fmt.Errorf("create sketch dir: %w", err)
	}
	defer os.RemoveAll(jobDir)

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("create cache dir: %w", err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create output dir: %w", err)
	}

	for fname, content := range in.Input.Files {
		if err := os.WriteFile(filepath.Join(sketchDir, fname), []byte(content), 0o644); err != nil {
			return nil, fmt.Errorf("write sketch file %s: %w", fname, err)
		}
	}

	workRoot := r.cfg.Sandbox.WorkRoot(jobDir)
	cliCfg := RenderCLIConfig(r.cfg.BaseDir, workRoot)
	if err := os.WriteFile(filepath.Join(jobDir, "arduino-cli.yaml"), []byte(cliCfg), 0o644); err != nil {
		return nil, fmt.Errorf("write arduino-cli.yaml: %w", err)
	}

	cliBin := filepath.Join(r.cfg.BaseDir, "bin", "arduino-cli")
	cliArgs := []string{
		"compile",
		"--config-file", filepath.Join(workRoot, "arduino-cli.yaml"),
		"--fqbn", in.Input.FullFQBN,
		"--jobs", strconv.Itoa(r.cfg.CompileJobs),
		"--output-dir", filepath.Join(workRoot, "out"),
		"--no-color",
		filepath.Join(workRoot, "sketch"),
	}

	limits := resolveLimits(in.Input.Spec, in.Limits, r.cfg.MaxLogBytes)
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:     in.JobID,
		JobDir:    jobDir,
		Binary:    cliBin,
		Args:      cliArgs,
		Limits:    limits,
		OnLogLine: in.OnLogLine,
	})

	out := &CompileOutput{
		JobID:         in.JobID,
		FQBN:          in.Input.FullFQBN,
		CompileTime:   execRes.Duration,
		Logs:          execRes.Logs,
		LogTotalBytes: execRes.LogTotalBytes,
		LogTruncated:  execRes.LogTruncated,
		Usage:         parseMemoryUsage(execRes.Logs),
	}

	if execRes.Err != nil {
		return out, execRes.Err
	}

	fwPath, ext, err := locateFirmwareArtifact(outDir, in.Input.Spec.Ext)
	if err != nil {
		return out, err
	}
	fwBytes, err := os.ReadFile(fwPath)
	if err != nil {
		return out, fmt.Errorf("read compiled firmware %s: %w", fwPath, err)
	}
	if len(fwBytes) == 0 {
		return out, fmt.Errorf("compiled firmware %s is empty", fwPath)
	}

	sum := sha256.Sum256(fwBytes)
	out.FirmwareName = "firmware" + ext
	out.FirmwareExt = ext
	out.FirmwareBytes = fwBytes
	out.FirmwareSize = int64(len(fwBytes))
	out.SHA256 = hex.EncodeToString(sum[:])
	return out, nil
}

func locateFirmwareArtifact(outDir, preferredExt string) (string, string, error) {
	entries, err := os.ReadDir(outDir)
	if err != nil {
		return "", "", fmt.Errorf("read output dir %s: %w", outDir, err)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasSuffix(name, preferredExt) && !strings.Contains(name, "with_bootloader") {
			return filepath.Join(outDir, name), preferredExt, nil
		}
	}
	if preferredExt == ".merged.bin" {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".ino.bin") {
				return filepath.Join(outDir, e.Name()), ".bin", nil
			}
		}
	}
	return "", "", fmt.Errorf("firmware artifact (%s) not found in %s", preferredExt, outDir)
}

var (
	flashUsageRe = regexp.MustCompile(`Sketch uses (\d+) bytes .*? Maximum is (\d+) bytes`)
	ramUsageRe   = regexp.MustCompile(`Global variables use (\d+) bytes .*? Maximum is (\d+) bytes`)
)

func parseMemoryUsage(logs string) MemoryUsage {
	var u MemoryUsage
	if m := flashUsageRe.FindStringSubmatch(logs); len(m) == 3 {
		u.FlashBytes, _ = strconv.ParseInt(m[1], 10, 64)
		u.FlashMaxBytes, _ = strconv.ParseInt(m[2], 10, 64)
	}
	if m := ramUsageRe.FindStringSubmatch(logs); len(m) == 3 {
		u.RAMBytes, _ = strconv.ParseInt(m[1], 10, 64)
		u.RAMMaxBytes, _ = strconv.ParseInt(m[2], 10, 64)
	}
	return u
}
