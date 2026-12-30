// rule_prober.go 唯一 Prober 实现:按 rule.Rule 跑通用询问引擎。
//
// 没有 doubao/deepseek 等"平台分支":新增平台只需在 admin 端添加一条 metric_rules
// 记录,所有 selector / 完成检测 / 截图策略 / prepare_steps 都从 rule 取。
//
// 引擎职责:
//   - Login    打开 LoginURL → 周期截 QRCode → 稳定监视登录态与可编辑 composer → 收 cookies
//   - Ask      Navigate(HomeURL) → captcha 检 → 等输入框 → prepare steps →
//     HumanType → 发送 → WaitContentStable(按 DoneDetection 配置)→
//     按 ScreenshotConfig 截图 → ExtractCleanText
//   - Health   按 HealthCheck DSL 探测 success/expired/banned selector
//
// 设计要点:每个 Ask 都开一个新 page,跑完关掉;同 accountID + proxyURL 复用
// 同一个 IsolatedContext(cookies 共享),指纹由 infra/browser 派生。
package prober

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

// samePath 判定两个 URL 的 path 部分是否相同。
// 仅比较 path,不看 query/fragment,这样 `/chat` 和 `/chat?from_login=1` 算同一页。
// 解析失败时退化为原串相等比较。
func samePath(a, b string) bool {
	pa, ea := neturl.Parse(a)
	pb, eb := neturl.Parse(b)
	if ea != nil || eb != nil {
		return a == b
	}
	return pa.Path == pb.Path
}

// loginDebugLogger 全局可选 logger,扫码登录 worker 用它输出诊断日志。
// 默认 zap.NewNop()(完全静默),app 启动时由 service 注入真 logger。
var loginDebugLogger = zap.NewNop()

// SetLoginDebugLogger 注入诊断 logger;app 启动时由 metric.Service 调一次。
// 设 nil 等价于关掉日志。
func SetLoginDebugLogger(l *zap.Logger) {
	if l == nil {
		loginDebugLogger = zap.NewNop()
		return
	}
	loginDebugLogger = l
}

// RuleProber 一条规则一个实例(无状态除了 rule 引用)。
type RuleProber struct {
	rule *rule.Rule
}

// NewRuleProber 构造。
func NewRuleProber(r *rule.Rule) *RuleProber {
	return &RuleProber{rule: r}
}

func (p *RuleProber) Code() string { return p.rule.PlatformCode }
func (p *RuleProber) Name() string { return p.rule.PlatformName }

// Rule 暴露底层规则(供 pyEngine 把整条 metric_rules DSL 下发给 geo-pybrowser)。
// 不改 Prober 接口,仅在具体类型上加只读访问器。
func (p *RuleProber) Rule() *rule.Rule { return p.rule }

// NeedsPythonEngine 该平台是否依赖只有 Python 引擎实现的网络层答案抽取(AnswerAPI)。
// nano_ai 等平台答案由自定义渲染器绘制、不进 light DOM,只走流式 API → go-rod 路径抽不到答案。
// 调度器据此对这类平台强制走 Python;Python 不可用时直接判 query 失败,杜绝「go 引擎抽到空答案
// 却被当成功落库」(假成功 + 污染可见度 + 已计费)。仅看 AnswerAPI:元宝答案在 DOM 可抽(仅信源
// CitationAPI 是 python-only,go 下信源缺失属可接受降级),故不强制元宝走 python。
func (p *RuleProber) NeedsPythonEngine() bool {
	if p == nil || p.rule == nil {
		return false
	}
	return rule.UnmarshalAnswerAPI(p.rule.AnswerAPI).URLPattern != ""
}

// ── Login ────────────────────────────────────────────────────────────────

const stableLoginEvidenceChecks = 3

var loginContextSequence atomic.Int64

// nextLoginContextAccountID allocates a process-unique negative identity for
// an interactive login browser context. Real account IDs are positive; using
// a fresh negative identity for every login prevents a later login from
// inheriting cookies or Web Storage left by an earlier session for the same
// tenant/platform.
func nextLoginContextAccountID() int64 {
	return -loginContextSequence.Add(1)
}

func acquireLoginContext(mgr *browser.Manager, proxyURL string) (int64, *browser.IsolatedContext, error) {
	contextAccountID := nextLoginContextAccountID()
	ictx, err := mgr.IsolatedContextForWithProxy(contextAccountID, proxyURL)
	if err != nil {
		return 0, nil, err
	}
	return contextAccountID, ictx, nil
}

// Login 扫码登录,周期推二维码 + 监视登录态。
//
// 登录完成只依赖被动 DOM/URL 证据：LoginCheck 与真实可编辑 composer 必须连续
// 命中 stableLoginEvidenceChecks 次。人工确认只提示重新检查，不能替代登录证据。
func (p *RuleProber) Login(ctx context.Context, mgr *browser.Manager, tenantID int64, proxyURL string,
	cb LoginCallbacks, expiresAt time.Time,
) (LoginResult, error) {
	onQR := cb.OnQR
	if mgr == nil {
		return LoginResult{}, errors.New("prober login: browser manager nil")
	}
	if p.rule.LoginURL == "" {
		return LoginResult{}, fmt.Errorf("prober login: rule %q 未配置 login_url", p.rule.PlatformCode)
	}
	// 每次登录使用全新的临时身份。旧实现按 tenant+platform 生成稳定 pseudoID，
	// 连续重登会复用上一会话的 cookie/localStorage/sessionStorage，甚至直接把
	// 旧账号凭据再次保存。
	contextAccountID, ictx, err := acquireLoginContext(mgr, proxyURL)
	if err != nil {
		return LoginResult{}, fmt.Errorf("login isolated ctx: %w", err)
	}
	contextHandedOff := false
	defer func() {
		if !contextHandedOff {
			_ = mgr.DiscardAllAccountContexts(contextAccountID)
		}
	}()
	page, err := ictx.NewPage()
	if err != nil {
		return LoginResult{}, fmt.Errorf("login new page: %w", err)
	}
	// page 生命周期:Phase 1(本函数)失败立刻关;成功返回给调用方(service),
	// 由 service 在跑完被动验证/人机验证后 close。这样 worker 能在登录的同一 page 上
	// 继续收集 cookies/storage 并复用反爬指纹。
	// 旧调用者直接忽略 res.Page 即可,但会有 chromium target 泄漏 — 全部已升级。
	keepPage := false
	defer func() {
		if !keepPage {
			_ = page.Close()
		}
	}()
	// 交互式登录(人来扫码/输入):收窄视口到登录友好尺寸,避免指纹池 2560×1440 让二维码/
	// 输入框在 viewer 里太小。自动 QR 模式保留指纹原始视口(反检测多样性)。
	if cb.Interactive {
		platform.CapLoginViewport(page)
	}
	if err := InjectStealth(page); err != nil {
		return LoginResult{}, fmt.Errorf("login inject stealth: %w", err)
	}
	ApplyChineseDesktopUA(page) // Navigate 前设中文 Windows UA,防国内平台重定向英文版
	pageReadySent := false
	notifyPageReady := func() {
		if pageReadySent || !cb.Interactive || cb.OnPageReady == nil {
			return
		}
		pageReadySent = true
		cb.OnPageReady(page)
	}
	// 交互式登录:page 创建完成后先暴露给 viewer。后续 Navigate / prepare_steps 即便被
	// 目标站拖慢,前端也能先连上这一个 chromium target,不再一直卡在等待远程浏览器。
	notifyPageReady()
	if err := page.Context(ctx).Navigate(p.rule.LoginURL); err != nil {
		return LoginResult{}, WrapErr(ErrPlatformDown, err)
	}
	_ = page.WaitLoad()
	// 留一点时间给 SPA 路由 / 二维码 canvas 渲染(豆包/DeepSeek 都是 SPA)
	select {
	case <-time.After(1500 * time.Millisecond):
	case <-ctx.Done():
		return LoginResult{}, ctx.Err()
	}
	// 扫码模式:自动切到"扫码登录"tab(DeepSeek 默认进密码登录 tab)。
	// 交互式登录不切 — 让用户自己选手机号/密码/扫码方式(DeepSeek 默认密码 tab 正合适)。
	if !cb.Interactive {
		tryClickQRLoginTab(page)
	}
	select {
	case <-time.After(800 * time.Millisecond):
	case <-ctx.Done():
		return LoginResult{}, ctx.Err()
	}
	// 平台特定的"开启登录入口"前置动作:豆包/千问/元宝需要点"登录"按钮弹 modal。
	// 交互式登录同样需要这步把登录表单/二维码呈现到画面里供用户操作。
	if loginPrep, err := rule.UnmarshalPrepareSteps(p.rule.LoginPrepareSteps); err == nil && len(loginPrep) > 0 {
		for _, step := range loginPrep {
			_ = p.runPrepareStep(ctx, page, step)
		}
		select {
		case <-time.After(1200 * time.Millisecond):
		case <-ctx.Done():
			return LoginResult{}, ctx.Err()
		}
	}

	// 交互式登录:登录入口已呈现,立刻把 page 交给 service 注册进 sessionPages,
	// 让前端 viewer 从登录一开始就能连上实时操控(不必等到 captcha 阶段)。
	notifyPageReady()

	loggedInSels := rule.UnmarshalStringArray(p.rule.LoggedInSelectors)
	inputSels := rule.UnmarshalStringArray(p.rule.InputSelectors)
	qrSels := rule.UnmarshalStringArray(p.rule.QRCodeSelectors)
	loginCheckJS := strings.TrimSpace(p.rule.LoggedInCheckJS)
	qrCfg := rule.UnmarshalQRCapture(p.rule.QRCapture)
	loginCheckCfg := rule.UnmarshalLoginCheck(p.rule.LoginCheck)

	// 与 Python 登录驱动保持相同节奏：每 1.5s 观察一次，连续三次命中覆盖约 3s。
	loginTick := time.NewTicker(1500 * time.Millisecond)
	qrTick := time.NewTicker(2 * time.Second)
	defer loginTick.Stop()
	defer qrTick.Stop()

	lastFingerprint := ""
	startedAt := time.Now()
	prepRetried := false // 8s 仍无 QR 时重跑一次 prepare_steps(豆包 modal 偶发不弹)
	lastDebugLog := time.Time{}
	// manual_confirm 随 1.5s 登录检测 tick 读 DB；debug 推送仍跟 lastDebugLog
	// 走 5s 节流(下面的"每 5s 输出一次诊断"那段)。
	lastManualCheck := time.Time{}
	manualConfirmObserved := false
	stableEvidenceCount := 0

	// OAuth 中间页跳转兜底:某些平台(如 DeepSeek 微信扫码)登录回调会停在
	// `/authorized?...` 这种中间路径,本该 JS 自动二跳到主页,但 stealth/headless
	// 环境下偶尔卡住不动 — 表现就是 URL 离开 LoginURL 但又没到 HomeURL,
	// textarea 永远不出现。这里跟踪"非 LoginURL 也非 HomeURL"的停留时长,
	// 持续 5s+ 且未 logged_in 就主动 Navigate(HomeURL) 救一次。
	// 仅触发一次(避免循环);Login/Home path 相同的平台(如豆包,两者都是 /chat)
	// URL 永远落在二者之一,自然不会触发,不影响。
	var (
		stuckURL          string
		stuckSince        time.Time
		oauthRedirectDone bool
	)
	if !cb.Interactive {
		if shot := captureQRWithCfg(page, qrSels, qrCfg); shot != "" {
			lastFingerprint = QrcodeFingerprint([]byte(shot)) // 用 b64 串本身的 md5 当指纹
			if onQR != nil {
				onQR(shot)
			}
		}
	}

	// 选哪个判定路径,日志里会标出来,运维一眼能看出走的是新 DSL 还是 fallback。
	checkPath := "selectors_fallback"
	switch {
	case !loginCheckCfg.IsEmpty():
		checkPath = "login_check_dsl"
	case loginCheckJS != "":
		checkPath = "logged_in_check_js"
	}
	loginDebugLogger.Info("metric login worker started",
		zap.String("platform", p.rule.PlatformCode),
		zap.String("login_url", sanitizeDebugURL(p.rule.LoginURL)),
		zap.String("check_path", checkPath))

	for {
		select {
		case <-ctx.Done():
			return LoginResult{}, ctx.Err()
		case <-time.After(time.Until(expiresAt)):
			return LoginResult{}, errors.New("登录超时")
		case <-loginTick.C:
			// 手动确认只表示用户已完成操作并提示持续重检，不能替代 LoginCheck；
			// 最终仍需登录态与可编辑 composer 连续稳定，防止保存游客态会话。
			if cb.IsManualConfirmed != nil && time.Since(lastManualCheck) > time.Second {
				lastManualCheck = time.Now()
				if cb.IsManualConfirmed() && !manualConfirmObserved {
					manualConfirmObserved = true
					loginDebugLogger.Info("metric login manual confirm",
						zap.String("platform", p.rule.PlatformCode),
						zap.String("url", sanitizeDebugURL(currentURL(page))),
						zap.String("action", "wait_for_passive_evidence"))
				}
			}
			// 登录态判定优先级:
			//   1. LoginCheckConfig (DSL,结构化条件,新平台首选)
			//   2. LoggedInCheckJS  (老,手写 JS,留兼容)
			//   3. LoggedInSelectors + !isOnLoginPage (更老,兜底)
			loginStateReady := false
			switch {
			case !loginCheckCfg.IsEmpty():
				loginStateReady = evalLoginCheck(page, loginCheckCfg)
			case loginCheckJS != "":
				if res, err := evalIIFE(page, loginCheckJS); err == nil && res != nil {
					loginStateReady = res.Value.Bool()
				}
			default:
				loginStateReady = hasAnySelector(page, loggedInSels) && !isOnLoginPage(page, p.rule.LoginURL)
			}
			composerReady := hasInteractableInput(page, inputSels)
			loginVeto := p.hasLoginCompletionVeto(page, loginCheckCfg, qrSels)
			passiveReady := loginCompletionEvidenceReady(loginStateReady, manualConfirmObserved, composerReady) && !loginVeto
			// The previous := in this case shadowed the outer counter, so every tick
			// started at zero. Persist it only for Yuanbao; other platform behavior is
			// intentionally unchanged in this scoped fix.
			var observedStableEvidenceCount int
			var loggedIn bool
			stableEvidenceCount, observedStableEvidenceCount, loggedIn = advanceLoginEvidenceOnTick(
				p.rule.PlatformCode, stableEvidenceCount, passiveReady)
			// OAuth 中间页跳转兜底(见 worker 顶部 stuckURL 注释)
			if !oauthRedirectDone && !passiveReady && p.rule.HomeURL != "" {
				cur := currentURL(page)
				if cur != "" && !samePath(cur, p.rule.LoginURL) && !samePath(cur, p.rule.HomeURL) {
					if stuckURL != cur {
						stuckURL = cur
						stuckSince = time.Now()
					} else if time.Since(stuckSince) > 5*time.Second {
						oauthRedirectDone = true
						loginDebugLogger.Info("metric login oauth_redirect_fallback",
							zap.String("platform", p.rule.PlatformCode),
							zap.String("stuck_url", sanitizeDebugURL(cur)),
							zap.String("target", sanitizeDebugURL(p.rule.HomeURL)))
						_ = page.Context(ctx).Navigate(p.rule.HomeURL)
					}
				} else {
					stuckURL = ""
					stuckSince = time.Time{}
				}
			}

			// 每 5s 输出一次诊断 — 用户扫码后没自动判成功时,直接看日志:
			// 当前 URL + 哪条 rule 命中/失败 + 整体 loggedIn + 当前 cookies 数量。
			// cookies 数是核心诊断信号:豆包扫码一旦在平台侧落地,无论 URL 跳没跳,
			// 浏览器都会收到一批新 cookies。如果 cookies 一直停在初始数,
			// 那就是 chromium 这边没拿到登录信号(平台风控/手机未确认/QR 过期),
			// 跟我们的判定规则无关。
			if time.Since(lastDebugLog) > 5*time.Second {
				lastDebugLog = time.Now()
				cookieCount := 0
				if cs, err := page.Cookies(nil); err == nil {
					cookieCount = len(cs)
				}
				curURL := sanitizeDebugURL(currentURL(page))
				ruleStatus := describeLoginCheckStatus(page, p.rule, loginCheckCfg, loginCheckJS, loggedInSels)
				loginDebugLogger.Info("metric login probe",
					zap.String("platform", p.rule.PlatformCode),
					zap.String("url", curURL),
					zap.Bool("logged_in", loggedIn),
					zap.Bool("login_state_ready", loginStateReady),
					zap.Bool("composer_ready", composerReady),
					zap.Bool("login_veto", loginVeto),
					zap.Int("stable_evidence_count", observedStableEvidenceCount),
					zap.Int("cookies", cookieCount),
					zap.String("check_path", checkPath),
					zap.Strings("rule_status", ruleStatus))
				// debug 模式:把全屏截图 + URL + rule 命中情况推给前端,
				// 让客户在 modal 里看到当前 chromium 真实画面。截图失败不阻塞主流程。
				if cb.DebugEnabled && cb.OnDebug != nil {
					shotB64 := ""
					if shot, err := ScreenshotFullPage(page); err == nil && len(shot) > 0 {
						shotB64 = ScreenshotToBase64(shot)
					}
					cb.OnDebug(shotB64, curURL, ruleStatus)
				}
			}
			if loggedIn {
				loginDebugLogger.Info("metric login success",
					zap.String("platform", p.rule.PlatformCode),
					zap.String("url", sanitizeDebugURL(currentURL(page))))
				bundle, err := collectCookies(page)
				if err != nil {
					return LoginResult{}, fmt.Errorf("collect cookies: %w", err)
				}
				// 把 page 交给 service 做被动收尾/人机验证,本函数不再关 page
				keepPage = true
				contextHandedOff = true
				return LoginResult{Cookies: bundle, Page: page, ContextAccountID: contextAccountID}, nil
			}
		case <-qrTick.C:
			if time.Now().After(expiresAt) {
				return LoginResult{}, errors.New("登录超时")
			}
			// 交互式登录不抓二维码;这个 tick 仅用于上面的超时兜底。
			if cb.Interactive {
				continue
			}
			shot := captureQRWithCfg(page, qrSels, qrCfg)
			if shot == "" {
				// 豆包风控:点"登录"按钮后偶发 modal 不弹/被风控拦,8s 重跑一次 prepare_steps
				// 重新触发 modal 渲染。对齐 sale/client doubao-login.ts 的 qrNotFoundReported 分支。
				//
				// 关键守卫 `lastFingerprint == ""`:只在"从未抓到过 QR"时重试。
				// 否则 — 用户扫码完成 modal 关闭后 shot 也会变 "",此时若再重跑
				// prepare_steps,会把刚关掉的登录 modal 又点开,"登录"字反复可见,
				// no_text 永远 false,loggedIn 死循环判不出来(实测复现于豆包扫码成功 8s 后)。
				if !prepRetried && lastFingerprint == "" && time.Since(startedAt) > 8*time.Second {
					prepRetried = true
					if loginPrep, err := rule.UnmarshalPrepareSteps(p.rule.LoginPrepareSteps); err == nil && len(loginPrep) > 0 {
						for _, step := range loginPrep {
							_ = p.runPrepareStep(ctx, page, step)
						}
					}
				}
				continue
			}
			fp := QrcodeFingerprint([]byte(shot))
			if fp != lastFingerprint {
				lastFingerprint = fp
				if onQR != nil {
					onQR(shot)
				}
			}
		}
	}
}

// ── CheckHealth ─────────────────────────────────────────────────────────

// CheckHealth 探测账号 cookies 是否仍能登录上平台。
//
// 判定逻辑(对齐 hc 的优先级文档):
//  1. banned_selector 命中 → banned
//  2. expired_selector 命中 → expired
//  3. AllOf/AnyOf DSL 非空 → 跑 evalLoginCheck 一份判定:
//     all_of 全过 + any_of 至少一条命中(空 any_of 视为通过) → healthy
//     明确命中登录页/登录按钮/游客态证据 → expired
//     仅缺少 composer 或正向登录证据 → unknown
//  4. DSL 都空 + SuccessSelector 非空 → 老路径(单 selector 命中即 healthy)
//  5. 都没配 → unknown
//
// 老的单 selector 路径在主页 textarea 未登录时也存在的平台(豆包/DeepSeek)
// 会**误标 healthy**。引入 DSL 后 admin 把 health_check 改成 all_of=
// [has_visible(textarea), no_text("登录"), not_on_url("/passport")] 就能彻底
// 杜绝误报,且跟扫码登录用同一份判定逻辑。
func (p *RuleProber) CheckHealth(ctx context.Context, mgr *browser.Manager, account *platform.Account, proxyURL string) (platform.HealthReport, error) {
	return p.checkHealthInCredentialScope(ctx, mgr, account, proxyURL, "")
}

