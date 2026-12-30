// installer.go EmbedderInstaller 状态机 + 智能安装。
//
// 完全仿 infra/browser/installer.go:
//
//	idle      尚未跑过 Resolve
//	probing   正在探测已下载文件 / 网络可达性
//	downloading  正在从镜像下载 onnxruntime / 模型
//	ready     资产齐全,Backend 已构造好,可以 Embed
//	failed    Resolve 失败,详见 Message
//
// 失败不会向上抛终止 server:NewApp 用 go Resolve() 异步预热,失败时
// embedding.Service 会回退到 LLM provider(若配置了)或返回 ErrNoLocalModel。
//
// admin 端 "立即安装" / "重新安装" 调 Reinstall 强制重新尝试。
package embedder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/zap"
)

// InstallOptions Installer 配置。
type InstallOptions struct {
	// BaseDir 安装根目录,默认 storage/embed。
	// 下面会有 models/ + runtime/ 两个子目录。
	BaseDir string

	// Logger 安装日志(可空,nop logger 兜底)
	Logger *zap.Logger

	// DownloadTimeout 单次资产下载总超时(默认 10 分钟,允许慢网络下中文模型 ~100MB)
	DownloadTimeout time.Duration
}

// InstallStatus 给 UI 轮询的状态快照。
type InstallStatus struct {
	State       string `json:"state"`             // idle / probing / downloading / ready / failed
	Message     string `json:"message,omitempty"` // 错误 / 提示
	ModelID     string `json:"model_id"`          // ModelName
	ModelDim    int    `json:"model_dim"`         // ModelDim
	ModelDir    string `json:"model_dir,omitempty"`
	RuntimePath string `json:"runtime_path,omitempty"`
	Source      string `json:"source,omitempty"` // 实际命中的镜像 Label
	StartedAt   string `json:"started_at,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`

	// Progress 当前活跃资产的下载进度(可空)
	Progress *AssetProgress `json:"progress,omitempty"`

	// SupportedPlatform 当前 GOOS/GOARCH 是否在我们的支持列表里
	SupportedPlatform bool   `json:"supported_platform"`
	Platform          string `json:"platform"` // "linux/amd64" 等
}

// AssetProgress 单个 asset 的字节级进度。
type AssetProgress struct {
	AssetID   string `json:"asset_id"`   // "model" / "runtime"
	AssetName string `json:"asset_name"` // 展示名
	Source    string `json:"source"`     // 当前命中 source
	Received  int64  `json:"received"`   // 已下载字节
	Total     int64  `json:"total"`      // 总字节(-1 = 未知)
	Percent   int    `json:"percent"`    // 0~100,total 未知时为 0
}

// Installer 持有"已确定的模型/runtime 路径"+ Backend 实例。
//
// 多次问、并发问、Reinstall 都通过这个对象,内部用 mu 保护。
//
// 并发模型:
//   - 同时只能有 1 个 resolve goroutine 在跑
//   - Reinstall 会先 cancel 旧 goroutine 的 ctx + wait 它退出,然后才启新的
//   - Resolve 是幂等的:resolveLaunched=true 后再次调直接返回
type Installer struct {
	opts InstallOptions

	// mu 保护下面所有字段
	mu sync.RWMutex

	state     string
	stateMsg  string
	source    string
	startedAt time.Time
	updatedAt time.Time

	modelDir    string
	runtimePath string
	backend     Backend

	// 当前活跃 asset 的进度(原子读写,UI 轮询不阻塞下载)
	curProgress atomic.Pointer[AssetProgress]

	// resolveLaunched 标记是否已经启动过 resolve goroutine。
	// 第一次 Resolve 后置 true,Reinstall 会先 cancel + 等旧 goroutine 退出再重置。
	resolveLaunched bool
	// resolveCancel 用于 Reinstall 取消当前 resolve goroutine。
	resolveCancel context.CancelFunc
	// resolveDone 当前 resolve goroutine 退出时关闭,Reinstall 用它等回收。
	resolveDone chan struct{}
}

// NewInstaller 构造。
func NewInstaller(opts InstallOptions) *Installer {
	if opts.DownloadTimeout <= 0 {
		opts.DownloadTimeout = 10 * time.Minute
	}
	if opts.BaseDir == "" {
		opts.BaseDir = "storage/embed"
	}
	abs, err := filepath.Abs(opts.BaseDir)
	if err == nil {
		opts.BaseDir = abs
	}
	return &Installer{
		opts:  opts,
		state: "idle",
	}
}

