// Package bilibili B站专栏(创作中心 → 专栏投稿)自媒体浏览器发文适配器。
//
// 每平台专用 Go publisher,仿旧 Python worker/geo_worker/publishers/bilibili.py。
// 但旧 Python 只做了 verify_login_state(Phase 2),publish(Phase 3)从未实装 ——
// 本包的发文流程是 2026-06 按**真站 explore 实测**从零调出来的(样板=百家号 baijiahao 包)。
//
// 真站架构(实测,与一般富文本平台差异很大):
//   - 入口 .../upload/text/new-article 是**专栏投稿落地页**(不是编辑器本身),里面嵌
//     iframe `member.bilibili.com/york/read-draft`(草稿箱 + "新的创作"按钮)。
//   - 点"新的创作"→ 顶层页导航到 .../upload/text/new-edit,编辑器整体在 iframe
//     `member.bilibili.com/york/read-editor` 里(同源可访问)。**所有操作都在这个 frame 内**。
//   - 标题:`textarea.title-input__inner`(普通 textarea,原生 value setter + input 事件)。
//   - 正文:**TipTap/ProseMirror**(`.tiptap.ProseMirror`)。注入靠**合成 ClipboardEvent('paste')
//     带 text/html**(ProseMirror 的 clipboard 解析器把 HTML 转成 h2/strong/ul/p 节点;
//     实测 execCommand insertHTML/innerHTML 注入 PM 不认)。
//   - 投稿无"分类"必填;封面可选(不设自动抓取正文);按钮:发布设置 / 保存为草稿 / 发布。
//   - 文章公开链接:https://www.bilibili.com/read/cv<id>。
//
// ⚠️ 已落地:登录态/进编辑器/标题/正文(文字+排版:h2/strong/ul/p)/内联图/发布(含字符验证码自动过码)。
//
// 内联图(insertImages,2026-06 破解 + 真站校准):合成 paste 图片文件走不通 B站真上传管线(isTrusted=false),
// 正路是工具栏图片按钮——它是 **web component `<eva3-toolbar-image>`**(shadow 内 `<eva3-dropdown>`
// 含「上传图片」「上传图片并添加水印」两个 `.item`)。流程:真实点击 host 打开 shadow dropdown → arm CDP
// 文件框拦截 → 真实点「上传图片」(触发**原生文件框**:B站无持久 `<input type=file>`,点击瞬时创建 input
// 即移除,PROBE_IMG 实测点后 light/shadow 都查不到 input)→ `HandleFileDialog`(fileChooserOpened →
// DOMSetFileInputFiles by BackendNodeID)塞图 → 轮询 ProseMirror 新增 <img> 判完成。
// 正文按「文字块 / 独立图片行」**分段保序**:文字块合成 paste(text/html),图片块走工具栏上传(落在
// 当前光标=上一段尾部,图文顺序与原文一致)。单张图失败只跳过该图、绝不毁掉整篇(文字仍发出)。
// 图片按钮禁用(当日投稿额度满「只能保存草稿」)时跳过插图;封面用 B站自动抓取。命门见
// docs/platform-publisher-rules.md 3.11 与 docs/selfmedia-browser-publisher-playbook.md。
package bilibili

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// Code 平台内部唯一标识(与迁移 0029 platform_code、旧 Python platform_name 一致)。
const Code = "bilibili"

// 默认线上 URL / 选择器 / iframe 提示(都做成字段便于测试覆盖 + 真站漂移校准)。
const (
	defaultLaunchURL = "https://member.bilibili.com/platform/upload/text/new-article"
	defaultHomeURL   = "https://member.bilibili.com/platform/home"
	// 图文/专栏管理页(upload-manager/article 是视频管理);专栏列表在其内嵌 opus/management iframe。
	defaultContentURL = "https://member.bilibili.com/platform/upload-manager/opus"
	// 文章公开链接:B站新版专栏走 opus 统一格式 https://www.bilibili.com/opus/<id>
	// (老 read/cv<id> 仍可兼容,二者都接)。审核通过后可访问。
	opusURLPrefix = "https://www.bilibili.com/opus/"
	readURLPrefix = "https://www.bilibili.com/read/cv"

	defaultDraftFrameHint  = "york/read-draft"  // 落地页里草稿箱/"新的创作" iframe 的 src 特征
	defaultEditorFrameHint = "york/read-editor" // 真编辑器 iframe 的 src 特征
	defaultTitleSelector   = "textarea.title-input__inner"
	defaultBodySelector    = ".ProseMirror"
)

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher B站专栏适配器。
type Publisher struct {
	deps platform.Deps

	// LaunchURL/HomeURL/ContentURL 默认线上,测试覆盖成本地假编辑器服务地址。
	LaunchURL  string
	HomeURL    string
	ContentURL string

	// DraftFrameHint/EditorFrameHint:按 iframe src 子串定位草稿落地 / 真编辑器 frame。
	DraftFrameHint  string
	EditorFrameHint string

	// TitleSelector/BodySelector:编辑器 frame 内的标题框 / 正文(ProseMirror)选择器。
	TitleSelector string
	BodySelector  string
}

// New 构造一个 B站专栏 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:            deps,
		LaunchURL:       defaultLaunchURL,
		HomeURL:         defaultHomeURL,
		ContentURL:      defaultContentURL,
		DraftFrameHint:  defaultDraftFrameHint,
		EditorFrameHint: defaultEditorFrameHint,
		TitleSelector:   defaultTitleSelector,
		BodySelector:    defaultBodySelector,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "B站专栏" }

// Login B站无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入或 viewer 交互式登录。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: B站请用 Cookie-Editor 导入 cookie(SESSDATA/bili_jct/DedeUserID)", platform.ErrUnsupported)
}

// CheckHealth 打开创作中心首页,看是否被踢到 passport 判定登录态。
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
	if info, _ := page.Info(); info != nil {
		u := info.URL
		if strings.Contains(u, "passport.bilibili.com") || strings.Contains(u, "/login") {
			return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 passport,cookie 已失效", QuotaLeft: -1}, nil
		}
	}
	if has, _, _ := page.HasR("*", `账号已封禁|账号已被冻结|账号异常|申诉解封`); has {
		return platform.HealthReport{OK: false, Status: "banned", Note: "页面出现封号文案", QuotaLeft: -1}, nil
	}
	return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: B站 stats 未实现", platform.ErrUnsupported)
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

// Run 在给定 page 上执行发文(可测核心)。
//
// 流程:注入 cookie → 开落地页 → 进编辑器 frame(york/read-editor)→ 填标题 →
// 填正文(ProseMirror 粘 HTML;v1 文字+排版,剥内联图)→ (dry-run 停 | 点发布 + 抓链接)。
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
	step("打开专栏投稿落地页")
	if err := page.Navigate(p.LaunchURL); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开落地页: %v", platform.ErrPlatformDown, err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if info, _ := page.Info(); info != nil && (strings.Contains(info.URL, "passport.bilibili.com") || strings.Contains(info.URL, "/login")) {
		return platform.PublishResult{}, fmt.Errorf("%w: 被重定向到 passport,cookie 失效", platform.ErrLoginRequired)
	}
	p.dismissPopups(page)

	// 2) 进真编辑器 frame(点"新的创作"→ york/read-editor iframe)。
	step("进入编辑器")
	frame, err := p.enterEditor(page)
	if err != nil {
		return platform.PublishResult{}, err
	}

	// 3) 标题。
	step("填标题")
	if err := p.fillTitle(frame, article.Title); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 正文(ProseMirror 粘 HTML;v1 文字+排版)。
	step("填正文")
	if err := p.fillBody(frame, article); err != nil {
		return platform.PublishResult{}, err
	}

	// 5) 发布。dry-run 到此为止:只验证"发布"按钮还在,不真发。
	if opts.DryRun {
		if !p.hasPublishButton(frame, 15*time.Second) {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到「发布」按钮", platform.ErrPlatformDown)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if opts.BeforeFinalSubmit == nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 缺少最终提交检查点回调", platform.ErrPlatformDown)
	}
	if err := opts.BeforeFinalSubmit("提交 B 站专栏最终发布", "final_submit_started"); err != nil {
		return platform.PublishResult{}, err
	}
	url, err := p.clickPublishAndExtract(page, frame, article.Title, step, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("完成")
	return platform.PublishResult{URL: url, PublishedAt: time.Now()}, nil
}

