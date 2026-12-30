// Package netease 网易号(mp.163.com)自媒体浏览器发文适配器(每平台专用 Go
// publisher,仿样板 baijiahao 与旧 Python worker/geo_worker/publishers/netease.py)。
//
// 现状与命门:
//   - 旧 Python **只实装了 Phase 2(verify_login_state)**:注入 cookie 打开
//     mp.163.com,只读判断登录态 / 验证码(网易盾 yidun)/ 封号;publish(Phase 3)
//     一直 raise PublisherNotImplementedError —— 所以**编辑器 DOM 从未在真站确认过**。
//   - 本适配器把 Phase 2 的检测逻辑**逐条移植**(CheckHealth,已验证可靠),并按
//     样板补齐 Phase 3 发文流程。发文用到的标题/正文/封面/发布按钮 selector 是
//     旧探查脚本 explore_netease_editor.py 列出的**候选清单**(尚未真站定型),
//     正文编辑器形态(Quill / ProseMirror / iframe / 裸 contenteditable)运行时**自适应**探测。
//   - ⚠️ 真发前必须先跑 TestNeteaseExplore 用真 cookie dump 真站 DOM 校准 selector
//     (见 docs/selfmedia-browser-publisher-playbook.md 3.2),别凭本文件硬发。
//
// 登录态关键事实(Phase 2 已验证):
//   - 后台首页 https://mp.163.com/;未登录会被重定向到 https://dl.reg.163.com/
//     或 https://reg.163.com/。
//   - 验证码是**网易盾**(class 含 yidun / slide-verify);命中即 ErrCaptcha,
//     **绝不模拟拖拽滑块**(风控关键)。
package netease

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// Code 平台内部唯一标识(与前端 status.ts、旧 Python platform_name 对齐)。
const Code = "netease"

// 默认线上 URL(2026-06 已入驻账号真站 explore 确认)。
//
// 网易号后台是 SPA `mp.163.com/subscribe_v4/index.html`(hash 路由)。旧 rules 文档的
// `mp.163.com/edit` 等全 404,已弃用。
//   - 后台/首页 = subscribe_v4 SPA;未入驻账号停 `#/layout/register` 入驻页(无法发文)。
//   - 图文文章编辑器 = `#/article-publish`(真站确认:标题 textarea.netease-textarea +
//     Draft.js 正文 div.public-DraftEditor-content + ne-button「发布」)。
//     另有 `#/video-publish`(视频)、`#/dynamic-publish`(动态)。
const (
	spaBase          = "https://mp.163.com/subscribe_v4/index.html"
	defaultHomeURL   = spaBase
	defaultEditorURL = spaBase + "#/article-publish"
	// 内容管理页(抓已发文章链接);路由待进一步校准,抓不到不致命。
	defaultContentURL = spaBase + "#/content-manage"
)

// editorURLCandidates 打不开 defaultEditorURL 时按序回退尝试(目前只有确认的图文路由)。
var editorURLCandidates = []string{
	spaBase + "#/article-publish",
}

// 标题输入框候选(explore_netease_editor.py 的 TITLE_SELECTORS)。CSS 逗号组,
// querySelector 取首个命中;既覆盖 <input>/<textarea> 也覆盖 contenteditable 标题。
const titleSelector = `input[placeholder*="标题"],textarea[placeholder*="标题"],input[placeholder*="请输入标题"],input.title,[contenteditable="true"][data-placeholder*="标题"]`

// 正文编辑器候选(按"网易号确认形态 → 其它框架 → 裸 contenteditable"优先级)。
// 网易号正文 = Draft.js(div.public-DraftEditor-content),真站确认。
var inPageEditorCandidates = []string{
	".public-DraftEditor-content", // 网易号 Draft.js 正文(确认)
	".ql-editor",                  // Quill
	".ProseMirror",                // ProseMirror
	"div[contenteditable=true]",   // 裸 contenteditable
	"[contenteditable=true]",
}

// iframe 形态编辑器候选(少数老编辑器把正文放 iframe,如 UEditor)。
var iframeEditorCandidates = []string{
	"iframe[id*=editor]",
	"iframe.editor-iframe",
	"iframe#ueditor_0",
}

// 发布 / 存草稿按钮文案(SUBMIT_TEXT_HINTS / SAVE_TEXT_HINTS)。
var publishTextHints = []string{"发布文章", "立即发布", "发布", "提交审核", "提交"}

// ── 风控检测关键词(逐条移植旧 Python netease.py,Phase 2 已验证) ───────────

// 命中即判未登录(被踢回 reg.163.com 登录域)。
var loginRedirectHints = []string{"dl.reg.163.com", "reg.163.com"}

// 验证码信号:URL / 文案 / DOM 三路。网易盾(yidun)是主力。
var (
	captchaURLHints  = []string{"captcha", "verify", "safecheck"}
	captchaTextHints = []string{
		"安全验证", "请完成验证", "请按住滑块", "拖动滑块", "向右滑动",
		"为了您的账号安全", "异常登录", "环境异常",
	}
	captchaDOMSelectors = []string{
		"[class*=captcha]", "[class*=Captcha]", "#captcha",
		"[class*=slide-verify]", "[class*=yidun]",
	}
)

// 封号信号(文案)。
var banTextHints = []string{
	"账号已封禁", "账号被封", "账号已被封禁", "暂停使用",
	"账号异常", "申诉解封", "禁止登录", "账号已被冻结",
}

// 已登录的正向信号(后台关键词)。
var loggedInKeywords = []string{"创作中心", "内容管理", "发布文章", "我的稿件", "媒体号", "网易号"}

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher 网易号适配器。
type Publisher struct {
	deps platform.Deps

	// HomeURL/EditorURL/ContentURL 默认线上,测试覆盖成本地假编辑器服务地址。
	HomeURL    string
	EditorURL  string
	ContentURL string

	// RequireCover 是否强制封面。网易号封面通常可选(常自动取正文图),默认 false:
	// 有封面就尽力上传,没有封面控件也不致命(区别于百家号强制封面)。
	RequireCover bool
}

// New 构造一个网易号 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:       deps,
		HomeURL:    defaultHomeURL,
		EditorURL:  defaultEditorURL,
		ContentURL: defaultContentURL,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "网易号" }

// Login 网易号无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入
// (登录态由 reg.163.com 颁发)。交互式登录走 smoke test 复用。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: 网易号请用 Cookie-Editor 导入 cookie(登录态由 reg.163.com 颁发)", platform.ErrUnsupported)
}

// CheckHealth 打开后台首页,移植旧 Python Phase 2:依次判定 被踢登录 / 验证码 /
// 封号 / 已登录。这是网易号唯一在真站验证过的逻辑。
func (p *Publisher) CheckHealth(ctx context.Context, account *platform.Account) (platform.HealthReport, error) {
	if p.deps.Browser == nil || !p.deps.Browser.Available() {
		return platform.HealthReport{OK: false, Status: "unknown", Note: "浏览器不可用", QuotaLeft: -1}, nil
	}
	sess, err := p.deps.Browser.NewPageForAccount(account.ID, "")
	if err != nil {
		return platform.HealthReport{OK: false, Status: "unknown", Note: err.Error(), QuotaLeft: -1}, nil
	}
	defer sess.Release()
	page := sess.Page().Context(ctx)
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.HealthReport{OK: false, Status: "unknown", Note: "注入 cookie 失败:" + err.Error(), QuotaLeft: -1}, nil
	}
	if err := page.Navigate(p.HomeURL); err != nil {
		return platform.HealthReport{OK: false, Status: "unknown", Note: "打开首页失败:" + err.Error(), QuotaLeft: -1}, nil
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	p.waitSPARendered(page, 8*time.Second) // subscribe_v4 是 SPA,等正文渲染再判,否则 body 空判不准

	switch sig := p.classifyGate(page); sig.kind {
	case gateCaptcha:
		return platform.HealthReport{OK: false, Status: "unknown", Note: "命中验证码(网易盾):" + sig.detail + " — 请用日常浏览器登录过验证后重导 cookie", QuotaLeft: -1}, nil
	case gateBanned:
		return platform.HealthReport{OK: false, Status: "banned", Note: "账号疑似封禁:" + sig.detail, QuotaLeft: -1}, nil
	case gateLogin:
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 reg.163.com,cookie 已失效", QuotaLeft: -1}, nil
	case gateNotRegistered:
		return platform.HealthReport{OK: false, Status: "not_registered", Note: "账号已登录但未入驻网易号(停在入驻页 " + sig.detail + "),无法发文 — 需先完成网易号入驻并过审", QuotaLeft: -1}, nil
	case gateOK:
		return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录(" + sig.detail + ")", QuotaLeft: -1}, nil
	default:
		return platform.HealthReport{OK: false, Status: "unknown", Note: "登录态无法判定:" + sig.detail, QuotaLeft: -1}, nil
	}
}

