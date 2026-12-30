// Package zhihu 知乎专栏自媒体浏览器发文适配器(每平台专用 Go publisher,仿旧
// Python worker/geo_worker/publishers/zhihu.py)。
//
// 编辑器形态(2026 真站 explore 实测,与百家号差异很大):
//   - 后台:zhuanlan.zhihu.com/write(SPA;登录态强信号 = cookie 里的 z_c0)。
//   - 标题:原生 textarea.Input(placeholder「请输入标题（最多 100 个字）」),
//     ≤100 字硬限,直接 InsertText 注入即可(非富文本)。
//   - 正文:**Draft.js**(.public-DraftEditor-content)。命门:Draft.js 的内容在
//     EditorState model 里,**直接改 DOM innerHTML 不认**(playbook 跨平台命门 4)。
//     必须走 Draft.js 自己的 input/paste pipeline:本包默认用「合成 paste(text/html)」
//     把 goldmark 渲染好的 HTML 喂进去(复用百家号已验证的合成 ClipboardEvent 技术,
//     Draft.js 的 editOnPaste 走 convertFromHTML → 真 h2/strong/ul 块,不漏 ## / **),
//     插图单独走工具栏上传(见下)。BodyMode="plain" 时退化为真键盘 InsertText 纯文本。
//   - 插图:正文工具栏 [aria-label="图片"] 按钮 → 知乎页内 JS 建一个隐藏
//     input[type=file][accept*=image] 并 input.click() 拉系统文件框 → 我们**直接对该
//     隐藏 input SetFiles**(CDP DOM.setFileInputFiles,绕开系统文件框;并预先把
//     HTMLInputElement.prototype.click 对 file 类型置空,防有头模式弹原生框卡住)。
//     知乎页内 JS 自己算 md5 → POST api.zhihu.com/images 拿 OSS 签名 → PUT 到
//     zhihu-pics-upload.zhimg.com → Draft.js 在光标处插入 <figure><img>。我们**轮询
//     编辑器里新出现的 figure 且 img.src 已是 http(zhimg CDN)**判上传完成(同百家号
//     "读 DOM 不抓 CDP 网络包"的取向);失败的图整段跳过,绝不在正文留 ![]() 字面。
//   - 封面:知乎封面是可选的「添加封面」,旧 Python 未实现;真站入口/确认时序未校准
//     (实测会弹关不掉的 modal、可能把封面误插进正文),故 EnableCover 默认 false。
//   - 加粗(真站实测):goldmark 出的 <strong> 经 paste 被知乎 Draft.js 规范化成
//     <span style="font-weight:bold">(不是 <strong> 标签),加粗有效;数字 font-weight:700
//     不认,必须 bold 关键字 / <strong> / <b>。所以正文加粗用默认 <strong> 即可。
//   - 发布:button.Button--primary 文案「发布」(初始 disabled,填完才启用);点之前
//     先 remove .Modal-backdrop(透明遮罩拦 pointer,**别碰 .Modal-wrapper**——二次
//     确认弹窗也用它);成功 = 跳转到 zhuanlan.zhihu.com/p/<id>。
//
// 风控:z_c0 缺失 = ErrLoginRequired;跳 signin = ErrLoginRequired;captcha 三重信号
// (URL/text/DOM)= ErrCaptcha(**绝不模拟拖拽滑块**);封禁文案 = ErrAccountBanned。
package zhihu

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// Code 平台内部唯一标识。
const Code = "zhihu"

// 默认线上 URL(测试可通过字段覆盖指向本地假编辑器)。
const (
	defaultWriteURL = "https://zhuanlan.zhihu.com/write"
	defaultHomeURL  = "https://www.zhihu.com/"
	// 文章公开链接前缀:发布成功后跳转 zhuanlan.zhihu.com/p/<id>。
	articleURLPrefix = "https://zhuanlan.zhihu.com/p/"
)

// 标题硬限(知乎:最多 100 个字)。
const titleMaxLen = 100

// BodyMode 正文灌入方式。
const (
	// bodyModePaste 默认:合成 paste(text/html) 把 goldmark HTML 喂进 Draft.js
	// (真 h2/strong/ul,不漏 markdown 字面)。复用百家号已验证的合成 ClipboardEvent。
	bodyModePaste = "paste"
	// bodyModePlain 退化:真键盘 InsertText 纯文本(markdown 标记剥成可读文字,
	// 保证零字面泄漏但无富文本格式)。真站校准发现 paste 不被 Draft.js 接受时切这个。
	bodyModePlain = "plain"
)

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher 知乎适配器。
type Publisher struct {
	deps platform.Deps

	// WriteURL/HomeURL 默认线上,测试覆盖成本地假编辑器服务地址。
	WriteURL string
	HomeURL  string

	// BodyMode 正文灌入方式(paste/plain),默认 paste。
	BodyMode string

	// EnableCover 是否尝试上传文章封面,**默认 true**(2026-06-13 真站校准 + 真发验证通过:
	// uploadCover 改直接 SetFiles 常驻 input.UploadPicture-input,不点 tile/不弹系统框/不裁剪/不污染正文)。
	// 仍受 Run 里 `EnableCover && CoverLocalPath!=""` 双门禁:无封面图的文章不触发;失败只记 step 不挡发布。
	EnableCover bool
}

