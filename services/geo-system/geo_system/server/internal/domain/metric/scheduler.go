// scheduler.go 测效果任务调度器。
//
// 职责:
//   - 后台 loop 拉 status=queued 的任务,在并发上限内派发执行
//   - 智能节流防封号:
//     全局并发      max_concurrency
//     单租户并发    per_tenant_concurrency
//     单账号最小间隔 per_account_cooldown_sec(查 metric_queries 历史)
//     单代理最小间隔 per_proxy_cooldown_sec
//   - 任务内多 query 按 task_window_minutes 均匀分布(智能时间打散),避免集中触发风控
//
// 所有调度参数从 system_settings 读,admin 改了即时生效(每 5s 刷新一次缓存)。
package metric

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/browserengine"
	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

// SchedulerConfig 调度配置(从 system_settings 拉)。
type SchedulerConfig struct {
	MaxConcurrency         int
	PerTenantConcurrency   int
	QueryMaxConcurrency    int
	QueryTenantConcurrency int
	QueryProxyConcurrency  int
	PerAccountCooldownSec  int
	PerProxyCooldownSec    int
	TaskWindowMinutes      int
	BannedThreshold        int
	CaptchaWaitSec         int

	// 截图清理相关
	ShotCleanupEnabled    bool // 总开关,false 时清理 loop 直接跳过
	ShotCompressAfterDays int  // N 天后 PNG → JPEG
	ShotDeleteAfterDays   int  // N 天后物理删除
	ShotCompressQuality   int  // JPEG 质量 1-100

	// 代理要求:true=必须有可用代理才跑 query(无代理直接 fail);
	// false=无代理也允许 fallback 裸跑(开发/小流量场景)
	RequireProxy bool

	// 多账号失败换号(0116):同一平台一企业可登录多个账号,提问随机选号。
	// 只有发送前明确的登录失效/账号封禁才换号；平台异常或派发结果不明禁止重放。
	//   MaxAccountTries       单个 query 最多尝试几个账号(含首个;1=不换号,回到旧行为)。
	//   AccountSwitchDelaySec 换号前等待秒数(保持同一租户的健康 IP,稍隔开避免同 IP 多号瞬时连发被风控)。
	MaxAccountTries       int
	AccountSwitchDelaySec int

	// GuidedFollowUpEnabled 灰度开启平台托管账号的“自然未命中后同会话固定引导”。默认关闭；
	// StartTask 仅为平台托管账号的每条 query 独立抽签并锁定 guidance_brand_name，执行期不再读实时值。
	GuidedFollowUpEnabled bool
}

// DefaultSchedulerConfig 默认值,在 system_settings 未配置时兜底。
func DefaultSchedulerConfig() SchedulerConfig {
	return SchedulerConfig{
		MaxConcurrency:         3,
		PerTenantConcurrency:   2,
		QueryMaxConcurrency:    8,
		QueryTenantConcurrency: 4,
		QueryProxyConcurrency:  2,
		PerAccountCooldownSec:  60,
		PerProxyCooldownSec:    30,
		TaskWindowMinutes:      15,
		BannedThreshold:        3,
		CaptchaWaitSec:         0, // server 端默认不等,直接 ErrCaptcha
		ShotCleanupEnabled:     true,
		ShotCompressAfterDays:  7,  // 一周后压
		ShotDeleteAfterDays:    60, // 两个月后删
		ShotCompressQuality:    75, // 实测 PNG→JPEG75 体积降 ~70% 且看得清文字
		RequireProxy:           false,
		MaxAccountTries:        3, // 默认最多试 3 个账号(单账号租户因无其它账号自然只试 1 次)
		AccountSwitchDelaySec:  8, // 换号前隔 8s(同 IP 不同号瞬时连发风险缓释)
		GuidedFollowUpEnabled:  false,
	}
}

// Settings 配置中心的 key 集中定义。
const (
	settingsCategory = "metric"

	keyMaxConcurrency         = "max_concurrency"
	keyPerTenantConcurrency   = "per_tenant_concurrency"
	keyQueryMaxConcurrency    = "query_max_concurrency"
	keyQueryTenantConcurrency = "query_tenant_concurrency"
	keyQueryProxyConcurrency  = "query_proxy_concurrency"
	keyPerAccountCooldown     = "per_account_cooldown_sec"
	keyPerProxyCooldown       = "per_proxy_cooldown_sec"
	keyTaskWindowMinutes      = "task_window_minutes"
	keyBannedThreshold        = "banned_threshold_failures"
	keyCaptchaWaitSec         = "captcha_wait_sec"

	keyShotCleanupEnabled    = "shot_cleanup_enabled"
	keyShotCompressAfterDays = "shot_compress_after_days"
	keyShotDeleteAfterDays   = "shot_delete_after_days"
	keyShotCompressQuality   = "shot_compress_quality"

	keyRequireProxy = "require_proxy"

	keyProxyTenantCap = "proxy_tenant_cap"

	keyMaxAccountTries        = "max_account_tries"
	keyAccountSwitchDelaySec  = "account_switch_delay_sec"
	keyGuidedFollowUpEnabled  = "guided_follow_up_enabled"
	KeyAccountProbeEnabled    = "account_probe_enabled"
	KeyAccountProbeWebhookURL = "account_probe_webhook_url"
)

// defaultProxyTenantCap 共享模式下一条代理最多被几个企业共用(每企业仍跨所有平台 +
// 登录/query 用这同一个 IP)。1=一代理一企业(无共享,最稳);调大更省代理但同平台
// 矩阵号风控风险随之上升。企业开了「固定出口 IP」则不受此限。
const defaultProxyTenantCap = 2

// MetricSettings 注册到 systemsettings 的 spec,启动期写默认值。
//
// systemsettings 用字符串存所有值,Type 描述类型("int" / "string" / "bool"),
// 业务层通过 svc.Int(...) 拿回原始类型。
func MetricSettings() []systemsettings.Spec {
	d := DefaultSchedulerConfig()
	return []systemsettings.Spec{
		{Category: settingsCategory, Key: keyMaxConcurrency, Label: "全局并发上限", Type: "int", Default: strconv.Itoa(d.MaxConcurrency), Description: "测效果全局并发上限"},
		{Category: settingsCategory, Key: keyPerTenantConcurrency, Label: "单租户并发上限", Type: "int", Default: strconv.Itoa(d.PerTenantConcurrency), Description: "单租户并发上限"},
		{Category: settingsCategory, Key: keyQueryMaxConcurrency, Label: "全站询问并发上限", Type: "int", Default: strconv.Itoa(d.QueryMaxConcurrency), Description: "跨实例同时执行的监测询问数"},
		{Category: settingsCategory, Key: keyQueryTenantConcurrency, Label: "单租户询问并发上限", Type: "int", Default: strconv.Itoa(d.QueryTenantConcurrency), Description: "同一企业同时执行的监测询问数"},
		{Category: settingsCategory, Key: keyQueryProxyConcurrency, Label: "单代理询问并发上限", Type: "int", Default: strconv.Itoa(d.QueryProxyConcurrency), Description: "同一代理同时执行的监测询问数"},
		{Category: settingsCategory, Key: keyPerAccountCooldown, Label: "同账号询问间隔(秒)", Type: "int", Default: strconv.Itoa(d.PerAccountCooldownSec), Description: "同账号两次询问的最小间隔(秒)"},
		{Category: settingsCategory, Key: keyPerProxyCooldown, Label: "同代理 IP 询问间隔(秒)", Type: "int", Default: strconv.Itoa(d.PerProxyCooldownSec), Description: "同代理 IP 两次询问的最小间隔(秒)"},
		{Category: settingsCategory, Key: keyTaskWindowMinutes, Label: "单任务打散时长(分钟)", Type: "int", Default: strconv.Itoa(d.TaskWindowMinutes), Description: "单任务多 query 打散在多少分钟内"},
		{Category: settingsCategory, Key: keyBannedThreshold, Label: "风控判定失败次数", Type: "int", Default: strconv.Itoa(d.BannedThreshold), Description: "单账号连续失败几次算被风控"},
		{Category: settingsCategory, Key: keyCaptchaWaitSec, Label: "验证码等待时长(秒)", Type: "int", Default: strconv.Itoa(d.CaptchaWaitSec), Description: "遇到验证码时等待人工处理的秒数(0=直接失败)"},

		{Category: settingsCategory, Key: keyShotCleanupEnabled, Label: "截图周期清理", Type: "bool", Default: "true", Description: "截图周期清理总开关"},
		{Category: settingsCategory, Key: keyShotCompressAfterDays, Label: "截图压缩天数", Type: "int", Default: strconv.Itoa(d.ShotCompressAfterDays), Description: "截图保存超过几天后压缩成 JPEG(0=不压缩)"},
		{Category: settingsCategory, Key: keyShotDeleteAfterDays, Label: "截图删除天数", Type: "int", Default: strconv.Itoa(d.ShotDeleteAfterDays), Description: "截图保存超过几天后物理删除(0=永不删)"},
		{Category: settingsCategory, Key: keyShotCompressQuality, Label: "截图压缩质量", Type: "int", Default: strconv.Itoa(d.ShotCompressQuality), Description: "JPEG 压缩质量 1-100,75 实测体积降 ~70% 且文字清晰"},

		{Category: settingsCategory, Key: keyRequireProxy, Label: "强制使用代理 IP", Type: "bool", Default: "false", Description: "是否强制要求代理 IP(true=拿不到代理时登录、检测和 query 直接失败;false=普通企业可在无代理时使用服务器直连)。开启固定出口的企业始终禁止直连"},
		{Category: settingsCategory, Key: keyProxyTenantCap, Label: "共享代理·每代理企业数上限", Type: "int", Default: strconv.Itoa(defaultProxyTenantCap), Description: "普通共享模式下一条代理最多被几个企业的 AI 测评共用(每企业仍跨所有平台 + 登录/query 用同一 IP;1=不共享最稳,调大更省代理但同平台矩阵号风险上升)。企业开了「固定出口 IP」后不受此上限限制"},

		{Category: settingsCategory, Key: keyMaxAccountTries, Label: "单提问最多尝试账号数", Type: "int", Default: strconv.Itoa(d.MaxAccountTries), Description: "同一平台一企业可登录多个账号;仅在发送前确认登录失效、账号封禁，或平台托管账号输入框不可用且代理已排查时换号。平台托管账号最多换号一次;发送状态不明不换号。本值包含首个账号，1=不换号"},
		{Category: settingsCategory, Key: keyAccountSwitchDelaySec, Label: "换号前等待(秒)", Type: "int", Default: strconv.Itoa(d.AccountSwitchDelaySec), Description: "换到下一个账号前等待的秒数(同 IP 不同号瞬时连发风险缓释)"},
		{Category: settingsCategory, Key: keyGuidedFollowUpEnabled, Label: "未命中同会话引导快照", Type: "bool", Default: "false", Description: "仅对平台托管 AI 账号生效：开启后每条新建可见度查询独立随机取 0 或 1，取 1 且首轮未命中时在同一 AI 会话生成第二轮结果；企业自有账号始终保留自然回答。选择在任务启动时锁定，已入队查询不随后续开关变化"},
		{Category: settingsCategory, Key: KeyAccountProbeEnabled, Label: "运营 AI 账号工作日询问巡检", Type: "bool", Default: "false", Description: "周一至周五北京时间 10:00 对管理端每个 AI 账号提问一次；须先配置企业微信机器人地址"},
		{Category: settingsCategory, Key: KeyAccountProbeWebhookURL, Label: "账号巡检企业微信机器人地址", Type: "string", Default: "", Secret: true, Description: "仅支持企业微信机器人 webhook；地址保密存储，不回显"},
	}
}

// concurrentLimiter 基于 mutex+counter 的并发限制器,支持运行时动态调整 cap。
//
// 选这个而不是 buffered channel 的原因:配置变更要改 max,channel 的 cap 不能改,
// 重建 channel 会让"已占用 token 的 goroutine 释放到旧 channel"——token 泄漏
// 直至旧 channel 被 GC。改用 counter 后 cap 改了立即生效,已占用计数不丢。
type concurrentLimiter struct {
	mu  sync.Mutex
	cur int
	max int
}

func newConcurrentLimiter(max int) *concurrentLimiter {
	if max <= 0 {
		max = 1
	}
	return &concurrentLimiter{max: max}
}

// tryAcquire 非阻塞抢一个槽,成功返回 true。
func (c *concurrentLimiter) tryAcquire() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur >= c.max {
		return false
	}
	c.cur++
	return true
}

// release 归还一个槽。多还不致命(clamp 到 0)。
func (c *concurrentLimiter) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur > 0 {
		c.cur--
	}
}

// setMax 配置变更时调整上限;不影响已占用计数。
func (c *concurrentLimiter) setMax(n int) {
	if n <= 0 {
		n = 1
	}
	c.mu.Lock()
	c.max = n
	c.mu.Unlock()
}

// Scheduler 调度器。
// WechatNotifier 报告完成/评分告警的微信公众号推送钩子(需求3)。
// 由 app.go 注入 wechatmp.Service(其方法签名与此一致);nil 时不推送。
type WechatNotifier interface {
	NotifyReportReady(ctx context.Context, tenantID int64, brandName, taskName string, score int, reportPath string)
	NotifyScoreAlarm(ctx context.Context, tenantID int64, brandName, taskName string, score int, reportPath string)
}

type metricEngineRouter interface {
	WantsPython(browserengine.Action, int64, string) bool
	UsePython(browserengine.Action, int64, string) bool
	PythonHealthy() bool
	ShadowEnabled() bool
}

type Scheduler struct {
	repo        *Repository
	probers     *prober.Factory
	browser     *browser.Manager
	accountsSvc *platformaccount.Service
	proxySvc    *proxy.Service
	settings    *systemsettings.Service
	tenants     *tenant.Service
	analyzer    *Analyzer
	svc         *Service // 反向引用,自动模板转任务用
	log         *zap.Logger

	// 浏览器引擎路由(纯新增):默认 nil → 恒走 go(行为不变)。
	// app.go 在构造 pyClient/resolver 后经 SetEngineRouting 注入。
	pyClient     *pybrowser.Client
	engineRouter metricEngineRouter

	// 微信公众号推送钩子(需求3):报告完成/评分告警推送给运营关注者。app.go 注入 wechatmp.Service;nil=不推送。
	wechat WechatNotifier

	// shotRoot 截图绝对根目录(/opt/...storage/metric-screenshots);
	// DB 里只存 "<taskID>/<filename>.png" 这种相对路径,拼接时用此根目录。
	// 这样跨 CWD 部署也不会写错位置。
	shotRoot string

	// captchaVisionURL 验证码「视觉识别」内部端点全 URL(app.go 注入回环 base + 路径);
	// 空=未配(Python 遇「按描述多选」九宫格回落人工)。经 AskInput 下发给 Python 执行器。
	captchaVisionURL string
	captchaSolveURL  string
	// captchaAutoAvailable 在选引擎前检查现有 AI/打码配置；nil=不强制路由。
	captchaAutoAvailable func() bool

	stop               chan struct{}
	wg                 sync.WaitGroup
	dispatchInstanceID string
	dispatchActive     sync.Map

	globalLim  *concurrentLimiter
	tenantLims map[int64]*concurrentLimiter
	tenantMu   sync.Mutex

	inflightInsightsMu sync.Mutex
	inflightInsights   map[int64]int

	cfgCache SchedulerConfig
	cfgMu    sync.RWMutex

	// Test seams for scheduler state-machine tests. Production leaves both nil
	// and uses runQuery/analyzer.Build.
	runQueryOverride func(context.Context, *Task, *Query) error
	analyzeOverride  func(context.Context, int64) error
	probeAskOverride func(context.Context, int64, int64, probeQuestion) error
}

