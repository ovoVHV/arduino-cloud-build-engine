//go:build linux

package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const directCgroupRoot = "/sys/fs/cgroup/acbe-jobs"

var (
	directCgroupOnce sync.Once
	directCgroupOK   bool
	directCgroupSeq  atomic.Uint64
)

type directCgroupHandle struct {
	dir      string
	unitName string
	fd       int
}

func ensureDirectCgroupParent() bool {
	directCgroupOnce.Do(func() {
		ctrlRaw, err := os.ReadFile("/sys/fs/cgroup/cgroup.controllers")
		if err != nil {
			return
		}
		ctrls := string(ctrlRaw)
		if !strings.Contains(ctrls, "cpu") || !strings.Contains(ctrls, "memory") || !strings.Contains(ctrls, "pids") {
			return
		}
		if err := os.MkdirAll(directCgroupRoot, 0o755); err != nil {
			return
		}
		_ = os.WriteFile(filepath.Join(directCgroupRoot, "cgroup.subtree_control"), []byte("+cpu +memory +pids"), 0o644)
		subRaw, err := os.ReadFile(filepath.Join(directCgroupRoot, "cgroup.subtree_control"))
		if err != nil {
			return
		}
		sub := string(subRaw)
		if !strings.Contains(sub, "cpu") || !strings.Contains(sub, "memory") || !strings.Contains(sub, "pids") {
			return
		}
		// Opportunistically remove empty stale leaf cgroups from prior crashes.
		if entries, err := os.ReadDir(directCgroupRoot); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					_ = os.Remove(filepath.Join(directCgroupRoot, e.Name()))
				}
			}
		}
		directCgroupOK = true
	})
	return directCgroupOK
}

func createDirectCgroup(jobID string, lim Limits) (*directCgroupHandle, bool) {
	if !ensureDirectCgroupParent() {
		return nil, false
	}
	baseUnit := strings.TrimSuffix(sanitizeUnitName(jobID), ".scope")
	name := fmt.Sprintf("%s-%d-%d", baseUnit, os.Getpid(), directCgroupSeq.Add(1))
	dir := filepath.Join(directCgroupRoot, name)
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, false
	}

	cleanupOnErr := func() {
		_ = os.Remove(dir)
	}

	if lim.MemoryMaxMB > 0 {
		memBytes := strconv.FormatInt(int64(lim.MemoryMaxMB)*1024*1024, 10)
		if err := os.WriteFile(filepath.Join(dir, "memory.max"), []byte(memBytes), 0o644); err != nil {
			cleanupOnErr()
			return nil, false
		}
		swapPath := filepath.Join(dir, "memory.swap.max")
		if _, err := os.Stat(swapPath); err == nil {
			if err := os.WriteFile(swapPath, []byte("0"), 0o644); err != nil {
				cleanupOnErr()
				return nil, false
			}
		}
	}
	if lim.CPUWeight > 0 {
		if err := os.WriteFile(filepath.Join(dir, "cpu.weight"), []byte(strconv.Itoa(lim.CPUWeight)), 0644); err != nil {
			cleanupOnErr()
			return nil, false
		}
	}
	if lim.CPUQuotaPct > 0 {
		quota := fmt.Sprintf("%d 100000", lim.CPUQuotaPct*1000)
		if err := os.WriteFile(filepath.Join(dir, "cpu.max"), []byte(quota), 0o644); err != nil {
			cleanupOnErr()
			return nil, false
		}
	}
	if lim.TasksMax > 0 {
		if err := os.WriteFile(filepath.Join(dir, "pids.max"), []byte(strconv.Itoa(lim.TasksMax)), 0o644); err != nil {
			cleanupOnErr()
			return nil, false
		}
	}

	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		cleanupOnErr()
		return nil, false
	}
	return &directCgroupHandle{
		dir:      dir,
		unitName: "cgv2:" + name,
		fd:       fd,
	}, true
}

func (h *directCgroupHandle) attach(cmd *exec.Cmd) {
	if h == nil || h.fd < 0 {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = h.fd
}

func (h *directCgroupHandle) closeFD() {
	if h == nil || h.fd < 0 {
		return
	}
	_ = syscall.Close(h.fd)
	h.fd = -1
}

func (h *directCgroupHandle) kill() {
	if h == nil || h.dir == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(h.dir, "cgroup.kill"), []byte("1"), 0o644)
}

func (h *directCgroupHandle) cleanup() {
	if h == nil {
		return
	}
	h.closeFD()
	if h.dir == "" {
		return
	}
	h.kill()
	for i := 0; i < 10; i++ {
		if err := os.Remove(h.dir); err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd, cgroupUnit string) {
	if cmd.Process != nil && cmd.Process.Pid > 0 {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if cgroupUnit != "" && !strings.HasPrefix(cgroupUnit, "cgv2:") {
		_ = exec.Command("systemctl", "kill", "--signal=SIGKILL", cgroupUnit).Run()
	}
}
