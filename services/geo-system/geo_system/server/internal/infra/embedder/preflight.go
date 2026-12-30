// preflight.go embedder 运行依赖检测 + 自动安装。
//
// 跟 infra/browser/preflight.go 同构,但目标依赖不一样:
//
//	Linux:
//	  - libstdc++ / libgcc_s(C++ ABI,onnxruntime 是 C++ 编译的)
//	  - libgomp(OpenMP,onnxruntime 多线程)
//	  - glibc >= 2.27(onnxruntime 1.20 编译时 baseline)
//
//	Windows:
//	  - VC++ Redistributable 2015-2022(x64)— 提供 msvcp140.dll / vcruntime140.dll
//
//	macOS:
//	  - 自带,通常不缺
//
// 没装 chromium 那种 N 个 X11 库的复杂度。
package embedder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// 不需要 path/filepath 但保留 import 与 browser 包对齐;这里直接删掉。

// MissingLib 一条缺失库 + 各发行版对应包。
// 字段命名与 browser.MissingLib 保持一致,方便前端共用渲染逻辑。
type MissingLib struct {
	SoName     string `json:"so_name"`
	AptPackage string `json:"apt_package,omitempty"`
	YumPackage string `json:"yum_package,omitempty"`
	ApkPackage string `json:"apk_package,omitempty"`
	// Note 给前端展示的备注(如"Windows 需手动下载 VC++ Redistributable")
	Note string `json:"note,omitempty"`
}

// libToPackages onnxruntime 常见缺失 .so → 各发行版包名。
//
// 比 chromium 短得多 —— onnxruntime 是 self-contained C++ binary,只外露
// libstdc++ / libgcc_s / libgomp 三个最基础的 ABI。
var libToPackages = []MissingLib{
	{SoName: "libstdc++.so.6", AptPackage: "libstdc++6", YumPackage: "libstdc++", ApkPackage: "libstdc++"},
	{SoName: "libgcc_s.so.1", AptPackage: "libgcc-s1", YumPackage: "libgcc", ApkPackage: "libgcc"},
	{SoName: "libgomp.so.1", AptPackage: "libgomp1", YumPackage: "libgomp", ApkPackage: "libgomp"},
	{SoName: "libm.so.6", AptPackage: "libc6", YumPackage: "glibc", ApkPackage: "musl"},
	{SoName: "libpthread.so.0", AptPackage: "libc6", YumPackage: "glibc", ApkPackage: "musl"},
	{SoName: "libc.so.6", AptPackage: "libc6", YumPackage: "glibc", ApkPackage: "musl"},
}

// Distro 系统信息(跟 browser.Distro 同构,但单独定义避免循环依赖)。
type Distro struct {
	ID             string `json:"id"`
	PackageManager string `json:"package_manager"`
	PrettyName     string `json:"pretty_name"`
	NeedsSudo      bool   `json:"needs_sudo"`
}

// PreflightResult 检测结果。
type PreflightResult struct {
	OK         bool         `json:"ok"`
	Distro     Distro       `json:"distro"`
	Missing    []MissingLib `json:"missing"`
	InstallCmd string       `json:"install_cmd"`
	CanAutoFix bool         `json:"can_auto_fix"`
	CheckedAt  string       `json:"checked_at"`
	LdOutput   string       `json:"ld_output,omitempty"`
}

// PreflightCheck 检测 onnxruntime so 能否被正常加载。
//
// runtimePath 是 Installer.Status().RuntimePath,空 / 不存在 → 跳过检测(返回 OK)
// 但 LdOutput 写说明,UI 知道为什么没检测。
//
// 检测逻辑:
//   - Linux:  ldd <so> 解析 "not found" 行
//   - Windows: 检查 VC++ Redistributable 注册表项(已注册即视为 OK)
//   - macOS:  默认 OK
func PreflightCheck(runtimePath string) PreflightResult {
	res := PreflightResult{
		Missing:   []MissingLib{},
		CheckedAt: time.Now().Format(time.RFC3339),
		Distro:    DetectDistro(),
	}
	if runtimePath == "" {
		res.OK = true
		res.LdOutput = "(onnxruntime 路径未确定,跳过检测;请先触发安装)"
		return res
	}
	if _, err := os.Stat(runtimePath); err != nil {
		res.OK = true
		res.LdOutput = "(onnxruntime 文件不存在,跳过检测;请先触发安装)"
		return res
	}
	switch runtime.GOOS {
	case "linux":
		preflightLinux(&res, runtimePath)
	case "windows":
		preflightWindows(&res)
	default:
		res.OK = true
	}
	if !res.OK {
		res.InstallCmd = buildInstallCmd(res.Missing, res.Distro)
		res.CanAutoFix = res.Distro.PackageManager != "" && res.InstallCmd != ""
	}
	return res
}