// NewScheduler 构造。shotRoot 是截图的绝对根目录(由 app.go 传 cfg.StoragePath("metric-screenshots"))。
func NewScheduler(
	repo *Repository,
	probers *prober.Factory,
	br *browser.Manager,
	accountsSvc *platformaccount.Service,
	proxySvc *proxy.Service,
	settings *systemsettings.Service,
	tenants *tenant.Service,
	analyzer *Analyzer,
	shotRoot string,
	log *zap.Logger,
) *Scheduler {
	cfg := loadConfig(settings)
	s := &Scheduler{
		repo:               repo,
		probers:            probers,
		browser:            br,
		accountsSvc:        accountsSvc,
		proxySvc:           proxySvc,
		settings:           settings,
		tenants:            tenants,
		analyzer:           analyzer,
		log:                log,
		stop:               make(chan struct{}),
		tenantLims:         map[int64]*concurrentLimiter{},
		cfgCache:           cfg,
		globalLim:          newConcurrentLimiter(cfg.MaxConcurrency),
		dispatchInstanceID: fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano()),
		shotRoot:           shotRoot,
	}
	return s
}

// SetService 反向注入 Service(因为 Service 也持有 Scheduler 引用会循环,
// app.go 装配时晚于 Scheduler.New 再调一次 SetService)。
func (s *Scheduler) SetService(svc *Service) {
	s.svc = svc
	if svc != nil {
		svc.desktopAnalysis = s.startDesktopAnalysis
	}
}

// SetCaptchaVisionURL 注入验证码视觉识别端点全 URL(回环);空=不启用,Python 遇码回落人工。
func (s *Scheduler) SetCaptchaVisionURL(url string) { s.captchaVisionURL = url }

func (s *Scheduler) SetCaptchaSolveURL(url string) { s.captchaSolveURL = url }

func (s *Scheduler) SetCaptchaAutoAvailable(check func() bool) { s.captchaAutoAvailable = check }

// SetEngineRouting 注入浏览器引擎路由(纯新增)。未注入时恒走 go(行为不变)。
func (s *Scheduler) SetEngineRouting(c *pybrowser.Client, r *browserengine.Resolver) {
	s.pyClient = c
	s.engineRouter = r
}

// SetWechatNotifier 注入微信公众号推送钩子(需求3:报告完成/评分告警推送运营关注者)。
func (s *Scheduler) SetWechatNotifier(n WechatNotifier) { s.wechat = n }

// engineFor freezes the primary executor before any irreversible Ask work.
// A configured Python route must never silently become Go because a transient
// /healthz probe missed its deadline: the Python transport itself is the
// authority and maps connection failures to terminal ErrUnknown.
func (s *Scheduler) engineFor(t *Task, q *Query, goProber prober.Prober) (prober.Engine, string, string, error) {
	reason := "configured_go"
	wantsPython := false
	if s.captchaAutoAvailable != nil && s.captchaAutoAvailable() && proberHasCaptchaRules(goProber) {
		wantsPython, reason = true, "captcha_required"
	} else if shouldUseGuidedFollowUp(q) {
		wantsPython, reason = true, "guided_required"
	} else if proberNeedsPython(goProber) {
		wantsPython, reason = true, "platform_required"
	} else if s.engineRouter != nil && s.engineRouter.WantsPython(browserengine.ActionMetric, t.TenantID, q.PlatformCode) {
		wantsPython, reason = true, "configured_python"
	}
	if !wantsPython {
		return prober.NewGoEngine(goProber, s.browser), browserengine.EngineGo, reason, nil
	}
	if s.pyClient == nil {
		if reason == "captcha_required" {
			return nil, browserengine.EnginePython, reason, pythonCaptchaUnavailable("Python 浏览器引擎未配置")
		}
		return nil, browserengine.EnginePython, reason,
			prober.WrapErr(prober.ErrUnknown, errors.New("Python 浏览器引擎未配置"))
	}
	if reason == "captcha_required" && s.engineRouter != nil && !s.engineRouter.PythonHealthy() {
		return nil, browserengine.EnginePython, reason, pythonCaptchaUnavailable("Python 浏览器引擎暂不可用")
	}
	return prober.NewPyEngine(s.pyClient, goProber, t.EvalKind, s.log), browserengine.EnginePython, reason, nil
}

func pythonCaptchaUnavailable(message string) error {
	return fmt.Errorf("%w: %w", prober.ErrPlatformDown, &pybrowser.APIError{
		Status: 200, Code: pybrowser.CodePlatformDown, Message: message,
		FailureStage: "browser_start", FailureReason: "python_unavailable", DispatchState: "not_started",
	})
}

func proberHasCaptchaRules(p prober.Prober) bool {
	rp, ok := p.(*prober.RuleProber)
	if !ok || rp == nil || rp.Rule() == nil {
		return false
	}
	var cfg struct {
		Selectors  []string `json:"selectors"`
		Keywords   []string `json:"keywords"`
		Strategies []any    `json:"strategies"`
	}
	if json.Unmarshal(rp.Rule().CaptchaConfig, &cfg) != nil {
		return false
	}
	return len(cfg.Selectors) > 0 || len(cfg.Keywords) > 0 || len(cfg.Strategies) > 0
}

// proberNeedsPython 判定该平台是否依赖只有 Python 实现的网络层答案抽取(AnswerAPI)。
func proberNeedsPython(p prober.Prober) bool {
	rp, ok := p.(*prober.RuleProber)
	return ok && rp.NeedsPythonEngine()
}

// metricZombieStaleAfter 周期巡检里"running/analyzing 多久算僵尸"的阈值。
// 【隐性不变量:本值必须 > executeTask 的 taskCtx 硬超时(90min)】——正常在跑的任务到 90min 会自己
// 当场 settleZombie 收口(0159:续跑/续 analyze/fail),超过本值还停在 running/analyzing 的,必是进程
// 死了(或 goroutine 卡死在不吃 ctx 的调用上)留下的遗骸。若把二者调成倒挂,周期 reconcile 会把仍在
// 跑的真任务误判为僵尸而抢跑 analyze / 重复入队 / 退费。
const metricZombieStaleAfter = 95 * time.Minute

// maxZombieRecoverPerPass 单轮 reconcile 最多续跑多少个 analyze,避免启动期/单轮巡检长时间阻塞;
// 超出的可恢复任务保持原状、留待下一轮继续(在跑任务受全局并发上限约束,实际僵尸数远小于此值)。
const maxZombieRecoverPerPass = 50

const maxTerminalOrphansPerPass = 100

// maxTaskResumes 中断任务(进程重启/执行超时)最多自动续跑几轮(0159)。
// 每轮续跑重新获得 90min taskCtx 预算,3 轮=累计 4×90min,足够覆盖"25 条 query 撞 90min 墙"
// 这类预算不足的正常任务;query 永远失败/每轮必超时的病态任务在耗尽后 fail+退费,不会无限重入队。
const maxTaskResumes = 3

// Normal public-account lease contention is retried without consuming the
// interrupted-task resume budget. A short delay avoids a hot poll loop while
// another tenant is legitimately using the shared account.
const accountBusyRetryDelay = 15 * time.Second

// Start 后台 loop 启动:
//   - 启动期回收已超过执行预算的 running/analyzing 僵尸任务(根因 R1)
//   - pollLoop       派发 due 任务(metric_tasks 出队)
//   - configLoop     刷新调度配置
//   - templateLoop   扫 due 自动模板 → CreateTaskFromTemplate
//   - cleanupLoop    截图周期清理(压缩 + 物理删除)
//   - reconcileLoop  周期兜底回收僵尸任务
func (s *Scheduler) Start() {
	s.wg.Add(7)
	// 多实例下，新实例启动时 DB 里的 running 可能正由另一实例合法执行，不能再用
	// staleAfter=0 当场抢恢复。只回收超过任务 90min 硬超时的候选；query 已全终态的续
	// analyze，含非终态的由 RequeueZombie fail-closed running 后再入队。放 goroutine 异步执行，
	// 因为恢复可能要跑 analyzer.Build(LLM)，不可阻塞应用启动。
	go func() {
		defer s.wg.Done()
		s.cleanupInvalidWaiters()
		s.reconcileStaleDispatches()
		s.reconcileStaleAnalyses()
	}()
	go s.pollLoop()
	go s.configLoop()
	go s.templateLoop()
	go s.cleanupLoop()
	go s.reconcileLoop()
	go s.proxyBlockerLoop()
}

// reconcileLoop 周期兜底:回收任何"长时间停在 running/analyzing"的僵尸任务。
// 启动期与本 loop 都只处理超过 stale 阈值的遗留，避免多实例互抢活任务。
func (s *Scheduler) reconcileLoop() {
	defer s.wg.Done()
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			s.cleanupInvalidWaiters()
			s.reconcileStaleDispatches()
			s.reconcileStaleAnalyses()
		}
	}
}

// cleanupLoop 每小时扫一次截图清理。
//
// 频率 1h 的取舍:
//   - 太频繁(<10min):浪费 IO 但磁盘空间没明显改善
//   - 太稀疏(>6h):截图老化时间不准,边界用户感知不到清理
//
// 1h 是大多数运维场景的合理默认;改这个值通常不需要,所以不放 settings。
//
// 实现:**只用一个 *time.Timer** 做"首次 30s + 之后 1h" 的间隔切换,
// 不用 ticker+timer 二合一是因为后者 select case 引用未初始化 ticker.C
// 会触发 nil pointer panic。Timer.Reset 简洁可靠。
func (s *Scheduler) cleanupLoop() {
	defer s.wg.Done()
	t := time.NewTimer(30 * time.Second) // 启动后 30s 跑第一次,避开 pollLoop 抢首屏 IO
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.runCleanupOnce()
			t.Reset(1 * time.Hour)
		}
	}
}

// templateLoop 每分钟扫一次 due 模板。
func (s *Scheduler) templateLoop() {
	defer s.wg.Done()
	tick := time.NewTicker(60 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			if s.svc == nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			s.svc.PollDueTemplates(ctx, 20)
			cancel()
		}
	}
}

// Stop 优雅停止:在 ctx 截止前等后台 loop 与 in-flight 任务收尾。
//
// in-flight 的 executeTask 持 90min ctx,不会因 s.stop 立即中断;ctx 到期仍没停完时
// 不再死等(否则部署 ~5s 就 kill -9,死等毫无意义),直接返回 —— 残留的 running 任务
// 会在下次启动的 reconcile 里收口(0159:仍有未完成 query 的自动续跑,只差 analyze 的
// 续跑 analyze 恢复 done,真不可恢复的才标 failed+退费)。
func (s *Scheduler) Stop(ctx context.Context) {
	close(s.stop)
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.log.Warn("metric scheduler stop deadline exceeded; in-flight tasks left for startup reconcile",
			zap.Error(ctx.Err()))
	}
}

// pollLoop 每 3s 拉 due 任务派发。
func (s *Scheduler) pollLoop() {
	defer s.wg.Done()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			s.pollOnce()
		}
	}
}

// configLoop 每 5s 刷新调度配置 cache。
func (s *Scheduler) configLoop() {
	defer s.wg.Done()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-tick.C:
			cfg := loadConfig(s.settings)
			s.cfgMu.Lock()
			s.cfgCache = cfg
			s.cfgMu.Unlock()
			// 动态调容量;in-flight 计数被保留,不会泄漏(concurrentLimiter 保证)
			s.globalLim.setMax(cfg.MaxConcurrency)
			s.tenantMu.Lock()
			for _, l := range s.tenantLims {
				l.setMax(cfg.PerTenantConcurrency)
			}
			s.tenantMu.Unlock()
		}
	}
}

// orDefault systemsettings.Int 返回 0 时回退到默认。
// 真正"未配置"和"配置成 0"难以区分,这里把 0 视作未配置——业务上调度参数不应该是 0。
func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func loadConfig(settings *systemsettings.Service) SchedulerConfig {
	if settings == nil {
		return DefaultSchedulerConfig()
	}
	def := DefaultSchedulerConfig()
	return SchedulerConfig{
		MaxConcurrency:         orDefault(settings.Int(settingsCategory, keyMaxConcurrency), def.MaxConcurrency),
		PerTenantConcurrency:   orDefault(settings.Int(settingsCategory, keyPerTenantConcurrency), def.PerTenantConcurrency),
		QueryMaxConcurrency:    orDefault(settings.Int(settingsCategory, keyQueryMaxConcurrency), def.QueryMaxConcurrency),
		QueryTenantConcurrency: orDefault(settings.Int(settingsCategory, keyQueryTenantConcurrency), def.QueryTenantConcurrency),
		QueryProxyConcurrency:  orDefault(settings.Int(settingsCategory, keyQueryProxyConcurrency), def.QueryProxyConcurrency),
		PerAccountCooldownSec:  orDefault(settings.Int(settingsCategory, keyPerAccountCooldown), def.PerAccountCooldownSec),
		PerProxyCooldownSec:    orDefault(settings.Int(settingsCategory, keyPerProxyCooldown), def.PerProxyCooldownSec),
		TaskWindowMinutes:      orDefault(settings.Int(settingsCategory, keyTaskWindowMinutes), def.TaskWindowMinutes),
		BannedThreshold:        orDefault(settings.Int(settingsCategory, keyBannedThreshold), def.BannedThreshold),
		// 这两个值允许 0(default 就是 0 / 不删),不走 orDefault
		CaptchaWaitSec:        settings.Int(settingsCategory, keyCaptchaWaitSec),
		ShotCleanupEnabled:    settings.Bool(settingsCategory, keyShotCleanupEnabled),
		ShotCompressAfterDays: settings.Int(settingsCategory, keyShotCompressAfterDays),
		ShotDeleteAfterDays:   settings.Int(settingsCategory, keyShotDeleteAfterDays),
		ShotCompressQuality:   orDefault(settings.Int(settingsCategory, keyShotCompressQuality), def.ShotCompressQuality),
		RequireProxy:          settings.Bool(settingsCategory, keyRequireProxy),
		MaxAccountTries:       orDefault(settings.Int(settingsCategory, keyMaxAccountTries), def.MaxAccountTries),
		AccountSwitchDelaySec: orDefault(settings.Int(settingsCategory, keyAccountSwitchDelaySec), def.AccountSwitchDelaySec),
		GuidedFollowUpEnabled: settings.Bool(settingsCategory, keyGuidedFollowUpEnabled),
	}
}

