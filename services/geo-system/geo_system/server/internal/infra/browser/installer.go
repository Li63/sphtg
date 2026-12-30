// installer.go 自动准备 chromium 二进制。
//
// 在国内环境下,go-rod 默认从 dl.google.com 下载会卡死;在墙外 NPM 镜像
// 偶尔也不稳。这里加一层"先探测网络再选源"的逻辑:
//
//  1. 优先使用环境变量 CHROMIUM_PATH(运维显式指定)
//  2. 否则使用 storage/chromium 下已缓存的二进制
//  3. 否则:
//     a. 探测 Google 是否可达(2s 超时)
//     b. 国内不通 → 用 HostNPM(npmmirror)
//     c. 通 → 用 HostGoogle
//     下载 + 解压 + 写到 storage/chromium
//
// 关键设计:
//   - 下载锁(LockPort)由 launcher.Browser 自己处理,多实例并发不会重复下载
//   - 整个过程都打日志(分块进度由 launcher.Logger 接管)
//   - 失败兜底:任一 host 不通就轮另一个;两个都失败才向上抛
package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/utils"
	"go.uber.org/zap"
)

// InstallOptions 安装选项。
type InstallOptions struct {
	// CacheDir chromium 二进制缓存目录(空 → storage/chromium)
	CacheDir string
	// ExplicitPath 如果非空,直接用它,不再下载(覆盖 env CHROMIUM_PATH)
	ExplicitPath string
	// Logger 安装日志(分块进度等)
	Logger *zap.Logger
	// DownloadTimeout 单次下载总超时(默认 5 分钟)
	DownloadTimeout time.Duration
}

// Installer 持有"已确定的 chromium 路径",可被多次问。
type Installer struct {
	opts InstallOptions

	mu      sync.Mutex
	binPath string // empty = 尚未 Resolve

	// 安装进度(给 UI 轮询用):空闲/探测/下载中/完成/失败
	stateMu   sync.RWMutex
	state     string // idle / probing / downloading / ready / failed
	stateMsg  string // 错误/提示
	source    string // 决定用的镜像:"google" / "npm" / "system"
	startedAt time.Time
}

// NewInstaller 构造,真正解析延迟到 Resolve() 第一次调用。
func NewInstaller(opts InstallOptions) *Installer {
	if opts.DownloadTimeout <= 0 {
		opts.DownloadTimeout = 5 * time.Minute
	}
	return &Installer{opts: opts, state: "idle"}
}

// Status 返回当前安装状态(给 admin UI 轮询用)。
//
// State 状态机:
//
//	idle         尚未跑过 Resolve
//	probing      正在探测 google / 系统 chrome
//	downloading  正在从镜像下载 chromium
//	ready        路径已确定可用
//	failed       上次 Resolve 失败,Message 含错误
type InstallStatus struct {
	State     string `json:"state"`
	Message   string `json:"message"`
	BinPath   string `json:"bin_path"`
	Source    string `json:"source"`     // google / npm / system / explicit
	StartedAt string `json:"started_at"` // RFC3339,空 = 还没开始
}

// Status 拿当前状态快照。
func (i *Installer) Status() InstallStatus {
	i.stateMu.RLock()
	defer i.stateMu.RUnlock()
	s := InstallStatus{
		State:   i.state,
		Message: i.stateMsg,
		BinPath: i.binPath,
		Source:  i.source,
	}
	if !i.startedAt.IsZero() {
		s.StartedAt = i.startedAt.Format(time.RFC3339)
	}
	return s
}

func (i *Installer) setState(state, msg, source string) {
	i.stateMu.Lock()
	defer i.stateMu.Unlock()
	i.state = state
	i.stateMsg = msg
	if source != "" {
		i.source = source
	}
	if state == "probing" || state == "downloading" {
		if i.startedAt.IsZero() {
			i.startedAt = time.Now()
		}
	} else {
		// 终态:reset startedAt 让 UI 显示完成时间
	}
}

