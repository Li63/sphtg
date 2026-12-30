// Package jianshu 简书自媒体浏览器发文适配器(每平台专用 Go publisher,仿旧
// Python worker/geo_worker/publishers/jianshu.py + 样板 baijiahao/csdn/zhihu 包)。
//
// 编辑器形态(2026-06-07 真站实测,与旧 Python 蓝本差异很大):
//   - 后台/编辑器:https://www.jianshu.com/writer(SPA;hash 路由,打开会 redirect 到最近草稿)。
//   - 标题:`input[type="text"]:not([placeholder]):not([name])`(没 placeholder/没 name,属性
//     选择器排除带 placeholder+name 的「新建文集」诱饵框)。
//   - 正文:**Kalamu 编辑器**(`div.kalamu-area[contenteditable="true"]`)。
//     ⚠️ 真站校准的硬事实(逐一证伪后才定方案):
//     · 敲 markdown(InsertText 或真物理键)**不现场转**(留 `##`/`**` 字面);
//     · 粘 text/plain markdown **不转**(留字面);
//     · 粘 text/html **会净化**:`<h2>`→`<p>`、`<ul><li>`→`<p>`(标题/列表被降级/拍平),
//     **只保留 `<b>`(加粗)**;
//     · 合成 paste 图片 File **不上传**。
//     故本适配器走 Kalamu **唯一可靠**的两条原生路径:
//     ① 正文 = 粘「降级 HTML」(`buildJianshuHTML`):标题→`<strong>`加粗段、列表→`• `项目
//     符号段、`**加粗**`→`<strong>` —— 全是 Kalamu 粘贴保留的标签,**零 markdown 字面**;
//     ② 插图 = 点工具栏图片按钮 `a.fa-picture-o` → 它建一个隐藏 `input[type=file]` → 我们直接
//     `SetFiles`(绕系统文件框)→ 简书上传到 `upload-images.jianshu.io` → 轮询 jianshu.io
//     CDN 图计数 +1 判完成;失败整段跳过,绝不留 `![]()`。
//   - 发布:`a[data-action="publicize"]` → 弹窗内「直接发布」;简书发布后**编辑器 URL 不跳转**,
//     成功靠「发布成功」toast + 抓 `a[href*="/p/"]` 拿 slug → https://www.jianshu.com/p/<slug>。
//   - 实名门槛:账号未绑手机号点发布弹「绑定手机」占位 → ErrAccountBanned。
//
// 风控:被踢 /sign_in → ErrLoginRequired;captcha → ErrCaptcha(**绝不模拟拖拽**);
// 封禁/风控 → ErrAccountBanned;操作过频 → ErrRateLimit。冷却/限流/排期不在 publisher(service
// 编排层职责),publisher 无状态。
//
// 已知降级(真站 Kalamu 限制):标题以**加粗**呈现(非 H2 标签 —— Kalamu 粘贴会把 `<h2>` 降成
// `<p>`,工具栏标题下拉的选区处理未攻克);列表以 `• ` 项目符号呈现。后续可探工具栏标题/列表
// 按钮升级为真 heading/列表。
package jianshu

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// Code 平台内部唯一标识。
const Code = "jianshu"

// 默认线上 URL(测试可通过字段覆盖指向本地假编辑器)。
const (
	defaultEditorURL = "https://www.jianshu.com/writer"
	defaultHomeURL   = "https://www.jianshu.com/writer"
	// 文章公开链接根:www.jianshu.com/p/<slug>(slug 为字母数字)。
	articleURLBase = "https://www.jianshu.com"
)

// 标题/正文长度约束(同旧 jianshu.py)。
const (
	titleMinLen   = 5
	titleMaxLen   = 100
	contentMinLen = 50
)

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher 简书适配器。
type Publisher struct {
	deps platform.Deps

	// EditorURL/HomeURL 默认线上,测试覆盖成本地假编辑器服务地址。
	EditorURL string
	HomeURL   string
}

// New 构造一个简书 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:      deps,
		EditorURL: defaultEditorURL,
		HomeURL:   defaultHomeURL,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "简书" }

// Login 简书无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入或交互式登录。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: 简书请用 Cookie-Editor 导入 cookie 或交互式登录", platform.ErrUnsupported)
}