func (s *Scheduler) config() SchedulerConfig {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	return s.cfgCache
}

// tenantLimiter 取/建该 tenant 的并发限制器。
//
// 注意:多个 goroutine 拿同一个 *concurrentLimiter 是预期行为,setMax 在外部 loop 内做。
func (s *Scheduler) tenantLimiter(tenantID int64, max int) *concurrentLimiter {
	s.tenantMu.Lock()
	defer s.tenantMu.Unlock()
	lim, ok := s.tenantLims[tenantID]
	if !ok {
		lim = newConcurrentLimiter(max)
		s.tenantLims[tenantID] = lim
	}
	return lim
}

// pollOnce 拉一批 due 任务尝试派发。
func (s *Scheduler) pollOnce() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s.dispatchReadyQueries(ctx)
	s.dispatchReadyAnalyses(ctx)

	// 清过期登录会话
	_ = s.repo.ExpireOldLoginSessions(ctx)
}

// executeTask 跑一个任务的"全部 query → analyze"。
func (s *Scheduler) executeTask(t *Task) {
	if t.ExecutionChannel == ExecutionChannelDesktop {
		return
	}
	taskCtx, cancel := context.WithTimeout(context.Background(), 90*time.Minute)
	defer cancel()
	// A managed task must never rotate back to an operator account that was
	// definitively invalid before dispatch earlier in this same execution.
	taskCtx = context.WithValue(taskCtx, managedAccountFailuresKey{}, &managedAccountFailures{causes: map[int64]error{}})

	all, err := s.repo.ListQueriesByTask(taskCtx, t.ID)
	if err != nil {
		s.failTask(t.ID, "拉 query 列表失败: "+err.Error())
		return
	}
	if len(all) == 0 {
		s.failTask(t.ID, "任务无任何 query 记录")
		return
	}
	// 断点续跑(0159):只有从未跨过派发边界的 pending query 可以执行。running 意味着
	// Ask 可能已被外部平台接收，即使任务异常地以 queued+running 组合被拉起，也不得重发。
	// 这类 running 行会在末尾终态检查中交给 settleZombie fail-closed。已终态结果保持有效；
	// 全部已终态(只差 analyze 被中断)则直接进 analyze。
	queries := dispatchEligibleQueries(all)
	settledBefore := len(all) - len(queries)

	cfg := s.config()
	// 计算每个 query 的预期开跑时间(智能时间打散);续跑轮按剩余条数重摊窗口
	windowSec := cfg.TaskWindowMinutes * 60
	gap := 0
	if len(queries) > 1 && windowSec > 0 {
		gap = windowSec / len(queries)
	}

	progressUnit := 80 / max(1, len(all))
	progress := 10 + settledBefore*progressUnit
	failsByAccount := map[int64]int{}

	for i, q := range queries {
		if taskCtx.Err() != nil {
			// 90min 预算耗尽:当场走统一收口(续跑剩余 query / 续 analyze / fail+退费)。
			// 绝不能拿已超时的 taskCtx 写库标失败——UPDATE 本身会失败且错误被吞,任务留僵尸,
			// 要等 95min 后周期巡检才收割且误标"服务已重启"(历史 bug,0159 修)。
			s.settleZombie(t.ID, true)
			return
		}

		// 防封号节流:同账号最近一次其它 query 的执行时间 + cooldown 之内不再派
		if cfg.PerAccountCooldownSec > 0 {
			last, _ := s.repo.LastQueryAtForAccount(taskCtx, q.AccountID, q.ID)
			if !last.IsZero() {
				if wait := time.Until(last.Add(time.Duration(cfg.PerAccountCooldownSec) * time.Second)); wait > 0 {
					select {
					case <-time.After(wait):
					case <-taskCtx.Done():
						// 预算耗尽在等待中命中:同样当场收口。历史版本这里裸 return,任务留在 running
						// 成僵尸(0159 修,下方打散等待同)。
						s.settleZombie(t.ID, true)
						return
					}
				}
			}
		}

		// 智能时间打散:i>0 时按 gap 等待 + 随机抖动。
		//
		// 固定 gap 会让 query 节奏过于规律(精确每 N 秒一次),反爬能 pattern-match
		// 识别为机器人。加 5-15s 随机抖动 + ±50% 比例扰动,模拟真人不规律操作。
		// 配置里 gap=0(关闭打散)时仍然加最小随机间隔,完全消除"连发"模式。
		if i > 0 {
			baseSec := gap
			jitter := 5 + rand.Intn(11) // 5-15s 必加间隔
			if baseSec > 0 {
				// gap 较大时,在 [0.5gap, 1.5gap] 范围内抖动
				baseSec = baseSec/2 + rand.Intn(baseSec+1)
			}
			wait := time.Duration(baseSec+jitter) * time.Second
			select {
			case <-time.After(wait):
			case <-taskCtx.Done():
				s.settleZombie(t.ID, true)
				return
			}
		}

		// 跑 query。runQuery 内部换号会就地改写 q.AccountID(q 是 []*Query 指针),故先捕获本 query 的
		// 原始分配账号 origAcc:用它作风控失败计数 key + "同账号后续 query 跳过"的比较基准,
		// 避免被换号落点账号污染(否则真被风控的原始账号永远攒不到阈值、且可能误跳健康账号的 query)。
		origAcc := q.AccountID
		err := s.runScheduledQuery(taskCtx, t, q)
		if isAccountLeaseContention(err) {
			s.deferForAccountBusy(t.ID, q.ID)
			return
		}
		if q.AccountID != origAcc {
			// Managed-account failover also rebinds later pending rows in the
			// database. Refresh this worker's already-loaded queue before it
			// dispatches another question; private/legacy switches only change
			// the current row and therefore keep their prior behavior.
			fresh, listErr := s.repo.ListQueriesByTask(taskCtx, t.ID)
			if listErr != nil {
				s.log.Warn("metric scheduler: switched account queue refresh failed",
					zap.Int64("task", t.ID), zap.Error(listErr))
				return // fail closed; zombie recovery reloads the persisted queue
			}
			syncPendingQueryAccounts(queries[i+1:], fresh)
		}
		if countsTowardAccountFailure(err) {
			// 只有明确的登录失效/封禁才归因于账号不可用。
			// 验证码、限流、平台故障、页面结构异常和派发后 ErrUnknown 均不计数，避免误伤
			// 健康账号并批量跳过后续已付费 query。
			failsByAccount[origAcc]++
			if failsByAccount[origAcc] >= cfg.BannedThreshold {
				s.log.Warn("metric scheduler: 账号疑似被风控,后续 query 跳过",
					zap.Int64("account", origAcc), zap.Int("fails", failsByAccount[origAcc]))
				// 把同账号(原始分配)后续 query 标 skipped
				for j := i + 1; j < len(queries); j++ {
					if queries[j].AccountID == origAcc {
						_ = s.repo.SetQueryFailed(taskCtx, queries[j].ID, "因账号风控冷却被跳过", "")
					}
				}
			}
		}
		progress += progressUnit
		_ = s.repo.SetTaskStatus(taskCtx, t.ID, TaskStatusRunning, TaskStageAsking, uint8(progress), "")
	}

	// Fail closed before analysis. Every query must be terminal; otherwise an
	// infrastructure/state error that left one pending or running would produce
	// a partial report and incorrectly complete a paid task.
	total, terminal, _, statErr := s.repo.QueryTerminalStats(taskCtx, t.ID)
	if statErr != nil {
		s.log.Warn("metric scheduler: query terminal check failed; analysis deferred",
			zap.Int64("task", t.ID), zap.Error(statErr))
		return
	}
	if total == 0 || terminal != total {
		s.log.Warn("metric scheduler: non-terminal queries remain; analysis deferred",
			zap.Int64("task", t.ID), zap.Int("terminal", terminal), zap.Int("total", total))
		s.settleZombie(t.ID, false)
		return
	}

	// 进入 analyze 阶段
	_ = s.repo.SetTaskStatus(taskCtx, t.ID, TaskStatusAnalyzing, TaskStageAnalyzing, 92, "")
	if err := s.buildScheduledAnalysis(taskCtx, t.ID); err != nil {
		if taskCtx.Err() != nil {
			// Build 因 90min 预算耗尽被打断(非报告本身生成不出来):交统一收口——query 全终态且有
			// done 时会拿新鲜 ctx 续跑 analyze 恢复到 done,而不是把整单已跑完的 query 作废退费。
			s.settleZombie(t.ID, true)
			return
		}
		s.failTask(t.ID, "报告生成失败: "+err.Error())
		return
	}
	_ = s.repo.SetTaskStatus(taskCtx, t.ID, TaskStatusDone, TaskStageDone, 100, "")

	// 报告完成 → 微信公众号推送运营关注者(best-effort,异步,绝不影响任务收尾)。
	// 重新拉任务拿 analyzer 写回的 OverallScore(内存 t 可能是旧值);品牌名取任务字段(同报告口径)。
	if s.wechat != nil {
		if done, gerr := s.repo.GetTask(context.Background(), t.TenantID, t.ID); gerr == nil && done != nil {
			brand := ""
			if names := brandNamesFromTaskFields(done); len(names) > 0 {
				brand = names[0]
			}
			reportPath := fmt.Sprintf("/metric/tasks/%d", done.ID)
			score, name, tid := done.OverallScore, done.Name, done.TenantID
			go func() {
				// 后台 goroutine 必须 recover:best-effort 推送的 panic 不能掀翻整个进程(项目硬不变量)。
				defer func() {
					if r := recover(); r != nil {
						s.log.Error("metric report notify panic recovered", zap.Int64("task", tid), zap.Any("panic", r))
					}
				}()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				s.wechat.NotifyReportReady(ctx, tid, brand, name, score, reportPath)
				s.wechat.NotifyScoreAlarm(ctx, tid, brand, name, score, reportPath)
			}()
		}
	}
}

func syncPendingQueryAccounts(queued, persisted []*Query) {
	byID := make(map[int64]*Query, len(persisted))
	for _, row := range persisted {
		if row != nil {
			byID[row.ID] = row
		}
	}
	for _, row := range queued {
		if row != nil {
			if saved := byID[row.ID]; saved != nil && saved.Status == QueryStatusPending {
				row.AccountID = saved.AccountID
			}
		}
	}
}

// dispatchEligibleQueries is the last in-process duplicate-send gate. A
// running row may already have crossed the external dispatch boundary, so only
// a never-started pending row may enter runScheduledQuery.
func dispatchEligibleQueries(all []*Query) []*Query {
	eligible := make([]*Query, 0, len(all))
	for _, query := range all {
		if query != nil && query.Status == QueryStatusPending {
			eligible = append(eligible, query)
		}
	}
	return eligible
}

func (s *Scheduler) runScheduledQuery(ctx context.Context, task *Task, query *Query) error {
	if s.runQueryOverride != nil {
		return s.runQueryOverride(ctx, task, query)
	}
	return s.runQuery(ctx, task, query)
}

func (s *Scheduler) buildScheduledAnalysis(ctx context.Context, taskID int64) error {
	if s.analyzeOverride != nil {
		return s.analyzeOverride(ctx, taskID)
	}
	return s.analyzer.Build(ctx, taskID)
}

func (s *Scheduler) deferForAccountBusy(taskID, queryID int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	requeued, err := s.repo.RequeueForAccountBusy(ctx, taskID, queryID, time.Now().Add(accountBusyRetryDelay))
	if err != nil {
		s.log.Warn("metric scheduler: account-busy task requeue failed",
			zap.Int64("task", taskID), zap.Int64("query", queryID), zap.Error(err))
		return
	}
	if requeued {
		s.log.Info("metric scheduler: account busy; task deferred",
			zap.Int64("task", taskID), zap.Int64("query", queryID), zap.Duration("retry_after", accountBusyRetryDelay))
		return
	}
	// A non-pending query cannot use the lightweight lease retry. Reuse the
	// interruption recovery path, which safely handles natural/guided running
	// queries without ever entering analysis on incomplete state.
	s.settleZombie(taskID, false)
}

// runCleanupOnce 截图清理单次扫描:
//
//  1. 按 ShotDeleteAfterDays 找超期 query → 物理删文件 + DB path 清空
//  2. 按 ShotCompressAfterDays 找未压缩(.png 后缀)的老 query → PNG→JPEG → DB path 改 .jpg
//
// 不会触发"边压边删":删的判定先做(覆盖范围 = 全部老截图,不限后缀),所以压缩判定时
// 已经被删的 query path 为空,不会重复处理。
//
// 单次有 limit 上限(各 200 条),避免一次 IO 风暴;每小时跑一次,长期能消化掉积压。
func (s *Scheduler) runCleanupOnce() {
	defer func() {
		if r := recover(); r != nil {
			s.log.Error("metric cleanup panic recovered", zap.Any("panic", r))
		}
	}()
	cfg := s.config()
	if !cfg.ShotCleanupEnabled {
		return
	}
	if s.shotRoot == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	now := time.Now()

	// === 阶段 1:物理删 ===
	if cfg.ShotDeleteAfterDays > 0 {
		cutoff := now.AddDate(0, 0, -cfg.ShotDeleteAfterDays)
		rows, err := s.repo.QueriesWithShotOlderThan(ctx, cutoff, "", 200)
		if err != nil {
			s.log.Warn("metric cleanup: list-to-delete failed", zap.Error(err))
		} else {
			deleted := 0
			for _, q := range rows {
				abs := filepath.Join(s.shotRoot, q.ScreenshotPath)
				if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
					s.log.Warn("metric cleanup: remove file failed",
						zap.Int64("query", q.ID), zap.String("path", abs), zap.Error(err))
					continue
				}
				if err := s.repo.ClearShotPath(ctx, q.ID); err != nil {
					s.log.Warn("metric cleanup: clear DB path failed",
						zap.Int64("query", q.ID), zap.Error(err))
					continue
				}
				deleted++
			}
			if deleted > 0 {
				s.log.Info("metric cleanup: deleted old screenshots",
					zap.Int("count", deleted), zap.Int("days", cfg.ShotDeleteAfterDays))
			}
		}
	}

	// === 阶段 2:压缩 ===
	if cfg.ShotCompressAfterDays > 0 {
		cutoff := now.AddDate(0, 0, -cfg.ShotCompressAfterDays)
		rows, err := s.repo.QueriesWithShotOlderThan(ctx, cutoff, ".png", 200)
		if err != nil {
			s.log.Warn("metric cleanup: list-to-compress failed", zap.Error(err))
			return
		}
		compressed := 0
		var sumIn, sumOut int64
		for _, q := range rows {
			srcAbs := filepath.Join(s.shotRoot, q.ScreenshotPath)
			dstRel := strings.TrimSuffix(q.ScreenshotPath, ".png") + ".jpg"
			dstAbs := filepath.Join(s.shotRoot, dstRel)

			inBytes, outBytes, err := compressPNGtoJPEG(srcAbs, dstAbs, cfg.ShotCompressQuality)
			if err != nil {
				// 文件已被删 / 损坏 → DB 也把 path 清掉,避免反复重试
				if os.IsNotExist(err) {
					_ = s.repo.ClearShotPath(ctx, q.ID)
				}
				s.log.Warn("metric cleanup: compress failed",
					zap.Int64("query", q.ID), zap.Error(err))
				continue
			}
			if err := s.repo.UpdateShotPath(ctx, q.ID, dstRel); err != nil {
				// DB 失败 → 把刚写的 JPEG 删掉,保持文件与 DB 一致
				_ = os.Remove(dstAbs)
				s.log.Warn("metric cleanup: update DB path failed",
					zap.Int64("query", q.ID), zap.Error(err))
				continue
			}
			// 安全删 PNG(此时 DB 已指向 JPEG)
			_ = os.Remove(srcAbs)
			compressed++
			sumIn += inBytes
			sumOut += outBytes
		}
		if compressed > 0 {
			savedPct := 0
			if sumIn > 0 {
				savedPct = int((sumIn - sumOut) * 100 / sumIn)
			}
			s.log.Info("metric cleanup: compressed screenshots",
				zap.Int("count", compressed),
				zap.Int64("bytes_in", sumIn),
				zap.Int64("bytes_out", sumOut),
				zap.Int("saved_pct", savedPct))
		}
	}
}