// CheckHealthInCredentialScope runs the same read-only health probe in a
// caller-owned isolated credential scope. Manual-browser candidate validation
// uses a unique scope so it can never pass from state accumulated in the
// interactive session that produced the candidate.
func (p *RuleProber) CheckHealthInCredentialScope(ctx context.Context, mgr *browser.Manager, account *platform.Account, proxyURL, scope string) (platform.HealthReport, error) {
	return p.checkHealthInCredentialScope(ctx, mgr, account, proxyURL, scope)
}

func (p *RuleProber) checkHealthInCredentialScope(ctx context.Context, mgr *browser.Manager, account *platform.Account, proxyURL, scope string) (platform.HealthReport, error) {
	if account == nil {
		return platform.HealthReport{Status: "unknown", Note: "account nil"}, nil
	}
	hc, err := rule.UnmarshalHealthCheck(p.rule.HealthCheck)
	if err != nil {
		return platform.HealthReport{Status: "unknown", Note: "health_check 配置解析失败: " + err.Error()}, nil
	}
	if hc.URL == "" {
		return platform.HealthReport{Status: "unknown", Note: "rule.health_check 未配置 url"}, nil
	}
	if hc.DSLEmpty() && hc.SuccessSelector == "" {
		return platform.HealthReport{Status: "unknown", Note: "rule.health_check 既无 all_of/any_of 也无 success_selector"}, nil
	}

	ictx, err := AcquireMetricCredentialContext(mgr, account.ID, proxyURL, account.Cookies, scope)
	if err != nil {
		return platform.HealthReport{Status: "unknown", Note: err.Error()}, nil
	}
	page, err := ictx.NewPage()
	if err != nil {
		return platform.HealthReport{Status: "unknown", Note: err.Error()}, nil
	}
	defer func() { _ = page.Close() }()
	_ = InjectStealth(page)
	if err := ApplyCookies(page, account.Cookies); err != nil {
		return healthCookieApplyFailureReport(err), nil
	}
	// 在首次导航前安装只对目标 origin 生效的 document-start storage bootstrap。
	// SPA 路由守卫因此在唯一一次进入 hc.URL 时就能读到登录态；避免首航
	// 跳登录页后再导航共享同一超时预算。无 storage 时不安装脚本，仍只导航一次。
	removeStorageBootstrap, _, storageErr := installStorageBootstrap(page, hc.URL, account.Cookies)
	if storageErr != nil {
		return healthStorageRestoreFailureReport(storageErr), nil
	}
	if removeStorageBootstrap != nil {
		defer func() { _ = removeStorageBootstrap() }()
	}

	// 30s 单次导航预算；外层 service 仍有 45s 总闸。
	pageCtx := page.Context(ctx).Timeout(30 * time.Second)
	if err := pageCtx.Navigate(hc.URL); err != nil {
		return platform.HealthReport{Status: "unknown", Note: err.Error()}, nil
	}
	_ = pageCtx.WaitLoad()

	// SPA 编辑器可能在 load 之后数秒才挂载。健康检查在既有超时预算内有界
	// 轮询：封禁证据立即终止，登录证据需短暂连续稳定；晚到的健康证据可转 healthy；始终
	// 没有决定性证据则仍为 unknown，绝不因一次过早采样冻结账号。
	return p.waitForHealthEvidence(ctx, page.Context(ctx), hc, 8*time.Second, 250*time.Millisecond), nil
}

// healthCookieApplyFailureReport deliberately ignores the browser error body.
// CDP errors can echo rejected cookie parameters, including credential values;
// health notes are persisted and must never become a secret exfiltration path.
func healthCookieApplyFailureReport(_ error) platform.HealthReport {
	return platform.HealthReport{Status: "unknown", Note: "设置 Cookie 失败"}
}

func healthStorageRestoreFailureReport(_ error) platform.HealthReport {
	return platform.HealthReport{Status: "unknown", Note: "恢复 storage 后重新导航失败"}
}

func askCookieApplyFailureError(_ error) error {
	return fmt.Errorf("%w: 设置 Cookie 失败", ErrPlatformDown)
}

func askStorageRestoreFailureError(_ error) error {
	return fmt.Errorf("%w: 恢复 storage 后重新导航失败", ErrPlatformDown)
}

const (
	healthExpirySettle        = 750 * time.Millisecond
	healthExpiryStableChecks  = 3
	healthHealthySettle       = 750 * time.Millisecond
	healthHealthyStableChecks = 3
)

// installStorageBootstrap restores Web Storage for target's origin on the next
// document before the SPA route guard runs. It never navigates. The origin
// guard is a confidentiality boundary: target tokens are never exposed to a
// cross-origin OAuth/login document.
func installStorageBootstrap(page *rod.Page, target string, bundle platform.CookieBundle) (remove func() error, installed bool, err error) {
	hasStorage := len(bundle.LocalStorage) > 0 || len(bundle.SessionStorage) > 0
	if !hasStorage {
		for _, item := range bundle.Origins {
			if len(item.LocalStorage) > 0 || len(item.SessionStorage) > 0 {
				hasStorage = true
				break
			}
		}
	}
	if !hasStorage {
		return nil, false, nil
	}
	u, err := neturl.Parse(target)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, false, errors.New("invalid storage target URL")
	}
	origin := u.Scheme + "://" + u.Host
	localStorage, sessionStorage := bundle.StorageForOrigin(origin)
	if len(localStorage) == 0 && len(sessionStorage) == 0 {
		return nil, false, nil
	}
	originJSON, err := json.Marshal(origin)
	if err != nil {
		return nil, false, errors.New("marshal storage origin failed")
	}
	localJSON, err := json.Marshal(localStorage)
	if err != nil {
		return nil, false, errors.New("marshal local storage failed")
	}
	sessionJSON, err := json.Marshal(sessionStorage)
	if err != nil {
		return nil, false, errors.New("marshal session storage failed")
	}
	bootstrap := fmt.Sprintf(`(() => {
		try {
			if (window.location.origin !== %s) return;
			const ls = %s, ss = %s;
			for (const k of Object.keys(ls)) localStorage.setItem(k, ls[k]);
			for (const k of Object.keys(ss)) sessionStorage.setItem(k, ss[k]);
		} catch (_) {}
	})()`, string(originJSON), string(localJSON), string(sessionJSON))
	remove, err = page.EvalOnNewDocument(bootstrap)
	if err != nil {
		// EvalOnNewDocument failures can echo the injected script, which embeds
		// storage values. Never let that raw CDP error escape to persisted notes.
		return nil, false, errors.New("install storage bootstrap failed")
	}
	return remove, true, nil
}

// restoreStorageAndNavigateTarget preserves the existing Ask behavior: install
// the guarded bootstrap after its initial navigation, then explicitly re-enter
// target. CheckHealth installs the same bootstrap before its sole navigation.
func restoreStorageAndNavigateTarget(page *rod.Page, target string, bundle platform.CookieBundle) (bool, error) {
	remove, installed, err := installStorageBootstrap(page, target, bundle)
	if err != nil || !installed {
		return installed, err
	}
	defer func() { _ = remove() }()
	if err := page.Navigate(target); err != nil {
		return true, errors.New("navigate storage target failed")
	}
	_ = page.WaitLoad()
	return true, nil
}

func (p *RuleProber) waitForHealthEvidence(ctx context.Context, page *rod.Page, hc rule.HealthCheck, maxWait, pollEvery time.Duration) platform.HealthReport {
	if maxWait <= 0 {
		maxWait = time.Millisecond
	}
	if pollEvery <= 0 {
		pollEvery = 250 * time.Millisecond
	}
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	last := platform.HealthReport{Status: "unknown", Note: "健康证据尚未出现"}
	var expiryFirstSeen time.Time
	expiryStableChecks := 0
	var healthyFirstSeen time.Time
	healthyStableChecks := 0
	for {
		if err := ctx.Err(); err != nil {
			last.OK = false
			last.Status = "unknown"
			last.Note = truncateHealthNote(last.Note + "; 检测上下文结束: " + err.Error())
			return last
		}
		if report, terminal := p.classifyHealthEvidenceOnce(page, hc); terminal {
			if report.Status == "banned" {
				return report
			}
			now := time.Now()
			switch report.Status {
			case "expired":
				healthyFirstSeen = time.Time{}
				healthyStableChecks = 0
				if expiryFirstSeen.IsZero() {
					expiryFirstSeen = now
					expiryStableChecks = 1
				} else {
					expiryStableChecks++
				}
				last = report
				if expiryStableChecks >= healthExpiryStableChecks && now.Sub(expiryFirstSeen) >= healthExpirySettle {
					return report
				}
			case "healthy":
				expiryFirstSeen = time.Time{}
				expiryStableChecks = 0
				if healthyFirstSeen.IsZero() {
					healthyFirstSeen = now
					healthyStableChecks = 1
				} else {
					healthyStableChecks++
				}
				last = report
				if healthyStableChecks >= healthHealthyStableChecks && now.Sub(healthyFirstSeen) >= healthHealthySettle {
					return report
				}
			}
		} else {
			last = report
			expiryFirstSeen = time.Time{}
			expiryStableChecks = 0
			healthyFirstSeen = time.Time{}
			healthyStableChecks = 0
		}
		select {
		case <-ctx.Done():
			last.OK = false
			last.Status = "unknown"
			last.Note = truncateHealthNote(last.Note + "; 检测上下文结束: " + ctx.Err().Error())
			return last
		case <-timer.C:
			last.OK = false
			last.Status = "unknown"
			last.Note = truncateHealthNote(last.Note + "; 等待健康证据超时")
			return last
		case <-ticker.C:
		}
	}
}

func (p *RuleProber) classifyHealthEvidenceOnce(page *rod.Page, hc rule.HealthCheck) (platform.HealthReport, bool) {
	if hc.BannedSelector != "" && hasVisibleSelector(page, []string{hc.BannedSelector}, 1, 1) {
		return platform.HealthReport{Status: "banned", Note: "命中封号 selector"}, true
	}
	// URL 已明确跳到登录页时可以判定 cookies 失效。这与“编辑器暂未渲染”
	// 不同，后者不能证明登录已过期，必须保留 unknown 以免误伤账号。
	if isOnLoginPage(page, p.rule.LoginURL) {
		return platform.HealthReport{Status: "expired", Note: "当前页面已跳转到登录页"}, true
	}
	if hc.ExpiredSelector != "" && hasActionableSelector(page, []string{hc.ExpiredSelector}, 1, 1) {
		return platform.HealthReport{Status: "expired", Note: "命中重登 selector"}, true
	}
	if !hc.DSLEmpty() {
		dslCfg := rule.LoginCheckConfig{AllOf: hc.AllOf, AnyOf: hc.AnyOf}
		desc := describeLoginCheckStatus(page, p.rule, dslCfg, "", nil)
		explicitExpired := firstExplicitExpiryRule(hc.AllOf, func(r rule.LoginCheckRule) bool {
			return evalLoginRule(page, r)
		})
		report := classifyHealthLoginCheck(evalLoginCheck(page, dslCfg), explicitExpired, desc)
		if report.Status == "healthy" && p.hasLoginCompletionVeto(page, dslCfg, rule.UnmarshalStringArray(p.rule.QRCodeSelectors)) {
			return platform.HealthReport{Status: "unknown", Note: "页面仍显示登录、二维码或模态层"}, false
		}
		return report, report.Status == "healthy" || report.Status == "expired" || report.Status == "banned"
	}
	// 老路径兜底也必须是可见元素；隐藏/预挂载节点不能证明账号健康。
	if hasVisibleSelector(page, []string{hc.SuccessSelector}, 1, 1) {
		if p.hasLoginCompletionVeto(page, rule.LoginCheckConfig{}, rule.UnmarshalStringArray(p.rule.QRCodeSelectors)) {
			return platform.HealthReport{Status: "unknown", Note: "页面仍显示登录、二维码或模态层"}, false
		}
		return platform.HealthReport{OK: true, Status: "healthy"}, true
	}
	return platform.HealthReport{Status: "unknown", Note: "success_selector 未命中"}, false
}

func truncateHealthNote(note string) string {
	if len(note) > 480 {
		return note[:480] + "..."
	}
	return note
}

// firstExplicitExpiryRule 只把“本应不出现的登录/游客文案已可见”和
// “仍停留在登录 URL”当成过期证据。has_visible/has_text 等正向证据未命中
// 只能说明 SPA 尚未渲染、选择器漂移或页面异常，不能武断地冻结账号。
func firstExplicitExpiryRule(rules []rule.LoginCheckRule, eval func(rule.LoginCheckRule) bool) string {
	if eval == nil {
		return ""
	}
	for _, r := range rules {
		if r.Kind != "no_text" && r.Kind != "not_on_url" {
			continue
		}
		if !eval(r) {
			return describeRule(r)
		}
	}
	return ""
}

func classifyHealthLoginCheck(loggedIn bool, explicitExpired string, desc []string) platform.HealthReport {
	if loggedIn {
		return platform.HealthReport{OK: true, Status: "healthy"}
	}
	note := "DSL 判定未通过: " + strings.Join(desc, " | ")
	if explicitExpired != "" {
		note = "命中明确未登录证据: " + explicitExpired + "; " + note
	}
	if len(note) > 480 {
		note = note[:480] + "..."
	}
	if explicitExpired != "" {
		return platform.HealthReport{Status: "expired", Note: note}
	}
	return platform.HealthReport{Status: "unknown", Note: note}
}

// ── Ask ──────────────────────────────────────────────────────────────────

// captureAskSnap Ask 流程的中间快照助手:抓全屏 PNG 写到 ScreenshotDir/<queryID>-<stage>.png,
// 然后调 in.OnSnapshot 让 service 写一行 metric_task_query_snapshots。
//
// Debug=false 或 OnSnapshot 为空时 no-op,保持非 debug 模式开销跟旧版一致。
// 截图/写盘任一失败不影响 Ask 主流程 — snapshot 仅诊断用,失败时回调里的 path 为空。
func (p *RuleProber) captureAskSnap(page *rod.Page, in *AskInput, stage, note string) {
	if !in.Debug || in.OnSnapshot == nil {
		return
	}
	curURL := sanitizeDebugURL(currentURL(page))
	relPath := ""
	if in.ScreenshotDir != "" && in.QueryID > 0 {
		shot, err := ScreenshotFullPage(page)
		if err == nil && len(shot) > 0 {
			filename := fmt.Sprintf("%d-%s.png", in.QueryID, stage)
			abs := filepath.Join(in.ScreenshotDir, filename)
			if mkerr := os.MkdirAll(in.ScreenshotDir, 0o755); mkerr == nil {
				if werr := os.WriteFile(abs, shot, 0o644); werr == nil {
					relPath = filename
				}
			}
		}
	}
	in.OnSnapshot(stage, relPath, curURL, note)
}

// inputClearsForDone 判定平台「发送成功后输入框是否被清空」。派发策略对所有平台都已
// 收敛为单次提交；此值只供上层判断“派发前明确失败”能否立即结束等待。
//
// 取值优先级:
//  1. DoneDetection.InputClearsOnSend 显式设置 → 以它为准(seed 对不清空型文心/Kimi 显式置 false)。
//  2. 否则按 Mode 推导:content_stable → false(不清空),其余 → true(清空)。
//
// ⚠ Mode 本意是「流式完成检测方式」,与「是否清空」正交,只是当前 seed 恰好对齐;新增/改配平台时务必
// 同步显式字段(见 rule/seed.go 各平台 done 构造处),否则可能回归。DoneDetection 解析失败(done 零值、
// Mode="")时保守返回 true。
func inputClearsForDone(done rule.DoneDetection) bool {
	if done.InputClearsOnSend != nil {
		return *done.InputClearsOnSend
	}
	return done.Mode != "content_stable"
}

// explicitPreDispatchLoginEvidence classifies a missing composer without
// guessing. Same-URL platforms cannot rely on /login path detection, so reuse
// only violated no_text/not_on_url login rules. Missing positive selectors by
// themselves remain a platform/rendering failure and must not trigger account
// failover.
func (p *RuleProber) explicitPreDispatchLoginEvidence(page *rod.Page) string {
	if isOnLoginPage(page, p.rule.LoginURL) {
		return "login URL"
	}
	cfg := rule.UnmarshalLoginCheck(p.rule.LoginCheck)
	return firstExplicitExpiryRule(cfg.AllOf, func(r rule.LoginCheckRule) bool {
		return evalLoginRule(page, r)
	})
}

