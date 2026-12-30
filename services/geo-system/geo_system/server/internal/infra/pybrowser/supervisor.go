// Package pybrowser 管理独立的 Python 浏览器执行服务(geo-pybrowser)子进程。
//
// 定位(详见 docs/pybrowser-migration-design.md):geo-pybrowser 是把测评 + 自媒体的
// 全部浏览器操作抽出的独立 Python 服务(Playwright/Patchright + asyncio 常驻池)。本包负责:
//   - 解析二进制路径(显式 → storage/pybrowser 缓存;运行期从中心拉取见阶段6)
//   - 以子进程拉起,token 走 env(不走 argv 防 ps 泄漏),chromium 路径经 env 透传
//   - 健康轮询、崩溃退避重启、stdout/stderr 桥接 zap、优雅退出(SIGTERM + 超时 SIGKILL)
//
// 纯新增:Options.Enabled 默认 false → Start 直接返回、不启动任何子进程,对现有 Go 路径零影响。
// Python 路径是否实际承接 metric/selfmedia 由后续 browser_engine flag 决定(阶段4/5)。
package pybrowser

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"
)

// ── geo-pybrowser 二进制「运行期获取/更新」状态机 ─────────────────────────────────
//
// 二进制不随节点发布包(决策#4),运行期从中心拉取。这套状态机把原本只在 zap 日志里的
// 拉取/更新过程显式化,供超管运维面实时展示进度、来源、版本与失败原因。

// DistState 二进制获取状态。
type DistState string

const (
	DistIdle        DistState = "idle"        // 未启用 / 尚未开始
	DistChecking    DistState = "checking"    // 比对版本 / 求期望 sha256
	DistDownloading DistState = "downloading" // 从中心拉取 tar.gz(带字节进度)
	DistVerifying   DistState = "verifying"   // sha256 完整性校验
	DistExtracting  DistState = "extracting"  // 解压到缓存目录
	DistReady       DistState = "ready"       // 二进制就绪
	DistFailed      DistState = "failed"      // 获取失败(浏览器引擎回落 Go)
)

// DistStatus 「二进制获取」状态快照(只读下发给 admin 运维面;json tag 对齐前端 browser.ts)。
type DistStatus struct {
	State           DistState `json:"state"`
	Message         string    `json:"message"`
	Source          string    `json:"source"` // explicit | cache | local_archive | central | dist_url | external
	BinPath         string    `json:"bin_path"`
	SHA256          string    `json:"sha256"`           // 当前缓存所用 archive 的 sha256(短展示)
	Received        int64     `json:"received"`         // 已下载字节(downloading 阶段)
	Total           int64     `json:"total"`            // 总字节(0=未知)
	Percent         int       `json:"percent"`          // 0~100(total 未知时为 0)
	UpdateAvailable bool      `json:"update_available"` // 周期复检发现中心有新版、但尚未应用(常因有活跃任务)
	StartedAt       string    `json:"started_at"`       // 本轮获取开始(RFC3339)
	UpdatedAt       string    `json:"updated_at"`       // 最近一次状态变更
}

// ChromiumResolver 解析 chromium 二进制绝对路径(通常传 browser.Installer.Resolve)。
// 放成函数类型,避免本包反向 import infra/browser。
type ChromiumResolver func(ctx context.Context) (string, error)

// Options 构造 Supervisor 的参数。
type Options struct {
	Enabled  bool   // 默认 false:不启动子进程(零行为变更)
	BinPath  string // 显式二进制路径;空则按下列顺序解析
	CacheDir string // storage/pybrowser:已解压二进制的缓存目录
	// DistArchive 本地 geo-pybrowser tar.gz(中心:随 release 下发)。命中则校验 sha256 + 解压到 CacheDir。
	DistArchive string
	// DistURL 运行期从中心拉取 tar.gz 的 URL(通用兜底,优先级最低)。DistToken=Bearer。
	DistURL   string
	DistToken string
	// Fetch / FetchSha256 节点用:中心分发端点以 X-Node-License 头鉴权(非 Bearer),故经回调
	// 由 fedClient 注入(supervisor 不 import node 包)。Fetch 把 tar.gz 流式写入 w,并经 onProgress
	// (received,total) 透传下载字节(供运维面进度展示;total 未知时为 0)。FetchSha256 返回期望
	// sha256(fail-closed,校验必需)。优先于 DistURL,二者均在本地 archive 之后。
	Fetch       func(ctx context.Context, w io.Writer, onProgress func(received, total int64)) error
	FetchSha256 func(ctx context.Context) (string, error)
	Host        string // 默认 127.0.0.1(恒回环,绝不对外)
	Port        int    // 默认 8230
	Headless    bool
	Driver      string // patchright(默认)/ playwright / drissionpage

	StorageDir       string           // 与 geo-server 共享的 storage 根
	ChromiumResolver ChromiumResolver // 解析 chromium 路径经 env 透传给 Python
	Logger           *zap.Logger

	// ExternalURL / ExternalToken:外部模式(混合部署/本地联调)。非空时 supervisor **不 spawn 子进程**,
	// 直接连一个已在跑的 geo-pybrowser(如 sidecar 容器);baseURL=ExternalURL、token=ExternalToken。
	// 用于"geo-server 跑宿主、geo-pybrowser 跑容器"的开发场景。Healthy() 仍轮询该 URL。
	ExternalURL   string
	ExternalToken string
}