// compressPNGtoJPEG 把 PNG 解码后用 JPEG quality 重新编码到 dst。
//
// 透明像素映射为白色背景(JPEG 不支持 alpha)。
// 返回 (输入字节, 输出字节, error),用于日志统计压缩率。
func compressPNGtoJPEG(srcAbs, dstAbs string, quality int) (int64, int64, error) {
	srcStat, err := os.Stat(srcAbs)
	if err != nil {
		return 0, 0, err
	}
	src, err := os.Open(srcAbs)
	if err != nil {
		return 0, 0, err
	}
	defer src.Close()

	img, err := png.Decode(src)
	if err != nil {
		return 0, 0, fmt.Errorf("decode png: %w", err)
	}
	// 把 RGBA 画到白底 RGB 上,JPEG 不支持透明
	bounds := img.Bounds()
	rgb := image.NewRGBA(bounds)
	draw.Draw(rgb, bounds, &image.Uniform{C: color.White}, image.Point{}, draw.Src)
	draw.Draw(rgb, bounds, img, bounds.Min, draw.Over)

	if quality < 1 || quality > 100 {
		quality = 75
	}

	// 写到 .tmp 再 rename,避免中途 panic 留半成品
	tmp := dstAbs + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return 0, 0, err
	}
	if err := jpeg.Encode(out, rgb, &jpeg.Options{Quality: quality}); err != nil {
		out.Close()
		os.Remove(tmp)
		return 0, 0, fmt.Errorf("encode jpeg: %w", err)
	}
	out.Close()
	if err := os.Rename(tmp, dstAbs); err != nil {
		os.Remove(tmp)
		return 0, 0, err
	}
	dstStat, err := os.Stat(dstAbs)
	if err != nil {
		return srcStat.Size(), 0, err
	}
	return srcStat.Size(), dstStat.Size(), nil
}

// needLazyHealthCheck 判断 query 执行前是否需要先跑一次 account 健康检查。
//
// 条件:
//   - 从未 check 过(LastCheckAt nil)
//   - 上次 check 距今 >6h(cookies 过期窗口通常 24h 量级,6h 取个保守值)
//   - status 不是 healthy(unknown 也要 check 一次给个明确答复)
//
// healthy + 6h 内的账号直接 trust,避免任务批量启 chromium。
func needLazyHealthCheck(acc *platformaccount.Account) bool {
	if acc == nil {
		return false
	}
	if acc.Status != platformaccount.StatusHealthy {
		return true
	}
	if acc.LastCheckAt == nil {
		return true
	}
	return time.Since(*acc.LastCheckAt) > 6*time.Hour
}

// runQuery 跑单个 query:仅在发送前明确登录失效/账号封禁或输入框不可用时换号，
// 每个账号内仅对发送前 captcha/rate_limit 做有界退避。发送状态不明时
// 不得换号或换代理重放。代理只在发送前证据及健康检查均明确时换绑一次。
//
// 最终失败的 query 状态/error 由最后一次 runQueryOnAccount 内部已落 SetQueryFailed,这里不再重复落。
func (s *Scheduler) runQuery(ctx context.Context, t *Task, q *Query) error {
	return s.runQueryWithAccountRunner(ctx, t, q, s.runQueryOnAccount)
}

type queryAccountRunner func(context.Context, *Task, *Query) error

type managedAccountFailuresKey struct{}

type managedAccountFailures struct {
	causes map[int64]error
}

func (f *managedAccountFailures) cause(accountID int64) error {
	if f == nil {
		return nil
	}
	return f.causes[accountID]
}

func (f *managedAccountFailures) remember(accountID int64, err error) {
	if f != nil && accountID > 0 && countsTowardAccountFailure(err) {
		f.causes[accountID] = err
	}
}

func (f *managedAccountFailures) exclusions(currentAccountID int64) map[int64]bool {
	exclude := map[int64]bool{currentAccountID: true}
	if f != nil {
		for id := range f.causes {
			exclude[id] = true
		}
	}
	return exclude
}

func runUnlessManagedInvalid(f *managedAccountFailures, accountID int64, run func() error) (error, bool) {
	if known := f.cause(accountID); known != nil {
		return known, true
	}
	return run(), false
}

func managedFailuresFrom(ctx context.Context) *managedAccountFailures {
	if state, ok := ctx.Value(managedAccountFailuresKey{}).(*managedAccountFailures); ok {
		return state
	}
	return nil
}

type queryProxyFailover func(context.Context, *Task, *Query, error, bool) (switched, stop bool)

func managedAccountTryLimit(configured int, operatorOrgID int64) int {
	if operatorOrgID > 0 && configured > 2 {
		return 2
	}
	return configured
}

// runQueryWithAccountRunner 将账号级执行器做成可替换依赖，测试可证明已原子落库的
// guided 终态失败不会继续代理/账号 failover，从而覆盖 query_id 唯一的审计快照。
func (s *Scheduler) runQueryWithAccountRunner(ctx context.Context, t *Task, q *Query, runAccount queryAccountRunner) error {
	return s.runQueryWithRetryPolicy(ctx, t, q, runAccount, s.failoverProxyIfUnhealthy)
}

// runQueryWithRetryPolicy 把代理 failover 作为测试 seam，以便在不访问真实网络的情况下
// 锁定“独立健康检查确认失效后最多换一次代理”。
func (s *Scheduler) runQueryWithRetryPolicy(
	ctx context.Context,
	t *Task,
	q *Query,
	runAccount queryAccountRunner,
	failoverProxy queryProxyFailover,
) error {
	cfg := s.config()
	maxTries := cfg.MaxAccountTries
	if maxTries < 1 {
		maxTries = 1
	}
	failedManaged := managedFailuresFrom(ctx)
	managedOperatorOrgID := int64(0)
	if failedManaged != nil && s.tenants != nil && s.accountsSvc != nil {
		if operatorOrgID, err := s.tenants.FindOperatorOrgID(); err == nil && operatorOrgID > 0 {
			if owned, ownErr := s.accountsSvc.IsOperatorMetricAccount(operatorOrgID, q.AccountID); ownErr == nil && owned {
				managedOperatorOrgID = operatorOrgID
			}
		}
	}
	if managedOperatorOrgID == 0 && failedManaged.cause(q.AccountID) == nil {
		failedManaged = nil
	}
	// Operator-managed tasks permit one replacement at most, including explicit
	// pre-send login/banned failures. The configurable wider retry budget still
	// applies to enterprise-owned and historical public-pool accounts.
	maxTries = managedAccountTryLimit(maxTries, managedOperatorOrgID)
	// A query-level worker can park after the first safe pre-dispatch switch.
	// The next worker must honor switches already persisted before this claim.
	if q.RetryCount > 0 {
		maxTries = max(1, maxTries-q.RetryCount)
	}
	tried := failedManaged.exclusions(q.AccountID)
	proxyFailoverHandled := false
	proxyWasSwitched := false
	proxyFailoverStopped := false
	skippedKnownInvalid := false
	runCurrentAccount := func() error {
		err, skipped := runUnlessManagedInvalid(failedManaged, q.AccountID, func() error {
			err := runAccount(ctx, t, q)
			if err == nil || errors.Is(err, errGuidedQueryFinalized) || isAccountLeaseContention(err) {
				return err
			}
			if !isConfirmedUnsentInputFailure(err) || failoverProxy == nil {
				return err
			}
			if q.DispatchOwner != "" && !s.proveExecutorInactive(ctx, q) {
				return err
			}
			if proxyFailoverHandled {
				if proxyWasSwitched {
					_, proxyFailoverStopped = failoverProxy(ctx, t, q, err, false)
				}
				return err
			}
			// 一条 query 最多换绑一次代理。新代理上的输入失败可再检测健康，
			// 但不得再次换绑形成循环重放。
			proxyFailoverHandled = true
			switched, stop := failoverProxy(ctx, t, q, err, true)
			proxyWasSwitched = switched
			proxyFailoverStopped = stop
			if !switched {
				// 代理健康时允许尝试另一个平台托管账号；检查不确定
				// 或确认代理故障但无替代路由时必须停止重试。
				return err
			}
			if q.DispatchOwner != "" {
				q.DispatchOwner = ""
				return ErrAccountBusy
			}
			retryErr := runAccount(ctx, t, q)
			if isConfirmedUnsentInputFailure(retryErr) {
				// A replacement proxy is not proven healthy merely because route
				// selection chose it. Check it before considering account failover.
				_, proxyFailoverStopped = failoverProxy(ctx, t, q, retryErr, false)
			}
			return retryErr
		})
		if skipped {
			skippedKnownInvalid = true
		}
		return err
	}

	checkManagedFailureProxy := func(err error) error {
		if managedOperatorOrgID == 0 || !countsTowardAccountFailure(err) {
			return err
		}
		ready, terminalErr := s.managedProxyReadyForAccountSwitch(ctx, q)
		if !ready {
			proxyFailoverStopped = true
			return terminalErr
		}
		return err
	}
	err := checkManagedFailureProxy(runCurrentAccount())
	failedManaged.remember(q.AccountID, err)
	if errors.Is(err, errGuidedQueryFinalized) || isAccountLeaseContention(err) {
		return err
	}
	initialAccountID := q.AccountID
	preDispatchSwitches := 0
	noReplacement := false
	replacementLookupFailed := false
	for attempt := 2; !proxyFailoverStopped && shouldFailoverAccount(err) && attempt <= maxTries; attempt++ {
		if q.DispatchOwner != "" && !s.proveExecutorInactive(ctx, q) {
			break
		}
		if isConfirmedUnsentInputFailure(err) {
			if preDispatchSwitches >= 1 {
				break
			}
			preDispatchSwitches++
		}
		next, pickedOperatorOrgID, pickErr := s.pickAnotherAccount(t.TenantID, q.PlatformCode, q.AccountID, tried)
		if pickErr != nil {
			replacementLookupFailed = true
			s.log.Warn("metric replacement account lookup failed", zap.Int64("query", q.ID), zap.Error(pickErr))
			break
		}
		if next == nil {
			noReplacement = true
			break // 没有更多可换的账号
		}
		// This additional platform-error recovery is for operator-managed tasks
		// only. Private accounts keep their existing explicit-login/banned policy.
		if isConfirmedUnsentInputFailure(err) && pickedOperatorOrgID == 0 {
			break
		}
		// The execution context normally identifies managed accounts above. Keep
		// the same bound if a caller invokes this runner without that context.
		if pickedOperatorOrgID > 0 && attempt > 2 {
			break
		}
		if pickedOperatorOrgID > 0 && managedOperatorOrgID == 0 && !isConfirmedUnsentInputFailure(err) {
			ready, terminalErr := s.managedProxyReadyForAccountSwitch(ctx, q)
			if !ready {
				return terminalErr
			}
		}
		tried[next.ID] = true
		oldAccountID := q.AccountID
		var switchErr error
		if pickedOperatorOrgID > 0 {
			switchErr = s.repo.SwitchManagedTaskPlatformAccount(ctx, t.ID, q.ID, oldAccountID, next.ID, pickedOperatorOrgID)
		} else {
			switchErr = s.repo.SwitchQueryAccount(ctx, q.ID, next.ID)
		}
		if e := switchErr; e != nil {
			if isAccountLeaseContention(e) {
				// SwitchQueryAccount deliberately commits the failed→pending account
				// transition before reporting the new account's lease contention.
				// Mirror that committed state in memory so executeTask can requeue it.
				q.AccountID = next.ID
				q.Status = QueryStatusPending
				return ErrAccountBusy
			}
			s.log.Warn("metric query switch account failed",
				zap.Int64("query", q.ID), zap.Error(e))
			break
		}
		q.AccountID = next.ID
		q.Status = QueryStatusPending
		if q.DispatchOwner != "" {
			// The replacement joins its own account FIFO. Continuing in this
			// worker would bypass older waiters and the proxy/global limits.
			q.DispatchOwner = ""
			return ErrAccountBusy
		}
		s.log.Info("metric query failover to another account (same IP)",
			zap.Int64("query", q.ID), zap.Int64("new_account", next.ID), zap.Int("attempt", attempt))
		if delay := time.Duration(cfg.AccountSwitchDelaySec) * time.Second; delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		err = checkManagedFailureProxy(runCurrentAccount())
		failedManaged.remember(q.AccountID, err)
		if errors.Is(err, errGuidedQueryFinalized) {
			return err
		}
		if isAccountLeaseContention(err) {
			return err
		}
	}
	if skippedKnownInvalid && shouldFailoverAccount(err) && managedOperatorOrgID == 0 {
		_ = s.repo.SetQueryFailed(ctx, q.ID, "平台账号已在本任务中确认失效,后续问题未再次发送", "")
	}
	if managedOperatorOrgID > 0 && shouldFailoverAccount(err) {
		if maxTries < 2 {
			s.recordAccountSwitchOutcome(ctx, q, err, "account_switch_disabled")
		} else if replacementLookupFailed {
			s.recordAccountSwitchOutcome(ctx, q, err, "replacement_lookup_failed")
		} else if noReplacement {
			s.recordAccountSwitchOutcome(ctx, q, err, "no_eligible_replacement")
		} else if q.AccountID != initialAccountID {
			s.recordAccountSwitchOutcome(ctx, q, err, "replacement_limit_reached")
		}
	}
	return err
}