// Resolve 确定 chromium 可执行文件路径。线程安全 + 幂等(同进程内只跑一次)。
//
// 解析顺序:
//
//  1. opts.ExplicitPath
//  2. env CHROMIUM_PATH
//  3. PATH 中的 chrome / chromium / chrome.exe / chromium.exe
//  4. 自动下载到 CacheDir(智能选 npmmirror / google)
func (i *Installer) Resolve(ctx context.Context) (string, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.binPath != "" {
		return i.binPath, nil
	}

	log := i.logger()

	i.setState("probing", "正在探测 chromium", "")

	// 1) ExplicitPath
	if p := strings.TrimSpace(i.opts.ExplicitPath); p != "" {
		if _, err := os.Stat(p); err == nil {
			log.Info("chromium resolved", zap.String("source", "explicit"), zap.String("path", p))
			i.binPath = p
			i.setState("ready", "", "explicit")
			return p, nil
		}
		log.Warn("explicit chromium path not exist, falling through", zap.String("path", p))
	}

	// 2) env CHROMIUM_PATH
	if p := strings.TrimSpace(os.Getenv("CHROMIUM_PATH")); p != "" {
		if _, err := os.Stat(p); err == nil {
			log.Info("chromium resolved", zap.String("source", "env"), zap.String("path", p))
			i.binPath = p
			i.setState("ready", "", "explicit")
			return p, nil
		}
		log.Warn("env CHROMIUM_PATH not exist, falling through", zap.String("path", p))
	}

	// 3) PATH 查找
	if p := lookPathChromium(); p != "" {
		log.Info("chromium resolved", zap.String("source", "system_path"), zap.String("path", p))
		i.binPath = p
		i.setState("ready", "", "system")
		return p, nil
	}

	// 4) 智能下载
	i.setState("downloading", "未找到系统 chromium,从镜像下载中(可能 2-5 分钟)", "")
	bin, err := i.downloadSmart(ctx, log)
	if err != nil {
		i.setState("failed", err.Error(), "")
		return "", fmt.Errorf("auto-install chromium: %w", err)
	}
	i.binPath = bin
	i.setState("ready", "", "downloaded")
	return bin, nil
}

// Reinstall 强制重新下载 chromium,即使已经存在缓存路径。
//
// admin 端"手动安装/重装"按钮调它。返回的 channel 异步推进度,
// 关闭表示完成(状态可通过 Status() 查终态)。
func (i *Installer) Reinstall(ctx context.Context) {
	go func() {
		i.mu.Lock()
		i.binPath = ""
		i.mu.Unlock()
		_, _ = i.Resolve(ctx)
	}()
}

// downloadSmart 探测网络后选源下载。
func (i *Installer) downloadSmart(ctx context.Context, log *zap.Logger) (string, error) {
	cacheDir := strings.TrimSpace(i.opts.CacheDir)
	if cacheDir == "" {
		cacheDir = "storage/chromium"
	}
	abs, err := filepath.Abs(cacheDir)
	if err != nil {
		return "", fmt.Errorf("abs cache dir: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", fmt.Errorf("mkdir cache dir: %w", err)
	}

	// 网络探测 + host 顺序
	googleOK := probeReachable("dl.google.com:443", 2*time.Second)
	var hosts []launcher.Host
	if googleOK {
		log.Info("network probe: google reachable, prefer official mirror")
		hosts = []launcher.Host{launcher.HostGoogle, launcher.HostNPM}
	} else {
		log.Info("network probe: google unreachable, prefer npmmirror")
		hosts = []launcher.Host{launcher.HostNPM, launcher.HostGoogle}
	}

	dlCtx, cancel := context.WithTimeout(ctx, i.opts.DownloadTimeout)
	defer cancel()

	b := launcher.NewBrowser()
	b.RootDir = abs
	b.Context = dlCtx
	b.Hosts = hosts
	b.Logger = newRodLogger(log)
	// HTTPClient 短超时,失败快速 fallthrough 到下一个 host
	b.HTTPClient = &http.Client{Timeout: 90 * time.Second}

	// launcher 自己迭代 Hosts,只要有一个能下完就返回路径
	bin, err := b.Get()
	if err != nil {
		return "", fmt.Errorf("download chromium (hosts=%v): %w", hostsLabel(hosts), err)
	}
	if _, statErr := os.Stat(bin); statErr != nil {
		return "", fmt.Errorf("downloaded but bin missing: %s: %w", bin, statErr)
	}
	log.Info("chromium downloaded", zap.String("path", bin), zap.String("cache_dir", abs))
	return bin, nil
}

// BinPath 已解析的路径(Resolve 必须先成功调过)。
func (i *Installer) BinPath() string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.binPath
}