// Status 返回当前状态快照,UI 3s 轮询用。
func (i *Installer) Status() InstallStatus {
	i.mu.RLock()
	defer i.mu.RUnlock()
	s := InstallStatus{
		State:       i.state,
		Message:     i.stateMsg,
		ModelID:     ModelName,
		ModelDim:    ModelDim,
		ModelDir:    i.modelDir,
		RuntimePath: i.runtimePath,
		Source:      i.source,
		Platform:    fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
	}
	_, supported := runtimeArchiveName()
	s.SupportedPlatform = supported
	if !i.startedAt.IsZero() {
		s.StartedAt = i.startedAt.Format(time.RFC3339)
	}
	if !i.updatedAt.IsZero() {
		s.UpdatedAt = i.updatedAt.Format(time.RFC3339)
	}
	if p := i.curProgress.Load(); p != nil {
		// 拷贝出去,避免外部修改影响内部
		cp := *p
		s.Progress = &cp
	}
	return s
}

// Backend 返回已就绪的 Backend(state=ready)或 nil。
//
// 调用方应先 Status().State == "ready" 再调,否则得到 nil 时按"模型未就绪"处理。
func (i *Installer) Backend() Backend {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.backend
}

// Ready 是否已就绪。语义糖。
func (i *Installer) Ready() bool {
	return i.Backend() != nil
}

// WriteModelTarGz 把已就绪的模型目录打成 tar.gz 写入 w(顶层目录名 = ModelName,
// 与下载侧 extractAsset 的解压预期一致)。供中心在 node 模式下经联邦端点把模型字节流式下发给节点。
//
// 未就绪(模型目录未确定 / backend 未构造)时返回 error 且不写入任何字节——
// 调用方据此在尚未提交响应体时回 409,节点会回落到其它下载源。
func (i *Installer) WriteModelTarGz(w io.Writer) error {
	i.mu.RLock()
	dir := i.modelDir
	ready := i.backend != nil
	i.mu.RUnlock()
	if !ready || dir == "" {
		return errors.New("embedder: 模型尚未就绪")
	}
	if !dirExists(dir) {
		return fmt.Errorf("embedder: 模型目录不存在: %s", dir)
	}
	return writeDirTarGz(dir, ModelName, w)
}

// Resolve 异步触发完整安装流程(幂等)。
//
// 注意:ctx 仅用于派生 resolve goroutine 的取消信号。如果调用方传一个
// 短生命周期 ctx(如 HTTP request ctx),resolve 会在 HTTP 返回后立刻被
// cancel — 因此 admin endpoint 必须传 context.Background。
//
// 多次并发调用第二次起会立即返回(resolveLaunched 标记)。
func (i *Installer) Resolve(ctx context.Context) {
	i.mu.Lock()
	if i.resolveLaunched {
		i.mu.Unlock()
		return
	}
	i.startResolveLocked(ctx)
	i.mu.Unlock()
}

// Reinstall 强制重新跑安装。
//
// 行为:
//  1. cancel 当前(若有)resolve goroutine 的 ctx
//  2. 等旧 goroutine 完全退出(通过 resolveDone channel)— 避免新旧并发写 state
//  3. 关掉旧 Backend 释放 onnxruntime session
//  4. 重置 state,启新 goroutine
//
// 整个 Reinstall 本身会在自己的 goroutine 跑,handler 立即返回。
// 不删除已下载的文件 — 用户期望"立即安装"是"再试一次",不是"清空重来"。
//
// 调用方应传 context.Background,理由同 Resolve。
func (i *Installer) Reinstall(ctx context.Context) {
	go func() {
		i.mu.Lock()
		oldCancel := i.resolveCancel
		oldDone := i.resolveDone
		i.mu.Unlock()

		// 取消旧 goroutine 并等它退出,确保不会有两个 resolve 同时写 state。
		if oldCancel != nil {
			oldCancel()
		}
		if oldDone != nil {
			<-oldDone
		}

		i.mu.Lock()
		if i.backend != nil {
			_ = i.backend.Close()
			i.backend = nil
		}
		i.state = "idle"
		i.stateMsg = ""
		i.modelDir = ""
		i.runtimePath = ""
		i.source = ""
		i.startedAt = time.Time{}
		i.resolveLaunched = false
		i.startResolveLocked(ctx)
		i.mu.Unlock()
	}()
}

