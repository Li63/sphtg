// registry.go 提供 Publisher 实例的进程级注册表。
//
// 每个平台适配器在自己的 init() 里调 Register("code", ctor)。
// platform/service 在发布时按 platform_code 取 Publisher。
package platform

import (
	"fmt"
	"sync"

	"github.com/go-rod/rod"
)

// Constructor 平台适配器构造函数(由具体平台 init 注册)。
//
// 入参 deps 由调用方注入(通常是 browser.Manager 等共享资源)。
type Constructor func(deps Deps) (Publisher, error)

// Deps 适配器构造时需要的依赖集合。
//
// 不强制每个适配器都用全部字段;mock 不需要 browser,真实平台才用。
type Deps struct {
	Browser BrowserProvider
	// Captcha 可选:字符图片验证码识别器(如 B站发布弹的扭曲字符码)。
	// 为 nil 时适配器遇验证码回落 ErrCaptcha(人工兜底);非 nil 则自动识别+回填+重试。
	Captcha CaptchaSolver
}

// CaptchaSolver 把验证码图(jpeg/png 字节)识别成文本。
//
// 由 captchaocr.Engine(onnxruntime + ddddocr 模型)实现;放接口在此避免 platform 反向
// import 该包,且便于 mock / 关停。
type CaptchaSolver interface {
	Recognize(img []byte) (string, error)
}

// BrowserProvider 限定 browser.Manager 的最小接口,避免 platform 包反向 import infra/browser。
//
// 只 import go-rod/rod(叶子库),不 import infra/browser,保持原有解耦。
type BrowserProvider interface {
	Available() bool
	// NewPageForAccount 取一个按账号(+可选代理)隔离的浏览器页面用于发文。
	// 同账号复用稳定指纹/独立 cookie jar(由实现保证)。proxyURL 空=无代理。
	// 调用方用完**必须**调 PageSession.Release() 回收。
	NewPageForAccount(accountID int64, proxyURL string) (PageSession, error)
}

// AccountContextDiscarder is an optional BrowserProvider capability used by
// interactive/manual sessions. It forgets and closes only one account's
// isolated browser context, without restarting the proxy's shared Chromium.
type AccountContextDiscarder interface {
	DiscardAccountContext(accountID int64, proxyURL string) error
	DiscardAllAccountContexts(accountID int64) error
}

// PageSession 一次发文用的浏览器页面 + 释放钩子。
type PageSession interface {
	Page() *rod.Page
	Release()
}

var (
	regMu sync.RWMutex
	reg   = map[string]Constructor{}
)

// Register 在 init() 里被各平台子包调用。重复注册会 panic(便于发现 code 拼写冲突)。
func Register(code string, ctor Constructor) {
	if code == "" || ctor == nil {
		panic("platform.Register: empty code or nil ctor")
	}
	regMu.Lock()
	defer regMu.Unlock()
	if _, exists := reg[code]; exists {
		panic(fmt.Sprintf("platform.Register: code %q already registered", code))
	}
	reg[code] = ctor
}

// Known 列出所有已注册平台 code(给前端下拉框用)。
func Known() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]string, 0, len(reg))
	for k := range reg {
		out = append(out, k)
	}
	return out
}

// Build 按 code 构造 Publisher。
//
// 同一 code 可能被多次 Build(每条发布任务一个新实例),所以 ctor 应是轻量的。
func Build(code string, deps Deps) (Publisher, error) {
	regMu.RLock()
	ctor, ok := reg[code]
	regMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: platform %q", ErrUnsupported, code)
	}
	return ctor(deps)
}

// MustBuild 同 Build,失败 panic(测试 / 启动期用)。
func MustBuild(code string, deps Deps) Publisher {
	p, err := Build(code, deps)
	if err != nil {
		panic(err)
	}
	return p
}
