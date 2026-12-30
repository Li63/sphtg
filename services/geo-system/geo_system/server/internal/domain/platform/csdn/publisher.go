// Package csdn CSDN 自媒体浏览器发文适配器(每平台专用 Go publisher,仿旧
// Python worker/geo_worker/publishers/csdn.py + 样板 baijiahao 包)。
//
// 编辑器形态(2026-05-17 真站实测,见 csdn.py 头注释):
//   - 标题:`<textarea id="txtTitle">`,长度 5~100 字。
//   - 正文:CKEditor 4 —— `<iframe class="cke_wysiwyg_frame">` 里
//     `<body class="cke_editable" contenteditable="true">`;灌正文走 CKEditor 官方
//     API `CKEDITOR.instances[k].setData(html)`(在**父页面** window 上,不是 iframe 内),
//     setData 失败兜底直接写 iframe body.innerHTML + 派发 input/change。
//   - 标签:**必填(至少 1 个)**。先点「添加文章标签」触发,出来
//     `input[placeholder*="标签"]`,逐个 type + Enter 添加。
//   - 封面:CSDN **不强制**封面(不传也能发,平台会自动取正文首图);本适配器不设封面
//     (发布弹窗里的封面控件未在真站校准,留待 explore 探针确认后再补)。
//   - 发布:右上橙色按钮 `<button><span>发布博客</span></button>`;点后可能直接发,
//     也可能弹二次确认(确认发布/立即发布),成功后跳到
//     `https://blog.csdn.net/<user>/article/details/<id>`。新号首篇可能进审核。
//
// 命门见 docs/platform-publisher-rules.md 3.4 与 docs/selfmedia-browser-publisher-playbook.md。
package csdn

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
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	"github.com/yuanxujie/geo-system/internal/render/inlinestyle"
)

// Code 平台内部唯一标识。
const Code = "csdn"

// 默认线上 URL(测试可通过字段覆盖指向本地假编辑器)。
const (
	defaultEditorURL = "https://mp.csdn.net/mp_blog/creation/editor"
	defaultHomeURL   = "https://mp.csdn.net/"
	defaultManageURL = "https://mp.csdn.net/mp_blog/manage/article"
	// 文章公开链接根:blog.csdn.net/<user>/article/details/<id>。
	articleURLBase = "https://blog.csdn.net"
)

// 标题/正文长度约束(同旧 csdn.py)。
const (
	titleMinLen   = 5
	titleMaxLen   = 100
	contentMinLen = 50
	maxTags       = 5
	summaryMaxLen = 256 // CSDN 摘要上限(同旧 csdn.py)
)

// defaultTags 标签必填,调用方没给关键词时的兜底(同旧 csdn.py 的 _DEFAULT_TAGS)。
var defaultTags = []string{"AI", "经验分享"}

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher CSDN 适配器。
type Publisher struct {
	deps platform.Deps

	// EditorURL/HomeURL/ManageURL 默认线上,测试覆盖成本地假编辑器服务地址。
	EditorURL string
	HomeURL   string
	ManageURL string
}

// New 构造一个 CSDN publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:      deps,
		EditorURL: defaultEditorURL,
		HomeURL:   defaultHomeURL,
		ManageURL: defaultManageURL,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "CSDN" }

// Login CSDN 无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入或交互式登录。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: CSDN 请用 Cookie-Editor 导入 cookie 或交互式登录", platform.ErrUnsupported)
}