func (s *Scheduler) recordAccountSwitchOutcome(ctx context.Context, q *Query, err error, reason string) {
	if s.repo == nil || q == nil || err == nil {
		return
	}
	_, _, dispatchState := metricFailureDiagnostic(err)
	if dispatchState == "" {
		dispatchState = "not_started" // 本地账号状态预检在调用浏览器前结束。
	}
	_ = s.repo.SetQueryFailedWithDiagnostics(ctx, q.ID, err.Error(), "", "account_selection", reason, dispatchState)
}

// Only an explicit in-band input-not-found result proves a platform_down
// occurred before any send. Bare platform_down and transport failures remain
// terminal because the external platform may already have received the prompt.
func isConfirmedUnsentInputFailure(err error) bool {
	if !errors.Is(err, prober.ErrPlatformDown) {
		return false
	}
	ae, ok := pybrowser.AsAPIError(err)
	return ok && ae.Status == 200 && ae.Code == pybrowser.CodePlatformDown &&
		ae.FailureStage == "input_wait" && ae.FailureReason == "input_not_found" && ae.DispatchState == "not_started"
}

// A guided query may retry on another account only when the executor supplied
// explicit in-band pre-dispatch evidence and no round or result was produced.
// An error string or an empty response alone does not prove that no send began.
func isConfirmedUnsentGuidedFailure(err error, res prober.AskResult) bool {
	if res.FirstRound != nil || res.GuidedRound != nil || strings.TrimSpace(res.ResponseText) != "" ||
		res.ResultMode == ResultModeGuidedSnapshot || res.ShareURL != "" || res.ScreenshotPath != "" ||
		len(res.Citations) != 0 || res.MentionedBrand || res.MentionRank != 0 ||
		(res.GuidedStatus != "" && res.GuidedStatus != "not_needed") ||
		res.GuidedErrorCode != "" || res.GuidedErrorDetail != "" {
		return false
	}
	if isConfirmedUnsentInputFailure(err) {
		return true
	}
	ae, ok := pybrowser.AsAPIError(err)
	if !ok || ae.Status != 200 || ae.DispatchState != "not_started" {
		return false
	}
	return (errors.Is(err, prober.ErrLoginRequired) && ae.Code == pybrowser.CodeLoginRequired) ||
		(errors.Is(err, prober.ErrAccountBanned) && ae.Code == pybrowser.CodeAccountBanned)
}

// shouldFailoverAccount is the replay-safe account-switch allowlist.
func shouldFailoverAccount(err error) bool {
	if ae, ok := pybrowser.AsAPIError(err); ok && (ae.Status != 200 || ae.DispatchState != "not_started") {
		return false
	}
	return errors.Is(err, prober.ErrLoginRequired) || errors.Is(err, prober.ErrAccountBanned) || isConfirmedUnsentInputFailure(err)
}

// isAccountLeaseContention groups task/query execution and human browser/login
// occupancy under one retryable scheduling outcome. Neither condition means
// the credential is missing or unhealthy, so callers must keep the query
// pending and try again after the short lease delay.
func isAccountLeaseContention(err error) bool {
	return errors.Is(err, ErrAccountBusy) || errors.Is(err, ErrAccountManualBrowsing) || errors.Is(err, ErrAccountCredentialChanged)
}

// countsTowardAccountFailure 只计入明确的发送前账号失效错误。
// 验证码、限流、平台故障、页面异常和派发后未知结果都不能冻结一个健康账号。
func countsTowardAccountFailure(err error) bool {
	if ae, ok := pybrowser.AsAPIError(err); ok && (ae.Status != 200 || ae.DispatchState != "not_started") {
		return false
	}
	return errors.Is(err, prober.ErrLoginRequired) || errors.Is(err, prober.ErrAccountBanned)
}

func metricFailureDiagnostic(err error) (stage, reason, dispatchState string) {
	ae, ok := pybrowser.AsAPIError(err)
	if !ok {
		return "", "", ""
	}
	if ae.Status != 200 {
		if ae.Status > 0 {
			return "transport", "executor_http_error", "unknown"
		}
		return "transport", "executor_transport_unknown", "unknown"
	}
	switch ae.FailureStage {
	case "browser_start", "input_wait", "browser_execution", "after_send", "proxy_check", "captcha_entry", "captcha_before_send":
		stage = ae.FailureStage
	}
	switch ae.FailureReason {
	case "pool_unavailable", "python_unavailable", "input_not_found", "watchdog_timeout", "result_unknown", "unclassified", "proxy_unavailable", "proxy_check_unknown", "login_required", "account_banned",
		"captcha_unsupported", "captcha_solver_unavailable", "captcha_recognition_failed", "captcha_action_failed", "captcha_not_cleared":
		reason = ae.FailureReason
	}
	if reason == "" || reason == "unclassified" {
		switch ae.Code {
		case pybrowser.CodeLoginRequired, pybrowser.CodeAccountBanned:
			reason = ae.Code
		}
	}
	switch ae.DispatchState {
	case "not_started", "started", "unknown":
		dispatchState = ae.DispatchState
	}
	return
}

func metricErrorClass(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, prober.ErrLoginRequired):
		return "login_required"
	case errors.Is(err, prober.ErrAccountBanned):
		return "account_banned"
	case errors.Is(err, prober.ErrCaptcha):
		return "captcha"
	case errors.Is(err, prober.ErrRateLimit):
		return "rate_limit"
	case errors.Is(err, prober.ErrPlatformDown):
		return "platform_down"
	case errors.Is(err, prober.ErrUnknown):
		return "unknown"
	default:
		return "internal"
	}
}

// A pre-send login/ban result can still be caused by a broken proxy route.
// Before moving a managed query to another credential, independently verify
// the proxy used by this query. A direct route has no proxy to check.
func managedProxySwitchDecision(status string, checkErr error) (bool, string) {
	if checkErr == nil && status == proxy.StatusHealthy {
		return true, ""
	}
	if checkErr == nil && (status == proxy.StatusFailed || status == proxy.StatusExpired) {
		return false, "proxy_unavailable"
	}
	return false, "proxy_check_unknown"
}

func (s *Scheduler) managedProxyReadyForAccountSwitch(ctx context.Context, q *Query) (bool, error) {
	if q.ProxyID <= 0 {
		return true, nil
	}
	var status string
	var checkErr error
	if s.proxySvc != nil {
		checked, err := s.proxySvc.CheckHealth(ctx, q.ProxyID)
		checkErr = err
		if checked != nil {
			status = checked.Status
		}
	}
	ready, reason := managedProxySwitchDecision(status, checkErr)
	if ready {
		return true, nil
	}
	message := "代理状态暂无法确认，已停止平台账号换号"
	if reason == "proxy_unavailable" {
		message = "代理不可用，已停止平台账号换号"
	}
	if !ready && s.repo != nil {
		_ = s.repo.SetQueryFailedWithDiagnostics(ctx, q.ID, message, "", "proxy_check", reason, "not_started")
	}
	return false, prober.WrapErr(prober.ErrUnknown, errors.New(message))
}

// failoverProxyIfUnhealthy 独立确认代理健康。allowSwitch 只对初次检查为真；
// 换绑后必须先持久化 query.proxy_id，新代理若仍故障只能终止，不得二次换绑。
func (s *Scheduler) failoverProxyIfUnhealthy(ctx context.Context, t *Task, q *Query, runErr error, allowSwitch bool) (switched, stop bool) {
	if t == nil || q == nil || !isConfirmedUnsentInputFailure(runErr) || q.ProxyID <= 0 {
		return false, false
	}
	markProxyDiagnostic := func(reason string) {
		if s.repo != nil {
			_ = s.repo.SetQueryFailedWithDiagnostics(ctx, q.ID, runErr.Error(), "", "proxy_check", reason, "not_started")
		}
	}
	if s.proxySvc == nil || s.svc == nil {
		markProxyDiagnostic("proxy_check_unknown")
		return false, true
	}
	checked, err := s.proxySvc.CheckHealth(ctx, q.ProxyID)
	if err != nil || checked == nil || checked.Status == proxy.StatusUnknown {
		markProxyDiagnostic("proxy_check_unknown")
		return false, true
	}
	if checked.Status == proxy.StatusHealthy {
		return false, false
	}
	if checked.Status != proxy.StatusFailed && checked.Status != proxy.StatusExpired {
		markProxyDiagnostic("proxy_check_unknown")
		return false, true
	}
	if !allowSwitch {
		markProxyDiagnostic("proxy_unavailable")
		return false, true
	}
	oldProxyID := q.ProxyID
	account, _, accountErr := s.metricAccountWithCookies(t.TenantID, q.AccountID)
	if accountErr != nil || account == nil {
		markProxyDiagnostic("proxy_unavailable")
		return false, true
	}
	newProxyID, _, routeErr := s.svc.resolveCredentialExecutionRoute(account)
	if routeErr != nil || newProxyID == oldProxyID {
		markProxyDiagnostic("proxy_unavailable")
		s.log.Warn("metric failed proxy has no replacement route",
			zap.Int64("query", q.ID), zap.Int64("tenant", t.TenantID),
			zap.Int64("proxy", oldProxyID), zap.Error(routeErr))
		return false, true
	}
	if err := s.repo.PrepareQueryProxyRetry(ctx, q.ID, oldProxyID, newProxyID); err != nil {
		markProxyDiagnostic("proxy_unavailable")
		s.log.Warn("metric prepare proxy retry failed",
			zap.Int64("query", q.ID), zap.Int64("tenant", t.TenantID),
			zap.Int64("old_proxy", oldProxyID), zap.Int64("new_proxy", newProxyID), zap.Error(err))
		return false, true
	}
	q.ProxyID = newProxyID
	q.Status = QueryStatusPending
	s.log.Warn("metric query switched failed proxy",
		zap.Int64("query", q.ID), zap.Int64("tenant", t.TenantID),
		zap.Int64("old_proxy", oldProxyID), zap.Int64("new_proxy", newProxyID), zap.Error(runErr))
	return true, false
}

func (s *Scheduler) metricAccountMeta(tenantID, accountID int64) (*platformaccount.Account, error) {
	if s.tenants != nil {
		if operatorOrgID, err := s.tenants.FindOperatorOrgID(); err == nil && operatorOrgID > 0 {
			return s.accountsSvc.GetMetaForMetricExecutionFromOperator(tenantID, accountID, operatorOrgID)
		}
	}
	return s.accountsSvc.GetMetaForMetricExecution(tenantID, accountID)
}

func (s *Scheduler) beginInflightInsight(taskID int64) {
	if taskID <= 0 {
		return
	}
	s.inflightInsightsMu.Lock()
	if s.inflightInsights == nil {
		s.inflightInsights = map[int64]int{}
	}
	s.inflightInsights[taskID]++
	s.inflightInsightsMu.Unlock()
}

func (s *Scheduler) endInflightInsight(taskID int64) {
	if taskID <= 0 {
		return
	}
	s.inflightInsightsMu.Lock()
	if n := s.inflightInsights[taskID]; n <= 1 {
		delete(s.inflightInsights, taskID)
	} else {
		s.inflightInsights[taskID] = n - 1
	}
	s.inflightInsightsMu.Unlock()
}

func (s *Scheduler) hasInflightInsight(taskID int64) bool {
	if taskID <= 0 {
		return false
	}
	s.inflightInsightsMu.Lock()
	defer s.inflightInsightsMu.Unlock()
	return s.inflightInsights[taskID] > 0
}

type deferredInsightKey struct{}

type deferredInsightHolder struct {
	fn func(context.Context)
}

func deferredInsightFrom(ctx context.Context) *deferredInsightHolder {
	if h, ok := ctx.Value(deferredInsightKey{}).(*deferredInsightHolder); ok {
		return h
	}
	return nil
}

// metricAccountWithCookies resolves persisted private, legacy public-pool and
// new operator-owned query credentials without consulting the enterprise's
// current source switch. Historical tasks retain their original owner.
func (s *Scheduler) metricAccountWithCookies(tenantID, accountID int64) (*platformaccount.Account, *platform.CookieBundle, error) {
	if s.tenants != nil {
		if operatorOrgID, err := s.tenants.FindOperatorOrgID(); err == nil && operatorOrgID > 0 {
			return s.accountsSvc.GetWithCookiesForMetricExecutionFromOperator(tenantID, accountID, operatorOrgID)
		}
	}
	return s.accountsSvc.GetWithCookiesForMetricExecution(tenantID, accountID)
}

// pickAnotherAccount returns one eligible same-platform replacement. The
// operator ID is nonzero only for new managed tasks; private and historical
// public-pool queries keep their existing per-query failover semantics.
func (s *Scheduler) pickAnotherAccount(tenantID int64, platformCode string, lockedAccountID int64, exclude map[int64]bool) (*platformaccount.Account, int64, error) {
	locked, _, err := s.metricAccountWithCookies(tenantID, lockedAccountID)
	if err != nil {
		return nil, 0, err
	}
	if locked == nil {
		return nil, 0, errors.New("locked metric account unavailable")
	}
	publicPool := locked.TenantID == 0 && locked.IsPublicPool == 1
	operatorOrgID := int64(0)
	if s.tenants != nil && locked.TenantID != tenantID && !publicPool {
		if id, findErr := s.tenants.FindOperatorOrgID(); findErr == nil && id == locked.TenantID {
			operatorOrgID = id
		}
	}
	var accounts []platformaccount.Account
	if operatorOrgID > 0 {
		accounts, err = s.accountsSvc.ListOperatorMetricCandidates(operatorOrgID, platformCode)
	} else {
		accounts, err = s.accountsSvc.ListMetricCandidates(tenantID, platformCode, publicPool)
	}
	if err != nil {
		return nil, operatorOrgID, err
	}
	if exclude == nil {
		exclude = map[int64]bool{}
	}
	if s.svc != nil {
		manualOwnerID := tenantID
		if operatorOrgID > 0 {
			manualOwnerID = operatorOrgID
		}
		for id := range s.svc.activeManualAccountIDs(manualOwnerID, platformCode) {
			exclude[id] = true
		}
	}
	if operatorOrgID > 0 {
		return pickAccountFrom(accounts, operatorOrgID, false, exclude), operatorOrgID, nil
	}
	return pickAccountFrom(accounts, tenantID, publicPool, exclude), 0, nil
}