func (p *RuleProber) Ask(ctx context.Context, mgr *browser.Manager, in AskInput) (AskResult, error) {
	if in.Account == nil {
		return AskResult{}, errors.New("ask: account nil")
	}
	if in.Question == "" {
		return AskResult{}, errors.New("ask: question empty")
	}
	if p.rule.HomeURL == "" {
		return AskResult{}, fmt.Errorf("ask: rule %q 未配置 home_url", p.rule.PlatformCode)
	}
	timeout := in.Timeout
	if timeout == 0 {
		timeout = time.Duration(p.rule.AskTimeoutSec) * time.Second
	}
	if timeout == 0 {
		timeout = 240 * time.Second
	}
	t0 := time.Now()

	ictx, err := AcquireMetricCredentialContext(mgr, in.Account.ID, in.ProxyURL, in.Account.Cookies, "")
	if err != nil {
		return AskResult{}, WrapErr(ErrPlatformDown, err)
	}
	page, err := ictx.NewPage()
	if err != nil {
		return AskResult{}, WrapErr(ErrPlatformDown, err)
	}
	defer func() { _ = page.Close() }()
	if err := InjectStealth(page); err != nil {
		return AskResult{}, WrapErr(ErrPlatformDown, err)
	}
	// 焦点模拟:让 document.hasFocus()=true,否则无头下分享"复制链接"不触发、剪贴板读写被拒。
	EnableFocusEmulation(page)
	// 中文 Windows 桌面 UA(Navigate 前):防国内平台对 Mac/旧版受控页路由到英文国际版(如 Kimi)。
	ApplyChineseDesktopUA(page)
	if err := ApplyCookies(page, in.Account.Cookies); err != nil {
		return AskResult{}, askCookieApplyFailureError(err)
	}

	askCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	pageCtx := page.Context(askCtx)

	if err := pageCtx.Navigate(p.rule.HomeURL); err != nil {
		p.captureAskSnap(page, &in, "error", "navigate failed: "+err.Error())
		return AskResult{}, WrapErr(ErrPlatformDown, err)
	}
	_ = pageCtx.WaitLoad()

	// 恢复 Web Storage 后显式重新进入 HomeURL。首次导航可能因 SPA 尚未读到
	// token 而落到 /sign_in；Reload 当前页会永远留在登录页。目标 origin 限定的
	// document-start 注入让路由守卫在首段业务脚本执行前看到现有 Bundle。
	if _, err := restoreStorageAndNavigateTarget(pageCtx, p.rule.HomeURL, in.Account.Cookies); err != nil {
		p.captureAskSnap(page, &in, "error", "restore storage and renavigate failed")
		return AskResult{}, askStorageRestoreFailureError(err)
	}
	p.captureAskSnap(page, &in, "navigated", "")

	// captcha 检测
	if p.detectCaptcha(page) {
		p.captureAskSnap(page, &in, "error", "captcha detected on home")
		return AskResult{}, ErrCaptcha
	}

	// 先等一次输入区，让 prepare 动作只在主页已基本就绪后执行。PrepareSteps 中
	// 的“新对话”等动作可能重挂载 composer，因此 prepare 后必须重新定位并
	// 打新的唯一 marker；绝不能继续向已脱离 DOM 的旧 marker 输入。
	inputSels := rule.UnmarshalStringArray(p.rule.InputSelectors)
	inputSel, err := waitFirstSelector(askCtx, page, inputSels, 20*time.Second)

	// PrepareSteps:click_by_text / wait_ms / click / eval。即使首次 composer
	// 未出现也执行一次：某些页面必须先点“新对话”才创建编辑器。
	steps, _ := rule.UnmarshalPrepareSteps(p.rule.PrepareSteps)
	if err == nil || len(steps) > 0 {
		for i, step := range steps {
			if stepErr := p.runPrepareStep(askCtx, page, step); stepErr != nil {
				// prepare 失败不致命,记 warn 继续
				_ = i // 这里没有 logger,scheduler 在外层加日志
			}
		}
		if len(steps) > 0 {
			inputSel, err = waitFirstSelector(askCtx, page, inputSels, 20*time.Second)
		}
	}
	if err != nil {
		if p.detectCaptcha(page) {
			p.captureAskSnap(page, &in, "error", "captcha during input wait")
			return AskResult{}, ErrCaptcha
		}
		if evidence := p.explicitPreDispatchLoginEvidence(page); evidence != "" {
			p.captureAskSnap(page, &in, "error", "login required: "+evidence)
			return AskResult{}, ErrLoginRequired
		}
		p.captureAskSnap(page, &in, "error", "input not found in 20s: "+err.Error())
		return AskResult{}, WrapErr(ErrPlatformDown, fmt.Errorf("输入框未在 20s 内出现: %w", err))
	}
	if evidence := p.explicitPreDispatchLoginEvidence(page); evidence != "" {
		p.captureAskSnap(page, &in, "error", "login required before input: "+evidence)
		return AskResult{}, ErrLoginRequired
	}
	p.captureAskSnap(page, &in, "input_ready", "matched_selector="+inputSel)

	// 输入问题
	if err := HumanType(page, inputSel, in.Question); err != nil {
		return AskResult{}, WrapErr(ErrUnknown, err)
	}
	time.Sleep(400 * time.Millisecond)
	if evidence := p.explicitPreDispatchLoginEvidence(page); evidence != "" {
		p.captureAskSnap(page, &in, "error", "login required before dispatch: "+evidence)
		return AskResult{}, ErrLoginRequired
	}

	// 发送采用 single-submit latch：派发前只读选择一个可用按钮；有按钮只 click 一次，
	// 无按钮只 Enter 一次。派发开始后即使结果不明确也绝不追加后备动作。
	sendSels := rule.UnmarshalStringArray(p.rule.SendSelectors)
	// 先解出 done：inputClears 仅影响派发前明确失败后的快速收口；所有平台实际派发都只做一次。
	done, _ := rule.UnmarshalDone(p.rule.DoneDetection)
	inputClears := inputClearsForDone(done)
	lateLoginEvidence := ""
	sendNote, sendErr := trySendWithFallback(page, inputSel, sendSels, in.Question, done.SendStrategy, func() error {
		if evidence := p.explicitPreDispatchLoginEvidence(page); evidence != "" {
			lateLoginEvidence = evidence
			return ErrLoginRequired
		}
		return nil
	})
	if sendErr != nil {
		if errors.Is(sendErr, ErrLoginRequired) {
			p.captureAskSnap(page, &in, "error", "login required immediately before actual send: "+lateLoginEvidence)
			return AskResult{}, ErrLoginRequired
		}
		return AskResult{}, sendErr
	}
	p.captureAskSnap(page, &in, "sent", sendNote)
	// "ok via ..."=已确认发送;"sent_unconfirmed ..."/"FAILED ..."=未确认,靠最终文本兜底(见下方 667)。
	sendUnconfirmed := !strings.HasPrefix(sendNote, "ok")

	// 派发未确认分两类处理(按 DoneDetection.Mode):
	//   - 带 doneJS 的清空型平台:FAILED 立即收口为 ErrUnknown，绝不重试派发。
	//   - content_stable 平台(文心/Kimi:发送成功但自定义 contenteditable 不清空 → isInputCleared 误报):
	//     宽容,继续等流式,用"最终是否真有回复"终判(见下方 sendUnconfirmed + text 为空才判失败)。
	// 只对 FAILED 且清空型平台(inputClears)立即失败;sent_unconfirmed(已派发但未
	// 确认清空)一律继续等流式,绝不在此早退。
	if strings.HasPrefix(sendNote, "FAILED_INPUT_MISMATCH") ||
		strings.HasPrefix(sendNote, "FAILED_COMPOSER_NOT_ACTIONABLE") ||
		(strings.HasPrefix(sendNote, "FAILED") && inputClears) {
		return AskResult{}, WrapErr(ErrUnknown, fmt.Errorf("发送失败:%s", sendNote))
	}
	respSels := rule.UnmarshalStringArray(p.rule.ResponseSelectors)
	// 完成检测的「长度探针」选择器:优先用 done.StableSelectors(若配置),否则复用 ResponseSelectors。
	// Kimi 等平台据此把探针收窄到纯答案容器(.markdown),不让联网「搜索结果卡片」那行字混进长度统计 →
	// 根治 content_stable 在搜索期把静止的卡片误判成「答完」。正文抽取仍走完整 respSels(见下方 ExtractCleanText)。
	stableSels := respSels
	if len(done.StableSelectors) > 0 {
		stableSels = done.StableSelectors
	}
	opts := WaitStableOpts{
		Selectors: stableSels,
		Timeout:   timeout - time.Since(t0),
	}
	if done.StableForMs > 0 {
		opts.StableFor = time.Duration(done.StableForMs) * time.Millisecond
	}
	if done.IntervalMs > 0 {
		opts.Interval = time.Duration(done.IntervalMs) * time.Millisecond
	}
	if done.MinLength > 0 {
		opts.MinLength = done.MinLength
	}
	switch done.Mode {
	case "extra_js":
		// 仅靠 ExtraJS 探测;把内容稳定 disable 等同于不触发(MinLength 设极大)
		opts.ExtraStableJS = done.ExtraJS
		opts.MinLength = 999_999_999
	case "content_stable":
		// 仅靠内容稳定;不设 ExtraJS
	case "both", "":
		opts.ExtraStableJS = done.ExtraJS
	}
	// 生成门禁 + 绝对兜底(纯加性,零值禁用,两种 Mode 都 plumb):豆包(both,按钮签名反推 GeneratingJS)、
	// Kimi(content_stable)等配置后生效;未配置平台 generating 恒 false / 硬兜底禁用 → 行为与改造前逐字节一致。
	opts.GeneratingJS = done.GeneratingJS
	if done.HardStableForMs > 0 {
		opts.HardStableFor = time.Duration(done.HardStableForMs) * time.Millisecond
	}
	stable, length, err := WaitContentStable(askCtx, page, opts)
	if p.detectCaptcha(page) {
		p.captureAskSnap(page, &in, "error", "captcha during streaming")
		// 派发已开始，此时即使页面出现验证码也无法证明问题未被平台接收。
		// 折叠为 ErrUnknown 终态，防止 scheduler 按“发送前 captcha”同号重试造成重复提问。
		return AskResult{}, postDispatchError(ErrCaptcha)
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		p.captureAskSnap(page, &in, "error", "wait stable failed: "+err.Error())
		return AskResult{}, postDispatchError(err)
	}
	// streaming 节点:不管 WaitContentStable 是因稳定结束还是因超时退出,
	// 在取文本之前再抓一张 — 用户能看到 chromium 里"流式回复结束的样子"。
	streamNote := fmt.Sprintf("stable=%v length=%d", stable, length)
	if err != nil {
		streamNote += " timed_out"
	}
	p.captureAskSnap(page, &in, "streaming", streamNote)
	if !stable {
		// WaitContentStable 的超时返回可能为 ctx error，也可能是 stable=false + nil。
		// 两种情况都发生在派发之后，不允许换号/换代理重放整条 query。
		cause := err
		if cause == nil {
			cause = fmt.Errorf("等待回答完成超时(length=%d)", length)
		}
		return AskResult{}, postDispatchError(cause)
	}

	// 收尾阶段(取文本/截图/抓分享链接)统一挂一个独立超时 finishCtx,并【全程用其派生的 finishPage】:
	// 这些步骤原本用裸 page / 浏览器级调用(不带 askCtx),内部 page.Eval / 截图 / 分享点击一旦在 CDP 层卡死
	// 会【无限阻塞】、无视 askCtx 的 240s 超时,把整个测评任务拖死 —— 实测豆包长回复(含联网搜索、大 DOM)
	// 偶发卡在收尾 25min+。context.WithTimeout 是【绝对 deadline】:finishPage 的所有调用共享它,故整段收尾
	// 必在 90s 内结束(超时各调用立即返回),取文本/截图/分享落空、query 正常收尾而非永挂。挂外层 ctx 而非
	// 可能已被流式耗尽的 askCtx。(grantClipboard 的浏览器级调用是唯一残留,但那是秒回的浏览器命令,不会卡。)
	finishCtx, finishCancel := context.WithTimeout(ctx, 90*time.Second)
	defer finishCancel()
	finishPage := page.Context(finishCtx)

	// 生成态结算复核(仅配了 GeneratingJS 的平台才有意义):WaitContentStable 偶发在「门禁于中途停顿瞬时
	// 误开 → content_stable 路径抢先返回」后退出,而平台随后【又续写】。若直接抽取/分享会落在半成品上 ——
	// 这正是用户实证的 DeepSeek「取文本不全」、豆包「分享链接空(截图里却在续写)」的残留场景。这里在收尾动作
	// 前再用同一份 GeneratingJS 信号确认「已持续静默一小段时间」再继续,把收尾锚定到【最终内容】。
	// 纯加性:未配 GeneratingJS 的平台直接跳过(零行为变化);已答完时几乎立即返回;最坏在信号失真恒真时
	// 只多等 settleGenerationMaxWait(有界,不会无限阻塞)。用 finishPage/finishCtx,与其它收尾动作共享 90s 绝对预算。
	settleGeneration(finishCtx, finishPage, done.GeneratingJS, done.IntervalMs)

	shareCfg := rule.UnmarshalShare(p.rule.ShareConfig)

	// 截图:**无条件执行**(产品要求「截图与分享链接两者都要」)。
	// 旧逻辑 `if !shareCfg.Enabled` 让截图与分享二选一 —— 豆包等启用分享的平台因此永远没有截图。
	// 现在两者都做:截图**必须排在分享之前**,在「干净答复页」上截;随后的分享流程会 hover 出工具栏 /
	// 开分享浮层 / 全选高亮,会污染画面。captureTallElement 用 defer SetViewport(nil) 自恢复视口,
	// 不影响后续分享 hover。截图与分享共用 finishCtx 90s 绝对预算(豆包 tall_element 一般 <3s,余量充足)。
	// shotWritten 记录是否真写出文件,决定回传的 ScreenshotPath 是否非空(scheduler 据此落 screenshot_path,防破图)。
	shotWritten := false
	{
		shotBytes, serr := p.capture(finishPage)
		if serr != nil {
			shotBytes = nil
		}
		if len(shotBytes) > 0 && in.ScreenshotPath != "" {
			if dir := filepath.Dir(in.ScreenshotPath); dir != "" {
				_ = os.MkdirAll(dir, 0o755)
			}
			if werr := os.WriteFile(in.ScreenshotPath, shotBytes, 0o644); werr == nil {
				shotWritten = true
			}
			// else:截图是 best-effort 的诊断辅助产物,写盘失败(满盘/权限/路径竞争)绝不否决整条 Ask——
			// 此刻答案文本还没抽取,硬失败会丢弃一条本应成功的答复 + 触发退避重试/可能重复计费。
			// 与上方 capture 失败同语义:静默降级为无截图,screenshot_path 留空(scheduler 已能处理空路径防破图)。
		}
	}

	// 取文本(用 finishPage:带 60s 超时,防 cloneNode+innerText 在大 DOM 上卡死无限阻塞)
	text, _ := ExtractCleanText(finishPage, respSels)
	if strings.TrimSpace(text) == "" {
		text, _ = ReadLastText(finishPage, respSels)
	}
	text = PostProcessText(text)

	// 平台限流提示(短文本 + 限流短语,如 z_ai「当前模型使用人数较多」、kimi「Kimi有点累了」)不是真答案。
	// 此时问题已经派发，必须返回 ErrUnknown 终态，而非误当答案落库或退避重试。
	if IsRateLimitText(text) {
		p.captureAskSnap(finishPage, &in, "error", "rate limited: "+text)
		// 能读到平台限流回答说明本轮问题已经派发；不能再当作
		// “发送前 ErrRateLimit”退避重试，否则会向真实平台重复发问。
		return AskResult{}, postDispatchError(fmt.Errorf("平台限流: %s", text))
	}

	// 发送未确认(isInputCleared 误报 FAILED)且最终确实没拿到任何回复 → 判定为真发送失败。
	// 文心一言这类"发送成功但输入框不清空"的平台会走到这里且 text 非空,正常放行。
	if sendUnconfirmed && strings.TrimSpace(text) == "" {
		p.captureAskSnap(finishPage, &in, "error", "send unconfirmed + empty response: "+sendNote)
		return AskResult{}, WrapErr(ErrUnknown, fmt.Errorf("发送未确认且无回复: %s", sendNote))
	}

	// 抓分享链接(配置了 ShareConfig 的平台):答复已渲染完毕,分享按钮此刻可用。
	// 失败安全降级为空,不影响 query 成功落库。
	shareURL := ""
	if shareCfg.Enabled {
		// 用 finishCtx + finishPage:分享流程内部所有点击/读剪贴板都被同一 90s 绝对 deadline 兜住,
		// 不会因某步在 CDP 卡死而无限阻塞(旧版用裸 page+外层 ctx,卡在分享照样拖死整任务)。
		shareURL = p.createShareLink(finishCtx, finishPage, shareCfg)
		p.captureAskSnap(finishPage, &in, "share", "share_url="+shareURL)
	}

	mentioned, mentionRank := false, 0
	if len(in.BrandNames) > 0 {
		mentioned, mentionRank = AnalyzeBrandMention(text, in.BrandNames)
	}

	// done 节点:把最终 response 长度记到 note,方便快速判断"答复为空"这类失败
	doneNote := fmt.Sprintf("response_len=%d", len(text))
	if strings.TrimSpace(text) == "" {
		doneNote += " EMPTY"
	}
	p.captureAskSnap(finishPage, &in, "done", doneNote)

	shotEcho := ""
	if shotWritten {
		shotEcho = in.ScreenshotPath
	}
	// 联网搜索信源(供报告信源追溯):仅当规则配了 citation_selectors 才抓;未配=nil(no-op)。
	// 必须用 finishPage(共享 finishCtx 的 90s 绝对 deadline),绝不用裸 page —— 裸 page 的 CDP eval
	// 一旦在大 DOM/异常页卡死会无视超时无限阻塞、拖死整个测评任务(与同段 ExtractCleanText/createShareLink 一致)。
	var citations []Citation
	if sels := rule.UnmarshalStringArray(p.rule.CitationSelectors); len(sels) > 0 {
		citations = ExtractCitations(finishPage, sels)
	}
	return AskResult{
		ScreenshotPath: shotEcho,
		ShareURL:       shareURL,
		ResponseText:   text,
		DurationMs:     int(time.Since(t0).Milliseconds()),
		MentionedBrand: mentioned,
		MentionRank:    mentionRank,
		Citations:      citations,
	}, nil
}

// postDispatchError 是“单次发送”围栏：一旦开始点击/回车派发，任何后续
// captcha、限流、超时、CDP/网络错误都无法证明第三方未收到问题。统一归类
// ErrUnknown，让 scheduler 终止同号、换号和换代理重试。
func postDispatchError(cause error) error {
	if cause == nil {
		cause = errors.New("派发后结果不确定")
	}
	return WrapErr(ErrUnknown, cause)
}

// settleGenerationMaxWait 是生成态结算复核的【正常路径上界】:即便 GeneratingJS 写错恒真,正常情况下最多额外
// 轮询这么久就放行(与 WaitContentStable 的 HardStableFor 同思路,作用在收尾前的二次确认)。注意它是循环顶部的
// deadline,仅在每个 interval 检查点生效;真正的【绝对硬上界】由调用方传入的 finishCtx(90s)兜底——若某次
// page.Eval 在 CDP 层卡死,本函数会卡在 evalIIFE 内直到 finishCtx 取消,而非 15s。功能始终有界,绝不无限阻塞。
const settleGenerationMaxWait = 15 * time.Second

// settleGenerationQuietFor 是判定「真答完」所需的连续静默时长:GeneratingJS 连续报「非生成」满这么久才认定结算完成。
const settleGenerationQuietFor = 2500 * time.Millisecond

// settleGeneration 在收尾(抽取正文/截图/抓分享链接)之前,用平台的 GeneratingJS 信号再确认一次「生成确已停止」。
//
// 动机:WaitContentStable 的生成门禁是【尽力】的——真生成中途的长停顿里,GeneratingJS 可能瞬时返回 false
// (信号本身的边缘抖动),叠加内容恰好静止,content_stable 兜底就会抢先判完返回;而平台随后又续写。此刻若直接
// 抽取/分享,就会落在半成品上(DeepSeek 取文本不全、豆包分享空的残留根因)。本函数给一个【有界】的二次确认窗口:
// 轮询 GeneratingJS,要求它连续 settleGenerationQuietFor 都报「非生成」才放行;期间只要再探到「生成中」就重新计时。
//
// 安全性(纯加性):
//   - generatingJS 为空 → 直接返回,未配门禁的平台零行为变化。
//   - 已真答完 → quietStart 在首个「非生成」轮才置位,再过 quietFor(2.5s)放行;受轮询 interval 量化,
//     实际约 ceil(quietFor/interval)≈2 个 interval(deepseek≈3s / doubao≈3.6s),非「首轮即返回」。
//   - 信号失真恒真 → 正常路径最多等 settleGenerationMaxWait 即放行(WaitContentStable 已先靠 HardStableFor 确保内容到位),不空耗。
//   - ctx(收尾 finishCtx,90s 绝对 deadline)取消即返回,绝不拖死任务。
func settleGeneration(ctx context.Context, page *rod.Page, generatingJS string, intervalMs int) {
	if strings.TrimSpace(generatingJS) == "" {
		return
	}
	interval := time.Duration(intervalMs) * time.Millisecond
	if interval <= 0 {
		interval = 1200 * time.Millisecond
	}
	deadline := time.Now().Add(settleGenerationMaxWait)
	quietStart := time.Time{}
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return
		}
		generating := false
		if res, gerr := evalIIFE(page, generatingJS); gerr == nil && res != nil && res.Value.Bool() {
			generating = true
		}
		if generating {
			quietStart = time.Time{} // 又在生成 → 清零静默计时,继续等
		} else {
			if quietStart.IsZero() {
				quietStart = time.Now()
			}
			if time.Since(quietStart) >= settleGenerationQuietFor {
				return // 连续静默足够久 = 生成确已停止,放行收尾
			}
		}
		select {
		case <-time.After(interval):
		case <-ctx.Done():
			return
		}
	}
}

// ── 分享链接抓取 ─────────────────────────────────────────────────────────

// clipboardHookJS 拦截站点"复制链接"的剪贴板写入,把被复制的文本同步暂存到
// window.__geo_share_clip。豆包/元宝"复制链接"按钮的分享链接靠它抓回。
//
// 关键:writeText/write 钩子在调用真实(异步)剪贴板写入【之前】就把值存好,
// 因此即便 headless 下剪贴板写权限被拒,链接也已经被捕获 —— 不依赖 clipboard 权限。
//
// 不再拦 getSelection():"全选"勾的是会话复选框,但个别站点可能顺带选中正文,
// 把整段会话误存成"链接"。只取 writeText / clipboard.write(text/plain) /
// execCommand 时聚焦输入框的 value(隐藏 input 复制 URL 的经典写法)这三条干净来源。
const clipboardHookJS = `function(){
	try {
		if (window.__geo_share_hooked) return true;
		window.__geo_share_hooked = true;
		window.__geo_share_clip = '';
		var stash = function(t){ try { var s = String(t == null ? '' : t); if (s) window.__geo_share_clip = s; } catch(e){} };
		// navigator.clipboard.writeText —— 现代站点"复制链接"主路径,同步预捕获。
		try {
			if (navigator.clipboard && navigator.clipboard.writeText) {
				var ow = navigator.clipboard.writeText.bind(navigator.clipboard);
				navigator.clipboard.writeText = function(t){ stash(t); return ow(t); };
			}
		} catch(e){}
		// navigator.clipboard.write(ClipboardItem 形式)—— 取 text/plain 项异步回填。
		try {
			if (navigator.clipboard && navigator.clipboard.write) {
				var owr = navigator.clipboard.write.bind(navigator.clipboard);
				navigator.clipboard.write = function(items){
					try {
						(items || []).forEach(function(it){
							if (it && it.getType) {
								try { it.getType('text/plain').then(function(b){ if (b && b.text) b.text().then(stash); }); } catch(e){}
							}
						});
					} catch(e){}
					return owr(items);
				};
			}
		} catch(e){}
		// document.execCommand('copy') —— 仅取当前聚焦输入框 value(隐藏 input 复制 URL),
		// 不取 getSelection() 以免误捕获会话正文。
		try {
			var od = document.execCommand.bind(document);
			document.execCommand = function(cmd){
				try {
					if (('' + cmd).toLowerCase() === 'copy') {
						var a = document.activeElement;
						if (a && a.value != null) stash(a.value);
					}
				} catch(e){}
				return od.apply(document, arguments);
			};
		} catch(e){}
		return true;
	} catch(e){ return false; }
}`