// CheckHealth 打开后台首页,看是否被踢到 passport 判定登录态。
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
	_ = page.WaitLoad()
	if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "passport.csdn.net") {
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 passport,cookie 已失效", QuotaLeft: -1}, nil
	}
	return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: CSDN stats 未实现", platform.ErrUnsupported)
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

	// 0) 文章字段先校验(长度不达标直接当内容被拒,不进浏览器)。
	title := strings.TrimSpace(article.Title)
	if n := len([]rune(title)); n < titleMinLen || n > titleMaxLen {
		return platform.PublishResult{}, fmt.Errorf("%w: CSDN 标题长度 %d 不在 [%d,%d]", platform.ErrContentRejected, n, titleMinLen, titleMaxLen)
	}
	if n := len([]rune(strings.TrimSpace(article.Content))); n < contentMinLen {
		return platform.PublishResult{}, fmt.Errorf("%w: CSDN 正文长度 %d < %d", platform.ErrContentRejected, n, contentMinLen)
	}
	tags := resolveTags(article.Keywords)

	// 1) 注入登录态(发文前还原 cookie)。
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 注入 cookie: %v", platform.ErrLoginRequired, err)
	}
	step("打开编辑器")
	if err := page.Navigate(p.EditorURL); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开编辑器: %v", platform.ErrPlatformDown, err)
	}
	// CSDN 编辑器是 SPA,导航后常再做客户端重定向;容忍 WaitLoad 报错,真正"加载好"
	// 以标题框出现为准(见 fillTitle)。
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	p.dismissOverlays(page) // 关新手引导/活动浮层(best-effort;假编辑器无此元素=no-op)

	// 2) 登录态/风控自检:被踢登录页 / 验证码 / 封号 立即按对应错误码中止。
	if err := p.guardLoginCaptchaBan(page); err != nil {
		return platform.PublishResult{}, err
	}

	// 3) 标题(textarea#txtTitle)。
	step("填标题")
	if err := p.fillTitle(page, title); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 正文 + 内嵌图(CKEditor iframe)。
	step("填正文与插图")
	if err := p.fillBody(page, article); err != nil {
		return platform.PublishResult{}, err
	}

	// 4b) 摘要(可选;CSDN 不填会自动取正文前 256 字)。best-effort,不阻断发布。
	if s := strings.TrimSpace(article.Summary); s != "" {
		step("填摘要")
		p.fillSummary(page, s)
	}

	// 5) 标签(必填)。
	step("填标签")
	if err := p.fillTags(page, tags); err != nil {
		return platform.PublishResult{}, err
	}

	// 6) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
	if opts.DryRun {
		if _, err := p.findPublishButton(page, 15*time.Second); err != nil {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到「发布博客」按钮: %v", platform.ErrPlatformDown, err)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if opts.BeforeFinalSubmit == nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 缺少最终提交检查点回调，已阻止真实发布", platform.ErrPlatformDown)
	}
	url, err := p.clickPublishAndExtract(page, title, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	// CSDN 新发文章一律先进「审核中」:此 /article/details/<id> 链接审核通过前只有**登录 CSDN 的作者本人**
	// 能看,匿名/他人看不到,审核通过后才完全公开(与头条 item/<id>、网易公开直链同契约)。如实提示,
	// 避免用户以为"返回的链接打不开"。CSDN 一条链接两用(作者登录可看 + 审核后公开),无需额外预览链。
	step("发布成功(审核中):公开链接审核通过后对所有人生效;审核中需登录 CSDN 作者账号查看")
	return platform.PublishResult{URL: url, PublishedAt: time.Now()}, nil
}

// resolveTags 把文章关键词规范成 CSDN 标签:去空、去重、封顶 maxTags;空则用默认。
func resolveTags(keywords []string) []string {
	out := make([]string, 0, maxTags)
	seen := map[string]bool{}
	for _, k := range keywords {
		k = strings.TrimSpace(k)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
		if len(out) >= maxTags {
			break
		}
	}
	if len(out) == 0 {
		return append([]string(nil), defaultTags...)
	}
	return out
}

