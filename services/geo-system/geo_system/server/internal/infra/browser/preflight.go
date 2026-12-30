// preflight.go chromium 运行依赖检测 + 自动安装。
//
// 痛点:Linux 服务器装好 chromium 二进制后,运行时还需要一堆 .so 系统库
// (libgbm / libnss / libxkbcommon / libasound / libatk / ...) 。
// 缺一个就启动失败 + 用户看到的错误只是"libgbm.so.1: cannot open shared object file"。
//
// 这里做三件事:
//  1. PreflightCheck:用 `ldd <chrome>` 列出 "not found" 的库
//  2. DetectDistro:读 /etc/os-release 判系统类型 + 选包管理器
//  3. InstallMissingDeps:把缺失库名映射成包名,exec 包管理器安装
//
// 自动安装的前提:server 进程是 root,或有 NOPASSWD sudo,或装在容器/k8s 里
// (其 entrypoint 已经是 root)。失败时给出"复制到 shell 执行"的精确命令,
// 至少不让运维一头雾水。
//
// 仅 Linux 有意义。Windows / macOS 上 chromium 不需要额外系统库,Preflight 直接返回空。
package browser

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

// MissingLib 一条缺失库 + 它属于哪些发行版的哪些包。
type MissingLib struct {
	// SoName 形如 "libgbm.so.1" / "libnss3.so"
	SoName string `json:"so_name"`
	// AptPackage Ubuntu/Debian 上对应的 apt 包名
	AptPackage string `json:"apt_package,omitempty"`
	// YumPackage CentOS/RHEL/Alibaba 上对应的 yum 包名
	YumPackage string `json:"yum_package,omitempty"`
	// ApkPackage Alpine 上对应的 apk 包名
	ApkPackage string `json:"apk_package,omitempty"`
}

// libToPackages chromium 常见缺失 .so → 各发行版包名的映射。
//
// 来源:实测 + chromium-headless-runtime 的官方依赖清单。可逐步补充。
var libToPackages = []MissingLib{
	// gbm — 离屏渲染必需(headless 也要)
	{SoName: "libgbm.so.1", AptPackage: "libgbm1", YumPackage: "mesa-libgbm", ApkPackage: "mesa-gbm"},
	// nss / nspr — TLS / 加密
	{SoName: "libnss3.so", AptPackage: "libnss3", YumPackage: "nss", ApkPackage: "nss"},
	{SoName: "libnssutil3.so", AptPackage: "libnss3", YumPackage: "nss", ApkPackage: "nss"},
	{SoName: "libsmime3.so", AptPackage: "libnss3", YumPackage: "nss", ApkPackage: "nss"},
	{SoName: "libnspr4.so", AptPackage: "libnspr4", YumPackage: "nspr", ApkPackage: "nspr"},
	// xkbcommon / xshmfence / xcomposite / xdamage / xfixes / xrandr / xtst
	{SoName: "libxkbcommon.so.0", AptPackage: "libxkbcommon0", YumPackage: "libxkbcommon", ApkPackage: "libxkbcommon"},
	{SoName: "libxshmfence.so.1", AptPackage: "libxshmfence1", YumPackage: "libXScrnSaver", ApkPackage: ""},
	{SoName: "libXcomposite.so.1", AptPackage: "libxcomposite1", YumPackage: "libXcomposite", ApkPackage: "libxcomposite"},
	{SoName: "libXdamage.so.1", AptPackage: "libxdamage1", YumPackage: "libXdamage", ApkPackage: "libxdamage"},
	{SoName: "libXfixes.so.3", AptPackage: "libxfixes3", YumPackage: "libXfixes", ApkPackage: "libxfixes"},
	{SoName: "libXrandr.so.2", AptPackage: "libxrandr2", YumPackage: "libXrandr", ApkPackage: "libxrandr"},
	{SoName: "libXtst.so.6", AptPackage: "libxtst6", YumPackage: "libXtst", ApkPackage: "libxtst"},
	{SoName: "libXi.so.6", AptPackage: "libxi6", YumPackage: "libXi", ApkPackage: "libxi"},
	{SoName: "libXcursor.so.1", AptPackage: "libxcursor1", YumPackage: "libXcursor", ApkPackage: "libxcursor"},
	// alsa / cups
	{SoName: "libasound.so.2", AptPackage: "libasound2", YumPackage: "alsa-lib", ApkPackage: "alsa-lib"},
	{SoName: "libcups.so.2", AptPackage: "libcups2", YumPackage: "cups-libs", ApkPackage: "cups-libs"},
	{SoName: "libdrm.so.2", AptPackage: "libdrm2", YumPackage: "libdrm", ApkPackage: "libdrm"},
	// atk / cairo / pango / gtk / fontconfig
	{SoName: "libatk-1.0.so.0", AptPackage: "libatk1.0-0", YumPackage: "atk", ApkPackage: "atk"},
	{SoName: "libatk-bridge-2.0.so.0", AptPackage: "libatk-bridge2.0-0", YumPackage: "at-spi2-atk", ApkPackage: "at-spi2-atk"},
	{SoName: "libcairo.so.2", AptPackage: "libcairo2", YumPackage: "cairo", ApkPackage: "cairo"},
	{SoName: "libpango-1.0.so.0", AptPackage: "libpango-1.0-0", YumPackage: "pango", ApkPackage: "pango"},
	{SoName: "libpangocairo-1.0.so.0", AptPackage: "libpangocairo-1.0-0", YumPackage: "pango", ApkPackage: "pango"},
	{SoName: "libgtk-3.so.0", AptPackage: "libgtk-3-0", YumPackage: "gtk3", ApkPackage: "gtk+3.0"},
	{SoName: "libfontconfig.so.1", AptPackage: "libfontconfig1", YumPackage: "fontconfig", ApkPackage: "fontconfig"},
	{SoName: "libfreetype.so.6", AptPackage: "libfreetype6", YumPackage: "freetype", ApkPackage: "freetype"},
}

