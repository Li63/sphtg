//go:build !windows

package pybrowser

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// terminateProcess 在 Unix(生产 Linux)上发 SIGTERM,让 Python 端走优雅退出
// (停收新活、关在途 page、回收 Chromium)。
func terminateProcess(p *os.Process) error {
	if p == nil {
		return nil
	}
	return p.Signal(syscall.SIGTERM)
}

// killListenerOnPort 结束在 port 上 LISTEN 的进程(回收孤儿 geo-pybrowser):先 SIGTERM 让其优雅回收
// 自身 chromium,短暂宽限后仍在则 SIGKILL 兜底。纯 /proc 实现,不依赖 lsof/fuser/ss(发行版未必装)。
// 找不到监听进程返回错误。
func killListenerOnPort(port int) error {
	pid, err := pidListeningOnPort(port)
	if err != nil {
		return err
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return fmt.Errorf("find pid %d: %w", pid, err)
	}
	_ = proc.Signal(syscall.SIGTERM)
	for i := 0; i < 20; i++ { // ~2s 优雅窗口
		time.Sleep(100 * time.Millisecond)
		if proc.Signal(syscall.Signal(0)) != nil {
			return nil // signal 0 探活失败 = 进程已退出
		}
	}
	return proc.Signal(syscall.SIGKILL)
}

// pidListeningOnPort 经 /proc/net/tcp{,6} 求出该端口 LISTEN 套接字的 inode,再扫 /proc/[pid]/fd
// 找持有该 socket inode 的进程 pid。
func pidListeningOnPort(port int) (int, error) {
	inodes, err := listenSocketInodes(port)
	if err != nil {
		return 0, err
	}
	if len(inodes) == 0 {
		return 0, fmt.Errorf("端口 %d 无 LISTEN 套接字", port)
	}
	want := make(map[string]struct{}, len(inodes))
	for _, ino := range inodes {
		want["socket:["+ino+"]"] = struct{}{}
	}
	procDirs, _ := filepath.Glob("/proc/[0-9]*")
	for _, pd := range procDirs {
		fdDir := pd + "/fd"
		entries, err := os.ReadDir(fdDir)
		if err != nil {
			continue // 进程已退出 / 无权限,跳过
		}
		for _, e := range entries {
			link, err := os.Readlink(fdDir + "/" + e.Name())
			if err != nil {
				continue
			}
			if _, ok := want[link]; ok {
				if pid, err := strconv.Atoi(filepath.Base(pd)); err == nil {
					return pid, nil
				}
			}
		}
	}
	return 0, fmt.Errorf("未找到持有端口 %d LISTEN 套接字的进程", port)
}

// listenSocketInodes 解析 /proc/net/tcp 与 /proc/net/tcp6,返回本地端口 == port 且状态为 LISTEN(0A)
// 的套接字 inode 列表。
func listenSocketInodes(port int) ([]string, error) {
	var inodes []string
	var readErr error
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(path)
		if err != nil {
			readErr = err
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			if i == 0 {
				continue // 表头
			}
			f := strings.Fields(line)
			// 列:0 sl | 1 local_address | 2 rem_address | 3 st | 4..8 | 9 inode
			if len(f) < 10 {
				continue
			}
			if f[3] != "0A" { // 0A = TCP_LISTEN
				continue
			}
			local := f[1] // 如 "0100007F:2026"(IP 小端 hex : 端口 hex)
			c := strings.IndexByte(local, ':')
			if c < 0 {
				continue
			}
			p, err := strconv.ParseInt(local[c+1:], 16, 32)
			if err != nil || int(p) != port {
				continue
			}
			inodes = append(inodes, f[9])
		}
	}
	if len(inodes) == 0 && readErr != nil {
		return nil, fmt.Errorf("读取 /proc/net/tcp 失败: %w", readErr)
	}
	return inodes, nil
}
