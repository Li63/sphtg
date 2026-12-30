//go:build !windows

package sidecar

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type unixProcessGuard struct {
	pid int
}

func configureProcessPlatform(command *exec.Cmd) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func guardProcessPlatform(process *os.Process) (processGuard, error) {
	if process == nil {
		return nil, errors.New("process is nil")
	}
	return &unixProcessGuard{pid: process.Pid}, nil
}

func (g *unixProcessGuard) Close() error {
	if g == nil || g.pid <= 0 {
		return nil
	}
	err := syscall.Kill(-g.pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}