// startResolveLocked 在持有 mu 时调用:建立 cancel+done,启 resolve goroutine。
// 必须配对设置 resolveLaunched=true,Backend 仍在 nil 状态。
func (i *Installer) startResolveLocked(parent context.Context) {
	rctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	i.resolveCancel = cancel
	i.resolveDone = done
	i.resolveLaunched = true
	go func() {
		defer close(done)
		// panic recover:fastembed/onnxruntime 加载失败可能 panic,
		// 不能让它干掉整个 server,记录到 state 即可。
		defer func() {
			if r := recover(); r != nil {
				i.setFailed(fmt.Errorf("resolve panic: %v", r))
			}
		}()
		i.resolve(rctx)
	}()
}

// resolve 真正干活的内部方法。永远在自己的 goroutine 里跑。
//
// 流程:
//  1. 平台支持性检查
//  2. 探测已下载文件是否完整
//  3. 缺哪个下载哪个(onnxruntime 先,模型后 — 反正下完都要)
//  4. 用 NewBackend(BackendOptions) 构造 Backend
//  5. 标 ready
func (i *Installer) resolve(ctx context.Context) {
	log := i.logger()
	i.setState("probing", "正在检测已安装资产", "")

	_, supported := runtimeArchiveName()
	if !supported {
		i.setFailed(fmt.Errorf("当前平台 %s/%s 暂不支持自动下载 onnxruntime,请设 GEO_ONNXRUNTIME_URL 自定义镜像", runtime.GOOS, runtime.GOARCH))
		return
	}

	runtimeDir := filepath.Join(i.opts.BaseDir, "runtime")
	modelsDir := filepath.Join(i.opts.BaseDir, "models")
	if err := os.MkdirAll(runtimeDir, 0o755); err != nil {
		i.setFailed(fmt.Errorf("mkdir runtime dir: %w", err))
		return
	}
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		i.setFailed(fmt.Errorf("mkdir models dir: %w", err))
		return
	}

	// runtime 资产
	runtimePath := filepath.Join(runtimeDir, runtimeBinaryOutputName())
	if !fileExists(runtimePath) {
		i.setState("downloading", "正在下载 onnxruntime 共享库(约 6MB)", "")
		got, src, err := i.downloadWithSourcePick(ctx, OnnxRuntimeAsset(), runtimeDir, log)
		if err != nil {
			i.setFailed(fmt.Errorf("download onnxruntime: %w", err))
			return
		}
		runtimePath = got
		_ = src
	}

	// model 资产
	//
	// 国内服务器访问 Qdrant GCS 默认源几乎必失败,且失败后启动期 + Reinstall 会
	// 反复刷 WARN log。所以在发起下载前先看 admin 是否配了自定义 model_url:
	//   - 未配置 + 模型目录已存在 → 跳过下载继续构造 backend(老安装可正常使用)
	//   - 未配置 + 模型目录不存在 → state=needs_config,**不发起下载**,等 admin 填 URL
	//   - 已配置 → 走正常下载流程,使用 admin 指定的 URL
	modelDir := filepath.Join(modelsDir, ModelName)
	if !dirExists(modelDir) {
		if !IsModelURLConfigured() {
			i.setNeedsConfig("模型权重未下载。国内访问 Qdrant 官方 GCS 通常超时,请在「模型 URL」填自家镜像(把 " +
				ModelName + ".tar.gz 上传 OSS 后填完整 URL),保存后会自动开始下载。")
			i.mu.Lock()
			i.runtimePath = runtimePath
			i.mu.Unlock()
			return
		}
		i.setState("downloading", "正在下载 "+ModelName+" 模型权重(约 100MB)", "")
		got, src, err := i.downloadWithSourcePick(ctx, ModelAsset(), modelsDir, log)
		if err != nil {
			i.setFailed(fmt.Errorf("download model: %w", err))
			return
		}
		modelDir = got
		_ = src
	}

	// 构造 Backend。GEO_EMBED_BACKEND=subprocess 走子进程隔离(推荐 production)。
	// 默认走 in-process(快、零 IPC),sugarme/tokenizer v0.3.0 已修主要 panic 路径,
	// 配合 fastembed 单条调用模式实际已足够稳。subprocess 留作"再保险"。
	opts := BackendOptions{
		ModelDir:        modelDir,
		OnnxRuntimePath: runtimePath,
		MaxLength:       512,
	}
	var be Backend
	var err error
	if os.Getenv("GEO_EMBED_BACKEND") == "subprocess" {
		be, err = newSubprocessBackend(opts, log)
		if err != nil {
			log.Warn("embedder: subprocess backend init failed, falling back to in-process",
				zap.Error(err))
			// 失败回落 in-process 路径,不让重启循环。
			if NewBackend == nil {
				i.mu.Lock()
				i.modelDir = modelDir
				i.runtimePath = runtimePath
				i.mu.Unlock()
				i.setFailed(errors.New("subprocess backend failed and no in-process fallback"))
				return
			}
			be, err = NewBackend(opts)
		}
	} else {
		if NewBackend == nil {
			// 编译时没有任何 backend(stub-only) — 把路径记录下来,但 state=failed 提示
			i.mu.Lock()
			i.modelDir = modelDir
			i.runtimePath = runtimePath
			i.mu.Unlock()
			i.setFailed(errors.New("未编译进 embedding 后端 (embedder.NewBackend 未注册)"))
			return
		}
		be, err = NewBackend(opts)
	}
	if err != nil {
		i.mu.Lock()
		i.modelDir = modelDir
		i.runtimePath = runtimePath
		i.mu.Unlock()
		i.setFailed(fmt.Errorf("init backend: %w", err))
		return
	}

	i.mu.Lock()
	i.backend = be
	i.modelDir = modelDir
	i.runtimePath = runtimePath
	i.state = "ready"
	i.stateMsg = ""
	i.updatedAt = time.Now()
	i.mu.Unlock()
	i.curProgress.Store(nil)
	log.Info("embedder: ready",
		zap.String("model_dir", modelDir),
		zap.String("runtime", runtimePath),
		zap.Int("dim", ModelDim))
}