// Supervisor 管理 geo-pybrowser 子进程生命周期。
type Supervisor struct {
	opts    Options
	log     *zap.Logger
	token   string // 本次启动随机 32 字节 hex,与 Python 共享的 Bearer
	baseURL string // http://127.0.0.1:8230
	client  *http.Client

	mu         sync.Mutex
	cmd        *exec.Cmd
	procExited chan struct{} // 当前进程的退出广播(launch 起的 reaper 关闭它)
	waitErr    error         // 最近一次 cmd.Wait() 的结果
	running    bool
	stopping   bool
	stopCh     chan struct{} // 关闭=要求 monitor 不再重启
	// curBin/curChromium:当前应运行的二进制 + chromium 路径(由 mu 守护)。launch/monitor 据此拉起,
	// 使「热替换」(Refresh 拉到新版后换二进制重启子进程)无需关闭 stopCh、复用同一 supervisor。
	curBin         string
	curChromium    string
	monitorStarted bool   // monitor 看护 goroutine 是否已起(首拉失败时为 false,Refresh 据此补起)
	swapPending    bool   // 置位时下一次进程退出按「热替换」处理(立即重启、不退避、不记为崩溃)
	runningBinSha  string // 当前运行进程启动时缓存的版本 sha(用于判「进程是否已是最新」,决定是否需重启换新)
	runningExecSha string // 本次启动的 Python 可执行文件摘要；与归档缓存戳分开，供发文记录版本归因
	procGen        int64  // 进程代次:每次成功 launch 自增,livenessLoop 据此识别换代、重置看护基线

	// distMu 守护「二进制获取」状态机(与进程管理 mu 分离,避免下载长耗时阻塞进程操作)。
	distMu     sync.Mutex
	distStatus DistStatus
	refreshing bool // Refresh 单飞:同一时刻只允许一次重拉(人工/周期)
}

func executableDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// RunningExecutableSHA256 identifies the Python file used for the active
// child process. An external or stopped executor has no verified local digest.
func (s *Supervisor) RunningExecutableSHA256() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return ""
	}
	return s.runningExecSha
}

// New 构造(尚未启动)。Logger 为 nil 时用 Nop。
func New(opts Options) *Supervisor {
	if opts.Host == "" {
		opts.Host = "127.0.0.1"
	}
	if opts.Port == 0 {
		opts.Port = 8230
	}
	if opts.Driver == "" {
		opts.Driver = "patchright"
	}
	// 未显式配 BinPath/DistArchive 时,默认从 <exeDir>/dist/pybrowser 下的 release 产物解压。
	if opts.BinPath == "" && opts.DistArchive == "" {
		opts.DistArchive = defaultDistArchive()
	}
	log := opts.Logger
	if log == nil {
		log = zap.NewNop()
	}
	// 外部模式:连已在跑的 geo-pybrowser(token 用对方的;不生成随机 token,不 spawn)。
	token := randomToken()
	baseURL := fmt.Sprintf("http://%s:%d", opts.Host, opts.Port)
	if opts.ExternalURL != "" {
		baseURL = strings.TrimRight(opts.ExternalURL, "/")
		token = opts.ExternalToken
	}
	return &Supervisor{
		opts:       opts,
		log:        log,
		token:      token,
		baseURL:    baseURL,
		client:     &http.Client{Timeout: 10 * time.Second},
		stopCh:     make(chan struct{}),
		distStatus: DistStatus{State: DistIdle},
	}
}

// Enabled 是否启用(配置开关)。
func (s *Supervisor) Enabled() bool { return s.opts.Enabled }

// BaseURL 本地服务地址(http://127.0.0.1:port)。
func (s *Supervisor) BaseURL() string { return s.baseURL }

// Token 本次启动的 Bearer(供 client 调用与 viewer WS 反代鉴权)。
func (s *Supervisor) Token() string { return s.token }

// Start 解析二进制并拉起子进程,后台轮询健康 + 监控崩溃重启。
// Enabled=false 直接返回 nil(不启动)。失败不返回致命错误——交给上层"先跑起来,按需再起"。
func (s *Supervisor) Start(ctx context.Context) error {
	if !s.opts.Enabled {
		s.log.Info("pybrowser supervisor disabled (Go 浏览器路径不受影响)")
		return nil
	}
	// 外部模式:不 spawn,直接连已在跑的 geo-pybrowser(sidecar 容器/本地联调)。
	if s.opts.ExternalURL != "" {
		s.log.Info("pybrowser 外部模式:连已在跑的服务(不 spawn 子进程)", zap.String("url", s.baseURL))
		s.distMu.Lock()
		s.distStatus = DistStatus{State: DistReady, Source: "external",
			Message: "外部模式:直连已在跑的 geo-pybrowser", UpdatedAt: nowRFC3339()}
		s.distMu.Unlock()
		go s.waitHealthy()
		return nil
	}
	// 先解析 chromium 路径(便宜,且 resolveBinary 可能耗时拉取):无论二进制是否就绪都记下,
	// 供后续 Refresh 拉到二进制后 launch 透传。
	chromiumPath := ""
	if s.opts.ChromiumResolver != nil {
		if p, e := s.opts.ChromiumResolver(ctx); e == nil {
			chromiumPath = p
		} else {
			s.log.Warn("解析 chromium 路径失败,Python 端将自行解析", zap.Error(e))
		}
	}
	bin, err := s.resolveBinary()
	s.mu.Lock()
	s.curChromium = chromiumPath
	if err == nil {
		s.curBin = bin
	}
	s.mu.Unlock()
	if err != nil {
		// 二进制未就绪(常见于节点首启中心暂不可达):不致命。开启周期复检——中心补齐产物后
		// 无需重启即可自动拉起;运维也可在面板点「检查更新 / 重拉」立即触发。
		s.log.Warn("pybrowser 二进制未就绪,暂不启动子进程(将周期复检自动拉取;可在运维面手动重拉)", zap.Error(err))
		go s.updateLoop()
		return nil
	}
	if err := s.launch(); err != nil {
		s.log.Warn("pybrowser 启动失败", zap.Error(err))
		go s.updateLoop()
		return nil
	}
	s.mu.Lock()
	s.monitorStarted = true
	s.mu.Unlock()
	go s.monitor()
	go s.waitHealthy()
	go s.livenessLoop()
	go s.updateLoop()
	return nil
}