// shareURLRe 通用 URL 提取:从抓到的文本里挑出第一个 http(s) 链接。
var shareURLRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

// createShareLink 在答复完成后,按平台 ShareConfig 自动创建对话分享链接并抓回 URL。
// 任何一步失败都返回 "",绝不影响主 Ask 流程(与 p.capture 容错语义一致)。
func (p *RuleProber) createShareLink(ctx context.Context, page *rod.Page, cfg rule.ShareConfig) string {
	// 给分享流程独立的预算(开弹窗 + 生成链接偶发较慢),挂在外层 ctx 上而非 askCtx,
	// 避免被"每次提问超时"挤占到只剩几毫秒。
	shareCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	sp := page.Context(shareCtx)

	// 焦点模拟 + 装剪贴板钩子(幂等,同步预捕获"复制链接"的 URL)+ 尽力授予 clipboard-read 权限。
	// 焦点模拟是关键:豆包"复制链接"在 hasFocus()===false 时直接不复制(见 EnableFocusEmulation)。
	EnableFocusEmulation(page)
	_, _ = evalIIFE(sp, clipboardHookJS)
	grantClipboard(page)

	waitMs := cfg.WaitMs
	if waitMs <= 0 {
		waitMs = 1500
	}

	// 整序列重试:点击序列(hover→分享图标→全选→复制/创建)偶发某步不中(浮层未渲染完/
	// 元素瞬时不可点),只重读链接救不回来,必须重跑整条序列。实测豆包首次偶发失败、重试即成。
	// 每次尝试前:关掉上次没走完的分享浮层(Esc)+ 清空剪贴板(避免读到上次旧链接串号)。
	const maxAttempts = 3
	for attempt := range maxAttempts {
		if shareCtx.Err() != nil {
			return ""
		}
		if attempt > 0 {
			dismissSharePopup(sp)
			time.Sleep(500 * time.Millisecond)
		}
		clearShareClipboard(sp)

		for _, step := range cfg.Steps {
			_ = RunPrepareStep(shareCtx, sp, step) // 单步失败不致命(有的步骤是兜底),继续往下
			if shareCtx.Err() != nil {
				return ""
			}
		}

		// 轮询读链接:点击后链接(弹窗 DOM 元素 / 剪贴板)可能晚几百 ms 才出现,固定 sleep
		// 容易读空。在本次尝试预算内每 300ms 试一次所有读取路径,任一命中即返回。
		deadline := time.Now().Add(time.Duration(waitMs)*time.Millisecond + 2500*time.Millisecond)
		for {
			if url := readShareURL(sp, cfg); url != "" {
				return url
			}
			if time.Now().After(deadline) || shareCtx.Err() != nil {
				break
			}
			select {
			case <-time.After(300 * time.Millisecond):
			case <-shareCtx.Done():
				return ""
			}
		}
	}
	return ""
}

// dismissSharePopup 关掉上次没走完的分享浮层 / 弹窗(Esc 键),让下一次重试从干净状态开始。
// 失败安全忽略。
func dismissSharePopup(page *rod.Page) {
	_, _ = evalIIFE(page, `(function(){ try {
		var ev = function(type){ return new KeyboardEvent(type, {key:'Escape', code:'Escape', keyCode:27, which:27, bubbles:true, cancelable:true}); };
		document.body.dispatchEvent(ev('keydown'));
		document.body.dispatchEvent(ev('keyup'));
	} catch(e){} return true; })()`)
}

// readShareURL 按优先级尝试所有读链接路径,任一命中即返回提取出的 URL:
//  1. LinkSelector 指定的弹窗元素(DeepSeek/千问 弹窗 footer 直接展示分享 URL)
//  2. 剪贴板(钩子同步暂存值 → navigator.clipboard.readText;豆包/元宝"复制链接"型)
//  3. 全 DOM 扫一个像分享链接的 URL(LinkSelector 漂移 / 弹窗结构改版时救场)
func readShareURL(page *rod.Page, cfg rule.ShareConfig) string {
	if cfg.LinkSelector != "" {
		if url := extractShareURL(readShareLinkFromDOM(page, cfg.LinkSelector), cfg.LinkRegex); url != "" {
			return url
		}
	}
	if url := extractShareURL(readShareLinkFromClipboard(page), cfg.LinkRegex); url != "" {
		return url
	}
	return scanShareURLInDOM(page, cfg.LinkRegex)
}

// grantClipboard 尽力给当前 origin 授予剪贴板读写权限,让 navigator.clipboard.readText()
// 在 headless 下可用(作为剪贴板钩子的兜底读取路径)。失败安全忽略 —— 主路径是钩子,
// 不依赖本权限。隔离上下文(生产 Ask)拿不到 origin/权限时退化为仅靠钩子。
func grantClipboard(page *rod.Page) {
	origin := ""
	if u := currentURL(page); u != "" {
		if pu, err := neturl.Parse(u); err == nil && pu.Scheme != "" && pu.Host != "" {
			origin = pu.Scheme + "://" + pu.Host
		}
	}
	if origin == "" {
		return
	}
	_ = proto.BrowserGrantPermissions{
		Origin: origin,
		// 必须显式带账号所在隔离上下文的 BrowserContextID:生产 Ask 跑在 Incognito 隔离上下文,
		// 不带时 CDP 把授权落到【默认上下文】,隔离页 readText 仍抛 NotAllowedError(本地 shotdbg
		// 用默认上下文恰好同上下文所以无感)。shotdbg 默认上下文该字段为空 → 行为不变,可安全统一带。
		BrowserContextID: page.Browser().BrowserContextID,
		Permissions: []proto.BrowserPermissionType{
			proto.BrowserPermissionTypeClipboardReadWrite,
			proto.BrowserPermissionTypeClipboardSanitizedWrite,
		},
	}.Call(page.Browser())
}

// scanShareURLInDOM 末路兜底:全 DOM(优先 input/textarea 的 value,再扫 body 文本)
// 找第一个像分享链接的 URL。优先用 cfg.LinkRegex;没配则用"含 /share/ 的 http(s) 链接"
// 这一保守模式,避免把会话正文里的任意外链误当成分享链接。
func scanShareURLInDOM(page *rod.Page, linkRegex string) string {
	pattern := strings.TrimSpace(linkRegex)
	if pattern == "" {
		pattern = `https?://[^\s"'<>]+/share/[^\s"'<>]+`
	}
	script := fmt.Sprintf(`(function(){
		try {
			var re = new RegExp(%s);
			var ins = document.querySelectorAll('input, textarea');
			for (var i = 0; i < ins.length; i++) {
				var v = ins[i].value || '';
				var m = v.match(re);
				if (m) return m[0];
			}
			var t = document.body ? (document.body.innerText || '') : '';
			var mm = t.match(re);
			return mm ? mm[0] : '';
		} catch(e){ return ''; }
	})()`, jsStringLiteral(pattern))
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return ""
	}
	return strings.TrimSpace(res.Value.Str())
}

// readShareLinkFromDOM 读取 selector 命中元素的分享 URL(.value / href / textContent)。
func readShareLinkFromDOM(page *rod.Page, selector string) string {
	script := fmt.Sprintf(`function(){
		try {
			var el = document.querySelector(%s);
			if (!el) return '';
			var v = '';
			if (el.value != null && el.value !== '') v = el.value;
			else if (el.getAttribute && el.getAttribute('href')) v = el.getAttribute('href');
			else v = el.textContent || el.innerText || '';
			return ('' + v).trim();
		} catch(e){ return ''; }
	}`, jsStringLiteral(selector))
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return ""
	}
	return strings.TrimSpace(res.Value.Str())
}

// clearShareClipboard 清空钩子暂存值 + OS 剪贴板,在跑分享点击序列【前】调用,
// 避免本次复制失败时 readShareLinkFromClipboard 读到上一条 query 的旧链接造成串号。
// 需先开启焦点模拟(writeText 才不被 "Document is not focused" 拒)。失败安全忽略。
func clearShareClipboard(page *rod.Page) {
	_, _ = evalIIFE(page, `(async function(){ try { window.__geo_share_clip = ''; } catch(e){} try { await navigator.clipboard.writeText(''); } catch(e){} return true; })()`)
}

// readShareLinkFromClipboard 读被复制到剪贴板的分享链接。
//
// 两条路径,优先级从高到低:
//  1. clipboardHookJS 同步暂存的 window.__geo_share_clip(最稳,不依赖剪贴板读权限)
//  2. navigator.clipboard.readText()(需 grantClipboard 授予的读权限;钩子没拦到时兜底)
//
// evalIIFE → page.Eval 默认 await promise,故 async readText 可直接拿到解析值。
func readShareLinkFromClipboard(page *rod.Page) string {
	if res, err := evalIIFE(page, `(function(){ try { return String(window.__geo_share_clip || ''); } catch(e){ return ''; } })()`); err == nil && res != nil {
		if v := strings.TrimSpace(res.Value.Str()); v != "" {
			return v
		}
	}
	// readText 用 Promise.race 套 2s 超时:无权限/焦点竞态下 readText 可能永不 settle,
	// 不兜底会一直 await 到 shareCtx 整体超时(45s)拖垮该 query。超时返回空,交给钩子/DOM 兜底。
	if res, err := evalIIFE(page, `(async function(){ try { var p=navigator.clipboard.readText(); var t=new Promise(function(r){setTimeout(function(){r('');},2000);}); return String((await Promise.race([p,t])) || ''); } catch(e){ return ''; } })()`); err == nil && res != nil {
		if v := strings.TrimSpace(res.Value.Str()); v != "" {
			return v
		}
	}
	return ""
}

// extractShareURL 从抓到的文本里提取 URL。优先 cfg.LinkRegex,否则通用 https?:// 提取。
func extractShareURL(raw, linkRegex string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if linkRegex != "" {
		if re, err := regexp.Compile(linkRegex); err == nil {
			if m := re.FindString(raw); m != "" {
				return m
			}
		}
	}
	// 文本本身就是干净裸 URL 时直接用;否则正则挑第一个链接。
	if (strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://")) &&
		!strings.ContainsAny(raw, " \t\n\r") {
		return raw
	}
	return shareURLRe.FindString(raw)
}

// jsStringLiteral 把 Go 字符串转成可安全嵌入 JS 的字符串字面量(含引号)。
// 用 json.Marshal:JSON 字符串恰好是合法 JS 字符串字面量,正确转义引号/反斜杠等。
func jsStringLiteral(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `""`
	}
	return string(b)
}

// ── PrepareStep 执行 ────────────────────────────────────────────────────

// 沿用旧 method 路径,内部转发到 free function,保持向后兼容。
func (p *RuleProber) runPrepareStep(ctx context.Context, page *rod.Page, step rule.PrepareStep) error {
	return RunPrepareStep(ctx, page, step)
}