// New 构造一个知乎 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:        deps,
		WriteURL:    defaultWriteURL,
		HomeURL:     defaultHomeURL,
		BodyMode:    bodyModePaste,
		EnableCover: true,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "知乎" }

// Login 知乎无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入(必须含 z_c0)。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: 知乎请用 Cookie-Editor 导入 cookie(必须含 z_c0)", platform.ErrUnsupported)
}

// CheckHealth 打开首页,判断是否被踢到 signin / 是否还有 z_c0,推断登录态。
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
	if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "/signin") {
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 signin,cookie 已失效", QuotaLeft: -1}, nil
	}
	// 封禁文案优先(被封时首页也可能不跳 signin)。
	if hit := p.banHit(page); hit != "" {
		return platform.HealthReport{OK: false, Status: "banned", Note: "疑似封禁:" + hit, QuotaLeft: -1}, nil
	}
	return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: 知乎 stats 未实现", platform.ErrUnsupported)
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

	// 0) 标题硬限预检(知乎服务端也会拒,提前 fail-fast)。
	if n := len([]rune(strings.TrimSpace(article.Title))); n == 0 || n > titleMaxLen {
		return platform.PublishResult{}, fmt.Errorf("%w: 标题长度 %d 不合法(1~%d 字)", platform.ErrContentRejected, n, titleMaxLen)
	}
	// 0b) 有传 cookie 时强制校验 z_c0(知乎登录令牌);交互式登录场景 account 不带
	// cookie(登录态已在浏览器上下文),此时跳过预检。
	if len(account.Cookies.Cookies) > 0 && !hasZC0(account.Cookies) {
		return platform.PublishResult{}, fmt.Errorf("%w: cookie 缺 z_c0(没在登录态导出或没勾全)", platform.ErrLoginRequired)
	}

	// 1) 注入登录态(发文前还原 cookie)。
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 注入 cookie: %v", platform.ErrLoginRequired, err)
	}
	step("打开编辑器")
	if err := page.Navigate(p.WriteURL); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开编辑器: %v", platform.ErrPlatformDown, err)
	}
	// 知乎 /write 是 SPA,导航后可能再客户端跳转;容忍 WaitLoad 报错,以关键元素出现为准。
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })

	// 2) 早期风控判定(cookie 不认会跳 signin;环境异常会出验证码;封号有文案)。
	if err := p.guardLoginAndRisk(page); err != nil {
		return platform.PublishResult{}, err
	}
	// 预防有头模式下工具栏上传弹原生文件框卡死:屏蔽 file input 的程序化 .click()
	// (我们一律用 SetFiles 灌文件,不需要真打开系统文件框)。
	p.suppressFileDialog(page)

	// 3) 标题(原生 textarea,InsertText 注入)。
	step("填标题")
	if err := p.fillTitle(page, article.Title); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 封面(可选,默认关;真站入口未校准,见 EnableCover 注释)。
	if p.EnableCover && article.CoverLocalPath != "" {
		step("上传封面")
		if err := p.uploadCover(page, article.CoverLocalPath); err != nil {
			// 知乎封面非强制,失败只记 step 不中断。
			step("封面上传失败(跳过):" + err.Error())
		}
	}

	// 5) 正文 + 内嵌图(Draft.js)。
	step("填正文与插图")
	uploaded, err := p.fillBody(page, article)
	if err != nil {
		return platform.PublishResult{}, err
	}

	// 6) 发布前 settle:等"含全部插图的内容彻底落定 + 知乎自动保存进草稿"再发布。
	// 命门(真发踩坑):fillBody 返回的瞬间最后一张图(常在文末)虽已是 CDN src,但其
	// Draft.js entity 可能还没被 autosave 序列化进草稿——知乎发布的是"最近一次自动保存
	// 的草稿",此时点发布会把文末图丢掉(真发实测 3 张图只存了 2 张)。dry-run 旧路径
	// 恰好等过草稿保存所以 figure 数恒对,真发旧路径 fillBody 后立刻点发布才暴露丢图。
	// settle 对 dry-run/真发同样生效,消除两条路径的差异。
	p.settleBeforePublish(page, uploaded)

	// dry-run 到此为止:只验证发布按钮还在,不真发。
	if opts.DryRun {
		if _, err := p.waitPublishButton(page, 15*time.Second); err != nil {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到可用的发布按钮: %v", platform.ErrPlatformDown, err)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if err := checkpointFinalSubmit(opts); err != nil {
		return platform.PublishResult{}, err
	}
	url, id, err := p.clickPublishAndExtract(page, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("完成")
	return platform.PublishResult{URL: url, PlatformPostID: id, PublishedAt: time.Now()}, nil
}

func checkpointFinalSubmit(opts platform.PublishOpts) error {
	if opts.BeforeFinalSubmit == nil {
		return fmt.Errorf("%w: 缺少知乎最终提交检查点回调，已阻止真实发布", platform.ErrPlatformDown)
	}
	return opts.BeforeFinalSubmit("提交知乎最终发布", "final_submit_started")
}

// ── 风控 ────────────────────────────────────────────────────────────────

var (
	captchaURLRE  = regexp.MustCompile(`(?i)captcha|unhuman|/account/unhuman|challenge`)
	captchaTextRE = regexp.MustCompile(`环境异常|完成验证|请完成下方验证|拖动滑块|向右滑动完成验证|您当前的网络存在异常|系统检测到当前`)
	banTextRE     = regexp.MustCompile(`账号已被封禁|账号被冻结|你的账号已停用|因违反知乎社区规范|禁止登录|账号异常`)
)

// guardLoginAndRisk 在打开 /write 后做登录态 + 风控判定:
// 跳 signin → ErrLoginRequired;captcha 三重信号 → ErrCaptcha;封禁文案 → ErrAccountBanned。
func (p *Publisher) guardLoginAndRisk(page *rod.Page) error {
	if info, _ := page.Info(); info != nil {
		u := info.URL
		if strings.Contains(u, "/signin") || strings.Contains(u, "/login") {
			return fmt.Errorf("%w: 被重定向到登录页(cookie 不被认)", platform.ErrLoginRequired)
		}
		if captchaURLRE.MatchString(u) {
			return fmt.Errorf("%w: URL 命中验证码(%s),需人工介入,绝不自动拖滑块", platform.ErrCaptcha, u)
		}
	}
	if hit := p.captchaHit(page); hit != "" {
		return fmt.Errorf("%w: 命中验证码信号(%s),需人工介入", platform.ErrCaptcha, hit)
	}
	if hit := p.banHit(page); hit != "" {
		return fmt.Errorf("%w: 命中封禁信号(%s)", platform.ErrAccountBanned, hit)
	}
	return nil
}

// captchaHit 检测验证码 DOM/文本信号,命中返回信号描述,否则空串。
func (p *Publisher) captchaHit(page *rod.Page) string {
	res, err := browserkit.EvalScript(page, `() => {
		const sels = ["[class*='Captcha']","[class*='captcha']",".SecuritySlider","[class*='SecurityCheck']"];
		for (const s of sels) { if (document.querySelector(s)) return 'dom:'+s; }
		return '';
	}`)
	if err == nil && res != nil {
		if s := res.Value.Str(); s != "" {
			return s
		}
	}
	if has, _, _ := page.HasR("body", captchaTextRE.String()); has {
		return "text"
	}
	return ""
}

// banHit 检测封禁文案,命中返回文案,否则空串。
func (p *Publisher) banHit(page *rod.Page) string {
	if has, el, _ := page.HasR("body", banTextRE.String()); has && el != nil {
		if t, err := el.Text(); err == nil {
			if m := banTextRE.FindString(t); m != "" {
				return m
			}
		}
		return "ban"
	}
	return ""
}

// ── 标题 ────────────────────────────────────────────────────────────────

// fillTitle 把标题注入原生 textarea(知乎:textarea.Input,placeholder 含「标题」)。
func (p *Publisher) fillTitle(page *rod.Page, title string) error {
	el, err := p.titleInput(page, 30*time.Second)
	if err != nil {
		return fmt.Errorf("%w: 标题框未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := el.Focus(); err != nil {
		return fmt.Errorf("%w: focus 标题: %v", platform.ErrUnknown, err)
	}
	// 选中已有内容再 InsertText 覆盖(防重跑残留)。
	_ = el.SelectAllText()
	if err := page.InsertText(title); err != nil {
		return fmt.Errorf("%w: 注入标题: %v", platform.ErrUnknown, err)
	}
	return nil
}

// titleInput 定位标题输入框:优先 textarea.Input,回退 placeholder 含「标题」的 textarea。
func (p *Publisher) titleInput(page *rod.Page, timeout time.Duration) (*rod.Element, error) {
	if el, err := browserkit.WaitVisibleBy(page, "css", "textarea.Input", "", timeout); err == nil {
		return el, nil
	}
	return browserkit.WaitVisibleBy(page, "css", `textarea[placeholder*="标题"]`, "", 3*time.Second)
}

// ── 正文(Draft.js) ──────────────────────────────────────────────────────

// fillBody 把文章正文灌进 Draft.js 编辑器(保证发出去是排版正确的图文,不漏 markdown 字面),
// 返回成功落定的插图数(供发布前 settle 核对):
//
//	① 标题已单独填,去掉正文开头的一级标题;按出现顺序拆成「文本段 / 图片段」。
//	② 文本段:bodyModePaste 默认用 goldmark 渲染成 HTML 再合成 paste(text/html) 喂
//	   Draft.js(走 editOnPaste → 真 h2/strong/ul);bodyModePlain 退化为 InsertText 纯文本。
//	③ 图片段:走正文工具栏上传(知乎页内 JS 做 OSS 签名),Draft.js 在光标处插 figure;
//	   resolve 不到本地文件或上传失败的整段跳过——绝不在正文留 ![]() 外链/语法。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) (uploaded int, err error) {
	editor, err := p.bodyEditor(page, 20*time.Second)
	if err != nil {
		return 0, fmt.Errorf("%w: Draft.js 编辑器未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := p.focusEditor(page, editor); err != nil {
		return 0, err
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
			uploaded++ // 成功落定一张 CDN 图(发布前 settle 据此核对数量)
			continue
		}
		// 文本段。
		if strings.TrimSpace(s.md) == "" {
			continue
		}
		if p.BodyMode == bodyModePlain {
			if err := p.typePlain(page, editor, markdownToPlainText(s.md)); err != nil {
				return uploaded, err
			}
		} else {
			// 防御:文本段里若混着非独立成行的行内图(![](url)),它走不了工具栏上传,
			// 先剥掉,绝不让外链 <img> 被 paste 进正文(标准 GFM 图都是独立行,已被
			// splitBodySegments 拆成图片段,这里基本只兜底极端情况)。
			html := browserkit.RenderMarkdownToHTML(browserkit.StripMarkdownImages(s.md))
			if strings.TrimSpace(html) == "" {
				continue
			}
			if err := p.pasteHTML(page, editor, html); err != nil {
				return uploaded, err
			}
		}
	}
	return uploaded, nil
}

// bodyEditor 定位 Draft.js 正文编辑器。
func (p *Publisher) bodyEditor(page *rod.Page, timeout time.Duration) (*rod.Element, error) {
	return browserkit.WaitVisibleBy(page, "css", ".public-DraftEditor-content", "", timeout)
}

// focusEditor 点击并 focus Draft.js 编辑器,确保 caret 落在里面。
func (p *Publisher) focusEditor(page *rod.Page, editor *rod.Element) error {
	_ = editor.ScrollIntoView()
	if err := editor.Focus(); err != nil {
		// Focus 失败再用合成 click 兜底(Draft.js 的 contenteditable)。
		_, _ = browserkit.EvalScript(page, `() => { const e=document.querySelector('.public-DraftEditor-content'); if(e){ e.focus(); } return !!e; }`)
	}
	return nil
}

// pasteHTML 合成 ClipboardEvent('paste') 把一段 HTML 喂给 Draft.js(走 editOnPaste,
// 真转成 h2/strong/ul 块)。复用百家号已验证的「Object.defineProperty 强覆盖
// clipboardData」技术(部分 Chromium 不让 ctor 传 clipboardData)。
func (p *Publisher) pasteHTML(page *rod.Page, editor *rod.Element, html string) error {
	_ = editor.Focus()
	js := `(html) => {
		const ed = document.querySelector('.public-DraftEditor-content') || document.activeElement;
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
	res, err := page.Eval(js, html)
	if err != nil {
		return fmt.Errorf("%w: 合成 paste 正文: %v", platform.ErrUnknown, err)
	}
	if res == nil || !res.Value.Bool() {
		return fmt.Errorf("%w: 合成 paste 正文:编辑器未就绪", platform.ErrPlatformDown)
	}
	time.Sleep(200 * time.Millisecond) // 让 Draft.js reducer 落定
	return nil
}

// typePlain 真键盘 InsertText 把纯文本逐段灌进 Draft.js,段间 Enter(bodyModePlain 用)。
func (p *Publisher) typePlain(page *rod.Page, editor *rod.Element, text string) error {
	_ = editor.Focus()
	lines := strings.Split(text, "\n")
	for i, ln := range lines {
		if ln != "" {
			if err := page.InsertText(ln); err != nil {
				return fmt.Errorf("%w: 输入正文: %v", platform.ErrUnknown, err)
			}
		}
		if i < len(lines)-1 {
			if err := page.Keyboard.Type(input.Enter); err != nil {
				return fmt.Errorf("%w: 正文换行: %v", platform.ErrUnknown, err)
			}
		}
	}
	// 段末补一个 Enter,让后续段/图另起。
	_ = page.Keyboard.Type(input.Enter)
	return nil
}

// ── 插图(工具栏上传) ─────────────────────────────────────────────────────

// uploadInlineImage 走知乎正文工具栏图片上传:点 [aria-label="图片"] → 知乎页内 JS
// attach 隐藏 input[type=file] → 直接 SetFiles(绕系统文件框)→ 轮询编辑器里新出现的
// figure 且 img.src 已是 http(zhimg CDN)判完成。失败返回 error(由 fillBody 跳过该图)。
func (p *Publisher) uploadInlineImage(page *rod.Page, editor *rod.Element, localPath string) error {
	_ = p.focusEditor(page, editor)
	beforeN := p.uploadedImageCount(page)

	// 点工具栏「图片」按钮(合成 click,React 委托能收到;file dialog 已被 suppress)。
	res, err := browserkit.EvalScript(page, `() => {
		const b = document.querySelector('[aria-label="图片"]') ||
			[...document.querySelectorAll('button,[role="button"],span,div')].find(e => (e.getAttribute && e.getAttribute('aria-label'))==='图片');
		if (!b) return false;
		b.click();
		return true;
	}`)
	if err != nil || res == nil || !res.Value.Bool() {
		return fmt.Errorf("%w: 找不到工具栏「图片」按钮", platform.ErrPlatformDown)
	}

	// 等知乎 attach 出 image 文件输入,直接 SetFiles。
	in, err := page.Timeout(8 * time.Second).Element(`input[type="file"][accept*="image"]`)
	if err != nil {
		return fmt.Errorf("%w: 图片文件输入未 attach: %v", platform.ErrPlatformDown, err)
	}
	if err := in.SetFiles([]string{localPath}); err != nil {
		return fmt.Errorf("%w: 插图 SetFiles: %v", platform.ErrUnknown, err)
	}

	// 轮询:编辑器里"已落定 CDN 图"数量比上传前多 1(知乎 OSS PUT 完成、Draft.js 把
	// figure 的 img 换成 zhimg CDN 真 URL)。知乎自动化场景 CDN 同步偶发要 60-90s,给足超时。
	if err := p.waitImageUploaded(page, beforeN, 90*time.Second); err != nil {
		return err
	}
	_ = p.focusEditor(page, editor) // 上传后焦点会跑到工具栏,重新 focus 编辑器
	return nil
}

// uploadedImageCount 当前编辑器里"已落定 CDN 的图"数量(= 上传完成的插图数)。
//
// 按图计数(不按 figure),避免 <figure><img> 被双重统计;src 取 src/data-original/
// data-actual-src 任一为 http(知乎懒加载可能把真 URL 放 data-original)。优先数
// figure 内的图;没有 figure 包裹时回退数裸 img。正文文本段不含外链图(已 strip),
// 故这里数到的就是工具栏上传成功的插图。
func (p *Publisher) uploadedImageCount(page *rod.Page) int {
	res, err := browserkit.EvalScript(page, `() => {
		const root = document.querySelector('.public-DraftEditor-content') || document.body;
		const httpSrc = (im) => {
			const s = (im.getAttribute('src')||im.getAttribute('data-original')||im.getAttribute('data-actual-src')||'');
			return s.startsWith('http');
		};
		let n = 0;
		root.querySelectorAll('figure').forEach(f => { const im=f.querySelector('img'); if (im && httpSrc(im)) n++; });
		if (n === 0) { root.querySelectorAll('img').forEach(im => { if (httpSrc(im)) n++; }); }
		return n;
	}`)
	if err != nil || res == nil {
		return 0
	}
	return res.Value.Int()
}

// waitImageUploaded 轮询直到编辑器里"已落定 CDN 图"数量超过 beforeN(=上传成功)。
func (p *Publisher) waitImageUploaded(page *rod.Page, beforeN int, timeout time.Duration) error {
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), timeout)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			return fmt.Errorf("%w: 插图上传超时(没出现新的 CDN 图)", platform.ErrPlatformDown)
		default:
		}
		if p.uploadedImageCount(page) > beforeN {
			return nil
		}
		time.Sleep(800 * time.Millisecond)
	}
}

// suppressFileDialog 屏蔽 file input 的程序化 .click()(知乎工具栏会 input.click() 拉
// 系统文件框,有头模式会卡)。我们一律 SetFiles 灌文件,不需要真打开系统框。
func (p *Publisher) suppressFileDialog(page *rod.Page) {
	_, _ = browserkit.EvalScript(page, `() => {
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

// ── 封面(可选,best-effort) ─────────────────────────────────────────────

// uploadCover 知乎文章封面上传(2026-06-13 ZHIHU_PROBE_COVER 真站校准):
//
// 封面入口=/write 底部「发布设置」区块的「添加文章封面」虚线框,内含**常驻隐藏 input.UploadPicture-input**
// (accept=.jpeg/.jpg/.png)。**直接对它 SetFiles 即可**(不必点 tile、不弹系统「选择文件」框、不弹裁剪框、
// 不污染正文——探针实测正文图数 0→0)。完成信号=DraftEditor 之外出现知乎 CDN(zhimg)封面预览图。
// 注:本步在 fillBody 之前跑(Run 里 标题→封面→正文),故此刻正文还没图,DraftEditor 外的 zhimg 图=封面。
func (p *Publisher) uploadCover(page *rod.Page, coverPath string) error {
	// 滚到底让「发布设置」(含封面框)渲染(知乎 /write 底部内联区块,首屏可能在视口外)。
	_, _ = page.Eval(`() => window.scrollTo(0, document.body.scrollHeight)`)
	time.Sleep(600 * time.Millisecond)
	in, err := page.Timeout(8 * time.Second).Element(`input.UploadPicture-input`)
	if err != nil {
		return fmt.Errorf("%w: 封面专用输入框(input.UploadPicture-input)未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := in.SetFiles([]string{coverPath}); err != nil {
		return fmt.Errorf("%w: 封面 SetFiles: %v", platform.ErrUnknown, err)
	}
	// 等封面上传完成:DraftEditor 之外出现知乎 CDN(zhimg)预览图(本步在 fillBody 前,正文尚无图)。
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		r, _ := page.Eval(`() => [...document.querySelectorAll('img')].some(i => { const s=i.src||i.getAttribute('src')||''; return /zhimg\.com/.test(s) && !i.closest('.public-DraftEditor-content'); })`)
		if r != nil && r.Value.Bool() {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	// 超时也不报错:封面非强制,可能 CDN 预览延迟(知乎服务端已收到 SetFiles 的图)。
	return nil
}

// ── 发布 ────────────────────────────────────────────────────────────────

// waitPublishButton 轮询拿到底部栏可用的「发布」主按钮并标记 data-geo-publish。
//
// 真站命门(2026-06-07 explore 实测):① 知乎按钮文案带**零宽空格前缀**(U+200B 等),
// 必须归一化后比较,否则 `startsWith('发布')` 全落空;② 底部栏同时有「发布设置」toggle
// (展开设置面板,点它**不发布**)和「发布」主按钮,必须**严格等于"发布"**排除"发布设置",
// 并优先 Button--primary(底部右下角蓝色那个)。首轮真发卡死就是误点了"发布设置"。
func (p *Publisher) waitPublishButton(page *rod.Page, timeout time.Duration) (*rod.Element, error) {
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), timeout)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			return nil, fmt.Errorf("发布按钮一直不可用(没填够内容?)")
		default:
		}
		res, _ := browserkit.EvalScript(page, `() => {
			const norm = s => (s||'').split('').filter(c=>{const x=c.charCodeAt(0);return x!==0x200B&&x!==0x200C&&x!==0x200D&&x!==0xFEFF;}).join('').trim();
			const enabled = e => !(e.disabled || e.getAttribute('aria-disabled')==='true' || /\bis-disabled\b/i.test(String(e.className)));
			const cands = [...document.querySelectorAll('button,[role="button"]')]
				.filter(e => e.offsetParent!==null && norm(e.textContent)==='发布' && enabled(e));
			// 优先底部主发布按钮 Button--primary;退而取首个严格"发布"按钮。
			const b = cands.find(e => /Button--primary/.test(String(e.className))) || cands[0];
			if (!b) return false;
			b.setAttribute('data-geo-publish','1');
			return true;
		}`)
		if res != nil && res.Value.Bool() {
			if el, e := page.Element(`[data-geo-publish="1"]`); e == nil {
				return el, nil
			}
		}
		time.Sleep(600 * time.Millisecond)
	}
}

// removeModalBackdrop 移除知乎透明遮罩 .Modal-backdrop(它会浮在发布按钮上拦 pointer)。
// 命门:**只删 .Modal-backdrop,别碰 .Modal-wrapper**——二次确认弹窗也用 .Modal-wrapper。
func (p *Publisher) removeModalBackdrop(page *rod.Page) {
	_, _ = browserkit.EvalScript(page, `() => {
		document.querySelectorAll('.Modal-backdrop').forEach(el => { try { el.remove(); } catch(e){} });
		return true;
	}`)
}

type finalActionLatch struct {
	primaryAttempted      bool
	continuationAttempted bool
}

func (l *finalActionLatch) claimPrimary() error {
	if l.primaryAttempted {
		return fmt.Errorf("%w: 知乎最终发布动作已经尝试，禁止再次点击", platform.ErrUnknown)
	}
	l.primaryAttempted = true
	return nil
}

func (l *finalActionLatch) claimContinuation() error {
	if !l.primaryAttempted {
		return fmt.Errorf("%w: 知乎最终确认不能早于主发布动作", platform.ErrUnknown)
	}
	if l.continuationAttempted {
		return fmt.Errorf("%w: 知乎最终确认已经尝试，禁止再次点击", platform.ErrUnknown)
	}
	l.continuationAttempted = true
	return nil
}

// clickPublishAndExtract 点底部「发布」主按钮 →(若弹确认框)在**唯一弹窗**内点确认 →
// 等跳转到 /p/<id> → 返回规范链接与 id。两个不可逆阶段各自只允许一次动作；
// click 调用异常可能代表事件已经送达，因此一律 unknown，绝不切换 selector 或补点。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, beforeFinalSubmit func(step, submitState string) error) (url, id string, err error) {
	latch := &finalActionLatch{}
	p.removeModalBackdrop(page)
	_, err = p.waitPublishButton(page, 15*time.Second)
	if err != nil {
		return "", "", fmt.Errorf("%w: %v", platform.ErrPlatformDown, err)
	}
	if err := latch.claimPrimary(); err != nil {
		return "", "", err
	}
	res, clickErr := browserkit.EvalScript(page, `() => {
		const b=document.querySelector('[data-geo-publish="1"]');
		if(!b) return false;
		b.click();
		return true;
	}`)
	if clickErr != nil || res == nil || !res.Value.Bool() {
		return "", "", fmt.Errorf("%w: 知乎最终发布点击结果无法确认，禁止再次点击", platform.ErrUnknown)
	}

	// 点发布后:知乎可能直接发布跳转,也可能弹确认框(如未加来源/选专栏的二次确认)。
	// 只在**弹窗容器内**解析唯一确认按钮；尚未出现时允许继续只读轮询，真正点击只允许一次。
	time.Sleep(1500 * time.Millisecond)
	p.removeModalBackdrop(page)

	// 轮询:跳到 /p/<id> = 成功;中途可能冒验证码,或确认框延迟出现。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 60*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			return "", "", fmt.Errorf("%w: 点发布后未跳转到 /p/<id>(可能要选专栏/加来源,或仍在处理)", platform.ErrUnknown)
		default:
		}
		if info, _ := page.Info(); info != nil {
			u := info.URL
			if captchaURLRE.MatchString(u) {
				return "", "", fmt.Errorf("%w: 发布时弹验证码", platform.ErrCaptcha)
			}
			if m := articleIDRE.FindStringSubmatch(u); m != nil {
				// 跳到 /p/<id> = 发布成功;返回规范公开链接(真站 live URL 也是这个形态)。
				return articleURLPrefix + m[1], m[1], nil
			}
		}
		if hit := p.captchaHit(page); hit != "" {
			return "", "", fmt.Errorf("%w: 发布时命中验证码(%s)", platform.ErrCaptcha, hit)
		}
		if !latch.continuationAttempted {
			if _, err := p.clickUniqueConfirmOnce(page, latch, beforeFinalSubmit); err != nil {
				return "", "", err
			}
		}
		time.Sleep(1 * time.Second)
	}
}