// dismissOverlays 关掉编辑器可能弹出的新手引导/活动浮层(吞点击的高 z 遮罩)。
// best-effort,失败忽略。仿 baijiahao.dismissTour。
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
		document.querySelectorAll('div,svg,section').forEach(el => {
			try {
				const cs = getComputedStyle(el);
				const z = parseInt(cs.zIndex)||0;
				const r = el.getBoundingClientRect();
				const cls = String(el.className);
				if (z >= 1000 && (cs.position==='fixed'||cs.position==='absolute') && r.width>500 && r.height>500
					&& /mask|overlay|tour|guide|novice/i.test(cls)) {
					el.style.display='none'; el.style.pointerEvents='none';
				}
			} catch(e){}
		});
		return true;
	}`
	_, _ = browserkit.EvalScript(page, js)
}

// captcha 命中关键词(URL/正文文案/DOM 选择器),仿旧 csdn.py。
var (
	captchaURLHints  = []string{"captcha", "verify", "safecheck"}
	captchaTextHints = []string{"安全验证", "请完成验证", "请按住滑块", "拖动滑块", "向右滑动", "异常登录", "环境异常"}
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
	if strings.Contains(url, "passport.csdn.net") {
		return fmt.Errorf("%w: 被重定向到 passport,cookie 已失效", platform.ErrLoginRequired)
	}
	lowURL := strings.ToLower(url)
	for _, h := range captchaURLHints {
		if strings.Contains(lowURL, h) {
			return fmt.Errorf("%w: URL 命中验证码特征 %q", platform.ErrCaptcha, h)
		}
	}
	// 取一段正文文本做文案匹配(取不到不报错)。
	body := ""
	if res, err := page.Eval(`() => (document.body && document.body.innerText || '').slice(0, 5000)`); err == nil && res != nil {
		body = res.Value.Str()
	}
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

// fillTitle 把标题填进 textarea#txtTitle。
//
// 用「原生 value setter + dispatch input/change」直接写入(JS,走 Runtime.evaluate 在页面
// 上下文同步执行,免疫生产无头多 tab + viewer 抢前台导致的 CDP InsertText 静默落空);末尾
// 回读 #txtTitle.value 校验,不达标报错(以最终值为准,比"点了就算"更稳)。
func (p *Publisher) fillTitle(page *rod.Page, title string) error {
	el, err := browserkit.WaitVisibleBy(page, "css", "#txtTitle", "", 30*time.Second)
	if err != nil {
		return fmt.Errorf("%w: 标题框 #txtTitle 未出现: %v", platform.ErrPlatformDown, err)
	}
	// 合成/JS:免疫抢焦点 —— focus + 原生 value setter + 派发 input/change(React 受控框也认)。
	// 替代原 el.Focus()+SelectAllText()+el.Input()(走 CDP Input 域、发往前台 tab 的焦点元素;
	// 生产共享 headless 多 tab + viewer 不停 bringToFront 抢前台时会落到错 tab/没焦点的元素而静默
	// 落空)。原生 setter 本是先前回读不一致时的兜底,这里直接提为主路径,在页面 JS 上下文同步执行,
	// 与前台/焦点无关;末尾仍回读校验(以最终值为准,比"点了就算"更稳)。
	if _, err := el.Eval(`(t) => {
		this.focus();
		const proto = Object.getPrototypeOf(this);
		const desc = Object.getOwnPropertyDescriptor(proto, 'value');
		if (desc && desc.set) { desc.set.call(this, t); } else { this.value = t; }
		this.dispatchEvent(new Event('input', {bubbles:true}));
		this.dispatchEvent(new Event('change', {bubbles:true}));
		return true;
	}`, title); err != nil {
		return fmt.Errorf("%w: 注入标题: %v", platform.ErrUnknown, err)
	}
	if got := strings.TrimSpace(p.readTitle(page)); got != title {
		return fmt.Errorf("%w: 标题填入校验失败 got=%q", platform.ErrUnknown, got)
	}
	return nil
}

// readTitle 读回 #txtTitle 当前值。
func (p *Publisher) readTitle(page *rod.Page) string {
	res, err := page.Eval(`() => { const el=document.querySelector('#txtTitle'); return el ? (el.value||'') : ''; }`)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// fillBody 把文章正文灌进 CKEditor(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头的一级标题;用 goldmark(与系统媒体广场同款)把
//	   markdown 渲染成干净 HTML(<h2>/<p>/<strong>/<ul>/<img> …),绝不让 ## / **
//	   / ![]() 字面漏进自媒体正文;
//	② 正文里每张内嵌图先上传到 CSDN 图床(合成 paste→csdnimg.cn URL),按**原位置**
//	   替换 src;无本地文件或上传失败的整个 <img> 删掉(不留外链/语法);
//	③ 用 CKEditor 官方 setData 一次性灌入,保留标题/加粗/列表/图片的结构与顺序。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) error {
	iframeEl, err := page.Timeout(20 * time.Second).Element("iframe.cke_wysiwyg_frame")
	if err != nil {
		return fmt.Errorf("%w: CKEditor iframe 未出现: %v", platform.ErrPlatformDown, err)
	}
	frame, err := iframeEl.Frame()
	if err != nil {
		return fmt.Errorf("%w: 拿 CKEditor iframe 失败: %v", platform.ErrPlatformDown, err)
	}
	frame = frame.Context(page.GetContext())

	md := browserkit.StripLeadingTitle(article.Content)
	html := browserkit.RenderMarkdownToHTML(md)
	if strings.TrimSpace(html) == "" {
		html = "<p></p>"
	}
	html = p.uploadAndRewriteImages(frame, html, article.InlineImages)
	// 行内样式注入(行距/段距/首行缩进/图片留白):CKEditor4 的 setData 保留行内样式
	// (兜底 innerHTML 直写更是原样)。必须放在 uploadAndRewriteImages 之后——
	// 它会把 <img> 重建成裸 `<img src="cdn" />`,先注入的话图片样式会被静默丢掉。
	html = inlinestyle.Apply(html)
	return p.setCKEditorBody(page, frame, html)
}

var (
	htmlImgTagRE = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	imgSrcRE     = regexp.MustCompile(`(?i)\bsrc\s*=\s*"([^"]*)"`)
)

// uploadAndRewriteImages 把 HTML 里每个 <img> 上传到 CSDN 图床、原位换成 csdnimg.cn
// <img>;无本地文件或上传失败的 <img> 整段删除(绝不把外链/相对路径/markdown 语法留在正文)。
func (p *Publisher) uploadAndRewriteImages(frame *rod.Page, html string, inline map[string]string) string {
	return htmlImgTagRE.ReplaceAllStringFunc(html, func(tag string) string {
		m := imgSrcRE.FindStringSubmatch(tag)
		if len(m) < 2 || m[1] == "" {
			return ""
		}
		local := resolveInlineLocal(m[1], inline)
		if local == "" {
			return ""
		}
		cdnURL, err := p.uploadInlineImage(frame, local)
		if err != nil || cdnURL == "" {
			return ""
		}
		return `<img src="` + escapeHTML(cdnURL) + `" />`
	})
}

