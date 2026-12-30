//go:build !windows

package node

import "syscall"

// detachSysProcAttr 让 updater 进入新会话(setsid),脱离 geo-server 的进程组——
// 这样 updater 在停掉 geo-server 后仍能独立完成「替换二进制 + 重启」。
func detachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// ReExecInPlace 用 execve 把当前进程映像替换为 execPath 指向的(已替换好的)新二进制。
//
// 关键:PID/PPID 不变 —— 宝塔「Go 项目管理」守护进程(无论按端口还是按 PID 判活)都看不到进程消失,
// 既不会抢同一端口起第二个实例,也不依赖宝塔是否会在进程死亡后自动拉起,从根上避免「bash 重启器 + 守护」
// 双重管理冲突(线上表现:更新后服务停止、需人工重启)。
//
// 成功则【永不返回】(本进程被新映像接管);只在 exec 失败时返回 error。调用方必须先优雅停机
// (关监听 / 排空 in-flight / 关 DB/Redis),因为 execve 不会执行任何 defer。
func ReExecInPlace(execPath string, origArgs, env []string) error {
	argv := make([]string, 0, len(origArgs))
	argv = append(argv, execPath) // argv[0] 用干净的新二进制路径(原 os.Args[0] 替换后可能带 " (deleted)")
	if len(origArgs) > 1 {
		argv = append(argv, origArgs[1:]...)
	}
	return syscall.Exec(execPath, argv, env)
}