// downloadWithSourcePick 在 asset.Sources 里按"网络探测得分"选源,然后下载。
//
// 探测:对每个 source 的 host 做 TCP 拨号(2s 超时),不可达的下沉到末尾。
// 仍然按 asset.Sources 内原始顺序在可达性同分时优先,所以"自定义镜像优先"的语义保留。
func (i *Installer) downloadWithSourcePick(
	ctx context.Context, a Asset, destDir string, log *zap.Logger,
) (string, string, error) {
	if len(a.Sources) == 0 {
		return "", "", fmt.Errorf("asset %q has no sources", a.ID)
	}
	// 简单排序:可达的放前面,顺序保持稳定
	reachable := make([]Source, 0, len(a.Sources))
	unreachable := make([]Source, 0, len(a.Sources))
	for _, s := range a.Sources {
		if probeSource(s.URL, 2*time.Second) {
			reachable = append(reachable, s)
		} else {
			unreachable = append(unreachable, s)
		}
	}
	ordered := append(reachable, unreachable...)
	a2 := a
	a2.Sources = ordered

	dlCtx, cancel := context.WithTimeout(ctx, i.opts.DownloadTimeout)
	defer cancel()

	// 进度回调把 atomic.Pointer 刷起来
	curSource := ""
	prog := downloadProgress{
		OnBytes: func(received, total int64) {
			pct := 0
			if total > 0 {
				pct = min(int(received*100/total), 100)
			}
			i.curProgress.Store(&AssetProgress{
				AssetID:   a.ID,
				AssetName: a.DisplayName,
				Source:    curSource,
				Received:  received,
				Total:     total,
				Percent:   pct,
			})
		},
	}

	var lastErr error
	for _, s := range ordered {
		curSource = s.Label
		log.Info("embedder: downloading",
			zap.String("asset", a.ID),
			zap.String("source", s.Label),
			zap.String("url", s.URL))
		got, err := downloadAssetFromSingleSource(dlCtx, a2, s, destDir, prog)
		if err != nil {
			log.Warn("embedder: source failed",
				zap.String("asset", a.ID),
				zap.String("source", s.Label),
				zap.Error(err))
			lastErr = fmt.Errorf("source %q: %w", s.Label, err)
			continue
		}
		i.mu.Lock()
		i.source = s.Label
		i.updatedAt = time.Now()
		i.mu.Unlock()
		return got, s.Label, nil
	}
	if lastErr == nil {
		lastErr = errors.New("all sources unreachable")
	}
	return "", "", lastErr
}