// uploadInlineImage 合成 ClipboardEvent('paste') 喂 CKEditor 的 contenteditable body,
// 让 CSDN 自己把图 POST 到图床,再读回新插入 <img> 的 csdnimg.cn 公网 URL(优先取 CKEditor
// 存真 URL 的 data-cke-saved-src)。返回公网 URL。
//
// 命门(真站实测 2026-06-07):
//   - CKEditor 收到 paste 会**瞬间**插入图片 widget(含 data:gif 拖拽手柄),故"3s 内没有
//     任何新 img"=这次合成 paste 没被 CKEditor 接住(偶发竞态)→ 重新 paste;已接住(出现
//     新 img)就耐心等上传出 csdnimg。不加重试时实测 3 张偶发只成 2 张。
//   - 不删捕获到的 img(CKEditor widget 删 DOM 会被模型回灌/弄乱),改**标记 seen**;反正
//     uploadAndRewriteImages 跑完后 setCKEditorBody 会用干净 HTML 整体 setData 重灌正文。
func (p *Publisher) uploadInlineImage(frame *rod.Page, localPath string) (string, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", fmt.Errorf("读图失败: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	mime := mimeFromExt(localPath)
	name := filepath.Base(localPath)

	const markSeenJS = `() => { document.querySelectorAll('img').forEach(im=>im.setAttribute('data-geo-seen','1')); return true; }`
	const pasteJS = `(b64, mime, name) => {
		const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
		const file = new File([arr], name, {type: mime});
		const dt = new DataTransfer();
		dt.items.add(file);
		const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
		Object.defineProperty(evt, 'clipboardData', {value: dt}); // 部分 Chromium 不让 ctor 传,强覆盖兜底
		const body = document.body;
		body.focus();
		body.dispatchEvent(evt);
		return true;
	}`
	// 读新 img 的 csdnimg.cn URL:优先 data-cke-saved-src(CKEditor 存真 URL 处),回退 src。
	const readJS = `() => {
		const im=[...document.querySelectorAll('img:not([data-geo-seen])')].find(x=>/csdnimg\.cn/i.test((x.getAttribute('data-cke-saved-src')||'')+' '+(x.getAttribute('src')||x.src||'')));
		if(!im) return '';
		return im.getAttribute('data-cke-saved-src')||im.getAttribute('src')||im.src||'';
	}`
	const anyNewJS = `() => document.querySelectorAll('img:not([data-geo-seen])').length > 0`

	if _, err := frame.Eval(markSeenJS); err != nil {
		return "", fmt.Errorf("标记既有图失败: %w", err)
	}

	const maxAttempts = 3
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if _, err := frame.Eval(pasteJS, b64, mime, name); err != nil {
			return "", fmt.Errorf("派发 paste: %w", err)
		}
		registered := false
		regDeadline := time.Now().Add(3 * time.Second) // 3s 内无新 img = paste 没触发
		upDeadline := time.Now().Add(25 * time.Second) // 触发后等上传出 csdnimg
		for time.Now().Before(upDeadline) {
			if res, e := frame.Eval(readJS); e == nil && res != nil {
				if u := res.Value.Str(); u != "" {
					// 标记 seen(不删 DOM,避免动 CKEditor widget),后续 setData 整体重灌。
					_, _ = frame.Eval(`() => { const im=[...document.querySelectorAll('img:not([data-geo-seen])')].find(x=>/csdnimg\.cn/i.test((x.getAttribute('data-cke-saved-src')||'')+' '+(x.getAttribute('src')||x.src||''))); if(im) im.setAttribute('data-geo-seen','1'); }`)
					return u, nil
				}
			}
			if !registered {
				if r, _ := frame.Eval(anyNewJS); r != nil && r.Value.Bool() {
					registered = true // CKEditor 已插入 widget,上传进行中
				} else if time.Now().After(regDeadline) {
					break // paste 没触发,跳出去重试 paste
				}
			}
			time.Sleep(500 * time.Millisecond)
		}
		if registered {
			// 已触发但 25s 没出 csdnimg(罕见上传卡死)→ 不重试,避免重复图。
			break
		}
		_, _ = frame.Eval(markSeenJS) // 重试前重标 seen,保持干净起点
	}
	return "", fmt.Errorf("未拿到 csdnimg.cn URL(paste 未触发或上传超时)")
}

// setCKEditorBody 用 CKEditor 官方 API 一次性灌入结构化 HTML;拿不到 CKEDITOR 实例
// 时兜底直接写 iframe body.innerHTML + 派发 input/change(让 CKEditor model 同步)。
//
// 注意:CKEDITOR 实例挂在**父页面** window 上(不是 iframe 内),故 setData 在 page 执行;
// 兜底的 innerHTML 写在 iframe frame 上。
func (p *Publisher) setCKEditorBody(page *rod.Page, frame *rod.Page, html string) error {
	res, err := page.Eval(`(html) => {
		if (!window.CKEDITOR || !window.CKEDITOR.instances) return false;
		const keys = Object.keys(window.CKEDITOR.instances);
		if (keys.length === 0) return false;
		try { window.CKEDITOR.instances[keys[0]].setData(html); return true; } catch(e) { return false; }
	}`, html)
	if err == nil && res != nil && res.Value.Bool() {
		return nil
	}
	// 兜底:直接写 iframe body。
	if _, err := frame.Eval(`(html) => {
		document.body.innerHTML = html;
		document.body.dispatchEvent(new Event('input', {bubbles:true}));
		document.body.dispatchEvent(new Event('change', {bubbles:true}));
		return true;
	}`, html); err != nil {
		return fmt.Errorf("%w: 灌正文 HTML(setData 与兜底均失败): %v", platform.ErrUnknown, err)
	}
	return nil
}

