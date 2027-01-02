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
	"sync"
	"sync/atomic"
	"time"

	"github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/buildtrace"
	"github.com/ovoVHV/arduino-cloud-build-engine/internal/sandbox"
)

// RunnerConfig controls the decoupled compilation kernel.
type RunnerConfig struct {
	Incremental               bool
	PresetDir                 string // private store outside the runtime cache, empty disables
	Idle                      func() bool
	Load                      func() int // active + queued foreground builds (optional; enables load-aware sub-parallelism)
	Stopping                  <-chan struct{}
	ManagedCache              bool
	BaseDir                   string          // read-only arduino-cli / data / user / precompiled-cores root
	TmpBase                   string          // ephemeral tmpfs job workspace root (e.g. /dev/shm/arduino-jobs)
	RequireTmpfs              bool            // enforce that TmpBase resides on a Linux tmpfs mount (statfs)
	EnableFastPath            bool            // enable direct sandboxed fast-path with transparent arduino-cli fallback
	EnableSplitLink           bool            // enable experimental ESP32 Split-Link Base+Overlay linking (default false; auto-fallback to full-link)
	SplitLinkBoards           map[string]bool // optional BaseFQBN allowlist when EnableSplitLink is true (empty = all ESP32 boards)
	EnableHeuristicLibInherit bool            // opt-in heuristic cross-compile-option library inheritance (default false)
	CompileJobs               int             // arduino-cli --jobs per compile slot (Phase-2 verified optimal: 1)
	Sandbox                   sandbox.Config  // bwrap + optional cgroup v2 configuration
	MaxLogBytes               int             // bounded log memory cap (defaults to 256 KiB)
}

// CompileInput is a single validated compilation task passed into the kernel.
type CompileInput struct {
	CoreVersion  string
	OwnerID      string
	JobID        string
	Input        *boards.NormalizedInput
	StandardLink bool           // when true, force standard full linking (disable Split-Link for this build)
	Limits       sandbox.Limits // zero fields inherit board defaults
	OnLogLine    func(string)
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
	Stages           *buildtrace.Stages `json:"-"`
	seedPCH, seedLib string
	LinkReason       string        `json:"-"`
	Libraries        []string      `json:"-"`
	PCH              string        `json:"-"`
	JobID            string        `json:"job_id"`
	FQBN             string        `json:"fqbn"`
	FirmwareName     string        `json:"firmware_name"`
	FirmwareExt      string        `json:"firmware_ext"`
	FirmwareBytes    []byte        `json:"-"`
	FirmwareSize     int64         `json:"firmware_size"`
	SHA256           string        `json:"sha256"`
	PartitionSHA256  string        `json:"partition_sha256,omitempty"`
	CompileTime      time.Duration `json:"compile_time"`
	Usage            MemoryUsage   `json:"usage"`
	Logs             string        `json:"logs,omitempty"`
	LogTotalBytes    int64         `json:"log_total_bytes"`
	LogTruncated     bool          `json:"log_truncated"`
	FastPath         bool          `json:"fast_path,omitempty"`
	SplitLink        bool          `json:"split_link,omitempty"`
}

// Runner executes isolated arduino-cli compilations without owning HTTP, queues, or storage.
type Runner struct {
	bluePill        atomic.Pointer[bluePillSeeds]
	variantSeeds    sync.Map // FQBN -> immutable variantSeed, at most three boards
	libReuse        *libraryReuseMemo
	units           unitStore
	environment     sync.Map
	partitionTables sync.Map
	cfg             RunnerConfig
	bgWG            sync.WaitGroup
	activeSubBuilds atomic.Int32
}

var safeJobIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// BindEnvironment namespaces derived profiles by the audited toolchain, SDK and board inputs.
func (r *Runner) BindEnvironment(fqbn, digest string) { r.environment.Store(fqbn, digest) }