// enterEditor 从落地页进真编辑器 frame:在 york/read-draft iframe 内点"新的创作",
// 等顶层导航到 new-edit、编辑器 iframe(.ProseMirror)就绪,返回该 frame。
//
// 命门(实测):点击要**周期性重试**——落地页 iframe 的点击 handler 在页面刚加载时可能
// 还没挂上,只点一次会被丢弃且永不重试导致超时;且编辑器按 .ProseMirror **存在性**检测
// (不死磕 iframe src hint,避免有草稿/改版时 src 变化抓不到)。
func (p *Publisher) enterEditor(page *rod.Page) (*rod.Page, error) {
	deadline := time.Now().Add(50 * time.Second)
	var lastClick time.Time
	clickedOnce := false
	attempt := 0
	for time.Now().Before(deadline) {
		// 1) 编辑器就绪?扫所有 iframe 找含 .ProseMirror 的那个。
		if fr := p.findEditorFrame(page); fr != nil {
			return fr, nil
		}
		// 2) 否则节流(每 4s)点"新的创作"。**真实点击与合成点击轮流单发**:真站此按钮只认
		//    isTrusted 真实点击,假编辑器(headless 嵌套 iframe 真实点击点不中)只认合成点击;
		//    两者放同一次调用会互相干扰,故跨重试轮流,各得一次干净尝试。
		if time.Since(lastClick) > 4*time.Second {
			if p.clickNewCreate(page, attempt%2 == 1) {
				clickedOnce = true
			}
			attempt++
			lastClick = time.Now()
		}
		time.Sleep(1 * time.Second)
	}
	if !clickedOnce {
		return nil, fmt.Errorf("%w: 落地页未找到「新的创作」(选择器/iframe 漂移?)", platform.ErrPlatformDown)
	}
	return nil, fmt.Errorf("%w: 点「新的创作」后编辑器(%s)未就绪", platform.ErrPlatformDown, p.BodySelector)
}

// findEditorFrame 扫 page 所有 iframe,返回第一个含正文编辑器(.ProseMirror)的 frame。
func (p *Publisher) findEditorFrame(page *rod.Page) *rod.Page {
	ifrs, err := page.Elements("iframe")
	if err != nil {
		return nil
	}
	for _, ifr := range ifrs {
		fr, e := ifr.Frame()
		if e != nil {
			continue
		}
		if has, _, _ := fr.Has(p.BodySelector); has {
			return fr.Context(page.GetContext())
		}
	}
	return nil
}

// clickNewCreate 在草稿落地 iframe(找不到则任意 iframe + 顶层)里点"新的创作"。
// useReal=true 用 rod 真实点击(isTrusted,真站导航需要);false 用合成 click(假编辑器需要)。
// 命中(找到按钮)返回 true。由 enterEditor 周期性重试 + 轮流两种方式调用。
func (p *Publisher) clickNewCreate(page *rod.Page, useReal bool) bool {
	targets := p.framesBySrc(page, p.DraftFrameHint)
	frames := make([]*rod.Page, 0, len(targets)+2)
	for _, ifr := range targets {
		if fr, e := ifr.Frame(); e == nil {
			frames = append(frames, fr)
		}
	}
	if len(frames) == 0 {
		// 落地草稿 iframe 没按 hint 命中,退化扫所有 iframe + 顶层。
		if ifrs, _ := page.Elements("iframe"); ifrs != nil {
			for _, ifr := range ifrs {
				if fr, e := ifr.Frame(); e == nil {
					frames = append(frames, fr)
				}
			}
		}
		frames = append(frames, page)
	}
	const findJS = `e=>{const t=(e.textContent||'').trim(); return t==='新的创作'||(t.includes('新的创作')&&t.length<=10);}`
	hit := false
	for _, fr := range frames {
		if useReal {
			// 标记"新的创作"再用 rod 真实点击(isTrusted=true);真站此按钮路由导航只认真实点击。
			res, e := fr.Eval(`() => { const el=[...document.querySelectorAll('button,a,div,span')].find(` + findJS + `); if(el){ el.setAttribute('data-geo-new','1'); return true;} return false; }`)
			if e != nil || res == nil || !res.Value.Bool() {
				continue
			}
			hit = true
			if el, e2 := fr.Timeout(3 * time.Second).Element(`[data-geo-new="1"]`); e2 == nil {
				// ScrollIntoView 必须带超时:页面被弹窗(如"达到当日投稿上限")挡住永不稳定时,
				// 裸 ScrollIntoView 的 WaitStableRAF 会无限挂起,吃光 enterEditor 的 50s 截止。
				_ = rod.Try(func() { el.Timeout(4 * time.Second).ScrollIntoView() })
				_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
			}
			_, _ = fr.Eval(`() => { const el=document.querySelector('[data-geo-new="1"]'); if(el) el.removeAttribute('data-geo-new'); }`)
		} else {
			// 合成 click:**一次 eval 内 find+click**(假编辑器认;分两次 eval 标记再点会丢失导航)。
			res, e := fr.Eval(`() => { const el=[...document.querySelectorAll('button,a,div,span')].find(` + findJS + `); if(el){ try{el.click();}catch(_){return false;} return true;} return false; }`)
			if e == nil && res != nil && res.Value.Bool() {
				hit = true
			}
		}
	}
	return hit
}

// framesBySrc 返回 page 里 src 含 hint 的所有 iframe 元素(best-effort,出错返空)。
func (p *Publisher) framesBySrc(page *rod.Page, hint string) []*rod.Element {
	ifrs, err := page.Elements("iframe")
	if err != nil {
		return nil
	}
	out := make([]*rod.Element, 0, 2)
	for _, ifr := range ifrs {
		if s, _ := ifr.Attribute("src"); s != nil && strings.Contains(*s, hint) {
			out = append(out, ifr)
		}
	}
	return out
}

// dismissPopups 关掉创作中心的新手引导/活动浮层(best-effort,失败忽略)。
// 只点"引导类"按钮;**绝不点"取消/关闭"**(误点会关掉投稿面板/裁剪框)。
func (p *Publisher) dismissPopups(page *rod.Page) {
	js := `() => {
		document.querySelectorAll('button,[class*="btn"],[role="button"],span,a').forEach(el => {
			const t = (el.textContent||'').trim();
			if (t==='我知道了'||t==='知道了'||t==='知道啦'||t==='跳过'||t==='不再提示'||t==='以后再说'||t==='下次再说') {
				try { el.click(); } catch(e){}
			}
		});
		document.querySelectorAll('[class*="guide"],[class*="tour"],[class*="driver-overlay"],[class*="newbie"]').forEach(el => {
			try { const cs=getComputedStyle(el); if(cs.position==='fixed'||cs.position==='absolute') el.remove(); } catch(e){}
		});
		return true;
	}`
	_, _ = browserkit.EvalScript(page, js)
}