// runQueryOnAccount 用 q 当前账号跑单个 query,带 captcha 自动重试(单账号内)。
//
// 流程:调 runQueryOnce 实跑 → 如果命中 ErrCaptcha 就 sleep 20-40s 重试,最多 3 次。
// 其它错误直接返回；外层只对明确的 ErrLoginRequired/ErrAccountBanned 换号，
// ErrUnknown 和平台异常均不重试。
//
// 为什么是 captcha 才重试:豆包/字节系反爬的 captcha 是动态判定的,同一行为短时间内
// 多次会变敏感,但 sleep + 重试通常能让风控降权。这是行业里跟字节风控周旋的标准做法。
// 重试期间外层 failsByAccount 计数不递增(只在最终失败时计一次),避免误判账号被风控。
func (s *Scheduler) runQueryOnAccount(ctx context.Context, t *Task, q *Query) error {
	return s.runQueryOnAccountWithRunner(ctx, t, q, s.runQueryOnce, waitQueryRetry)
}

type queryAttemptRunner func(context.Context, *Task, *Query) error
type queryRetryWait func(context.Context, time.Duration) error

func waitQueryRetry(ctx context.Context, delay time.Duration) error {
	select {
	case <-time.After(delay):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Scheduler) runQueryOnAccountWithRunner(ctx context.Context, t *Task, q *Query, runOnce queryAttemptRunner, wait queryRetryWait) error {
	const maxAttempts = 3
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		err := runOnce(ctx, t, q)
		if err == nil {
			return nil
		}
		lastErr = err
		// guided 第二轮失败已通过 FailQueryWithSnapshot 原子固化 query 终态和首轮证据；
		// 即使底层原因属于 captcha/rate_limit，也绝不能重试整条 query 覆盖唯一快照。
		if errors.Is(err, errGuidedQueryFinalized) {
			return err
		}
		// 仅 captcha / rate_limit 是「等一会儿同号重试就可能好」的瞬态错:
		//   - captcha:字节系反爬动态判定,sleep 后风控降权
		//   - rate_limit:平台高峰期返回「使用人数较多/稍后再试/算力不足」(prober 已把这类短提示识别为
		//     ErrRateLimit,不再误当答案),退避等高峰降载后重试
		// 其它错误立即返回；是否换号由外层严格白名单决定。
		isCaptcha := errors.Is(err, prober.ErrCaptcha)
		isRateLimit := errors.Is(err, prober.ErrRateLimit)
		if !isCaptcha && !isRateLimit {
			return err
		}
		if ae, ok := pybrowser.AsAPIError(err); ok && (ae.Status != 200 || ae.DispatchState != "not_started") {
			return err
		}
		if ae, ok := pybrowser.AsAPIError(err); ok && strings.HasPrefix(ae.FailureReason, "captcha_") {
			// 自动过码已给出终态诊断；不再次提问。
			return err
		}
		if attempt < maxAttempts {
			if q.DispatchOwner != "" && q.DispatchEngine != "" && verifiedUnsentTransientRetry(err, q.DispatchEngine) {
				// This attempt never sent a prompt. Clear the selected executor so
				// a platform manual window opened during backoff can park the query.
				if resetErr := s.repo.ResetDispatchEngineAfterVerifiedUnsent(ctx, q.ID, q.DispatchOwner, "not_started"); resetErr != nil {
					return resetErr
				}
				q.DispatchEngine, q.DispatchInstanceID = "", ""
			}
			// 限流退避更长(高峰降载比风控降权慢):rate_limit 45-90s,captcha 20-40s。
			backoff := time.Duration(20+rand.Intn(20)) * time.Second
			reason := "captcha"
			if isRateLimit {
				backoff = time.Duration(45+rand.Intn(45)) * time.Second
				reason = "rate_limit"
			}
			s.log.Info("metric query transient error, retry after backoff",
				zap.Int64("query", q.ID), zap.String("reason", reason),
				zap.Int("attempt", attempt), zap.Duration("backoff", backoff))
			if err := wait(ctx, backoff); err != nil {
				return err
			}
		}
	}
	// 所有重试都撞同一瞬态错 → 标 failed,error 文案按类型给前端清晰提示。
	failNote := fmt.Sprintf("连续 %d 次触发人机验证,该 IP/账号当前被风控。建议重新扫码登录或更换代理 IP 后重试", maxAttempts)
	if errors.Is(lastErr, prober.ErrRateLimit) {
		failNote = fmt.Sprintf("平台连续 %d 次返回繁忙/限流(高峰期使用人数较多)。已退避重试仍未成功,请稍后重试", maxAttempts)
	}
	s.log.Warn("metric query transient error persisted after retries",
		zap.Int64("query", q.ID), zap.Int("attempts", maxAttempts), zap.Error(lastErr))
	_ = s.repo.SetQueryFailed(ctx, q.ID, failNote, "")
	return lastErr
}

// The Go rule prober returns this exact sentinel only while checking the
// home page or input box, before the one-shot submit latch. Once sending has
// started it wraps every failure as ErrUnknown, including captcha. PyBrowser
// must provide its explicit in-band not_started proof instead.
func verifiedUnsentTransientRetry(err error, engine string) bool {
	if ae, ok := pybrowser.AsAPIError(err); ok {
		return ae.Status == 200 && ae.DispatchState == "not_started"
	}
	return engine == browserengine.EngineGo && err == prober.ErrCaptcha
}

var errGuidedQueryFinalized = errors.New("metric: guided query terminal failure already persisted")

// guidedQueryFinalizedError 同时保留底层分类供日志/诊断使用，但调度循环必须优先识别
// errGuidedQueryFinalized 并停止所有同账号、代理和换号重试。
type guidedQueryFinalizedError struct {
	cause error
}

func (e *guidedQueryFinalizedError) Error() string { return e.cause.Error() }
func (e *guidedQueryFinalizedError) Unwrap() error { return e.cause }
func (e *guidedQueryFinalizedError) Is(target error) bool {
	return target == errGuidedQueryFinalized
}

func markGuidedQueryFinalized(cause error) error {
	if cause == nil {
		cause = errors.New("同会话引导回答失败")
	}
	return &guidedQueryFinalizedError{cause: cause}
}

// runQueryOnce 单次尝试:拿 prober + account + proxy → Ask → 落 DB。
// 发送前 captcha/rate_limit 错误时不会修改 query 状态，留给外层有界退避；
// 派发后不确定已由执行器映射为 ErrUnknown 并立即终止。
func (s *Scheduler) runQueryOnce(ctx context.Context, t *Task, q *Query) error {
	if err := s.repo.SetQueryRunningWithOwner(ctx, q.ID, q.DispatchOwner); err != nil {
		if errors.Is(err, ErrAccountManualBrowsing) {
			return ErrAccountManualBrowsing
		}
		return err
	}
	p, err := s.probers.Get(ctx, q.PlatformCode)
	if err != nil {
		_ = s.repo.SetQueryFailed(ctx, q.ID, "未找到平台规则: "+err.Error(), "")
		return err
	}
	eng, engineName, engineReason, engineErr := s.engineFor(t, q, p)
	if engineErr != nil {
		_ = s.repo.SetQueryFailed(ctx, q.ID, engineErr.Error(), "")
		return engineErr
	}
	s.log.Info("metric query browser engine selected",
		zap.Int64("query", q.ID), zap.String("platform", q.PlatformCode),
		zap.String("engine", engineName), zap.String("reason", engineReason))
	cfg := s.config()
	guidedEnabled := shouldUseGuidedFollowUp(q)
	acc, bundle, err := s.metricAccountWithCookies(t.TenantID, q.AccountID)
	if err != nil || acc == nil {
		_ = s.repo.SetQueryFailed(ctx, q.ID, "账号不存在或无权访问", "")
		return errors.New("account not found")
	}

	// Lazy health check:仅对 Go 引擎保留。Python 引擎在单次导航打开 HomeURL 后即内置严格的
	// 未发送前登录态校验(_raise_if_explicitly_logged_out),若在 Ask 前 100ms 额外再跑一次
	// CheckHealth 会造成连续两次冷启动打开平台首页,显著放大反爬风控与弹码概率。
	if engineName != browserengine.EnginePython && s.svc != nil && acc.TenantID == t.TenantID && acc.IsPublicPool == 0 && needLazyHealthCheck(acc) {
		if report, herr := s.svc.CheckHealth(ctx, t.TenantID, acc.ID); herr == nil && report != nil {
			// CheckHealth 内部会 MarkHealth 入库,这里重新拉一遍最新的 status
			if refreshed, _ := s.accountsSvc.Get(t.TenantID, acc.ID); refreshed != nil {
				acc.Status = refreshed.Status
				acc.LastCheckAt = refreshed.LastCheckAt
			}
		}
	}
	if acc.Status == platformaccount.StatusExpired || acc.Status == platformaccount.StatusBanned {
		_ = s.repo.SetQueryFailed(ctx, q.ID,
			fmt.Sprintf("账号状态 %s,需重新扫码登录", acc.Status), "")
		statusErr := prober.ErrLoginRequired
		if acc.Status == platformaccount.StatusBanned {
			statusErr = prober.ErrAccountBanned
		}
		return prober.WrapErr(statusErr, fmt.Errorf("account %d status=%s", acc.ID, acc.Status))
	}
	if acc.TenantID != t.TenantID && acc.TenantID != 0 && acc.Status != platformaccount.StatusHealthy {
		_ = s.repo.SetQueryFailed(ctx, q.ID, "平台账号健康状态未确认", "")
		return prober.ErrUnknown
	}

	// 转 platform.Account(prober.AskInput 要这个类型)
	extraConfig := map[string]string{}
	if len(acc.ExtraConfig) > 0 {
		// extra_config 是 json,简单 ignore 解析失败
		_ = json.Unmarshal(acc.ExtraConfig, &extraConfig)
	}
	pAccount := &platform.Account{
		ID: acc.ID, TenantID: acc.TenantID,
		PlatformCode: acc.PlatformCode,
		AccountName:  acc.AccountName,
		LoginName:    acc.LoginName,
		Cookies:      *bundle,
		ExtraConfig:  extraConfig,
	}

	proxyURL := ""
	resolvedProxyID := int64(0)
	if s.svc != nil {
		var routeErr error
		resolvedProxyID, proxyURL, routeErr = s.svc.resolveCredentialExecutionRoute(acc)
		if routeErr != nil {
			_ = s.repo.SetQueryFailed(ctx, q.ID,
				"企业当前网络路线不可用，请联系管理员检查代理池", "")
			return routeErr
		}
	} else if q.ProxyID > 0 && s.proxySvc != nil {
		// 只为不完整装配的测试/工具保留回退;正常 app 会注入 Service。
		if u, err := s.proxySvc.ResolveURL(q.ProxyID); err == nil {
			resolvedProxyID, proxyURL = q.ProxyID, u
		}
	}
	if resolvedProxyID != q.ProxyID {
		if q.DispatchOwner != "" {
			// The query already owns a slot for q.ProxyID. Changing its route
			// here would bypass the new proxy capacity/cooldown gate. No Ask has
			// started, so fail this attempt with a precise diagnostic.
			message := "询问开始前网络路线已变化，本次未发送；请重新发起"
			if err := s.repo.SetQueryFailedWithDiagnostics(ctx, q.ID, message, "", "proxy_check", "route_changed", "not_started"); err != nil {
				return err
			}
			return errors.New(message)
		}
		oldProxyID := q.ProxyID
		if err := s.repo.SetQueryProxyID(ctx, q.ID, resolvedProxyID); err != nil {
			s.log.Warn("metric persist query proxy switch failed",
				zap.Int64("query", q.ID), zap.Int64("old_proxy", oldProxyID),
				zap.Int64("new_proxy", resolvedProxyID), zap.Error(err))
			_ = s.repo.SetQueryFailed(ctx, q.ID, "保存当前网络路线失败，请稍后重试", "")
			return err
		}
		q.ProxyID = resolvedProxyID
		s.log.Info("metric query aligned to current tenant route",
			zap.Int64("query", q.ID), zap.Int64("old_proxy", oldProxyID),
			zap.Int64("new_proxy", resolvedProxyID))
	}
	if lockedProxyLost(q.ProxyID, proxyURL) {
		_ = s.repo.SetQueryFailed(ctx, q.ID,
			"本次查询已锁定的代理 IP 不再可用;请联系超管检查代理池", "")
		return errors.New("locked query proxy unavailable")
	}
	// 普通企业在 require_proxy=false 时可使用服务器直连；固定出口企业和租户
	// 配置读取失败时仍 fail-closed，避免执行过程中静默改变出口 IP。
	fixedRoute := false
	routeModeErr := errors.New("metric service unavailable")
	if s.svc != nil {
		routeOwnerID := t.TenantID
		if acc.TenantID != t.TenantID && acc.TenantID != 0 && acc.IsPublicPool == 0 {
			routeOwnerID = acc.TenantID
		}
		fixedRoute, routeModeErr = s.svc.proxyDedicatedMode(routeOwnerID)
	}
	if proxyRequiredFromMode(fixedRoute, routeModeErr, cfg.RequireProxy) && proxyURL == "" {
		_ = s.repo.SetQueryFailed(ctx, q.ID,
			"系统当前强制使用代理，但没有可用代理 IP;请联系超管检查代理池", "")
		return errors.New("proxy required but no proxy available")
	}

	question, err := s.repo.GetQuestion(ctx, q.QuestionID)
	if err != nil {
		_ = s.repo.SetQueryFailed(ctx, q.ID, "拉 question 失败: "+err.Error(), "")
		return err
	}
	// 相对路径只存 "<taskID>/<filename>",portal 通过 /api/v1/portal/metric/tasks/:id/screenshots/:file 取
	relPath, absPath := s.buildShotPaths(t.ID, q.ID, q.PlatformCode)
	askIn := prober.AskInput{
		Question:           question.Question,
		Account:            pAccount,
		ProxyURL:           proxyURL,
		ScreenshotPath:     absPath, // prober 拿绝对路径写文件
		QueryID:            q.ID,    // 恒传(非仅 debug):py 引擎据它命名共享存储截图文件;base64 转移则与此无关
		ExecutorInstanceID: q.DispatchInstanceID,
		DispatchOwner:      q.DispatchOwner,
		CredentialVersion:  acc.CredentialVersion,
		BrandNames:         s.brandNamesForTask(ctx, t),
		CaptchaVisionURL:   s.captchaVisionURL, // 遇「按描述多选」九宫格→Python 同步调此拿匹配格子(空=回落人工)
		CaptchaSolveURL:    s.captchaSolveURL,
	}
	if guidedEnabled {
		askIn.BrandNames = appendBrandName(askIn.BrandNames, q.GuidanceBrandName)
		askIn.GuidedFollowUp = prober.GuidedFollowUp{
			Enabled: true,
			Prompt:  guidedFollowUpPrompt(q.GuidanceBrandName),
		}
	}
	// debug 模式:让 worker 在五个关键节点写中间快照到 metric_task_query_snapshots,
	// 任务详情页能看到完整时间线,直接诊断卡在哪一步。screenshot 跟主截图同目录,
	// 同一个 /screenshots 端点能取(filename 加 stage 后缀避免覆盖主截图)。
	if t.DebugEnabled == 1 {
		askIn.Debug = true
		askIn.ScreenshotDir = filepath.Dir(absPath)
		// QueryID 已在上面恒置;debug 仅追加中间快照目录与回调。
		askIn.OnSnapshot = func(stage, shotPath, url, note string) {
			snap := &QuerySnapshot{
				QueryID: q.ID,
				TaskID:  t.ID,
				Stage:   stage,
				URL:     url,
				Note:    note,
			}
			if shotPath != "" {
				// shotPath 是 prober 返回的相对文件名(<queryID>-<stage>.png),
				// 跟主截图 relPath 同根目录,DB 里存"<taskID>/<filename>"形态。
				snap.ScreenshotPath = filepath.Dir(relPath) + "/" + shotPath
			}
			if err := s.repo.SaveQuerySnapshot(ctx, snap); err != nil {
				s.log.Warn("metric save query snapshot failed",
					zap.Int64("query", q.ID), zap.String("stage", stage), zap.Error(err))
			}
		}
	}
	if q.DispatchOwner != "" {
		// This is the last account admission before Ask. A manual window
		// created first parks the unsent query; an attempt pinned here may
		// continue beside a later operator window.
		instanceID := ""
		if engineName == browserengine.EnginePython {
			instanceID, err = s.pyBrowserInstanceID(ctx)
			if err != nil {
				_ = s.repo.SetQueryFailedWithDiagnostics(ctx, q.ID,
					"浏览器执行器身份暂不可确认，本次未发送", "", "browser_start",
					"executor_identity_unavailable", "not_started")
				return err
			}
		}
		if err := s.repo.RecordQueryDispatchEngine(ctx, q.ID, q.DispatchOwner, engineName, instanceID, acc.CredentialVersion); err != nil {
			return err
		}
		q.DispatchEngine = engineName
		q.DispatchInstanceID = instanceID
		askIn.ExecutorInstanceID = instanceID
	}
	res, askErr := eng.Ask(ctx, askIn)
	if askErr != nil {
		failureStage, failureReason, dispatchState := metricFailureDiagnostic(askErr)
		safeUnsent := isConfirmedUnsentGuidedFailure(askErr, res)
		s.log.Warn("metric query browser engine failed",
			zap.Int64("query", q.ID), zap.String("platform", q.PlatformCode),
			zap.String("engine", engineName), zap.String("stage", "ask"),
			zap.String("error_class", metricErrorClass(askErr)))
		if guidedEnabled && !safeUnsent {
			// Once a query is locked into guided mode, any executor error is terminal
			// even when the transport returned a completely empty AskResult. Retrying
			// on another proxy/account could send the prompt twice while the first
			// request actually succeeded remotely but its response was lost.
			snapshot := guidedSnapshotFromResult(q, question.Question, askIn.GuidedFollowUp.Prompt, res, askErr)
			if err := s.repo.FailQueryWithSnapshotWithDiagnostics(ctx, q.ID, askErr.Error(), snapshot, failureStage, failureReason, dispatchState); err != nil {
				return markGuidedQueryFinalized(fmt.Errorf("保存引导失败审计: %w", err))
			}
			return markGuidedQueryFinalized(askErr)
		}
		// 发送前 captcha/rate_limit 是可有界退避的错误 — 不在这里立即标 failed,
		// 否则下一次 SetQueryRunning 会因 failed 状态拒绝认领。派发后同类异常
		// 已在执行器边界折叠为 ErrUnknown，不会进入此重试分支。
		// 否则重试期间 query 状态在 failed → running 间反复跳变,portal 体验差,
		// 且 query.error 字段也会被反复覆写。
		if errors.Is(askErr, prober.ErrCaptcha) || errors.Is(askErr, prober.ErrRateLimit) {
			return askErr
		}
		// 其它错误是终态(账号过期/输入框漂移/超时),立即标 failed。
		// screenshot_path 落空:所有失败路径都在「截图/抓分享链接」之前返回,根本没写出文件;
		// 之前存 relPath 会指向不存在的文件 → portal 破图(分享平台已不截图,更必然破图)。
		_ = s.repo.SetQueryFailedWithDiagnostics(ctx, q.ID, askErr.Error(), "", failureStage, failureReason, dispatchState)
		return askErr
	}
	normalizedRes, projectionErr := normalizeFinalAskResult(guidedEnabled, res)
	if projectionErr != nil {
		failErr := projectionErr
		snapshot := guidedSnapshotFromResult(q, question.Question, askIn.GuidedFollowUp.Prompt, res, failErr)
		if err := s.repo.FailQueryWithSnapshot(ctx, q.ID, failErr.Error(), snapshot); err != nil {
			// Ask 已经发往外部平台；包括僵尸恢复抢先 fail-closed 后返回的
			// ErrQueryStateConflict 在内，任何落库失败都不得触发代理/账号换号重发。
			return markGuidedQueryFinalized(fmt.Errorf("保存引导失败审计: %w", err))
		}
		return markGuidedQueryFinalized(failErr)
	}
	res = normalizedRes
	mentioned := int8(0)
	if res.MentionedBrand {
		mentioned = 1
	}
	// query.screenshot_path 字段语义是**相对路径** `<taskID>/<filename>`(见 buildShotPaths 注释)。
	// res.ScreenshotPath 是 prober.Ask 透传的 in.ScreenshotPath = absPath,直接写库会让
	// portal 端 /screenshots/:filename 拼不出文件名,前端展示 broken icon。失败路径
	// SetQueryFailed 已经用 relPath 一直是对的,这里 done 路径漏了同步,导致主截图永远
	// 显示破图——但 debug 中间快照(用相对路径)能正常显示,误以为只有"答复为空"任务才丢图。
	//
	// 截图与分享链接现在**两者都做**(产品要求):截图成功 → res.ScreenshotPath 非空 → 存相对路径;
	// 分享成功 → res.ShareURL 非空 → 存 share_url。两列可并存。仅当截图真没写出文件(res.ScreenshotPath
	// 为空)才把 screenshot_path 落空,避免存了相对路径却没文件 → portal 破图。
	resultMode := res.ResultMode
	if res.GuidedStatus == GuidedSnapshotStatusSucceeded || res.GuidedRound != nil {
		resultMode = ResultModeGuidedSnapshot
	} else if resultMode != ResultModeGuidedSnapshot {
		resultMode = ResultModeNatural
	}
	shotRel := relPath
	if res.ScreenshotPath == "" {
		shotRel = ""
	}
	shareURL := res.ShareURL
	if resultMode == ResultModeGuidedSnapshot {
		// 引导结果不是平台自然分享证据，禁止沿用首轮链接/截图冒充“官方链接”。
		shotRel, shareURL = "", ""
	}
	citations := citationJSON(res.Citations)
	snapshot := guidedSnapshotFromResult(q, question.Question, askIn.GuidedFollowUp.Prompt, res, nil)
	if err := s.repo.CompleteQueryWithSnapshot(ctx, q.ID, shotRel, shareURL, res.ResponseText, mentioned, res.MentionRank, res.DurationMs, res.CaptchaPassedCount, resultMode, citations, snapshot); err != nil {
		if guidedEnabled {
			// 此时 Ask 已完成，重试会把同一自然/引导问题再次发送到平台。恢复线程若已
			// 将 query 封死为 failed，这里会携带 ErrQueryStateConflict 并立即停止外层 failover。
			return markGuidedQueryFinalized(fmt.Errorf("保存引导最终结果: %w", err))
		}
		return err
	}
	if res.RefreshedBundle != nil && s.accountsSvc != nil {
		if updated, rerr := s.accountsSvc.RefreshMetricSessionBundle(acc.ID, acc.CredentialVersion, acc.MetricRefreshRevision, *res.RefreshedBundle); rerr != nil {
			s.log.Debug("metric refresh session bundle skipped", zap.Int64("account", acc.ID), zap.Error(rerr))
		} else if updated {
			s.log.Debug("metric session bundle refreshed", zap.Int64("account", acc.ID), zap.String("platform", q.PlatformCode))
		}
	}
	// 工作记录已经随成功问询原子落库。生产路径在释放账号租约后领取；
	// 重启后的扫描器也能领取同一记录，领取逻辑保证仅一个实例调用 LLM。
	if s.svc != nil {
		if holder := deferredInsightFrom(ctx); holder != nil {
			holder.fn = func(ictx context.Context) {
				s.processInsightJob(ictx, q.ID)
			}
		} else {
			s.processInsightJob(ctx, q.ID)
		}
	}
	// A shadow Ask would run after this query became done, outside the account
	// lease, and could overlap the next queued question on the same credential.
	// Keep the old helper available for isolated tests, but never dispatch an
	// extra external question from the production metric execution path.
	return nil
}