func validateJobID(jobID string) error {
	if jobID == "" || strings.TrimSpace(jobID) != jobID {
		return errors.New("CompileInput.JobID cannot be empty or contain surrounding whitespace")
	}
	if !safeJobIDRe.MatchString(jobID) || strings.Contains(jobID, "..") || strings.ContainsAny(jobID, `/\`) {
		return fmt.Errorf("CompileInput.JobID %q contains invalid or unsafe path characters", jobID)
	}
	return nil
}

func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if strings.TrimSpace(cfg.BaseDir) == "" {
		return nil, errors.New("compiler RunnerConfig.BaseDir is required")
	}
	absBase, err := filepath.Abs(filepath.Clean(cfg.BaseDir))
	if err != nil {
		return nil, fmt.Errorf("resolve compiler BaseDir: %w", err)
	}
	cfg.BaseDir = absBase

	if strings.TrimSpace(cfg.TmpBase) == "" {
		cfg.TmpBase = "/dev/shm/arduino-jobs"
	}
	absTmp, err := filepath.Abs(filepath.Clean(cfg.TmpBase))
	if err != nil {
		return nil, fmt.Errorf("resolve compiler TmpBase: %w", err)
	}
	if filepath.Dir(absTmp) == absTmp {
		return nil, fmt.Errorf("refusing filesystem root as compiler TmpBase: %s", absTmp)
	}
	if cfg.RequireTmpfs {
		if err := verifyTmpfsPathOrAncestor(absTmp); err != nil {
			return nil, err
		}
	}
	cfg.TmpBase = absTmp

	if cfg.CompileJobs <= 0 {
		cfg.CompileJobs = 1
	}
	if cfg.MaxLogBytes <= 0 {
		cfg.MaxLogBytes = sandbox.DefaultMaxLogBytes
	}
	if cfg.Sandbox.BaseDir == "" {
		cfg.Sandbox.BaseDir = cfg.BaseDir
	}
	return &Runner{cfg: cfg, libReuse: &libraryReuseMemo{}}, nil
}

var isProcessAliveFunc = isProcessAlive

// CleanupDeadWorkerDirs scans a shared parent tmpfs directory (e.g. /dev/shm/arduino-jobs)
// and removes per-worker w-<pid> subdirectories whose owning PID has exited (e.g. after SIGKILL),
// while NEVER touching directories belonging to currently running sibling workers (critical for
// zero-downtime co-located rolling upgrades). Legacy top-level job_*/libbuild-*/dynprof-*
// directories are only reaped if older than staleLegacyAge (> 0).
func CleanupDeadWorkerDirs(parentTmpBase string, staleLegacyAge time.Duration) int {
	absParent, err := filepath.Abs(filepath.Clean(parentTmpBase))
	if err != nil || filepath.Dir(absParent) == absParent {
		return 0
	}
	entries, err := os.ReadDir(absParent)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-staleLegacyAge)
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		target := filepath.Clean(filepath.Join(absParent, name))
		if filepath.Dir(target) != absParent {
			continue
		}
		if strings.HasPrefix(name, "w-") {
			pid, parseErr := strconv.Atoi(strings.TrimPrefix(name, "w-"))
			if parseErr != nil || pid <= 0 {
				continue
			}
			if isProcessAliveFunc(pid) {
				continue
			}
			if err := os.RemoveAll(target); err == nil {
				removed++
			}
			continue
		}
		if staleLegacyAge > 0 && (strings.HasPrefix(name, "job_") || strings.HasPrefix(name, "libbuild-") || strings.HasPrefix(name, "dynprof-")) {
			info, err := e.Info()
			if err != nil || info.ModTime().After(cutoff) {
				continue
			}
			if err := os.RemoveAll(target); err == nil {
				removed++
			}
		}
	}
	return removed
}

// CleanupStaleWorkDirs removes orphaned ephemeral job/library/profile directories inside TmpBase
// (e.g., left behind after an abrupt SIGKILL). Never removes hidden directories such as .fastpath-runtime.
func (r *Runner) CleanupStaleWorkDirs(maxAge time.Duration) int {
	entries, err := os.ReadDir(r.cfg.TmpBase)
	if err != nil {
		return 0
	}
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasPrefix(name, "job_") && !strings.HasPrefix(name, "libbuild-") && !strings.HasPrefix(name, "dynprof-") {
			continue
		}
		if maxAge > 0 {
			info, err := e.Info()
			if err != nil || info.ModTime().After(cutoff) {
				continue
			}
		}
		target := filepath.Clean(filepath.Join(r.cfg.TmpBase, name))
		if filepath.Dir(target) != r.cfg.TmpBase {
			continue
		}
		if err := os.RemoveAll(target); err == nil {
			removed++
		}
	}
	return removed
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
// It performs defense-in-depth validation of JobID, normalized board/source inputs, tmpfs backing,
// and workdir path containment even if called directly from queues or RPC layers.
func (r *Runner) Compile(ctx context.Context, in CompileInput) (*CompileOutput, error) {
	return r.compile(ctx, in, nil)
}

func (r *Runner) compile(ctx context.Context, in CompileInput, capture *bluePillSeed) (*CompileOutput, error) {
	if in.Input == nil {
		return nil, errors.New("CompileInput.Input cannot be nil")
	}
	if err := validateJobID(in.JobID); err != nil {
		return nil, err
	}

	unlockCache, pinErr := r.pinRuntime()
	if pinErr != nil {
		return nil, pinErr
	}
	defer unlockCache()
	// Defense-in-depth: never trust caller-constructed NormalizedInput blindly.
	validated, err := boards.ValidateAndNormalize(in.Input.Spec.BaseFQBN, in.Input.BoardOptions, "", in.Input.Files)
	if err != nil {
		return nil, fmt.Errorf("invalid compile input: %w", err)
	}
	if in.Input.FullFQBN != validated.FullFQBN {
		return nil, fmt.Errorf("compile input FullFQBN mismatch: got %q, want canonical %q", in.Input.FullFQBN, validated.FullFQBN)
	}
	if in.Input.Spec != validated.Spec {
		return nil, fmt.Errorf("compile input board Spec mismatch for %q", validated.Spec.BaseFQBN)
	}

	absTmpBase, err := filepath.Abs(filepath.Clean(r.cfg.TmpBase))
	if err != nil {
		return nil, fmt.Errorf("resolve tmpfs base: %w", err)
	}
	if filepath.Dir(absTmpBase) == absTmpBase {
		return nil, fmt.Errorf("refusing filesystem root as TmpBase: %s", absTmpBase)
	}
	if err := os.MkdirAll(absTmpBase, 0o755); err != nil {
		return nil, fmt.Errorf("create tmpfs base: %w", err)
	}
	if r.cfg.RequireTmpfs {
		if err := verifyTmpfs(absTmpBase); err != nil {
			return nil, err
		}
	}

	jobDir := filepath.Clean(filepath.Join(absTmpBase, in.JobID))
	if filepath.Dir(jobDir) != absTmpBase || filepath.Base(jobDir) != in.JobID {
		return nil, fmt.Errorf("refusing job directory outside TmpBase: %s", jobDir)
	}
	// Create jobDir exclusively (os.Mkdir) before registering defer os.RemoveAll so we
	// NEVER remove a pre-existing directory or colliding job workspace.
	if err := os.Mkdir(jobDir, 0o755); err != nil {
		return nil, fmt.Errorf("create isolated job dir %s: %w", jobDir, err)
	}
	defer os.RemoveAll(jobDir)

	sketchDir := filepath.Join(jobDir, "sketch")
	cacheDir := filepath.Join(jobDir, "cache")
	outDir := filepath.Join(jobDir, "out")
	if err := os.Mkdir(sketchDir, 0o755); err != nil {
		return nil, fmt.Errorf("create sketch dir: %w", err)
	}
	if err := os.Mkdir(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("create cache dir: %w", err)
	}
	if err := os.Mkdir(outDir, 0o755); err != nil {
		return nil, fmt.Errorf("create output dir: %w", err)
	}

	for fname, content := range validated.Files {
		dst := filepath.Clean(filepath.Join(sketchDir, fname))
		if filepath.Dir(dst) != sketchDir || filepath.Base(dst) != fname {
			return nil, fmt.Errorf("refusing sketch file outside sketch dir: %q", fname)
		}
		if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
			return nil, fmt.Errorf("write sketch file %s: %w", fname, err)
		}
	}

	// Optional direct sandboxed fast-path (transparently falls back to full arduino-cli
	// on any ineligible sketch, missing auto-prototype, or compile error).
	compileStart := time.Now()
	var incremental *stm32Session
	if capture == nil && validated.Spec.BaseFQBN == boards.BluePillF103C8 {
		incremental = r.stm32Session(in.OwnerID, validated, cacheDir)
		restored, err := incremental.restore()
		if err != nil {
			return nil, fmt.Errorf("restore STM32 cache: %w", err)
		}
		if !restored {
			err = r.restoreBluePill(validated, cacheDir)
		}
		if err != nil {
			return nil, fmt.Errorf("reset compiler cache: %w", err)
		}
	}
	var linkFailure error
	if r.cfg.EnableFastPath && validated.Spec.ArchPool != boards.PoolSTM32 && validated.Spec.ArchPool != boards.PoolExtended {
		fpOut, handled, fpErr := r.tryCompileFastPath(ctx, in, validated, jobDir, sketchDir, outDir)
		if handled {
			if fpErr == nil && fpOut != nil {
				fpOut.PartitionSHA256, err = r.validateFirmware(validated, in.CoreVersion, fpOut.FirmwareBytes, &fpOut.Usage)
				if err != nil {
					return nil, err
				}
			}
			return fpOut, fpErr
		}
		linkFailure = fpErr
		// Clean fast-path scratch artifacts before running standard arduino-cli
		_ = os.Remove(filepath.Join(sketchDir, "sketch.ino.cpp"))
		_ = os.Remove(filepath.Join(jobDir, "fastpath.sh"))
		_ = os.Remove(filepath.Join(jobDir, ".fp_phase"))
		_ = os.Remove(filepath.Join(jobDir, "lib_objs.rsp"))
		if entries, err := os.ReadDir(outDir); err == nil {
			for _, e := range entries {
				_ = os.RemoveAll(filepath.Join(outDir, e.Name()))
			}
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
		"--fqbn", validated.FullFQBN,
		"--jobs", strconv.Itoa(r.cfg.CompileJobs),
		"--output-dir", filepath.Join(workRoot, "out"),
		"--no-color",
	}
	if validated.Spec.BaseFQBN == boards.BluePillF103C8 && r.cfg.Sandbox.EnableBwrap {
		cliArgs = bluePillCLIArgs(cliArgs, cacheDir)
	}
	if validated.Spec.BaseFQBN == boards.Pico {
		// The Mbed recipe exports only BIN/HEX. Package the linked ELF using the pinned RP2040 tool inside the same sandbox.
		cliArgs = append(cliArgs, "--build-property", `recipe.hooks.objcopy.postobjcopy.1.pattern="{runtime.tools.rp2040tools.path}/elf2uf2" "{build.path}/{build.project_name}.elf" "{build.path}/{build.project_name}.uf2"`)
	}
	var cliUnits *unitSession
	if capture == nil && validated.Spec.ArchPool != boards.PoolSTM32 {
		cliUnits, cliArgs = r.prepareCLIIncremental(in, jobDir, cacheDir, cliArgs)
	}
	cliArgs = append(cliArgs, filepath.Join(workRoot, "sketch"))

	limits := resolveLimits(validated.Spec, in.Limits, r.cfg.MaxLogBytes)
	// A failed link has already compiled the sketch and its libraries. Keep
	// the compatibility retry inside the original budget, not another full one.
	if linkFailure != nil {
		limits.Timeout -= time.Since(compileStart)
		if limits.Timeout <= 0 {
			return &CompileOutput{JobID: in.JobID, FQBN: validated.FullFQBN, CompileTime: time.Since(compileStart)},
				fmt.Errorf("%w; compile timeout before arduino-cli fallback", linkFailure)
		}
	}
	cliStart := time.Now()
	execRes := r.cfg.Sandbox.Run(ctx, sandbox.ExecRequest{
		JobID:     in.JobID,
		JobDir:    jobDir,
		Binary:    cliBin,
		Args:      cliArgs,
		Limits:    limits,
		OnLogLine: in.OnLogLine,
	})

	out := &CompileOutput{
		Stages: &buildtrace.Stages{
			CLI:     true,
			SetupMS: cliStart.Sub(compileStart).Milliseconds(),
			CLIMS:   time.Since(cliStart).Milliseconds(),
		},
		JobID:         in.JobID,
		FQBN:          validated.FullFQBN,
		CompileTime:   time.Since(compileStart),
		Logs:          execRes.Logs,
		LogTotalBytes: execRes.LogTotalBytes,
		LogTruncated:  execRes.LogTruncated,
		Usage:         parseMemoryUsage(execRes.Logs),
	}

	if linkFailure != nil && execRes.TimedOut {
		return out, fmt.Errorf("%v; arduino-cli fallback: %w", linkFailure, execRes.Err)
	}
	if execRes.Err != nil {
		return out, execRes.Err
	}

	packStart := time.Now()
	fwPath, ext, err := locateFirmwareArtifact(outDir, validated.Spec.Ext)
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

	out.PartitionSHA256, err = r.validateFirmware(validated, in.CoreVersion, fwBytes, &out.Usage)
	if err != nil {
		return out, err
	}
	sum := sha256.Sum256(fwBytes)
	out.FirmwareName = "firmware" + ext
	out.FirmwareExt = ext
	out.FirmwareBytes = fwBytes
	out.FirmwareSize = int64(len(fwBytes))
	out.SHA256 = hex.EncodeToString(sum[:])
	out.Stages.PackMS = time.Since(packStart).Milliseconds()
	if capture != nil {
		return out, capture.collect(cacheDir)
	}
	if incremental != nil {
		incremental.commit(ctx)
		out.CompileTime = time.Since(compileStart)
	}
	if cliUnits != nil {
		hits := cliUnits.commit()
		out.Stages.UnitHits, out.Stages.Units = hits, cliUnits.seq
		if cliUnits.seq != 0 {
			r.recordCompletion(in, &execRes, "Arduino CLI", fmt.Sprintf("[cli units=%d/%d]", hits, cliUnits.seq))
			out.Logs, out.LogTotalBytes, out.LogTruncated = execRes.Logs, execRes.LogTotalBytes, execRes.LogTruncated
		}
		out.CompileTime = time.Since(compileStart)
	}

	// Warm up a cached dynamic FastPathProfile asynchronously ONLY when compile-affecting
	// BoardOptions (CPUFreq, PSRAM, S3 FlashMode) are used; packaging-only options
	// (FlashSize, FlashFreq, non-S3 FlashMode) use the base profile unless paired with a custom partition.
	if r.cfg.EnableFastPath && validated.Spec.ArchPool != boards.PoolSTM32 && len(validated.BoardOptions) > 0 {
		compileOpts, _ := splitBoardOptions(validated.Spec.Chip, validated.BoardOptions)
		if len(compileOpts) > 0 {
			if compOnly, err := boards.ValidateAndNormalize(validated.Spec.BaseFQBN, compileOpts, "", validated.Files); err == nil {
				r.TriggerDynamicProfileWarmup(compOnly)
			}
		}
	}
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
		if (preferredExt == ".bin" || preferredExt == ".uf2") && name != "sketch.ino"+preferredExt {
			continue
		}
		if strings.HasSuffix(name, preferredExt) && !strings.Contains(name, "with_bootloader") {
			return filepath.Join(outDir, name), preferredExt, nil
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