// RunPrepareStep 执行一条 prepare 步骤。
//
// **export 出来给本地调试沙箱(geo_probe)用** — 它跑 LoginPrepareSteps 时也得用同一套
// click_by_text / click / hover / wait_ms / eval 实现,确保跟生产 worker 100% 一致。
//
// 不依赖 RuleProber 实例(原本是 method,实际没用 p.*),拉成 free function。
func RunPrepareStep(ctx context.Context, page *rod.Page, step rule.PrepareStep) error {
	switch step.Action {
	case "click_by_text":
		return clickByText(page, step.Texts, step.EnsureActive)
	case "click":
		// rod 的 page.Element 内部带 retry,会等到元素出现或 ctx 超时。
		// 豆包/DeepSeek 主页冷启动慢(React + stealth + viewport 串行起来要几秒),
		// 给 15s 让 React 把 login-btn-header 那种带哈希后缀的 class 渲染完。
		// 后面通常还跟 click_by_text 兜底,真挂了也不致命。
		el, err := page.Timeout(15 * time.Second).Element(step.Selector)
		if err != nil {
			return err
		}
		return el.Click("left", 1)
	case "hover":
		return hoverRevealToolbar(page, step.Selector)
	case "wait_ms":
		dur := step.Value
		if dur <= 0 {
			dur = 200
		}
		select {
		case <-time.After(time.Duration(dur) * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case "eval":
		// step.Script 来自 admin/seed,实际写法常是 `(function(){...})()` IIFE,
		// 走 evalIIFE 而不是裸 page.Eval,否则 IIFE 求值结果(bool/string)被 rod
		// 的 .apply wrapper 当成"非函数"抛错,prepare 阶段静默失败。
		_, err := evalIIFE(page, step.Script)
		return err
	default:
		return fmt.Errorf("未知 prepare action: %q", step.Action)
	}
}

// hoverRevealToolbar 真实 CDP 鼠标 hover 到 selector【末位】匹配元素(最新一条回复)上,
// 触发"hover 才挂载"的工具栏(豆包每条消息的分享/复制图标)。
//
// 为什么不用 rod 的 el.Hover():它把鼠标移到元素【中心】,而最新回复往往很高(scrollHeight
// 远超视口),中心落在视口外 → rod 报 "out of viewport" 且鼠标没真正移到消息上。
// 这里改为:先把元素底部滚进视口,用 JS 算一个【确定在视口内、靠元素底部】的点(工具栏正是
// 挂在消息底部),再用 CDP InputDispatchMouseEvent 把真鼠标移过去。两步移动(先到上方再到
// 目标)更贴近真人轨迹,稳定触发 hover-intent。
func hoverRevealToolbar(page *rod.Page, selector string) error {
	script := fmt.Sprintf(`(function(){
		try {
			var els = document.querySelectorAll(%s);
			if (!els.length) return '';
			var el = els[els.length-1];
			try { el.scrollIntoView({block:'end', inline:'nearest'}); } catch(e){}
			var r = el.getBoundingClientRect();
			var vw = window.innerWidth, vh = window.innerHeight;
			var x = Math.max(8, Math.min(vw - 8, r.left + Math.min(r.width / 2, 200)));
			// y 锚点:躲开底部【固定输入框/composer】。超长回答经 scrollIntoView(block:'end') 后 r.bottom≈vh,旧的
			// r.bottom-40 会落在 composer 上 → hover 打偏、消息工具栏不挂载 → 分享图标找不到 → 分享链接空(本次豆包
			// share_url 取空的根因之一)。优先【动态量真实 composer 顶部】算需躲开的下边距,量不到再退经验值 140px,
			// 避免硬编码在不同窗口高度/平台下失配。
			var composerGuard = 140;
			try {
				var comp = document.querySelector('textarea.semi-input-textarea, [data-testid="chat_input_input"], #flow-end-msg-send, [class*="composer"], form [contenteditable="true"]');
				if (comp) {
					var cr = comp.getBoundingClientRect();
					// composer 必在视口下半部:用其顶部到视口底的距离当下边距,+16 余量,夹在 [90,280] 防异常测量。
					if (cr && cr.height > 0 && cr.top > vh * 0.3 && cr.top < vh) {
						composerGuard = Math.max(90, Math.min(280, (vh - cr.top) + 16));
					}
				}
			} catch(e){}
			// 取「视口内躲开 composer 的点」与「消息底部上方一点」中更靠上者,再夹回消息可见范围内:
			// 超高消息落点上移到 composer 之上仍在消息体内,短消息行为与原来基本一致。
			var y = Math.min(r.bottom - 12, vh - composerGuard);
			y = Math.max(r.top + 8, y);            // 不高于消息顶部(始终落在消息体内)
			y = Math.max(8, Math.min(vh - 12, y)); // 夹回视口内
			return JSON.stringify({x: Math.round(x), y: Math.round(y)});
		} catch(e){ return ''; }
	})()`, jsStringLiteral(selector))
	res, err := evalIIFE(page, script)
	if err != nil {
		return err
	}
	if res == nil || strings.TrimSpace(res.Value.Str()) == "" {
		return fmt.Errorf("hover: 无法定位元素 %q(无匹配或不可见)", selector)
	}
	var pt struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if err := json.Unmarshal([]byte(res.Value.Str()), &pt); err != nil {
		return err
	}
	// 两步移动:先到目标上方 30px,稍停,再到目标点,触发 hover-intent。
	_ = proto.InputDispatchMouseEvent{
		Type: proto.InputDispatchMouseEventTypeMouseMoved, X: pt.X, Y: pt.Y - 30,
		Button: proto.InputMouseButtonNone,
	}.Call(page)
	time.Sleep(90 * time.Millisecond)
	return proto.InputDispatchMouseEvent{
		Type: proto.InputDispatchMouseEventTypeMouseMoved, X: pt.X, Y: pt.Y,
		Button: proto.InputMouseButtonNone,
	}.Call(page)
}

// ── 给本地调试沙箱(geo_probe)export 的 helper ────────────────────────────
//
// 让 cmd/probe 跑跟生产 worker 完全等价的判定逻辑,避免"沙箱里 work 但生产不 work"。

// EvalLoginCheck 求值登录态 DSL,跟生产 worker 用同一套实现。
func EvalLoginCheck(page *rod.Page, cfg rule.LoginCheckConfig) bool {
	return evalLoginCheck(page, cfg)
}

// CaptureQR 抓二维码,跟生产 worker 用同一套实现。
//
// 返回 data: URL 完整串(SVG)或纯 base64(PNG/JPEG)。
func CaptureQR(page *rod.Page, selectors []string, cfg rule.QRCaptureConfig) string {
	return captureQRWithCfg(page, selectors, cfg)
}

// DescribeLoginCheck 把当前每条 rule 命中情况列成字符串数组,给沙箱实时打印。
func DescribeLoginCheck(page *rod.Page, r *rule.Rule, cfg rule.LoginCheckConfig, jsExpr string, sels []string) []string {
	return describeLoginCheckStatus(page, r, cfg, jsExpr, sels)
}

// CurrentURL 走 CDP RuntimeEvaluate 读 location.href,SPA pushState 后实时准确。
func CurrentURL(page *rod.Page) string {
	return currentURL(page)
}

// CollectCookies 收集当前 page 全量 cookies,用于沙箱"登录成功后导出 cookie"。
func CollectCookies(page *rod.Page) (platform.CookieBundle, error) {
	return collectCookies(page)
}

// clickByText 按 innerText 查找按钮;ensureActive 时若已激活则跳过点击。
func clickByText(page *rod.Page, texts []string, ensureActive bool) error {
	textsJSON := jsonArrayLiteral(texts)
	// 对齐 sale/client doubao-login.ts#clickLoginButton:
	//   - 把"span"/"div"也纳入候选(豆包"登录"按钮 DOM 是 span,不是 button)
	//   - 跳过结构复杂容器(children.length > 4),避免点中外层 wrapper
	//   - 必须 getBoundingClientRect 宽高 > 0,避免点中 display:none/visibility:hidden 残骸
	//   - 优先精确文本相等;模糊匹配限制在"目标文本+不超过 6 个字符"内,避免"账号登录"误命中"登录"
	//
	// rod 的 page.Eval 会把传入的 JS 包成 `function(){ return (USER).apply(this, args) }`,
	// 所以 USER 必须求值成函数。这里写成裸 `function(){...}` 而不是 IIFE `(function(){...})()`,
	// 否则 rod 拿到的是 IIFE 返回值(bool),`.apply` 会报 "is not a function"。
	script := fmt.Sprintf(`function(){
		try {
			%s
			function findClickableByText(textList) {
				var nodes = document.querySelectorAll('button, div[role="button"], span[role="button"], a, label, span, div');
				var norm = function(s){ return (s||'').replace(/\s+/g,'').trim(); };
				var targets = textList.map(norm);
				var pickId = function(el){ if(!el.id) el.id = '__geo_' + Math.random().toString(36).slice(2,8); return '#' + el.id; };
				var clickableSelf = function(el){
					try {
						if (el.tagName === 'BUTTON' || el.tagName === 'A') return true;
						if (el.getAttribute && el.getAttribute('role') === 'button') return true;
						if (getComputedStyle(el).cursor === 'pointer') return true;
					} catch(e){}
					return false;
				};
				var fallback = null;
				for (var i=0;i<nodes.length;i++) {
					var n = nodes[i];
					if (n.children && n.children.length > 4) continue;
					var t = norm(n.innerText || n.textContent);
					if (!t) continue;
					if (!geoEffectivelyActionable(n, 1, 1)) continue;
					var hit = false;
					for (var j=0;j<targets.length;j++) {
						if (t === targets[j] || (t.indexOf(targets[j]) >= 0 && t.length < targets[j].length + 6)) { hit = true; break; }
					}
					if (!hit) continue;
					// 优先点"真正可点击"的元素或其最近可点击祖先(button/[role=button]/a/cursor:pointer)。
					// 纯文本容器(豆包分享 footer 里 cursor:auto 的"复制链接"标签 DIV,点了无效)只作兜底。
					var clk = n.closest('button,[role="button"],a') || (clickableSelf(n) ? n : null);
					if (clk) {
						if (geoEffectivelyActionable(clk, 1, 1)) return pickId(clk);
					}
					if (!fallback) fallback = n;
				}
				return fallback ? pickId(fallback) : null;
			}
			var sel = findClickableByText(%s);
			if (!sel) return false;
			var el = document.querySelector(sel);
			if (!el) return false;
			if (%t) {
				if (el.getAttribute('aria-pressed') === 'true') return true;
				if (el.getAttribute('aria-checked') === 'true') return true;
				var inp = (el.tagName === 'INPUT') ? el : (el.querySelector && el.querySelector('input[type="checkbox"], input[type="radio"]'));
				if (inp && inp.checked) return true;
				if (el.querySelector && el.querySelector('[aria-checked="true"]')) return true;
				// className 兜底:子串匹配"激活/勾选"状态类。原来含裸 'on',会误命中 butt(on)/comm(on)/
				// ic(on) 等任意带 on 的 class → 把【未激活】的 toggle(深度思考/联网搜索)误判已激活、跳过点击
				// → 测评维度静默漂移。故仅去掉裸 'on'(它太短、误伤面大);保留 active/selected/primary/checked
				// 子串(较长、极少作无关词子串,且能正确命中各平台"全选"勾选态如 ds-checkbox--active/t-is-checked/
				// selected-icon/checkboxChecked)。结构化信号(aria-checked/input.checked,上方)优先,这里仅兜底。
				var cls = (el.className || '') + ' ' + (el.parentElement ? (el.parentElement.className||'') : '');
				if (/active|selected|primary|checked/i.test(cls)) return true;
			}
			try { el.scrollIntoView({block:'center', inline:'center'}); } catch(e){}
			var br = el.getBoundingClientRect();
			var opts = { bubbles:true, cancelable:true, view:window, button:0, clientX: br.left + br.width/2, clientY: br.top + br.height/2 };
			// pointer 事件序列:元宝"复制链接"等用 onPointerDown 实现,只发 mouse/click 不触发。
			// 先 pointer 后 mouse 再 click,覆盖 React onPointerDown / onMouseDown / onClick 各种监听。
			var popts = {}; for (var k in opts) popts[k] = opts[k];
			popts.pointerId = 1; popts.pointerType = 'mouse'; popts.isPrimary = true;
			try { el.dispatchEvent(new PointerEvent('pointerover', popts)); } catch(e){}
			try { el.dispatchEvent(new PointerEvent('pointerdown', popts)); } catch(e){}
			el.dispatchEvent(new MouseEvent('mousedown', opts));
			try { el.dispatchEvent(new PointerEvent('pointerup', popts)); } catch(e){}
			el.dispatchEvent(new MouseEvent('mouseup', opts));
			// Native click is the single click event for this prepare action. Do not
			// also dispatch MouseEvent('click'): toggles would flip twice.
			try { el.click(); } catch(e){}
			return true;
		} catch(e) { return false; }
	}`, effectiveVisibleJS, textsJSON, ensureActive)
	_, err := page.Eval(script)
	return err
}

// ── Captcha 检测 ────────────────────────────────────────────────────────

func (p *RuleProber) detectCaptcha(page *rod.Page) bool {
	cc, err := rule.UnmarshalCaptcha(p.rule.CaptchaConfig)
	if err != nil {
		return false
	}
	if len(cc.Selectors) == 0 && len(cc.Keywords) == 0 {
		return false
	}
	for _, sel := range cc.Selectors {
		// 平台常把 captcha 容器预挂载在隐藏 DOM 中；只有当前可见证据才能
		// 进入 captcha_pending，避免登录完成后被不存在的验证码永久卡住。
		if hasVisibleSelector(page, []string{sel}, 1, 1) {
			return true
		}
	}
	if len(cc.Keywords) > 0 {
		keywordsJSON := jsonArrayLiteral(cc.Keywords)
		// body.innerText still contains opacity:0, off-screen and overflow-clipped
		// pre-mounted captcha copy. Aggregate only text nodes whose own rendering
		// parent passes the same effective-visibility boundary used by selectors.
		script := fmt.Sprintf(`(function(){
			try {
				%s
				if (!document.body) return false;
				var targets = %s;
				var text = '', walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
				for (var n = walker.nextNode(); n && text.length < 5000; n = walker.nextNode()) {
					var parent = n.parentElement;
					if (!parent || /^(script|style|noscript)$/i.test(parent.tagName || '')) continue;
					if (!geoEffectiveVisible(parent, 1, 1, false)) continue;
					var range = document.createRange(), rects;
					try {
						range.selectNodeContents(n);
						rects = range.getClientRects();
					} catch (_) { continue; }
					var rangeVisible = false;
					for (var ri = 0; ri < rects.length; ri++) {
						if (geoRectEffectivelyVisible(parent, rects[ri], 1, 1, false)) {
							rangeVisible = true;
							break;
						}
					}
					if (!rangeVisible) continue;
					text += String(n.nodeValue || '').replace(/\s+/g, ' ');
				}
				text = text.slice(0, 5000);
				for (var i = 0; i < targets.length; i++) {
					if (targets[i] && text.indexOf(targets[i]) >= 0) return true;
				}
				return false;
			} catch(e) { return false; }
		})()`, effectiveVisibleJS, keywordsJSON)
		res, evalErr := evalIIFE(page, script)
		if evalErr == nil && res != nil && res.Value.Bool() {
			return true
		}
	}
	return false
}

// ── 截图分发 ─────────────────────────────────────────────────────────────

// CaptureForDebug 暴露 capture 给 cmd/shotdbg 调试工具:在有头浏览器里手动登录/对话后,
// 按需触发与生产【完全一致】的截图链路,定位/验证各平台回复截图问题。仅调试用,不影响生产路径。
func (p *RuleProber) CaptureForDebug(page *rod.Page) ([]byte, error) {
	return p.capture(page)
}

// ShareForDebug 暴露 createShareLink 给 cmd/shotdbg:有头浏览器里手动发完一条消息、答复
// 渲染完毕后,跑【与生产完全一致】的分享链接抓取链路,返回抓到的 URL(空=未抓到)。仅调试用。
func (p *RuleProber) ShareForDebug(ctx context.Context, page *rod.Page) (string, error) {
	cfg := rule.UnmarshalShare(p.rule.ShareConfig)
	if !cfg.Enabled {
		return "", fmt.Errorf("平台 %q 的 share_config 未启用", p.rule.PlatformCode)
	}
	return p.createShareLink(ctx, page, cfg), nil
}

// RunPrepareStepsForDebug 跑本规则的 PrepareSteps(含前置的"新建对话"步)给 cmd/shotdbg
// 验证:发问前是否成功开了一个全新会话。返回命中的步骤数,失败步骤不致命(与 Ask 一致)。
func (p *RuleProber) RunPrepareStepsForDebug(ctx context.Context, page *rod.Page) (int, error) {
	steps, err := rule.UnmarshalPrepareSteps(p.rule.PrepareSteps)
	if err != nil {
		return 0, err
	}
	for _, step := range steps {
		_ = p.runPrepareStep(ctx, page, step)
	}
	return len(steps), nil
}

// DebugSend 在已登录 page 上输入并发送一个问题(走生产同款 single-submit latch),
// 给 cmd/shotdbg 用:免手动打字,直接验证"发送 → 等回复 → 分享"链路。返回发送 note。
func (p *RuleProber) DebugSend(ctx context.Context, page *rod.Page, question string) (string, error) {
	inputSels := rule.UnmarshalStringArray(p.rule.InputSelectors)
	inputSel, err := waitFirstSelector(ctx, page, inputSels, 15*time.Second)
	if err != nil {
		return "", fmt.Errorf("输入框未出现: %w", err)
	}
	if err := HumanType(page, inputSel, question); err != nil {
		return "", fmt.Errorf("输入失败: %w", err)
	}
	time.Sleep(400 * time.Millisecond)
	sendSels := rule.UnmarshalStringArray(p.rule.SendSelectors)
	done, _ := rule.UnmarshalDone(p.rule.DoneDetection)
	return trySendWithFallback(page, inputSel, sendSels, question, done.SendStrategy, func() error {
		if p.explicitPreDispatchLoginEvidence(page) != "" {
			return ErrLoginRequired
		}
		return nil
	})
}

func (p *RuleProber) capture(page *rod.Page) ([]byte, error) {
	sc, err := rule.UnmarshalScreenshot(p.rule.ScreenshotConfig)
	if err != nil {
		return nil, err
	}
	switch sc.Mode {
	case "element":
		if sc.Selector == "" {
			return ScreenshotFullPage(page)
		}
		return ScreenshotElement(page, sc.Selector)
	case "tall_element":
		return captureTallElement(page, sc)
	case "long_expand":
		return captureLongExpand(page, sc)
	case "fullpage", "":
		return ScreenshotFullPage(page)
	default:
		return ScreenshotFullPage(page)
	}
}

// captureTallElement 针对「回复在内层 h-full 滚动容器、页面本身不滚」的平台(千问/元宝):
// 把 CDP viewport 撑高到容器全文高度 → height:100% 的滚动容器自然长到容纳全部内容 →
// 元素级截到 CropSelector 指定的右侧内容容器(天然排除左侧 sidebar)。
//
// 与豆包路径(captureLongExpand 两阶段 setViewport + flatten)区别:千问/元宝回复完整在 DOM
// (非虚拟列表 unmount),容器 scrollHeight 即真实高度,单遍「测量 → 撑高 → 截元素」即可,
// 不需 flatten/print,也不动 height(动 height 会把 flex h-full 容器压成 0)。实测验证有效。
func captureTallElement(page *rod.Page, sc rule.ScreenshotConfig) ([]byte, error) {
	sel := strings.TrimSpace(sc.CropSelector)
	if sel == "" {
		return ScreenshotFullPage(page) // 没配容器选择器,兜底整页
	}

	// 可选:注入 expand CSS(放开 overflow 等;撑高通常已够,留作个别平台兜底)
	if sc.ExpandCSS != "" {
		_, _ = evalIIFE(page, fmt.Sprintf(`(function(){try{var s=document.createElement('style');s.id='__geo_tall_expand__';s.textContent=%q;document.head.appendChild(s);return true;}catch(e){return false;}})()`, sc.ExpandCSS))
		defer func() {
			_, _ = evalIIFE(page, `(function(){var s=document.getElementById('__geo_tall_expand__');if(s&&s.parentNode)s.parentNode.removeChild(s);})()`)
		}()
	}

	// 先滚到底触发懒加载
	_, _ = evalIIFE(page, fmt.Sprintf(`(function(){try{var el=document.querySelector(%q);if(el)el.scrollTop=el.scrollHeight;}catch(e){}})()`, sel))
	time.Sleep(400 * time.Millisecond)

	// 量容器全文高度 + 当前视宽(scrollHeight + 顶部偏移 + 余量)
	w, h := 1280, 2000
	if res, err := evalIIFE(page, fmt.Sprintf(`(function(){var el=document.querySelector(%q);var iw=window.innerWidth||1280;if(!el)return iw*100000;var r=el.getBoundingClientRect();var top=r.top>0?r.top:0;var hh=Math.ceil(el.scrollHeight+top+240);return iw*100000+hh;})()`, sel)); err == nil && res != nil {
		// 编码成 iw*100000+hh 一次取回宽高,省一次 eval
		v := res.Value.Int()
		if v > 0 {
			w = v / 100000
			h = v % 100000
		}
	}
	if w < 320 {
		w = 1280
	}
	if h < 800 {
		h = 800
	}
	if h > 20000 {
		h = 20000 // 防御:超长对话上限,避免 headless 渲染 OOM(截断比崩溃好)
	}

	// 撑高 viewport → h-full 容器长到容纳全文;截完用 SetViewport(nil) 清除 override。
	// 必须用 rod 的 page.SetViewport(rod 会同步布局 viewport),不能直接 proto.*.Call —
	// 后者只改 device metrics 不改布局 viewport,会让 ScreenshotElement 截超出区时撞 2s 超时。
	_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: w, Height: h, DeviceScaleFactor: 1})
	defer func() { _ = page.SetViewport(nil) }()
	time.Sleep(900 * time.Millisecond) // 等重排 + 懒加载图片渲染

	// 再滚一次到底再回顶,确保撑高后的内容都渲染过
	_, _ = evalIIFE(page, fmt.Sprintf(`(function(){try{var el=document.querySelector(%q);if(el){el.scrollTop=el.scrollHeight;}}catch(e){}})()`, sel))
	time.Sleep(300 * time.Millisecond)
	_, _ = evalIIFE(page, fmt.Sprintf(`(function(){try{var el=document.querySelector(%q);if(el){el.scrollTop=0;}}catch(e){}})()`, sel))
	time.Sleep(200 * time.Millisecond)

	// 用 computeCropClip + captureViewport(CDP 直接裁当前已撑高的 viewport,不等元素稳定)。
	// 不用 ScreenshotElement:它内含 2s 稳定等待,虚拟列表(豆包)撑高后持续重排永不稳定 → 超时。
	// captureViewport(beyondViewport=false)截已撑高的 viewport 并裁到容器矩形,
	// 天然排除左侧 sidebar + 顶部 header,千问/豆包通用。
	clip := computeCropClip(page, sel)
	return captureViewport(page, clip)
}

// doubaoMainScrollerSelector 豆包专用主区锚定标记。
//
// 当 ScreenshotConfig.CropSelector 等于这个常量时,captureLongExpand 会先跑
// anchorDoubaoMainScroller(找最新消息节点上溯到 overflow:auto 容器并打标),
// 然后再跑 flattenSPALayout(runtime 扁平所有 absolute/transform/spacer)。
// 这是 sale/client doubao.ts:789 captureDoubaoLong v3 方案的 server 端等价物。
//
// 用约定式 selector 而非新增 ScreenshotConfig 字段,减少 DB schema / DSL 变更面;
// DeepSeek 等其它平台用普通 selector 名(.ds-scroll-area 之类)走老路径。
const doubaoMainScrollerSelector = "[data-geo-main-scroller]"

// captureLongExpand 注入 expandCSS + 多次滚屏 + (可选 print media)+ fullpage / clip 截图。
//
// 适合虚拟列表型平台(豆包/DeepSeek)。流程:
//  1. 可选:Emulation.setEmulatedMedia('print') — DeepSeek 的 ds-virtual-list--printable
//     在 @media print 下展开虚拟列表把所有消息渲染出来,不切 print 永远只截可视区。
//  2. 注入 expandCSS(让 absolute 定位的虚拟 row 走自然流)
//  3. (豆包专用) anchorDoubaoMainScroller + flattenSPALayout:
//     CropSelector == "[data-geo-main-scroller]" 时,先找最新消息节点上溯打标,
//     再 runtime 扫描扁平所有 absolute/transform/spacer。这是抗豆包 SPA 改版的
//     最稳路径(sale/client 已验证过)。
//  4. 多次滚动各 scroll 容器到底,触发虚拟列表 mount 全部 row
//  5. 可选:量 CropSelector rect — 豆包用来排除左侧 sidebar
//  6. CDP captureScreenshot { captureBeyondViewport, clip? } 出长图
//  7. finally 恢复 emulated media + 移除注入 CSS / data-* 标
//
// 全部失败兜底 ScreenshotFullPage,确保至少有图。
func captureLongExpand(page *rod.Page, sc rule.ScreenshotConfig) ([]byte, error) {
	// 1. emulate print media — DeepSeek 必须,豆包不需要(配 sc.EmulatePrint=false)
	// composite literal 在 if 短声明里必须括号包,否则 Go 解析器把 { 当 if body 起点。
	mediaEmulated := false
	if sc.EmulatePrint {
		req := proto.EmulationSetEmulatedMedia{Media: "print"}
		if err := req.Call(page); err == nil {
			mediaEmulated = true
		}
	}
	defer func() {
		if mediaEmulated {
			restore := proto.EmulationSetEmulatedMedia{Media: ""}
			_ = restore.Call(page)
		}
	}()

	// 2. 注入 expand CSS
	if sc.ExpandCSS != "" {
		_, _ = evalIIFE(page, fmt.Sprintf(`(function(){
			try {
				var s = document.createElement('style');
				s.id = '__geo_metric_expand__';
				s.textContent = %q;
				document.head.appendChild(s);
				return true;
			} catch(e) { return false; }
		})()`, sc.ExpandCSS))
	}
	defer func() {
		_, _ = evalIIFE(page, `(function(){
			var s = document.getElementById('__geo_metric_expand__');
			if (s && s.parentNode) s.parentNode.removeChild(s);
			document.querySelectorAll('[data-geo-main-scroller]').forEach(function(el){
				el.removeAttribute('data-geo-main-scroller');
			});
			document.querySelectorAll('[data-geo-flat]').forEach(function(el){
				el.style.position = '';
				el.style.top = ''; el.style.left = '';
				el.style.right = ''; el.style.bottom = '';
				el.style.transform = '';
				el.style.contain = '';
				el.style.overflow = '';
				el.style.maxHeight = '';
				el.style.minHeight = '';
				el.style.height = '';
				el.removeAttribute('data-geo-flat');
			});
		})()`)
	}()

	// 3. 豆包专用:锚定主区 + 扁平 SPA 布局
	useMainScrollerAnchor := sc.CropSelector == doubaoMainScrollerSelector
	if useMainScrollerAnchor {
		anchorDoubaoMainScroller(page)
		flattenSPALayout(page)
	}

	// 4. 滚动展开虚拟列表
	scrollRepeats := sc.ScrollRepeats
	if scrollRepeats <= 0 {
		scrollRepeats = 4
	}
	for range scrollRepeats {
		_, _ = evalIIFE(page, `(function(){
			try {
				var main = document.querySelector('[data-geo-main-scroller]');
				if (main) { main.scrollTop = main.scrollHeight; }
				document.querySelectorAll('*').forEach(function(el){
					var cs = window.getComputedStyle(el);
					if (cs.overflow === 'auto' || cs.overflow === 'scroll' ||
					    cs.overflowY === 'auto' || cs.overflowY === 'scroll') {
						el.scrollTop = el.scrollHeight;
					}
				});
				window.scrollTo(0, document.documentElement.scrollHeight);
			} catch(e) {}
		})()`)
		time.Sleep(400 * time.Millisecond)
	}
	// 滚动到底后重做一次扁平 — 虚拟列表 mount 出新 row 后,新增的 absolute 容器
	// 同样需要归零,否则截图时它们还浮在原位置。
	if useMainScrollerAnchor {
		flattenSPALayout(page)
	}
	_, _ = evalIIFE(page, `(function(){ window.scrollTo(0, 0); })()`)
	// 给 layout + 图片加载一点时间;比之前 400ms 拉长,DeepSeek printable 模式重排
	// 一次大概 700ms 才稳定下来。
	time.Sleep(900 * time.Millisecond)

	// 4.5 豆包专用:撑大 viewport 触发虚拟列表把所有 row mount 出来。
	//
	// 从 sale/client doubao.ts:captureDoubaoLong v3 setContentSize 步骤"翻译"到
	// server 端 headless。背景:
	//   - 豆包用 IntersectionObserver 驱动虚拟列表,row 只有进入物理 viewport 才会 mount
	//   - 单靠 scrollTop + flattenSPALayout 只能让 visible 范围内的 row 实例化,
	//     scrollHeight 之外的 message 节点是空容器,clip 截出来就是大片空白
	//   - sale/client v1 试 setDeviceMetricsOverride 失败的根因:当时没 flatten 配合;
	//     v3 改 setContentSize + 强制 CSS flatten 才稳。yxj_geo 已经在做 flatten,
	//     只差"撑 viewport"。
	//
	// 两阶段是因为"鸡生蛋":第一遍测量时虚拟 row 还没 mount,msgBottom 偏小,撑出来
	// 还是不够。第一遍先按 8000 上限撑到底强制 mount,第二遍再按真实 msgBottom 收回
	// 到精确高度(避免截图整张都是空白的下半截)。
	//
	// 任一步失败回退到不撑 viewport 路径,至少不影响 deepseek 等其它平台。
	const viewportMaxH = 8000
	if useMainScrollerAnchor {
		_, vw, vh := measureMainContentSize(page)
		if vw > 0 && vh > 0 {
			// defer 提前注册,无论中途哪一步出错都能恢复原始 viewport,避免污染下个 query
			defer func(w, h int) {
				_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
					Width: w, Height: h, DeviceScaleFactor: 1, Mobile: false,
				})
			}(vw, vh)

			// 阶段 1: 一次性撑到上限,让 IntersectionObserver 把所有 row mount 出来
			if err := page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
				Width: vw, Height: viewportMaxH, DeviceScaleFactor: 1, Mobile: false,
			}); err == nil {
				time.Sleep(900 * time.Millisecond)
				flattenSPALayout(page) // mount 后新 row 的 absolute/transform 归零
				_, _ = evalIIFE(page, `(function(){ window.scrollTo(0, 0); })()`)
				time.Sleep(300 * time.Millisecond)

				// 阶段 2: 此时所有 message 应已 mount,重测真实 contentH 收紧 viewport,
				// 让截图正好覆盖到最后一条消息底部,不留大片空白
				if ch, vw2, _ := measureMainContentSize(page); ch > 0 && vw2 > 0 {
					if ch > viewportMaxH {
						ch = viewportMaxH
					}
					if ch < vh {
						ch = vh
					}
					_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{
						Width: vw2, Height: ch, DeviceScaleFactor: 1, Mobile: false,
					})
					time.Sleep(500 * time.Millisecond)
					flattenSPALayout(page)
					_, _ = evalIIFE(page, `(function(){ window.scrollTo(0, 0); })()`)
					time.Sleep(200 * time.Millisecond)
				}
			}
		}
	}

	// 5. 计算 clip rect — 仅在 CropSelector 配置且能量到合理 rect 时使用
	clip := computeCropClip(page, sc.CropSelector)

	// 6. CDP captureScreenshot
	//
	// 豆包专用路径走 captureViewport(captureBeyondViewport=false):
	//   - 上面已经 setDeviceMetricsOverride 把 viewport 撑到包含所有 row 的高度
	//   - captureBeyondViewport=true 会让 chromium 在一个"虚拟大画布"上重新 layout 再
	//     截图;豆包的 v_list_row 是 absolute 定位,虚拟画布上重 layout 后子元素
	//     飞出常规流,父容器变成空高度,截出来就是窄白条 / 大片空白
	//   - sale/client browser-controller.ts:32 把这个 case 称为"viewportOnly",直接走
	//     wc.capturePage 截当前 viewport。CDP 等价 = captureBeyondViewport=false
	//
	// DeepSeek 等其它平台保持原路径(它们没有大量 absolute row,virtual 画布 layout 仍正常)
	if useMainScrollerAnchor {
		return captureViewport(page, clip)
	}
	return captureScreenshotWithClip(page, clip)
}

