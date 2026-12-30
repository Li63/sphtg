// Package prober 实现 AI 平台询问适配器。
//
// 架构:**规则驱动 + 通用引擎**(类比 publish/browserpub)
//   - prober.go        Prober interface + Factory(按 platform_code 查规则构造 Prober)
//   - common.go        所有平台共用的工具(stealth、流式等待、文本清洗、截图基操)
//   - rule_prober.go   唯一 Prober 实现:按 rule.Rule 跑通用询问引擎
//
// 新增平台不需要写 Go 代码:在 admin 端 metric_rules 添加一条规则即可。
// 内置豆包/DeepSeek 的默认规则在 metric/rule/seed.go 启动时幂等写入。
package prober

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

// 错误分类(对应 prober 失败的几大类,scheduler 据此决定是否重试 / 是否冻结账号)。
var (
	ErrLoginRequired = errors.New("prober: login required")
	ErrCaptcha       = errors.New("prober: captcha")
	ErrRateLimit     = errors.New("prober: rate limit")
	ErrAccountBanned = errors.New("prober: account banned")
	ErrPlatformDown  = errors.New("prober: platform down")
	ErrUnknown       = errors.New("prober: unknown")
)

// AskInput 单次询问的入参。
type AskInput struct {
	Question       string
	Account        *platform.Account
	ProxyURL       string
	ScreenshotPath string
	Debug          bool
	Timeout        time.Duration
	// BrandNames 可选,用于答复文本里判断"是否提到该企业品牌"。
	BrandNames []string
	// GuidedFollowUp 仅用于可见度任务灰度：首轮未命中时在同一会话继续发送固定引导词。
	// 启用该能力的调用方必须强制走 Python 引擎；Go rule prober 不解释此字段。
	GuidedFollowUp GuidedFollowUp

	// CaptchaVisionURL 验证码「视觉识别」内部端点全 URL(回环 base+路径;supervisor token 由 Python 自带);
	// 空=未配。撞到「按描述多选」九宫格时 Python 同步 POST 九宫格图+描述到此拿匹配格子,再自行点选/拖拽。
	CaptchaVisionURL string
	// CaptchaSolveURL 给 Python 测评执行器调用共享打码服务;空=未启用。
	CaptchaSolveURL string

	// ── Debug 中间快照 ─────────────────────────────────────────────────
	//
	// Debug=true 时,worker 在五个关键节点抓截图 + 回调 OnSnapshot:
	//   navigated   → 导航到 HomeURL 之后(看 chromium 是否真打开了主页)
	//   input_ready → waitFirstSelector 命中输入框之后
	//   sent        → 点击 send_selector 或回车之后
	//   streaming   → WaitContentStable 首次内容稳定时
	//   done        → Ask 正常返回前(同主截图时刻,但用 fullpage 不走 ScreenshotConfig)
	//   error       → 任一错误路径(ErrLoginRequired / ErrCaptcha / 超时)
	//
	// screenshotPath 是相对文件名(<queryID>-<stage>.png),写在 ScreenshotDir 下;
	// 失败时为空。OnSnapshot 同步调用,service 层会写一行 metric_task_query_snapshots。
	ScreenshotDir      string
	QueryID            int64
	ExecutorInstanceID string
	DispatchOwner      string
	CredentialVersion  uint64
	OnSnapshot         func(stage, screenshotPath, url, note string)
}

type GuidedFollowUp struct {
	Enabled bool
	Prompt  string
}

type AskRound struct {
	Question       string
	ResponseText   string
	DurationMs     int
	MentionedBrand bool
	MentionRank    int
	Citations      []Citation
}

// AskResult 询问完成的结果。
type AskResult struct {
	// ScreenshotPath 仅在**确实写出了截图文件**时回传 in.ScreenshotPath(否则为空)。
	// 截图现在**无条件执行**(产品要求截图与分享链接两者都要):配了 ShareConfig 的平台
	// 既截图也抓 ShareURL,二者可并存;只有截图真没写出文件时这里才为空,
	// scheduler 据此把 metric_queries.screenshot_path 落空,避免存了路径却没文件 → 破图。
	ScreenshotPath string
	// ShareURL AI 平台对话分享链接(配了 ShareConfig 且抓取成功时非空)。
	ShareURL           string
	ResponseText       string
	DurationMs         int
	CaptchaPassedCount int
	MentionedBrand     bool
	MentionRank        int
	// Citations 答复的「联网搜索信源」(平台搜索结果卡片/引用区抓到的链接;配了规则 citation_selectors 才有)。
	// 用于报告信源追溯。各平台真实选择器需真站逆向后由 admin 配置,内置规则暂留空 → 多为 nil。
	Citations         []Citation
	FirstRound        *AskRound
	GuidedRound       *AskRound
	GuidedStatus      string
	GuidedErrorCode   string
	GuidedErrorDetail string
	ResultMode        string
	RefreshedBundle   *platform.CookieBundle
}

// LoginResult 扫码成功后的 cookies + page 句柄。
//
// Page 字段保持 non-nil:
//   - Login 内部不再立刻 close page,把它交给调用方(service)做被动验证码观察与最终凭据收集
//   - 调用方完成登录收尾后必须显式 Close,否则 chromium 进程泄漏
//
// 老调用方代码风格 `defer res.Page.Close()` 即可。Cookies 字段保留旧语义不变,
// 不再依赖 Page 的调用方可以忽略它。
type LoginResult struct {
	Cookies platform.CookieBundle
	Page    *rod.Page

	// ContextAccountID is the process-local negative identity of the one-shot
	// Go login context. The caller must discard it only after the final
	// cookie/storage collection is complete; this prevents both context leaks
	// and reuse of a previous login's credentials.
	ContextAccountID int64
}