// nowRFC3339 当前时间的 RFC3339 字符串(状态机时间戳统一出口)。
func nowRFC3339() string { return time.Now().Format(time.RFC3339) }

func (s *Supervisor) resolveBinary() (string, error) {
	// 1) 显式路径
	if s.opts.BinPath != "" {
		if fi, err := os.Stat(s.opts.BinPath); err == nil && !fi.IsDir() {
			s.distReady(s.opts.BinPath, "explicit", "")
			return s.opts.BinPath, nil
		}
		err := fmt.Errorf("显式 bin_path 不存在: %s", s.opts.BinPath)
		s.distFail(err)
		return "", err
	}
	// 2) 已解压缓存命中 —— 但先比对缓存版本与"待解压 archive"的 sha256:不一致(部署了新发布包)则清旧缓存、
	//    落到下面的解压/拉取分支按新版本重新解压。修复旧实现"缓存命中即返回"致新发布包 Python 永不自动更新。
	//    求不到期望 sha(无 sidecar / 中心暂不可达)时信任现有缓存,绝不因外部暂时不可用而清掉可用缓存。
	if bin := cachedBinary(s.opts.CacheDir); bin != "" {
		s.distSet(DistChecking, "比对本地缓存与中心版本…")
		want := s.expectedArchiveSha()
		cached := readCacheStamp(s.opts.CacheDir)
		if want == "" || strings.EqualFold(want, cached) {
			// 求不到期望 sha(中心不可达/无 sidecar)→ 信任现缓存;或已是最新 → 直接用。
			s.distReady(bin, "cache", cached)
			return bin, nil
		}
		// 版本不一致 → 落到下面拉取分支更新。【绝不在此清旧缓存】:拉取走 extractToCache「先取后换」原子替换,
		// 新包下载/校验/解压全程不动正式缓存;万一失败由本函数末尾兜底沿用旧缓存(可用性优先)。
		s.log.Info("pybrowser 缓存与中心版本不一致,尝试更新(失败则沿用旧缓存)",
			zap.String("want_sha", want), zap.String("cached_sha", cached))
	}
	// 拉取链路上最近一次失败(供最终错误信息携带真因,而非笼统的"未找到")。
	var lastErr error
	// 3) 本地 archive(中心:随 release 下发)→ 校验 sha256 + 解压
	if s.opts.DistArchive != "" {
		if _, err := os.Stat(s.opts.DistArchive); err == nil {
			s.distBegin("local_archive", "校验并解压本地 archive…")
			s.distSet(DistExtracting, "解压本地 archive…")
			if bin, e := extractLocalArchive(s.opts.DistArchive, s.opts.CacheDir); e == nil {
				s.log.Info("pybrowser 二进制已从本地 archive 解压",
					zap.String("archive", s.opts.DistArchive))
				s.distReady(bin, "local_archive", readCacheStamp(s.opts.CacheDir))
				return bin, nil
			} else {
				lastErr = e
				s.log.Warn("解压本地 dist archive 失败", zap.Error(e))
			}
		}
	}
	// 4) Fetch 回调(节点,决策#4)→ 经 fedClient X-Node-License 拉取 → 校验 sha256 + 解压。
	//    优先于通用 DistURL(节点分发端点用 license 头鉴权,不是 Bearer)。
	if s.opts.Fetch != nil {
		s.distBegin("central", "正在从中心拉取浏览器引擎…")
		if bin, e := fetchViaFunc(s.opts.Fetch, s.opts.FetchSha256, s.opts.CacheDir, s.distHooks()); e == nil {
			s.log.Info("pybrowser 二进制已从中心(license)拉取并解压")
			s.distReady(bin, "central", readCacheStamp(s.opts.CacheDir))
			return bin, nil
		} else {
			lastErr = e
			s.log.Warn("从中心(license)拉取 pybrowser 失败", zap.Error(e))
		}
	}
	// 5) 通用 DistURL(Bearer)兜底 → 校验 sha256 + 解压
	if s.opts.DistURL != "" {
		s.distBegin("dist_url", "正在从中心拉取浏览器引擎(URL)…")
		if bin, e := fetchAndExtract(s.opts.DistURL, s.opts.DistToken, s.opts.CacheDir, s.distHooks()); e == nil {
			s.log.Info("pybrowser 二进制已从中心拉取并解压", zap.String("url", s.opts.DistURL))
			s.distReady(bin, "dist_url", readCacheStamp(s.opts.CacheDir))
			return bin, nil
		} else {
			lastErr = e
			s.log.Warn("从中心拉取 pybrowser 失败", zap.Error(e))
		}
	}
	// 所有拉取分支均未成功。若本地仍有可用旧缓存(「先取后换」保证它从未被破坏),更新失败也沿用旧版:
	// 可用性优先(旧版曾通过 sha 校验),避免一次失败的更新让节点彻底无 Python 引擎、运行中进程崩后无法重启。
	if bin := cachedBinary(s.opts.CacheDir); bin != "" {
		if lastErr != nil {
			s.log.Warn("pybrowser 更新失败,沿用现有缓存版本", zap.Error(lastErr))
		}
		s.distReady(bin, "cache", readCacheStamp(s.opts.CacheDir))
		return bin, nil
	}
	finalErr := errors.New("geo-pybrowser 二进制未找到(无 bin_path / 缓存 / dist archive / fetch / dist url)")
	if lastErr != nil {
		finalErr = fmt.Errorf("拉取 geo-pybrowser 失败: %w", lastErr)
	}
	s.distFail(finalErr)
	return "", finalErr
}