// measureMainContentSize 量主区真实内容高度(用于撑 viewport 触发虚拟列表 mount)。
//
// 优先策略:遍历主区所有 message 节点取 max(getBoundingClientRect().bottom) + scrollY + 120。
// 这是 CSS 展开后的真实绘制 bottom,不会被 spacer 残余高度污染。找不到 message 节点时
// 退到 main scroller 的 scrollHeight。
//
// 同时返回当前 viewport 宽高,调用方撑 viewport 时复用 width、defer 时恢复 height。
//
// 任何一步失败返回 (0, 0, 0),调用方按"不撑 viewport"路径走。
func measureMainContentSize(page *rod.Page) (contentH, viewportW, viewportH int) {
	res, err := evalIIFE(page, `(function(){
		try {
			var ch = 0;
			var msgList = document.querySelectorAll(
				'[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]'
			);
			var msgBottom = 0;
			for (var i = 0; i < msgList.length; i++) {
				var r = msgList[i].getBoundingClientRect();
				if (r.bottom > msgBottom) msgBottom = r.bottom;
			}
			if (msgBottom > 0) {
				ch = Math.round(msgBottom + window.scrollY + 120);
			}
			if (ch === 0) {
				var main = document.querySelector('[data-geo-main-scroller]');
				if (main) ch = main.scrollHeight || 0;
			}
			return JSON.stringify({
				ch: ch,
				vw: document.documentElement.clientWidth || window.innerWidth || 0,
				vh: window.innerHeight || 0
			});
		} catch(e) { return ''; }
	})()`)
	if err != nil || res == nil {
		return 0, 0, 0
	}
	raw := res.Value.Str()
	if raw == "" {
		return 0, 0, 0
	}
	var m struct {
		Ch int `json:"ch"`
		Vw int `json:"vw"`
		Vh int `json:"vh"`
	}
	if json.Unmarshal([]byte(raw), &m) != nil {
		return 0, 0, 0
	}
	return m.Ch, m.Vw, m.Vh
}

// anchorDoubaoMainScroller 找最新消息节点上溯到第一个 overflow:auto/scroll 的祖先,
// 打 data-geo-main-scroller="1" 标记。后续 CSS 注入 / 高度测量 / clip 都只看这一个。
//
// 为什么不直接用 selector 比如 "main" / "[class*='conversation']" :
//   - 豆包 SPA 改版后 class 名经常哈希化,稳定标签只有 message 节点上的
//     data-target-id="message-box-target-id" 和 .md-box-root
//   - "main" 标签豆包不一定有,即使有也可能包整个 SPA 根(含 sidebar)
//   - 上溯到第一个 scrollable 容器 = 对话主区 scroller,sidebar 在它外面
//
// 找不到消息节点(全新对话还没发送)时返回 false,后续 flattenSPALayout / clip 都会
// 跳过主区锚定,回退到 fullpage,起码有图。
func anchorDoubaoMainScroller(page *rod.Page) bool {
	res, err := evalIIFE(page, `(function(){
		try {
			document.querySelectorAll('[data-geo-main-scroller]').forEach(function(el){
				el.removeAttribute('data-geo-main-scroller');
			});
			var msgList = document.querySelectorAll(
				'[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]'
			);
			var anchor = msgList.length ? msgList[msgList.length - 1] : null;
			if (!anchor) return false;
			var node = anchor.parentElement;
			while (node && node !== document.body) {
				var st = window.getComputedStyle(node);
				if (st.overflow === 'auto' || st.overflow === 'scroll' ||
				    st.overflowY === 'auto' || st.overflowY === 'scroll') {
					node.setAttribute('data-geo-main-scroller', '1');
					return true;
				}
				node = node.parentElement;
			}
			return false;
		} catch(e) { return false; }
	})()`)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Bool()
}

// flattenSPALayout runtime 扫描 main scroller 内部所有节点,把 absolute/fixed 定位
// 或 transform 含 translate/matrix 的归零,把看起来是 spacer/holder(无文本但高度
// 很大)的高度归零。这是 sale/client doubao.ts:874 的等价实现。
//
// 关键 insight:豆包改版后虚拟列表 row 的 spacer 容器 class 名不固定(不是
// scroll_holder),固定 selector 命中不到。runtime 扫描所有后代节点按"计算样式
// + 启发式"判定,无视 class 名变化都能命中。
//
// 副作用:给改了样式的节点打 data-geo-flat 标,captureLongExpand 的 defer 里统一
// 还原 style。
func flattenSPALayout(page *rod.Page) {
	_, _ = evalIIFE(page, `(function(){
		try {
			var main = document.querySelector('[data-geo-main-scroller]');
			if (!main) return false;
			// 已知"消息容器"的判定:这些节点本身或其祖先链上有 message 节点,
			// 它们的高度/位置必须保留,不能被 spacer 启发式归零。
			var msgAncestors = new Set();
			var msgNodes = main.querySelectorAll(
				'[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]'
			);
			for (var mi = 0; mi < msgNodes.length; mi++) {
				var p = msgNodes[mi];
				while (p && p !== main) {
					msgAncestors.add(p);
					p = p.parentElement;
				}
			}
			var nodes = main.querySelectorAll('*');
			for (var i = 0; i < nodes.length; i++) {
				var el = nodes[i];
				var cs = window.getComputedStyle(el);
				var changed = false;
				if (cs.position === 'absolute' || cs.position === 'fixed') {
					el.style.position = 'static';
					el.style.top = 'auto'; el.style.left = 'auto';
					el.style.right = 'auto'; el.style.bottom = 'auto';
					changed = true;
				}
				if (cs.transform && cs.transform !== 'none') {
					el.style.transform = 'none';
					changed = true;
				}
				if (cs.contain && cs.contain !== 'none') {
					el.style.contain = 'none';
					changed = true;
				}
				if (cs.overflow === 'auto' || cs.overflow === 'scroll' ||
				    cs.overflowY === 'auto' || cs.overflowY === 'scroll') {
					el.style.overflow = 'visible';
					el.style.maxHeight = 'none';
					changed = true;
				}
				// spacer/holder 启发式:无文本但高度很大的容器归零。
				// 排除主区自身 + 消息节点的祖先链 — 不然容易把 message wrapper 也压扁,
				// 导致截图整片空白(用户反馈"豆包截图只有外壳没有对话"的常见根因)。
				if (el !== main && !msgAncestors.has(el) &&
				    el.children.length <= 2 && el.scrollHeight >= 800 &&
				    (el.textContent || '').trim().length < 20) {
					el.style.height = 'auto';
					el.style.minHeight = '0';
					el.style.maxHeight = 'none';
					changed = true;
				}
				if (changed) el.setAttribute('data-geo-flat', '1');
			}
			return true;
		} catch(e) { return false; }
	})()`)
}

// computeCropClip 量 CropSelector 在文档坐标系下的矩形,转成 CDP clip。
//
// rect 取 boundingClientRect + window.scrollX/Y,这样 captureBeyondViewport 拼接
// 长图时也能命中正确的内容位置。selector 找不到或量到的 rect 太小(< 100x100)
// 返回 nil,调用方按原始 fullpage 走。
//
// 豆包专用 selector [data-geo-main-scroller] 走更稳的高度测量:遍历主区内所有
// 消息节点取最大 rect.bottom + 120 留白,而不是 scrollHeight。flattenSPALayout
// 把 spacer 归零后理论上 scrollHeight 也准了,但消息节点 bottom 是"真实绘制
// 位置"的物理上限,对各种 flex/grid 外层撑开误差更鲁棒。
func computeCropClip(page *rod.Page, selector string) *proto.PageViewport {
	if selector == "" {
		return nil
	}
	isMainAnchor := selector == doubaoMainScrollerSelector
	var script string
	if isMainAnchor {
		script = fmt.Sprintf(`(function(){
			try {
				var el = document.querySelector(%q);
				if (!el) return null;
				try { el.scrollTop = 0; } catch(e){}
				var r = el.getBoundingClientRect();
				// 高度优先用主区内消息节点最大 bottom — 这是真实绘制位置,
				// 不会被外层 flex/grid 撑开高度污染。flattenSPALayout 已把
				// spacer 归零,scrollHeight 也算次优兜底。
				var msgList = el.querySelectorAll(
					'[data-target-id="message-box-target-id"], .md-box-root, [data-message-id]'
				);
				var msgBottom = 0;
				for (var i = 0; i < msgList.length; i++) {
					var mr = msgList[i].getBoundingClientRect();
					if (mr.bottom > msgBottom) msgBottom = mr.bottom;
				}
				var bestH = 0;
				if (msgBottom > 0) {
					bestH = Math.round(msgBottom - r.top + 120);
				}
				if (bestH < 100) bestH = Math.round(Math.max(r.height, el.scrollHeight || 0));
				return JSON.stringify({
					x: Math.max(0, Math.round(r.left + window.scrollX)),
					y: Math.max(0, Math.round(r.top + window.scrollY)),
					w: Math.max(0, Math.round(r.width)),
					h: Math.max(0, bestH)
				});
			} catch(e) { return null; }
		})()`, selector)
	} else {
		script = fmt.Sprintf(`(function(){
			try {
				var el = document.querySelector(%q);
				if (!el) return null;
				// 容器本身是 scroll 时滚到顶,rect.top 才准
				try { el.scrollTop = 0; } catch(e){}
				var r = el.getBoundingClientRect();
				// CSS 像素 + 文档滚动偏移 → 文档坐标
				return JSON.stringify({
					x: Math.max(0, Math.round(r.left + window.scrollX)),
					y: Math.max(0, Math.round(r.top + window.scrollY)),
					w: Math.max(0, Math.round(r.width)),
					h: Math.max(0, Math.round(Math.max(r.height, el.scrollHeight || 0)))
				});
			} catch(e) { return null; }
		})()`, selector)
	}
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return nil
	}
	raw := res.Value.Str()
	if raw == "" || raw == "null" {
		return nil
	}
	var rect struct {
		X int `json:"x"`
		Y int `json:"y"`
		W int `json:"w"`
		H int `json:"h"`
	}
	if jerr := json.Unmarshal([]byte(raw), &rect); jerr != nil {
		return nil
	}
	if rect.W < 100 || rect.H < 100 {
		return nil
	}
	// 上限 8000px:超长对话拉到几万 px 会让 CDP captureBeyondViewport OOM。
	// sale/client captureDoubaoLong 也用这个上限。
	if rect.H > 8000 {
		rect.H = 8000
	}
	return &proto.PageViewport{
		X:      float64(rect.X),
		Y:      float64(rect.Y),
		Width:  float64(rect.W),
		Height: float64(rect.H),
		Scale:  1,
	}
}

// captureViewport 只截当前 viewport(不开 captureBeyondViewport)。
//
// 适用场景:调用方已经把 page viewport 用 setDeviceMetricsOverride 撑到包含全部
// 内容的尺寸(豆包路径)。这种情况下 captureBeyondViewport=true 会让 chromium 用
// 一个虚拟大画布重新 layout 再截图,豆包等大量 absolute 定位的虚拟列表会因子
// 元素飞出常规流而被截成空白。直接截 viewport(不重 layout)反而最准。
//
// clip 非 nil 时只截该矩形(用于排掉 sidebar);截图失败回退到 ScreenshotFullPage。
func captureViewport(page *rod.Page, clip *proto.PageViewport) ([]byte, error) {
	req := proto.PageCaptureScreenshot{
		Format:                proto.PageCaptureScreenshotFormatPng,
		CaptureBeyondViewport: false,
		FromSurface:           true,
	}
	if clip != nil {
		req.Clip = clip
	}
	res, err := req.Call(page)
	if err != nil || res == nil || len(res.Data) == 0 {
		return ScreenshotFullPage(page)
	}
	return res.Data, nil
}

// captureScreenshotWithClip 用 CDP captureBeyondViewport + 可选 clip 截图。
//
// clip 非 nil 时:只截这个矩形(豆包排除 sidebar 走这条),
// clip 为 nil 时:走 rod 的 fullpage 路径。任一失败回退到 ScreenshotFullPage。
func captureScreenshotWithClip(page *rod.Page, clip *proto.PageViewport) ([]byte, error) {
	if clip == nil {
		return ScreenshotFullPage(page)
	}
	req := proto.PageCaptureScreenshot{
		Format:                proto.PageCaptureScreenshotFormatPng,
		CaptureBeyondViewport: true,
		FromSurface:           true,
		Clip:                  clip,
	}
	res, err := req.Call(page)
	if err != nil || res == nil || len(res.Data) == 0 {
		// clip 失败兜底走 fullpage,起码有图给用户看
		return ScreenshotFullPage(page)
	}
	return res.Data, nil
}

// ── 共用小工具(本文件 + login 用)──────────────────────────────────────

// captureQRWithCfg 按 QRCaptureConfig.Strategies 顺序尝试各策略,任一命中即返回。
//
// 设计目标:新平台来了**只需配 qr_capture JSON,不改 Go 代码**。
// 每个策略都被实现成"独立函数",在 Strategies 数组里出现就跑一次,顺序决定优先级。
//
// 返回值约定:
//   - canvas/img/svg → 完整 data: URL 或纯 base64,前端按 data: 前缀分流
//   - 失败 → "" (调用方 captureQRFromList 知道继续走下一策略 / 等下一轮)
//
// **不要再有 viewport fallback** — sale/client 同样的判断:找不到 QR 返回空,
// 让前端继续显示"二维码生成中",绝不展示整页截图当二维码骗用户。
func captureQRWithCfg(page *rod.Page, selectors []string, cfg rule.QRCaptureConfig) string {
	for _, strategy := range cfg.Strategies {
		switch strategy {
		case "selector":
			if b64 := captureBySelectors(page, selectors); b64 != "" {
				return b64
			}
		case "text_anchor":
			if b64 := captureByTextAnchor(page, cfg); b64 != "" {
				return b64
			}
		case "canvas":
			if b64 := captureByJS(page, jsCaptureCanvas(cfg)); b64 != "" {
				return b64
			}
		case "svg_circles":
			if b64 := captureByJS(page, jsCaptureSVG(cfg)); b64 != "" {
				return b64
			}
		case "img_base64":
			if b64 := captureByJS(page, jsCaptureImgDataURL(cfg)); b64 != "" {
				return b64
			}
		case "iframe_traverse":
			if b64 := captureFromIframes(page, selectors, cfg); b64 != "" {
				return b64
			}
		case "iframe_rect":
			if b64 := captureIframeRect(page); b64 != "" {
				return b64
			}
		}
	}
	return ""
}

// ── 单策略实现 ─────────────────────────────────────────────────────────

// captureBySelectors 走 QRCodeSelectors 列表,逐个尝试抓取。
//
// 对每个 selector 先试 trySelectorSVG:命中元素本身/直接子里是 svg 时,
// 序列化为 data:image/svg+xml 返回 — 比 bitmap 截图更清晰更小,豆包/Kimi
// 等用 SVG circle 拼接二维码的平台必走这条路。否则 fallback 到 rod
// ScreenshotElement 拿 PNG bitmap。
func captureBySelectors(page *rod.Page, selectors []string) string {
	for _, sel := range selectors {
		if b64 := trySelectorSVG(page, sel); b64 != "" {
			return b64
		}
		b, err := ScreenshotElement(page, sel)
		if err != nil || len(b) == 0 {
			continue
		}
		return ScreenshotToBase64(b)
	}
	return ""
}

// trySelectorSVG selector 命中 svg 元素(自己或第一级子)时,序列化为 data: URL。
//
// 为什么不走 ScreenshotElement:rod.Element.Screenshot 会拍当前 viewport 区域的
// bitmap,SVG 二维码经过位图化会变模糊 + 文件大几十倍。直接序列化保留矢量,前端
// <img src="data:image/svg+xml;base64,..."> 渲染就是原图。
func trySelectorSVG(page *rod.Page, selector string) string {
	selJSON, _ := json.Marshal(selector)
	script := fmt.Sprintf(`(function(){
		try {
			var el = document.querySelector(%q);
			if (!el) return '';
			var svg = (el.tagName && el.tagName.toLowerCase() === 'svg')
				? el
				: el.querySelector('svg');
			if (!svg) return '';
			var r = svg.getBoundingClientRect();
			if (r.width < 50 || r.height < 50) return '';
			var xml = new XMLSerializer().serializeToString(svg);
			if (xml.indexOf('xmlns=') < 0) {
				xml = xml.replace('<svg', '<svg xmlns="http://www.w3.org/2000/svg"');
			}
			return 'data:image/svg+xml;base64,' + btoa(unescape(encodeURIComponent(xml)));
		} catch(e) { return ''; }
	})()`, string(selJSON))
	return captureByJS(page, script)
}