// fillSummary 填文章摘要(可选)。真站可见摘要框是 textarea[placeholder*=摘要]
// (注意 #txtTitle 同 el_mcm-textarea__inner 类名,靠 placeholder 区分;#txtSammary 是
// 隐藏的旧绑定框,vis=false)。摘要超 256 字截断。
//
// best-effort:找不到/填不进都不阻断发布 —— CSDN 摘要非必填,不填会自动取正文前 256 字。
func (p *Publisher) fillSummary(page *rod.Page, summary string) {
	if r := []rune(summary); len(r) > summaryMaxLen {
		summary = string(r[:summaryMaxLen])
	}
	el, err := browserkit.WaitVisibleBy(page, "css", `textarea[placeholder*="摘要"]`, "", 5*time.Second)
	if err != nil {
		return
	}
	// 合成/JS:免疫抢焦点 —— focus + 原生 value setter + 派发 input/change,替代
	// el.Focus()+SelectAllText()+el.Input()(CDP Input 域抢焦点时静默落空)。摘要非必填,
	// best-effort 不阻断;在 WaitVisibleBy 命中的那个可见摘要框(this)上原位写值
	// (querySelector 可能抓到隐藏的 #txtSammary 旧框,故用元素自身的 el.Eval 而非按选择器)。
	_, _ = el.Eval(`(t) => {
		this.focus();
		const proto = Object.getPrototypeOf(this);
		const desc = Object.getOwnPropertyDescriptor(proto, 'value');
		if (desc && desc.set) { desc.set.call(this, t); } else { this.value = t; }
		this.dispatchEvent(new Event('input', {bubbles:true}));
		this.dispatchEvent(new Event('change', {bubbles:true}));
		return true;
	}`, summary)
}

