package sidecar

import (
	"os"
	"os/exec"
)

type processGuard interface {
	Close() error
}

func configureProcess(command *exec.Cmd) {
	configureProcessPlatform(command)
}

func guardProcess(process *os.Process) (processGuard, error) {
	return guardProcessPlatform(process)
}