// waitSPARendered 轮询等 SPA 渲染出实质内容(body innerText 去空白后 > 60 字)或标题框
// 已出现,任一即返回;否则等到超时。subscribe_v4 是 hash 路由 SPA,WaitLoad 后 body 可能
// 仍空,直接判 gate / 找元素会失准;标题框直出的(假编辑器/真编辑器)则秒过不空等。
func (p *Publisher) waitSPARendered(page *rod.Page, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(titleSel) => {
			const len = (document.body && document.body.innerText || '').replace(/\s+/g,'').length;
			return len > 60 || !!document.querySelector(titleSel);
		}`, titleSelector)
		if err == nil && res != nil && res.Value.Bool() {
			return
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: 网易号 stats 未实现", platform.ErrUnsupported)
}

// Publish 取一个账号隔离 page,跑完整发文流程。
func (p *Publisher) Publish(ctx context.Context, account *platform.Account, article *platform.Article, opts platform.PublishOpts) (platform.PublishResult, error) {
	if p.deps.Browser == nil || !p.deps.Browser.Available() {
		return platform.PublishResult{}, fmt.Errorf("%w: 浏览器不可用", platform.ErrPlatformDown)
	}
	sess, err := p.deps.Browser.NewPageForAccount(account.ID, "")
	if err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 取页面失败: %v", platform.ErrPlatformDown, err)
	}
	defer sess.Release()
	return p.Run(ctx, sess.Page(), account, article, opts)
}

// Run 在给定 page 上执行发文(可测核心:测试直接喂一个指向本地假编辑器的 page)。
func (p *Publisher) Run(ctx context.Context, page *rod.Page, account *platform.Account, article *platform.Article, opts platform.PublishOpts) (platform.PublishResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	page = page.Context(ctx)

	step := func(s string) {
		if opts.OnStep != nil {
			opts.OnStep(s, "")
		}
	}

	// 1) 注入登录态(发文前还原 cookie)。
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 注入 cookie: %v", platform.ErrLoginRequired, err)
	}
	// 2) 先进后台首页做账号状态/风控闸:被踢登录 / 撞验证码 / 封号 / 未入驻 直接归类返回。
	//    subscribe_v4 是 SPA,未入驻账号导航任何路由都会被导回入驻页;在**首页**判最可靠
	//    (编辑器 hash 路由对未入驻账号状态不稳定,故闸放首页而非编辑器页)。
	step("进入后台")
	if err := p.navigateHome(page); err != nil {
		return platform.PublishResult{}, err
	}
	switch sig := p.classifyGate(page); sig.kind {
	case gateLogin:
		return platform.PublishResult{}, fmt.Errorf("%w: 被踢到 reg.163.com(cookie 失效)", platform.ErrLoginRequired)
	case gateCaptcha:
		return platform.PublishResult{}, fmt.Errorf("%w: 后台前置验证码(网易盾 %s)", platform.ErrCaptcha, sig.detail)
	case gateBanned:
		return platform.PublishResult{}, fmt.Errorf("%w: 账号封禁(%s)", platform.ErrAccountBanned, sig.detail)
	case gateNotRegistered:
		return platform.PublishResult{}, fmt.Errorf("%w: 账号未入驻网易号(停在入驻页 %s),新号禁止发布,需先完成网易号入驻并过审", platform.ErrContentRejected, sig.detail)
	}

	// 3) 进文章编辑器。
	step("打开编辑器")
	if err := p.openEditor(page); err != nil {
		return platform.PublishResult{}, err
	}
	p.dismissTour(page) // 关新手引导遮罩(best-effort;假编辑器无此元素=no-op)

	// 2) 标题(input / contenteditable 自适应)。
	step("填标题")
	if err := p.fillTitle(page, article.Title); err != nil {
		return platform.PublishResult{}, err
	}

	// 3) 正文 + 内嵌图(自适应编辑器)。**必须在封面之前** —— 网易号封面(单图/自动)
	//    依赖正文已有配图,否则点封面会弹"正文中至少上传一张图片"校验、挡住后续。
	step("填正文与插图")
	if err := p.fillBody(page, article); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 封面(best-effort:选「自动」让平台从正文配图生成封面;网易号封面通常可选)。
	step("上传封面")
	if err := p.maybeUploadCover(page, article.CoverLocalPath, step); err != nil {
		return platform.PublishResult{}, err
	}

	// 5) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
	if opts.DryRun {
		if !p.waitPublishButtonClearingAlerts(page, 20*time.Second) {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到发布按钮(网络弹窗或校验挡住)", platform.ErrPlatformDown)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if opts.BeforeFinalSubmit == nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 缺少最终提交检查点回调", platform.ErrPlatformDown)
	}
	if err := opts.BeforeFinalSubmit("提交网易号最终发布", "final_submit_started"); err != nil {
		return platform.PublishResult{}, err
	}
	url, previewURL, reviewing, err := p.clickPublishAndExtract(page, article.Title, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	// 审核中:公开直链 /dy/article/<id>.html 在网易审核通过前打不开(404)。同时给出登录态预览链
	// (账号登录的浏览器里可立即查看),并如实提示,避免用户以为"返回的链接打不开"是发布失败 ——
	// 公开链是永久的、审核通过后自动生效(与头条/CSDN 同契约)。
	if reviewing {
		step("发布成功(审核中):公开链接审核通过后生效;审核中可用预览链查看(需账号登录态)")
	} else {
		step("完成")
	}
	return platform.PublishResult{URL: url, PreviewURL: previewURL, PublishedAt: time.Now()}, nil
}

// navigateHome 导航到后台首页(subscribe_v4 SPA)并等渲染。账号状态闸在此判最可靠。
func (p *Publisher) navigateHome(page *rod.Page) error {
	if err := page.Navigate(p.HomeURL); err != nil {
		return fmt.Errorf("%w: 打开后台首页: %v", platform.ErrPlatformDown, err)
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	p.waitSPARendered(page, 8*time.Second)
	return nil
}

// openEditor 导航到文章编辑器并等 SPA 渲染。**不在这里硬性要求标题框** —— 标题框缺失
// 的真因(未入驻 / 被踢登录 / 验证码 / 真站路由漂移)由 Run 的 gate 分流 + fillTitle 的
// 明确错来报。首选 EditorURL;若标题框没出现且用的是默认线上 URL,按候选 hash 路由回退
// 一轮探测(真站 editor 路由待已入驻账号校准)。
func (p *Publisher) openEditor(page *rod.Page) error {
	tryOpen := func(u string) bool {
		if err := page.Navigate(u); err != nil {
			return false
		}
		_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
		p.waitSPARendered(page, 6*time.Second) // subscribe_v4 是 SPA,等渲染
		ok, _ := browserkit.HasElementBy(page, "css", titleSelector, "", 5*time.Second)
		return ok
	}

	if tryOpen(p.EditorURL) {
		return nil
	}
	if p.EditorURL == defaultEditorURL {
		for _, u := range editorURLCandidates {
			if u == p.EditorURL {
				continue
			}
			if tryOpen(u) {
				return nil
			}
		}
	}
	// 没出标题框:不在此硬报错(导航已落到某页),交给 Run 的 gate 分流与 fillTitle。
	return nil
}

// gateKind 风控闸分类。
type gateKind int

const (
	gateUnknown gateKind = iota
	gateOK
	gateLogin
	gateCaptcha
	gateBanned
	// gateNotRegistered 已登录但账号未入驻网易号(停在 subscribe_v4 `#/layout/register`
	// 入驻页:选账号类别/填账号信息)。新号禁止发布,必须先入驻并过审。
	gateNotRegistered
)

// 入驻(注册)页特征文案:命中即判账号未入驻、无法发文。
var notRegisteredHints = []string{"选择账号类别", "填写账号信息", "适用自媒体个人创作者", "申请入驻", "立即入驻", "去入驻"}

type gateSignal struct {
	kind   gateKind
	detail string
}