// ── 二进制获取状态机更新(均由 distMu 守护;供运维面只读展示)────────────────────

// distBegin 开始一轮新的获取:重置进度,置 checking,记开始时间。
func (s *Supervisor) distBegin(source, msg string) {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	now := nowRFC3339()
	s.distStatus = DistStatus{State: DistChecking, Message: msg, Source: source, StartedAt: now, UpdatedAt: now}
}

// distSet 仅切换阶段 + 文案(不动来源/进度/开始时间)。
func (s *Supervisor) distSet(state DistState, msg string) {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	s.distStatus.State = state
	if msg != "" {
		s.distStatus.Message = msg
	}
	s.distStatus.UpdatedAt = nowRFC3339()
}

// distProgress 下载字节进度(置 downloading;total 未知时 percent 留 0)。
func (s *Supervisor) distProgress(received, total int64) {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	s.distStatus.State = DistDownloading
	s.distStatus.Received = received
	s.distStatus.Total = total
	if total > 0 {
		s.distStatus.Percent = int(received * 100 / total)
	}
	s.distStatus.UpdatedAt = nowRFC3339()
}

// distReady 标记就绪:记下二进制路径、来源与版本 sha;清掉「有新版」标志。
func (s *Supervisor) distReady(bin, source, sha string) {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	s.distStatus.State = DistReady
	s.distStatus.Message = ""
	s.distStatus.BinPath = bin
	if source != "" {
		s.distStatus.Source = source
	}
	if sha != "" {
		s.distStatus.SHA256 = sha
	}
	s.distStatus.UpdateAvailable = false
	// 就绪即清进度,使终态快照自洽(不残留上轮下载的 received/total/percent,杜绝非 busy 门控的消费者读到陈旧值)。
	s.distStatus.Received = 0
	s.distStatus.Total = 0
	s.distStatus.Percent = 0
	s.distStatus.UpdatedAt = nowRFC3339()
}

// distFail 标记失败(浏览器引擎回落 Go)。
func (s *Supervisor) distFail(err error) {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	s.distStatus.State = DistFailed
	if err != nil {
		s.distStatus.Message = err.Error()
	}
	// 失败为终态:清进度与「有新版」标志,使快照自洽(失败原因已在 Message,运维据按钮重试)。
	s.distStatus.Received = 0
	s.distStatus.Total = 0
	s.distStatus.Percent = 0
	s.distStatus.UpdateAvailable = false
	s.distStatus.UpdatedAt = nowRFC3339()
}

// distMarkUpdateAvailable 周期复检发现中心有新版、但暂不应用(有活跃任务)时置位。
func (s *Supervisor) distMarkUpdateAvailable() {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	s.distStatus.UpdateAvailable = true
	s.distStatus.UpdatedAt = nowRFC3339()
}

// DistStatus 返回当前「二进制获取」状态快照(只读)。
func (s *Supervisor) DistStatus() DistStatus {
	s.distMu.Lock()
	defer s.distMu.Unlock()
	return s.distStatus
}

// distHooks 把状态机更新封成解耦回调,注入 dist.go 的拉取函数(后者不依赖 Supervisor)。
func (s *Supervisor) distHooks() distHooks {
	return distHooks{
		state:    func(st DistState, msg string) { s.distSet(st, msg) },
		progress: func(received, total int64) { s.distProgress(received, total) },
	}
}

// expectedArchiveSha 尽力求出"本应运行的 archive"的 sha256,用于判断已解压缓存是否过期。
// 优先级与 resolveBinary 的解压来源一致:本地 archive sidecar(中心)→ Fetch 回调(节点 license)→ DistURL。
// 任一来源取到即返回;全部取不到返回空 —— 此时调用方信任现有缓存,绝不因中心暂时不可达而清掉可用缓存。
func (s *Supervisor) expectedArchiveSha() string {
	if s.opts.DistArchive != "" {
		if raw, err := os.ReadFile(s.opts.DistArchive + ".sha256"); err == nil {
			if f := strings.Fields(string(raw)); len(f) > 0 {
				return f[0]
			}
		}
	}
	if s.opts.FetchSha256 != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if v, err := s.opts.FetchSha256(ctx); err == nil {
			if f := strings.Fields(v); len(f) > 0 {
				return f[0]
			}
		}
	}
	if s.opts.DistURL != "" {
		if v, err := downloadString(s.opts.DistURL+".sha256", s.opts.DistToken); err == nil {
			if f := strings.Fields(v); len(f) > 0 {
				return f[0]
			}
		}
	}
	return ""
}