// preflightLinux 用 ldd 列出 "not found"。
func preflightLinux(res *PreflightResult, soPath string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ldd", soPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run() // ldd 即使报错也输出诊断
	out := stdout.String() + stderr.String()
	res.LdOutput = out

	missingMap := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "not found") {
			continue
		}
		soName := strings.TrimSpace(strings.SplitN(line, "=>", 2)[0])
		if soName != "" {
			missingMap[soName] = true
		}
	}
	for so := range missingMap {
		if pkg := lookupPackage(so); pkg != nil {
			res.Missing = append(res.Missing, *pkg)
		} else {
			res.Missing = append(res.Missing, MissingLib{SoName: so})
		}
	}
	sort.Slice(res.Missing, func(i, j int) bool { return res.Missing[i].SoName < res.Missing[j].SoName })
	res.OK = len(res.Missing) == 0
}

// preflightWindows 检查 VC++ Redistributable 是否已注册。
//
// 不能简单 LoadLibrary onnxruntime.dll 来检测 —— 那会污染当前进程地址空间且 unload 不掉。
// 检测注册表项 HKLM\SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64 的 Installed=1。
//
// 当前实现:用 `reg query`,失败则提示运维手动装。
func preflightWindows(res *PreflightResult) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "reg", "query",
		`HKLM\SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64`, "/v", "Installed")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	res.LdOutput = buf.String()
	if err != nil || !strings.Contains(buf.String(), "0x1") {
		res.OK = false
		res.Missing = []MissingLib{
			{
				SoName: "msvcp140.dll / vcruntime140.dll (VC++ Redistributable 2015-2022 x64)",
				Note:   "Windows 需手动下载安装 VC_redist.x64.exe(微软官方下载:https://aka.ms/vs/17/release/vc_redist.x64.exe)",
			},
		}
		return
	}
	res.OK = true
}

// DetectDistro 跟 browser.DetectDistro 完全同构,代码独立维护避免跨包耦合。
func DetectDistro() Distro {
	d := Distro{ID: "unknown"}
	switch runtime.GOOS {
	case "darwin":
		d.ID = "macos"
		if _, err := exec.LookPath("brew"); err == nil {
			d.PackageManager = "brew"
		}
		return d
	case "windows":
		d.ID = "windows"
		return d
	}
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		text := string(b)
		d.ID = strings.ToLower(extractOSReleaseField(text, "ID"))
		d.PrettyName = extractOSReleaseField(text, "PRETTY_NAME")
		if d.ID == "" {
			d.ID = strings.ToLower(extractOSReleaseField(text, "ID_LIKE"))
		}
	}
	if _, err := exec.LookPath("apt-get"); err == nil {
		d.PackageManager = "apt"
	} else if _, err := exec.LookPath("dnf"); err == nil {
		d.PackageManager = "dnf"
	} else if _, err := exec.LookPath("yum"); err == nil {
		d.PackageManager = "yum"
	} else if _, err := exec.LookPath("apk"); err == nil {
		d.PackageManager = "apk"
	}
	d.NeedsSudo = os.Geteuid() != 0
	return d
}

func lookupPackage(so string) *MissingLib {
	for _, m := range libToPackages {
		if m.SoName == so {
			c := m
			return &c
		}
	}
	return nil
}

// buildInstallCmd 拼一条可直接复制到 shell 的安装命令。
//
// 仅 Linux 有效;Windows 上自动安装 VC++ 涉及 .exe 静默安装,本期不做。
func buildInstallCmd(missing []MissingLib, d Distro) string {
	pkgs := map[string]bool{}
	for _, m := range missing {
		switch d.PackageManager {
		case "apt":
			if m.AptPackage != "" {
				pkgs[m.AptPackage] = true
			}
		case "yum", "dnf":
			if m.YumPackage != "" {
				pkgs[m.YumPackage] = true
			}
		case "apk":
			if m.ApkPackage != "" {
				pkgs[m.ApkPackage] = true
			}
		}
	}
	if len(pkgs) == 0 {
		return ""
	}
	list := make([]string, 0, len(pkgs))
	for p := range pkgs {
		list = append(list, p)
	}
	sort.Strings(list)
	str := strings.Join(list, " ")
	prefix := ""
	if d.NeedsSudo {
		prefix = "sudo "
	}
	switch d.PackageManager {
	case "apt":
		return prefix + "apt-get update && " + prefix + "apt-get install -y " + str
	case "yum":
		return prefix + "yum install -y " + str
	case "dnf":
		return prefix + "dnf install -y " + str
	case "apk":
		return prefix + "apk add --no-cache " + str
	}
	return ""
}

