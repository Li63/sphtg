// Package browser 是 go-rod 浏览器实例的工厂与"按账号隔离指纹"的会话管理。
//
// 设计:
//   - 一个进程一个公共 *rod.Browser(headless 共享 chromium 启动开销)
//   - 但每个账号独立 *rod.Browser 上下文,通过 Incognito 拿到隔离的 cookie jar / storage
//   - 给每个账号派生一组"稳定但唯一"的指纹:UA / 视口 / 语言 / 时区 / 平台 / WebGL
//     派生策略 = FNV(account_id) → 在固定值池里选一个,同账号永远拿到同一组
//
// 接口:
//
//	mgr := browser.New(opts)
//	ctx, _ := mgr.IsolatedContextFor(accountID)
//	page, err := ctx.NewPage()       // 这个 page 已经注入了该账号的全部指纹
//	defer page.Close()
//
// 注意:
//   - 真实 chromium 进程在 Manager 第一次需要时才拉起(惰性)
//   - 同账号多次 IsolatedContextFor() 拿到的是同一个 browserContext 复用,
//     避免反复创建/销毁 incognito 上下文带来的开销
//   - Manager.Close() 会一并关掉所有派生上下文与底层 browser
package browser

import (
	"context"
	"crypto/hmac"
	cryptorand "crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	neturl "net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

// Options 浏览器选项。
type Options struct {
	Headless     bool   // true=无头(生产), false=带界面(开发调试)
	ChromiumPath string // 空 → 走 Installer 自动解析(env / PATH / 自动下载)
	UserDataDir  string // 共享 cookies/storage 的根目录(每个平台账号下可再分子目录)

	// Installer 负责"chromium 在哪"的解析,空时 New() 会用 ChromiumPath 退化构造一个。
	// 推荐由调用方注入(app.go 用主 logger 构造),便于把下载进度落到主日志。
	Installer *Installer
}

// Manager 单实例浏览器管理器。
//
// 多代理隔离设计:
//   - 每个不同的 proxy URL 对应独立的 chromium 进程(launcher.Proxy 是启动参数,
//     无法跑起来后再换);空串视为"无代理 root 进程"
//   - 同一个 chromium 进程内按 accountID 起 Incognito 上下文,做 cookie/storage 隔离
//   - 派生指纹仍按 accountID 走 (UA/视口/时区/WebGL),保证同账号永远一致
//
// 锁分层:
//   - binMu 保护 chromium 路径解析(可能阻塞数分钟的网络下载)
//   - mu    保护 browsers / contexts map(短临界区)
//     两者**不嵌套**——避免长 IO 持锁阻塞其他账号分配。
type Manager struct {
	opts      Options
	installer *Installer

	binMu   sync.Mutex
	binPath string

	mu sync.Mutex
	// credentialHMACKey exists only for this Manager lifetime. Metric callers
	// pass canonical credential material; only its keyed digest enters context
	// map keys, so cookie/token values cannot be recovered by enumerating likely
	// credentials from a memory snapshot of the key names.
	credentialHMACKey [32]byte
	// browsers 按 proxyURL 复用 chromium 进程(空串=无代理)
	browsers map[string]*rod.Browser
	// contexts key = legacy "<proxyURL>|<accountID>" or metric's opaque
	// credential-aware variant; both end in "|<accountID>" for fail-safe cleanup.
	contexts map[string]*rod.Browser
	// lastRecreate 按 proxyURL 记录上次重建浏览器的时刻,给 RecreateBrowser 去抖:并发多个发布
	// 同时撞上同一被毒化浏览器时只让第一个真重建,避免互相把对方刚建的新浏览器又关掉的抖动。
	lastRecreate map[string]time.Time
	closed       atomic.Bool
}

// New 构造但不启动浏览器。真正的 chromium 进程在第一次 NewPage 时拉起。
func New(opts Options) *Manager {
	inst := opts.Installer
	if inst == nil {
		// 退化:调用方没注入 Installer 也能跑(用 ChromiumPath / env / 自动下载)
		inst = NewInstaller(InstallOptions{ExplicitPath: opts.ChromiumPath})
	}
	m := &Manager{
		opts:      opts,
		installer: inst,
		browsers:  map[string]*rod.Browser{},
		contexts:  map[string]*rod.Browser{},
	}
	if _, err := cryptorand.Read(m.credentialHMACKey[:]); err != nil {
		panic(fmt.Sprintf("browser: initialize credential context key: %v", err))
	}
	return m
}

// resolveBin 解析 chromium 路径(可能阻塞 N 分钟下载)。**不持有 m.mu**。
//
// 解析结果缓存到 m.binPath;多次并发调用合并(用 binMu 串行,只有第一次发生 IO)。
func (m *Manager) resolveBin() (string, error) {
	m.binMu.Lock()
	if m.binPath != "" {
		bin := m.binPath
		m.binMu.Unlock()
		return bin, nil
	}
	m.binMu.Unlock()
	// 锁外 IO
	bin, err := m.installer.Resolve(context.Background())
	if err != nil {
		return "", fmt.Errorf("resolve chromium: %w", err)
	}
	m.binMu.Lock()
	if m.binPath == "" {
		m.binPath = bin
	}
	m.binMu.Unlock()
	return bin, nil
}

// ensureBrowserLocked 启动 rod browser(指定 proxyURL,空串=无代理)。
//
// 调用方需持 m.mu。**前提**:bin 路径已先解析好(走 resolveBin 锁外解析)。
func (m *Manager) ensureBrowserLocked(proxyURL, bin string) (*rod.Browser, error) {
	if m.closed.Load() {
		return nil, errors.New("browser manager closed")
	}
	if b, ok := m.browsers[proxyURL]; ok {
		return b, nil
	}

	// chromium 的 --proxy-server 不接受 URL 里嵌入 user:pass — 直接传整串会报
	// net::ERR_NO_SUPPORTED_PROXIES。所以这里把认证段剥掉,只把 scheme://host:port
	// 给 launcher.Proxy,认证留给 setupProxyAuth 后续走 CDP Fetch.continueWithAuth。
	cleanProxy, proxyUser, proxyPass := splitProxyAuth(proxyURL)

	l := launcher.New().
		Bin(bin).
		Headless(m.opts.Headless).
		NoSandbox(true).
		Set("disable-gpu", "").
		Set("disable-dev-shm-usage", "").
		// 隐藏 webdriver 标记(基础反检测,真正的反检测靠每账号注入脚本)
		Set("disable-blink-features", "AutomationControlled")

	if cleanProxy != "" {
		l = l.Proxy(cleanProxy)
	}
	if m.opts.UserDataDir != "" {
		// 按 proxyURL 分子目录,避免多代理共用一份 cookie 缓存彼此污染
		l = l.UserDataDir(filepath.Join(m.opts.UserDataDir, proxyDirKey(proxyURL)))
	}

	u, err := l.Launch()
	if err != nil {
		// 常见错误:Linux 服务器缺 chromium 依赖 .so 库(libgbm/libnss/libxkbcommon/...)
		// 给出 hint,避免运维一头雾水
		hint := hintForLaunchError(err)
		if hint != "" {
			return nil, fmt.Errorf("launch chromium (proxy=%q): %w\n%s", cleanProxy, err, hint)
		}
		return nil, fmt.Errorf("launch chromium (proxy=%q): %w", cleanProxy, err)
	}
	b := rod.New().ControlURL(u)
	if err := b.Connect(); err != nil {
		return nil, fmt.Errorf("connect chromium (proxy=%q): %w", cleanProxy, err)
	}
	// 代理带 basic auth → 启用 Fetch domain + 永久监听 authRequired 事件,
	// 用 CDP Fetch.continueWithAuth 应答凭据。chromium 拿不到 URL 里的 user:pass,
	// 这是 chromium 官方推荐的接入路径。
	if proxyUser != "" {
		if err := setupProxyAuth(b, proxyUser, proxyPass); err != nil {
			_ = b.Close()
			return nil, fmt.Errorf("setup proxy auth (proxy=%q): %w", cleanProxy, err)
		}
	}
	m.browsers[proxyURL] = b
	return b, nil
}

// splitProxyAuth 把 "http://user:pass@host:port" 拆成 ("http://host:port", "user", "pass")。
//
// chromium 的 --proxy-server 只接受 scheme://host:port,URL 里夹 userinfo 会被它
// 当成无效格式直接拒(net::ERR_NO_SUPPORTED_PROXIES)。所以我们必须把 userinfo
// 抽出来单独走 CDP Fetch domain 喂给浏览器。
//
// 解析失败 / 没有 userinfo 时原样返回,user/pass 为空。
func splitProxyAuth(proxyURL string) (cleanURL, user, pass string) {
	if proxyURL == "" {
		return "", "", ""
	}
	u, err := neturl.Parse(proxyURL)
	if err != nil || u.User == nil {
		return proxyURL, "", ""
	}
	user = u.User.Username()
	pass, _ = u.User.Password()
	u.User = nil
	return u.String(), user, pass
}

// setupProxyAuth 启用 Fetch domain 并起一条常驻 goroutine,持续应答代理 basic auth。
//
// 必须先用 b.EnableDomain 带参数 enable:rod 的 EachEvent 在注册 Fetch.* 回调时,
// 会自动调用 EnableDomain(sessionID, &FetchEnable{}) 用零值再 enable 一次;
// EnableDomain 按 sessionID+method 在 b.states 缓存"是否已 enable",我们先入缓存,
// 后续重复 enable 就会被跳过,HandleAuthRequests=true / Patterns 不会被零值覆盖。
//
// Patterns 必须给一条 URLPattern:"*",否则 Fetch domain 实质未拦截任何请求。
// 代价:所有请求都会被暂停一次,FetchRequestPaused 回调里立刻 ContinueRequest 放行。
// chromium 本地 CDP 单次 roundtrip ~1ms,登录页 ~几百请求,总开销可控。
//
// goroutine 在 b.ctx(Manager.Close 时取消)后自动退出。
func setupProxyAuth(b *rod.Browser, user, pass string) error {
	b.EnableDomain("", &proto.FetchEnable{
		HandleAuthRequests: true,
		Patterns: []*proto.FetchRequestPattern{
			{URLPattern: "*"},
		},
	})

	go b.EachEvent(
		func(e *proto.FetchAuthRequired) {
			_ = proto.FetchContinueWithAuth{
				RequestID: e.RequestID,
				AuthChallengeResponse: &proto.FetchAuthChallengeResponse{
					Response: proto.FetchAuthChallengeResponseResponseProvideCredentials,
					Username: user,
					Password: pass,
				},
			}.Call(b)
		},
		func(e *proto.FetchRequestPaused) {
			// 非 auth 暂停 → 直接放行,保持页面正常加载
			_ = proto.FetchContinueRequest{RequestID: e.RequestID}.Call(b)
		},
	)()
	return nil
}

// hintForLaunchError 给典型 chromium 启动失败配套修复 hint。
//
// 服务器(Ubuntu/Debian/CentOS)新部署时 chromium 二进制虽然下载好了,
// 但运行时需要系统已装一堆 .so 依赖(GTK / nss / xkbcommon / cups / 字体等)。
// rod 下载的是绿色版二进制,不会带这些依赖,缺一个就启动失败,错误里只透露文件名。
// 这里把常见的缺失库映射成可复制的 apt-get / yum 命令,大幅降低部署门槛。
func hintForLaunchError(err error) string {
	msg := err.Error()

	// 库名 → 修复命令
	type fix struct{ lib, hint string }
	knownMissing := []fix{
		{"libgbm", "Linux 缺 libgbm(headless 离屏渲染必需);Ubuntu/Debian 见下方一键命令;CentOS/Alibaba → yum install -y mesa-libgbm nss libXScrnSaver alsa-lib"},
		{"libnss", "缺 nss 库:apt-get install -y libnss3 libnspr4 / yum install -y nss"},
		{"libxkbcommon", "缺 libxkbcommon:apt-get install -y libxkbcommon0 / yum install -y libxkbcommon"},
		{"libasound", "缺 alsa-lib:Ubuntu/Debian → apt-get install -y libasound2t64 || apt-get install -y libasound2;CentOS/Alibaba → yum install -y alsa-lib"},
		{"libatk", "缺 atk 库:apt-get install -y libatk1.0-0t64 libatk-bridge2.0-0t64 || apt-get install -y libatk1.0-0 libatk-bridge2.0-0"},
		{"libgtk", "缺 GTK:apt-get install -y libgtk-3-0t64 || apt-get install -y libgtk-3-0"},
		{"libfontconfig", "缺字体配置:apt-get install -y libfontconfig1 fontconfig"},
		{"FontConfig", "缺字体配置:apt-get install -y libfontconfig1 fontconfig"},
		{"libpangocairo", "缺 pango:apt-get install -y libpango-1.0-0 libpangocairo-1.0-0"},
	}
	for _, f := range knownMissing {
		if containsCI(msg, f.lib) {
			return "🔧 推荐修复:" + f.hint +
				"\n\n如果不确定缺哪些库,Ubuntu/Debian 可一键装齐(已兼容 24.04+ 的 t64 改名):\n" +
				"  t(){ apt-cache show \"${1}t64\" >/dev/null 2>&1 && echo \"${1}t64\" || echo \"$1\"; }; \\\n" +
				"  apt-get update && apt-get install -y libgbm1 libnss3 libnspr4 $(t libasound2) libxshmfence1 \\\n" +
				"    libxkbcommon0 libxcomposite1 libxdamage1 libxfixes3 libxrandr2 libxtst6 $(t libcups2) libdrm2 \\\n" +
				"    $(t libatk1.0-0) $(t libatk-bridge2.0-0) libcairo2 libpango-1.0-0 libpangocairo-1.0-0 \\\n" +
				"    $(t libgtk-3-0) libfontconfig1 fontconfig"
		}
	}
	return ""
}

func containsCI(s, substr string) bool {
	// 简易 case-insensitive contains;chromium 的报错都是英文,无需 unicode
	for i := 0; i+len(substr) <= len(s); i++ {
		if equalFoldASCII(s[i:i+len(substr)], substr) {
			return true
		}
	}
	return false
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca >= 'A' && ca <= 'Z' {
			ca += 32
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 32
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// proxyDirKey 把 proxyURL 转成可用作目录名的短哈希,避开 :// 和密码字符。
// 空串映射为 "default"。
func proxyDirKey(proxyURL string) string {
	if proxyURL == "" {
		return "default"
	}
	h := sha1.Sum([]byte(proxyURL))
	return "p_" + hex.EncodeToString(h[:6])
}

// NewPage 取一个新 page(不带账号隔离,给保活探活之类的临时用,默认无代理)。
func (m *Manager) NewPage() (*rod.Page, error) {
	bin, err := m.resolveBin()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	b, err := m.ensureBrowserLocked("", bin)
	if err != nil {
		return nil, err
	}
	return b.Page(proto.TargetCreateTarget{URL: "about:blank"})
}

// IsolatedContext 一个账号专属的浏览器上下文 + 派生的指纹。
type IsolatedContext struct {
	mgr         *Manager
	accountID   int64
	proxyURL    string
	browser     *rod.Browser // incognito 上下文
	fingerprint Fingerprint
}

// IsolatedContextFor 为 accountID 取/创建独立的浏览器上下文(默认无代理)。
//
// 同 accountID 多次调用拿到的是同一个 IsolatedContext(复用 incognito 上下文)。
// 老代码兼容:browserpub 仍用这个签名,行为不变。
func (m *Manager) IsolatedContextFor(accountID int64) (*IsolatedContext, error) {
	return m.IsolatedContextForWithProxy(accountID, "")
}

// IsolatedContextForWithProxy 同 IsolatedContextFor,但走指定代理。
//
// proxyURL 形如 "http://user:pass@1.2.3.4:31000",空串 = 无代理。
// 同一个 proxyURL 复用同一个底层 chromium 进程(--proxy-server 启动参数无法热切),
// 同一个 accountID+proxyURL 组合复用同一个 incognito 上下文,跨组合则各自独立。
func (m *Manager) IsolatedContextForWithProxy(accountID int64, proxyURL string) (*IsolatedContext, error) {
	return m.isolatedContextForWithProxyKey(accountID, proxyURL, contextKey(proxyURL, accountID))
}

// MetricIsolatedContextForWithProxy is the metric-only credential-aware
// variant. The opaque credential material is HMACed with a process-memory key;
// the raw bundle and HMAC key are never retained in the reuse map or logs.
// Same account+proxy+scope+credential material reuses one context, while any
// credential change automatically gets a clean incognito context.
func (m *Manager) MetricIsolatedContextForWithProxy(accountID int64, proxyURL string, credentialMaterial []byte, scope string) (*IsolatedContext, error) {
	return m.isolatedContextForWithProxyKey(accountID, proxyURL,
		m.metricContextMapKey(proxyURL, accountID, credentialMaterial, scope))
}

func (m *Manager) isolatedContextForWithProxyKey(accountID int64, proxyURL, key string) (*IsolatedContext, error) {
	// 锁外解析 chromium 路径(可能阻塞下载);锁内只做 map 查找 + launcher 启动
	bin, err := m.resolveBin()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed.Load() {
		return nil, errors.New("browser manager closed")
	}
	if ctx, ok := m.contexts[key]; ok {
		return &IsolatedContext{
			mgr: m, accountID: accountID, proxyURL: proxyURL,
			browser: ctx, fingerprint: deriveFingerprint(accountID),
		}, nil
	}
	root, err := m.ensureBrowserLocked(proxyURL, bin)
	if err != nil {
		return nil, err
	}
	// Incognito 给隔离的 cookie jar / storage / cache,同账号始终复用一个,
	// 跨账号绝不共享,避免一个浏览器实例多账号串味被风控批量识别。
	//
	// 超时盒:Incognito 是 CDP 调用(Target.createBrowserContext),且这里持有全局 m.mu ——
	// chromium 被前一个「导航黑洞」tab 拖垮时它可能无界阻塞,从而把锁攥死、波及所有租户的建页。
	// 加截止盒后超时即报错释放锁;CancelTimeout 解绑该截止,返回的 incognito 走父(长生)ctx,
	// 不会 20s 后自爆。
	rt := root.Timeout(pageSetupTimeout)
	inc, err := rt.Incognito()
	if err != nil {
		return nil, fmt.Errorf("incognito: %w", err)
	}
	inc = inc.CancelTimeout()
	m.contexts[key] = inc
	return &IsolatedContext{
		mgr: m, accountID: accountID, proxyURL: proxyURL,
		browser: inc, fingerprint: deriveFingerprint(accountID),
	}, nil
}

func contextKey(proxyURL string, accountID int64) string {
	return proxyURL + "|" + fmt.Sprintf("%d", accountID)
}

func (m *Manager) metricContextMapKey(proxyURL string, accountID int64, credentialMaterial []byte, scope string) string {
	mac := hmac.New(sha256.New, m.credentialHMACKey[:])
	_, _ = mac.Write([]byte("geo-metric-browser-context-v1\x00"))
	_, _ = mac.Write([]byte(scope))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write(credentialMaterial)
	// 128 keyed bits are ample for an in-process map identity. accountID stays
	// at the suffix so existing fail-safe account cleanup can remove every
	// credential variant without knowing or exposing its digest.
	token := hex.EncodeToString(mac.Sum(nil)[:16])
	return proxyURL + "|metric:" + token + "|" + fmt.Sprintf("%d", accountID)
}

// ProxyURL 当前隔离上下文绑定的代理,空串=无代理。
func (c *IsolatedContext) ProxyURL() string { return c.proxyURL }

// pageSetupTimeout 建 tab + 注入指纹的每个 CDP 调用的超时盒。chromium 被前一个「导航黑洞」
// tab(如 CSDN 云盾黑洞)拖垮时,这些本地 CDP 调用也可能无界阻塞 —— 绝不能让建页拖死整个
// 发文/测评 worker。与 metric prober/viewer.go 的「单次 CDP 调用现派生 page.Timeout」同款防线。
const pageSetupTimeout = 20 * time.Second

// tabCreateTimeout 建 tab 的「非毒化」超时盒上限。健康共享浏览器建 tab <1s;给 30s 余量后仍未
// 返回,判定共享 chromium 已被前一个卡死 worker 毒化/无响应,返回 ErrBrowserUnresponsive 让
// 适配器层丢弃重建。绝不用 browser 级 Timeout()+CancelTimeout()(见 createTabBounded 命门)。
const tabCreateTimeout = 30 * time.Second

// pageCloseTimeout bounds teardown of a poisoned/navigating target. rod's
// Page.Close waits for TargetDestroyed and can otherwise block forever.
const pageCloseTimeout = 5 * time.Second

// ErrBrowserUnresponsive 建 tab 超时 = 共享 chromium 无响应(多半被前一个卡死的发布 worker 毒化)。
// 适配器(providerAdapter.NewPageForAccount)据此丢弃该浏览器、重建全新 chromium 并重试一次,
// 避免一个卡死的浏览器让后续每个发布的建 tab 都无界挂起(各撑到 8min 看门狗)→ 级联堵死整条队列。
var ErrBrowserUnresponsive = errors.New("browser unresponsive (create tab timed out)")

// NewPage 在该隔离上下文里新建 page,并立刻注入指纹覆盖脚本。
//
// 指纹注入的四个 CDP 调用各自现派生 page.Timeout(d) 加超时盒(rod 的 Timeout 从派生时刻起算
// deadline、不复用克隆,故每次都现派生),chromium 被「导航黑洞」tab 拖垮时它们不会无界阻塞。
func (c *IsolatedContext) NewPage() (*rod.Page, error) {
	page, err := c.createTabBounded()
	if err != nil {
		return nil, err
	}
	// 视口
	if err := page.Timeout(pageSetupTimeout).SetViewport(&proto.EmulationSetDeviceMetricsOverride{
		Width:             c.fingerprint.ViewportW,
		Height:            c.fingerprint.ViewportH,
		DeviceScaleFactor: 1,
		Mobile:            false,
	}); err != nil {
		closePageQuietly(page)
		return nil, fmt.Errorf("set viewport: %w", err)
	}
	// UA + 语言 + 平台 + ⭐Client Hints(userAgentData)。
	//
	// 命门(2026-06-20 真站二分定位的 jianshu/bilibili 发文失败根因):只用 CDP 改 UA **字符串**、不改
	// `navigator.userAgentData`(Client Hints,默认仍是真实浏览器值),会造成「UA 字符串说 Chrome/131
	// 但 userAgentData 是真实版本」的**自相矛盾** → jianshu 等据 Client Hints 校验一致性的站点判异常、
	// 编辑器不初始化、标题框永不出现。故**连 userAgentData 一并伪造到与 UA 字符串同一版本/平台**
	// (buildUAMetadata),整套保持一致;版本用 UA 池里的稳定版(jianshu 与 bilibili 都接受)。
	// 先把伪造 UA 的 Chrome 版本对齐到**真实浏览器版本**(命门:jianshu 等能探到真实浏览器版本,UA
	// 字符串伪造成别的版本就判矛盾挂掉;故 UA 版本必须 == 真实版本)。再据对齐后的 UA 构造一致的
	// userAgentData。OS/品牌段仍按账号指纹保留多样性,只对齐版本。
	ua := c.fingerprint.UA
	if r, e := page.Timeout(pageSetupTimeout).Eval(`() => navigator.userAgent`); e == nil && r != nil {
		ua = alignChromeVersion(ua, r.Value.Str())
	}
	if err := page.Timeout(pageSetupTimeout).SetUserAgent(&proto.NetworkSetUserAgentOverride{
		UserAgent:         ua,
		AcceptLanguage:    c.fingerprint.AcceptLanguage,
		Platform:          c.fingerprint.Platform,
		UserAgentMetadata: buildUAMetadata(ua),
	}); err != nil {
		closePageQuietly(page)
		return nil, fmt.Errorf("set ua: %w", err)
	}
	// 时区(非致命:旧 chrome 不支持就跳过)
	_ = proto.EmulationSetTimezoneOverride{TimezoneID: c.fingerprint.Timezone}.Call(page.Timeout(pageSetupTimeout))
	// 注入指纹覆盖脚本:webdriver / WebGL vendor / chrome.runtime
	if _, err := page.Timeout(pageSetupTimeout).EvalOnNewDocument(c.fingerprint.OverrideJS()); err != nil {
		closePageQuietly(page)
		return nil, fmt.Errorf("eval fingerprint override: %w", err)
	}
	return page, nil
}

// closePageQuietly 关 tab 兜底:本身加超时盒,防一个已卡死的 chromium 让 Close 也无界挂起。
func closePageQuietly(page *rod.Page) {
	_ = rod.Try(func() { page.Timeout(pageSetupTimeout).MustClose() })
}

// buildUAMetadata 据伪造 UA 串构造与之**一致**的 Client Hints(navigator.userAgentData)。
//
// 命门:只改 UA 字符串而 userAgentData 不改会自相矛盾(UA 说 Chrome/131、Client Hints 是真实版本),
// 被据 Client Hints 校验一致性的站点(jianshu 编辑器)判异常。版本主号与平台都从 UA 串取,使
// brands/fullVersion/platform 与 UA 字符串整套对齐。取不到版本就返 nil(让浏览器用真实 Client Hints,
// 总比"字符串伪造、数据真实"的不一致好)。
func buildUAMetadata(ua string) *proto.EmulationUserAgentMetadata {
	major := chromeMajor(ua)
	if major == "" {
		return nil
	}
	plat, platVer := "Windows", "10.0.0"
	if strings.Contains(ua, "Macintosh") || strings.Contains(ua, "Mac OS X") {
		plat, platVer = "macOS", "10.15.7"
	}
	full := major + ".0.0.0"
	brands := []*proto.EmulationUserAgentBrandVersion{
		{Brand: "Chromium", Version: major},
		{Brand: "Google Chrome", Version: major},
		{Brand: "Not_A Brand", Version: "24"},
	}
	fullList := []*proto.EmulationUserAgentBrandVersion{
		{Brand: "Chromium", Version: full},
		{Brand: "Google Chrome", Version: full},
		{Brand: "Not_A Brand", Version: "24.0.0.0"},
	}
	return &proto.EmulationUserAgentMetadata{
		Brands:          brands,
		FullVersionList: fullList,
		FullVersion:     full,
		Platform:        plat,
		PlatformVersion: platVer,
		Architecture:    "x86",
		Bitness:         "64",
		Mobile:          false,
	}
}

// alignChromeVersion 把 spoofUA 里的 "Chrome/<ver>" 替换成 realUA 里的真实 Chrome 版本(整串,
// 如 "128.0.6613.137")。jianshu 命门:UA 版本必须 == 真实浏览器版本,否则判矛盾挂。任一方取不到
// 版本或本就相同则原样返回(不破坏)。
func alignChromeVersion(spoofUA, realUA string) string {
	realVer := chromeVersionToken(realUA)
	spoofVer := chromeVersionToken(spoofUA)
	if realVer == "" || spoofVer == "" || realVer == spoofVer {
		return spoofUA
	}
	return strings.Replace(spoofUA, "Chrome/"+spoofVer, "Chrome/"+realVer, 1)
}

// chromeVersionToken 取 UA 里 "Chrome/" 后到下一个空格的版本串(如 "131.0.0.0");无则空串。
func chromeVersionToken(ua string) string {
	const k = "Chrome/"
	i := strings.Index(ua, k)
	if i < 0 {
		return ""
	}
	rest := ua[i+len(k):]
	if sp := strings.IndexByte(rest, ' '); sp >= 0 {
		return rest[:sp]
	}
	return rest
}

// chromeMajor 取 UA 里 Chrome 主版本号(如 "131");取不到返空串。
func chromeMajor(ua string) string {
	const k = "Chrome/"
	i := strings.Index(ua, k)
	if i < 0 {
		return ""
	}
	rest := ua[i+len(k):]
	end := len(rest)
	for j := 0; j < len(rest); j++ {
		if rest[j] < '0' || rest[j] > '9' {
			end = j
			break
		}
	}
	return rest[:end]
}

// createTabBounded 建 tab(Target.createTarget)并加「非毒化」超时盒。
//
// 命门:建 tab 绝不能用 browser 级 Timeout()+CancelTimeout() 包 c.browser.Page() —— Page() 会在那个
// 超时 ctx 之下 initEvents,CancelTimeout 级联取消 page 自己的 sessionCtx、连根杀掉该 page 的事件
// 系统(已复现验证)。故这里用 goroutine 跑 Page()(挂长生 ctx,事件系统不被毒化)+ select 兜超时:
// 超时即放弃该 goroutine 并返回 ErrBrowserUnresponsive,由适配器丢弃重建浏览器再试。被放弃的 goroutine
// 在浏览器随后被重建关闭时会出错收尾;万一它超时后才返回 page,因 ch 有缓冲不阻塞、page 随旧浏览器
// 关闭一并释放。这取代旧版「建 tab 挂长生 ctx 卡死全交 8min 看门狗」——避免一个卡死浏览器级联堵队列。
func (c *IsolatedContext) createTabBounded() (*rod.Page, error) {
	type res struct {
		p *rod.Page
		e error
	}
	ch := make(chan res, 1)
	go func() {
		p, e := c.browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		ch <- res{p, e}
	}()
	select {
	case r := <-ch:
		if r.e != nil {
			return nil, fmt.Errorf("create tab: %w", r.e)
		}
		return r.p, nil
	case <-time.After(tabCreateTimeout):
		return nil, ErrBrowserUnresponsive
	}
}

// ClosePageBounded closes a tab without allowing rod.Page.Close to pin a
// worker forever. The outer timer also covers waiting for rod's targetsLock,
// which a page context timeout alone cannot interrupt.
func ClosePageBounded(page *rod.Page, timeout time.Duration) error {
	if page == nil {
		return nil
	}
	if timeout <= 0 {
		timeout = pageCloseTimeout
	}
	result := make(chan error, 1)
	go func() {
		var closeErr error
		panicErr := rod.Try(func() { closeErr = page.Timeout(timeout).Close() })
		if panicErr != nil {
			result <- panicErr
			return
		}
		result <- closeErr
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-result:
		return err
	case <-timer.C:
		return fmt.Errorf("close page timed out after %s", timeout)
	}
}

// DiscardAccountContext synchronously removes every credential variant for one
// account+proxy pair (plus the legacy publisher context), then best-effort
// disposes those incognito contexts. This keeps the public publisher contract
// unchanged while ensuring metric digest variants cannot survive teardown.
func (m *Manager) DiscardAccountContext(accountID int64, proxyURL string) error {
	if m == nil || accountID == 0 {
		return nil
	}
	prefix := proxyURL + "|"
	suffix := "|" + fmt.Sprintf("%d", accountID)
	var old []*rod.Browser
	m.mu.Lock()
	for key, ctxBrowser := range m.contexts {
		if strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) {
			old = append(old, ctxBrowser)
			delete(m.contexts, key)
		}
	}
	m.mu.Unlock()
	return discardContextBrowsers(old)
}

// DiscardMetricContext removes exactly one metric credential/scope identity.
// It is used for ephemeral manual-candidate validation without tearing down
// the still-open interactive manual session for the same account and proxy.
func (m *Manager) DiscardMetricContext(accountID int64, proxyURL string, credentialMaterial []byte, scope string) error {
	if m == nil || accountID == 0 {
		return nil
	}
	key := m.metricContextMapKey(proxyURL, accountID, credentialMaterial, scope)
	m.mu.Lock()
	old := m.contexts[key]
	delete(m.contexts, key)
	m.mu.Unlock()
	if old == nil {
		return nil
	}
	return discardContextBrowsers([]*rod.Browser{old})
}

// DiscardAllAccountContexts is the fail-safe used when a persisted proxy can
// no longer be resolved during teardown. Account IDs are globally unique, so
// removing every proxy-specific context for that account cannot affect other
// enterprises sharing those proxy Chromium processes.
func (m *Manager) DiscardAllAccountContexts(accountID int64) error {
	if m == nil || accountID == 0 {
		return nil
	}
	suffix := "|" + fmt.Sprintf("%d", accountID)
	var old []*rod.Browser
	m.mu.Lock()
	for key, ctx := range m.contexts {
		if strings.HasSuffix(key, suffix) {
			old = append(old, ctx)
			delete(m.contexts, key)
		}
	}
	m.mu.Unlock()
	return discardContextBrowsers(old)
}

func discardContextBrowsers(old []*rod.Browser) error {
	if len(old) == 0 {
		return nil
	}
	results := make(chan error, len(old))
	for _, ctxBrowser := range old {
		go func(b *rod.Browser) {
			ctx, cancel := context.WithTimeout(context.Background(), pageCloseTimeout)
			defer cancel()
			var closeErr error
			panicErr := rod.Try(func() { closeErr = b.Context(ctx).Close() })
			if panicErr != nil {
				results <- panicErr
				return
			}
			results <- closeErr
		}(ctxBrowser)
	}
	timer := time.NewTimer(pageCloseTimeout)
	defer timer.Stop()
	var firstErr error
	for range old {
		select {
		case err := <-results:
			if err != nil && firstErr == nil {
				firstErr = err
			}
		case <-timer.C:
			return fmt.Errorf("discard account contexts timed out after %s", pageCloseTimeout)
		}
	}
	return firstErr
}

// RecreateBrowser 丢弃某 proxyURL 的浏览器与其全部隔离上下文,使下次 IsolatedContextForWithProxy
// 重建一个全新 chromium。用于「建 tab 超时=共享浏览器被前一个卡死 worker 毒化/无响应」后自愈。
//
// 旧浏览器异步 Close(它可能已无响应,绝不在锁内 Close 阻塞,否则又把锁/调用方攥死);关不掉就泄漏
// 一个 chromium 进程,远比让坏浏览器堵死整条队列好。丢 map 引用才是关键 —— 下次按需建全新实例;
// 旧浏览器一关,其上所有 incognito 上下文与卡死的建页 goroutine 一并出错收尾。
func (m *Manager) RecreateBrowser(proxyURL string) {
	m.mu.Lock()
	// 去抖:刚重建过(同一被毒化浏览器被多个并发发布同时投诉)就别再重建,否则会把第一个调用刚
	// 建好的新浏览器又关掉。窗口取 tabCreateTimeout 量级,足以覆盖一波并发投诉。
	if t, ok := m.lastRecreate[proxyURL]; ok && time.Since(t) < tabCreateTimeout {
		m.mu.Unlock()
		return
	}
	if m.lastRecreate == nil {
		m.lastRecreate = map[string]time.Time{}
	}
	m.lastRecreate[proxyURL] = time.Now()
	prefix := proxyURL + "|"
	for key := range m.contexts {
		if strings.HasPrefix(key, prefix) {
			delete(m.contexts, key)
		}
	}
	old := m.browsers[proxyURL]
	delete(m.browsers, proxyURL)
	m.mu.Unlock()
	if old != nil {
		go func() { _ = rod.Try(func() { _ = old.Close() }) }()
	}
}

// FingerprintFor 暴露给调用方查看,主要用于日志/排错。
func (c *IsolatedContext) FingerprintFor() Fingerprint { return c.fingerprint }

// AccountID 当前上下文绑定的账号 ID。
func (c *IsolatedContext) AccountID() int64 { return c.accountID }

// Close 关闭所有浏览器进程(进程退出时调)。
func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed.Store(true)
	for _, c := range m.contexts {
		_ = c.Close()
	}
	m.contexts = nil
	var firstErr error
	for _, b := range m.browsers {
		if err := b.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	m.browsers = nil
	return firstErr
}

// Available 浏览器是否可用。
func (m *Manager) Available() bool {
	// Creating a browser context may hold mu while waiting on Chromium. The
	// scheduler must never wait on that lock just to check shutdown state.
	return !m.closed.Load()
}

// ── 指纹派生 ─────────────────────────────────────────────────────────────

// Fingerprint 一个账号的浏览器指纹(派生 + 固定)。
//
// DeviceMemory / HardwareConcurrency / ConnectionRTT 都跟真实用户机型对齐:
// 4GB 内存 + 4 核 CPU 的低端机、8GB+8 核的中端机、16GB+16 核的高端机,跟
// viewport 派生时挑同档位避免"4K 屏 + 4GB 内存"这种不可能组合。这些字段
// 是字节系反爬深度检测的重点 — 真实 navigator 上都有,headless chromium
// 不主动设就是 undefined/null,直接暴露。
type Fingerprint struct {
	UA                  string
	AcceptLanguage      string
	Platform            string
	Timezone            string
	ViewportW           int
	ViewportH           int
	WebGLVendor         string
	WebGLRenderer       string
	DeviceMemory        int // 4/8/16(GB)
	HardwareConcurrency int // 4/8/16(逻辑核数)
	ConnectionRTT       int // 50-150 ms 之间,模拟正常宽带延迟
	ConnectionDownlink  int // 5/10/20 Mbps
}

// OverrideJS 生成注入到 page 的 JS,在文档加载前覆盖 navigator / WebGL 等指纹。
//
// 不追求"完美反指纹"(没人能),但要让单租户长期跑下不被字节系反爬当机器人。
// 每项都对应字节/豆包风控里被验证过的检测点 — 见块内注释。
//
// 编辑这里时记住:每个 try 块独立 + 失败静默,某项 patch 失败不影响后续。
func (f Fingerprint) OverrideJS() string {
	maxTouch := 0
	if f.Platform == "MacIntel" || f.Platform == "Win32" {
		maxTouch = 0 // 桌面 = 0
	}
	return fmt.Sprintf(`
(() => {
  // 1) navigator.webdriver = false — 最基础的 headless 标识
  try { Object.defineProperty(navigator, 'webdriver', { get: () => false, configurable: true }); } catch(e){}

  // 2) navigator.platform / languages — UA 跟 platform 不配是常见 leak
  try { Object.defineProperty(navigator, 'platform', { get: () => %q, configurable: true }); } catch(e){}
  try { Object.defineProperty(navigator, 'languages', { get: () => [%q], configurable: true }); } catch(e){}

  // 3) WebGL 三件套:vendor / renderer / 扩展列表 / shader 精度
  //    豆包风控会读 getSupportedExtensions() 拼指纹,headless chromium 的扩展集
  //    跟真实 Chrome 不一样;getShaderPrecisionFormat 也是常见检测维度。
  try {
    const _getParameter = WebGLRenderingContext.prototype.getParameter;
    WebGLRenderingContext.prototype.getParameter = function (p) {
      if (p === 37445) return %q;  // UNMASKED_VENDOR_WEBGL
      if (p === 37446) return %q;  // UNMASKED_RENDERER_WEBGL
      return _getParameter.call(this, p);
    };
    // WebGL2 同样 patch
    if (typeof WebGL2RenderingContext !== 'undefined') {
      const _getParameter2 = WebGL2RenderingContext.prototype.getParameter;
      WebGL2RenderingContext.prototype.getParameter = function (p) {
        if (p === 37445) return %q;
        if (p === 37446) return %q;
        return _getParameter2.call(this, p);
      };
    }
  } catch(e){}

  // 4) chrome.runtime 假装存在 — headless 默认无 chrome.* 全家桶
  try {
    window.chrome = window.chrome || {};
    window.chrome.runtime = window.chrome.runtime || { OnInstalledReason: {}, PlatformOs: {} };
    window.chrome.app = window.chrome.app || { isInstalled: false };
    window.chrome.csi = window.chrome.csi || function(){};
    window.chrome.loadTimes = window.chrome.loadTimes || function(){};
  } catch(e){}

  // 5) plugins 列表 — headless plugins.length === 0 是典型机器人特征。
  //    用 PluginArray + Plugin 原型构造,通过 instanceof 类型检查。
  try {
    const fakePlugin = (name, desc, filename) => {
      const p = Object.create(Plugin.prototype);
      Object.defineProperties(p, {
        name:        { value: name },
        description: { value: desc },
        filename:    { value: filename },
        length:      { value: 1 },
      });
      return p;
    };
    const plugins = [
      fakePlugin('PDF Viewer',        'Portable Document Format', 'internal-pdf-viewer'),
      fakePlugin('Chrome PDF Viewer', '',                         'mhjfbmdgcfjbbpaeojofohoefgiehjai'),
      fakePlugin('Chromium PDF Viewer','',                        'internal-pdf-viewer'),
    ];
    const arr = Object.create(PluginArray.prototype);
    plugins.forEach((p, i) => { arr[i] = p; arr[p.name] = p; });
    Object.defineProperty(arr, 'length', { value: plugins.length });
    Object.defineProperty(navigator, 'plugins', { get: () => arr, configurable: true });
  } catch(e){}

  // 6) visibilityState 强制 visible(关键):headless 默认 hidden 让豆包/DeepSeek
  //    走"后台 lifecycle":登录 modal 不渲染、流式 SSE 暂停。
  try {
    Object.defineProperty(document, 'visibilityState',       { get: () => 'visible', configurable: true });
    Object.defineProperty(document, 'hidden',                { get: () => false,     configurable: true });
    Object.defineProperty(document, 'webkitVisibilityState', { get: () => 'visible', configurable: true });
    Object.defineProperty(document, 'webkitHidden',          { get: () => false,     configurable: true });
    const origAdd = document.addEventListener;
    document.addEventListener = function(type, listener, options) {
      if (type === 'visibilitychange' || type === 'webkitvisibilitychange') return;
      return origAdd.call(this, type, listener, options);
    };
  } catch(e){}

  // 7) permissions.query 全枚举返合理值 — headless 大量权限返 'prompt',真实 Chrome
  //    多数返 'granted' 或 'denied'。只 patch notifications 不够,常见检测点还包括
  //    geolocation / clipboard-read / camera / microphone / persistent-storage。
  try {
    if (navigator.permissions && navigator.permissions.query) {
      const orig = navigator.permissions.query.bind(navigator.permissions);
      const fakeStates = {
        notifications: 'default',
        geolocation:   'prompt',
        camera:        'prompt',
        microphone:    'prompt',
        'clipboard-read':  'prompt',
        'clipboard-write': 'granted',
        'persistent-storage': 'granted',
      };
      navigator.permissions.query = function(p) {
        const name = p && p.name;
        if (name in fakeStates) {
          return Promise.resolve({ state: fakeStates[name], onchange: null });
        }
        return orig(p);
      };
    }
  } catch(e){}

  // 8) navigator.connection — 真实 chrome 永远有 NetworkInformation 对象。
  //    缺失会被风控当 headless 标识(行为是 navigator.connection === undefined)。
  try {
    const conn = {
      effectiveType: '4g',
      rtt:        %d,
      downlink:   %d,
      saveData:   false,
      type:       'wifi',
      onchange:   null,
      addEventListener: function(){}, removeEventListener: function(){},
    };
    Object.defineProperty(navigator, 'connection',     { get: () => conn, configurable: true });
    Object.defineProperty(navigator, 'mozConnection',  { get: () => conn, configurable: true });
    Object.defineProperty(navigator, 'webkitConnection',{ get: () => conn, configurable: true });
  } catch(e){}

  // 9) deviceMemory / hardwareConcurrency / maxTouchPoints — 跟 UA 一致
  try {
    Object.defineProperty(navigator, 'deviceMemory',        { get: () => %d, configurable: true });
    Object.defineProperty(navigator, 'hardwareConcurrency', { get: () => %d, configurable: true });
    Object.defineProperty(navigator, 'maxTouchPoints',      { get: () => %d, configurable: true });
  } catch(e){}

  // 10) Canvas fingerprint 噪声 — 同 chromium build 渲染同 canvas 输出 byte-identical,
  //     字节系反爬把这个当主指纹之一。给 toDataURL / getImageData 输出加亚像素扰动,
  //     视觉无感知但 hash 改变。同账号每次跑出来的扰动是稳定的(用 fingerprint 派生
  //     的 seed),所以同账号指纹长期稳定,不会被"指纹漂移"风控盯上。
  try {
    const seed = %d;  // 同账号每次启动都一样,跨账号不同
    let rngState = seed >>> 0;
    const rng = function() {
      // 简易 xorshift32,每次返回 [0,1)
      rngState ^= rngState << 13; rngState >>>= 0;
      rngState ^= rngState >>> 17; rngState >>>= 0;
      rngState ^= rngState << 5;  rngState >>>= 0;
      return (rngState >>> 0) / 4294967296;
    };
    const origToDataURL = HTMLCanvasElement.prototype.toDataURL;
    HTMLCanvasElement.prototype.toDataURL = function() {
      try {
        const ctx = this.getContext('2d');
        if (ctx) {
          // 给整个 canvas 加 1px 微噪声(透明度 +0.003)
          const w = this.width, h = this.height;
          if (w > 0 && h > 0) {
            const img = ctx.getImageData(0, 0, w, h);
            for (let i = 3; i < img.data.length; i += 4 * 50) {
              img.data[i] = Math.max(0, Math.min(255, img.data[i] + (rng() < 0.5 ? -1 : 1)));
            }
            ctx.putImageData(img, 0, 0);
          }
        }
      } catch(e){}
      return origToDataURL.apply(this, arguments);
    };
    const origGetImageData = CanvasRenderingContext2D.prototype.getImageData;
    CanvasRenderingContext2D.prototype.getImageData = function() {
      const data = origGetImageData.apply(this, arguments);
      try {
        for (let i = 0; i < data.data.length; i += 4 * 100) {
          data.data[i] = Math.max(0, Math.min(255, data.data[i] + (rng() < 0.5 ? -1 : 1)));
        }
      } catch(e){}
      return data;
    };
  } catch(e){}

  // 11) AudioContext fingerprint 噪声 — 字节反爬另一个常用指纹。
  //     OfflineAudioContext.startRendering 输出在同 chromium build 是 byte-identical,
  //     给 createOscillator / createDynamicsCompressor 的 getChannelData 加微噪声扰动。
  try {
    const origGetChannelData = AudioBuffer.prototype.getChannelData;
    AudioBuffer.prototype.getChannelData = function() {
      const data = origGetChannelData.apply(this, arguments);
      try {
        // 给后 1/10 加亚精度扰动(听觉无感知,指纹 hash 改变)
        const start = Math.floor(data.length * 0.9);
        for (let i = start; i < data.length; i += 100) {
          data[i] += (Math.random() - 0.5) * 1e-7;
        }
      } catch(e){}
      return data;
    };
  } catch(e){}

  // 12) ChromeDriver / 自动化框架残留指纹清理。
  //     cdc_ 前缀是 selenium ChromeDriver 的注入痕迹,虽然 go-rod 本身不注入,
  //     某些 chromium 构建或上游补丁可能带,反爬扫到立刻判机器人。便宜的兜底,扫一遍删掉。
  try {
    Object.getOwnPropertyNames(window).filter(function(k){ return k.indexOf('cdc_') === 0; })
      .forEach(function(k){ try { delete window[k]; } catch(e){} });
  } catch(e){}

  // 13) Notification.permission 强制 'default'。CDP 启用环境下偶发返回 'denied',
  //     真实 chrome 新装/无活动域名时是 'default',与之对齐避免被指纹检测当差异点。
  try {
    if (typeof Notification !== 'undefined') {
      Object.defineProperty(Notification, 'permission', { get: function(){ return 'default'; }, configurable: true });
    }
  } catch(e){}

  // 14) navigator.getBattery — 桌面 headless chromium 常缺 Battery API(navigator.getBattery
  //     === undefined),真实桌面 Chrome 有;字节系/抗指纹框架(luna)把它列为机器人检测维度。
  //     返回"满电、不在充放电计时"的合理只读对象。仅在缺失时补,不覆盖真实实现。
  try {
    if (!('getBattery' in navigator)) {
      const battery = {
        charging: true, chargingTime: 0, dischargingTime: Infinity, level: 1.0,
        onchargingchange: null, onchargingtimechange: null,
        ondischargingtimechange: null, onlevelchange: null,
        addEventListener: function(){}, removeEventListener: function(){},
        dispatchEvent: function(){ return true; },
      };
      Object.defineProperty(navigator, 'getBattery', {
        value: function(){ return Promise.resolve(battery); },
        configurable: true, writable: true,
      });
    }
  } catch(e){}
})();
`,
		f.Platform, f.AcceptLanguage,
		f.WebGLVendor, f.WebGLRenderer,
		f.WebGLVendor, f.WebGLRenderer,
		f.ConnectionRTT, f.ConnectionDownlink,
		f.DeviceMemory, f.HardwareConcurrency, maxTouch,
		f.deviceFingerprintSeed())
}

// deviceFingerprintSeed 给 Canvas 噪声派生稳定 seed,同账号每次启动同样的扰动模式。
// 用 viewport+ua 拼起来哈希,viewport 已经按 accountID 派生过,所以也是同账号稳定。
func (f Fingerprint) deviceFingerprintSeed() uint32 {
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s|%d|%d|%s", f.UA, f.ViewportW, f.ViewportH, f.WebGLRenderer)
	v := h.Sum32()
	if v == 0 {
		v = 1 // xorshift 不能 seed=0
	}
	return v
}

// 指纹池子:常见但不极端的真实浏览器配置,
// 由 hash(accountID) 选择,同账号永远稳定。
var (
	uaPool = []string{
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/129.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36",
	}
	platformPool = []string{"Win32", "Win32", "Win32", "MacIntel", "MacIntel"} // 与 uaPool 对应同索引
	viewportPool = []struct{ W, H int }{
		{1920, 1080}, {1366, 768}, {1536, 864}, {1440, 900},
		{1280, 720}, {1600, 900}, {2560, 1440},
	}
	languagePool = []string{"zh-CN,zh;q=0.9", "zh-CN,zh;q=0.9,en;q=0.8"}
	// 仅保留东八区(UTC+8)时区:Asia/Urumqi 在标准 IANA tzdata 中为 UTC+6,
	// 会与国内东八区代理出口 IP 形成 2 小时时差冲突并直接触发平台风控验证码。
	timezonePool = []string{
		"Asia/Shanghai", "Asia/Chongqing", "Asia/Harbin",
	}
	webglVendorPool = []struct{ Vendor, Renderer string }{
		{"Google Inc. (Intel)", "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
		{"Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1660 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
		{"Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 580 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
		{"Apple Inc.", "Apple M1"},
		{"Intel Inc.", "Intel Iris Plus Graphics 645"},
	}
	// 硬件档位池:同一档位的 memory + cpu cores 相互合理(避免 4GB + 16 核这种不可能组合)。
	// 字节风控会综合判断,矛盾组合直接标"伪造指纹"。
	hardwarePool = []struct {
		Memory, CPU int
	}{
		{4, 4},   // 低端
		{8, 8},   // 中端
		{8, 4},   // 中端混搭
		{16, 8},  // 主流游戏机型
		{16, 16}, // 高端
	}
	// 网络档位池:rtt(ms) + downlink(Mbps)。模拟正常宽带,不要给极端值(0/1Gbps 都可疑)。
	networkPool = []struct {
		RTT, Downlink int
	}{
		{50, 10}, {100, 10}, {80, 20}, {150, 5},
	}
)

// deriveFingerprint 根据 accountID 派生稳定指纹。
//
// 用 4 个独立的 hash 输入,让各维度选择独立(避免同一种子在多个池子里都拿"第 1 个")。
func deriveFingerprint(accountID int64) Fingerprint {
	h := func(salt string) uint32 {
		hh := fnv.New32a()
		_, _ = hh.Write([]byte(salt))
		_, _ = fmt.Fprintf(hh, ":%d", accountID)
		return hh.Sum32()
	}
	uaIdx := int(h("ua")) % len(uaPool)
	vp := viewportPool[int(h("viewport"))%len(viewportPool)]
	wg := webglVendorPool[int(h("webgl"))%len(webglVendorPool)]
	hw := hardwarePool[int(h("hw"))%len(hardwarePool)]
	nw := networkPool[int(h("net"))%len(networkPool)]

	return Fingerprint{
		UA:                  uaPool[uaIdx],
		Platform:            platformPool[uaIdx], // 与 UA 配对,避免 macOS UA 配 Win32 platform
		AcceptLanguage:      languagePool[int(h("lang"))%len(languagePool)],
		Timezone:            timezonePool[int(h("tz"))%len(timezonePool)],
		ViewportW:           vp.W,
		ViewportH:           vp.H,
		WebGLVendor:         wg.Vendor,
		WebGLRenderer:       wg.Renderer,
		DeviceMemory:        hw.Memory,
		HardwareConcurrency: hw.CPU,
		ConnectionRTT:       nw.RTT,
		ConnectionDownlink:  nw.Downlink,
	}
}