// captureByTextAnchor 文本锚点策略:对应 sale/client doubao-login.ts#findDoubaoSvg。
//
// 算法:
//  1. 遍历页面所有 div(children ≤ 8,跳过结构太复杂的容器)
//  2. 取 innerText,trim 空白
//  3. 按 cfg.TextAnchors 求值:外层 OR,内层 AND(都得出现在该 div 文本里才算命中)
//  4. 命中 → 从该 div 往上溯 AncestorLookup 层,找含 svg/canvas 的祖先
//  5. svg 走 SVGMinCircles 阈值过滤,canvas 走 toDataURL
//
// 这是豆包 SVG 二维码定位的唯一可靠方式 — 页面同时存在抖音/豆包二维码时,
// 单纯按"正方形 + 80 circles"扫会命中错的那个。
func captureByTextAnchor(page *rod.Page, cfg rule.QRCaptureConfig) string {
	if len(cfg.TextAnchors) == 0 {
		return ""
	}
	anchorsJSON, _ := json.Marshal(cfg.TextAnchors)
	script := fmt.Sprintf(`(function(){
		try {
			function isSquare(r) {
				return r.width >= %d && r.width <= %d
					&& r.height >= %d && r.height <= %d
					&& Math.abs(r.width - r.height) < 14;
			}
			function serializeSvg(s) {
				var xml = new XMLSerializer().serializeToString(s);
				if (xml.indexOf('xmlns=') < 0) {
					xml = xml.replace('<svg', '<svg xmlns="http://www.w3.org/2000/svg"');
				}
				return 'data:image/svg+xml;base64,' + btoa(unescape(encodeURIComponent(xml)));
			}
			var anchors = %s;
			var minCircles = %d;
			var lookup = %d;
			var divs = document.querySelectorAll('div');
			for (var i = 0; i < divs.length; i++) {
				var d = divs[i];
				if (d.children && d.children.length > 8) continue;
				var t = (d.innerText || '').replace(/\s+/g,'').trim();
				if (!t) continue;
				// 求值 anchors:外层 OR(任一组命中即可),内层 AND(组内文本必须全在 t 里)
				var matched = false;
				for (var ai = 0; ai < anchors.length; ai++) {
					var grp = anchors[ai];
					var allIn = true;
					for (var aj = 0; aj < grp.length; aj++) {
						if (t.indexOf(grp[aj]) < 0) { allIn = false; break; }
					}
					if (allIn) { matched = true; break; }
				}
				if (!matched) continue;
				// 上溯找祖先 svg/canvas
				var p = d;
				for (var step = 0; step < lookup && p; step++) {
					var svg = p.querySelector('svg');
					if (svg) {
						var rs = svg.getBoundingClientRect();
						if (isSquare(rs) && (minCircles <= 0 || svg.querySelectorAll('circle').length >= minCircles)) {
							try { return serializeSvg(svg); } catch(e) {}
						}
					}
					var cv = p.querySelector('canvas');
					if (cv) {
						var rc = cv.getBoundingClientRect();
						if (isSquare(rc)) {
							try {
								var url = cv.toDataURL('image/png');
								if (url && url.length > 300) return url;
							} catch(e) {}
						}
					}
					p = p.parentElement;
				}
			}
			return '';
		} catch(e) { return ''; }
	})()`, cfg.SizeMin, cfg.SizeMax, cfg.SizeMin, cfg.SizeMax,
		string(anchorsJSON), cfg.SVGMinCircles, cfg.AncestorLookup)
	return captureByJS(page, script)
}

// jsCaptureCanvas 生成扫描"正方形 canvas → toDataURL"的 JS 片段。
func jsCaptureCanvas(cfg rule.QRCaptureConfig) string {
	return fmt.Sprintf(`(function(){
		try {
			function isSquare(r) {
				return r.width >= %d && r.width <= %d
					&& r.height >= %d && r.height <= %d
					&& Math.abs(r.width - r.height) < 14;
			}
			var canvases = document.querySelectorAll('canvas');
			for (var i = 0; i < canvases.length; i++) {
				var c = canvases[i];
				var r = c.getBoundingClientRect();
				if (!isSquare(r)) continue;
				try {
					var url = c.toDataURL('image/png');
					if (url && url.length > 300) return url;
				} catch(e) {}
			}
			return '';
		} catch(e) { return ''; }
	})()`, cfg.SizeMin, cfg.SizeMax, cfg.SizeMin, cfg.SizeMax)
}

// jsCaptureSVG 生成扫描"正方形 svg ≥ N circles"的 JS 片段。
// SVGMinCircles 为 0 时不限 circle 数(任意 svg 都接受,慎用 — 容易把 logo svg 误识别)。
func jsCaptureSVG(cfg rule.QRCaptureConfig) string {
	return fmt.Sprintf(`(function(){
		try {
			function isSquare(r) {
				return r.width >= %d && r.width <= %d
					&& r.height >= %d && r.height <= %d
					&& Math.abs(r.width - r.height) < 14;
			}
			var minCircles = %d;
			var svgs = document.querySelectorAll('svg');
			for (var i = 0; i < svgs.length; i++) {
				var s = svgs[i];
				var r = s.getBoundingClientRect();
				if (!isSquare(r)) continue;
				if (minCircles > 0 && s.querySelectorAll('circle').length < minCircles) continue;
				try {
					var xml = new XMLSerializer().serializeToString(s);
					if (xml.indexOf('xmlns=') < 0) {
						xml = xml.replace('<svg', '<svg xmlns="http://www.w3.org/2000/svg"');
					}
					return 'data:image/svg+xml;base64,' + btoa(unescape(encodeURIComponent(xml)));
				} catch(e) {}
			}
			return '';
		} catch(e) { return ''; }
	})()`, cfg.SizeMin, cfg.SizeMax, cfg.SizeMin, cfg.SizeMax, cfg.SVGMinCircles)
}

// jsCaptureImgDataURL 生成扫描"正方形 img.src=data:image/..."的 JS 片段。
func jsCaptureImgDataURL(cfg rule.QRCaptureConfig) string {
	return fmt.Sprintf(`(function(){
		try {
			function isSquare(r) {
				return r.width >= %d && r.width <= %d
					&& r.height >= %d && r.height <= %d
					&& Math.abs(r.width - r.height) < 14;
			}
			var imgs = document.querySelectorAll('img');
			for (var i = 0; i < imgs.length; i++) {
				var img = imgs[i];
				var r = img.getBoundingClientRect();
				if (!isSquare(r)) continue;
				if (img.src && img.src.indexOf('data:image') === 0) return img.src;
			}
			return '';
		} catch(e) { return ''; }
	})()`, cfg.SizeMin, cfg.SizeMax, cfg.SizeMin, cfg.SizeMax)
}

// evalIIFE 安全跑一段"IIFE 形式"的 JS,绕开 rod page.Eval 的 .apply 包装坑。
//
// 背景:rod 的 page.Eval(js) 会无条件把 js 包成
//
//	function() { return (JS).apply(this, arguments) }
//
// 再 .apply 调用。如果 caller 传的是 IIFE `(function(){...})()`, 那 `(JS)` 求值
// 结果是 IIFE 返回值(bool/string/...), 字符串/布尔没有 .apply 方法,V8 抛
// "is not a function"。 大量调用方写的是 `_, _ = page.Eval(...)` 或 `if err != nil
// return ""`, 错误被默默吞掉, 表面看是"功能没生效", 极其难查。
//
// 修法:检测到字面外层是 `(function(){...})()` / `(() => {...})()` 这种 IIFE,
// 剥成裸函数表达式 `function(){...}`, 让 rod 自己执行 .apply, 语义等价于原 IIFE
// 被调用一次。 非 IIFE(裸 function / 表达式) 原样转发,保持现有行为。
// cdpEvalStepTimeout 单次 CDP Eval 的绝对时间盒。所有 evalIIFE 都是轻量 DOM 探测(querySelector /
// innerText 长度 / 注入 style / 滚动等,clipboard 类自带 2s Promise.race),正常 <1s;8s 足够宽松。
// 给每次 eval 现派生一个带超时的 page,杜绝"单次 CDP 调用在流式/登录/大 DOM 阶段卡死、无视上层
// askCtx(240s)/expiresAt 把整个测评或登录 worker 无限挂起"(对齐收尾阶段 finishPage 的根治思路,
// 覆盖到更前置高频的 WaitContentStable 流式探测、detectCaptcha、login_check、prepare_steps)。
const cdpEvalStepTimeout = 8 * time.Second

func evalIIFE(page *rod.Page, script string) (*proto.RuntimeRemoteObject, error) {
	s := strings.TrimRight(strings.TrimSpace(script), " \t\n;")
	if strings.HasSuffix(s, ")()") {
		inner := strings.TrimSuffix(s, "()")
		if len(inner) >= 2 && inner[0] == '(' && inner[len(inner)-1] == ')' {
			candidate := inner[1 : len(inner)-1]
			cs := strings.TrimSpace(candidate)
			if strings.HasPrefix(cs, "function") ||
				strings.HasPrefix(cs, "async function") ||
				strings.HasPrefix(cs, "(") {
				s = candidate
			}
		}
	}
	// 现派生带超时的 page(rod Timeout 是一次性 deadline,故每次调用都新派生);与 page 既有的
	// 父 ctx/更紧 deadline 取先到者,不会放宽上层约束。
	return page.Timeout(cdpEvalStepTimeout).Eval(s)
}

// captureByJS 跑 JS 片段,解析返回的 data: URL 或纯 base64。
//
// 返回规则:
//   - data:image/svg+xml;base64,XXX → 原样保留(前端按 data: 前缀分流)
//   - data:image/png;base64,XXX     → 剥前缀变纯 base64,跟 ScreenshotToBase64 一致
//   - 其它 → ""
func captureByJS(page *rod.Page, script string) string {
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return ""
	}
	s := res.Value.Str()
	if !strings.HasPrefix(s, "data:image") {
		return ""
	}
	if strings.HasPrefix(s, "data:image/svg") {
		return s
	}
	if i := strings.Index(s, "base64,"); i >= 0 {
		return s[i+len("base64,"):]
	}
	return ""
}

// captureFromIframes 跨域 iframe 遍历策略(DeepSeek 微信扫码 iframe 专用)。
//
// 在每个 iframe 内部跑 canvas/svg/img 三种 JS 策略 + 走给定 selectors 截元素。
// rod 通过 CDP 注入 JS,不受 CORS 限制(浏览器内部视角)。
func captureFromIframes(page *rod.Page, selectors []string, cfg rule.QRCaptureConfig) string {
	iframes, err := page.Elements("iframe")
	if err != nil || len(iframes) == 0 {
		return ""
	}
	// iframe 内部常见微信扫码 img selector,合并到 selectors 前(用户配的优先)
	iframeImgSels := []string{
		`img.js_qrcode_img`,
		`img.web_qrcode_img`,
		`.qrcode img`,
		`.web_qrcode_img_wrp img`,
		`img[src*="qrcode"]`,
		`img[src*="connect/qrcode"]`,
	}
	for _, iframe := range iframes {
		frame, err := iframe.Frame()
		if err != nil || frame == nil {
			continue
		}
		// 用户配的 selectors 先试
		if b64 := captureBySelectors(frame, selectors); b64 != "" {
			return b64
		}
		if b64 := captureBySelectors(frame, iframeImgSels); b64 != "" {
			return b64
		}
		// canvas/svg/img 三种 JS 策略全在 iframe 内跑一遍
		if b64 := captureByJS(frame, jsCaptureCanvas(cfg)); b64 != "" {
			return b64
		}
		if b64 := captureByJS(frame, jsCaptureSVG(cfg)); b64 != "" {
			return b64
		}
		if b64 := captureByJS(frame, jsCaptureImgDataURL(cfg)); b64 != "" {
			return b64
		}
	}
	return ""
}

// captureIframeRect 把第一个**正方形 iframe** 当作二维码区域截下来。
//
// DeepSeek 主 frame 里的 iframe 元素自身是个矩形 box(虽然内容跨域看不到 DOM),
// 直接截 iframe 这个元素能拿到正确的视觉效果(里面渲染的二维码也在截图里)。
func captureIframeRect(page *rod.Page) string {
	iframes, err := page.Elements("iframe")
	if err != nil || len(iframes) == 0 {
		return ""
	}
	for _, iframe := range iframes {
		shape, err := iframe.Shape()
		if err != nil || shape == nil || len(shape.Quads) == 0 {
			continue
		}
		box := iframe.MustShape().Box()
		if box == nil {
			continue
		}
		w, h := box.Width, box.Height
		if w < 100 || h < 100 || w > 700 || h > 900 {
			continue
		}
		if b, err := iframe.Screenshot(proto.PageCaptureScreenshotFormatPng, 0); err == nil && len(b) > 0 {
			return ScreenshotToBase64(b)
		}
	}
	return ""
}

