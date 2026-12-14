package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Limits specifies hard resource enforcement bounds for a single compile sandbox.
type Limits struct {
	Timeout     time.Duration
	MemoryMaxMB int // cgroup v2 MemoryMax (with MemorySwapMax=0)
	CPUWeight   int // optional cgroup CPU weight
	CPUQuotaPct int // cgroup v2 CPUQuota (e.g. 100 = 1 vCPU)
	TasksMax    int // cgroup v2 TasksMax (max PIDs/threads)
	MaxLogBytes int // hard cap for in-memory compiler log capture
}

// Config configures how compile commands are isolated on the host OS.
type Config struct {
	Background     bool   // low priority, at most one vCPU for speculative work
	BaseDir        string // read-only toolchain/core/precompiled root (e.g. /opt/arduino-cloud-bench)
	EnableBwrap    bool   // wrap execution in bubblewrap (--unshare-all)
	EnableCgroupV2 bool   // wrap execution in systemd-run --scope cgroup v2 hard limits
	UseCCache      bool
	CCacheRO       bool
}

// ExecRequest describes a single sandboxed command execution.
type ExecRequest struct {
	JobID        string
	JobDir       string // host tmpfs directory bound to /work inside bwrap
	Binary       string // path to arduino-cli or compiler script
	Args         []string
	ExtraROBinds []string // optional additional host directories mounted read-only at the same path
	Limits       Limits
	OnLogLine    func(string)
}

// ExecResult captures bounded execution outcome and telemetry.
type ExecResult struct {
	Duration      time.Duration
	Logs          string
	LogTotalBytes int64
	LogTruncated  bool
	TimedOut      bool
	CgroupUnit    string
	Err           error
}

var unsafeUnitChars = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func sanitizeUnitName(jobID string) string {
	clean := unsafeUnitChars.ReplaceAllString(jobID, "-")
	clean = strings.Trim(clean, "-.")
	if clean == "" {
		clean = fmt.Sprintf("job-%d", time.Now().UnixNano())
	}
	if len(clean) > 48 {
		clean = clean[:48]
	}
	return "acbe-" + clean + ".scope"
}

// WorkRoot returns the working root path visible inside the command environment.
func (c Config) WorkRoot(hostJobDir string) string {
	if c.EnableBwrap {
		return "/work"
	}
	return hostJobDir
}

func (c Config) scopeLimits(l Limits) Limits {
	if c.Background {
		l.CPUWeight = 10
		if l.CPUQuotaPct <= 0 || l.CPUQuotaPct > 100 {
			l.CPUQuotaPct = 100
		}
	}
	return l
}