func (s *Supervisor) launch() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// 停机中拒绝启动:这是「Stop 之后不再 launch 出孤儿子进程」的单点收口——monitor 退避重启、swapBinary、
	// Refresh/自动更新下载完成后的换新,所有 launch 路径都经此守卫。Stop 在同一 mu 下先置 stopping=true,
	// 任何在 Stop 之后取得 mu 的 launch 必见 stopping 而拒启;在 Stop 之前已取得 mu 的 launch 会建好进程并被
	// Stop 捕获 terminate。
	if s.stopping {
		return errors.New("pybrowser: 正在停止,拒绝启动")
	}
	if s.running {
		return nil
	}
	bin := s.curBin
	chromiumPath := s.curChromium
	if bin == "" {
		return errors.New("pybrowser: 无可用二进制(curBin 为空)")
	}
	// 启动前回收孤儿:上一代 geo-server 若被硬杀(SIGKILL/宝塔强制重启/OOM,未走优雅 Stop),其 Python
	// 子进程会成孤儿继续占用本端口 → 新子进程 bind 失败即退,而 Go 又误连孤儿并因 token 已换而 401
	// (线上 stats 签名:healthy=true 而带鉴权端点全 401)。回收后再拉起,确保对话的是本次 spawn、token
	// 一致、版本最新的子进程。端口空闲(正常首启/崩溃后已释放)时是廉价空操作。详见 reclaim.go 文件头。
	s.reclaimStaleListener()

	// 不用 CommandContext 绑请求 ctx —— 生命周期由 Stop 显式管理,避免请求 ctx 取消误杀子进程。
	cmd := exec.Command(bin, "--addr", fmt.Sprintf("%s:%d", s.opts.Host, s.opts.Port))
	// 从收口后的继承环境(childBaseEnv 剔除残留 GEO_PYBROWSER_* 防重复键)追加本次权威值。
	cmd.Env = append(childBaseEnv(),
		"GEO_PYBROWSER_TOKEN="+s.token, // token 走 env 不走 argv(防 ps 泄漏)
		"GEO_PYBROWSER_HOST="+s.opts.Host,
		"GEO_PYBROWSER_PORT="+strconv.Itoa(s.opts.Port),
		"GEO_PYBROWSER_DRIVER="+s.opts.Driver,
		"GEO_PYBROWSER_HEADLESS="+boolEnv(s.opts.Headless),
	)
	if chromiumPath != "" {
		cmd.Env = append(cmd.Env, "GEO_PYBROWSER_CHROMIUM_PATH="+chromiumPath)
	}
	if s.opts.StorageDir != "" {
		cmd.Env = append(cmd.Env, "GEO_PYBROWSER_STORAGE_DIR="+s.opts.StorageDir)
	}
	// The archive stamp can lag a manually replaced executable. Fingerprint the
	// actual file before spawning so a record never attributes that run to the
	// archive's old identity.
	execSHA, err := executableDigest(bin)
	if err != nil {
		return fmt.Errorf("hash pybrowser executable: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start: %w", err)
	}
	exited := make(chan struct{})
	s.cmd = cmd
	s.procExited = exited
	s.running = true
	s.procGen++                                       // 进程代次自增,供 livenessLoop 识别换代后重置看护基线
	s.runningBinSha = readCacheStamp(s.opts.CacheDir) // 记下本次进程跑的是哪个版本(缓存戳),供更新判定
	s.runningExecSha = execSHA
	go s.pipeLogs(stdout, "stdout")
	go s.pipeLogs(stderr, "stderr")
	// 单一 reaper:仅此 goroutine 调 cmd.Wait(),退出后广播 procExited。
	go func() {
		werr := cmd.Wait()
		s.mu.Lock()
		s.running = false
		s.waitErr = werr
		s.mu.Unlock()
		close(exited)
	}()
	s.log.Info("pybrowser 子进程已启动",
		zap.String("bin", bin), zap.Int("pid", cmd.Process.Pid),
		zap.String("addr", fmt.Sprintf("%s:%d", s.opts.Host, s.opts.Port)),
		zap.String("driver", s.opts.Driver))
	return nil
}

// pipeLogs 把子进程输出逐行桥接 zap(Python 端每行一条 JSON 日志)。
//
// 用 bufio.Reader 而非 Scanner:Scanner 单行超上限(旧 1MB)会 ErrTooLong 提前终止循环 →
// 管道无人读取 → OS 管道缓冲写满 → Python 同步 logging 的 write() 阻塞 → 卡死整个 asyncio loop
// 且永不自愈。这里【绝不因任何错误停止排空】:超长行截断展示但继续读;读出错也兜底 io.Copy 排空。
func (s *Supervisor) pipeLogs(r io.Reader, stream string) {
	const maxShown = 1 << 20 // 单行最多展示 1MB,超长截断(仅影响日志展示,不影响排空)
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			shown := strings.TrimRight(line, "\r\n")
			if len(shown) > maxShown {
				shown = shown[:maxShown]
			}
			if safe, ok := sanitizeChildLogLine(shown); ok {
				s.log.Info("pybrowser", zap.String("stream", stream), zap.ByteString("event", safe))
			} else {
				// stderr can contain a traceback, request URL, article fragment or
				// browser credential. Drain it, but persist only its byte count.
				s.log.Info("pybrowser unstructured output suppressed",
					zap.String("stream", stream), zap.Int("bytes", len(shown)))
			}
		}
		if err != nil {
			if err != io.EOF {
				// 读出错(非 EOF)也持续把管道排空到底,绝不让管道无人读取阻塞 Python。
				_, _ = io.Copy(io.Discard, br)
			}
			return
		}
	}
}