func (i *Installer) logger() *zap.Logger {
	if i.opts.Logger != nil {
		return i.opts.Logger
	}
	return zap.NewNop()
}

// probeReachable 探测 host:port 是否可在 timeout 内 TCP 握手成功。
func probeReachable(addr string, timeout time.Duration) bool {
	d := net.Dialer{Timeout: timeout}
	conn, err := d.Dial("tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// lookPathChromium 在 PATH / 常见安装位置找 chrome / chromium。
//
// Windows 上单纯 exec.LookPath("chrome") 不会去翻 Program Files;
// 这里加几条常见路径兜底,确保运维"装了 Chrome 但没加 PATH"也能跑。
func lookPathChromium() string {
	candidates := []string{
		"chromium", "chrome",
		"google-chrome", "google-chrome-stable",
		"chromium-browser",
	}
	for _, name := range candidates {
		if p, err := lookPath(name); err == nil && p != "" {
			return p
		}
	}
	// Windows 常见位置
	winPaths := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files\Chromium\Application\chrome.exe`,
		os.ExpandEnv(`${LOCALAPPDATA}\Google\Chrome\Application\chrome.exe`),
	}
	for _, p := range winPaths {
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	// Linux / macOS 常见位置
	unixPaths := []string{
		"/usr/bin/chromium",
		"/usr/bin/chromium-browser",
		"/usr/bin/google-chrome",
		"/usr/bin/google-chrome-stable",
		"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
		"/Applications/Chromium.app/Contents/MacOS/Chromium",
	}
	for _, p := range unixPaths {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// lookPath 不直接用 exec.LookPath:它在 windows 下会查 cwd,引入歧义。
// 这里用 PATH 环境变量手工扫,跨平台行为统一。
func lookPath(name string) (string, error) {
	pathEnv := os.Getenv("PATH")
	if pathEnv == "" {
		return "", errors.New("PATH empty")
	}
	sep := ":"
	if isWindows() {
		sep = ";"
	}
	exts := []string{""}
	if isWindows() {
		exts = []string{".exe", ".cmd", ""}
	}
	for dir := range strings.SplitSeq(pathEnv, sep) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			p := filepath.Join(dir, name+ext)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p, nil
			}
		}
	}
	return "", errors.New("not found")
}

func isWindows() bool { return os.PathSeparator == '\\' }

func hostsLabel(hs []launcher.Host) []string {
	out := make([]string, 0, len(hs))
	for _, h := range hs {
		// Host 是个 func 类型,无法直接拿名字;按 launcher 内置 fn 指针对比
		switch fmt.Sprintf("%p", h) {
		case fmt.Sprintf("%p", launcher.HostGoogle):
			out = append(out, "google")
		case fmt.Sprintf("%p", launcher.HostNPM):
			out = append(out, "npm")
		default:
			out = append(out, "custom")
		}
	}
	return out
}

// newRodLogger 把 rod 的 Logger 接到 zap,使下载进度能落到主日志体系。
//
// rod 的日志接口非常松散(只要求 Println),这里实现一个最薄的转发。
func newRodLogger(z *zap.Logger) utils.Logger {
	return rodZapLogger{z: z}
}

type rodZapLogger struct{ z *zap.Logger }

func (l rodZapLogger) Println(args ...any) {
	if l.z == nil {
		return
	}
	l.z.Info("rod: " + strings.TrimRight(fmt.Sprintln(args...), "\n"))
}