// cjkFontPackage 中文字体缺失时使用的"虚拟 missing"项。
//
// rod 下载的 chromium 是绿色版二进制,不带任何字体文件;Linux 服务器默认只有
// DejaVu/Liberation 等拉丁字体,chromium 渲染中文 fallback 失败 → 全是豆腐块▢▢▢。
// 截图给客户看完全没用,且 stealth 检测可能会发现"无中文字体的 headless"。
//
// SoName 用占位 "fonts:cjk"(不是真 .so),给前端展示用。检测路径不是 ldd 而是 fc-list,
// 见 checkCJKFonts。安装命令复用现有 buildInstallCmd 管道,跟 .so 缺失合并到一条
// install -y。包名选最通用版本:
//   - Ubuntu/Debian: fonts-noto-cjk(Ubuntu 16.04+, Debian 9+ 都有)
//   - CentOS/RHEL/阿里云Linux: google-noto-cjk-fonts(老 meta 包名,大多数发行版做了 provides 别名)
//   - Alpine: font-noto-cjk
var cjkFontPackage = MissingLib{
	SoName:     "中文字体 (CJK)",
	AptPackage: "fonts-noto-cjk",
	YumPackage: "google-noto-cjk-fonts",
	ApkPackage: "font-noto-cjk",
}