// CheckHealth 打开创作中心,看是否被踢到 /sign_in 判定登录态。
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
		return platform.HealthReport{OK: false, Status: "unknown", Note: "打开创作中心失败:" + err.Error(), QuotaLeft: -1}, nil
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	if info, _ := page.Info(); info != nil && (strings.Contains(info.URL, "/sign_in") || strings.Contains(info.URL, "/sign_up")) {
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 sign_in,cookie 已失效", QuotaLeft: -1}, nil
	}
	if hit := p.banHit(page); hit != "" {
		return platform.HealthReport{OK: false, Status: "banned", Note: "疑似封禁:" + hit, QuotaLeft: -1}, nil
	}
	return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: 简书 stats 未实现", platform.ErrUnsupported)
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
	ctx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	page = page.Context(ctx)

	step := func(s string) {
		if opts.OnStep != nil {
			opts.OnStep(s, "")
		}
	}

	// 0) 文章字段先校验(长度不达标直接当内容被拒,不进浏览器)。
	title := strings.TrimSpace(article.Title)
	if n := len([]rune(title)); n < titleMinLen || n > titleMaxLen {
		return platform.PublishResult{}, fmt.Errorf("%w: 简书标题长度 %d 不在 [%d,%d]", platform.ErrContentRejected, n, titleMinLen, titleMaxLen)
	}
	if n := len([]rune(strings.TrimSpace(article.Content))); n < contentMinLen {
		return platform.PublishResult{}, fmt.Errorf("%w: 简书正文长度 %d < %d", platform.ErrContentRejected, n, contentMinLen)
	}

	// 1) 注入登录态(发文前还原 cookie)。
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 注入 cookie: %v", platform.ErrLoginRequired, err)
	}
	step("打开编辑器")
	if err := page.Navigate(p.EditorURL); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开编辑器: %v", platform.ErrPlatformDown, err)
	}
	// 简书 /writer 是 SPA,导航后常再客户端重定向到最近草稿;容忍 WaitLoad 报错,真正
	// "加载好"以 Kalamu 编辑器出现为准(见 fillBody)。
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	p.dismissOverlays(page) // 关新手引导/活动浮层(best-effort;假编辑器无此元素=no-op)

	// 2) 登录态/风控自检:被踢登录页 / 验证码 / 封号 立即按对应错误码中止。
	if err := p.guardLoginCaptchaBan(page); err != nil {
		return platform.PublishResult{}, err
	}
	// 预防有头模式下工具栏图片上传弹原生文件框卡死:屏蔽 file input 的程序化 .click()
	// (我们一律用 SetFiles 灌文件,不需要真打开系统文件框)。
	p.suppressFileDialog(page)

	// 2b) 点「新建文章」开新草稿(避开复用旧草稿;best-effort,没有就直接用当前编辑器)。
	p.maybeNewArticle(page)

	// 3) 标题(input[type=text]:not([placeholder]):not([name]))。
	step("填标题")
	if err := p.fillTitle(page, title); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 正文 + 内嵌图(Kalamu)。
	step("填正文与插图")
	if err := p.fillBody(page, article); err != nil {
		return platform.PublishResult{}, err
	}

	// 5) 发布并抓链接。dry-run 到此为止:等草稿自动保存,只验证发布按钮还在,不真发。
	if opts.DryRun {
		p.waitAutoSaved(page, 12*time.Second) // best-effort
		if _, err := p.findPublishButton(page, 15*time.Second); err != nil {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到「发布文章」按钮: %v", platform.ErrPlatformDown, err)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if err := requireFinalSubmitCheckpoint(opts.BeforeFinalSubmit); err != nil {
		return platform.PublishResult{}, err
	}
	url, slug, err := p.clickPublishAndExtract(page, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("完成")
	return platform.PublishResult{URL: url, PlatformPostID: slug, PublishedAt: time.Now()}, nil
}

func requireFinalSubmitCheckpoint(before func(step, submitState string) error) error {
	if before == nil {
		return fmt.Errorf("%w: 缺少最终提交检查点回调，已阻止真实发布", platform.ErrPlatformDown)
	}
	if err := before("提交简书最终发布", "final_submit_started"); err != nil {
		return err
	}
	return nil
}

// ── 风控 ────────────────────────────────────────────────────────────────

var (
	captchaURLHints  = []string{"captcha", "verify", "safecheck"}
	captchaTextHints = []string{"安全验证", "请完成验证", "请按住滑块", "拖动滑块", "向右滑动", "异常登录", "环境异常", "为了您的账号安全"}
	banTextHints     = []string{"账号已封禁", "账号被封", "账号已被封禁", "暂停使用", "账号异常", "申诉解封", "禁止登录", "账号已被冻结"}
)

// guardLoginCaptchaBan 编辑器打开后自检:被踢登录页→ErrLoginRequired;验证码→ErrCaptcha
// (绝不模拟拖拽);封号→ErrAccountBanned。命中任一立即返回对应错误码。
func (p *Publisher) guardLoginCaptchaBan(page *rod.Page) error {
	info, _ := page.Info()
	url := ""
	if info != nil {
		url = info.URL
	}
	if strings.Contains(url, "/sign_in") || strings.Contains(url, "/sign_up") {
		return fmt.Errorf("%w: 被重定向到 sign_in,cookie 已失效", platform.ErrLoginRequired)
	}
	lowURL := strings.ToLower(url)
	for _, h := range captchaURLHints {
		if strings.Contains(lowURL, h) {
			return fmt.Errorf("%w: URL 命中验证码特征 %q", platform.ErrCaptcha, h)
		}
	}
	// 取一段正文文本做文案匹配(取不到不报错)。
	body := p.bodyText(page, 5000)
	for _, h := range captchaTextHints {
		if strings.Contains(body, h) {
			return fmt.Errorf("%w: 页面出现验证码文案 %q,需人工处理", platform.ErrCaptcha, h)
		}
	}
	for _, h := range banTextHints {
		if strings.Contains(body, h) {
			return fmt.Errorf("%w: 页面出现封号文案 %q", platform.ErrAccountBanned, h)
		}
	}
	return nil
}

// banHit 检测封禁文案,命中返回文案,否则空串(给 CheckHealth 用)。
func (p *Publisher) banHit(page *rod.Page) string {
	body := p.bodyText(page, 5000)
	for _, h := range banTextHints {
		if strings.Contains(body, h) {
			return h
		}
	}
	return ""
}

// bodyText 取 document.body.innerText 前 n 字(取不到返回空串)。
func (p *Publisher) bodyText(page *rod.Page, n int) string {
	res, err := page.Eval(`(n) => (document.body && document.body.innerText || '').slice(0, n)`, n)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// dismissOverlays 关掉编辑器可能弹出的新手引导/活动浮层(吞点击的高 z 遮罩)。
// best-effort,失败忽略。仿 baijiahao.dismissTour / csdn.dismissOverlays。
func (p *Publisher) dismissOverlays(page *rod.Page) {
	js := `() => {
		document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
			const t = (el.textContent||'').trim();
			if (t==='我知道了'||t==='知道了'||t==='跳过'||t==='不再提示'||t==='完成'||t==='知道啦'||t==='下次再说') {
				try { el.click(); } catch(e){}
			}
		});
		document.querySelectorAll('[class*="guide-mask"],[class*="driver-overlay"],[class*="newbie"],[class*="novice"],[class*="tour"]').forEach(el => {
			try { el.remove(); } catch(e){}
		});
		return true;
	}`
	_, _ = browserkit.EvalScript(page, js)
}

// suppressFileDialog 屏蔽 file input 的程序化 .click()(简书工具栏图片按钮会 input.click() 拉
// 系统文件框,有头模式会卡)。我们一律 SetFiles 灌文件,不需要真打开系统框(仿 zhihu)。
func (p *Publisher) suppressFileDialog(page *rod.Page) {
	_, _ = page.Eval(`() => {
		if (window.__geoNoFileDialog) return true;
		window.__geoNoFileDialog = 1;
		const orig = HTMLInputElement.prototype.click;
		HTMLInputElement.prototype.click = function () {
			try { if ((this.type||'').toLowerCase()==='file') return; } catch(e){}
			return orig.apply(this, arguments);
		};
		return true;
	}`)
}

// defaultNotebookName 账号尚无文集时,自动创建的默认文集名(简书文章必须归属一个文集)。
const defaultNotebookName = "我的文章"

// maybeNewArticle 确保文章编辑器(标题框)就绪:
//
//   - 已有草稿被 /writer 自动载入 → 标题框已在,直接用;
//   - 否则点「新建文章」开一篇空白草稿;
//   - ⭐若账号**还没有任何文集**(notebook),点「新建文章」开不出编辑器(简书文章必须放进文集里,
//     2026-06-20 真站探针证实)→ 先建一个文集(见 createNotebook),下一轮再点「新建文章」。
//
// 最多重试几轮直到标题框出现。best-effort:这步不直接报错,真正"标题框未出现"由 fillTitle 兜底报。
func (p *Publisher) maybeNewArticle(page *rod.Page) {
	if _, e := page.Timeout(2 * time.Second).Element(titleSel); e == nil {
		return // 已有草稿载入,标题框就绪
	}
	for range 5 {
		p.clickClickableByText(page, "新建文章") // 点「新建文章」试开文章编辑器
		time.Sleep(1200 * time.Millisecond)
		if _, e := page.Timeout(2 * time.Second).Element(titleSel); e == nil {
			return // 文章编辑器已开
		}
		p.createNotebook(page) // 开不出多半是没文集 → 建一个,下一轮再点新建文章
	}
}

// createNotebook 建一个文集(简书文章必须归属文集,新账号无文集时发文前置):
// 点最左列「新建文集」展开内联表单 → 填默认文集名 → 点「提交」。best-effort。
//
// 真站结构(探针证实):「新建文集」(`_33Zlg`,带 fa-plus 图标 + onclick)点开后展开一个 height:0
// 折叠的 `<form>`,内含文集名 `<input>` 与「提 交」「取 消」按钮。
func (p *Publisher) createNotebook(page *rod.Page) {
	if !p.clickClickableByText(page, "新建文集") {
		return
	}
	time.Sleep(800 * time.Millisecond)
	// 填文集名(表单里的 text input:placeholder 含「文集」或 name=name)。
	res, _ := page.Eval(`() => {
		const i=[...document.querySelectorAll('input')].find(e=>e.offsetParent!==null && (/文集/.test(e.placeholder||'') || e.name==='name'));
		if(!i) return false; i.setAttribute('data-geo-nb','1'); return true;
	}`)
	if res != nil && res.Value.Bool() {
		if in, e := page.Timeout(3 * time.Second).Element(`[data-geo-nb="1"]`); e == nil {
			_ = in.Input(defaultNotebookName)
			time.Sleep(400 * time.Millisecond)
		}
	}
	p.clickClickableByText(page, "提交") // ⚠️ 按钮文字是「提 交」带空格,clickClickableByText 去空白匹配
	time.Sleep(2 * time.Second)
}

// clickClickableByText 找**去空白后**文本恰为 want、且**可点**(onclick 或 cursor:pointer)的元素,
// 真实点击(isTrusted)。
//
// 命门(真站探针证实):① 简书很多按钮文字带 CSS 间隔空格(「提 交」「取 消」)→ 比较前必须去掉
// 所有空白;② 文字在最内层 span(无 onclick),真正可点的是其外层 div(带图标 + onclick)→ 找
// 「可点」元素而非最内层叶子;③ 这些创建入口需 isTrusted 真实点击,合成 click 不可靠。
func (p *Publisher) clickClickableByText(page *rod.Page, want string) bool {
	res, _ := page.Eval(`(want) => {
		document.querySelectorAll('[data-geo-clk]').forEach(e=>e.removeAttribute('data-geo-clk'));
		const norm=s=>(s||'').replace(/\s+/g,'');
		const t=[...document.querySelectorAll('div,a,button,span')].find(e=>e.offsetParent!==null
			&& norm(e.textContent)===want
			&& (e.onclick || getComputedStyle(e).cursor==='pointer'));
		if(!t) return false;
		t.setAttribute('data-geo-clk','1');
		return true;
	}`, want)
	if res == nil || !res.Value.Bool() {
		return false
	}
	if el, e := page.Timeout(3 * time.Second).Element(`[data-geo-clk="1"]`); e == nil {
		_ = rod.Try(func() { el.ScrollIntoView() })
		_ = el.Click(proto.InputMouseButtonLeft, 1)
		return true
	}
	return false
}

// ── 标题 ────────────────────────────────────────────────────────────────

const titleSel = `input[type="text"]:not([placeholder]):not([name])`

// fillTitle 把标题填进简书标题框(没 placeholder、没 name 的那个 input,排除「新建文集」框)。
//
// 主路径用「原生 value setter + dispatch input」直接写入(JS,免疫抢焦点);校验回读不一致时
// 兜底用 rod 的 CDP InsertText(el.Input)。
func (p *Publisher) fillTitle(page *rod.Page, title string) error {
	el, err := browserkit.WaitVisibleBy(page, "css", titleSel, "", 30*time.Second)
	if err != nil {
		return fmt.Errorf("%w: 标题框未出现: %v", platform.ErrPlatformDown, err)
	}
	// 合成/JS:免疫抢焦点。用原生 value setter + dispatch('input'/'change') 直接写标题框为主路径
	// (受控框也认)。原 el.Input 走 CDP Input 域,把文本发往「前台 tab 的焦点元素」,生产无头
	// 共享浏览器多 tab + viewer 不停 bringToFront 抢前台时会落到错 tab/无焦点而静默落空;JS 走
	// Runtime.evaluate 在页面上下文同步执行,与前台/焦点无关。该 setter 原本就是回读兜底,已验证。
	_, _ = page.Eval(`(sel, t) => {
		const el = document.querySelector(sel);
		if (!el) return false;
		const proto = Object.getPrototypeOf(el);
		const desc = Object.getOwnPropertyDescriptor(proto, 'value');
		if (desc && desc.set) { desc.set.call(el, t); } else { el.value = t; }
		el.dispatchEvent(new Event('input', {bubbles:true}));
		el.dispatchEvent(new Event('change', {bubbles:true}));
		return true;
	}`, titleSel, title)
	// 回读校验;JS 主路径异常时兜底用 rod CDP InsertText(真实焦点写入)。
	if got := strings.TrimSpace(p.readTitle(page)); got != title {
		if e := el.Focus(); e == nil {
			_ = el.SelectAllText() // 选中已有内容,Input 会替换
			_ = el.Input(title)
		}
	}
	if got := strings.TrimSpace(p.readTitle(page)); got != title {
		return fmt.Errorf("%w: 标题填入校验失败 got=%q", platform.ErrUnknown, got)
	}
	return nil
}

// readTitle 读回简书标题框当前值。
func (p *Publisher) readTitle(page *rod.Page) string {
	res, err := page.Eval(`(sel) => { const el=document.querySelector(sel); return el ? (el.value||'') : ''; }`, titleSel)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// ── 正文(Kalamu) ────────────────────────────────────────────────────────

const editorSel = `div.kalamu-area[contenteditable="true"]`

// fillBody 把文章正文灌进 Kalamu 编辑器(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头的一级标题;按出现顺序拆成「文本段 / 图片段」。
//	② 文本段:`buildJianshuHTML` 把 markdown 转成 Kalamu **粘贴会保留**的降级 HTML(标题→加粗段、
//	   列表→`• `段、`**`→`<strong>`),合成 paste(text/html) 灌入 —— 零 `##`/`**`/`![` 字面。
//	③ 图片段:点工具栏图片按钮 `a.fa-picture-o` → 隐藏 file input → SetFiles → 简书上传到
//	   jianshu.io 图床;resolve 不到本地文件或上传失败整段跳过 —— 绝不在正文留 `![]()`。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) error {
	editor, err := browserkit.WaitVisibleBy(page, "css", editorSel, "", 20*time.Second)
	if err != nil {
		return fmt.Errorf("%w: Kalamu 编辑器未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := p.focusEditorEnd(page, editor); err != nil {
		return err
	}

	md := browserkit.StripLeadingTitle(article.Content)
	segs := splitBodySegments(md)

	for _, s := range segs {
		if s.isImage {
			local := resolveInlineLocal(s.imgURL, article.InlineImages)
			if local == "" {
				continue // 没有本地文件,跳过(不留外链/语法)
			}
			if err := p.uploadInlineImage(page, editor, local); err != nil {
				// 单张图失败不中断整篇,跳过即可(已确保不留字面)。
				continue
			}
			continue
		}
		// 文本段:防御性剥掉非独立成行的行内图(标准 GFM 图已被 splitBodySegments 拆成图片段),
		// 再转成 Kalamu 保留的降级 HTML 粘进去。
		clean := browserkit.StripMarkdownImages(s.md)
		html := buildJianshuHTML(clean)
		if strings.TrimSpace(html) == "" {
			continue
		}
		if err := p.pasteHTML(page, editor, html); err != nil {
			return err
		}
	}
	return nil
}

// focusEditorEnd 聚焦 Kalamu 编辑器并把 caret 移到末尾(保证粘贴/插图追加而非插到开头)。
func (p *Publisher) focusEditorEnd(page *rod.Page, editor *rod.Element) error {
	_ = editor.ScrollIntoView()
	if err := editor.Focus(); err != nil {
		_, _ = page.Eval(`(sel) => { const e=document.querySelector(sel); if(e){ e.focus(); } return !!e; }`, editorSel)
	}
	_, _ = page.Eval(`(sel) => {
		const el = document.querySelector(sel) || document.querySelector('[contenteditable="true"]');
		if (!el) return false;
		el.focus();
		try {
			const r = document.createRange();
			r.selectNodeContents(el);
			r.collapse(false);
			const s = window.getSelection();
			s.removeAllRanges();
			s.addRange(r);
		} catch(e){}
		return true;
	}`, editorSel)
	return nil
}

// pasteHTML 合成 ClipboardEvent('paste') 把一段(已降级的)HTML 喂给 Kalamu 的 contenteditable。
// 复用百家号/知乎已验证的「Object.defineProperty 强覆盖 clipboardData」技术(部分 Chromium 不让
// ctor 传 clipboardData)。
func (p *Publisher) pasteHTML(page *rod.Page, editor *rod.Element, html string) error {
	_ = p.focusEditorEnd(page, editor)
	js := `(sel, html) => {
		const ed = document.querySelector(sel) || document.activeElement;
		if (!ed) return false;
		ed.focus();
		const dt = new DataTransfer();
		try { dt.setData('text/html', html); } catch(e){}
		try { dt.setData('text/plain', ''); } catch(e){}
		const evt = new ClipboardEvent('paste', {bubbles:true, cancelable:true});
		Object.defineProperty(evt, 'clipboardData', {value: dt});
		ed.dispatchEvent(evt);
		return true;
	}`
	res, err := page.Eval(js, editorSel, html)
	if err != nil {
		return fmt.Errorf("%w: 合成 paste 正文: %v", platform.ErrUnknown, err)
	}
	if res == nil || !res.Value.Bool() {
		return fmt.Errorf("%w: 合成 paste 正文:编辑器未就绪", platform.ErrPlatformDown)
	}
	time.Sleep(300 * time.Millisecond) // 让 Kalamu 落定
	return nil
}

// ── 正文降级 HTML(纯逻辑,可单测) ─────────────────────────────────────────

var (
	mdHeadingRE  = regexp.MustCompile(`^(#{1,6})\s+(.*)$`)
	mdListItemRE = regexp.MustCompile(`^[-*+]\s+(.*)$`)
	mdBoldRE     = regexp.MustCompile(`\*\*([^*]+)\*\*`)
)

// buildJianshuHTML 把 markdown 转成 Kalamu **粘贴会保留**的降级 HTML(命门:Kalamu 粘贴把
// `<h2>`→`<p>`、`<ul><li>`→`<p>`,只留 `<b>`,故标题用加粗、列表用 `• ` 前缀呈现):
//   - `#..###### 标题`  → `<p><strong>标题</strong></p>`
//   - `- 项` / `* 项`   → `<p>• 项</p>`
//   - `**加粗**`        → `<strong>加粗</strong>`(行内,跨上述各类)
//   - 其余             → `<p>段落</p>`
//
// 全程 HTML 转义文本,绝不漏 `##`/`**`/`![` 字面。
func buildJianshuHTML(md string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(md, "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if m := mdHeadingRE.FindStringSubmatch(t); m != nil {
			b.WriteString("<p><strong>" + inlineBoldHTML(m[2]) + "</strong></p>")
			continue
		}
		if m := mdListItemRE.FindStringSubmatch(t); m != nil {
			b.WriteString("<p>• " + inlineBoldHTML(m[1]) + "</p>")
			continue
		}
		b.WriteString("<p>" + inlineBoldHTML(t) + "</p>")
	}
	return b.String()
}

// inlineBoldHTML 先 HTML 转义,再把 `**x**` 还原成 `<strong>x</strong>`(其余 markdown 标记当
// 普通文本,但本系统正文只用 ##/**/-,故足够;绝不漏 ** 字面)。
func inlineBoldHTML(s string) string {
	s = escapeHTML(s)
	return mdBoldRE.ReplaceAllString(s, "<strong>$1</strong>")
}

// ── 插图(工具栏上传) ─────────────────────────────────────────────────────

// uploadInlineImage 点工具栏图片按钮 `a.fa-picture-o`(它建隐藏 file input)→ 直接 SetFiles
// (绕系统文件框)→ 轮询编辑器里 jianshu.io CDN 图数量比上传前多 1 判完成。
//
// 命门(真站实测):合成 paste 图片 File **不上传**;必须走工具栏的 file input;按 CDN 图**计数
// 增量**判完成(对上传后整片重渲染鲁棒);只认 http 的 jianshu.io src,跳过 blob:/data: 占位。
func (p *Publisher) uploadInlineImage(page *rod.Page, editor *rod.Element, localPath string) error {
	_ = p.focusEditorEnd(page, editor)
	before := p.cdnImageCount(page)

	// 点工具栏图片按钮(合成 click;file dialog 已被 suppressFileDialog 屏蔽)。
	res, err := page.Eval(`() => {
		const b = document.querySelector('a.fa-picture-o') ||
			[...document.querySelectorAll('a,button,i')].find(e => /fa-picture-o|fa-image/i.test(String(e.className)));
		if (!b) return false;
		b.click();
		return true;
	}`)
	if err != nil || res == nil || !res.Value.Bool() {
		return fmt.Errorf("%w: 找不到工具栏图片按钮 a.fa-picture-o", platform.ErrPlatformDown)
	}

	// 等隐藏 file input 出现,直接 SetFiles。
	in, err := page.Timeout(8 * time.Second).Element(`input[type="file"][accept*="image"]`)
	if err != nil {
		return fmt.Errorf("%w: 图片 file input 未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := in.SetFiles([]string{localPath}); err != nil {
		return fmt.Errorf("%w: 插图 SetFiles: %v", platform.ErrUnknown, err)
	}

	// 轮询:编辑器里 jianshu.io CDN 图数量比上传前多 1(= 这张上传完成)。
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) {
		if p.cdnImageCount(page) > before {
			_ = p.focusEditorEnd(page, editor) // 上传后焦点/光标可能漂,重新落回编辑器末尾
			return nil
		}
		time.Sleep(800 * time.Millisecond)
	}
	return fmt.Errorf("未拿到 jianshu.io 新图(上传超时)")
}

// cdnImageCount 当前页面里 src 已是 jianshu.io CDN 的 <img> 数量(= 已上传完成的插图数)。
func (p *Publisher) cdnImageCount(page *rod.Page) int {
	res, err := page.Eval(`() => {
		let n = 0;
		document.querySelectorAll('img').forEach(im => {
			const s = im.getAttribute('src') || im.src || '';
			if (s.startsWith('http') && /jianshu\.io/i.test(s)) n++;
		});
		return n;
	}`)
	if err != nil || res == nil {
		return 0
	}
	return res.Value.Int()
}

// ── 发布 ────────────────────────────────────────────────────────────────

// findPublishButton 找「发布文章」入口元素(优先 a[data-action="publicize"],回退文本匹配),
// 标记 data-geo-publish 供合成点击。
func (p *Publisher) findPublishButton(page *rod.Page, timeout time.Duration) (*rod.Element, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			let b = document.querySelector('a[data-action="publicize"]');
			if (!b || b.offsetParent===null) {
				b = [...document.querySelectorAll('a,button,[role="button"]')].find(x=>{
					const t=(x.textContent||'').trim();
					return x.offsetParent!==null && (t==='发布文章' || t==='发布');
				});
			}
			if (!b) return false;
			b.setAttribute('data-geo-publish','1');
			return true;
		}`)
		if err == nil && res != nil && res.Value.Bool() {
			if el, e := page.Element(`[data-geo-publish="1"]`); e == nil {
				return el, nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return nil, fmt.Errorf("未找到「发布文章」按钮")
}

// clickPublishAndExtract 点「发布文章」→ 判未绑手机 → 点「直接发布」→ 检测成功/被拒 → 抓 slug。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, beforeFinalSubmit func(step, submitState string) error) (url, slug string, err error) {
	_, err = p.findPublishButton(page, 15*time.Second)
	if err != nil {
		return "", "", fmt.Errorf("%w: 发布按钮未出现: %v", platform.ErrPlatformDown, err)
	}
	p.dismissOverlays(page) // 清掉可能挡住发布按钮的引导/活动浮层
	// final_submit_started 已持久化；只允许这一个既定 JS 点击路径。
	// Eval 异常可能发生在浏览器已派发 click 之后，绝不能再改走 Rod 点击。
	if err := dispatchFinalClickOnce(func() (bool, error) {
		res, evalErr := page.Eval(`() => { const b=document.querySelector('[data-geo-publish="1"]'); if(b){ b.click(); return true;} return false; }`)
		return evalErr == nil && res != nil && res.Value.Bool(), evalErr
	}); err != nil {
		return "", "", err
	}

	// 点发布后弹窗:A) 发布选择(直接发布/定时发布) B) 未绑手机占位框。
	time.Sleep(1500 * time.Millisecond)
	// 未绑手机/微信的账号点发布会弹门禁(简书规定公开发文须先绑手机+微信),人工补绑后才能发
	// → 判 ErrAccountBanned。
	if p.bindPhoneGate(page) {
		return "", "", fmt.Errorf("%w: 简书账号未绑定手机号/微信,需登录简书在「设置-账号绑定」补绑手机号+微信后才能公开发文", platform.ErrAccountBanned)
	}
	// 「直接发布」是同一次最终提交的 continuation，也只能选择并点击一次。
	if _, err := p.clickByTextsWithCheckpoint(page, 6*time.Second, beforeFinalSubmit, "直接发布"); err != nil {
		return "", "", err
	}

	// 轮询发布结果:简书发布后编辑器 URL 不跳,靠「发布成功」toast + 抓 /p/<slug> 链接。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 60*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			// 超时前再看一眼是否其实成功了(toast 已过)。
			if has, _, _ := page.HasR("*", `发布成功|成功发布`); has {
				if u, s := p.extractArticleURL(page); u != "" {
					return u, s, nil
				}
				return p.HomeURL, "", nil // 成功但抓不到直链,返回创作中心作线索
			}
			return "", "", fmt.Errorf("%w: 点发布后未检测到成功信号(可能仍在处理)", platform.ErrUnknown)
		default:
		}

		// 验证码冒出来(绝不模拟)。
		if has, _, _ := page.HasR("*", `安全验证|请完成验证|拖动滑块`); has {
			return "", "", fmt.Errorf("%w: 发布前后出现验证码,需人工处理", platform.ErrCaptcha)
		}
		// 被平台拒(风控/违规→封号语义;频控→限流)。
		if has, _, _ := page.HasR("*", `账号异常|账号违规|存在风险`); has {
			return "", "", fmt.Errorf("%w: 简书风控拦截", platform.ErrAccountBanned)
		}
		if has, _, _ := page.HasR("*", `操作过于频繁|请稍后再试`); has {
			return "", "", fmt.Errorf("%w: 简书操作过于频繁(限流)", platform.ErrRateLimit)
		}

		// 成功:出现「发布成功」toast → 从 DOM 抓 /p/<slug> 链接。
		if has, _, _ := page.HasR("*", `发布成功|成功发布`); has {
			if u, s := p.extractArticleURL(page); u != "" {
				return u, s, nil
			}
			// 成功但暂时抓不到 slug,稍等一拍再抓一次。
			time.Sleep(1 * time.Second)
			if u, s := p.extractArticleURL(page); u != "" {
				return u, s, nil
			}
			return p.HomeURL, "", nil
		}
		time.Sleep(1 * time.Second)
	}
}

// bindPhoneGate 判定「未绑手机」占位弹窗(同时出现「绑定手机」「手机号」文案)。
func (p *Publisher) bindPhoneGate(page *rod.Page) bool {
	body := p.bodyText(page, 5000)
	return strings.Contains(body, "绑定手机") && strings.Contains(body, "手机号")
}

// slugRE 抓 /p/<slug>(简书 slug 为字母数字)。
var slugRE = regexp.MustCompile(`/p/([A-Za-z0-9]+)`)

// extractArticleURL 从页面里任一 a[href*="/p/"] 抽文章 slug,拼规范公开链接。
// 抓不到返回空串(发文已成功,链接可稍后补)。
func (p *Publisher) extractArticleURL(page *rod.Page) (url, slug string) {
	res, err := page.Eval(`() => {
		for (const a of document.querySelectorAll('a[href*="/p/"]')) {
			const h = a.href || a.getAttribute('href') || '';
			if (/\/p\/[A-Za-z0-9]+/.test(h)) return h;
		}
		return '';
	}`)
	if err != nil || res == nil {
		return "", ""
	}
	h := res.Value.Str()
	if m := slugRE.FindStringSubmatch(h); m != nil {
		return articleURLBase + "/p/" + m[1], m[1]
	}
	return "", ""
}

// waitAutoSaved best-effort 等草稿自动保存指示(页面文本「已保存」),给 dry-run 用。
func (p *Publisher) waitAutoSaved(page *rod.Page, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if has, _, _ := page.HasR("*", `已保存`); has {
			return
		}
		time.Sleep(600 * time.Millisecond)
	}
}

// clickByTexts 在 timeout 内找到首个可见、文本前缀命中 texts 之一的按钮/可点元素并点击
// (best-effort,点到即返回)。取最内层匹配,避免点到只含该文字的祖先容器。
func (p *Publisher) clickByTexts(page *rod.Page, timeout time.Duration, texts ...string) (bool, error) {
	return p.clickByTextsWithCheckpoint(page, timeout, nil, texts...)
}

func (p *Publisher) clickByTextsWithCheckpoint(page *rod.Page, timeout time.Duration, beforeFinalSubmit func(step, submitState string) error, texts ...string) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		// ⚠️ 必须 rod **真实点击**(isTrusted):简书「新建文章」入口需真实手势才打得开编辑器。
		// 2026-06-20 真站探针证实——账号无草稿时 /writer 停在空态「新建文章/没有更多文章了」,
		// 标题框根本不渲染,必须点「新建文章」才开编辑器;**合成 click 点不开** → 标题框永不出现
		// →「标题框未出现」失败(本轮误转合成导致的回归,已回退)。定位逻辑(最内层叶子匹配)不变,
		// 只把「点」从合成换回真实。「直接发布」同走真实点击(本就跑通)。
		res, err := page.Eval(`(texts) => {
			document.querySelectorAll('[data-geo-click]').forEach(e=>e.removeAttribute('data-geo-click'));
			const all=[...document.querySelectorAll('button,[role="button"],a,span,div')];
			const matches=all.filter(b=>{
				if(b.offsetParent===null) return false;
				if(b.disabled||/\bdisabled\b/i.test(String(b.className))) return false;
				const t=(b.textContent||'').trim();
				return t && t.length<=12 && texts.some(x=>t.startsWith(x));
			});
			const leaf=matches.find(b=>!matches.some(o=>o!==b && b.contains(o)));
			const target=leaf||matches[0];
			if(!target) return false;
			target.setAttribute('data-geo-click','1');
			return true;
		}`, texts)
		if err == nil && res != nil && res.Value.Bool() {
			if el, e := page.Element(`[data-geo-click="1"]`); e == nil {
				if beforeFinalSubmit != nil {
					if err := beforeFinalSubmit("确认简书最终发布", "final_submit_continuation"); err != nil {
						return false, err
					}
				}
				err := dispatchContinuationClickOnce(func() error {
					return el.Click(proto.InputMouseButtonLeft, 1)
				})
				return err == nil, err
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	// Some account variants publish directly without a confirmation dialog.
	// Absence is therefore not an error; the result loop remains authoritative.
	return false, nil
}

func dispatchFinalClickOnce(click func() (bool, error)) error {
	ok, err := click()
	if err != nil {
		return fmt.Errorf("%w: 简书最终发布点击结果不确定，禁止再次点击: %v", platform.ErrUnknown, err)
	}
	if !ok {
		return fmt.Errorf("%w: 简书最终发布点击未获明确派发回执，禁止再次点击", platform.ErrUnknown)
	}
	return nil
}

func dispatchContinuationClickOnce(click func() error) error {
	if err := click(); err != nil {
		return fmt.Errorf("%w: 简书发布确认点击结果不确定，禁止再次点击: %v", platform.ErrUnknown, err)
	}
	return nil
}

// ── 纯逻辑辅助(可单测) ───────────────────────────────────────────────────

// bodySegment 正文里的一段:文本段(md 待转 HTML)或图片段(原始 URL)。
type bodySegment struct {
	isImage bool
	md      string // 文本段的 markdown(保留多行结构)
	imgURL  string // 图片段的原始 URL
}

// imageLineRE 整行只有一张 markdown 图片 ![alt](url)(允许前后空白)。
var imageLineRE = regexp.MustCompile(`^\s*!\[[^\]]*\]\(([^)\s]+)\)\s*$`)

// splitBodySegments 按出现顺序把正文拆成「文本段 / 图片段」:整行单图的拆成图片段,
// 其余连续文本行并成一个文本段(保留行内换行)。
func splitBodySegments(md string) []bodySegment {
	var segs []bodySegment
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			segs = append(segs, bodySegment{md: strings.Join(buf, "\n")})
			buf = buf[:0]
		}
	}
	for ln := range strings.SplitSeq(md, "\n") {
		if m := imageLineRE.FindStringSubmatch(ln); m != nil {
			flush()
			segs = append(segs, bodySegment{isImage: true, imgURL: m[1]})
			continue
		}
		buf = append(buf, ln)
	}
	flush()
	return segs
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

// escapeHTML 极简转义,防文本里的 < & " 破坏 paste 的 HTML 字符串。
func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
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