// classifyGate 综合 URL + 正文文本 + DOM 判定当前页处于哪种状态。
// 优先级:验证码 > 封号 > 被踢登录 > 已登录 > 未知。
func (p *Publisher) classifyGate(page *rod.Page) gateSignal {
	url := ""
	if info, _ := page.Info(); info != nil {
		url = info.URL
	}
	urlLower := strings.ToLower(url)
	body := p.bodyText(page)

	// 1) 验证码(URL / 文案 / DOM)。
	for _, h := range captchaURLHints {
		if strings.Contains(urlLower, h) {
			return gateSignal{gateCaptcha, "url:" + h}
		}
	}
	for _, h := range captchaTextHints {
		if strings.Contains(body, h) {
			return gateSignal{gateCaptcha, "text:" + h}
		}
	}
	for _, sel := range captchaDOMSelectors {
		if has, _ := browserkit.HasElementBy(page, "css", sel, "", 300*time.Millisecond); has {
			return gateSignal{gateCaptcha, "dom:" + sel}
		}
	}

	// 2) 封号。
	for _, h := range banTextHints {
		if strings.Contains(body, h) {
			return gateSignal{gateBanned, "text:" + h}
		}
	}

	// 3) 被踢登录(重定向到 reg.163.com 系)。
	for _, h := range loginRedirectHints {
		if strings.Contains(urlLower, h) {
			return gateSignal{gateLogin, "url:" + h}
		}
	}
	if strings.Contains(urlLower, "login") && strings.Contains(urlLower, "163.com") {
		return gateSignal{gateLogin, "url:login"}
	}
	if strings.Contains(body, "去登录") || strings.Contains(body, "请先登录") || strings.Contains(body, "立即登录") {
		return gateSignal{gateLogin, "text:登录提示"}
	}

	// 4) 已登录但未入驻(停在 subscribe_v4 入驻页)。必须排在"已登录正向信号"之前 ——
	//    入驻页 URL 也在 mp.163.com 域、正文也含"网易号",否则会被误判成 gateOK。
	if strings.Contains(urlLower, "#/layout/register") || strings.Contains(urlLower, "/register") {
		return gateSignal{gateNotRegistered, "url:register"}
	}
	for _, h := range notRegisteredHints {
		if strings.Contains(body, h) {
			return gateSignal{gateNotRegistered, "text:" + h}
		}
	}

	// 5) 已登录正向信号:在 mp.163.com 域(非 /login)或后台关键词命中。
	if strings.HasPrefix(urlLower, "https://mp.163.com") && !strings.Contains(urlLower, "/login") {
		return gateSignal{gateOK, "in_mp_url"}
	}
	for _, k := range loggedInKeywords {
		if strings.Contains(body, k) {
			return gateSignal{gateOK, "keyword:" + k}
		}
	}
	if has, _ := browserkit.HasElementBy(page, "css", `.user-name,.userInfo,[class*=avatar],.header-user,[class*=nickname]`, "", 300*time.Millisecond); has {
		return gateSignal{gateOK, "user_element"}
	}

	return gateSignal{gateUnknown, "no_signal url=" + truncate(url, 80)}
}