// tryClickQRLoginTab 部分平台默认进密码登录 tab,要先点"扫码登录"按钮。
//
// 容错:找不到按钮不抛错(可能本来就是扫码 tab),静默 return。
// 移植自 sale/client 的 clickQrTab 同名实现。
func tryClickQRLoginTab(page *rod.Page) {
	script := fmt.Sprintf(`(function(){
		try {
			%s
			function norm(s){ return (s||'').replace(/\s+/g,'').trim(); }
			var labels = ['扫码登录','扫码','QR登录','QR','微信扫码'];
			var nodes = document.querySelectorAll('button, div[role="button"], a, span, div, li');
			for (var i = 0; i < nodes.length; i++) {
				var n = nodes[i];
				if (n.children && n.children.length > 5) continue;
				var t = norm(n.innerText || n.textContent);
				if (!t || t.length > 10) continue;
				for (var j = 0; j < labels.length; j++) {
					if (t === labels[j] || t.indexOf(labels[j]) >= 0) {
						if (!geoEffectivelyActionable(n, 1, 1)) continue;
						try { n.click(); } catch(e) {}
						return true;
					}
				}
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS)
	_, _ = evalIIFE(page, script)
}

// hasAnySelector 任一 selector 命中即返回 true。
func hasAnySelector(page *rod.Page, selectors []string) bool {
	return hasVisibleSelector(page, selectors, 1, 1)
}

// isOnLoginPage 判定当前 URL 是否还停留在登录路径。
//
// **不依赖 LoginURL 的 path 推断**:豆包 LoginURL == HomeURL == "/chat",
// 用 path 包含会让"/chat 主页本身"被永远判为登录页 — 这是用户报告
// "豆包扫码后没自动判定为登录成功"的根因。只用 hardcoded 通用关键字。
//
// 通过 location.href 直接读 URL,**不用 rod.Page.Info()** — Info() 走
// CDP Target.getTargetInfo,SPA history.pushState 后可能不更新(DeepSeek
// 扫码成功后用 pushState 把 URL 从 /sign_in 改到 /,Info() 缓存的可能
// 还是旧值)。location.href 在 JS context 里读,跟用户看到的 URL 完全一致。
//
// loginURL 参数保留以兼容老调用方,实际不再使用。只解析 pathname；query
// 或 fragment 中的 redirect=/login 只是跳转参数，不能证明当前就在登录页。
func isOnLoginPage(page *rod.Page, _ string) bool {
	return isExplicitLoginURL(currentURL(page))
}

func isExplicitLoginURL(rawURL string) bool {
	u, err := neturl.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil {
		return false
	}
	for _, segment := range strings.Split(strings.ToLower(u.Path), "/") {
		segment = strings.TrimSuffix(segment, ".html")
		if segment == "login" || segment == "sign_in" || segment == "passport" {
			return true
		}
	}
	return false
}

// urlPathMatches applies a configured not_on_url rule to pathname only. When
// the rule supplies an absolute URL, its host must also match. Query/fragment
// values are deliberately ignored to avoid redirect parameters masquerading
// as the current login route.
func urlPathMatches(currentURL, configured string) bool {
	cur, err := neturl.Parse(strings.TrimSpace(currentURL))
	if err != nil || cur == nil {
		return false
	}
	want, err := neturl.Parse(strings.TrimSpace(configured))
	if err != nil || want == nil {
		return false
	}
	if want.Host != "" && !strings.EqualFold(cur.Hostname(), want.Hostname()) {
		return false
	}
	wantPath := strings.ToLower(strings.TrimSpace(want.Path))
	if wantPath == "" {
		return false
	}
	if !strings.HasPrefix(wantPath, "/") {
		wantPath = "/" + wantPath
	}
	wantPath = strings.TrimSuffix(wantPath, "/")
	curPath := strings.TrimSuffix(strings.ToLower(cur.Path), "/")
	return curPath == wantPath || strings.HasPrefix(curPath, wantPath+"/")
}

// describeLoginCheckStatus 给运维诊断用:把当前每条登录态判定 rule 的命中情况
// 一行行列出来。返回的字符串数组直接塞到 zap 日志里,扫码后没自动成功的话,
// 运维查 log 一眼能看出哪条 rule 卡住了。
//
// 输出示例(豆包扫码前):
//
//	["dsl/all_of[0]:no_text(登录,登入)=false (页面里仍有'登录'按钮)",
//	 "dsl/all_of[1]:has_visible(textarea)=true"]
//
// (豆包扫码后):
//
//	["dsl/all_of[0]:no_text(登录,登入)=true",
//	 "dsl/all_of[1]:has_visible(textarea)=true"]
func describeLoginCheckStatus(page *rod.Page, r *rule.Rule, cfg rule.LoginCheckConfig, jsExpr string, sels []string) []string {
	out := make([]string, 0, 4)
	switch {
	case !cfg.IsEmpty():
		for i, lr := range cfg.AllOf {
			out = append(out, fmt.Sprintf("dsl/all_of[%d]:%s=%v", i, describeRule(lr), evalLoginRule(page, lr)))
		}
		for i, lr := range cfg.AnyOf {
			out = append(out, fmt.Sprintf("dsl/any_of[%d]:%s=%v", i, describeRule(lr), evalLoginRule(page, lr)))
		}
		if cfg.JS != "" {
			out = append(out, "dsl/js=(see eval result)")
		}
	case jsExpr != "":
		var v bool
		if res, err := evalIIFE(page, jsExpr); err == nil && res != nil {
			v = res.Value.Bool()
		}
		out = append(out, fmt.Sprintf("legacy_js=%v", v))
	default:
		out = append(out,
			fmt.Sprintf("legacy/has_selector=%v", hasAnySelector(page, sels)),
			fmt.Sprintf("legacy/is_on_login_page=%v", isOnLoginPage(page, r.LoginURL)))
	}
	return out
}

// describeRule 把一条 LoginCheckRule 序列化成短文字 — 给日志看的。
func describeRule(r rule.LoginCheckRule) string {
	switch r.Kind {
	case "no_text":
		return fmt.Sprintf("no_text(%s)", strings.Join(r.Texts, ","))
	case "has_text":
		return fmt.Sprintf("has_text(%s)", strings.Join(r.Texts, ","))
	case "has_nav_text":
		return fmt.Sprintf("has_nav_text(%s)", strings.Join(r.Texts, ","))
	case "has_visible":
		return fmt.Sprintf("has_visible(%s)", strings.Join(r.Selectors, ","))
	case "not_on_url":
		return fmt.Sprintf("not_on_url(%s)", r.URLPrefix)
	default:
		return r.Kind
	}
}

// currentURL 拿当前 page 真实 URL。
//
// 关键诊断:之前 page.Eval(`location.href`) 在豆包/DeepSeek 上稳定返回空串。
// 原因:rod.Eval 内部把 string 包成 `function() { return <expr> }` 再走
// Runtime.callFunctionOn,某些 chromium build 上 callFunctionOn 在 about:blank
// → real page 过渡帧里 result.value 不返回(虽然 location.href 同步可用)。
//
// 解决:直接走 CDP Runtime.evaluate(纯 expression 模式,不包函数),拿到的
// 就是 location.href 实时值。如果失败再 fallback 到 page.Info()(rod 的目标
// 信息缓存,SPA pushState 后可能滞后但至少非空)。
func currentURL(page *rod.Page) string {
	res, err := proto.RuntimeEvaluate{
		Expression:    "location.href",
		ReturnByValue: true,
	}.Call(page)
	if err == nil && res != nil && res.Result != nil {
		if u := res.Result.Value.Str(); u != "" {
			return u
		}
	}
	// fallback:rod 的 Target 缓存,SPA 跳转后可能落后但聊胜于无
	if info, err := page.Info(); err == nil && info != nil {
		return info.URL
	}
	return ""
}

// sanitizeDebugURL removes query and fragment before a URL crosses into logs,
// login debug callbacks or persisted DebugURL fields. OAuth callbacks commonly
// carry code/state/token values there; operational URL checks continue using
// currentURL directly and therefore retain their full routing semantics.
func sanitizeDebugURL(raw string) string {
	u, err := neturl.Parse(strings.TrimSpace(raw))
	if err != nil || u == nil {
		return ""
	}
	path := u.EscapedPath()
	if u.Host != "" {
		return u.Scheme + "://" + u.Host + path
	}
	if u.Scheme == "" {
		return path
	}
	if u.Opaque != "" {
		return u.Scheme + ":" + strings.SplitN(u.Opaque, "?", 2)[0]
	}
	return u.Scheme + ":" + path
}

// evalLoginCheck 按 LoginCheckConfig DSL 求值是否已登录。
//
// 求值顺序:
//  1. AllOf 非空 → 全部 rule 必须为 true(AND 语义)
//  2. AnyOf 非空 → 至少一条必须为 true(OR 语义)
//     两组同时存在时为 AllOf 全真 AND AnyOf 至少一真。
//  3. JS 非空    → 执行 JS,期望返回 bool
//  4. 全空      → 返回 false(调用方应该用 IsEmpty 提前判,这里防御性兜底)
//
// 每条 LoginCheckRule 的 Kind 在 evalLoginRule 里实现;支持五种枚举,
// 加新平台时如果还需要新 Kind,加一个 case 即可,不需要写整段 JS。
func evalLoginCheck(page *rod.Page, cfg rule.LoginCheckConfig) bool {
	if len(cfg.AllOf) > 0 || len(cfg.AnyOf) > 0 {
		for _, r := range cfg.AllOf {
			if !evalLoginRule(page, r) {
				return false
			}
		}
		if len(cfg.AnyOf) == 0 {
			return true
		}
		for _, r := range cfg.AnyOf {
			if evalLoginRule(page, r) {
				return true
			}
		}
		return false
	}
	if cfg.JS != "" {
		if res, err := evalIIFE(page, cfg.JS); err == nil && res != nil {
			return res.Value.Bool()
		}
	}
	return false
}

// evalLoginRule 求值单条规则。
//
// 关键设计(对齐 sale/client doubao-login.ts#checkLoggedIn):
//   - no_text **默认强制 equal 严格相等**。模糊匹配会让"扫码登录""立即登录""登录后..."
//     等长串文本全部命中"登录"两个字,豆包登录态永远判不为成功。
//   - has_text 默认也是 equal;允许通过 Match="contains" 显式开启模糊匹配。
//
// 候选 selector 列表收窄到 `button, a, div[role="button"], span` —— sale/client
// 验证过的最小可点击元素集,避免 div / li / label 把页面里包含"登录"两字的容器
// (banner/卡片/段落)误识别为登录按钮。
func evalLoginRule(page *rod.Page, r rule.LoginCheckRule) bool {
	switch r.Kind {
	case "no_text":
		// no_text 是“明确未登录”负证据，只接受可操作登录控件。
		// 历史消息/正文里的普通 span 即使文本恰好等于“登录”也不能冻结账号。
		return !hasVisibleActionText(page, r.Texts, "equal", r.MinWidth, r.MinHeight)
	case "has_text":
		mode := r.Match
		if mode == "" {
			mode = "equal"
		}
		return hasVisibleText(page, r.Texts, mode, r.MinWidth, r.MinHeight)
	case "has_nav_text":
		return hasNavText(page, r.Texts, r.MinWidth, r.MinHeight)
	case "has_visible":
		return hasVisibleSelector(page, r.Selectors, r.MinWidth, r.MinHeight)
	case "not_on_url":
		// 用 location.href 不用 page.Info() — Info() 对 SPA pushState 滞后,
		// DeepSeek 扫码后 URL 从 /sign_in 改到 / 是 pushState,Info() 缓存旧值
		// 会让"已登录"永远判不出来。
		cur := currentURL(page)
		if cur == "" {
			return true // 取不到 URL 不能武断标 false,放过
		}
		return !urlPathMatches(cur, r.URLPrefix)
	default:
		return false
	}
}

// hasVisibleText 页面里是否有"可见"节点的归一化文本满足匹配条件。
//
// mode:
//   - "equal":严格相等(归一化后)。这是 sale/client doubao-login.ts 用的默认,
//     no_text 必须用此模式,否则"扫码登录""立即登录"会全部误命中"登录"。
//   - "contains":包含 + 长度差 < 6(t.length < target.length + 6)。仅给
//     has_text 配 Match="contains" 时用,适用于"个人中心(用户名)"这类正向命中。
//
// 候选限定 `button, a, div[role="button"], span` —— sale/client 同名函数验证过的
// "最窄可点击元素集",避免 div / li 等容器把长段落误判成按钮。
func hasVisibleText(page *rod.Page, texts []string, mode string, minW, minH int) bool {
	return hasVisibleTextInNodes(page, texts, mode, minW, minH, `button, a, [role="button"], span`, false)
}

// hasNavText is used only by Yuanbao's positive login evidence. Its top-left
// navigation boundary avoids accepting the same text in chat history or answers.
func hasNavText(page *rod.Page, texts []string, minW, minH int) bool {
	if page == nil || len(texts) == 0 {
		return false
	}
	if minW <= 0 {
		minW = 1
	}
	if minH <= 0 {
		minH = 1
	}
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var targets=%s.map(function(s){return (s||'').replace(/\s+/g,'').trim();});
			var walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);
			while (walker.nextNode()) {
				var node=walker.currentNode, value=(node.nodeValue||'').replace(/\s+/g,'').trim();
				if (value!=='未登录' && value!=='登录' && value!=='登入') continue;
				var el=node.parentElement;
				if (!el || el.closest('[role="dialog"],[aria-modal="true"],[data-message-id],[class*="history"],[class*="recent"],[class*="message"]')) continue;
				var range=document.createRange(); range.selectNodeContents(node);
				var r=range.getBoundingClientRect();
				var inChrome=(r.top<innerHeight*0.25 || r.bottom>innerHeight*0.8) &&
					(r.left<innerWidth*0.33 || r.right>innerWidth*0.67);
				if (!inChrome || !geoRectEffectivelyVisible(el,r,1,1,false)) continue;
				var hit=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);
				if (hit && (hit===el || el.contains(hit) || hit.contains(el))) return false;
			}
			walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);
			while (walker.nextNode()) {
				var node=walker.currentNode, value=(node.nodeValue||'').replace(/\s+/g,'').trim();
				if (targets.indexOf(value)<0) continue;
				var el=node.parentElement;
				if (!el || el.closest('[role="dialog"],[aria-modal="true"],[data-message-id],[class*="history"],[class*="recent"],[class*="message"]')) continue;
				var range=document.createRange(); range.selectNodeContents(node);
				var r=range.getBoundingClientRect();
				if (r.left<0 || r.top<0 || r.left>=Math.min(420,innerWidth*0.4) ||
					r.top>=Math.min(260,innerHeight*0.3)) continue;
				if (!geoRectEffectivelyVisible(el,r,%d,%d,false)) continue;
				var hit=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);
				if (hit && (hit===el || el.contains(hit) || hit.contains(el))) return true;
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, jsonArrayLiteral(texts), minW, minH)
	res, err := evalIIFE(page, script)
	return err == nil && res != nil && res.Value.Bool()
}

// hasVisibleActionText is deliberately narrower than hasVisibleText. It is
// used by no_text rules whose failure is treated as explicit account expiry;
// only actionable login controls are strong enough evidence for that state.
func hasVisibleActionText(page *rod.Page, texts []string, mode string, minW, minH int) bool {
	return hasVisibleTextInNodes(page, texts, mode, minW, minH, `button, a, [role="button"]`, true)
}

func hasVisibleTextInNodes(page *rod.Page, texts []string, mode string, minW, minH int, nodeSelector string, requireActionable bool) bool {
	if len(texts) == 0 {
		return false
	}
	if minW <= 0 {
		minW = 1
	}
	if minH <= 0 {
		minH = 1
	}
	textsJSON := jsonArrayLiteral(texts)
	// mode 编译进 JS 时直接走 boolean,避免运行时还要解析字符串
	allowContains := mode == "contains"
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var minW = %d, minH = %d;
			var allowContains = %v;
			var requireActionable = %v;
			var targets = %s.map(function(s){ return (s||'').replace(/\s+/g,'').trim(); });
			var nodes = document.querySelectorAll(%q);
			for (var i = 0; i < nodes.length; i++) {
				var n = nodes[i];
				if (n.children && n.children.length > 4) continue;
				var t = (n.innerText || n.textContent || '').replace(/\s+/g,'').trim();
				if (!t) continue;
				for (var j = 0; j < targets.length; j++) {
					if (!targets[j]) continue;
					var hit = (t === targets[j]) ||
						(allowContains && t.indexOf(targets[j]) >= 0 && t.length < targets[j].length + 6);
					if (!hit) continue;
					if (requireActionable ? geoEffectivelyActionable(n, minW, minH) : geoEffectiveVisible(n, minW, minH, false)) return true;
				}
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, minW, minH, allowContains, requireActionable, textsJSON, nodeSelector)
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Bool()
}

// hasVisibleSelector 给定 selectors 至少一个匹配"可见"元素。
// 普通文本/回答容器只做视觉判定；输入型元素额外要求 hit-test
// 可交互，避免登录遮罩下的游客 composer 被当成健康证据。
func hasVisibleSelector(page *rod.Page, selectors []string, minW, minH int) bool {
	if len(selectors) == 0 {
		return false
	}
	if minW <= 0 {
		minW = 1
	}
	if minH <= 0 {
		minH = 1
	}
	selJSON := jsonArrayLiteral(selectors)
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var minW = %d, minH = %d;
			var sels = %s;
			for (var i = 0; i < sels.length; i++) {
				var list = document.querySelectorAll(sels[i]);
				for (var j = 0; j < list.length; j++) {
					var el = list[j];
					if (geoEditableControl(el)) {
						if (geoEffectivelyActionable(el, minW, minH)) return true;
					} else if (geoEffectiveVisible(el, minW, minH, false)) {
						return true;
					}
				}
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, minW, minH, string(selJSON))
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Bool()
}

// hasActionableSelector is reserved for controls whose presence is used as a
// state transition (for example an explicit re-login selector). Disabled or
// occluded controls are not strong enough evidence for account expiry.
func hasActionableSelector(page *rod.Page, selectors []string, minW, minH int) bool {
	if page == nil || len(selectors) == 0 {
		return false
	}
	if minW <= 0 {
		minW = 1
	}
	if minH <= 0 {
		minH = 1
	}
	selJSON := jsonArrayLiteral(selectors)
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var sels = %s;
			for (var i = 0; i < sels.length; i++) {
				var list;
				try { list = document.querySelectorAll(sels[i]); } catch(e) { continue; }
				for (var j = 0; j < list.length; j++) {
					if (geoEffectivelyActionable(list[j], %d, %d)) return true;
				}
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, selJSON, minW, minH)
	res, err := evalIIFE(page, script)
	return err == nil && res != nil && res.Value.Bool()
}

// hasInteractableInput 只接受当前可见、未禁用且实际可编辑的输入控件。
// selector 即使误命中隐藏历史编辑器/搜索框壳层，也不能据此完成登录。
func hasInteractableInput(page *rod.Page, selectors []string) bool {
	if page == nil || len(selectors) == 0 {
		return false
	}
	selJSON := jsonArrayLiteral(selectors)
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var sels = %s;
			for (var i = 0; i < sels.length; i++) {
				var list = document.querySelectorAll(sels[i]);
				for (var j = 0; j < list.length; j++) {
					var el = list[j];
					if (!geoEffectivelyActionable(el, 1, 1)) continue;
					if (el.hidden || el.disabled || el.readOnly) continue;
					if (el.getAttribute('aria-hidden') === 'true' || el.getAttribute('aria-disabled') === 'true') continue;
					if (el.hasAttribute('readonly')) continue;
					var tag = (el.tagName || '').toLowerCase();
					var editable = tag === 'textarea' ||
						(tag === 'input' && /^(text|email|url|tel|password)$/i.test(el.type || 'text') && el.getAttribute('role') !== 'searchbox') ||
						el.isContentEditable || el.getAttribute('contenteditable') === 'plaintext-only';
					if (!editable) continue;
					try { if (!el.matches(':read-write')) continue; } catch(e) {}
					return true;
				}
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, string(selJSON))
	res, err := evalIIFE(page, script)
	if err != nil || res == nil {
		return false
	}
	return res.Value.Bool()
}

// advanceStableLoginEvidence 要求被动证据连续命中，任何一次抖动都从零开始。
// Login 的 1.5s tick 下三次覆盖约 3 秒，过滤 SPA 短暂挂载/重定向窗口。
func advanceStableLoginEvidence(current int, matched bool) (next int, stable bool) {
	if !matched {
		return 0, false
	}
	next = current + 1
	if next > stableLoginEvidenceChecks {
		next = stableLoginEvidenceChecks
	}
	return next, next >= stableLoginEvidenceChecks
}

// advanceLoginEvidenceOnTick persists consecutive checks for Yuanbao only.
// For other platforms, observed retains the previous case-local count while
// persisted stays unchanged, preserving their existing behavior in this fix.
func advanceLoginEvidenceOnTick(platformCode string, persisted int, matched bool) (nextPersisted, observed int, stable bool) {
	if platformCode == "tencent_yuanbao" {
		observed, stable = advanceStableLoginEvidence(persisted, matched)
		return observed, observed, stable
	}
	observed, stable = advanceStableLoginEvidence(0, matched)
	return persisted, observed, stable
}

func loginCompletionEvidenceReady(loginStateReady, _ bool, composerReady bool) bool {
	return loginStateReady && composerReady
}

// hasLoginCompletionVeto is a fail-closed success veto, not expiry evidence.
// A visible login/QR control or modal means the page is still interactive in
// an authentication layer even if a guest composer remains mounted beneath
// it. Only explicit no_text/not_on_url failures may mark an account expired.
func (p *RuleProber) hasLoginCompletionVeto(page *rod.Page, cfg rule.LoginCheckConfig, qrSelectors []string) bool {
	if page == nil {
		return true
	}
	if len(qrSelectors) > 0 && hasVisibleSelector(page, qrSelectors, 1, 1) {
		return true
	}
	if hasVisibleSelector(page, []string{`[role="dialog"]`, `[aria-modal="true"]`}, 1, 1) {
		return true
	}
	texts := []string{"登录", "立即登录", "扫码登录", "账号登录", "手机号登录", "游客登录"}
	for _, r := range append(append([]rule.LoginCheckRule(nil), cfg.AllOf...), cfg.AnyOf...) {
		if r.Kind == "no_text" {
			texts = append(texts, r.Texts...)
		}
	}
	return hasVisibleTextInNodes(page, dedupeNonEmptyStrings(texts), "equal", 1, 1, `button, a, [role="button"]`, false)
}

func dedupeNonEmptyStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

// waitFirstSelector 多 selector 候选轮询,只接受真实可见、可编辑且未禁用的 composer。
// 命中后立即给该具体 DOM 节点打唯一标记，并返回标记 selector；后续 HumanType、
// React 同步、Enter 与清空校验都必须使用它，不能重新用 broad selector 取到排在
// 前面的隐藏历史 editor。
func waitFirstSelector(ctx context.Context, page *rod.Page, selectors []string, timeout time.Duration) (string, error) {
	if page == nil || len(selectors) == 0 {
		return "", errors.New("no composer selectors configured")
	}
	lockValue, lockedSelector := newDOMNodeLock(composerLockAttribute, "composer")
	selsJSON := jsonArrayLiteral(selectors)
	script := fmt.Sprintf(`(function(){
		try {
			%s
			var sels = %s;
			for (var i = 0; i < sels.length; i++) {
				var list;
				try { list = document.querySelectorAll(sels[i]); } catch(e) { continue; }
				for (var j = 0; j < list.length; j++) {
					var el = list[j];
					if (!geoEffectivelyActionable(el, 1, 1)) continue;
					if (el.hidden || el.disabled || el.readOnly) continue;
					if (el.getAttribute('aria-hidden') === 'true' || el.getAttribute('aria-disabled') === 'true') continue;
					if (el.hasAttribute('readonly')) continue;
					var tag = (el.tagName || '').toLowerCase();
					var editable = tag === 'textarea' ||
						(tag === 'input' && /^(text|email|url|tel|password)$/i.test(el.type || 'text') && el.getAttribute('role') !== 'searchbox') ||
						el.isContentEditable || el.getAttribute('contenteditable') === 'plaintext-only';
					if (!editable) continue;
					try { if (!el.matches(':read-write')) continue; } catch(e) {}
					el.setAttribute(%q, %q);
					return true;
				}
			}
			return false;
		} catch(e) { return false; }
	})()`, effectiveVisibleJS, string(selsJSON), composerLockAttribute, lockValue)
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if res, err := evalIIFE(page, script); err == nil && res != nil && res.Value.Bool() {
			return lockedSelector, nil
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	return "", fmt.Errorf("none of %d selectors matched within %s", len(selectors), timeout)
}

// collectCookies 把当前 page 的 cookie jar 导出为 platform.CookieBundle。
// collectCookies 抓 cookies + localStorage + sessionStorage 一起,组装成 CookieBundle。
//
// 必须在 page 已经导航到 HomeURL 并完成 SPA 初始化之后调 — localStorage 是
// origin-scoped 的,about:blank 上读到空。
//
// 历史教训:DeepSeek/Kimi 等 SPA 把 JWT 放 localStorage,光收 cookies 复用时
// SPA 看不到 auth,redirect 到 /sign_in,Ask 拿到 ErrLoginRequired。
// 现在 cookies + storage 一起收 + 注入,DeepSeek 才能正常复用扫码登录态。
//
// page.Cookies(nil) 在 rod 0.116 里语义是"当前 URL 关联的 cookies",
// 用 page.Cookies([]string{}) 才能拿到 browser-context 全部 cookies —
// 但这里为了拿 HttpOnly 走 browser 级 GetCookies 更稳:它直接读 BrowserContextID
// 下所有 cookies,跨域 cookie 都能覆盖。
func collectCookies(page *rod.Page) (platform.CookieBundle, error) {
	// 优先走 browser 级 GetCookies 拿全量(包括跨域 / HttpOnly)。
	// 失败兜底走 page.Cookies(nil)。
	var cs []*proto.NetworkCookie
	if page != nil {
		browser := page.Browser()
		if browser != nil {
			if all, err := browser.GetCookies(); err == nil {
				cs = all
			}
		}
	}
	if len(cs) == 0 {
		var err error
		cs, err = page.Cookies(nil)
		if err != nil {
			return platform.CookieBundle{}, err
		}
	}
	out := platform.CookieBundle{Cookies: make([]platform.Cookie, 0, len(cs))}
	for _, c := range cs {
		out.Cookies = append(out.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value,
			Domain: c.Domain, Path: c.Path,
			Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	if len(cs) > 0 {
		out.Domain = cs[0].Domain
	}
	// 同时抓 origin storage:DeepSeek 等 SPA 的 auth token 在这里。
	ls, ss := CollectStorage(page)
	if len(ls) > 0 {
		out.LocalStorage = ls
	}
	if len(ss) > 0 {
		out.SessionStorage = ss
	}
	return out, nil
}

// SnapshotDebugInfo 抓一次画面 + URL + 登录态 rule 状态,给 service 在登录收尾期间
// 持续推 debug 用,补齐"Login 退出后 debug_screenshot 不再更新导致前端画面冻结"的体验问题。
//
// 内容跟 Login 函数里 OnDebug 回调推送的完全一致(同一份 describeLoginCheckStatus),
// 让 debug 抽屉在整个 worker 生命周期里都显示当前实时状态。
//
// 失败容忍:截图失败 / rule eval 失败 都不抛错,返回空串/空切片,
// 调用方写到 DB 的就是空字段 — 比让 debug 推送整个挂掉好。
func (p *RuleProber) SnapshotDebugInfo(page *rod.Page) (shotB64, curURL string, ruleStatus []string) {
	if shot, err := ScreenshotFullPage(page); err == nil && len(shot) > 0 {
		shotB64 = ScreenshotToBase64(shot)
	}
	curURL = sanitizeDebugURL(currentURL(page))
	loginCheckCfg := rule.UnmarshalLoginCheck(p.rule.LoginCheck)
	loginCheckJS := strings.TrimSpace(p.rule.LoggedInCheckJS)
	loggedInSels := rule.UnmarshalStringArray(p.rule.LoggedInSelectors)
	ruleStatus = describeLoginCheckStatus(page, p.rule, loginCheckCfg, loginCheckJS, loggedInSels)
	return
}

// CollectFullBundle 暴露 collectCookies 给 service 在登录收尾时重新收一次全量 bundle。
//
// 跟 Login 内部 collectCookies 同一份实现:cookies + LocalStorage + SessionStorage,
// 已经导航到目标 origin 才能拿到 storage(Login 返回时 page 已通过 LoginCheck 与
// composer 稳定检测,仍停留在目标页面)。
//
// 人机验证通过后 chromium cookies/storage 可能整组刷新(平台后端发新 token),
// 因此 service 收尾时再抓一次最新凭据。
func (p *RuleProber) CollectFullBundle(page *rod.Page) (platform.CookieBundle, error) {
	return collectCookies(page)
}

// DetectCaptchaPublic 暴露 detectCaptcha 给 service watchCaptcha 调。
// 命名带 Public 避免跟外部包内的其它 DetectCaptcha 冲突,且语义明确"对外可见"。
func (p *RuleProber) DetectCaptchaPublic(page *rod.Page) bool {
	return p.detectCaptcha(page)
}