// monitor 等当前进程退出广播;非主动 Stop 导致的退出 → 退避重启(读 curBin,支持热替换)。
// swapPending 置位的退出按「热替换」处理:立即用新二进制重启、不退避、不记为崩溃。
func (s *Supervisor) monitor() {
	backoff := time.Second
	for {
		s.mu.Lock()
		exited := s.procExited
		s.mu.Unlock()
		if exited == nil {
			return
		}
		<-exited // 等 reaper 广播

		s.mu.Lock()
		stopping := s.stopping
		swap := s.swapPending
		s.swapPending = false
		werr := s.waitErr
		s.mu.Unlock()
		if stopping {
			s.log.Info("pybrowser 子进程已优雅退出")
			return
		}
		select {
		case <-s.stopCh:
			return
		default:
		}
		if swap {
			// 热替换:Refresh 拉到新版后主动杀旧进程;立即用新 curBin 重启,不退避、不记崩溃。
			s.log.Info("pybrowser 二进制热替换,立即以新版重启")
		} else {
			s.log.Warn("pybrowser 子进程异常退出,退避重启", zap.Error(werr), zap.Duration("backoff", backoff))
			select {
			case <-s.stopCh:
				return
			case <-time.After(backoff):
			}
			// 重启前再确认未被 Stop 叫停:防"backoff 唤醒"与"Stop 关 stopCh"的窄竞态下仍 launch 出孤儿进程。
			select {
			case <-s.stopCh:
				return
			default:
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
		if e := s.launch(); e != nil {
			s.log.Warn("pybrowser 重启失败", zap.Error(e))
			continue
		}
		backoff = time.Second
	}
}

// waitHealthy 后台轮询 /healthz(warm-up,失败不阻断 geo-server)。
func (s *Supervisor) waitHealthy() {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-s.stopCh:
			return
		case <-time.After(500 * time.Millisecond):
		}
		if s.Healthy() {
			s.log.Info("pybrowser 健康就绪", zap.String("url", s.baseURL))
			return
		}
	}
	s.log.Warn("pybrowser 60s 内未就绪(首个任务会再判定可用性)")
}

// livenessLoop 常驻健康看护:monitor 只在【进程退出】时重启,对"存活但卡死"的 Python 无能为力
// (asyncio loop 死锁 / 池槽全占 / CDP 挂起 → /healthz 长期不可达但进程不退出 → 永不自愈)。
// 这里周期探活,连续多次失败即 Kill 当前子进程,交 reaper→monitor 退避重启,补上 liveness 缺口。
func (s *Supervisor) livenessLoop() {
	const (
		warmup   = 90 * time.Second // 启动后给足 warm-up 再开始看护,避免与首次启动竞争
		interval = 15 * time.Second
		maxFails = 4 // 连续 ~1min 不可达才判卡死,避免抖动误杀
	)
	select {
	case <-s.stopCh:
		return
	case <-time.After(warmup):
	}
	fails := 0
	s.mu.Lock()
	lastGen := s.procGen
	s.mu.Unlock()
	for {
		select {
		case <-s.stopCh:
			return
		case <-time.After(interval):
		}
		// 进程换代(崩溃重启 / 热替换)→ 重置看护基线并给新进程一段 warm-up 宽限:否则会用上一进程累积的
		// fails 去探测刚冷启(Playwright+chromium 初始化常 >15s)的新子进程,可能在其就绪前即判卡死误杀。
		s.mu.Lock()
		gen := s.procGen
		s.mu.Unlock()
		if gen != lastGen {
			lastGen = gen
			fails = 0
			select {
			case <-s.stopCh:
				return
			case <-time.After(warmup):
			}
			continue
		}
		if s.Healthy() {
			fails = 0
			continue
		}
		fails++
		if fails < maxFails {
			continue
		}
		fails = 0
		s.mu.Lock()
		stopping := s.stopping
		var proc *os.Process
		if s.cmd != nil {
			proc = s.cmd.Process
		}
		s.mu.Unlock()
		if stopping || proc == nil {
			continue
		}
		s.log.Warn("pybrowser 连续健康检查失败,判定卡死(存活但不可达),强制重启",
			zap.Int("consecutive_fails", maxFails))
		_ = proc.Kill() // reaper Wait 到退出 → monitor 退避重启;换代后下轮循环检测到 gen 变化重置基线
	}
}

// Healthy GET /healthz 判活。
func (s *Supervisor) Healthy() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK
}

// Stop 优雅停子进程:SIGTERM(留 grace 优雅窗口)→ 超时 SIGKILL。幂等。
func (s *Supervisor) Stop(ctx context.Context) error {
	// 先无条件置 stopping + 关 stopCh,halt monitor/liveness 的重启意图 —— 即便此刻没有活进程也要先关:
	// 子进程刚崩、monitor 正在 backoff 等待重启的窗口里,若像旧实现那样 early-return 不关 stopCh,
	// monitor 会在 Stop 返回后又 launch 出一个永不被 terminate 的孤儿 pybrowser/chromium 进程(进程泄漏)。
	s.mu.Lock()
	s.stopping = true
	select {
	case <-s.stopCh:
	default:
		close(s.stopCh)
	}
	if !s.running || s.cmd == nil {
		s.mu.Unlock()
		return nil
	}
	proc := s.cmd.Process
	exited := s.procExited
	s.mu.Unlock()

	s.log.Info("pybrowser 优雅停止中(SIGTERM)")
	_ = terminateProcess(proc) // 平台相关(unix=SIGTERM,windows=Kill)

	grace := 30 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d > 0 && d < grace {
			grace = d
		}
	}
	select {
	case <-exited: // reaper 已 Wait 到退出
		return nil
	case <-time.After(grace):
		s.log.Warn("pybrowser 优雅退出超时,SIGKILL")
		_ = proc.Kill()
		<-exited // 等 reaper 收尾,避免僵尸
		return nil
	}
}