// BuildCommand constructs the exact OS command line (with optional cgroup v2 + bwrap)
// without executing it, enabling deterministic unit testing of isolation arguments.
func (c Config) BuildCommand(ctx context.Context, req ExecRequest) (cmd *exec.Cmd, unitName string) {
	innerBin := req.Binary
	innerArgs := append([]string(nil), req.Args...)

	if c.EnableBwrap {
		bwrapArgs := []string{
			"--unshare-all",
			"--die-with-parent",
			"--ro-bind", "/usr", "/usr",
			"--ro-bind", "/bin", "/bin",
			"--ro-bind", "/lib", "/lib",
			"--ro-bind", "/etc/ld.so.cache", "/etc/ld.so.cache",
			"--ro-bind", filepath.Join(c.BaseDir, "bin"), filepath.Join(c.BaseDir, "bin"),
			"--ro-bind", filepath.Join(c.BaseDir, "data"), filepath.Join(c.BaseDir, "data"),
			"--ro-bind", filepath.Join(c.BaseDir, "user"), filepath.Join(c.BaseDir, "user"),
			"--ro-bind", filepath.Join(c.BaseDir, "precompiled-cores"), filepath.Join(c.BaseDir, "precompiled-cores"),
			"--bind", req.JobDir, "/work",
			"--dev", "/dev",
			"--proc", "/proc",
			"--tmpfs", "/tmp",
			"--chdir", "/work",
		}
		if _, err := os.Stat("/lib64"); err == nil {
			bwrapArgs = append(bwrapArgs, "--ro-bind", "/lib64", "/lib64")
		}
		for _, extra := range req.ExtraROBinds {
			if strings.TrimSpace(extra) != "" {
				if _, err := os.Stat(extra); err == nil {
					bwrapArgs = append(bwrapArgs, "--ro-bind", extra, extra)
				}
			}
		}
		if c.UseCCache {
			ccDir := filepath.Join(c.BaseDir, "ccache")
			if c.CCacheRO {
				bwrapArgs = append(bwrapArgs, "--ro-bind", ccDir, ccDir)
			} else {
				bwrapArgs = append(bwrapArgs, "--bind", ccDir, ccDir)
			}
		}
		bwrapArgs = append(bwrapArgs, innerBin)
		bwrapArgs = append(bwrapArgs, innerArgs...)
		innerBin = "bwrap"
		innerArgs = bwrapArgs
	}

	if c.EnableCgroupV2 {
		unitName = sanitizeUnitName(req.JobID)
		sdArgs := []string{
			"--scope",
			"--quiet",
			"--collect",
			"--unit=" + unitName,
		}
		if req.Limits.MemoryMaxMB > 0 {
			sdArgs = append(sdArgs,
				fmt.Sprintf("-pMemoryMax=%dM", req.Limits.MemoryMaxMB),
				"-pMemorySwapMax=0",
			)
		}
		req.Limits = c.scopeLimits(req.Limits)
		if req.Limits.CPUWeight > 0 {
			sdArgs = append(sdArgs, fmt.Sprintf("-pCPUWeight=%d", req.Limits.CPUWeight))
		}
		if req.Limits.CPUQuotaPct > 0 {
			sdArgs = append(sdArgs, fmt.Sprintf("-pCPUQuota=%d%%", req.Limits.CPUQuotaPct))
		}
		if req.Limits.TasksMax > 0 {
			sdArgs = append(sdArgs, fmt.Sprintf("-pTasksMax=%d", req.Limits.TasksMax))
		}
		sdArgs = append(sdArgs, "--", innerBin)
		sdArgs = append(sdArgs, innerArgs...)
		innerBin = "systemd-run"
		innerArgs = sdArgs
	}

	cmd = exec.CommandContext(ctx, innerBin, innerArgs...)
	workRoot := c.WorkRoot(req.JobDir)
	env := []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=" + workRoot,
		"TMPDIR=/tmp",
	}
	if c.UseCCache {
		env = append(env, "CCACHE_DIR="+filepath.Join(c.BaseDir, "ccache"))
		if c.CCacheRO {
			env = append(env, "CCACHE_READONLY=1", "CCACHE_TEMPDIR=/tmp")
		}
	} else {
		env = append(env, "CCACHE_DISABLE=1")
	}
	cmd.Env = env
	return cmd, unitName
}

// Run executes the requested binary inside the configured sandbox with strict
// timeout, process-group kill, optional cgroup v2 enforcement, and bounded log capture.
func (c Config) Run(parentCtx context.Context, req ExecRequest) ExecResult {
	timeout := req.Limits.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	var (
		cmd      *exec.Cmd
		unitName string
		directCG *directCgroupHandle
	)
	if c.EnableCgroupV2 {
		if cg, ok := createDirectCgroup(req.JobID, c.scopeLimits(req.Limits)); ok {
			directCG = cg
			cfgDirect := c
			cfgDirect.EnableCgroupV2 = false
			cmd, _ = cfgDirect.BuildCommand(ctx, req)
			unitName = cg.unitName
		}
	}
	if cmd == nil {
		cmd, unitName = c.BuildCommand(ctx, req)
	}
	configureProcessGroup(cmd)
	if directCG != nil {
		directCG.attach(cmd)
		defer directCG.cleanup()
	}

	maxLog := req.Limits.MaxLogBytes
	if maxLog <= 0 {
		maxLog = DefaultMaxLogBytes
	}
	logWriter := NewBoundedLogWriter(maxLog, req.OnLogLine)
	cmd.Stdout = logWriter
	cmd.Stderr = logWriter

	start := time.Now()
	if err := cmd.Start(); err != nil {
		if directCG != nil {
			directCG.closeFD()
		}
		return ExecResult{
			Duration:   time.Since(start),
			CgroupUnit: unitName,
			Err:        fmt.Errorf("sandbox start failed: %w", err),
		}
	}
	if directCG != nil {
		directCG.closeFD()
	}

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	var runErr error
	timedOut := false
	select {
	case runErr = <-waitCh:
	case <-ctx.Done():
		timedOut = ctx.Err() == context.DeadlineExceeded
		if directCG != nil {
			directCG.kill()
		}
		killProcessGroup(cmd, unitName)
		<-waitCh
		if timedOut {
			runErr = fmt.Errorf("compile timeout exceeded (%s)", timeout)
		} else {
			runErr = ctx.Err()
		}
	}

	logWriter.FlushLine()
	return ExecResult{
		Duration:      time.Since(start),
		Logs:          logWriter.String(),
		LogTotalBytes: logWriter.TotalBytes(),
		LogTruncated:  logWriter.Truncated(),
		TimedOut:      timedOut,
		CgroupUnit:    unitName,
		Err:           runErr,
	}
}