// fillTags 添加文章标签(CSDN 必填,至少 1 个)。
//
// 流程:滚到表单区 → 标签 input 不可见就先点「添加文章标签」触发 → 逐个 focus + 清空 +
// type + Enter 添加。input 受控,用 el.Input(CDP InsertText) 触发真实输入事件。
func (p *Publisher) fillTags(page *rod.Page, tags []string) error {
	if len(tags) == 0 {
		return fmt.Errorf("%w: CSDN 标签必填但解析为空", platform.ErrContentRejected)
	}
	// 滚到底,让表单/标签区进入视口(否则点击可能被 viewport 截断)。
	_, _ = page.Eval(`() => { window.scrollTo(0, document.body.scrollHeight); return true; }`)
	time.Sleep(400 * time.Millisecond)

	const tagInputSel = `input[placeholder*="标签"]`
	// 标签 input 默认隐藏,要点触发按钮才显出。先短等(已展开就跳过);不可见再点触发。
	in, err := browserkit.WaitVisibleBy(page, "css", tagInputSel, "", 2*time.Second)
	if err != nil {
		p.revealTagInput(page)
		in, err = browserkit.WaitVisibleBy(page, "css", tagInputSel, "", 10*time.Second)
		if err != nil {
			return fmt.Errorf("%w: 标签输入框未出现: %v", platform.ErrPlatformDown, err)
		}
	}
	for _, t := range tags {
		if err := in.Focus(); err != nil {
			// 受控父节点可能拦 focus,JS 兜底聚焦。
			_, _ = page.Eval(`(sel) => { const el=document.querySelector(sel); if(el) el.focus(); }`, tagInputSel)
		}
		_ = in.SelectAllText() // 清掉残留
		if err := in.Input(t); err != nil {
			return fmt.Errorf("%w: 输入标签 %q: %v", platform.ErrUnknown, t, err)
		}
		time.Sleep(300 * time.Millisecond)
		if err := in.Type(input.Enter); err != nil {
			return fmt.Errorf("%w: 提交标签 %q: %v", platform.ErrUnknown, t, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil
}

// revealTagInput 点开标签输入框。真站实测(2026-06-07):触发是 button.tag__btn-tag,
// **必须 rod 真实点击该按钮**才会显出输入框 —— 点外层容器 div 或合成 .click() 都不生效。
// 类名漂移时回退按文案点「添加文章标签」(最内层)。
func (p *Publisher) revealTagInput(page *rod.Page) {
	if btn, e := page.Timeout(8 * time.Second).Element(`button.tag__btn-tag`); e == nil {
		_ = btn.ScrollIntoView()
		if rod.Try(func() { btn.Timeout(5 * time.Second).MustClick() }) == nil {
			return
		}
	}
	p.clickByTexts(page, 6*time.Second, "添加文章标签", "添加标签")
}

// findPublishButton 找右上「发布博客」按钮元素(优先 span 文案精确匹配的 button,
// 避开页面顶部含「发布博客」字样的 dropdown 标题/toast)。
func (p *Publisher) findPublishButton(page *rod.Page, timeout time.Duration) (*rod.Element, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			const btns=[...document.querySelectorAll('button')];
			let b=btns.find(x=>{const s=x.querySelector('span'); return s && s.textContent.trim()==='发布博客' && x.offsetParent!==null;});
			if(!b) b=btns.find(x=>x.textContent.trim()==='发布博客' && x.offsetParent!==null);
			if(!b) return false;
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
	return nil, fmt.Errorf("未找到「发布博客」按钮")
}

// clickPublishAndExtract 点「发布博客」→ 处理二次确认 → 检测成功/被拒 → 抓原文链接。
// titleHint 用于在内容管理页按标题定位刚发的那篇(避免抓到列表里更早的旧文章 = "假发布"观感)。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, titleHint string, beforeFinalSubmit func(step, submitState string) error) (string, error) {
	_, err := p.findPublishButton(page, 15*time.Second)
	if err != nil {
		return "", fmt.Errorf("%w: 发布按钮未出现: %v", platform.ErrPlatformDown, err)
	}
	p.dismissOverlays(page) // 清掉可能挡住发布按钮的引导/活动浮层
	// 首个不可逆事件必须紧跟同步 checkpoint；JS click 一旦返回异常/假值，
	// 是否已送达不可证明，只能 unknown，绝不得 Rod fallback 二次点击。
	if err := dispatchIrreversibleClick(
		beforeFinalSubmit,
		"提交 CSDN 最终发布",
		"final_submit_started",
		"CSDN 最终发布",
		func() (bool, error) {
			res, evalErr := page.Eval(`() => { const b=document.querySelector('[data-geo-publish="1"]'); if(b){ b.click(); return true;} return false; }`)
			return evalErr == nil && res != nil && res.Value.Bool(), evalErr
		},
	); err != nil {
		return "", err
	}

	// 点发布后可能弹二次确认。候选必须唯一，且点击前先落
	// final_submit_continuation；点击异常同样 unknown，不得重扫/重点。
	time.Sleep(1500 * time.Millisecond)
	if _, err := p.clickPublishConfirmationOnce(page, 3*time.Second, beforeFinalSubmit); err != nil {
		return "", err
	}

	// 轮询发布结果:成功(URL 跳 article/details / 成功页「发布成功!正在审核中」)或被拒。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 60*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			if has, _, _ := page.HasR("*", `发布成功|提交成功|已发布`); has {
				if u := p.grabArticleURL(page, titleHint); u != "" {
					return u, nil
				}
				return p.ManageURL, nil // 成功但抓不到直链,返回内容管理页作线索
			}
			// 失败时把页面现场(可见按钮 + 可见提示文案)写进错误,让红字"发布失败"可远程定位真因
			// (是按钮没点中/发布设置抽屉没推进、还是被某条未覆盖的校验文案拦下),而非只有一句"未检测到成功信号"。
			return "", fmt.Errorf("%w: 点发布后未检测到成功信号(60s 内既未出现成功页/直链,也未命中已知拒绝文案)%s", platform.ErrUnknown, p.publishStuckHint(page))
		default:
		}

		// 验证码冒出来(绝不模拟)。
		if has, _, _ := page.HasR("*", `安全验证|请完成验证|拖动滑块`); has {
			return "", fmt.Errorf("%w: 发布前后出现验证码,需人工处理", platform.ErrCaptcha)
		}
		// 被平台拒(频控/字段缺失→不重试;风控/违规→封号语义)。
		if has, _, _ := page.HasR("*", `账号异常|账号违规|存在风险`); has {
			return "", fmt.Errorf("%w: CSDN 风控拦截", platform.ErrAccountBanned)
		}
		if has, _, _ := page.HasR("*", `操作过于频繁|请稍后再试`); has {
			return "", fmt.Errorf("%w: CSDN 操作过于频繁(限流)", platform.ErrRateLimit)
		}
		if has, _, _ := page.HasR("*", `标签不能为空|标题不能为空|正文不能为空|内容不能为空`); has {
			return "", fmt.Errorf("%w: CSDN 必填项缺失(标题/正文/标签)", platform.ErrContentRejected)
		}

		// 成功 1:URL 直接跳到文章详情页。
		if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "/article/details/") {
			return info.URL, nil
		}
		// 成功 2:当前页已有 article/details 直链(成功页「查看文章」)→ 直接返回(不依赖文案)。
		if u := articleHrefOnPage(page); u != "" {
			return u, nil
		}
		// 成功 3(早判,别等 60s):出现「发布成功!正在审核中」文案但还没出直链 → 去管理页抓。
		if has, _, _ := page.HasR("*", `发布成功|提交成功|正在审核|发表成功`); has {
			if u := p.extractArticleURL(page, titleHint); u != "" {
				return u, nil
			}
			return p.ManageURL, nil
		}
		time.Sleep(1 * time.Second)
	}
}

