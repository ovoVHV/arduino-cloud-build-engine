//go:build !linux

package sandbox

import "os/exec"

type directCgroupHandle struct {
	unitName string
}

func createDirectCgroup(_ string, _ Limits) (*directCgroupHandle, bool) {
	return nil, false
}

func (h *directCgroupHandle) attach(_ *exec.Cmd) {}
func (h *directCgroupHandle) closeFD()           {}
func (h *directCgroupHandle) kill()              {}
func (h *directCgroupHandle) cleanup()           {}

func configureProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd, _ string) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
