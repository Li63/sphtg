//go:build windows

package node

import (
	"os"
	"os/exec"
	"syscall"
)

// detachSysProcAttr 让 updater 以独立进程组/脱离控制台方式启动,使其在父进程退出后仍能独立运行。
// DETACHED_PROCESS(0x8) | CREATE_NEW_PROCESS_GROUP(0x200)。
func detachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: 0x00000008 | 0x00000200}
}

// ReExecInPlace Windows 无 execve(无法原地替换映像)。节点 Windows 自更新走「manual」路径
// (前台 .exe 运行中无法被覆盖,提示人工执行),正常不会调到这里;此处仅作防御性兜底:
// 起一个新二进制子进程后退出当前进程(PID 会变,语义与原地替换不同)。
func ReExecInPlace(execPath string, origArgs, env []string) error {
	args := []string{}
	if len(origArgs) > 1 {
		args = origArgs[1:]
	}
	cmd := exec.Command(execPath, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = env
	if err := cmd.Start(); err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