// fillTitle 把标题注入编辑器 frame 的标题框(普通 textarea)。
//
// 命门:Vue 受控组件直接改 .value 不触发更新 —— 必须用原型链原生 value setter 赋值
// 再派发 input/change 事件,框架才会收。
func (p *Publisher) fillTitle(frame *rod.Page, title string) error {
	if _, err := browserkit.WaitVisibleBy(frame, "css", p.TitleSelector, "", 20*time.Second); err != nil {
		return fmt.Errorf("%w: 标题框(%s)未出现: %v", platform.ErrPlatformDown, p.TitleSelector, err)
	}
	res, err := frame.Eval(`(sel, title) => {
		const el = document.querySelector(sel);
		if (!el) return 'no';
		el.focus();
		const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
		const setter = Object.getOwnPropertyDescriptor(proto, 'value').set;
		setter.call(el, title);
		el.dispatchEvent(new Event('input', {bubbles:true}));
		el.dispatchEvent(new Event('change', {bubbles:true}));
		return 'val=' + el.value;
	}`, p.TitleSelector, title)
	if err != nil {
		return fmt.Errorf("%w: 注入标题: %v", platform.ErrUnknown, err)
	}
	if res == nil || res.Value.Str() == "no" {
		return fmt.Errorf("%w: 标题框选择器未命中 %q", platform.ErrPlatformDown, p.TitleSelector)
	}
	return nil
}

var (
	// 独立成行的图片(整行只有一个 ![alt](url)),按图片块单独走工具栏上传保序。
	standaloneImgRE = regexp.MustCompile(`^\s*!\[[^\]]*\]\(\s*([^)\s]+)[^)]*\)\s*$`)
	// HTML 里的 <img> 标签(剥掉文字块里残留的内联图,绝不让外链/语法漏进正文)。
	htmlImgTagRE = regexp.MustCompile(`(?i)<img\b[^>]*>`)
)

// bodySegment 正文的一段:文字块(text=markdown)或图片块(text=图片 URL)。
type bodySegment struct {
	isImage bool
	text    string
}