// articleIDRE 从 zhuanlan.zhihu.com/p/<id> 抽文章 id(纯数字)。
var articleIDRE = regexp.MustCompile(`/p/(\d+)`)

// clickUniqueConfirmOnce 只在弹窗/对话框内解析确认控件。零个候选表示弹窗尚未出现；
// 多个候选无法证明目标唯一，必须 fail closed。唯一候选先消费 continuation latch，
// 随后的 click 无论返回错误还是假值都视为结果不明，绝不再次解析或点击。
//
// 命门:严格限定在 [role=dialog]/.Modal/.Confirm 这类弹窗里找,**绝不扫底部发布栏**——
// 否则会把底部"发布"主按钮或"发布设置"toggle 当确认重复点(知乎底部栏也含 Popover)。
// oks 不含裸"发布"(底部栏文案),只认明确的二次确认词,降低误点风险。
func (p *Publisher) clickUniqueConfirmOnce(page *rod.Page, latch *finalActionLatch, beforeFinalSubmit func(step, submitState string) error) (bool, error) {
	resolved, err := browserkit.EvalScript(page, `() => {
		const norm = s => (s||'').split('').filter(c=>{const x=c.charCodeAt(0);return x!==0x200B&&x!==0x200C&&x!==0x200D&&x!==0xFEFF;}).join('').trim();
		const oks = ['确认发布','确定发布','继续发布','立即发布','仍然发布','直接发布','确认','确定'];
		const scopes = [...document.querySelectorAll('[role="dialog"],.Modal,.Modal-content,[class*="Modal"],[class*="Confirm"],[class*="confirm"]')]
			.filter(c => c.offsetParent!==null && !/DraftEditor/.test(String(c.className)));
		const candidates = new Set();
		for (const c of scopes) {
			for (const e of c.querySelectorAll('button,[role="button"]')) {
				if (e.offsetParent===null) continue;
				if (e.disabled || e.getAttribute('aria-disabled')==='true') continue;
				if (oks.includes(norm(e.textContent))) candidates.add(e);
			}
		}
		document.querySelectorAll('[data-geo-zhihu-confirm="1"]').forEach(e => e.removeAttribute('data-geo-zhihu-confirm'));
		if (candidates.size === 0) return 'none';
		if (candidates.size !== 1) return 'ambiguous';
		[...candidates][0].setAttribute('data-geo-zhihu-confirm','1');
		return 'ready';
	}`)
	if err != nil || resolved == nil {
		return false, fmt.Errorf("%w: 知乎最终确认控件解析异常，禁止尝试点击", platform.ErrUnknown)
	}
	ready, err := validateConfirmResolution(resolved.Value.Str())
	if err != nil || !ready {
		return false, err
	}
	if beforeFinalSubmit == nil {
		return false, fmt.Errorf("%w: 缺少知乎发布确认检查点回调", platform.ErrPlatformDown)
	}
	if err := beforeFinalSubmit("确认知乎最终发布", "final_submit_continuation"); err != nil {
		return false, err
	}
	if err := latch.claimContinuation(); err != nil {
		return false, err
	}
	clicked, clickErr := browserkit.EvalScript(page, `() => {
		const b=document.querySelector('[data-geo-zhihu-confirm="1"]');
		if(!b) return false;
		b.click();
		return true;
	}`)
	if clickErr != nil || clicked == nil || !clicked.Value.Bool() {
		return false, fmt.Errorf("%w: 知乎最终确认点击结果无法确认，禁止再次点击", platform.ErrUnknown)
	}
	return true, nil
}