// bodyText 取当前页可见文本前若干字(用于风控关键词命中),失败返空。
func (p *Publisher) bodyText(page *rod.Page) string {
	res, err := page.Eval(`() => (document.body && document.body.innerText || "").slice(0, 5000)`)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// dismissTour 关掉编辑器新手引导/全屏遮罩(网易号大概率也有,踩百家号同款坑)。
// best-effort:点掉"我知道了/跳过/完成"类按钮 + remove 引导浮层 + 隐藏剩余高 z 大遮罩。
func (p *Publisher) dismissTour(page *rod.Page) {
	js := `() => {
		document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
			const t = (el.textContent||'').trim();
			if (t==='我知道了'||t==='知道了'||t==='跳过'||t==='不再提示'||t==='完成'||t==='知道啦'||t==='下一步'||t==='开始使用') {
				try { el.click(); } catch(e){}
			}
		});
		document.querySelectorAll('[class*="guide"],[class*="tour"],[class*="newbie"],[class*="driver-overlay"],[class*="mask"]').forEach(el => {
			try {
				const cs=getComputedStyle(el); const z=parseInt(cs.zIndex)||0; const r=el.getBoundingClientRect();
				if (z>=1000 && (cs.position==='fixed'||cs.position==='absolute') && r.width>400 && r.height>400) { el.remove(); }
			} catch(e){}
		});
		return true;
	}`
	_, _ = browserkit.EvalScript(page, js)
}

// fillTitle 把标题注入标题框并按网易号「N/30」字数计数器**自适应截断**到限内。
//
// 命门(真站实测):网易号标题上限 **30 字**,且 input 不拦截过长输入 —— 超限(如 32/30)
// 时计数器标红,**点发布会静默卡住(loading 转不完、不入列)**。必须填后读计数器、超了砍尾再填。
// 标题框形态:textarea.netease-textarea(也兼容 input / contenteditable)。
func (p *Publisher) fillTitle(page *rod.Page, title string) error {
	if _, err := browserkit.WaitVisibleBy(page, "css", titleSelector, "", 30*time.Second); err != nil {
		return fmt.Errorf("%w: 标题框未出现: %v", platform.ErrPlatformDown, err)
	}
	runes := []rune(strings.TrimSpace(title))
	for attempt := 0; attempt < 8; attempt++ {
		if err := p.setTitleValue(page, string(runes)); err != nil {
			return err
		}
		time.Sleep(350 * time.Millisecond)
		over := p.titleOverBy(page) // >0 = 超出字数;0 = 限内或无计数器
		if over <= 0 || len(runes) == 0 {
			return nil
		}
		cut := over
		if cut >= len(runes) {
			cut = len(runes) - 1
		}
		runes = runes[:len(runes)-cut] // 砍掉超出的末尾字数,下一轮重填
	}
	return nil // best-effort:多轮后仍按当前长度提交
}

// setTitleValue 把标题值灌进标题框(input/textarea 原型 setter + 事件;contenteditable 兜底)。
// 先清空再赋值,保证重填是替换而非追加。
func (p *Publisher) setTitleValue(page *rod.Page, title string) error {
	res, err := page.Eval(`(sel, title) => {
		const el = document.querySelector(sel);
		if (!el) return 'no';
		const tag = el.tagName;
		if (tag === 'INPUT' || tag === 'TEXTAREA') {
			const proto = tag === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
			const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
			setter.call(el, '');
			el.dispatchEvent(new Event('input', {bubbles:true}));
			setter.call(el, title);
			el.dispatchEvent(new Event('input', {bubbles:true}));
			el.dispatchEvent(new Event('change', {bubbles:true}));
			return 'input';
		}
		el.focus();
		try { document.execCommand('selectAll', false, null); document.execCommand('insertText', false, title); } catch(e){ el.textContent = title; }
		el.dispatchEvent(new Event('input', {bubbles:true}));
		return 'ce';
	}`, titleSelector, title)
	if err != nil {
		return fmt.Errorf("%w: 注入标题: %v", platform.ErrUnknown, err)
	}
	if res != nil && res.Value.Str() == "no" {
		return fmt.Errorf("%w: 标题框消失(DOM 漂移)", platform.ErrPlatformDown)
	}
	return nil
}

// titleOverBy 读标题区「N/M」字数计数器,返回超出字数 max(0, N-M);找不到计数器返 0。
//
// 命门:网易号计数器是**两个分开的彩色 span**(超限时「32」标红 + 「/30」灰),
// 不是单个文本节点。故按"**整体 textContent 拼起来恰好是 N/M** 的最小元素"(即两 span
// 的父容器,textContent='32/30')来读,不能要求 childElementCount===0。只认 M≤60(标题限 30,
// 排除正文 /20000 大计数器),并取文本最短的(最贴近计数器、排除把标题文字也算进去的大容器)。
func (p *Publisher) titleOverBy(page *rod.Page) int {
	res, err := page.Eval(`() => {
		let best = null;
		for (const e of document.querySelectorAll('span,div,em,i,p,small,label')) {
			const t = (e.textContent||'').replace(/\s+/g,'');
			const m = t.match(/^(\d+)\/(\d+)$/);
			if (!m) continue;
			const mx = +m[2];
			if (mx<=0 || mx>60) continue;
			if (!best || t.length < best.len) best = {over:(+m[1])-mx, len:t.length};
		}
		return best ? best.over : 0;
	}`)
	if err != nil || res == nil {
		return 0
	}
	return res.Value.Int()
}

// neteaseSingleCoverEnabled 控制是否启用「把指定封面图插正文首图 + 单图弹窗勾选」流程。
// 默认 false=走稳妥的「自动」封面(平台从正文配图生成,绝不卡发布)。该单图路径 2026-06-13 真站未
// 端到端验证通过 + 上线前对抗审查有 blocker(弹窗残留挡发布/勾图顺序未证),洁净会话校准并加固后再置 true。
var neteaseSingleCoverEnabled = false

// maybeUploadCover 上传封面(best-effort;网易号封面可选,有封面就尽力传):
//
//	选「单图」(封面只要一张,默认是三图)→ 点封面区「+上传图片」tile(.cover-pic__content-btn)
//	→ picture-uploader 图片 modal 上传 dingyue 图床 → 点「确定」;随后若弹裁剪框再点一次确定/完成。
//	找不到入口 / 上传失败时:RequireCover 才报错,否则跳过(封面非必填)。
func (p *Publisher) maybeUploadCover(page *rod.Page, coverPath string, step func(string)) error {
	// 网易号封面**架构上不能上传独立封面图**(2026-06-13 六轮 NETEASE_PROBE_COVER 实测确认):
	// 「单图」封面弹窗 .cover-picture__list 只列**正文里已有、>336×252 的图**供勾选,没有任何「上传/本地/
	// 添加」入口,只有「取消/确认」。空正文点「+上传图片」直接弹「正文中至少上传一张图片」。
	// 故要让用户**指定的封面图**成为网易封面,唯一路子=**把封面图作为正文第一张图插入**(用户已确认),
	// 再在单图弹窗里勾选它(=正文首图)→确认。
	//
	// coverPath 为空 → 回落「自动」(平台从正文配图生成,正文已在本步前填好 3 图)。
	if strings.TrimSpace(coverPath) == "" {
		return p.selectAutoCover(page, step)
	}
	// ⚠️ 「插封面图到正文首图 + 单图弹窗勾选」流程 2026-06-13 真站**未端到端验证通过**(会话退化没跑成),
	// 且上线前对抗审查发现两处 blocker:① 弹窗(.cover-picture__list)若关不掉会残留挡住发布按钮(回归:
	// 旧"直接选自动"绝不卡发布);② "勾第一张图==刚插的封面图"顺序假设未证,可能设错封面。
	// → **生产暂不启用此路径**,走稳妥的「自动」封面(既有行为)。待洁净会话校准 + 加固弹窗兜底后置 true。
	if !neteaseSingleCoverEnabled {
		return p.selectAutoCover(page, step)
	}
	editorSel, ok := p.inPageEditor(page)
	if !ok || !p.isDraftEditor(page, editorSel) {
		// 非 Draft 形态(罕见)→ 退回自动,别硬塞。
		return p.selectAutoCover(page, step)
	}

	// 1) 把指定封面图插到**正文开头**(成为正文第一张图,供单图弹窗勾选)。
	p.focusDraftStart(page, editorSel)
	if err := p.insertImageViaToolbar(page, coverPath); err != nil {
		if step != nil {
			step("封面图插入正文失败,回落「自动」封面:" + err.Error())
		}
		return p.selectAutoCover(page, step)
	}
	if step != nil {
		step("封面图已作为正文首图插入")
	}
	time.Sleep(1 * time.Second)

	// 2) 选「单图」模式。
	_, _ = page.Eval(`() => { const r=[...document.querySelectorAll('[class*=cover-pic] label,.ne-switch-base')].find(e=>(e.textContent||'').trim()==='单图' && e.offsetParent!==null); if(r) r.click(); }`)
	time.Sleep(1200 * time.Millisecond)

	// 3) 点「+上传图片」打开封面选择弹窗(.cover-picture__list,列正文已有图)。
	_, _ = page.Eval(`() => { const t=document.querySelector('.cover-pic__single__content-btn'); if(t&&t.offsetParent!==null){ t.scrollIntoView({block:'center'}); t.click(); } }`)
	// 4) 弹窗里勾选**第一张图**(=刚插到正文开头的封面图)→ 点「确认」。
	deadline := time.Now().Add(15 * time.Second)
	picked := false
	for time.Now().Before(deadline) && !picked {
		r, _ := page.Eval(`() => {
			const m=document.querySelector('.cover-picture__list')||document.querySelector('[class*=cover-picture]');
			if(!m||m.offsetParent===null) return 'no-modal';
			const imgs=[...m.querySelectorAll('img')].filter(i=>i.offsetParent!==null);
			if(!imgs.length) return 'no-tiles';
			const tile=imgs[0].closest('li,[class*=item],[class*=pic],div')||imgs[0];
			tile.click();
			return 'picked';
		}`)
		if r != nil && r.Value.Str() == "picked" {
			picked = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !picked {
		if step != nil {
			step("单图封面弹窗未出图,回落「自动」")
		}
		// 关弹窗 + 回落自动
		p.clickButtonByTexts(page, 2*time.Second, "取消")
		return p.selectAutoCover(page, step)
	}
	time.Sleep(600 * time.Millisecond)
	// 点弹窗「确认」。
	p.clickButtonByTexts(page, 4*time.Second, "确认", "确定", "完成")
	time.Sleep(1 * time.Second)
	if step != nil {
		step("封面已设为指定图(正文首图)")
	}
	return nil
}

// selectAutoCover 选「自动」封面模式(平台从正文配图生成);点不中保留默认「三图」也有封面。
func (p *Publisher) selectAutoCover(page *rod.Page, step func(string)) error {
	res, _ := page.Eval(`() => {
		const r = [...document.querySelectorAll('[class*=cover-pic] label,.ne-switch-base')].find(e => (e.textContent||'').trim()==='自动' && e.offsetParent!==null);
		if (r) { r.click(); return true; }
		return false;
	}`)
	if res != nil && res.Value.Bool() {
		time.Sleep(1 * time.Second)
		if step != nil {
			step("封面已设为「自动」(平台从正文配图生成)")
		}
	} else if step != nil {
		step("封面「自动」未点中,保留默认「三图」(同样从正文配图生成)")
	}
	return nil
}

// uploadViaPictureModal 处理网易号 picture-uploader 图片 modal(封面与正文插图共用):
// 对隐藏 image input SetFiles(传 dingyue.ws.126.net 图床)→ 等上传完成(「确定 (n)」n≥1)→ 点确定。
func (p *Publisher) uploadViaPictureModal(page *rod.Page, localPath string) error {
	in, err := page.Timeout(10 * time.Second).Element(`input[type="file"][accept*="image"]`)
	if err != nil {
		return fmt.Errorf("%w: 图片 modal 的 image input 未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := in.SetFiles([]string{localPath}); err != nil {
		return fmt.Errorf("%w: 图片 SetFiles: %v", platform.ErrUnknown, err)
	}
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 30*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			p.clickButtonByTexts(page, 2*time.Second, "取消") // 关掉 modal 避免挡后续
			return fmt.Errorf("%w: 图片上传超时(「确定」未就绪)", platform.ErrPlatformDown)
		default:
		}
		// 「确定 (n)」n≥1 = 图床传好、已选中,可插入。
		// 合成/JS click:免疫抢焦点(纯框架「确定」按钮,无 isTrusted 刚需;同 clickPublishButton 已用合成 click)。
		ok, _ := page.Eval(`() => {
			const b = [...document.querySelectorAll('button')].find(e => { const t=(e.textContent||'').trim(); return /^确定\s*\(\s*[1-9]/.test(t) && e.offsetParent!==null && !e.disabled && !/disabled/i.test(String(e.className)); });
			if (!b) return false;
			b.click(); return true;
		}`)
		if ok != nil && ok.Value.Bool() {
			time.Sleep(1200 * time.Millisecond)
			return nil
		}
		time.Sleep(600 * time.Millisecond)
	}
}

// fillBody 把文章正文灌进编辑器(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头一级标题;goldmark 渲染 markdown→干净 HTML;
//	② 自适应探测编辑器形态:网易号正文 = **Draft.js**(div.public-DraftEditor-content),
//	   也兜底 iframe / Quill / ProseMirror / 裸 contenteditable;
//	③ 灌入方式按编辑器分流:
//	   - **Draft.js(网易号)**:execCommand insertHTML 不进 Draft 的 EditorState 模型 →
//	     必须合成 paste(text/html),让 Draft 的 editOnPaste/convertFromHTML 自己转结构。
//	   - 其它 contenteditable / iframe:execCommand insertHTML 整块灌入。
//
// 图片:STEP1 先打通文字+排版(Draft 分支暂剥 <img>,网易号图床上传机制 STEP2 单独 probe 后接);
// 非 Draft 分支仍走"合成 paste 上传图床→原位换 CDN"。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) error {
	md := browserkit.StripLeadingTitle(article.Content)
	html := browserkit.RenderMarkdownToHTML(md)
	if strings.TrimSpace(html) == "" {
		html = "<p></p>"
	}

	// iframe 形态(网易号目前非 iframe;保留兜底)。
	if frame, ok := p.iframeEditor(page); ok {
		html = p.uploadAndRewriteImages(frame, "body", html, article.InlineImages)
		return p.setEditorHTML(frame, "body", html)
	}
	editorSel, ok := p.inPageEditor(page)
	if !ok {
		return fmt.Errorf("%w: 未找到正文编辑器(候选 %v 都没命中,请跑 TestNeteaseExplore 校准)", platform.ErrPlatformDown, append(iframeEditorCandidates, inPageEditorCandidates...))
	}

	// Draft.js(网易号):文字走合成 paste(text/html);插图走工具栏图片按钮 modal 上传。
	if p.isDraftEditor(page, editorSel) {
		return p.fillDraftBody(page, editorSel, article, html)
	}

	html = p.uploadAndRewriteImages(page, editorSel, html, article.InlineImages)
	return p.setEditorHTML(page, editorSel, html)
}

// fillDraftBody 网易号 Draft.js 正文填充:
//
//	① 文字+排版:剥掉 <img> 后整段合成 paste(Draft convertFromHTML 进 EditorState);
//	② 插图:按正文出现顺序,每张点工具栏「图片」按钮 → modal 里对隐藏 image input
//	   SetFiles(传 dingyue.ws.126.net 图床)→ 点「确定」插入到当前光标(正文末尾)。
//	   单张图失败不致命(文字已在),跳过续传。
func (p *Publisher) fillDraftBody(page *rod.Page, editorSel string, article *platform.Article, html string) error {
	// 网易号编辑器工具栏无标题(H1/H2)块,Draft 会把 <h2> 拍平成普通段落;
	// 转成加粗段落,让章节标题至少以**加粗**形式突出(加粗 Draft 支持)。
	htmlNoImg := headingsToBold(htmlImgTagRE.ReplaceAllString(html, ""))
	if err := p.setDraftBody(page, editorSel, htmlNoImg); err != nil {
		return err
	}
	for _, src := range bodyImageSrcs(browserkit.StripLeadingTitle(article.Content)) {
		local := resolveInlineLocal(src, article.InlineImages)
		if local == "" {
			continue
		}
		p.focusDraftEnd(page, editorSel)
		if err := p.insertImageViaToolbar(page, local); err != nil {
			continue // 单张失败跳过,不阻塞整篇
		}
	}
	return nil
}

// headingTagRE 匹配渲染后的 <h1>~<h6> 标题块。
var headingTagRE = regexp.MustCompile(`(?is)<h[1-6][^>]*>(.*?)</h[1-6]>`)

// headingsToBold 把 <hN>标题</hN> 转成 <p><strong>标题</strong></p>。
// 网易号无标题块,标题直塞会被 Draft 拍平成无样式;转加粗段落保留视觉强调。
func headingsToBold(html string) string {
	return headingTagRE.ReplaceAllString(html, `<p><strong>$1</strong></p>`)
}

// mdImgRE 匹配 markdown 图片 ![alt](src),抓 src(含相对路径 /uploads/...)。
var mdImgRE = regexp.MustCompile(`!\[[^\]]*\]\(([^)\s]+)`)

// bodyImageSrcs 按出现顺序返回正文 markdown 里的图片 src(供逐张定位本地文件)。
func bodyImageSrcs(md string) []string {
	var out []string
	for _, m := range mdImgRE.FindAllStringSubmatch(md, -1) {
		if len(m) >= 2 && m[1] != "" {
			out = append(out, m[1])
		}
	}
	return out
}

// focusDraftEnd 聚焦 Draft 编辑器并把光标移到末尾(插图/续写前调,保证插到正文尾)。
func (p *Publisher) focusDraftEnd(page *rod.Page, editorSel string) {
	_, _ = page.Eval(`(sel) => {
		const ed = document.querySelector(sel);
		if (!ed) return false;
		ed.focus();
		const r = document.createRange(); r.selectNodeContents(ed); r.collapse(false);
		const s = window.getSelection(); s.removeAllRanges(); s.addRange(r);
		return true;
	}`, editorSel)
}

// focusDraftStart 聚焦 Draft 编辑器并把光标移到**开头**(插封面图前调,让封面图成为正文第一张图)。
func (p *Publisher) focusDraftStart(page *rod.Page, editorSel string) {
	_, _ = page.Eval(`(sel) => {
		const ed = document.querySelector(sel);
		if (!ed) return false;
		ed.focus();
		const r = document.createRange(); r.selectNodeContents(ed); r.collapse(true); // collapse 到起点
		const s = window.getSelection(); s.removeAllRanges(); s.addRange(r);
		return true;
	}`, editorSel)
}

// insertImageViaToolbar 点工具栏「图片」按钮开 modal → SetFiles 隐藏 image input 上传图床
// → 等上传完成(「确定」带数量)→ 点「确定」插入正文。
//
// 真站确认:图片按钮 = .rich-editor-panel-item.mt-9.mb-11 的第一个(第二个是视频);
// modal = .picture-uploader,隐藏 image input accept 含 image/*;确认按钮文案「确定 (n)」。
func (p *Publisher) insertImageViaToolbar(page *rod.Page, localPath string) error {
	// 点图片工具栏按钮开 modal。
	res, err := page.Eval(`() => {
		const c = [...document.querySelectorAll('.rich-editor-panel-item.mt-9.mb-11')];
		if (!c.length) return false;
		c[0].scrollIntoView(); c[0].click(); // 第一个=图片(第二个=视频)
		return true;
	}`)
	if err != nil || res == nil || !res.Value.Bool() {
		return fmt.Errorf("%w: 找不到图片工具栏按钮: %v", platform.ErrPlatformDown, err)
	}
	// modal 上传 + 确定(与封面共用)。
	return p.uploadViaPictureModal(page, localPath)
}

// isDraftEditor 判断命中的编辑器是否 Draft.js(网易号正文 public-DraftEditor-content)。
func (p *Publisher) isDraftEditor(page *rod.Page, editorSel string) bool {
	res, err := page.Eval(`(sel) => {
		if (/DraftEditor/i.test(sel)) return true;
		const ed = document.querySelector(sel);
		if (!ed) return false;
		return /DraftEditor/i.test(String(ed.className)) || !!ed.closest('.DraftEditor-root') || !!document.querySelector('.public-DraftEditor-content');
	}`, editorSel)
	return err == nil && res != nil && res.Value.Bool()
}

// setDraftBody 给 Draft.js 编辑器合成 paste(text/html + text/plain),让 Draft 自己
// convertFromHTML 进 EditorState。Draft 不认 execCommand insertHTML / innerHTML 注入。
func (p *Publisher) setDraftBody(page *rod.Page, editorSel, html string) error {
	res, err := page.Eval(`(sel, html) => {
		const ed = document.querySelector(sel);
		if (!ed) return 'no-editor';
		ed.focus();
		// caret 落编辑器末尾(空编辑器即起点)。
		const s = window.getSelection(); const r = document.createRange();
		r.selectNodeContents(ed); r.collapse(false);
		s.removeAllRanges(); s.addRange(r);
		// text/plain 兜底:从 html 抽纯文本。
		const tmp = document.createElement('div'); tmp.innerHTML = html;
		const plain = (tmp.innerText || tmp.textContent || '').trim();
		const dt = new DataTransfer();
		dt.setData('text/html', html);
		dt.setData('text/plain', plain);
		const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
		Object.defineProperty(evt, 'clipboardData', {value: dt}); // 部分 Chromium 不让 ctor 传,强覆盖
		ed.dispatchEvent(evt);
		return 'pasted';
	}`, editorSel, html)
	if err != nil {
		return fmt.Errorf("%w: Draft.js paste 正文: %v", platform.ErrUnknown, err)
	}
	if res != nil && res.Value.Str() == "no-editor" {
		return fmt.Errorf("%w: Draft.js 正文编辑器消失(DOM 漂移)", platform.ErrPlatformDown)
	}
	time.Sleep(1 * time.Second) // 等 Draft 处理 paste、更新 EditorState
	return nil
}

// iframeEditor 探测 iframe 形态编辑器,命中返回其 frame(已绑当前 ctx)。
func (p *Publisher) iframeEditor(page *rod.Page) (*rod.Page, bool) {
	for _, sel := range iframeEditorCandidates {
		el, err := page.Timeout(2 * time.Second).Element(sel)
		if err != nil {
			continue
		}
		frame, err := el.Frame()
		if err != nil {
			continue
		}
		return frame.Context(page.GetContext()), true
	}
	return nil, false
}

// inPageEditor 探测裸 contenteditable 编辑器,返回首个可见命中的 selector。
func (p *Publisher) inPageEditor(page *rod.Page) (string, bool) {
	res, err := page.Eval(`(cands) => {
		for (const s of cands) {
			const e = document.querySelector(s);
			if (e && e.offsetParent !== null) return s;
		}
		return '';
	}`, inPageEditorCandidates)
	if err != nil || res == nil {
		return "", false
	}
	sel := res.Value.Str()
	return sel, sel != ""
}

// setEditorHTML 把结构化 HTML 整块灌入编辑器(containerSel 为 iframe 内 "body" 或页面内编辑器选择器)。
//
// 命门(仿百家号 UEditor 经验):focus → 选中编辑器全部内容 → insertHTML **整块一次**。
//   - 别逐块插(caret 落前块内→结构错乱);
//   - Quill 有实例时 execCommand 不进 model,走 clipboard.dangerouslyPasteHTML;
//   - execCommand 走 input pipeline,大多数 contenteditable 编辑器会 sync 进 model。
func (p *Publisher) setEditorHTML(ev *rod.Page, containerSel, html string) error {
	res, err := ev.Eval(`(sel, html) => {
		const ed = sel === 'body' ? document.body : document.querySelector(sel);
		if (!ed) return 'no-editor';
		ed.focus();
		const r = document.createRange(); r.selectNodeContents(ed);
		const s = window.getSelection(); s.removeAllRanges(); s.addRange(r);
		// Quill 快路:有全局 Quill 且能反查实例时,用官方 paste API 进 model。
		try {
			if (window.Quill && typeof window.Quill.find === 'function') {
				const q = window.Quill.find(ed) || window.Quill.find(ed.closest('.ql-container')||ed);
				if (q && q.clipboard && typeof q.clipboard.dangerouslyPasteHTML === 'function') {
					q.setContents([]);
					q.clipboard.dangerouslyPasteHTML(0, html);
					return 'quill';
				}
			}
		} catch(e){}
		const ok = document.execCommand('insertHTML', false, html);
		return ok ? 'insertHTML' : 'insertHTML-false';
	}`, containerSel, html)
	if err != nil {
		return fmt.Errorf("%w: 灌正文 HTML: %v", platform.ErrUnknown, err)
	}
	if res != nil && res.Value.Str() == "no-editor" {
		return fmt.Errorf("%w: 正文编辑器消失(DOM 漂移)", platform.ErrPlatformDown)
	}
	return nil
}

var (
	htmlImgTagRE = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	imgSrcRE     = regexp.MustCompile(`(?i)\bsrc\s*=\s*"([^"]*)"`)
)

// uploadAndRewriteImages 把 HTML 里每个 <img> 上传到网易号图床、原位换成 CDN <img>;
// 无本地文件或上传失败的 <img> 整段删除(绝不把外链/相对路径/markdown 语法留在正文)。
func (p *Publisher) uploadAndRewriteImages(ev *rod.Page, containerSel, html string, inline map[string]string) string {
	return htmlImgTagRE.ReplaceAllStringFunc(html, func(tag string) string {
		m := imgSrcRE.FindStringSubmatch(tag)
		if len(m) < 2 || m[1] == "" {
			return ""
		}
		local := resolveInlineLocal(m[1], inline)
		if local == "" {
			return ""
		}
		cdnURL, err := p.uploadInlineImage(ev, containerSel, local)
		if err != nil || cdnURL == "" {
			return ""
		}
		return `<img src="` + escapeHTML(cdnURL) + `" />`
	})
}

// uploadInlineImage 合成 ClipboardEvent('paste') 喂编辑器 → 编辑器上传图床后插入 <img> →
// 读回那张**新出现**的 http(s) CDN <img> 的 src → 删掉它(url 稍后随整块 HTML 插回原位)。
//
// 这是百家号 UEditor 验证过的"规避抓 CDP 网络包"做法,对多数 contenteditable 编辑器通用;
// 网易号真站若 paste 不触发上传(改走工具栏按钮),需在 explore 里确认后改这里。
func (p *Publisher) uploadInlineImage(ev *rod.Page, containerSel, localPath string) (string, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", fmt.Errorf("读图失败: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	mime := mimeFromExt(localPath)
	name := filepath.Base(localPath)

	// 先给编辑器内已有 img 打标,便于之后只挑"新出现"的那张。
	_, _ = ev.Eval(`(sel) => {
		const ed = sel === 'body' ? document.body : document.querySelector(sel);
		if (ed) ed.querySelectorAll('img').forEach(i => i.setAttribute('data-geo-seen','1'));
		return true;
	}`, containerSel)

	pasteJS := `(sel, b64, mime, name) => {
		const ed = sel === 'body' ? document.body : document.querySelector(sel);
		if (!ed) return false;
		const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
		const file = new File([arr], name, {type: mime});
		const dt = new DataTransfer();
		dt.items.add(file);
		const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
		Object.defineProperty(evt, 'clipboardData', {value: dt}); // 部分 Chromium 不让 ctor 传,强覆盖兜底
		ed.focus();
		ed.dispatchEvent(evt);
		return true;
	}`
	if _, err := ev.Eval(pasteJS, containerSel, b64, mime, name); err != nil {
		return "", fmt.Errorf("派发 paste: %w", err)
	}

	// 轮询"新出现且 src 已是 http(s) CDN"的 img(data:/blob: 视为上传中,继续等)。
	readJS := `(sel) => {
		const ed = sel === 'body' ? document.body : document.querySelector(sel);
		if (!ed) return '';
		const im = ed.querySelector('img:not([data-geo-seen])');
		if (!im) return '';
		const s = im.getAttribute('src') || im.src || '';
		return (s.startsWith('http://') || s.startsWith('https://')) ? s : '';
	}`
	deadline := time.Now().Add(25 * time.Second)
	var cdnURL string
	for time.Now().Before(deadline) {
		res, err := ev.Eval(readJS, containerSel)
		if err == nil && res != nil {
			if s := res.Value.Str(); s != "" {
				cdnURL = s
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if cdnURL == "" {
		return "", fmt.Errorf("未拿到网易号图床 URL(上传超时/该编辑器 paste 不触发上传)")
	}
	// 删掉粘贴产生的 img(连同只含它的空 <p>),避免与稍后整块插入的同一张图重复。
	_, _ = ev.Eval(`(sel) => {
		const ed = sel === 'body' ? document.body : document.querySelector(sel);
		if (!ed) return;
		const im = ed.querySelector('img:not([data-geo-seen])');
		if (!im) return;
		const p = im.closest('p');
		im.remove();
		if (p && !p.textContent.trim() && !p.querySelector('img')) p.remove();
	}`, containerSel)
	return cdnURL, nil
}

// clickPublishButton 合成 click 点底部「发布」按钮(文案恰为「发布」的可见 ne-button)。返回是否点到。
func (p *Publisher) clickPublishButton(page *rod.Page) bool {
	res, err := page.Eval(`() => {
		const b = [...document.querySelectorAll('button,[role=button]')].find(e => (e.textContent||'').trim()==='发布' && e.offsetParent!==null && !e.disabled && !/disabled/i.test(String(e.className)));
		if (!b) return false;
		b.click(); return true;
	}`)
	return err == nil && res != nil && res.Value.Bool()
}

// hasPublishButton 在 timeout 内判断发布按钮是否存在(dry-run 校验)。
func (p *Publisher) hasPublishButton(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(texts) => {
			const btns = [...document.querySelectorAll('button,[role=button],a')];
			return btns.some(b => {
				const t=(b.textContent||'').trim();
				return b.offsetParent!==null && texts.some(x => t===x || t.startsWith(x));
			});
		}`, publishTextHints)
		if err == nil && res != nil && res.Value.Bool() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// dismissBlockingAlert 关掉网易号"提示"弹窗(网络未连接/请检查网络等瞬断 alert),点其
// 「确认/知道了/重试」。这类弹窗会盖住发布按钮;真发流程长、网络抖动时常撞上。best-effort。
func (p *Publisher) dismissBlockingAlert(page *rod.Page) {
	_, _ = page.Eval(`() => {
		const txt = document.body ? (document.body.innerText||'') : '';
		if (!/网络未连接|请检查网络|网络异常|网络连接失败|网络开了小差|系统繁忙/.test(txt)) return false;
		const b = [...document.querySelectorAll('button')].find(e => { const t=(e.textContent||'').trim(); return (t==='确认'||t==='知道了'||t==='我知道了'||t==='重试'||t==='确定') && e.offsetParent!==null; });
		if (b) { try { b.click(); } catch(e){} return true; }
		return false;
	}`)
}

// waitPublishButtonClearingAlerts 在 timeout 内反复关掉瞬断 alert,直到发布按钮可见。
func (p *Publisher) waitPublishButtonClearingAlerts(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p.dismissBlockingAlert(page)
		if p.hasPublishButton(page, 1*time.Second) {
			return true
		}
		time.Sleep(700 * time.Millisecond)
	}
	return false
}

// clickPublishAndExtract 点"发布"→ 处理二次确认 →检测成功/被拒 →抓原文链接。
// 返回 (公开直链, 登录态预览链, 是否审核中, error)。reviewing=true 时预览链非空(可立即查看),
// 公开直链审核通过后生效。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, titleHint string, beforeFinalSubmit func(string, string) error) (string, string, bool, error) {
	// 网络瞬断/校验弹窗会盖住发布按钮;先尽力关掉再找。
	if !p.waitPublishButtonClearingAlerts(page, 20*time.Second) {
		return "", "", false, fmt.Errorf("%w: 发布按钮未出现(可能网络弹窗或校验挡住,见截图)", platform.ErrPlatformDown)
	}
	p.dismissTour(page)
	// 命门(真站实测):网易号发布是**两步**——
	//   ① 第一次点「发布」→ 触发「发文前检测」(诊断助手面板 .assistent-board,
	//      报硬广/错别字等**非阻塞建议** + 「重新检测」,但没有「继续发布」按钮);
	//   ② **再点一次「发布」**才真正提交 → 跳转 #/content-manage。
	// 只点一次会卡在检测面板,loading 转不完、文章不入列(这正是之前"未检测到成功信号"的真因)。
	if !p.clickPublishButton(page) {
		return "", "", false, fmt.Errorf("%w: 点发布失败(第一次)", platform.ErrUnknown)
	}
	time.Sleep(4 * time.Second) // 等发文前检测跑完、助手面板出现
	p.dismissBlockingAlert(page)
	// 二次提交是独立的不可逆 continuation。必须先持久化检查点，且无论
	// click 返回 false 还是执行异常都不得回退到另一种点击方式。
	if beforeFinalSubmit == nil {
		return "", "", false, fmt.Errorf("%w: 缺少二次提交检查点回调", platform.ErrPlatformDown)
	}
	if err := beforeFinalSubmit("继续网易号最终发布", "final_submit_continuation"); err != nil {
		return "", "", false, err
	}
	if !p.clickPublishButton(page) {
		return "", "", false, fmt.Errorf("%w: 网易号二次发布点击结果不明", platform.ErrUnknown)
	}
	if _, err := p.clickFinalConfirmation(page, 4*time.Second, beforeFinalSubmit); err != nil {
		return "", "", false, err
	}

	// 轮询发布结果:成功(成功弹窗/「发布成功」/跳离编辑器)或被拒(配额/质量/违规)。
	// 真站发布后 footer 出现 post-footer__container--loading 表示**提交中**(异步上行),
	// 网络慢时可能转较久;给 90s(发布是网络密集动作,环境网络抖动时尤甚)。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 90*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			return "", "", false, fmt.Errorf("%w: 点发布后未检测到成功信号(可能仍在处理)", platform.ErrUnknown)
		default:
		}
		p.dismissBlockingAlert(page) // 关掉发布过程中冒出的网络瞬断 alert
		// 兜底成功弹窗(假编辑器 + 部分真站):.publish-success-modal a.view-article。
		if el, e := page.Timeout(500 * time.Millisecond).Element(".publish-success-modal a.view-article"); e == nil {
			if href, _ := el.Attribute("href"); href != nil && *href != "" {
				return *href, "", false, nil // 成功弹窗给的「查看文章」直链,可直接打开
			}
		}
		// 封面/正文校验弹窗挡住发布(如「选择封面图…该模式封面图仅支持大于336*252」)→ 不重试。
		if has, _, _ := page.HasR("*", `选择封面图|该模式封面图|请选择封面|正文中至少上传一张图片`); has {
			return "", "", false, fmt.Errorf("%w: 发布被校验挡住(封面/正文配图不合规)", platform.ErrContentRejected)
		}
		// 被平台拒(配额/内容质量/违规)→ 不重试。
		if has, _, _ := page.HasR("*", `今日.{0,6}0\s*篇|内容质量不足|存在违规|不能发布|发布失败|含有敏感`); has {
			return "", "", false, fmt.Errorf("%w: 平台拒绝发布(配额/质量/违规)", platform.ErrContentRejected)
		}
		// 中途撞验证码(发布触发风控)→ ErrCaptcha,绝不模拟拖拽。
		if sig := p.classifyGate(page); sig.kind == gateCaptcha {
			return "", "", false, fmt.Errorf("%w: 发布触发验证码(网易盾 %s)", platform.ErrCaptcha, sig.detail)
		}
		// 真站成功:明确成功 toast,**或跳离编辑器**到内容/草稿管理页。
		// 命门:编辑器路由是 `#/article-publish`,绝不能用"不含 /edit"判成功(那永远为真→误报);
		// 必须是**离开 article-publish**(跳到 content-manage/article-manage 等)才算真发出去。
		ok := false
		if has, _, _ := page.HasR("*", `提交成功|发布成功|发表成功|提交审核|正在审核中`); has {
			ok = true
		}
		if !ok {
			if info, _ := page.Info(); info != nil {
				u := info.URL
				if strings.Contains(u, "content-manage") || strings.Contains(u, "article-manage") ||
					(strings.Contains(u, "subscribe_v4") && !strings.Contains(u, "article-publish") && !strings.Contains(u, "/layout/")) {
					ok = true
				}
			}
		}
		if ok {
			url, preview, reviewing := p.extractArticleURL(page, titleHint)
			return url, preview, reviewing, nil
		}
		time.Sleep(1 * time.Second)
	}
}

// extractArticleURL 发布成功后到内容管理页取刚发文章的公开链接。
//
// 网易号文章公开链接 = https://www.163.com/dy/article/<docId>.html。**审核中文章在内容管理页
// 没有公开直链**(与头条 pgc_id 同理),但每张卡片带预览链接
// `#/layout/article-preview?articleId=<docId>`,其中 articleId 就是公开链接的 docId(审核通过后
// /dy/article/<docId>.html 即生效)。优先取标题前缀匹配的卡片(刚发的那篇),取不到回落列表首条
// (最新)。已有公开直链则直接用。抓不到返回空串(发文已成功,链接可稍后补)。
//
// ⭐2026-06-17 修「网易真发布但返回 URL 打不开」:刚发布的文章处于**审核中**,此时公开直链
// /dy/article/<docId>.html 在审核通过前根本不生效(打开就是 404)——这是「打不开」的直接原因
// (docId 本身是对的)。修法 = **区分审核中 / 已通过**并把状态返回上层如实标注:已通过的卡片
// 内有真实 /dy/article 公开直链 → 返回可直接打开的链接;审核中卡片只有 article-preview → 返回
// 永久公开直链(审核通过后自动生效,与头条/CSDN 审核中返回永久链同契约)+ reviewing=true,
// 由 Run 写一条「审核中,公开链接审核通过后生效」的步骤提示,让用户知道当前打不开是审核中而非发错。
// 同时加固标题匹配:对 hint 与卡片文本都做空白归一(网易渲染常带换行/缩进),前缀取 16 字。
// 返回 (公开直链, 登录态预览链, 是否审核中)。审核中时预览链非空(账号登录的浏览器可立即查看),
// 公开直链审核通过后生效;已通过时预览链为空、公开直链可直接打开。
func (p *Publisher) extractArticleURL(page *rod.Page, titleHint string) (string, string, bool) {
	if err := page.Navigate(p.ContentURL); err != nil {
		return "", "", false
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	// subscribe_v4 是 hash 路由 SPA:WaitLoad 只等网络,客户端渲染要再等(同 navigateHome/
	// openEditor 的既定模式)。少了这步,下面的轮询窗口全花在白屏上 → 抓不到链接(发布成功
	// 但链接列恒空的根因之一)。
	p.waitSPARendered(page, 8*time.Second)
	// ⭐2026-06-13 真站探针(NETEASE_PROBE_CONTENT)取证修正:旧实现 stage-1「抓全页第一个
	// /dy/article/<id>.html 公开链接就返回」**完全无视标题 hint** → 当列表里有更早已审核通过
	// 的文章时,返回的是**那篇旧文章**的 URL(刚发的还在审核中只有 article-preview 链接),拿到
	// 错的链接。真站结构:每篇文章是一张 ContentManage-Card,卡片内要么是公开直链
	// `//www.163.com/dy/article/<id>.html`(已通过)、要么是 `article-preview?articleId=<id>`
	// (审核中,id 即公开 docId)。**正确做法 = 先按标题 hint 定位到对应卡片,再取该卡片内的链接**,
	// 而不是全页抓第一个。
	js := `(hint) => {
		const norm = s => (s || '').replace(/\s+/g, '');
		// 取某节点(链接)所属文章卡片的 docId + 是否已审核通过:公开直链=已通过,article-preview=审核中。
		const idFromLink = a => {
			const h = a.href || '';
			let m = h.match(/\/dy\/article\/([A-Za-z0-9]{8,})\.html/);
			if (m) return { id: m[1], approved: true };
			m = h.match(/article-preview\?articleId=([A-Za-z0-9]+)/);
			return m ? { id: m[1], approved: false } : null;
		};
		// 卡片根:向上找含 ContentManage-Card 的祖先(精确到单篇,避免撞整个列表容器)。
		const cardOf = a => { let c=a; for(let i=0;i<12&&c;i++){ if(c.className && /ContentManage-Card/.test(String(c.className))) return c; c=c.parentElement; } return c||a.parentElement||a; };
		// 收集所有文章链接(公开直链 + 审核中预览链接),带 docId / 审核态 / 所属卡片。
		const items = [];
		for (const a of document.querySelectorAll('a[href]')) {
			const info = idFromLink(a);
			if (info) items.push({ id: info.id, approved: info.approved, card: cardOf(a) });
		}
		if (!items.length) return '';
		// 返回带审核态前缀的 docId:已通过='pub:<id>'(公开直链可直接打开)/审核中='rev:<id>'
		// (Go 侧据 id 同时拼公开直链 + 登录态预览链)。
		const pick = it => (it.approved ? 'pub:' : 'rev:') + it.id;
		// 1) 标题 hint 匹配的卡片(刚发的那篇)——精确到卡片,空白归一防换行/缩进致漏配,前缀 16 字。
		if (hint) {
			const key = norm(hint).slice(0, 16);
			if (key) { for (const it of items) { if (it.card && norm(it.card.textContent).includes(key)) return pick(it); } }
		}
		// 2) 回落:列表首条(最新)。
		return pick(items[0]);
	}`
	// 45s:内容管理列表是后端异步查询,刚发的文章入列有延迟;且**网易常在内容管理页弹「当前网络
	// 未连接,请检查网络设备!」拦截弹窗,把列表卡成「0 条内容/暂无数据」**(2026-06-13 线上截图
	// 证据:抓链接恒空的真因之一不是 selector 漂移,而是这个网络弹窗挡住了列表加载)。故每轮先关
	// 弹窗(dismissBlockingAlert 已能识别并点「确认」);列表仍空时每 ~8s 重载内容页重试数据请求
	// (最多 3 次),给网易后端从瞬断恢复的机会。
	deadline := time.Now().Add(45 * time.Second)
	reloads := 0
	lastReload := time.Now()
	for time.Now().Before(deadline) {
		p.dismissBlockingAlert(page) // 关「网络未连接」拦截弹窗,否则列表恒空、抓不到任何链接
		if res, err := page.Eval(js, titleHint); err == nil && res != nil {
			if s := res.Value.Str(); s != "" {
				if id, ok := strings.CutPrefix(s, "rev:"); ok && id != "" {
					// 审核中:公开直链(通过后生效)+ 登录态预览链(账号登录的浏览器可立即查看)。
					return neteasePublicURL(id), spaBase + "#/layout/article-preview?articleId=" + id, true
				}
				if id, ok := strings.CutPrefix(s, "pub:"); ok && id != "" {
					return neteasePublicURL(id), "", false // 已通过:公开直链可直接打开
				}
			}
		}
		// 列表空(多因网络弹窗致数据没拉到)→ 重载内容页重试后端查询(最多 3 次)。
		if reloads < 3 && time.Since(lastReload) > 8*time.Second {
			if err := page.Navigate(p.ContentURL); err == nil {
				_ = rod.Try(func() { page.Timeout(15 * time.Second).MustWaitLoad() })
				p.dismissBlockingAlert(page)
				p.waitSPARendered(page, 6*time.Second)
			}
			reloads++
			lastReload = time.Now()
		}
		time.Sleep(1 * time.Second)
	}
	return "", "", false
}

// neteasePublicURL 由 docId 拼网易号公开直链(审核通过后生效)。
func neteasePublicURL(docID string) string {
	return "https://www.163.com/dy/article/" + docID + ".html"
}

// clickFinalConfirmation performs at most one optional irreversible confirmation.
// Locator polling is read-only; once a unique candidate is found, the continuation
// checkpoint must persist before the one and only click.
func (p *Publisher) clickFinalConfirmation(page *rod.Page, timeout time.Duration, beforeFinalSubmit func(string, string) error) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			document.querySelectorAll('[data-geo-final-confirm="1"]').forEach(e=>e.removeAttribute('data-geo-final-confirm'));
			const labels=['确认发布','继续发布','确定发布','仍要发布'];
			const scopes=[...document.querySelectorAll('[role="dialog"],[class*="dialog"],[class*="Dialog"],[class*="modal"],[class*="Modal"],[class*="confirm"],[class*="Confirm"]')].filter(e=>e.offsetParent!==null);
			const inner=scopes.filter(s=>!scopes.some(o=>o!==s&&s.contains(o)));
			const cands=[];
			for(const s of inner){
				const buttons=[];
				if(s.matches('button,[role="button"]')) buttons.push(s);
				buttons.push(...s.querySelectorAll('button,[role="button"]'));
				for(const b of buttons){
					if(b.offsetParent===null||b.disabled||b.getAttribute('aria-disabled')==='true') continue;
					const t=(b.textContent||'').trim();
					if(labels.includes(t)&&!cands.includes(b)) cands.push(b);
				}
			}
			if(cands.length>1) return '__ambiguous__';
			if(cands.length!==1) return '';
			cands[0].setAttribute('data-geo-final-confirm','1'); return (cands[0].textContent||'').trim();
		}`)
		if err != nil {
			return false, fmt.Errorf("%w: 网易号最终确认定位结果不明", platform.ErrUnknown)
		}
		if res != nil && res.Value.Str() == "__ambiguous__" {
			return false, fmt.Errorf("%w: 网易号存在多个最终确认候选", platform.ErrUnknown)
		}
		if res != nil && res.Value.Str() != "" {
			if beforeFinalSubmit == nil {
				return false, fmt.Errorf("%w: 缺少最终确认检查点回调", platform.ErrPlatformDown)
			}
			if err := beforeFinalSubmit("确认网易号最终发布", "final_submit_continuation_end"); err != nil {
				return false, err
			}
			clicked, clickErr := page.Eval(`() => { const b=document.querySelector('[data-geo-final-confirm="1"]'); if(!b) return false; b.click(); return true; }`)
			if clickErr != nil || clicked == nil || !clicked.Value.Bool() {
				return false, fmt.Errorf("%w: 网易号最终确认点击结果不明", platform.ErrUnknown)
			}
			return true, nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false, nil
}

// clickButtonByTexts 在 timeout 内找到首个可见、文本前缀命中 texts 之一的按钮并点击(best-effort)。
func (p *Publisher) clickButtonByTexts(page *rod.Page, timeout time.Duration, texts ...string) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		// 合成/JS click:免疫抢焦点(纯框架确认/取消按钮:确认发布/继续发布/取消/确定/完成,无 isTrusted 刚需)。
		res, err := page.Eval(`(texts) => {
			const btns = [...document.querySelectorAll('button')];
			for (const b of btns) {
				if (b.offsetParent === null) continue;
				const t = (b.textContent||'').trim();
				if (b.disabled || /\bdisabled\b/i.test(String(b.className))) continue;
				if (texts.some(x => t.startsWith(x))) { b.click(); return t; }
			}
			return '';
		}`, texts)
		if err == nil && res != nil && res.Value.Str() != "" {
			return
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// resolveInlineLocal 把正文里的 img src 映射到本地文件:先精确匹配 InlineImages 的 key,
// 再按文件名匹配(content 里多为 /uploads/相对路径,InlineImages key 可能是绝对 URL)。
func resolveInlineLocal(src string, inline map[string]string) string {
	if lp, ok := inline[src]; ok {
		return lp
	}
	want := baseName(src)
	if want == "" {
		return ""
	}
	for k, lp := range inline {
		if baseName(k) == want {
			return lp
		}
	}
	return ""
}

func baseName(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	if i := strings.LastIndexAny(u, "/"); i >= 0 {
		u = u[i+1:]
	}
	return u
}

// mimeFromExt 由文件后缀推断 image MIME。
func mimeFromExt(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	default:
		return "image/jpeg"
	}
}

// escapeHTML 极简转义,防正文纯文本里的 < & " 破坏 insertHTML 字符串。
func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}

// truncate 截断字符串(诊断信息用,按 rune 安全截断)。
func truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…"
}