// CanRefresh 同步判定当前形态是否支持「检查更新 / 重拉」;不支持返回 (false, 原因)。
// 供 HTTP handler 即时给前端反馈——异步 Refresh 的早退错误无法回传前端,故这些形态级拒绝在此同步暴露。
func (s *Supervisor) CanRefresh() (bool, string) {
	if !s.opts.Enabled {
		return false, "geo-pybrowser 未启用(config pybrowser.enabled=false),无法更新"
	}
	if s.opts.ExternalURL != "" {
		return false, "外部模式:geo-pybrowser 由外部进程托管,不支持重拉更新"
	}
	if s.opts.BinPath != "" {
		return false, "已显式指定 bin_path,更新由运维替换该文件后重启,不走重拉"
	}
	return true, ""
}

// Refresh 主动检查中心是否有新版 geo-pybrowser,有则「先取后换」拉取入缓存,并按需热重启子进程换用新版。
// 单飞(refreshing 守护,人工/周期共用)。requireIdle=true(自动更新)时,热替换前贴身复查空闲、有活跃任务则
// 不打断(留待下次空闲/重启生效);false(人工重拉)时立即换。返回是否实际重启换新 + 错误(错误已写入状态机)。
//
// 同步执行(下载可能数十~上百 MB,数分钟):调用方(HTTP handler / 周期 loop)应在 goroutine 里跑,
// 前端轮询 DistStatus 看进度。
func (s *Supervisor) Refresh(ctx context.Context, requireIdle bool) (bool, error) {
	if ok, reason := s.CanRefresh(); !ok {
		return false, errors.New(reason)
	}
	s.distMu.Lock()
	if s.refreshing {
		s.distMu.Unlock()
		return false, errors.New("已有更新在进行中,请稍候")
	}
	s.refreshing = true
	s.distMu.Unlock()
	defer func() {
		s.distMu.Lock()
		s.refreshing = false
		s.distMu.Unlock()
	}()

	s.distSet(DistChecking, "正在检查中心是否有新版本…")
	// resolveBinary 确保缓存为「当前可得到的最新」(版本不一致则「先取后换」拉新;更新失败沿用旧缓存),
	// 返回稳定的缓存二进制路径(路径固定,版本体现在文件内容 + 缓存戳)。
	bin, err := s.resolveBinary()
	if err != nil {
		return false, err
	}
	// 是否需要重启子进程换新:比对「缓存当前版本」与「运行中进程启动时的版本」。
	// 中心不可达(resolveBinary 沿用旧缓存)或本就最新时 newSha==runningSha → 不打扰健康进程。
	newSha := readCacheStamp(s.opts.CacheDir)
	s.mu.Lock()
	running := s.running
	runningSha := s.runningBinSha
	s.mu.Unlock()
	// 健康进程已是该版本 → 不打扰。newSha=="" 视为「版本无法判定且本轮未取到新版」(无戳旧缓存 + 中心不可达):
	// 此时根本没有新版可换,同样不重启,避免人工重拉白白打断在途任务。
	if running && s.Healthy() && (newSha == "" || strings.EqualFold(newSha, runningSha)) {
		s.distReady(bin, "", newSha)
		return false, nil
	}
	s.swapBinary(bin, requireIdle)
	return true, nil
}

// swapBinary 把当前应运行的二进制切到 bin 并确保子进程在跑:
//   - 子进程在跑 → 置 swapPending + 杀旧进程,reaper→monitor 立即以新 curBin 重启(热替换);
//   - 子进程没在跑 → 直接 launch;若 monitor 看护 goroutine 还没起(首拉失败的情形)则补起。
//
// launch 内有 running 互斥,与 monitor 的退避重启并发安全(谁先抢到谁拉起,另一方 no-op 后重新同步)。
func (s *Supervisor) swapBinary(bin string, requireIdle bool) {
	s.mu.Lock()
	s.curBin = bin
	if s.stopping { // 停机中不再换/不再拉(与 launch 守卫同口径,防 Stop 后复活孤儿)
		s.mu.Unlock()
		return
	}
	running := s.running
	var proc *os.Process
	if s.cmd != nil {
		proc = s.cmd.Process
	}
	monitorStarted := s.monitorStarted
	s.mu.Unlock()

	if running && proc != nil {
		// 子进程在跑 → 热替换(Kill 旧、monitor 用新 curBin 重启)。自动更新(requireIdle)在 Kill 前贴身复查
		// 空闲:有活跃任务则不打断,只把新版留在 curBin(下次崩溃重启/下轮空闲由 maybeAutoUpdate 据 runningBinSha
		// 重试),并点亮「有新版可更新」(新版已入缓存但未应用到运行进程)。空闲判定紧贴 Kill,TOCTOU 极窄。
		if requireIdle && !s.isIdle() {
			s.distMarkUpdateAvailable()
			s.log.Info("pybrowser 新版已入缓存,但当前有活跃任务,暂不热替换(下次空闲/重启自动生效)")
			return
		}
		s.mu.Lock()
		s.swapPending = true
		s.mu.Unlock()
		s.log.Info("pybrowser 热替换二进制:终止旧子进程,monitor 将以新版重启")
		_ = proc.Kill() // reaper Wait 到退出 → monitor 见 swapPending 立即用新 curBin 重启
		return
	}
	// 子进程没在跑(首拉失败 / 崩溃后无缓存重拉成功 / 停机已被上面拦掉)→ 直接拉起。无在途任务可打断,
	// 故不受 requireIdle 约束(否则未运行时 isIdle 探测必失败→永不拉起,即 updateLoop 自动恢复被挡死的回归)。
	if e := s.launch(); e != nil {
		s.log.Warn("pybrowser 拉起新二进制失败", zap.Error(e))
		return
	}
	if !monitorStarted {
		s.mu.Lock()
		s.monitorStarted = true
		s.mu.Unlock()
		go s.monitor()
		go s.waitHealthy()
		go s.livenessLoop()
	}
}