func validateConfirmResolution(status string) (bool, error) {
	switch status {
	case "none":
		return false, nil
	case "ambiguous":
		return false, fmt.Errorf("%w: 知乎最终确认按钮不唯一，已阻止点击", platform.ErrUnknown)
	case "ready":
		return true, nil
	default:
		return false, fmt.Errorf("%w: 知乎最终确认控件状态未知，已阻止点击", platform.ErrUnknown)
	}
}

// waitDraftSaved best-effort 等草稿自动保存指示(底栏「草稿」文本)。
func (p *Publisher) waitDraftSaved(page *rod.Page, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if has, _, _ := page.HasR("body", `草稿`); has {
			return
		}
		time.Sleep(800 * time.Millisecond)
	}
}

// settleBeforePublish 在点发布前等"含全部插图的内容彻底落定并被知乎自动保存进草稿"。
// 全程只用 DOM 信号(不嗅探 CDP 网络包,与插图判完成同取向),best-effort 不阻断发布。
//
// 为什么需要:知乎发布发的是"最近一次自动保存的草稿",而非当前 editorState。fillBody
// 上传完最后一张图(多在文末)就立刻返回,此时图的 figure 虽已是 CDN src,但 autosave
// 可能还没把它写进草稿——这时点发布,文末图会被服务端丢弃(真发实测:3 张图只存了 2 张)。
func (p *Publisher) settleBeforePublish(page *rod.Page, wantImages int) {
	// 1) 等"已落定 CDN 插图数"达到期望且连续稳定(确认每张图的 figure 都已就位)。
	if wantImages > 0 {
		deadline := time.Now().Add(15 * time.Second)
		stable := 0
		for time.Now().Before(deadline) {
			if p.uploadedImageCount(page) >= wantImages {
				stable++
				if stable >= 3 { // 连续 3 次(~2s)读数达标 = 稳定
					break
				}
			} else {
				stable = 0
			}
			time.Sleep(700 * time.Millisecond)
		}
	}
	// 2) 等草稿自动保存指示(best-effort;知乎 autosave 完成 = 内容已序列化进草稿)。
	p.waitDraftSaved(page, 8*time.Second)
	// 3) 有插图时再留一段冗余时间,覆盖知乎 autosave 防抖窗口与图片注册的尾延迟,
	//    确保点发布时草稿已含文末图(无插图则无此风险,不浪费时间)。
	if wantImages > 0 {
		time.Sleep(3 * time.Second)
	}
}