// downloadAssetFromSingleSource 单 source 走完"下载 → rename → 解压"流程。
//
// 不通过 downloadAsset 跑(后者自带多 source 循环 + source 错误包装),
// 避免上层 downloadWithSourcePick 已经包过 `source %q:` 后再被它包一次,
// 错误信息形如 `source "X": source "X": real error`(用户报过这个坑)。
//
// 错误返回纯净的底层原因,由调用方包装 source 标签。
func downloadAssetFromSingleSource(ctx context.Context, a Asset, src Source, destDir string, prog downloadProgress) (string, error) {
	if a.Filename == "" {
		return "", fmt.Errorf("asset %q: missing filename", a.ID)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", destDir, err)
	}
	archivePath := filepath.Join(destDir, a.Filename)
	partial := archivePath + ".partial"
	_ = os.Remove(partial)

	if err := fetchToFile(ctx, src.URL, partial, src.Headers, prog); err != nil {
		_ = os.Remove(partial)
		return "", err
	}
	if err := os.Rename(partial, archivePath); err != nil {
		_ = os.Remove(partial)
		return "", fmt.Errorf("rename: %w", err)
	}
	main, err := extractAsset(a, archivePath, destDir)
	if err != nil {
		return "", fmt.Errorf("extract: %w", err)
	}
	// 解压成功 → 删除归档释放空间
	_ = os.Remove(archivePath)
	return main, nil
}

// setState 更新状态(线程安全)。
func (i *Installer) setState(state, msg, source string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.state = state
	i.stateMsg = msg
	if source != "" {
		i.source = source
	}
	if (state == "probing" || state == "downloading") && i.startedAt.IsZero() {
		i.startedAt = time.Now()
	}
	i.updatedAt = time.Now()
}

// setFailed 标失败。把进度清空,避免 UI 还显示"下载 99%"误导。
func (i *Installer) setFailed(err error) {
	i.curProgress.Store(nil)
	i.setState("failed", err.Error(), "")
	i.logger().Warn("embedder: resolve failed", zap.Error(err))
}

// setNeedsConfig 标"等 admin 配置"状态(跟 failed 区分:不是出错,是缺必要配置)。
// 用 INFO 级别打 log(不是 WARN),不刷错误告警。
func (i *Installer) setNeedsConfig(msg string) {
	i.curProgress.Store(nil)
	i.setState("needs_config", msg, "")
	i.logger().Info("embedder: waiting admin config", zap.String("msg", msg))
}

func (i *Installer) logger() *zap.Logger {
	if i.opts.Logger != nil {
		return i.opts.Logger
	}
	return zap.NewNop()
}

// probeSource 探测 source URL 的 host:port 是否可在 timeout 内 TCP 握手成功。
//
// 只检测连通性,不发 HTTP 请求(避免被对端 403/404 误判为"不可达")。
func probeSource(url string, timeout time.Duration) bool {
	host, port := urlHostPort(url)
	if host == "" {
		return false
	}
	d := net.Dialer{Timeout: timeout}
	conn, err := d.Dial("tcp", net.JoinHostPort(host, port))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// urlHostPort 极简 URL → (host, port) 解析,不引入 net/url 完整解析。
//
// 仅支持 https:// / http://，其它情况返回 ""。
func urlHostPort(u string) (string, string) {
	scheme := ""
	if has(u, "https://") {
		scheme = "https"
		u = u[len("https://"):]
	} else if has(u, "http://") {
		scheme = "http"
		u = u[len("http://"):]
	} else {
		return "", ""
	}
	// 切到第一个 / ? # 之前
	for i, r := range u {
		if r == '/' || r == '?' || r == '#' {
			u = u[:i]
			break
		}
	}
	host, port := u, ""
	for i := len(u) - 1; i >= 0; i-- {
		if u[i] == ':' {
			host = u[:i]
			port = u[i+1:]
			break
		}
	}
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return host, port
}

func has(s, prefix string) bool { return len(s) >= len(prefix) && s[:len(prefix)] == prefix }

// fileExists / dirExists 不区分错误类型,任意 Stat 失败即视为不存在。
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