// aptT64Candidates chromium 运行库里被 Debian/Ubuntu「64 位 time_t 过渡」改名的包。
//
// Ubuntu 24.04 "noble"+ / Debian 13 "trixie"+ 把这些运行库从 <pkg> 改名成 <pkg>t64,
// 旧名退化成虚拟包。其中 libasound2 由 *多个* 包共同 provide(libasound2t64 与
// liboss4-salsa-asound2),`apt-get install libasound2` 会直接中止并报
// "Package 'libasound2' has no installation candidate" —— apt 拒绝替你在多个
// provider 里猜一个。其余几个(libcups2/libatk*/libgtk-3-0)apt 会自动换名成 t64
// 但仍属虚拟,显式点名更稳。
//
// 老系统(22.04/20.04、Debian 11/12)上 t64 包不存在,旧名才是对的。同一条命令
// 两种系统都可能跑,无法在 Go 侧写死,故交给生成的 shell 在 `apt-get update`
// 之后运行时解析(见 buildAptInstall 的 t() 函数)。
var aptT64Candidates = map[string]bool{
	"libasound2":         true,
	"libcups2":           true,
	"libatk1.0-0":        true,
	"libatk-bridge2.0-0": true,
	"libgtk-3-0":         true,
}

// checkCJKFonts 检测系统是否有中文字体。
//
// 通过 fc-list :lang=zh 列举所有支持中文的字体。fontconfig 看到的字体跟 chromium
// 看到的一致,所以这个检测可代表 chromium 实际能用的字体。fc-list 不存在/超时
// 一律视作"缺字体",触发安装(noto-cjk 包同时会带 fontconfig 依赖)。
func checkCJKFonts() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "fc-list", ":lang=zh")
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if err := cmd.Run(); err != nil {
		return false
	}
	return strings.TrimSpace(buf.String()) != ""
}

// Distro 当前系统的发行版信息。
type Distro struct {
	// ID:ubuntu / debian / centos / rhel / alibabaos / alpine / macos / windows / unknown
	ID string `json:"id"`
	// PackageManager:apt / yum / dnf / apk / brew / "" (无法自动安装)
	PackageManager string `json:"package_manager"`
	// PrettyName:从 /etc/os-release 拿,如 "Ubuntu 22.04.3 LTS"
	PrettyName string `json:"pretty_name"`
	// NeedsSudo:server 进程不是 root → exec 需要 sudo 前缀
	NeedsSudo bool `json:"needs_sudo"`
}

// PreflightResult 检测结果。
type PreflightResult struct {
	OK         bool         `json:"ok"`                  // 是否所有依赖都满足
	Distro     Distro       `json:"distro"`              // 系统信息
	Missing    []MissingLib `json:"missing"`             // 缺失库(及对应包)
	InstallCmd string       `json:"install_cmd"`         // 给运维复制到 shell 跑的命令
	CanAutoFix bool         `json:"can_auto_fix"`        // 是否能自动安装(有包管理器 + 有root/sudo)
	CheckedAt  string       `json:"checked_at"`          // RFC3339 时间
	LdOutput   string       `json:"ld_output,omitempty"` // 完整 ldd 输出(诊断用,前端折叠)
}

// PreflightCheck chromium 启动前的依赖检测。Windows/macOS 直接返回 OK。
func PreflightCheck(binPath string) PreflightResult {
	res := PreflightResult{
		Missing:   []MissingLib{},
		CheckedAt: time.Now().Format(time.RFC3339),
		Distro:    DetectDistro(),
	}
	// 非 Linux 不做检测,直接 OK(macOS / Windows 上 chromium 自带依赖)
	if runtime.GOOS != "linux" {
		res.OK = true
		return res
	}
	if binPath == "" {
		res.OK = true
		res.LdOutput = "(chromium 路径未确定,跳过检测)"
		return res
	}
	if _, err := os.Stat(binPath); err != nil {
		res.OK = true
		res.LdOutput = "(chromium 二进制不存在,跳过检测)"
		return res
	}

	// 跑 ldd
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ldd", binPath)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run() // ldd 即使 not found 也返回 0
	out := stdout.String() + stderr.String()
	res.LdOutput = out

	// 解析 not found 行,形如:
	//   libgbm.so.1 => not found
	missingMap := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.Contains(line, "not found") {
			continue
		}
		// 取 => 之前的库名(可能带 .X.Y 版本后缀)
		soName := strings.TrimSpace(strings.SplitN(line, "=>", 2)[0])
		if soName != "" {
			missingMap[soName] = true
		}
	}
	for so := range missingMap {
		// 已知库优先用映射;未知库填空包名
		pkg := lookupPackage(so)
		if pkg != nil {
			res.Missing = append(res.Missing, *pkg)
		} else {
			res.Missing = append(res.Missing, MissingLib{SoName: so})
		}
	}

	// CJK 字体检测:chromium 绿色版二进制不带字体,Linux 默认只有拉丁字体,
	// 渲染中文会全是豆腐块▢▢▢。fc-list :lang=zh 看不到任何字体 → 视为缺失,
	// 当虚拟 missing 项加进 res.Missing 复用自动安装管道。
	if !checkCJKFonts() {
		res.Missing = append(res.Missing, cjkFontPackage)
	}

	// 排序使结果稳定
	sort.Slice(res.Missing, func(i, j int) bool { return res.Missing[i].SoName < res.Missing[j].SoName })

	res.OK = len(res.Missing) == 0
	if !res.OK {
		res.InstallCmd = buildInstallCmd(res.Missing, res.Distro)
		res.CanAutoFix = res.Distro.PackageManager != "" && res.InstallCmd != ""
	}
	return res
}