// dispatchIrreversibleClick 把每个不可逆点击绑定到一次同步持久化检查点。
// click 仅调用一次；返回异常或 false 均表示送达结果不可证明，必须 unknown。
func dispatchIrreversibleClick(
	before func(step, submitState string) error,
	step string,
	submitState string,
	action string,
	click func() (bool, error),
) error {
	if before == nil {
		return fmt.Errorf("%w: %s 缺少最终提交检查点，已阻止点击", platform.ErrPlatformDown, action)
	}
	if err := before(step, submitState); err != nil {
		return err
	}
	clicked, err := click()
	if err != nil {
		return fmt.Errorf("%w: %s点击结果不确定，禁止再次点击: %v", platform.ErrUnknown, action, err)
	}
	if !clicked {
		return fmt.Errorf("%w: %s点击结果不确定，禁止再次点击", platform.ErrUnknown, action)
	}
	return nil
}

// clickPublishConfirmationOnce 只在可见 dialog 内找唯一的发布确认按钮。
// 一旦找到，continuation checkpoint 和合成 click 都最多执行一次。
func (p *Publisher) clickPublishConfirmationOnce(page *rod.Page, timeout time.Duration, before func(step, submitState string) error) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			document.querySelectorAll('[data-geo-publish-confirm="1"]').forEach(e=>e.removeAttribute('data-geo-publish-confirm'));
			const norm=s=>(s||'').replace(/[\s\u200B\u200C\u200D\uFEFF]/g,'');
			const wanted=new Set(['确认发布','立即发布','确定发布']);
			const candidates=[];
			for(const dialog of document.querySelectorAll('[role="dialog"],[class*="modal"],[class*="Modal"],[class*="dialog"]')) {
				if(dialog.offsetParent===null) continue;
				for(const b of dialog.querySelectorAll('button,[role="button"]')) {
					if(b.offsetParent===null||b.disabled||b.getAttribute('aria-disabled')==='true') continue;
					if(wanted.has(norm(b.textContent))&&!candidates.includes(b)) candidates.push(b);
				}
			}
			if(candidates.length!==1) return false;
			candidates[0].setAttribute('data-geo-publish-confirm','1');
			return true;
		}`)
		if err == nil && res != nil && res.Value.Bool() {
			err = dispatchIrreversibleClick(
				before,
				"确认 CSDN 最终发布",
				"final_submit_continuation",
				"CSDN 最终发布确认",
				func() (bool, error) {
					clicked, evalErr := page.Eval(`() => { const b=document.querySelector('[data-geo-publish-confirm="1"]'); if(!b) return false; b.click(); return true; }`)
					return evalErr == nil && clicked != nil && clicked.Value.Bool(), evalErr
				},
			)
			return err == nil, err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false, nil
}

// publishStuckHint 发布超时(60s 无成功/拒绝信号)时收集页面现场,拼进错误信息辅助远程定位:
// 可见按钮文案(看「发布」终态按钮是否还在/点中了没)+ 可见提示/弹窗文案(看是否被某条未覆盖的
// 校验或风控文案拦下)+ 当前 URL。CSDN 无权威接口信号,失败全靠现场快照定位真因。
func (p *Publisher) publishStuckHint(page *rod.Page) string {
	res, err := page.Eval(`() => {
		const bits = [];
		const btns = [...document.querySelectorAll('button,a[class*="btn"],[role="button"]')]
			.filter(x => x.offsetParent !== null)
			.map(x => (x.textContent || '').replace(/\s+/g, '').slice(0, 12)).filter(Boolean).slice(0, 10);
		if (btns.length) bits.push('可见按钮[' + [...new Set(btns)].join('|') + ']');
		const modal = [...document.querySelectorAll('[class*="modal"],[class*="Modal"],[class*="dialog"],[role="dialog"],[class*="drawer"]')]
			.find(m => m.offsetParent !== null);
		if (modal) bits.push('弹窗/抽屉[' + (modal.innerText || '').replace(/\s+/g, ' ').trim().slice(0, 80) + ']');
		const b = (document.body ? document.body.innerText : '').replace(/\s+/g, ' ').trim();
		const tip = b.match(/[^。!！]{0,30}(失败|错误|不能|不支持|请|需要|超过|上限|违规|敏感|审核)[^。!！]{0,30}/);
		if (tip) bits.push('页面文案["' + tip[0].slice(0, 80) + '"]');
		return bits.join(';');
	}`)
	if err != nil || res == nil {
		return ""
	}
	if s := res.Value.Str(); s != "" {
		return "(现场:" + s + ")"
	}
	return ""
}

// articleHrefOnPage 只在**当前页**找 article/details 直链(不导航),规范成绝对 URL;无则空。
func articleHrefOnPage(page *rod.Page) string {
	res, _ := page.Eval(`() => {
		const a=[...document.querySelectorAll('a[href]')].find(x=>/article\/details\/\d+/.test(x.href||''));
		return a ? a.href : '';
	}`)
	if res != nil {
		return resolveArticleHref(res.Value.Str())
	}
	return ""
}

// grabArticleURL 抓文章直链:先看当前页(成功页「查看文章」),拿不到再去内容管理页取刚发的那篇。
func (p *Publisher) grabArticleURL(page *rod.Page, titleHint string) string {
	if u := articleHrefOnPage(page); u != "" {
		return u
	}
	return p.extractArticleURL(page, titleHint)
}

// articleIDRE 抓 article/details/<id>(不强制前导斜杠,兼容绝对/根相对/裸相对链接)。
var articleIDRE = regexp.MustCompile(`article/details/(\d+)`)

// extractArticleURL 发布成功但页面没直接给链接时,到内容管理页取刚发那篇的 article/details 链接。
// 命门:优先按标题 hint 定位到对应文章卡片再取其链接,**不能**无脑取列表第一个 —— 否则当列表里
// 有更早的文章排在前面时会返回旧文章链接(用户点开是别的文章 = "假发布"观感,与头条/网易同类坑)。
// 标题匹配不到再回落列表首条(通常即最新)。抓不到返回空串(发文已成功,链接可稍后补)。
func (p *Publisher) extractArticleURL(page *rod.Page, titleHint string) string {
	if err := page.Navigate(p.ManageURL); err != nil {
		return ""
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	js := `(hint) => {
		const norm = s => (s || '').replace(/\s+/g, '');
		const re = /\/article\/details\/\d+/;
		// 取某 details 链接所属文章行(向上找含实质文本的祖先,精确到单篇而非整列表)。
		const rowOf = a => { let c=a; for(let i=0;i<8&&c&&c.parentElement;i++){ if((c.textContent||'').length>120) break; c=c.parentElement; } return c||a; };
		const links = [...document.querySelectorAll('a[href]')].filter(a => re.test(a.href||''));
		if (!links.length) return '';
		const key = norm(hint).slice(0, 16);
		if (key) { for (const a of links) { const row=rowOf(a); if (row && norm(row.textContent).includes(key)) return a.href; } }
		return links[0].href; // 回落:列表首条
	}`
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js, titleHint); err == nil && res != nil {
			if h := res.Value.Str(); h != "" {
				return resolveArticleHref(h)
			}
		}
		time.Sleep(1 * time.Second)
	}
	return ""
}

// resolveArticleHref 把「查看文章」链接 href 规范成绝对 URL。
//   - 绝对 http(s):原样。
//   - 以 / 开头:拼 blog.csdn.net。
//   - 仅含 article/details/<id>:拼 blog.csdn.net/article/details/<id>。
func resolveArticleHref(href string) string {
	href = strings.TrimSpace(href)
	if href == "" {
		return ""
	}
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return href
	}
	if strings.HasPrefix(href, "/") {
		return articleURLBase + href
	}
	if m := articleIDRE.FindStringSubmatch(href); m != nil {
		return articleURLBase + "/article/details/" + m[1]
	}
	return ""
}

// clickByTexts 在 timeout 内找到首个可见、文本前缀命中 texts 之一的按钮/可点元素并点击
// (best-effort,点到即返回)。
func (p *Publisher) clickByTexts(page *rod.Page, timeout time.Duration, texts ...string) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(texts) => {
			const all=[...document.querySelectorAll('button,[role="button"],a,span,div')];
			const matches=all.filter(b=>{
				if(b.offsetParent===null) return false;
				if(b.disabled||/\bdisabled\b/i.test(String(b.className))) return false;
				const t=(b.textContent||'').trim();
				return t && t.length<=12 && texts.some(x=>t.startsWith(x));
			});
			// 选最内层匹配(没有同样匹配的后代),避免点到只是"包含该文字"的祖先容器。
			const leaf=matches.find(b=>!matches.some(o=>o!==b && b.contains(o)));
			const target=leaf||matches[0];
			if(!target) return '';
			target.setAttribute('data-geo-click','1');
			return (target.textContent||'').trim();
		}`, texts)
		if err == nil && res != nil && res.Value.Str() != "" {
			if el, e := page.Element(`[data-geo-click="1"]`); e == nil {
				_ = el.Click(proto.InputMouseButtonLeft, 1)
				// 清掉标记,避免下次误点同一个。
				_, _ = page.Eval(`() => { const e=document.querySelector('[data-geo-click="1"]'); if(e) e.removeAttribute('data-geo-click'); }`)
				return
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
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

// escapeHTML 极简转义,防 URL 里的 < & " 破坏 insertHTML/setData 字符串。
func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}