// splitBodySegments 把正文 markdown 按「独立图片行」切成有序段:连续文字合并成一个文字块,
// 每个独立图片行单独成一个图片块。保证图文顺序与原文一致(ProseMirror 顺序灌入)。
func splitBodySegments(md string) []bodySegment {
	var segs []bodySegment
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			segs = append(segs, bodySegment{text: strings.Join(buf, "\n")})
			buf = nil
		}
	}
	for line := range strings.SplitSeq(md, "\n") {
		if m := standaloneImgRE.FindStringSubmatch(line); m != nil {
			flush()
			segs = append(segs, bodySegment{isImage: true, text: m[1]})
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return segs
}

// fillBody 把文章正文灌进 ProseMirror(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头一级标题;按「文字块 / 独立图片行」分段;
//	② 文字块用 goldmark(系统媒体广场同款)渲染成干净 HTML(<h2>/<p>/<strong>/<ul>),剥掉残留
//	   <img>(内联图不在这里处理),合成 ClipboardEvent('paste') 带 text/html 让 ProseMirror 在光标
//	   处解析灌入(innerHTML/execCommand 注入 PM 不认);
//	③ 图片块走工具栏上传:<eva3-toolbar-image> shadow dropdown「上传图片」→ SetFiles → 轮询新 <img>;
//	   解析不到本地文件或上传失败的图片整段跳过(不留外链/语法,也不毁掉整篇)。
//
// 各段按原文顺序依次处理,每段都落在当前光标(上一段尾部)→ 图文顺序与原文一致。
func (p *Publisher) fillBody(frame *rod.Page, article *platform.Article) error {
	if _, err := browserkit.WaitVisibleBy(frame, "css", p.BodySelector, "", 15*time.Second); err != nil {
		return fmt.Errorf("%w: 正文编辑器(%s)未出现: %v", platform.ErrPlatformDown, p.BodySelector, err)
	}
	md := browserkit.StripLeadingTitle(article.Content)
	segs := splitBodySegments(md)
	if len(segs) == 0 {
		segs = []bodySegment{{text: md}}
	}
	p.focusEditor(frame)

	textSegs := 0
	for _, seg := range segs {
		if seg.isImage {
			local := resolveInlineLocal(seg.text, article.InlineImages)
			if local == "" {
				continue // 没本地文件 → 跳过(不留外链/语法)
			}
			if err := p.uploadInlineImage(frame, local); err != nil {
				continue // 单张图失败只跳过该图,继续后续正文(绝不毁掉整篇)
			}
			continue
		}
		html := htmlImgTagRE.ReplaceAllString(browserkit.RenderMarkdownToHTML(seg.text), "")
		if strings.TrimSpace(html) == "" {
			continue
		}
		textSegs++
		if err := p.pasteHTML(frame, html); err != nil {
			return fmt.Errorf("%w(第 %d 个文字段)", err, textSegs)
		}
	}
	// 关掉最后一张图残留的 eva3-dropdown 菜单(只在全部图传完后关一次;per-image 关会干扰连发),
	// 免得展开的菜单浮层挡住后续「发布」点击。
	p.closeImageDropdown(frame)
	// **等内联图从本地 data: 预览换成 B站 CDN URL**:工具栏插入的图先以 data: 占位,B站 JS 在后台把它
	// 上传到图床完成后才 swap 成 //i0.hdslb.com/.../bfs/article 真链。命门(真站 PUBDUMP 取证):带 data:
	// 图点「发布」会被**静默拦住**(页面不动、无弹窗、无验证码、无报错)——这正是"满篇带图真发点了没反应"
	// 的根因。等 swap 完再发,发布流程才往下走(出验证码/成功)。超时兜底返回,交平台自判。
	p.waitInlineImagesUploaded(frame, 90*time.Second)
	// 给 ProseMirror 一点时间把最后一段解析进 model。
	time.Sleep(500 * time.Millisecond)
	return nil
}

// waitInlineImagesUploaded 等正文里所有内联图从本地 data: 预览换成 B站 CDN URL(= B站后台上传完成)。
// 无图或全部已是 CDN 链即真;超时返回假(不无限等,宁可让平台自己判)。
func (p *Publisher) waitInlineImagesUploaded(frame *rod.Page, timeout time.Duration) bool {
	const js = `() => {
		const imgs = [...document.querySelectorAll('.ProseMirror img')];
		if (!imgs.length) return true;
		return !imgs.some(i => (i.getAttribute('src') || i.src || '').startsWith('data:'));
	}`
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if r, _ := frame.Eval(js); r != nil && r.Value.Bool() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// closeImageDropdown 合成 pointerleave/mouseleave 关掉 eva3-dropdown 菜单(防残留菜单浮层挡住发布按钮)。
func (p *Publisher) closeImageDropdown(frame *rod.Page) {
	_, _ = frame.Eval(`() => {
		const h = document.querySelector('eva3-toolbar-image');
		if (!h) return;
		const sr = h.shadowRoot;
		const ic = sr && sr.querySelector('eva3-icon');
		for (const el of [ic, h]) {
			if (!el) continue;
			const r = el.getBoundingClientRect();
			const opts = {bubbles:true, clientX:r.left + r.width/2, clientY:r.top + r.height/2};
			for (const t of ['pointerleave','pointerout','mouseleave','mouseout']) {
				try { el.dispatchEvent(new MouseEvent(t, opts)); } catch(e){}
			}
		}
	}`)
	time.Sleep(200 * time.Millisecond)
}

// focusEditor 聚焦 ProseMirror 并把光标折到正文末尾,保证后续 paste/插图都追加在尾部、不打乱顺序。
func (p *Publisher) focusEditor(frame *rod.Page) {
	_, _ = frame.Eval(`(sel) => {
		const pm = document.querySelector(sel);
		if (!pm) return false;
		pm.focus();
		const s = window.getSelection();
		const r = document.createRange();
		r.selectNodeContents(pm); r.collapse(false);
		s.removeAllRanges(); s.addRange(r);
		return true;
	}`, p.BodySelector)
}

// pasteHTML 把一段干净 HTML 合成 ClipboardEvent('paste')(text/html)灌进 ProseMirror 当前光标,
// 并验证内容真的进去了(不只看 dispatch 调用成功)。ProseMirror 不认 innerHTML 注入,但有完善
// 的 paste 解析(把 clipboardData 的 text/html 映射成自身 document model)。
// 命门:部分 Chromium 不让 ClipboardEvent 构造器传 clipboardData,用 defineProperty 强覆盖。
func (p *Publisher) pasteHTML(frame *rod.Page, html string) error {
	const pasteJS = `(sel, html) => {
		const ed = document.querySelector(sel);
		if (!ed) return false;
		ed.focus();
		const s = window.getSelection();
		const r = document.createRange();
		r.selectNodeContents(ed); r.collapse(false);
		s.removeAllRanges(); s.addRange(r);
		const dt = new DataTransfer();
		dt.setData('text/html', html);
		dt.setData('text/plain', '');
		const evt = new ClipboardEvent('paste', {bubbles: true, cancelable: true});
		Object.defineProperty(evt, 'clipboardData', {value: dt});
		ed.dispatchEvent(evt);
		return true;
	}`
	for attempt := 1; attempt <= 3; attempt++ {
		before := p.proseMirrorTextLen(frame)
		res, err := frame.Eval(pasteJS, p.BodySelector, html)
		dispatched := err == nil && res != nil && res.Value.Bool()
		if dispatched && p.waitTextGrew(frame, before, 2500*time.Millisecond) {
			return nil // 纯文本确已增长 = 真灌进去了
		}
		p.focusEditor(frame) // 失焦/残留态:重新聚焦再试
		time.Sleep(time.Duration(attempt) * 300 * time.Millisecond)
	}
	return fmt.Errorf("%w: 正文段 paste 后内容未增长(编辑器疑不可编辑)", platform.ErrUnknown)
}

// uploadInlineImage 把一张本机图经工具栏上传到 B站图床,并 commit 成 ProseMirror 真 <img>:
//
//	① 聚焦编辑器激活工具栏;② 合成 pointer 事件打开 <eva3-toolbar-image> 的 shadow dropdown
//	   (eva3-popover,真实 hover/click 都不开);③ arm CDP 文件框拦截;④ **真实点击**「上传图片」
//	   (isTrusted user-gesture 才允许内部 input.click() 弹原生文件框)→ 拦截后 DOMSetFileInputFiles 塞图;
//	⑤ 轮询 ProseMirror <img> 数增长(= 上传完成、编辑器在光标处插入了图)。
//
// 整个开菜单→点→塞图→等图带 2 次重试(真站实测 3 连发偶有 1 张因合成开菜单没注册而漏,重试即补上);
// 每次结束都关掉 dropdown,避免残留菜单挡住下一张/正文。图片按钮禁用(当日投稿额度满「只能保存草稿」)
// 直接报错,由 fillBody 跳过该图。
func (p *Publisher) uploadInlineImage(frame *rod.Page, localPath string) error {
	p.focusEditor(frame)

	// 图片按钮存在性 + 禁用检查(纯 JS,不持有元素跨耗时操作 → 避免 .Timeout 预算被后续步骤耗光)。
	st, err := frame.Eval(`() => { const h=document.querySelector('eva3-toolbar-image'); if(!h) return 'none'; return h.hasAttribute('disabled') ? 'disabled' : 'ok'; }`)
	if err != nil || st == nil {
		return fmt.Errorf("%w: 查图片按钮(eva3-toolbar-image)失败: %v", platform.ErrPlatformDown, err)
	}
	switch st.Value.Str() {
	case "none":
		return fmt.Errorf("%w: 工具栏图片按钮(eva3-toolbar-image)未出现", platform.ErrPlatformDown)
	case "disabled":
		return fmt.Errorf("%w: 图片按钮禁用(疑当日投稿额度满,只能存草稿)", platform.ErrPlatformDown)
	}

	var lastErr error
	for attempt := 1; attempt <= 2; attempt++ {
		imgsBefore := p.proseMirrorImgCount(frame)
		lastErr = p.uploadInlineImageOnce(frame, localPath, imgsBefore)
		if lastErr == nil {
			return nil
		}
		p.focusEditor(frame)
		time.Sleep(time.Duration(attempt) * 500 * time.Millisecond)
	}
	return lastErr
}

// uploadInlineImageOnce 单次上传尝试:开菜单 → arm 文件框拦截 → 真实点「上传图片」→ 塞图 → 等新 <img>。
func (p *Publisher) uploadInlineImageOnce(frame *rod.Page, localPath string, imgsBefore int) error {
	// 1) 打开 eva3-dropdown 菜单并等「上传图片」可见。
	if !p.ensureUploadMenuOpen(frame, 8*time.Second) {
		return fmt.Errorf("%w: 「上传图片」菜单未弹出(eva3-dropdown 没打开)", platform.ErrPlatformDown)
	}

	// 2) arm 原生文件框拦截**紧邻**触发点击:B站「上传图片」无持久 input[type=file],点击后弹原生文件框
	//    (瞬时创建 input → click → 移除,PROBE_IMG 实测点后 light/shadow 都查不到 input),故用 CDP file
	//    chooser 拦截(setInterceptFileChooserDialog + fileChooserOpened → DOMSetFileInputFiles by
	//    BackendNodeID)。给 20s 预算:点不出文件框就超时返回错误。
	setFiles, err := frame.Timeout(20 * time.Second).HandleFileDialog()
	if err != nil {
		return fmt.Errorf("%w: 开文件框拦截失败: %v", platform.ErrPlatformDown, err)
	}
	// 3) **真实点击**「上传图片」(避开「上传图片并添加水印」):isTrusted 提供 user-gesture 瞬态激活,
	//    web component 内部 input.click() 才被允许弹原生文件框(合成 click 无激活会被拦,fileChooser 永不触发)。
	if err := p.clickShadowUpload(frame); err != nil {
		return err
	}
	// 4) 拦截到文件框 → CDP 直接塞图(无需真选文件)。
	if err := setFiles([]string{localPath}); err != nil {
		return fmt.Errorf("%w: 文件框塞图失败: %v", platform.ErrPlatformDown, err)
	}
	// 5) 轮询 ProseMirror 新增 <img>(上传完成信号;不抓 CDP 包/不自拼 CDN host,编辑器自持图)。
	if !p.waitImgCountGrew(frame, imgsBefore, 30*time.Second) {
		return fmt.Errorf("%w: 插图上传超时(ProseMirror 未出现新图)", platform.ErrPlatformDown)
	}
	return nil
}

// ensureUploadMenuOpen 打开 <eva3-toolbar-image> 的 eva3-dropdown 菜单,直到「上传图片」菜单项可见或超时。
//
// 命门(真站 PROBE_UPLOAD 多策略实测):eva3-dropdown 内是 eva3-popover,**rod 的真实 hover/click 都打不开**;
// 唯有**合成 pointerenter/pointermove/mouseover** 能开,但**必须带元素中心坐标 + 真实鼠标已悬在按钮上**——
// 光合成事件 clientX/Y=0 时组件 hover 命中判定失败不开(探针里 strategy E 能开,正是因为前面 A~D 已把真实
// 鼠标移到按钮上)。故:先 rod hover 把真实指针落到按钮,再轮询合成派发带坐标的指针事件直到 .item 可见。
func (p *Publisher) ensureUploadMenuOpen(frame *rod.Page, timeout time.Duration) bool {
	if host, e := frame.Timeout(4 * time.Second).Element(`eva3-toolbar-image`); e == nil {
		_ = rod.Try(func() { host.Timeout(3 * time.Second).ScrollIntoView() })
		_ = rod.Try(func() { host.Timeout(3 * time.Second).Hover() })
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		p.openImageDropdown(frame)
		if p.uploadItemVisible(frame) {
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// openImageDropdown 合成 pointerenter/pointerover/pointermove/mouseenter/mouseover/mousemove(**带元素中心
// 坐标**)派发到 <eva3-toolbar-image> host 与其 shadow 里的 eva3-icon,触发组件 hover 态打开 eva3-dropdown。
func (p *Publisher) openImageDropdown(frame *rod.Page) {
	_, _ = frame.Eval(`() => {
		const h = document.querySelector('eva3-toolbar-image');
		if (!h) return;
		const sr = h.shadowRoot;
		const ic = sr && sr.querySelector('eva3-icon');
		for (const el of [h, ic]) {
			if (!el) continue;
			const r = el.getBoundingClientRect();
			const opts = {bubbles:true, clientX:r.left + r.width/2, clientY:r.top + r.height/2};
			for (const t of ['pointerenter','pointerover','pointermove','mouseenter','mouseover','mousemove']) {
				try { el.dispatchEvent(new MouseEvent(t, opts)); } catch(e){}
			}
		}
	}`)
}

// uploadItemVisible <eva3-toolbar-image> shadow 里「上传图片」菜单项是否可见(= eva3-dropdown 已真打开)。
func (p *Publisher) uploadItemVisible(frame *rod.Page) bool {
	r, _ := frame.Eval(`() => { const h=document.querySelector('eva3-toolbar-image'); const sr=h&&h.shadowRoot; if(!sr) return false; const it=[...sr.querySelectorAll('.item')].find(e=>(e.textContent||'').trim()==='上传图片'); return !!(it && it.offsetParent!==null); }`)
	return r != nil && r.Value.Bool()
}

// clickShadowUpload 真实点击 <eva3-toolbar-image> shadow dropdown 里的「上传图片」菜单项(避开「上传图片
// 并添加水印」)。**只真实点击**(isTrusted 才有 user-gesture 让内部 input.click() 弹文件框;合成 click 无
// 激活,即便"点到"也不会触发上传)。
//
// 命门:host 必须**就近重取**(`frame.Element` 现取),不能复用 uploadInlineImage 早先取的 host——rod 的
// `.Timeout(N).Element()` 把 N 秒预算带进该元素后续所有调用(含 ShadowRoot),前面开 dropdown 的几秒会把
// 它耗光 → `host.ShadowRoot()` 报 "context deadline exceeded"。
func (p *Publisher) clickShadowUpload(frame *rod.Page) error {
	host, err := frame.Timeout(5 * time.Second).Element(`eva3-toolbar-image`)
	if err != nil {
		return fmt.Errorf("%w: 取 eva3-toolbar-image: %v", platform.ErrPlatformDown, err)
	}
	sr, err := host.ShadowRoot()
	if err != nil {
		return fmt.Errorf("%w: 取 eva3-toolbar-image shadowRoot: %v", platform.ErrPlatformDown, err)
	}
	items, err := sr.Elements(`.item`)
	if err != nil {
		return fmt.Errorf("%w: shadow 里没有 .item: %v", platform.ErrPlatformDown, err)
	}
	for _, it := range items {
		if txt, _ := it.Text(); strings.TrimSpace(txt) == "上传图片" {
			if e := rod.Try(func() { it.Timeout(5 * time.Second).MustClick() }); e != nil {
				return fmt.Errorf("%w: 真实点击「上传图片」失败: %v", platform.ErrPlatformDown, e)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: shadow 里没找到「上传图片」菜单项", platform.ErrPlatformDown)
}

// proseMirrorTextLen 当前 ProseMirror 去空白后的纯文本字符数(无编辑器返回 -1)。
func (p *Publisher) proseMirrorTextLen(frame *rod.Page) int {
	res, err := frame.Eval(`(sel) => { const pm = document.querySelector(sel); return pm ? (pm.innerText || '').replace(/\s/g, '').length : -1; }`, p.BodySelector)
	if err != nil || res == nil {
		return -1
	}
	return res.Value.Int()
}

// waitTextGrew 在 timeout 内轮询 ProseMirror 纯文本是否超过 before(= paste 真灌进去的判据)。
func (p *Publisher) waitTextGrew(frame *rod.Page, before int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if p.proseMirrorTextLen(frame) > before {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// proseMirrorImgCount 当前 ProseMirror 里 <img> 节点数(无编辑器返回 -1)。
func (p *Publisher) proseMirrorImgCount(frame *rod.Page) int {
	res, err := frame.Eval(`(sel) => { const pm = document.querySelector(sel); return pm ? pm.querySelectorAll('img').length : -1; }`, p.BodySelector)
	if err != nil || res == nil {
		return -1
	}
	return res.Value.Int()
}

// waitImgCountGrew 在 timeout 内轮询 ProseMirror 的 <img> 数是否超过 before(= 图片真插入)。
func (p *Publisher) waitImgCountGrew(frame *rod.Page, before int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if p.proseMirrorImgCount(frame) > before {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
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

// titleLooseMatch 判断管理页最新一篇标题 got 是否就是本次发布的 want。
// 只认:① 去空白后**完全相等**(常态,管理页 h3 给全标题);② 管理页标题是"本文标题+纯省略号"
// (列表截断长标题)。**绝不双向 substring 互含**(2026-06-13 上线前对抗审查命门:否则前缀关系的
// 旧文会被误当本文 → 把发布失败判成功 → 内容真丢失且永不重试)。
func titleLooseMatch(got, want string) bool {
	norm := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ' ' || r == '　' {
				continue
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	g, w := norm(got), norm(want)
	if g == w {
		return true
	}
	if len(g) < 6 || len(w) < 6 {
		return false // 极短标题只认完全相等
	}
	// 截断容忍:短的是长的前缀,且长的多出来的尾巴**全是省略号/点**(列表把长标题截成 "xxx…")。
	// 绝不用双向 substring 互含——否则发"机器学习教程"会把旧文"机器学习教程精讲版"误判为本文(假阳性=丢内容)。
	shorter, longer := g, w
	if len(longer) < len(shorter) {
		shorter, longer = longer, shorter
	}
	if rest, ok := strings.CutPrefix(longer, shorter); ok {
		if strings.Trim(rest, "….·。•") == "" {
			return true
		}
	}
	return false
}

// hasPublishButton 判断编辑器 frame 里精确文案"发布"的按钮是否存在(dry-run 校验用)。
// 命门:精确匹配"发布"(===),别用 startsWith —— 会撞"发布设置"。
func (p *Publisher) hasPublishButton(frame *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := frame.Eval(`() => [...document.querySelectorAll('button,[role=button],[class*=button]')].some(b => b.offsetParent!==null && (b.textContent||'').trim()==='发布')`)
		if err == nil && res != nil && res.Value.Bool() {
			return true
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false
}

// clickPublishAndExtract 在编辑器 frame 点"发布"→ 自动过字符验证码 → 检测成功/被拒 → 抓 opus/read.cv 链接。
//
// 命门(2026-06-13 真站真发取证):B站专栏发布成功后**不一定**弹我们认得的成功文案,也**不一定**离开
// 编辑器——真发 opus/1212999940983226376 那次,点「发布」直接成稿(本轮未触发验证码),但 60s 内
// `发布成功|投稿成功|...` 文案与 read/cv 链接都没出现,编辑器还留在原地 → 旧逻辑误判「未检测到成功信号」
// 把已发布的文章标成失败。故成功判定不能只靠编辑器内的瞬时文案/链接,**最终以专栏管理页是否出现这篇
// (标题匹配)为权威**:点发布 + 过码后若无硬拒,去 upload-manager/opus 看最新一篇标题是否==本文标题,
// 命中即成功并回 opus 链接。title 用来给这个兜底加防误判门槛(避免把管理页里别的旧文当成本次结果)。
func (p *Publisher) clickPublishAndExtract(page, frame *rod.Page, title string, step func(string), beforeFinalSubmit func(step, submitState string) error) (string, error) {
	p.dismissPopups(page)
	// 记下发布前编辑器顶层 URL,后面用「URL 离开编辑器」当成功信号之一。
	beforeURL := ""
	if info, _ := page.Info(); info != nil {
		beforeURL = info.URL
	}
	// 精确点"发布"(避开"发布设置")。
	if res, err := frame.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return false; try{b.click();}catch(_){return false;} return true; }`); err != nil || res == nil || !res.Value.Bool() {
		return "", fmt.Errorf("%w: 点「发布」失败: %v", platform.ErrPlatformDown, err)
	}

	// 发布后可能弹二次确认。确认属于第二个不可逆动作，必须先持久化 continuation
	// 检查点，并且跨 frame/page 只能解析到唯一候选后点击一次。
	time.Sleep(1500 * time.Millisecond)
	confirmClicked, err := p.clickUniqueConfirmOnce(page, frame, beforeFinalSubmit)
	if err != nil {
		return "", err
	}

	// 轮询发布结果:成功(成功弹窗/「发布成功」/离开编辑器)或被拒(频率/违规/审核不过/滑块)。
	captchaTried := false
	sawSuccessText := false // 看到**明确成功文案**(才足以在管理页查不到时仍判成功;"离开编辑器"这种模糊信号不算)
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 60*time.Second)
	defer cancel()
loop:
	for {
		select {
		case <-deadlineCtx.Done():
			break loop // 超时不立即报错:先走管理页权威确认(真发文案/链接可能整轮都没出现)
		default:
		}
		// 成功弹窗里直接给了文章链接 → 直接返回。
		if u := p.findReadCVLink(page, frame); u != "" {
			return u, nil
		}
		// 被平台拒(频率/违规/不合规)→ 不重试。
		if p.anyHasR(page, frame, `操作过于频繁|存在违规|内容不合规|包含敏感|发布失败|投稿失败|请勿频繁|标题不能为空|内容不能为空`) {
			return "", fmt.Errorf("%w: 平台拒绝发布(频率/违规/不合规/缺字段)", platform.ErrContentRejected)
		}
		// 字符图片验证码(.bili-img-verify):有识别器→自动 OCR 回填过码;无/失败→回落 ErrCaptcha(人工)。
		if cap := p.captchaSurface(page, frame); cap != nil {
			if step != nil && !captchaTried {
				step("检测到字符验证码,OCR 自动识别过码")
			}
			captchaTried = true
			if p.deps.Captcha == nil {
				return "", fmt.Errorf("%w: 发布触发字符验证码但未配识别器(人工兜底)", platform.ErrCaptcha)
			}
			if !p.solveCharCaptcha(cap) {
				return "", fmt.Errorf("%w: 字符验证码自动识别多次失败(人工兜底)", platform.ErrCaptcha)
			}
			if step != nil {
				step("字符验证码已过,等待发布结果")
			}
			continue // 过码成功,继续轮询发布结果
		}
		// 滑块 / 极验 / gaia「请完成验证」等非字符形态:绝不模拟拖拽,直接回落人工(别再傻等超时)。
		if p.sliderCaptchaPresent(page, frame) {
			return "", fmt.Errorf("%w: 发布触发滑块/极验验证(非字符码,无法自动过),需人工介入", platform.ErrCaptcha)
		}
		if !confirmClicked {
			clicked, confirmErr := p.clickUniqueConfirmOnce(page, frame, beforeFinalSubmit)
			if confirmErr != nil {
				return "", confirmErr
			}
			confirmClicked = clicked
		}
		// 明确成功文案 → 记下并结束轮询(去管理页权威确认链接)。
		if p.anyHasR(page, frame, `发布成功|投稿成功|提交成功|发表成功|正在审核|提交审核|审核中`) {
			if step != nil {
				step("检测到发布成功信号")
			}
			sawSuccessText = true
			break loop
		}
		// 顶层 URL 离开编辑器:**仅作为"提前去管理页确认"的触发,本身不算成功**(页面可能因异常/崩溃/网络跳走)。
		if p.urlLeftEditor(page, beforeURL) {
			break loop
		}
		time.Sleep(1 * time.Second)
	}

	// 权威确认:到专栏管理页看最新一篇标题是否==本文(titleLooseMatch 严格匹配,防把别的旧文误当本次结果)。
	if step != nil {
		step("到专栏管理页确认发布结果")
	}
	// ⭐审核中也有 opus 链(点卡片打开 https://www.bilibili.com/opus/<id>,审核通过后可访问;2026-06-20
	// 真站探针证实)。但刚发布后专栏管理列表里的卡片需几秒~几十秒才就绪,单次抓常落空 → URL 空。
	// 见到成功文案时**重试几轮等卡片就绪再抓**(titleLooseMatch 守住不抓错文),把审核中的 opus 链回报。
	for range 4 {
		if u := p.extractArticleURL(page, title); u != "" {
			return u, nil
		}
		if !sawSuccessText {
			break // 没见明确成功文案:不耗时重试,直接走下面的报错路径
		}
		time.Sleep(6 * time.Second)
	}
	if sawSuccessText {
		// 见过**明确成功文案**、但重试多轮仍没抓到链接(改版/审核中列表延迟更久):仍判成功,URL 留空由上层补取。
		return "", nil
	}
	// 只有"离开编辑器"等模糊信号、且管理页查无本文 → **绝不冒认成功**(可能网络故障/iframe 异常跳走),
	// 报错交上层(人工/重试)判断,宁可误判失败也不把没发出去的当已发(后者会丢内容且永不重试)。
	return "", fmt.Errorf("%w: 点发布后未确认到本文(管理页无本文、也无明确成功文案;可能网络故障或仍在处理)", platform.ErrUnknown)
}

// urlLeftEditor 顶层页 URL 是否已离开专栏编辑器(发布成功后 B站常跳走)。仍在 member.bilibili.com
// 但不再是 new-edit/new-article 编辑/落地页即算离开;被踢到 passport 不算(那是登录态问题另处理)。
func (p *Publisher) urlLeftEditor(page *rod.Page, beforeURL string) bool {
	info, _ := page.Info()
	if info == nil || info.URL == "" || info.URL == beforeURL {
		return false
	}
	u := info.URL
	if strings.Contains(u, "passport.bilibili.com") || strings.Contains(u, "/login") {
		return false
	}
	return strings.Contains(u, "member.bilibili.com") && !strings.Contains(u, "new-edit") && !strings.Contains(u, "new-article")
}

// clickUniqueConfirmOnce 跨顶层页面和编辑器 frame 只接受唯一确认候选。零候选表示
// 弹窗尚未出现，可继续只读轮询；多候选无法证明目标唯一，必须 fail closed。
func (p *Publisher) clickUniqueConfirmOnce(page, frame *rod.Page, beforeFinalSubmit func(step, submitState string) error) (bool, error) {
	resolve := func(pg *rod.Page) (int, error) {
		res, err := pg.Eval(`() => {
		const texts=['确认发布','确定发布','继续发布','确认投稿','确认','确定','继续','我知道了'];
		// **绝不点验证码/验证弹窗里的「确定」**:那会用空答案把验证码提交掉(gaia 字符码弹窗也含「确定」),
		// 毁掉后续 OCR 过码 —— 真站实测(realpub5)这正是"满篇带图真发卡死、既不过码也不报错"的根因。
		const inVerify = (el) => !!(el.closest && el.closest('.bili-img-verify,.base-verify-wrapper,.base-verify-container,.base-verify-content,[class*="verify"],[class*="geetest"],[class*="gaia"]'));
		document.querySelectorAll('[data-geo-bili-confirm="1"]').forEach(e=>e.removeAttribute('data-geo-bili-confirm'));
		const matches=[...document.querySelectorAll('button,[role=button],[class*=button]')].filter(e=>{
			if(e.offsetParent===null) return false;
			if(inVerify(e)) return false;
			const t=(e.textContent||'').trim();
			if(e.disabled||/\bdisabled\b/i.test(String(e.className))) return false;
			return texts.some(x=>t===x);
		});
		if(matches.length===1) matches[0].setAttribute('data-geo-bili-confirm','1');
		return matches.length;
	}`)
		if err != nil || res == nil {
			return 0, fmt.Errorf("%w: B站发布确认控件解析异常，禁止点击", platform.ErrUnknown)
		}
		return res.Value.Int(), nil
	}
	frameCount, err := resolve(frame)
	if err != nil {
		return false, err
	}
	pageCount, err := resolve(page)
	if err != nil {
		return false, err
	}
	if frameCount+pageCount == 0 {
		return false, nil
	}
	if frameCount+pageCount != 1 {
		return false, fmt.Errorf("%w: B站发布确认按钮不唯一，已阻止点击", platform.ErrUnknown)
	}
	if beforeFinalSubmit == nil {
		return false, fmt.Errorf("%w: 缺少 B站发布确认检查点回调", platform.ErrPlatformDown)
	}
	if err := beforeFinalSubmit("确认 B站专栏最终发布", "final_submit_continuation"); err != nil {
		return false, err
	}
	target := page
	if frameCount == 1 {
		target = frame
	}
	clicked, clickErr := target.Eval(`() => {
		const b=document.querySelector('[data-geo-bili-confirm="1"]');
		if(!b) return false;
		try { b.click(); return true; } catch (_) { return false; }
	}`)
	if clickErr != nil || clicked == nil || !clicked.Value.Bool() {
		return false, fmt.Errorf("%w: B站发布确认点击结果不确定，禁止再次点击", platform.ErrUnknown)
	}
	return true, nil
}

// articleURLFromTabURL 从浏览器标签 URL 解析出文章公开链接(opus 新格式 / read/cv 老格式)。
// 不引 regexp,纯字符串解析:取 marker 后的连续数字段。抓不到返空。
func articleURLFromTabURL(u string) string {
	for _, seg := range []struct{ marker, prefix string }{
		{"/opus/", opusURLPrefix},
		{"/read/cv", readURLPrefix},
	} {
		i := strings.Index(u, seg.marker)
		if i < 0 {
			continue
		}
		id := u[i+len(seg.marker):]
		j := 0
		for j < len(id) && id[j] >= '0' && id[j] <= '9' {
			j++
		}
		if j > 0 {
			return seg.prefix + id[:j]
		}
	}
	return ""
}

// findReadCVLink 在 page/frame 找成功弹窗里直接给的文章链接(href 含 /opus/ 或 read/cv)。
func (p *Publisher) findReadCVLink(page, frame *rod.Page) string {
	js := `() => { for (const a of document.querySelectorAll('a[href]')) { const h=a.href||''; if(/\/opus\/\d+|read\/cv\d+/.test(h)) return h; } return ''; }`
	for _, pg := range []*rod.Page{frame, page} {
		if pg == nil {
			continue
		}
		if res, err := pg.Eval(js); err == nil && res != nil {
			if u := articleURLFromTabURL(res.Value.Str()); u != "" {
				return u
			}
		}
	}
	return ""
}

// anyHasR 在 page 或编辑器 frame 任一处正则命中文本即 true。
func (p *Publisher) anyHasR(page, frame *rod.Page, re string) bool {
	if has, _, _ := page.HasR("*", re); has {
		return true
	}
	if frame != nil {
		if has, _, _ := frame.HasR("*", re); has {
			return true
		}
	}
	return false
}

// sliderCaptchaPresent 判断发布后是否弹了「滑块/极验/gaia 请完成验证」这类**非字符**验证(我们绝不
// 模拟拖拽,统一回落人工)。真站实测(PROBE_PUBLISH):gaia 按风险择一下发,字符码走 .bili-img-verify
// 可 OCR 自动过,滑块形态文案是「请完成验证」+ 顶层 geetest/slider 元素 —— 旧正则只认「请按住滑块…」
// 漏了「请完成验证」,导致滑块时既不 OCR 也不回落、傻等 45s 超时报「未检测到成功信号」。
func (p *Publisher) sliderCaptchaPresent(page, frame *rod.Page) bool {
	if p.anyHasR(page, frame, `请按住滑块|拖动滑块|向右滑动|向右拖动|滑动验证|滑动完成验证|安全验证|请完成验证|完成下方验证|拖动下方滑块`) {
		return true
	}
	// 元素特征:geetest / gaia 滑块容器(顶层页优先,其次编辑器 frame)。不用宽泛的 [class*=slider]
	// 以免误命中编辑器自身控件。
	js := `() => { for (const s of ['.geetest_box','.geetest_slider','.geetest_radar_tip','.gt_slider_knob','.gt_holder','[class*="geetest"]','[class*="gaia-vgate"]']) { try { const e=document.querySelector(s); if (e && e.offsetParent!==null) return true; } catch(_){} } return false; }`
	for _, pg := range []*rod.Page{page, frame} {
		if pg == nil {
			continue
		}
		if r, _ := pg.Eval(js); r != nil && r.Value.Bool() {
			return true
		}
	}
	return false
}

// captchaSurface 返回承载字符验证码弹窗(.bili-img-verify)的 surface:
// 编辑器 frame 优先(真站实测弹在 york/read-editor frame 内),其次顶层页;都没有返回 nil。
func (p *Publisher) captchaSurface(page, frame *rod.Page) *rod.Page {
	if frame != nil {
		if has, _, _ := frame.Has(`.bili-img-verify`); has {
			return frame
		}
	}
	if has, _, _ := page.Has(`.bili-img-verify`); has {
		return page
	}
	return nil
}

// solveCharCaptcha 自动求解 B站发布弹的扭曲字符验证码:
// 读 .bili-img-verify 内验证码图(data:base64)→ OCR(p.deps.Captcha)→ 原生 setter 回填
// input.code-input → 点 a.confirm → 弹窗消失即过;未过点 .img-reset「换一张」刷新重试,
// 最多 maxTries 次。过码返回 true,全失败返回 false(调用方回落人工)。
//
// 命门(真站实测,与 explore_test.go 的 PROBE_SOLVE 同源):
//   - 确定按钮是 <a class="confirm"> 不是 button;
//   - 回填须原生 value setter + 派发 input/change(Vue 受控组件直改 .value 不认);
//   - 失败靠点「换一张」(span.img-reset)刷新当前弹窗,而非重开。
func (p *Publisher) solveCharCaptcha(fr *rod.Page) bool {
	const maxTries = 6
	for attempt := 0; attempt < maxTries; attempt++ {
		if p.captchaGone(fr) {
			return true
		}
		srcRes, err := fr.Eval(`() => { const i=document.querySelector('.bili-img-verify img'); return i ? (i.getAttribute('src')||i.src||'') : ''; }`)
		if err != nil || srcRes == nil {
			return false
		}
		src := srcRes.Value.Str()
		if !strings.HasPrefix(src, "data:image") {
			time.Sleep(500 * time.Millisecond) // 图还没渲染好,等一下再读
			continue
		}
		comma := strings.IndexByte(src, ',')
		if comma < 0 {
			return false
		}
		data, derr := base64.StdEncoding.DecodeString(src[comma+1:])
		if derr != nil || len(data) == 0 {
			return false
		}
		code, oerr := p.deps.Captcha.Recognize(data)
		if oerr != nil || strings.TrimSpace(code) == "" {
			p.refreshCaptcha(fr)
			continue
		}
		// 回填(原生 value setter + input/change)。
		_, _ = fr.Eval(`(code) => { const el=document.querySelector('.bili-img-verify input.code-input, .bili-img-verify input[type=text]'); if(!el) return; el.focus(); const s=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set; s.call(el, code); el.dispatchEvent(new Event('input',{bubbles:true})); el.dispatchEvent(new Event('change',{bubbles:true})); }`, code)
		// 点"确定"(a.confirm)。
		_, _ = fr.Eval(`() => { const b=document.querySelector('.bili-img-verify .confirm'); if(b) b.click(); }`)
		time.Sleep(2500 * time.Millisecond)
		if p.captchaGone(fr) {
			return true
		}
		p.refreshCaptcha(fr) // 未过:换一张再来
	}
	return false
}

// captchaGone 验证码弹窗已消失或不可见(= 过码成功/被关闭)。
func (p *Publisher) captchaGone(fr *rod.Page) bool {
	res, err := fr.Eval(`() => { const v=document.querySelector('.bili-img-verify'); return !v || v.offsetParent===null; }`)
	return err == nil && res != nil && res.Value.Bool()
}

// refreshCaptcha 点「换一张」(span.img-reset)刷新验证码图,等新图加载。
func (p *Publisher) refreshCaptcha(fr *rod.Page) {
	_, _ = fr.Eval(`() => { const r=document.querySelector('.bili-img-verify .img-reset'); if(r) r.click(); }`)
	time.Sleep(1300 * time.Millisecond)
}

// extractArticleURL 发布成功后到图文管理页(upload-manager/opus)取**最新一篇**专栏文章的
// 公开链接。专栏列表在内嵌 `opus/management` iframe 里;列表项无直接 href,**点标题会新标签
// 打开公开页** `https://www.bilibili.com/opus/<id>`(B站新版专栏统一 opus 格式)→ 捕获该标签
// URL 解析出链接。抓不到返回空串(发文已成功,审核通过后可在管理页补取)。
//
// expectTitle 非空时**作为权威成功判定**:最新一篇标题必须与之宽松匹配(去空白后互含)才认这是
// 本次发布的结果并取链接;不匹配返回空串(防把管理页里别的旧文误当本次结果 → 假阳性把失败当成功)。
// 传空串则退化为旧行为(不校验标题,纯取最新一篇)。
func (p *Publisher) extractArticleURL(page *rod.Page, expectTitle string) string {
	if err := page.Navigate(p.ContentURL); err != nil {
		return ""
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	time.Sleep(3 * time.Second)

	// 进 opus/management iframe(专栏列表所在)。
	var mfr *rod.Page
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && mfr == nil {
		if ifrs, _ := page.Elements("iframe"); ifrs != nil {
			for _, ifr := range ifrs {
				if s, _ := ifr.Attribute("src"); s != nil && strings.Contains(*s, "opus/management") {
					if fr, e := ifr.Frame(); e == nil {
						mfr = fr.Context(page.GetContext())
						break
					}
				}
			}
		}
		if mfr == nil {
			time.Sleep(1 * time.Second)
		}
	}
	if mfr == nil {
		return ""
	}
	// 切到「专栏」子 tab(best-effort)。合成/JS 点击:免疫前台抢焦点 —— 这只是管理页里的纯 SPA
	// 子 tab 切换(非 isTrusted 刚需),共享 viewer 不停 bringToFront 时真实 MustClick 可能落到错 tab
	// 静默失败;合成 click 走 Runtime.evaluate 与前台/焦点无关。即便切偏,后续 titleLooseMatch 权威
	// 门槛也只会取不到链接、绝不会假阳性。匹配规则同原 ElementR("*","^专栏$"):DOM 序首个整文本=="专栏"。
	_, _ = mfr.Eval(`() => { const el=[...document.querySelectorAll('*')].find(e=>(e.textContent||'').trim()==='专栏' && e.offsetParent!==null); if(el){ try{el.click();}catch(_){} } return true; }`)
	time.Sleep(3 * time.Second)
	// 标记最新(第一篇)文章标题,并回读其标题文本(用于 expectTitle 权威校验)。
	res, e := mfr.Eval(`() => { const h=document.querySelector('.opus-card-meta__title h3, [class*=card] h3, h3'); if(!h) return ''; (h.closest('a')||h).setAttribute('data-geo-art','1'); return (h.textContent||'').trim(); }`)
	if e != nil || res == nil {
		return ""
	}
	latestTitle := res.Value.Str()
	if latestTitle == "" {
		return ""
	}
	if expectTitle != "" && !titleLooseMatch(latestTitle, expectTitle) {
		return "" // 最新一篇不是本文 → 不冒认成功
	}
	el, e := mfr.Timeout(4 * time.Second).Element(`[data-geo-art="1"]`)
	if e != nil {
		return ""
	}
	_ = rod.Try(func() { el.Timeout(4 * time.Second).ScrollIntoView() })
	_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() }) // 点标题 → 新标签打开公开页
	// 捕获新标签 URL,解析 opus/read.cv 链接。
	browser := page.Browser()
	capDeadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(capDeadline) {
		if pages, _ := browser.Pages(); pages != nil {
			for _, pg := range pages {
				if info, _ := pg.Info(); info != nil {
					if u := articleURLFromTabURL(info.URL); u != "" {
						return u
					}
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return ""
}