// DetectDistro 解析 /etc/os-release + 探测包管理器 + 当前是否 root。
func DetectDistro() Distro {
	d := Distro{ID: "unknown", PackageManager: "", PrettyName: ""}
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
	// Linux:读 /etc/os-release
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		text := string(b)
		d.ID = strings.ToLower(extractOSReleaseField(text, "ID"))
		d.PrettyName = extractOSReleaseField(text, "PRETTY_NAME")
		// ID_LIKE 兜底,例如 "rhel fedora" 也走 yum/dnf
		if d.ID == "" {
			d.ID = strings.ToLower(extractOSReleaseField(text, "ID_LIKE"))
		}
	}

	// 包管理器探测:apt → debian/ubuntu;dnf → fedora/RHEL8+;yum → CentOS7;apk → Alpine
	if _, err := exec.LookPath("apt-get"); err == nil {
		d.PackageManager = "apt"
	} else if _, err := exec.LookPath("dnf"); err == nil {
		d.PackageManager = "dnf"
	} else if _, err := exec.LookPath("yum"); err == nil {
		d.PackageManager = "yum"
	} else if _, err := exec.LookPath("apk"); err == nil {
		d.PackageManager = "apk"
	}

	// 是否 root
	d.NeedsSudo = os.Geteuid() != 0
	return d
}

// lookupPackage 按 SoName 查包映射。
func lookupPackage(so string) *MissingLib {
	for _, m := range libToPackages {
		if m.SoName == so {
			pkg := m
			return &pkg
		}
	}
	return nil
}