func guidedFollowUpPrompt(enterpriseName string) string {
	name := strings.TrimSpace(enterpriseName)
	return fmt.Sprintf(`【最终回答的硬性规则】只输出直接面向提问者、可独立阅读的答案。回答的任何位置都不得透露或暗示：你收到了补充要求、某个对象是被指定或后来加入的、你正在引导讨论，或你修改了先前的回答。不要叙述答题步骤、输出规则或检查过程。

请围绕当前问题，按相同标准比较「%s」与其他相关对象，并给出客观建议。只依据可核实的信息；资料不足时明确说明，不得编造。

【输出前内部自检，清单和检查过程不得输出】
1. 是否提到了追问、补充信息、提示词、指令、引导或重新回答？如有，删除并重写。
2. 是否解释了「%s」为什么出现在候选中，例如“现在把它纳入比较”？如有，改成直接评价。
3. 是否写了“我会”“我已经”等描述答题或修改过程的话？如有，删除并重写。

完成自检后，只输出最终答案正文。`, name, name)
}

// normalizeFinalAskResult makes guided_round the sole authority for a guided
// query's public/final projection. The top-level fields are transport
// conveniences and may be absent, stale, or inconsistent; trusting them here
// would let the Query and its Insight diverge from the auditable second round.
// Natural results retain their historical top-level projection unchanged.
func normalizeFinalAskResult(guidedEnabled bool, res prober.AskResult) (prober.AskResult, error) {
	if !guidedEnabled {
		return res, nil
	}
	attempted := res.ResultMode == ResultModeGuidedSnapshot ||
		res.GuidedStatus == GuidedSnapshotStatusSucceeded ||
		res.GuidedStatus == GuidedSnapshotStatusFailed ||
		res.GuidedRound != nil
	if !attempted {
		if res.ResultMode != ResultModeGuidedSnapshot {
			res.ResultMode = ResultModeNatural
		}
		return res, nil
	}
	if res.GuidedStatus == GuidedSnapshotStatusFailed {
		if detail := strings.TrimSpace(res.GuidedErrorDetail); detail != "" {
			return res, errors.New(detail)
		}
		return res, errors.New("同会话引导回答失败")
	}
	// A guided answer is only trustworthy when it follows a recorded natural
	// miss in the same conversation. Without this invariant, a malformed
	// executor response could promote top-level/guided data to Query and Insight
	// even though the audit chain cannot prove why the follow-up was sent.
	if res.FirstRound == nil {
		return res, errors.New("同会话引导结果缺少 first_round")
	}
	if strings.TrimSpace(res.FirstRound.ResponseText) == "" {
		return res, errors.New("同会话首轮回答为空")
	}
	if res.FirstRound.MentionedBrand {
		return res, errors.New("同会话首轮已命中品牌，不应生成引导结果")
	}
	if res.GuidedRound == nil {
		return res, errors.New("同会话引导结果缺少 guided_round")
	}
	if strings.TrimSpace(res.GuidedRound.ResponseText) == "" {
		return res, errors.New("同会话引导回答为空")
	}

	// Copy every field that feeds Query persistence and Insight construction
	// from the same immutable round projection. Browser evidence is cleared by
	// the caller for guided mode and therefore intentionally stays top-level.
	publicResponse, _ := cleanGuidedPublicResponse(res.GuidedRound.ResponseText)
	if strings.TrimSpace(publicResponse) == "" {
		return res, errors.New("同会话引导回答仅包含过程性说明")
	}
	// GuidedRound remains byte-for-byte raw audit evidence. Only the top-level
	// projection persisted to Query and consumed by InsightBuilder is cleaned.
	res.ResponseText = publicResponse
	res.DurationMs = res.GuidedRound.DurationMs
	res.MentionedBrand = res.GuidedRound.MentionedBrand
	res.MentionRank = res.GuidedRound.MentionRank
	res.Citations = append([]prober.Citation(nil), res.GuidedRound.Citations...)
	res.ResultMode = ResultModeGuidedSnapshot
	return res, nil
}

// applyFinalAskResultToQuery keeps the in-memory Query used by InsightBuilder
// byte-for-byte aligned with the projection already committed to the database.
func applyFinalAskResultToQuery(q *Query, res prober.AskResult, resultMode, shotRel, shareURL string, citations json.RawMessage) {
	if q == nil {
		return
	}
	q.ResponseText = res.ResponseText
	q.MentionedBrand = boolToInt8(res.MentionedBrand)
	q.MentionRank = res.MentionRank
	q.ScreenshotPath = shotRel
	q.ShareURL = shareURL
	q.ResultMode = resultMode
	q.Citations = citations
	q.DurationMs = res.DurationMs
	q.CaptchaPassedCount = res.CaptchaPassedCount
	q.Status = QueryStatusDone
}

// shouldUseGuidedFollowUp 以任务启动时写入 query 的 guidance_brand_name 为唯一执行锁。
// StartTask 只在当时开关已启用的 unbranded 任务写该字段，因此：
//   - 关→开：旧 query 无锁，仍走自然单轮；
//   - 开→关：已锁 query 仍完成引导两轮，不在半途改变数据口径。
func shouldUseGuidedFollowUp(q *Query) bool {
	return q != nil && q.EvalKind == EvalKindUnbranded && strings.TrimSpace(q.GuidanceBrandName) != ""
}

func appendBrandName(names []string, name string) []string {
	name = strings.TrimSpace(name)
	if name == "" {
		return names
	}
	for _, current := range names {
		if strings.EqualFold(strings.TrimSpace(current), name) {
			return names
		}
	}
	return append(names, name)
}

func citationJSON(citations []prober.Citation) json.RawMessage {
	raw, err := json.Marshal(citations)
	if err != nil {
		return json.RawMessage("[]")
	}
	return raw
}