// updateLoop 低频(默认 6h)版本复检:中心更新 geo-pybrowser 后,节点不必等 geo-server 重启即可换新。
// warmup 后开始,周期触发 maybeAutoUpdate。外部模式不自管更新(由外部进程托管)。
func (s *Supervisor) updateLoop() {
	const (
		warmup   = 5 * time.Minute
		interval = 6 * time.Hour
	)
	if s.opts.ExternalURL != "" || s.opts.BinPath != "" {
		return // 外部模式 / 显式 bin_path:不自管更新
	}
	select {
	case <-s.stopCh:
		return
	case <-time.After(warmup):
	}
	for {
		s.maybeAutoUpdate()
		select {
		case <-s.stopCh:
			return
		case <-time.After(interval):
		}
	}
}

// maybeAutoUpdate 廉价比对(仅拉中心 .sha256 文本,不下载整包):
//   - 与缓存一致 → 无动作;
//   - 中心暂不可达(want 空)→ 信任现状,下轮再说;
//   - 有新版:置「有新版」标志;空闲(无活跃浏览器上下文)则自动 Refresh 换新,否则留待空闲轮 / 人工重拉
//     (热替换会中断在途任务,故有活跃任务时绝不自动打断)。
func (s *Supervisor) maybeAutoUpdate() {
	select {
	case <-s.stopCh:
		return // 停机中不发起更新(避免停机窗口内下载/换新建出孤儿)
	default:
	}
	want := s.expectedArchiveSha()
	if want == "" {
		return // 中心暂不可达,信任现状,下轮再说
	}
	cached := readCacheStamp(s.opts.CacheDir)
	s.mu.Lock()
	running := s.running
	runningSha := s.runningBinSha
	s.mu.Unlock()
	cacheStale := !strings.EqualFold(want, cached)               // 缓存需更新到新版
	procStale := running && !strings.EqualFold(want, runningSha) // 运行进程还没跑上新版(含上轮 busy 延后的换新)
	if !cacheStale && !procStale {
		return // 缓存与运行进程都已是 want
	}
	s.distMarkUpdateAvailable()
	// 仅当进程【在跑】时才要求空闲(避免打断在途任务);没在跑就没有任务可打断,直接放行去拉取+拉起——
	// 否则未运行时 isIdle 探测 /v1/pool/stats 必失败(连接被拒),会把「首拉失败/崩溃后无缓存」节点的自动恢复
	// 也一并挡死(updateLoop 是此形态唯一自动恢复通道)。
	if running && !s.isIdle() {
		s.log.Info("pybrowser 检测到中心新版,但有活跃任务/不可探测空闲,延后更新(空闲后自动 / 可手动重拉)",
			zap.String("want_sha", want))
		return
	}
	s.log.Info("pybrowser 检测到中心新版且当前空闲/未运行,自动更新", zap.String("want_sha", want))
	if _, err := s.Refresh(context.Background(), true); err != nil { // requireIdle=true:换新前再贴身复查空闲
		s.log.Warn("pybrowser 自动更新失败(下轮重试 / 可手动重拉)", zap.Error(err))
	}
}

// isIdle 子进程常驻池当前可证明空闲(无活跃上下文)。查询失败/不可探测一律按【非空闲】,使自动更新偏向
// 「不打断在途任务」——修正旧实现「探测失败按空闲」的反向安全偏置(高负载时 /v1/pool/stats 恰最易超时)。
func (s *Supervisor) isIdle() bool {
	n, ok := s.activeContexts()
	return ok && n == 0
}

// activeContexts 查子进程常驻池的活跃上下文数。ok=false 表示无法判定(未起/不健康/超时/非 200/解析失败)。
func (s *Supervisor) activeContexts() (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.baseURL+"/v1/pool/stats", nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, false
	}
	defer func() { _, _ = io.Copy(io.Discard, resp.Body); _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, false
	}
	var st struct {
		ContextCount int `json:"context_count"`
	}
	if json.NewDecoder(resp.Body).Decode(&st) != nil {
		return 0, false
	}
	return st.ContextCount, true
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// 极不可能;退化为固定串会破坏安全,故 panic 让启动期暴露。
		panic("pybrowser: 无法生成随机 token: " + err.Error())
	}
	return hex.EncodeToString(b)
}

func boolEnv(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