// LoginCallbacks worker 跟 service 的回调约定。
//
// OnQR 必须给(老接口语义不变),其它字段都是 optional;debug 模式由 DebugEnabled
// 控制,worker 在 DebugEnabled=true 且 OnDebug 非空时,每个 5s 节流周期里
// 额外抓一张全屏 PNG + currentURL + describeLoginCheckStatus 推给 OnDebug。
//
// IsManualConfirmed 随 1.5s 登录检测节流读 DB。返回 true 只提示用户已完成操作；
// worker 仍必须等待 LoginCheck 与真实可编辑 composer 连续稳定命中。
type LoginCallbacks struct {
	OnQR              func(b64 string)
	OnDebug           func(screenshotB64, curURL string, ruleStatus []string)
	IsManualConfirmed func() bool
	DebugEnabled      bool

	// Interactive 交互式登录模式:用户在前端 viewer 里自己操作登录(输手机号/验证码/
	// 密码,或自己扫页面内二维码,并自行完成人机验证)。此模式下 worker 不抓二维码、
	// 不回调 OnQR,只轮询 LoginCheck DSL + 可编辑 composer 并监听 IsManualConfirmed。
	// 这是去二维码后的默认登录方式;扫码模式(Interactive=false)保留为兼容/兜底。
	Interactive bool

	// OnPageReady 仅交互式登录用:登录页打开并跑完 prepare_steps 后立即回调一次,
	// 把 *rod.Page 交给 service 注册进 sessionPages,让 viewer 从登录一开始就能连
	// (不必等到 captcha 阶段)。扫码模式留空。
	OnPageReady func(page *rod.Page)
}

// Prober 平台询问适配器统一接口。
type Prober interface {
	Code() string
	Name() string

	// Login 启动扫码会话:打开登录页 + 周期性回调 cb.OnQR(b64),一旦扫码成功立即
	// 返回 LoginResult。ctx.Done()/超时则返回相应 error。cb.DebugEnabled=true 时
	// 还会周期性回调 cb.OnDebug 推送 debug 快照。
	Login(ctx context.Context, mgr *browser.Manager, tenantID int64, proxyURL string,
		cb LoginCallbacks, expiresAt time.Time) (LoginResult, error)

	// CheckHealth 探测账号是否仍可用。
	CheckHealth(ctx context.Context, mgr *browser.Manager, account *platform.Account, proxyURL string) (platform.HealthReport, error)

	// Ask 一次完整询问:输入 → 等流式完成 → 截图 + 提文本。
	Ask(ctx context.Context, mgr *browser.Manager, in AskInput) (AskResult, error)
}

// Factory 按 platform_code 查 metric_rules 表构造 Prober。
//
// 每次 Get 都重新查 DB:规则改动即时生效,无需重启服务。
type Factory struct {
	rules *rule.Service
}

func NewFactory(rules *rule.Service) *Factory {
	return &Factory{rules: rules}
}

// Get 按 code 取 Prober;规则被禁用/不存在时返回 error。
func (f *Factory) Get(ctx context.Context, code string) (Prober, error) {
	if f.rules == nil {
		return nil, errors.New("prober factory: rule service nil")
	}
	r, err := f.rules.GetByCode(ctx, code)
	if err != nil {
		return nil, err
	}
	if r.Enabled == 0 {
		return nil, fmt.Errorf("prober: 平台 %q 已被禁用", code)
	}
	return NewRuleProber(r), nil
}

// ListEnabledCodes 列出当前已启用规则的 code 集合(用于 portal 前端展示平台选择列表)。
func (f *Factory) ListEnabledCodes(ctx context.Context) ([]string, error) {
	rules, err := f.rules.List(ctx, true, "")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		out = append(out, r.PlatformCode)
	}
	return out, nil
}

// PlatformInfo 平台的展示信息(供 portal 渲染选项)。
//
// Bound/Health/BindableReason 仅在 ListPlatformsForTenant 路径下被填充:
//   - Bound=true & Health="healthy" → 前端可勾选,任务跑得通
//   - Bound=true & Health!=healthy  → 前端置灰,tooltip 显示 BindableReason
//     (账号过期/封禁/状态未知 等)
//   - Bound=false                   → 前端置灰,tooltip "请先扫码登录"
//
// 这套字段让"测效果任务创建"页能拦住"勾了未登录平台 → 任务 100% 失败"的脚踩坑。
type PlatformInfo struct {
	Code           string `json:"code"`
	Name           string `json:"name"`
	Bound          bool   `json:"bound,omitempty"`
	Health         string `json:"health,omitempty"`
	BindableReason string `json:"bindable_reason,omitempty"`
	// AccountID:该 tenant 在该平台的账号 ID(bound=true 时才有值)。
	// 前端拿它直接调 POST /api/v1/portal/metric/accounts/:id/check 做主动保活检测。
	AccountID int64 `json:"account_id,omitempty"`
}

// ListPlatforms 列已启用平台的 code+name。
func (f *Factory) ListPlatforms(ctx context.Context) ([]PlatformInfo, error) {
	rules, err := f.rules.List(ctx, true, "")
	if err != nil {
		return nil, err
	}
	out := make([]PlatformInfo, 0, len(rules))
	for _, r := range rules {
		out = append(out, PlatformInfo{Code: r.PlatformCode, Name: r.PlatformName})
	}
	return out, nil
}
