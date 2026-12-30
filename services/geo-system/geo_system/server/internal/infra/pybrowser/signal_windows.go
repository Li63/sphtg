//go:build windows

package pybrowser

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// terminateProcess 在 Windows(仅本地开发)上无 SIGTERM 语义,直接 Kill。
// 生产恒 Linux,优雅退出走 signal_unix.go。
func terminateProcess(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Kill()
}

// killListenerOnPort 结束在 port 上 LISTEN 的进程(回收孤儿 geo-pybrowser)。Windows 仅本地开发用,
// 经 `netstat -ano` 求 PID,再 taskkill /T /F 连带子进程(chromium)强杀。找不到返回错误。
func killListenerOnPort(port int) error {
	pid, err := pidListeningOnPort(port)
	if err != nil {
		return err
	}
	out, err := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").CombinedOutput()
	if err != nil {
		return fmt.Errorf("taskkill pid %d: %w (%s)", pid, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// pidListeningOnPort 解析 `netstat -ano` 找 LISTENING 且本地端口匹配的 PID。
func pidListeningOnPort(port int) (int, error) {
	out, err := exec.Command("netstat", "-ano", "-p", "tcp").CombinedOutput()
	if err != nil {
		return 0, fmt.Errorf("netstat: %w", err)
	}
	suffix := ":" + strconv.Itoa(port)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		// 列:Proto | Local Address | Foreign Address | State | PID
		if len(f) < 5 || !strings.EqualFold(f[0], "TCP") {
			continue
		}
		if !strings.EqualFold(f[3], "LISTENING") {
			continue
		}
		if !strings.HasSuffix(f[1], suffix) {
			continue
		}
		if pid, err := strconv.Atoi(f[len(f)-1]); err == nil {
			return pid, nil
		}
	}
	return 0, fmt.Errorf("未找到监听端口 %d 的进程", port)
}