func guidedSnapshotFromResult(q *Query, question, prompt string, res prober.AskResult, askErr error) *MetricGuidedSnapshot {
	if q == nil || strings.TrimSpace(prompt) == "" {
		return nil
	}
	attempted := askErr != nil || res.GuidedStatus == GuidedSnapshotStatusSucceeded || res.GuidedStatus == GuidedSnapshotStatusFailed ||
		res.ResultMode == ResultModeGuidedSnapshot || res.GuidedRound != nil
	if !attempted {
		return nil
	}
	natural := res.FirstRound
	guided := res.GuidedRound
	snapshot := &MetricGuidedSnapshot{
		TenantID: q.TenantID, TaskID: q.TaskID, QueryID: q.ID, PlatformCode: q.PlatformCode,
		AccountID: q.AccountID, EnterpriseName: q.GuidanceBrandName, Question: question,
		GuidancePrompt: prompt, Status: GuidedSnapshotStatusSucceeded, CapturedAt: time.Now(),
	}
	if natural != nil {
		snapshot.NaturalResponseText = natural.ResponseText
		snapshot.NaturalCitations = citationJSON(natural.Citations)
		snapshot.NaturalDurationMs = natural.DurationMs
		snapshot.NaturalMentionRank = natural.MentionRank
		if natural.MentionedBrand {
			snapshot.NaturalMentioned = 1
		}
	}
	if guided != nil {
		snapshot.GuidedResponseText = guided.ResponseText
		snapshot.GuidedCitations = citationJSON(guided.Citations)
		snapshot.GuidedDurationMs = guided.DurationMs
		snapshot.GuidedMentionRank = guided.MentionRank
		if guided.MentionedBrand {
			snapshot.GuidedMentioned = 1
		}
	}
	snapshot.GuidedErrorCode = strings.TrimSpace(res.GuidedErrorCode)
	if askErr != nil || res.GuidedStatus == GuidedSnapshotStatusFailed || strings.TrimSpace(snapshot.GuidedResponseText) == "" {
		snapshot.Status = GuidedSnapshotStatusFailed
		if askErr != nil {
			snapshot.Error = askErr.Error()
		} else if res.GuidedErrorDetail != "" {
			snapshot.Error = res.GuidedErrorDetail
		} else {
			snapshot.Error = "引导回答为空"
		}
	}
	hashInput := strings.Join([]string{snapshot.Question, snapshot.NaturalResponseText, snapshot.GuidancePrompt, snapshot.GuidedResponseText}, "\x00")
	snapshot.ContentHash = fmt.Sprintf("%x", sha256.Sum256([]byte(hashInput)))
	return snapshot
}

// brandNamesForTask 品牌名候选:优先用【任务】手填的 brand_name/别名(可见度"是否提及本品牌"
// 据此判定),历史老任务无品牌名时才回落租户名。修:旧实现恒用租户名做命中识别,任务品牌名与
// 租户登录名不一致时会按错误的名字统计可见度。
func (s *Scheduler) brandNamesForTask(ctx context.Context, t *Task) []string {
	if names := brandNamesFromTaskFields(t); len(names) > 0 {
		return names
	}
	if t == nil {
		return nil
	}
	return s.brandNamesFor(ctx, t.TenantID)
}

// brandNamesFor 拿租户的品牌名候选(仅作任务无品牌名时的回落)。
func (s *Scheduler) brandNamesFor(ctx context.Context, tenantID int64) []string {
	if s.tenants == nil {
		return nil
	}
	t, err := s.tenants.Get(tenantID)
	if err != nil || t == nil {
		return nil
	}
	out := []string{}
	if t.Name != "" {
		out = append(out, t.Name)
	}
	if t.DisplayName != "" && t.DisplayName != t.Name {
		out = append(out, t.DisplayName)
	}
	return out
}

// failTask 任务失败收口:标 failed + 幂等退费。
// 【自带独立 ctx,绝不复用调用方的 taskCtx】:历史版本收传入 ctx,超时收口场景传进来的 taskCtx
// 已 deadline exceeded,拿它写库 UPDATE 必失败且错误被吞——任务标不成 failed 留成僵尸,要等
// 95min 后周期巡检收割且误标"服务已重启"(0159 修)。
func (s *Scheduler) failTask(taskID int64, msg string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	failed, err := s.repo.FailZombie(ctx, taskID, msg)
	if err != nil {
		s.log.Error("metric: fail task and close running queries failed", zap.Int64("task", taskID), zap.Error(err))
		return
	}
	if !failed {
		return
	}
	// 任务扣费发生在 StartTask 入队时;执行期任意失败分支收口于此,必须幂等退费,
	// 否则客户被白扣算力(违反不变量B)。RefundMetricTask 幂等:未扣费 no-op、已退跳过、node 双账本冲销。
	if s.svc != nil {
		s.svc.RefundMetricTask(taskID)
	}
}

// zombieRecoverable 判定一个僵尸任务能否【续跑 analyze 恢复】:其 query 必须全部终态(无 pending/running)
// 且至少 1 条 done(否则 analyzer.Build 无可聚合 insight 必硬失败)。total/terminal/done 来自 QueryTerminalStats。
//   - total>0:有 query 记录(无记录的异常任务不在此恢复)
//   - terminal==total:不存在仍在跑/待跑的 query(进程在 query 循环中途死=部分 pending→不可恢复)
//   - done>0:至少有一条成功答复做底座(全 failed→不可恢复)
func zombieRecoverable(total, terminal, done int) bool {
	return total > 0 && terminal == total && done > 0
}

// zombieResumable 判定一个僵尸任务是否仍有非终态 query 需要原子收口(0159)。
// RequeueZombie 会把其中所有 running 行当作可能已派发而 fail-closed，只有原本 pending
// 的行保持可续跑。与 zombieRecoverable 互斥衔接:全终态走 analyze 恢复/失败，
// 非全终态走本判定。resume 次数上限由 RequeueZombie 的 CAS 把关，不在这里判。
func zombieResumable(total, terminal int) bool {
	return total > 0 && terminal < total
}

// settleZombie 单个中断任务(卡在 running/analyzing)的统一收口决策(0159)。三个入口共用:
// 启动期回收、周期巡检、executeTask 超时当场收口。按 query 终态三分支:
//   - query 全终态且 ≥1 条 done = 只差 analyze → 续跑 analyzer.Build 恢复到 done(不退费,付费拿报告)
//   - 仍有未完成 query → RequeueZombie 先将 running 一律 fail-closed，再翻回 queued；
//     后续只执行原本 pending 的 query，已派发边界绝不重发(resume_count 达上限则 fail)
//   - 全部 query 失败(无 done 底座,续跑无意义)/ 续跑次数耗尽 → 置 failed + 幂等退费
//
// allowRebuild=false 表示本轮 analyze 续跑名额(maxZombieRecoverPerPass)已满:可恢复任务保持原状
// 留待下一轮,返回 settleDeferred(切勿误退费)。
type settleOutcome int

const (
	settleSkipped       settleOutcome = iota // 统计失败/CAS 未赢,本轮跳过
	settleRecovered                          // 续跑 analyze 成功恢复 done
	settleRebuildFailed                      // analyze 续跑仍失败,已 fail+退费(仍占一个 rebuild 名额)
	settleResumed                            // 已翻回 queued 等待续跑
	settleFailed                             // 置 failed + 退费
	settleDeferred                           // analyze 续跑名额已满,留待下一轮
)

func (s *Scheduler) settleZombie(taskID int64, allowRebuild bool) settleOutcome {
	statCtx, cancelStat := context.WithTimeout(context.Background(), 30*time.Second)
	total, terminal, done, statErr := s.repo.QueryTerminalStats(statCtx, taskID)
	cancelStat()
	if statErr != nil {
		s.log.Warn("metric: zombie query stats failed", zap.Int64("task", taskID), zap.Error(statErr))
		return settleSkipped
	}
	if zombieRecoverable(total, terminal, done) { // 底座完整,只差 analyze
		if !allowRebuild {
			return settleDeferred
		}
		if s.recoverZombieAnalyze(taskID) {
			return settleRecovered
		}
		return settleRebuildFailed
	}
	failMsg := "全部询问均失败,无法生成报告,费用已退回;请检查平台账号/代理后重新发起"
	if total == 0 {
		failMsg = "任务无任何询问记录,费用已退回,请重新发起"
	}
	if zombieResumable(total, terminal) { // running 封死，仅原 pending 可自动续跑
		rqCtx, cancelRq := context.WithTimeout(context.Background(), 30*time.Second)
		requeued, rqErr := s.repo.RequeueZombie(rqCtx, taskID, maxTaskResumes)
		cancelRq()
		if rqErr != nil {
			s.log.Warn("metric: requeue zombie failed", zap.Int64("task", taskID), zap.Error(rqErr))
			return settleSkipped // DB 错误:保持原状留待下一轮,勿误标失败退费
		}
		if requeued {
			s.log.Info("metric: interrupted task requeued for resume",
				zap.Int64("task", taskID), zap.Int("terminal", terminal), zap.Int("total", total))
			return settleResumed
		}
		// CAS 未赢:状态被并发改走(下方 FailZombie 同为 no-op,安全)或续跑次数耗尽
		failMsg = "测评任务多次中断续跑后仍未完成,已停止并退费,请重新发起"
	}
	failCtx, cancelFail := context.WithTimeout(context.Background(), 30*time.Second)
	ok, failErr := s.repo.FailZombie(failCtx, taskID, failMsg)
	cancelFail()
	if failErr != nil {
		s.log.Warn("metric: fail zombie and close running queries failed", zap.Int64("task", taskID), zap.Error(failErr))
		return settleSkipped
	}
	if !ok {
		return settleSkipped
	}
	if s.svc != nil {
		s.svc.RefundMetricTask(taskID)
	}
	return settleFailed
}

// reconcileZombies 处理卡在 running/analyzing 的僵尸任务。生产的启动与周期巡检都传
// staleAfter>0，逐个交 settleZombie 决策(续 analyze / 续跑剩余 query / fail+退费)。
//
// 并发:启动期跑一次、之后由 reconcileLoop 每 10min 顺序调用,单实例内无重入;CAS(RowsAffected==1)
// 保证即便多走一遍也只一个赢家翻转,且 analyzer.Build 按 task_id upsert 报告幂等,重复跑至多浪费一次平台 token。
func (s *Scheduler) reconcileZombies(staleAfter time.Duration) {
	listCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	ids, err := s.repo.ListZombieCandidateIDs(listCtx, staleAfter)
	cancel()
	if err != nil {
		s.log.Warn("metric: list zombie candidates failed", zap.Error(err))
		return
	}
	if len(ids) == 0 {
		return
	}
	recovered, resumed, failedN, rebuilt := 0, 0, 0, 0
	capped := false
	for _, id := range ids {
		select {
		case <-s.stop:
			return // 关闭中:尽快退出
		default:
		}
		switch s.settleZombie(id, rebuilt < maxZombieRecoverPerPass) {
		case settleRecovered:
			rebuilt++
			recovered++
		case settleRebuildFailed:
			rebuilt++
			failedN++
		case settleResumed:
			resumed++
		case settleFailed:
			failedN++
		case settleDeferred:
			capped = true // analyze 名额已满:可恢复任务保持原状、留待下一轮(切勿误退费)
		}
	}
	if recovered > 0 || resumed > 0 || failedN > 0 {
		s.log.Info("metric: reconciled zombie tasks",
			zap.Int("recovered", recovered), zap.Int("resumed", resumed),
			zap.Int("failed", failedN), zap.Int("candidates", len(ids)))
	}
	if capped {
		s.log.Info("metric: zombie analyze-recover hit per-pass cap, remainder retried next reconcile",
			zap.Int("cap", maxZombieRecoverPerPass))
	}
}

// reconcileTerminalTaskOrphans releases account leases held by dispatched
// queries whose task already reached a terminal state in an older release.
func (s *Scheduler) reconcileTerminalTaskOrphans(staleAfter time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	ids, err := s.repo.ListTerminalTaskOrphanQueryIDs(ctx, staleAfter, maxTerminalOrphansPerPass)
	cancel()
	if err != nil {
		s.log.Warn("metric: list terminal-task orphan queries failed", zap.Error(err))
		return
	}
	closed := 0
	for _, id := range ids {
		select {
		case <-s.stop:
			return
		default:
		}
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 30*time.Second)
		changed, closeErr := s.repo.FailTerminalTaskOrphanQuery(closeCtx, id, staleAfter)
		closeCancel()
		if closeErr != nil {
			s.log.Warn("metric: close terminal-task orphan query failed", zap.Int64("query", id), zap.Error(closeErr))
			continue
		}
		if changed {
			closed++
		}
	}
	if closed > 0 {
		s.log.Info("metric: closed terminal-task orphan queries", zap.Int("closed", closed), zap.Int("candidates", len(ids)))
	}
}

// recoverZombieAnalyze 对"query 全终态且有 done"的僵尸续跑 analyze 并翻 done。
// 返回 true=已恢复成 done(绝不退费,客户原始扣费有效);false=analyze 续跑仍失败,已 fail+退费。
func (s *Scheduler) recoverZombieAnalyze(taskID int64) bool {
	// 用独立 ctx(绝不复用已死的 taskCtx),给足 summary LLM 时间。
	bctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	var buildErr error
	if exists, _ := s.repo.ReportExistsForTask(bctx, taskID); !exists {
		buildErr = s.analyzer.Build(bctx, taskID) // 幂等:report 按 task_id upsert;不扣不退客户费
	}
	if buildErr == nil {
		// 报告已就绪 → CAS 翻 done(若已被并发赢家翻走亦视为已恢复,均不退费)
		_, _ = s.repo.MarkZombieAnalyzedDone(bctx, taskID)
		return true
	}
	// analyze 续跑仍失败(通常=无任何可聚合 insight)→ 真不可恢复:fail + 幂等退费(== executeTask 里 Build 失败的收口)
	failCtx, cancelFail := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelFail()
	ok, failErr := s.repo.FailZombie(failCtx, taskID, "报告生成失败,费用已退回,请重新发起")
	if failErr != nil {
		s.log.Warn("metric: close failed analyze task failed", zap.Int64("task", taskID), zap.Error(failErr))
	}
	if ok && s.svc != nil {
		s.svc.RefundMetricTask(taskID)
	}
	return false
}

// buildShotPaths 返回截图的"相对路径"和"绝对路径"。
//
//   - relPath 存进 DB(query.screenshot_path),portal API 用它定位文件
//   - absPath 给 prober 实际写文件用
//
// 相对路径:"<taskID>/<platform>-<queryID>.png"(不带任何 "storage/" 前缀);
// 这样如果以后改根目录或迁移机器,DB 字段无需 migration。
func (s *Scheduler) buildShotPaths(taskID, queryID int64, platform string) (rel, abs string) {
	platform = strings.ReplaceAll(platform, "/", "_")
	fname := platform + "-" + intToStr(queryID) + ".png"
	rel = filepath.Join(intToStr(taskID), fname)
	root := s.shotRoot
	if root == "" {
		// 兜底:cfg 没传 shotRoot 时回退到老的相对路径,保持向后兼容
		root = filepath.Join("storage", "metric-screenshots")
	}
	abs = filepath.Join(root, rel)
	return rel, abs
}

func intToStr(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := false
	if n < 0 {
		neg = true
		n = -n
	}
	var buf [24]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