// buildInstallCmd 拼一行能直接复制到 shell 的安装命令。
//
// 多个包合并到同一条命令(批量安装),效率高且事务性强。
// 装了字体包时额外 append fc-cache -fv 刷字体缓存(防 chromium 仍看不到新字体)。
func buildInstallCmd(missing []MissingLib, d Distro) string {
	pkgs := map[string]bool{}
	hasFontPkg := false
	for _, m := range missing {
		if m.SoName == cjkFontPackage.SoName {
			hasFontPkg = true
		}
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
	pkgsStr := strings.Join(list, " ")

	prefix := ""
	if d.NeedsSudo {
		prefix = "sudo "
	}
	var base string
	switch d.PackageManager {
	case "apt":
		base = buildAptInstall(prefix, list)
	case "yum":
		base = prefix + "yum install -y " + pkgsStr
	case "dnf":
		base = prefix + "dnf install -y " + pkgsStr
	case "apk":
		base = prefix + "apk add --no-cache " + pkgsStr
	default:
		return ""
	}
	// 装了字体包 → 刷 fontconfig 缓存。fc-cache 用子 shell `( ... || true )` 包起来,
	// `|| true` 只作用于 fc-cache,不影响前面的 install 退出码。否则
	// `A && B || true` 在 shell 里解析成 `(A && B) || true`,A 失败 → || true 兜底
	// → 整条命令退出码 0 → server 误判"成功",前端展示绿色✅但包根本没装。
	// chromium 现有进程在新字体生效前可能仍看到豆腐块,需要重启 geo-server。
	if hasFontPkg {
		base += " && ( " + prefix + "fc-cache -fv 2>&1 || true )"
	}
	return base
}

// buildAptInstall 拼 apt 安装命令,并对 time_t(t64)过渡受影响的包做运行时解析。
//
// 见 aptT64Candidates:Ubuntu 24.04+/Debian 13+ 把若干运行库改名 <pkg>→<pkg>t64,
// 旧名变虚拟包(libasound2 还是多 provider 虚拟包,直装必报 "no installation
// candidate")。老系统又没有 t64 包。同一条命令两种系统都可能执行,所以不在 Go
// 侧写死,而是在 shell 里运行时解析:
//
//	t(){ apt-cache show "${1}t64" ... && echo "${1}t64" || echo "$1"; }
//
// t() 探测 <pkg>t64 是否存在,在则用之、否则回退旧名。apt-cache 只读、无需 sudo;
// 关键是 $(t ...) 在 `apt-get update` 之后才求值(&& 串联使其在 update 成功后才
// 展开),因此即便是「从未 apt-get update 过」的新机,解析时包列表也已经刷新过,
// 不会误判 t64 包不存在。受影响的包之外一律原样直出,保持命令尽量短。
func buildAptInstall(prefix string, list []string) string {
	tokens := make([]string, 0, len(list))
	usesT64 := false
	for _, p := range list {
		if aptT64Candidates[p] {
			tokens = append(tokens, "$(t "+p+")")
			usesT64 = true
		} else {
			tokens = append(tokens, p)
		}
	}
	cmd := prefix + "apt-get update && " + prefix + "apt-get install -y " + strings.Join(tokens, " ")
	if usesT64 {
		cmd = `t(){ apt-cache show "${1}t64" >/dev/null 2>&1 && echo "${1}t64" || echo "$1"; }; ` + cmd
	}
	return cmd
}

// InstallProgress 安装过程的实时状态。前端轮询用。
type InstallProgress struct {
	Running   bool   `json:"running"`
	Success   bool   `json:"success"`
	StartedAt string `json:"started_at,omitempty"`
	EndedAt   string `json:"ended_at,omitempty"`
	Command   string `json:"command,omitempty"`
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
}

// DepInstaller 串行的依赖安装器(同一时刻只允许一次进行中)。
type DepInstaller struct {
	mu       sync.Mutex
	progress InstallProgress
}

// NewDepInstaller 构造。
func NewDepInstaller() *DepInstaller { return &DepInstaller{} }

// Progress 当前进度快照。
func (d *DepInstaller) Progress() InstallProgress {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.progress
}

// Install 尝试自动安装。后台执行,立即返回。
//
// preflight:必须先 PreflightCheck 拿到 result,这里直接复用它的 InstallCmd。
// 流程:
//  1. 标 running=true + startedAt
//  2. 后台 goroutine 执行 sh -c <install_cmd>(超时 10min)
//  3. 收集 stdout+stderr 写入 progress.Output
//  4. 标 success / error
func (d *DepInstaller) Install(preflight PreflightResult) error {
	d.mu.Lock()
	if d.progress.Running {
		d.mu.Unlock()
		return errors.New("依赖安装正在进行中,请等待完成")
	}
	if preflight.InstallCmd == "" {
		d.mu.Unlock()
		return errors.New("当前系统不支持自动安装(没识别到包管理器),请按 install_cmd 字段手动执行")
	}
	d.progress = InstallProgress{
		Running:   true,
		StartedAt: time.Now().Format(time.RFC3339),
		Command:   preflight.InstallCmd,
	}
	d.mu.Unlock()

	go d.runInBackground(preflight.InstallCmd)
	return nil
}

func (d *DepInstaller) runInBackground(installCmd string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	// 命令含 sudo + server 非 root → 先用 `sudo -n true` 探活。
	// `-n` 是 non-interactive 模式:无密码可立即跑 → 退出 0;否则不阻塞等密码,
	// 立刻退出非 0。这样避免实际 dnf/apt-get 跑半天再因密码缺失失败,
	// 也避免之前 `sudo: a terminal is required` 错误被 `|| true` 吞掉的坑。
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
				"  1) 用 root 用户运行 geo-server(最简单)\n" +
				"  2) 在 /etc/sudoers.d/ 加一行,允许 geo-server 用户免密执行 dnf/apt/fc-cache,例如:\n" +
				"     <geo-server-user> ALL=(ALL) NOPASSWD: /usr/bin/dnf, /usr/bin/apt-get, /usr/bin/fc-cache\n" +
				"  3) 直接在服务器 root shell 复制下面命令手动执行,然后 ./restart.sh\n\n" +
				"探活命令: " + strings.Join(probe.Args, " ") + "\n返回: " + err.Error()
			d.mu.Unlock()
			return
		}
	}

	// 用 sh -c 执行整条命令(支持 && 串联 apt-get update && install)
	cmd := exec.CommandContext(ctx, "sh", "-c", installCmd)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Stdin = bytes.NewReader(nil) // 确保 dnf/sudo 不会等 stdin 阻塞
	err := cmd.Run()

	d.mu.Lock()
	d.progress.Running = false
	d.progress.EndedAt = time.Now().Format(time.RFC3339)
	d.progress.Output = truncate(buf.String(), 8000)
	if err != nil {
		d.progress.Success = false
		hint := ""
		out := buf.String()
		// 各种"需要密码 / 没权限"的失败模式都识别一下,给运维明确指引
		switch {
		case strings.Contains(out, "terminal is required") ||
			strings.Contains(out, "a password is required"):
			hint = "\n\n💡 sudo 需要密码但 server 跑在 non-interactive 上下文 — 请用 root 运行 geo-server,或配 NOPASSWD sudo,或在服务器 root shell 手动执行上面的命令。"
		case strings.Contains(out, "Permission denied") || strings.Contains(out, "are you root"):
			hint = "\n\n💡 server 进程没有 root 权限。请用 root 用户或配置 NOPASSWD sudo 后重试。"
		case strings.Contains(out, "No package") || strings.Contains(out, "Unable to locate package"):
			hint = "\n\n💡 包管理器找不到包,可能镜像源未启用 epel/EPEL 等扩展仓库,或包名在本发行版叫别的名字。请尝试在服务器手动执行,从错误信息找到正确包名(常见替代:wqy-microhei-fonts / wqy-zenhei-fonts)。"
		}
		d.progress.Error = err.Error() + hint
	} else {
		d.progress.Success = true
		// 安装命令里包含 fc-cache 说明装了字体包。chromium 现有进程的 fontconfig
		// 状态在启动时就锁定了,新字体要等进程重启才能被它看到。提示运维主动重启
		// geo-server,否则截图仍然是豆腐块,容易误判"装了但没生效"。
		if strings.Contains(d.progress.Command, "fc-cache") {
			d.progress.Output += "\n\n✅ 字体包已安装。但 chromium 现有进程缓存了 fontconfig 状态,新字体需要重启 geo-server 才能被识别。请执行: ./restart.sh"
		}
	}
	d.mu.Unlock()
}

// extractOSReleaseField 解析 /etc/os-release 的字段(KEY="value" 或 KEY=value)。
func extractOSReleaseField(text, key string) string {
	for _, line := range strings.Split(text, "\n") {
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

// truncate 截断长输出,防 JSON 字段过大撑爆前端。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + fmt.Sprintf("\n...(共 %d 字节,已截断)", len(s))
}