// InstallProgress 安装过程实时状态(同 browser.InstallProgress)。
type InstallProgress struct {
	Running   bool   `json:"running"`
	Success   bool   `json:"success"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
	Command   string `json:"command,omitempty"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
}

// DepInstaller 串行的依赖安装器。
type DepInstaller struct {
	mu       sync.Mutex
	progress InstallProgress
}

func NewDepInstaller() *DepInstaller { return &DepInstaller{} }

func (d *DepInstaller) Progress() InstallProgress {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.progress
}

func (d *DepInstaller) Install(pre PreflightResult) error {
	d.mu.Lock()
	if d.progress.Running {
		d.mu.Unlock()
		return errors.New("依赖安装正在进行中,请等待完成")
	}
	if pre.InstallCmd == "" {
		d.mu.Unlock()
		return errors.New("当前系统不支持自动安装(没识别到包管理器或 Windows 平台),请按 install_cmd / note 手动处理")
	}
	d.progress = InstallProgress{
		Running:   true,
		StartedAt: time.Now().Format(time.RFC3339),
		Command:   pre.InstallCmd,
	}
	d.mu.Unlock()
	go d.runInBackground(pre.InstallCmd)
	return nil
}

// runInBackground 执行 install_cmd。复用 browser.preflight 里那套 sudo -n 探活策略。
func (d *DepInstaller) runInBackground(installCmd string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	if strings.Contains(installCmd, "sudo ") {
		probe := exec.CommandContext(ctx, "sudo", "-n", "true")
		probe.Stdin = bytes.NewReader(nil)
		if err := probe.Run(); err != nil {
			d.mu.Lock()
			d.progress.Running = false
			d.progress.EndedAt = time.Now().Format(time.RFC3339)
			d.progress.Success = false
			d.progress.Error = "无法以 non-interactive 方式 sudo:server 进程没有 NOPASSWD sudo 权限。\n\n" +
				"修复路径任选其一:\n" +
				"  1) 用 root 运行 geo-server\n" +
				"  2) 在 /etc/sudoers.d/ 加 NOPASSWD 允许执行 dnf/apt-get\n" +
				"  3) 在服务器 root shell 复制下面命令手动执行后 ./restart.sh\n\n" +
				"探活: " + strings.Join(probe.Args, " ") + "\n返回: " + err.Error()
			d.mu.Unlock()
			return
		}
	}

	cmd := exec.CommandContext(ctx, "sh", "-c", installCmd)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Stdin = bytes.NewReader(nil)
	err := cmd.Run()

	d.mu.Lock()
	d.progress.Running = false
	d.progress.EndedAt = time.Now().Format(time.RFC3339)
	d.progress.Output = truncate(buf.String(), 8000)
	if err != nil {
		d.progress.Success = false
		hint := ""
		out := buf.String()
		switch {
		case strings.Contains(out, "terminal is required") || strings.Contains(out, "a password is required"):
			hint = "\n\n💡 sudo 需要密码但 server 跑在 non-interactive 上下文 — 请用 root 运行或配 NOPASSWD。"
		case strings.Contains(out, "Permission denied") || strings.Contains(out, "are you root"):
			hint = "\n\n💡 server 进程无 root 权限。"
		case strings.Contains(out, "No package") || strings.Contains(out, "Unable to locate package"):
			hint = "\n\n💡 包管理器找不到包,可能镜像源不全。请在服务器手动执行确认正确包名。"
		}
		d.progress.Error = err.Error() + hint
	} else {
		d.progress.Success = true
	}
	d.mu.Unlock()
}

func extractOSReleaseField(text, key string) string {
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, key+"=") {
			continue
		}
		v := strings.TrimPrefix(line, key+"=")
		v = strings.Trim(v, `"'`)
		return v
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("\n...(共 %d 字节,已截断)", len(s))
}