// ── 纯逻辑辅助(可单测) ───────────────────────────────────────────────────

// hasZC0 判断 cookie bundle 里是否有非空 z_c0(知乎登录令牌)。
func hasZC0(bundle platform.CookieBundle) bool {
	for _, c := range bundle.Cookies {
		if c.Name == "z_c0" && strings.TrimSpace(c.Value) != "" {
			return true
		}
	}
	return false
}

// bodySegment 正文里的一段:文本段(md 待渲染)或图片段(原始 URL)。
type bodySegment struct {
	isImage bool
	md      string // 文本段的 markdown(保留多行结构,渲染时一次性转 HTML)
	imgURL  string // 图片段的原始 URL
}

// imageLineRE 整行只有一张 markdown 图片 ![alt](url)(允许前后空白)。
var imageLineRE = regexp.MustCompile(`^\s*!\[[^\]]*\]\(([^)\s]+)\)\s*$`)

// splitBodySegments 按出现顺序把正文拆成「文本段 / 图片段」:整行单图的拆成图片段,
// 其余连续文本行并成一个文本段(保留行内换行,供 goldmark 整体渲染)。
func splitBodySegments(md string) []bodySegment {
	var segs []bodySegment
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			segs = append(segs, bodySegment{md: strings.Join(buf, "\n")})
			buf = buf[:0]
		}
	}
	for _, ln := range strings.Split(md, "\n") {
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

// markdownToPlainText 把 markdown 标记剥成可读纯文本(bodyModePlain 用):去掉行首
// #/>/列表符,去掉 **/*/`/~~ 强调标记,把 [文字](url) 还原成「文字」,![alt](url) 删掉。
// 保证零 markdown 字面泄漏。
func markdownToPlainText(md string) string {
	lines := strings.Split(md, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = imageLineRE.ReplaceAllString(ln, "")        // 整行图片 → 删
		ln = mdInlineImageRE.ReplaceAllString(ln, "")    // 行内图片 → 删
		ln = mdLinkRE.ReplaceAllString(ln, "$1")         // [文字](url) → 文字
		ln = mdHeadingRE.ReplaceAllString(ln, "")        // 行首 #..# → 删
		ln = mdListBulletRE.ReplaceAllString(ln, "")     // 行首 - / * / + / 1. → 删
		ln = mdQuoteRE.ReplaceAllString(ln, "")          // 行首 > → 删
		ln = mdEmphasisRE.ReplaceAllString(ln, "$1$2$3") // **x**/*x*/~~x~~ → x
		ln = mdInlineCodeRE.ReplaceAllString(ln, "$1")   // `x` → x
		out = append(out, strings.TrimRight(ln, " \t"))
	}
	return strings.Join(out, "\n")
}

var (
	mdInlineImageRE = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLinkRE        = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdHeadingRE     = regexp.MustCompile(`^\s{0,3}#{1,6}\s*`)
	mdListBulletRE  = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s+`)
	mdQuoteRE       = regexp.MustCompile(`^\s*>+\s*`)
	mdEmphasisRE    = regexp.MustCompile(`\*\*([^*]+)\*\*|\*([^*]+)\*|~~([^~]+)~~`)
	mdInlineCodeRE  = regexp.MustCompile("`([^`]+)`")
)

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
