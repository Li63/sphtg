// Package toutiao 今日头条(头条号)自媒体浏览器发文适配器(每平台专用 Go publisher,
// 仿旧 Python worker/geo_worker/publishers/toutiao.py)。
//
// 编辑器形态(2026 版 mp.toutiao.com,字节系 byte-design + SYL/ProseMirror):
//   - 后台/编辑器:https://mp.toutiao.com/profile_v4/graphic/publish
//   - 标题:textarea[placeholder*="标题"],**硬限 2~30 字**(超长自动截断到 28+「…」)。
//     用原生 value setter + input 事件灌(React 受控组件;真键盘 type 会在中英边界丢字)。
//   - 正文:ProseMirror(.ProseMirror contenteditable)。DOM innerHTML 注入不认,
//     用**合成 ClipboardEvent('paste') 带 text/html**让 ProseMirror 自己解析灌入(与
//     execCommand insertHTML 同义但 ProseMirror 更吃 paste)。正文按「文字块 / 独立图片行」
//     **分段顺序**处理:文字块渲染成干净 HTML 合成 paste;图片块走工具栏上传(保序、原位)。
//   - 插图:工具栏「图片」按钮(.syl-toolbar-button 里 SVG path d 起首指纹识别,index 会
//     随改版漂移)→ 点开 modal → 隐藏 input[type=file][accept^=image] **直接 SetFiles** →
//     等 modal 预览缩略图出现头条 CDN URL(image-tt-private.toutiao.com / *.toutiaoimg.com /
//     byteimg.com / tos-cn-i-…)→ 点「确定」让 ProseMirror 在光标处 commit 一个真 <img> 节点
//     (头条不渲染 markdown ![](),只有 commit 才出真图)。
//   - 封面:**选「无封面」**(playbook 既定;头条不强制封面,选单图需裁剪多一处失败面)。
//     发布设置面板里 .article-cover-radio-group 的 label「无封面」。
//   - 发布:填表后点一次「预览并发布」启动最终提交；新版可能再出现严格的内联确认页或确认模态，
//     只在该确认容器内点击一次「确认发布/立即发布」，绝不重复点击预览按钮。
//   - 抓链接:到内容管理页 /profile_v4/graphic/articles 取最新一篇 toutiao.com/item/<id>
//     (标题前缀匹配优先)。
//
// 命门见 docs/selfmedia-browser-publisher-playbook.md 3.3 与旧 toutiao.py。
package toutiao

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// Code 平台内部唯一标识。
const Code = "toutiao"

// 默认线上 URL(测试可通过字段覆盖指向本地假编辑器)。
const (
	defaultHomeURL     = "https://mp.toutiao.com/"
	defaultEditorURL   = "https://mp.toutiao.com/profile_v4/graphic/publish"
	defaultArticlesURL = "https://mp.toutiao.com/profile_v4/graphic/articles"
	// 文章公开链接格式:item/<pgc_id>/(审核中文章拿到的也是这个 pgc_id,审核通过后可访问)。
	articleURLPrefix         = "https://www.toutiao.com/item/"
	personalOpinionStatement = "个人观点，仅供参考"
)

// requiredCookies 头条登录令牌:三者同时非空才算有登录态(2026 版 cookie 分析)。
var requiredCookies = []string{"sessionid", "sid_tt", "ttwid"}

var postIDURLRE = regexp.MustCompile(`(?:toutiao\.com/item/|[?&]pgc_id=)(\d+)`)

func postIDFromURL(raw string) string {
	m := postIDURLRE.FindStringSubmatch(raw)
	if len(m) == 2 {
		return m[1]
	}
	return ""
}

// imageBtnSVGPathPrefix 工具栏「图片」按钮的 SVG path d 起首指纹(山形 icon)。
// 旧 toutiao.py 实测:.syl-toolbar-button 第 11 个是图片按钮,但 index 随改版漂移,
// 用 SVG path 起首片段识别更稳。真站漂了用 explore 探针重新取一段前缀替换即可。
const imageBtnSVGPathPrefix = "M1 12.5l7.921"

// 头条标题硬限。
const (
	titleMaxRunes = 30
	titleMinRunes = 2
	// 编辑器主体由异步微前端 chunk 挂载。页面外壳可能已渲染但主体仍卡在
	// .editor-loading；打开编辑器阶段最多冷加载两次，正文阶段不再 reload。
	editorReadyTimeout    = 20 * time.Second
	editorRecoveryReloads = 2
	editorNavigationTries = 2
	editorNavigationWait  = 30 * time.Second
)

// editorOptionalConfigURLs 是图文微前端初始化时读取的可选 TCC 配置。部分出口上
// 该请求会 TCP 建连但长期不返回，官方页面把它和权限请求放进 Promise.all，导致
// 编辑器永远停在 .editor-loading。配置只影响扩展权限，阻断后官方 catch 分支仍会
// 挂载核心编辑器；不要把 /article/* 等核心接口加入此列表。
var editorOptionalConfigURLs = []string{
	"*://lf3-config.bytetcc.com/obj/tcc-config-web/tcc-v2-data-toutiao.pgcfe.custom_data_server-default*",
	"*://lf6-config.bytetcc.com/obj/tcc-config-web/tcc-v2-data-toutiao.pgcfe.custom_data_server-default*",
	"*://lf9-config.bytetcc.com/obj/tcc-config-web/tcc-v2-data-toutiao.pgcfe.custom_data_server-default*",
}

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher 今日头条适配器。
type Publisher struct {
	deps platform.Deps

	// EditorURL/HomeURL/ArticlesURL 默认线上,测试覆盖成本地假编辑器服务地址。
	EditorURL   string
	HomeURL     string
	ArticlesURL string

	// lastDraftAPIFail 本次发布过程中最近一次草稿/发布相关接口的非 2xx 响应摘要
	// ("<path> → HTTP <code>",由 watchDraftAPI 旁路记录)。UI 上「保存失败」只有四个字,
	// 真实败因(401 登录态/409 草稿冲突/4xx 风控)全在 autosave HTTP 响应里 —— 拼进错误
	// 信息才能远程定位。platform.Build 每次发布新建 Publisher 实例,无跨发布串扰。
	lastDraftAPIFail atomic.Value // string

	// publishLast 最近一次 /mp/agw/article/publish 接口的业务结果(由 watchDraftAPI 解析)。
	// ⭐发布成败的**权威信号**(2026-06-13 真站取证):该接口 HTTP 恒 200,真成败在 body 的
	// code 里——code==0 真成功、code==7050「保存失败」是瞬时可重试错误(同内容重试约 20~30s 自愈)。
	// 据此判定比抓 DOM 文案可靠得多。Load 出来是 publishOutcome;未调用过则 Load()==nil。
	publishLast atomic.Value // publishOutcome
	// publishCalls /article/publish 被调用次数(超时报错时说明已重试多少次)。
	publishCalls atomic.Int64
	// publishSignal 在异步网络监听完成一次带签名发布响应解析后通知检测循环，避免成功回执
	// 尚未写入 publishLast 时被页面残留文案抢跑判失败。非阻塞发送，publishLast 是最终数据源。
	publishSignal chan struct{}
	// publishPending 是已经发出、尚未完成 response body 解析的带签名真发布请求数。
	publishPending atomic.Int64
}

// publishOutcome /mp/agw/article/publish 的业务结果摘要。
type publishOutcome struct {
	Code  int64
	Msg   string
	PgcID string
}

// New 构造一个头条 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:          deps,
		EditorURL:     defaultEditorURL,
		HomeURL:       defaultHomeURL,
		ArticlesURL:   defaultArticlesURL,
		publishSignal: make(chan struct{}, 1),
	}
}

// blockEditorOptionalConfig prevents a known hanging optional request from
// preventing the graphic micro-frontend from mounting. The returned cleanup
// is safe to call more than once and is intentionally best-effort: older
// browser implementations may not expose Network.setBlockedURLs.
func blockEditorOptionalConfig(page *rod.Page) func() {
	if page == nil {
		return func() {}
	}
	if err := page.SetBlockedURLs(editorOptionalConfigURLs); err != nil {
		return func() {}
	}
	return func() {
		_ = proto.NetworkSetBlockedURLs{Urls: []string{}}.Call(page)
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "今日头条" }

// Login 头条无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入或交互式登录(smoke)。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: 头条请用 Cookie-Editor 导入 cookie(或交互式登录)", platform.ErrUnsupported)
}

// CheckHealth 注入 cookie 打开后台首页,只读判断登录态/封禁/未开通创作者。
func (p *Publisher) CheckHealth(ctx context.Context, account *platform.Account) (platform.HealthReport, error) {
	if p.deps.Browser == nil || !p.deps.Browser.Available() {
		return platform.HealthReport{OK: false, Status: "unknown", Note: "浏览器不可用", QuotaLeft: -1}, nil
	}
	if err := checkRequiredCookies(account); err != nil {
		return platform.HealthReport{OK: false, Status: "expired", Note: err.Error(), QuotaLeft: -1}, nil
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

	signal, fatal := p.classifyPage(page)
	switch {
	case errors.Is(fatal, platform.ErrLoginRequired):
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到登录页,cookie 已失效", QuotaLeft: -1}, nil
	case errors.Is(fatal, platform.ErrCaptcha):
		return platform.HealthReport{OK: false, Status: "unknown", Note: "遇到验证码/安全验证,需人工处理", QuotaLeft: -1}, nil
	case errors.Is(fatal, platform.ErrAccountBanned):
		return platform.HealthReport{OK: false, Status: "banned", Note: "账号被封禁/冻结:" + signal, QuotaLeft: -1}, nil
	case strings.HasPrefix(signal, "no_creator"):
		return platform.HealthReport{OK: false, Status: "unknown", Note: "账号未开通头条号创作者权限,请先在 mp.toutiao.com 开通", QuotaLeft: -1}, nil
	default:
		return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
	}
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: 头条 stats 未实现", platform.ErrUnsupported)
}

// Publish 取一个账号隔离 page,跑完整发文流程(生产入口,带 cookie 必填校验)。
func (p *Publisher) Publish(ctx context.Context, account *platform.Account, article *platform.Article, opts platform.PublishOpts) (platform.PublishResult, error) {
	if p.deps.Browser == nil || !p.deps.Browser.Available() {
		return platform.PublishResult{}, fmt.Errorf("%w: 浏览器不可用", platform.ErrPlatformDown)
	}
	if err := checkRequiredCookies(account); err != nil {
		return platform.PublishResult{}, err
	}
	sess, err := p.deps.Browser.NewPageForAccount(account.ID, "")
	if err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 取页面失败: %v", platform.ErrPlatformDown, err)
	}
	defer sess.Release()
	return p.Run(ctx, sess.Page(), account, article, opts)
}

// Run 在给定 page 上执行发文(可测核心:测试直接喂一个指向本地假编辑器的 page,
// 不做 cookie 必填校验——那是 Publish/CheckHealth 这层生产入口的职责)。
func (p *Publisher) Run(ctx context.Context, page *rod.Page, account *platform.Account, article *platform.Article, opts platform.PublishOpts) (platform.PublishResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	page = page.Context(ctx)

	// 旁路监听草稿/发布接口的失败响应(只记录不拦截):「保存失败」的真实败因全在 HTTP 响应里。
	stopWatch := p.watchDraftAPI(page)
	defer stopWatch()

	step := func(s string) {
		if opts.OnStep != nil {
			opts.OnStep(s, "")
		}
	}

	// 1) 注入登录态(发文前还原 cookie)。
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 注入 cookie: %v", platform.ErrLoginRequired, err)
	}
	step("打开编辑器")
	// 在导航前阻断可选 TCC 配置的挂起请求，让官方页面 Promise.all 走 catch
	// 分支并继续挂载编辑器。核心发文接口不在阻断列表中。
	clearEditorConfigBlock := blockEditorOptionalConfig(page)
	defer clearEditorConfigBlock()
	if err := p.openEditor(page); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开编辑器: %v", platform.ErrPlatformDown, err)
	}
	// 头条编辑器是 SPA,导航后常再做客户端重定向;容忍 WaitLoad 报错,真正"加载好"以
	// 关键元素出现为准(见 fillTitle)。
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })

	// 2) 强信号风控:登录失效 / 验证码 / 封号(绝不模拟验证码拖拽)。
	if signal, fatal := p.classifyPage(page); fatal != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开编辑器命中风控信号 %s", fatal, signal)
	}

	// 2.5) 给字节系风控的真实输入事件熵池播种(isTrusted 鼠标移动),让后续 autosave/发布请求的
	// a_bogus/msToken 签名带上真人轨迹特征,降低被判机器人致「保存失败」的概率。无副作用、best-effort。
	p.warmupRealInput(page)
	// 编辑器主体是异步 chunk。若它卡在 loading 层，标题/发布按钮仍可能存在，旧流程会
	// 误以为页面可用，直到填正文时报「ProseMirror 未出现」。写入标题/封面前先探测，
	// 仅对明确的加载停滞执行有限冷加载，避免丢掉已灌入的内容。
	if err := p.waitEditorReady(page, editorReadyTimeout, editorRecoveryReloads); err != nil {
		return platform.PublishResult{}, err
	}
	// 头条会对窄视口异步弹出“请使用电脑访问”，遮罩会吞掉后续所有点击。
	// 只按完整文案匹配该弹窗，避免误点其他“确定”。
	if err := p.dismissDesktopNoticeAndWaitEditor(page); err != nil {
		return platform.PublishResult{}, err
	}

	// 头条 /publish 打开时若有未删空草稿,顶部会展示「草稿 [无标题] 继续编辑 | X」恢复条;
	// 直接覆盖输入会让服务端 draft API 跟旧草稿冲突触发「保存失败」toast → 先清场。
	p.dismissDraftRecovery(page)
	p.dismissToasts(page)
	// 清空编辑器残留(命门:草稿恢复的旧正文图会让头条在封面区残留旧封面,致下面 setupCover 的
	// uploadCover 因封面区非空、点不到「+」上传卡片而失败 → 回落「无封面」→ 再灌图又触发头条自动
	// 重复封面 → 发布被「请勿选择重复的封面」拦。必须在 setupCover/fillBody 之前先清空)。
	p.clearEditorDraft(page)

	// 3) 标题(textarea,原生 setter + input;硬限 2~30 字,超长截断)。
	step("填标题")
	if err := p.fillTitle(page, article.Title); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 封面前置(必须在灌正文图之前!)。命门(2026-06-11 真站取证):若先 fillBody 灌内联图,头条会
	// 检测正文有图、**自动生成 3 张相同封面**(multi-imgs、点发布被「请勿选择重复的封面」拦死),且
	// 删除按钮/切封面 radio/锁「无封面」全部无效或被 autosave 重渲染阻塞、清不掉;反过来**先设好单独
	// 封面再灌图**,头条尊重用户已设封面、不再自动填,封面 coverCount=1 → 顺利「提交成功」。
	// 封面回落:**按正文出现顺序**取第一张能解析到本地文件的图。绝不能 range InlineImages
	// map 取"第一个"——Go map 迭代序随机,同一篇文章每次发封面都可能换一张正文插图
	// (生产"莫名其妙的图当封面"根因);派发层(selfmedia)通常已按此规则填好 CoverLocalPath,
	// 这里是直连 Run(测试/未来调用方)的兜底,口径保持一致。
	coverLocal := article.CoverLocalPath
	if coverLocal == "" {
		for _, ref := range browserkit.ExtractImageRefs(article.Content) {
			if lp := resolveInlineLocal(ref, article.InlineImages); strings.TrimSpace(lp) != "" {
				coverLocal = lp
				break
			}
		}
	}
	step("设封面")
	if err := p.setupCover(page, coverLocal, step); err != nil {
		return platform.PublishResult{}, err
	}

	// 5) 正文 + 内嵌图(ProseMirror:文字块 paste、图片块工具栏上传,顺序保留)。
	step("填正文与插图")
	if err := p.fillBody(page, article); err != nil {
		return platform.PublishResult{}, err
	}
	// 正文编辑器重渲染后可能把无封面回退到默认单图，最终提交会被静默拦截。
	if coverLocal == "" && !p.selectCoverRadio(page, "无封面", 8*time.Second) {
		return platform.PublishResult{}, fmt.Errorf("%w: 封面设置失败(无封面选项未能在发布前保持选中)", platform.ErrContentRejected)
	}

	// 5) fillBody 末尾已等 counter 稳定并校验过完整性;这里清 toast + 再确认一次草稿 counter
	// 稳定(best-effort,头条无「已保存」稳态,只能靠 counter 数值稳定判断服务端追平)。
	p.dismissToasts(page)
	p.waitCounterStable(page, 2*time.Second, 6*time.Second)

	// 作品声明是当前头条图文表单的必填项。平台未选择时可能只在前端静默拦截
	// 「预览并发布」，所以必须在最终提交前真实点击并回读选中态。
	step("设作品声明")
	if !p.selectWorkDeclaration(page, personalOpinionStatement, 8*time.Second) {
		return platform.PublishResult{}, fmt.Errorf("%w: 今日头条必填作品声明“%s”未找到或选择未生效，已停止发布", platform.ErrContentRejected, personalOpinionStatement)
	}
	if err := p.validatePreSubmit(page); err != nil {
		return platform.PublishResult{}, err
	}

	// dry-run 到此为止:只验证「预览并发布」按钮还在(校准 selector 是否鲜活),不真发。
	if opts.DryRun {
		if !p.hasPublishButton(page, 15*time.Second) {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到「预览并发布」按钮", platform.ErrPlatformDown)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}

	// 6) 发布并抓链接(封面已在 fillBody 之前前置设好,这里只发布)。
	step("发布")
	url, err := p.clickPublishAndExtract(page, article.Title, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("完成")
	return platform.PublishResult{URL: url, PlatformPostID: postIDFromURL(url), PublishedAt: time.Now()}, nil
}

// openEditor 只在主文档完全没有提交(page 仍为 about:blank)时安全重试一次。
// URL 一旦改变，就交给后续 classifyPage / waitEditorReady 判断登录、风控或半加载态；
// 绝不重新导航覆盖已经开始的表单，更不会触碰任何提交按钮。
func (p *Publisher) openEditor(page *rod.Page) error {
	var lastErr error
	for attempt := 1; attempt <= editorNavigationTries; attempt++ {
		if err := page.Timeout(editorNavigationWait).Navigate(p.EditorURL); err == nil {
			return nil
		} else {
			lastErr = err
		}

		if info, err := page.Info(); err == nil {
			currentURL := strings.TrimSpace(info.URL)
			if currentURL != "" && currentURL != "about:blank" {
				return nil
			}
		}
		if attempt < editorNavigationTries {
			time.Sleep(500 * time.Millisecond)
		}
	}
	return fmt.Errorf("页面始终未离开空白页,已尝试 %d 次: %w", editorNavigationTries, lastErr)
}

// ── 标题 ────────────────────────────────────────────────────────────────────

// fillTitle 把(截断后的)标题灌进头条标题 textarea。
//
// 用原生 value setter + input/change 事件:头条标题是 React 受控 textarea,真键盘 type
// 在中英边界(GEO→生)会丢字;直接改 .value 不发 input 事件 React 又读不到 → 必须走
// 原生 setter 再派发 input 让 React onChange 收到。
func (p *Publisher) fillTitle(page *rod.Page, rawTitle string) error {
	title := truncateToutiaoTitle(rawTitle)
	if len([]rune(title)) < titleMinRunes {
		return fmt.Errorf("%w: 标题不足 %d 字,头条拒收: %q", platform.ErrContentRejected, titleMinRunes, title)
	}
	el, err := browserkit.WaitVisibleBy(page, "css", `textarea[placeholder*="标题"]`, "", 30*time.Second)
	if err != nil {
		return fmt.Errorf("%w: 标题框未出现: %v", platform.ErrPlatformDown, err)
	}
	_ = el.Focus()
	res, err := page.Eval(`(t) => {
		const ta = document.querySelector('textarea[placeholder*="标题"]');
		if (!ta) return false;
		const setter = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set;
		setter.call(ta, t);
		ta.dispatchEvent(new Event('input', {bubbles: true}));
		ta.dispatchEvent(new Event('change', {bubbles: true}));
		return ta.value === t;
	}`, title)
	if err != nil || res == nil || !res.Value.Bool() {
		return fmt.Errorf("%w: 注入标题失败: %v", platform.ErrUnknown, err)
	}
	return nil
}

// truncateToutiaoTitle 把标题规整到头条 2~30 字硬限:超 30 字截到 28 字(去尾标点)+「…」。
// 不足 2 字交给 fillTitle 拒收。
func truncateToutiaoTitle(raw string) string {
	t := strings.TrimSpace(raw)
	r := []rune(t)
	if len(r) <= titleMaxRunes {
		return t
	}
	cut := strings.TrimRight(string(r[:titleMaxRunes-2]), "，。！？、,.;:; ")
	return cut + "…"
}

// ── 正文 ────────────────────────────────────────────────────────────────────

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

// waitEditorReady 等待头条主体 ProseMirror 编辑器；对明确的 loading 停滞做有限冷加载自救。
// 头条 article/edit 草稿接口返回后仍会异步加载编辑器 chunk。节点/CDN 单个请求挂起时，
// 页面会一直保留 .editor-loading，但标题与底部按钮已经存在，表现为「填标题成功、正文
// 编辑器未出现」。仅在打开编辑器阶段调用 reloads>0；正文阶段传 0，绝不丢输入。
func (p *Publisher) waitEditorReady(page *rod.Page, timeout time.Duration, reloads int) error {
	_, waitErr := browserkit.WaitVisibleBy(page, "css", ".ProseMirror", "", timeout)
	if waitErr == nil {
		return nil
	}
	lastErr := waitErr
	stalled := false
	if res, evalErr := page.Eval(`() => {
		if (document.querySelector('.ProseMirror')) return false;
		const el = document.querySelector('.editor-loading');
		if (!el) return false;
		const st = getComputedStyle(el);
		return st.display !== 'none' && st.visibility !== 'hidden' && st.opacity !== '0';
	}`); evalErr == nil && res != nil {
		stalled = res.Value.Bool()
	}
	if !stalled || reloads <= 0 {
		return fmt.Errorf("%w: ProseMirror 正文编辑器未出现(编辑器未就绪,可能平台改版或网络异常): %v", platform.ErrPlatformDown, lastErr)
	}

	usedReloads := 0
	for usedReloads < reloads {
		usedReloads++
		if err := page.Navigate(p.EditorURL); err != nil {
			lastErr = err
			continue
		}
		_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
		if signal, fatal := p.classifyPage(page); fatal != nil {
			return fmt.Errorf("%w: 编辑器重载后命中风控信号 %s", fatal, signal)
		}
		if _, err := browserkit.WaitVisibleBy(page, "css", ".ProseMirror", "", editorReadyTimeout); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if res, evalErr := page.Eval(`() => {
			if (document.querySelector('.ProseMirror')) return false;
			const el = document.querySelector('.editor-loading');
			if (!el) return false;
			const st = getComputedStyle(el);
			return st.display !== 'none' && st.visibility !== 'hidden' && st.opacity !== '0';
		}`); evalErr == nil && res != nil && !res.Value.Bool() {
			break
		}
	}
	return fmt.Errorf("%w: ProseMirror 正文编辑器未出现(头条编辑器持续加载中,已自动重载 %d 次;疑似静态资源/CDN或草稿请求挂起): %v", platform.ErrPlatformDown, usedReloads, lastErr)
}

// fillBody 把文章正文灌进 ProseMirror(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头一级标题;按「文字块 / 独立图片行」分段;
//	② 文字块用 goldmark(与系统媒体广场同款)渲染成干净 HTML(<h2>/<p>/<strong>/<ul>),
//	   剥掉任何残留 <img>(内联图不在这里处理,避免漏外链/语法),合成 paste(text/html)
//	   让 ProseMirror 在光标处解析灌入;
//	③ 图片块走工具栏上传:SVG 指纹按钮 → SetFiles → 等 CDN 预览 → 点「确定」commit 真 <img>;
//	   解析不到本地文件或上传失败的图片整段跳过(不留外链/语法)。
//
// 各段按原文顺序依次处理,每段都落在当前光标(上一段尾部)→ 图文顺序与原文一致。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) error {
	// 防御性就绪检查。正文/封面已经开始准备，禁止 reload 丢掉已灌入的输入。
	if err := p.waitEditorReady(page, editorReadyTimeout, 0); err != nil {
		return err
	}
	// 封面抽屉若还挂着，后续聚焦/paste 可能被遮罩或 React 状态静默吞掉。
	// 清草稿前后都做一次门禁，也顺便对“保存失败”做一次有界自救。
	if err := p.ensureBodyEditorReady(page); err != nil {
		return err
	}
	// 开局清旧服务端草稿:打开发布页可能自动载入上一篇未删草稿,在其上覆盖会让 autosave 与旧
	// 版本冲突、持续「保存失败」→ counter 卡死 → 发布丢内容。清空 + 等空草稿落地再灌。
	p.clearEditorDraft(page)
	if err := p.ensureBodyEditorReady(page); err != nil {
		return err
	}
	p.focusEditor(page)

	md := browserkit.StripLeadingTitle(article.Content)
	segs := splitBodySegments(md)
	if len(segs) == 0 {
		segs = []bodySegment{{text: md}}
	}

	textSegs := 0
	for _, seg := range segs {
		if seg.isImage {
			local := resolveInlineLocal(seg.text, article.InlineImages)
			if local == "" {
				continue // 没本地文件 → 跳过(不留外链/语法)
			}
			if err := p.uploadInlineImage(page, local); err != nil {
				p.dismissToasts(page) // 上传失败可能留遮罩/toast,清掉别污染下一段 paste
				continue              // 跳过该图,继续后续正文
			}
			// 图片 commit 触发的 autosave 若弹「保存失败」,清掉再灌下一段(否则会卡住后续 paste)。
			p.dismissToasts(page)
			continue
		}
		html := htmlImgTagRE.ReplaceAllString(browserkit.RenderMarkdownToHTML(seg.text), "")
		if strings.TrimSpace(html) == "" {
			continue
		}
		textSegs++
		// pasteHTML 内置 3 次验证重试(保证进 DOM);它彻底失败 = 编辑器真不可编辑了,带段号中断。
		if err := p.pasteHTML(page, html); err != nil {
			return fmt.Errorf("%w(第 %d 个文字段)", err, textSegs)
		}
	}

	// 关键:等服务端草稿(counter)追平 DOM 并稳定 —— 这才是「内容真同步到头条」的可靠信号
	// (头条无「已保存」稳态)。counter 严重落后 = autosave 没把正文同步上去(草稿冲突/网络/
	// 大段被噎),发布会用不完整的服务端草稿丢内容 → 报错不发,绝不发残文(生产 3000→699 的根因)。
	pmLen := p.proseMirrorTextLen(page)
	counter, _ := p.waitCounterStable(page, 3*time.Second, 30*time.Second)
	if pmLen > 200 && counter >= 0 && counter*10 < pmLen*7 { // counter/pmLen < 0.7(正常≈0.94)
		// 自救一次再判死:清掉「保存失败」toast + 末尾敲空格再删掉(净变化为零)触发一次
		// 全新 autosave —— 瞬时草稿冲突/网络抖动造成的卡死多数能借此恢复,直接报错让用户
		// 手动重试反而每次都重走全流程。
		p.dismissToasts(page)
		p.nudgeAutosave(page)
		counter, _ = p.waitCounterStable(page, 3*time.Second, 30*time.Second)
	}
	if pmLen > 200 && counter >= 0 && counter*10 < pmLen*7 {
		return fmt.Errorf("%w: 正文未完整同步到头条云端草稿(编辑器 %d 字,云端仅 %d 字)%s,"+
			"疑草稿冲突或网络异常,已中止发布以免发出残文,请重试", platform.ErrPlatformDown, pmLen, counter, p.autosaveFailNote())
	}
	return nil
}

// nudgeAutosave 在正文末尾敲一个空格再退格删掉:内容净变化为零,但产生新的 ProseMirror
// transaction → 头条重新发起一次全新 autosave。用于「保存失败」后的自救(瞬时草稿版本冲突/
// 网络抖动场景,平台自己的重试往往沿用失败的版本号,新 transaction 才会换版本重存)。
func (p *Publisher) nudgeAutosave(page *rod.Page) {
	el, err := page.Timeout(3 * time.Second).Element(".ProseMirror")
	if err != nil {
		return
	}
	_ = el.Focus()      // CDP 聚焦(真实键盘发往 CDP 焦点,同 clearEditorDraft 命门)
	p.focusEditor(page) // 光标折到正文末尾,别把空格敲进中间
	_ = page.Keyboard.Type(input.Space)
	time.Sleep(150 * time.Millisecond)
	_ = page.Keyboard.Type(input.Backspace)
}

func (p *Publisher) bodyEditorState(page *rod.Page) string {
	res, err := page.Eval(`() => {
		const visible = (el) => !!el && el.offsetParent !== null && el.getClientRects().length > 0;
		const uploadLayer = [...document.querySelectorAll(
			'.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]'
		)].find((el) => visible(el) && (
			el.querySelector('input[type="file"][accept*="image"]')
			|| /(?:上传图片|本地上传|选择图片)/.test(el.innerText || '')
		));
		if (uploadLayer) return 'cover_dialog';
		const pm = document.querySelector('.ProseMirror');
		if (!visible(pm) || !pm.isContentEditable) return 'not_editable';
		if ((document.body ? document.body.innerText : '').includes('保存失败')) return 'save_failed';
		return 'ready';
	}`)
	if err != nil || res == nil {
		return "unknown"
	}
	return res.Value.Str()
}

// ensureBodyEditorReady 是正文操作前的强门禁：封面上传层未关闭时立即中止；
// 草稿“保存失败”时只触发一次新 transaction 自救，不会重新导航或丢封面。
func (p *Publisher) ensureBodyEditorReady(page *rod.Page) error {
	deadline := time.Now().Add(15 * time.Second)
	recoveredSaveFailure := false
	last := "unknown"
	for time.Now().Before(deadline) {
		last = p.bodyEditorState(page)
		switch last {
		case "ready":
			return nil
		case "cover_dialog":
			return fmt.Errorf("%w: 封面上传界面尚未关闭,已阻止填写正文以避免误操作", platform.ErrPlatformDown)
		case "save_failed":
			if !recoveredSaveFailure {
				recoveredSaveFailure = true
				p.dismissToasts(page)
				p.focusEditor(page)
				p.nudgeAutosave(page)
				p.waitCounterStable(page, time.Second, 6*time.Second)
				continue
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return fmt.Errorf("%w: 正文编辑器未就绪(状态 %s),已在最终提交前中止", platform.ErrPlatformDown, last)
}

// warmupRealInput 在发文前给字节系风控的「真实输入事件熵池」喂入若干 isTrusted 鼠标移动。
//
// 定位(2026-06-13 务必如实):这是**防御纵深 / 通用反指纹硬化**,不是「保存失败」的修复——
// 真站取证已证明「保存失败」的真因是发布接口瞬时业务码 7050 + 我们早停掐断重试(见
// detectResultAndExtract),与签名/机器人识别无关(全程零 FAILED 请求、零签名被拒)。保留它是因为
// luna 抗指纹框架点出「是否来自真实键盘/鼠标」是字节系风控维度之一:webmssdk/acrawler 会采集会话内
// 真实鼠标/键盘事件(event.isTrusted===true)的轨迹熵参与 a_bogus/msToken 签名;而我们灌正文/点发布
// 用的全是**合成事件**(dispatchEvent / JS b.click(),isTrusted===false,喂不进熵池)。这里用**裸
// CDP Input.dispatchMouseEvent** 派发真实 isTrusted 鼠标移动(无点击、无副作用,不触发任何 UI),
// 给熵池播种,降低未来被风控盯上的概率。代价极小(~0.5s),无害。
//
// 命门:必须用裸 CDP(proto.InputDispatchMouseEvent),**不能**用 go-rod 的 page.Mouse.Move /
// el.Hover —— 后者带 WaitStable/WaitVisible,在长文 autosave 频繁重渲染时会阻塞到 ctx 超时
// (与 detectResultAndExtract 里改用合成 click 同源教训)。裸 CDP 直发不等稳定。
// best-effort:每步 rod.Try 兜底,失败静默(hermetic 假站派发到空白页也无害)。
func (p *Publisher) warmupRealInput(page *rod.Page) {
	// 一条折线轨迹(非匀速直线,更像真人);坐标都落在视口内的安全空白区,不点任何元素。
	path := [][2]float64{{120, 160}, {280, 300}, {470, 210}, {640, 400}, {820, 260}, {560, 520}, {300, 440}}
	for _, pt := range path {
		_ = rod.Try(func() {
			_ = proto.InputDispatchMouseEvent{
				Type: proto.InputDispatchMouseEventTypeMouseMoved,
				X:    pt[0],
				Y:    pt[1],
			}.Call(page)
		})
		time.Sleep(70 * time.Millisecond)
	}
}

// bodyHasSaveFailed 页面当前是否正显示「保存失败」(底部草稿状态/残留提示)。
func (p *Publisher) bodyHasSaveFailed(page *rod.Page) bool {
	res, err := page.Eval(`() => (document.body ? document.body.innerText : '').includes('保存失败')`)
	return err == nil && res != nil && res.Value.Bool()
}

// draftAPIFailRE 草稿/发布相关写接口的 URL 特征(用于旁路诊断)。
// ⚠精确匹配真正的草稿/发布写端点,**不要**用宽泛的 `pgc`/`article` —— 否则会误中
// `dficimage.toutiao.com/.../pgcsearch`(免费正版图片搜索,带 pgc)、`article_material/photo`
// (图片素材)等无关端点,把它们的业务码当成「保存失败」塞进错误信息(线上真实误报)。
var draftAPIFailRE = regexp.MustCompile(`(?i)(/article/publish|/article/save|/article/draft|auto_?save|save_article)`)

// isAuthoritativePublishRequest 区分用户确认后的正式发布与共用 /article/publish 端点的自动保存。
// 旧版正式发布带 _signature;2026-08 真站新版改为 msToken+a_bogus，且正式提交使用 fetch，
// 同 URL 的 XHR 是 auto-save。资源类型约束不可省，否则会把 auto-save 的 7050 误判为发布失败。
func isAuthoritativePublishRequest(rawURL string, resourceType proto.NetworkResourceType) bool {
	if !strings.Contains(rawURL, "/article/publish") {
		return false
	}
	u, err := neturl.Parse(rawURL)
	if err != nil {
		return false
	}
	query := u.Query()
	if _, ok := query["_signature"]; ok {
		return true
	}
	_, hasMSToken := query["msToken"]
	_, hasABogus := query["a_bogus"]
	return resourceType == proto.NetworkResourceTypeFetch && hasMSToken && hasABogus
}

// watchDraftAPI 旁路订阅草稿/发布相关请求,把「保存失败」的真实败因记进 lastDraftAPIFail
// (供报错时拼进错误信息)。返回停止函数;只观察,不拦截不改写任何请求。
//
// ⭐命门(2026-06-13「每次发都保存失败」排障,真站取证):「保存失败」有三种机理,旧逻辑(只记
// HTTP≥400)三种全漏 → lastDraftAPIFail 恒空、UI 永远只有「保存失败」四字、无法远程定位:
//
//	① 非 2xx:直接记 HTTP 状态;
//	② **HTTP 200 + 业务错误码**(字节系常态,{code/err_no!=0,message} 藏响应体)→ loadingFinished
//	   后读 body 解析业务码;
//	③ **请求根本没拿到响应**(被风控边缘层丢弃 / net 失败 / a_bogus 签名被拒)→ 只有
//	   NetworkLoadingFailed、无 ResponseReceived,必须单独监听才能抓到(真站实测「保存失败」正属此类:
//	   失败的 save 请求无响应,旧逻辑完全看不见,只看到无关的 publish_guide_popup 成功响应)。
//
// 要拿到 ③ 失败请求的 URL 需在 requestWillBeSent 时登记 requestID→URL(loadingFailed 事件本身不带 URL)。
// 设 GEO_TT_NETLOG=1 打开逐条网络日志(排障用,生产默认关)。
func (p *Publisher) watchDraftAPI(page *rod.Page) func() {
	ctx, cancel := context.WithCancel(page.GetContext())
	pg := page.Context(ctx)
	// GEO_TT_NETLOG=1 仅记草稿/发布相关端点;=2 记**全部** XHR/fetch(排障找隐藏的 autosave/commit
	// 端点用,带相对发布器启动的耗时 ms,看 7050 自愈那刻服务端发生了什么)。生产默认关。
	verbose := os.Getenv("GEO_TT_NETLOG") == "1" || os.Getenv("GEO_TT_NETLOG") == "2"
	verboseAll := os.Getenv("GEO_TT_NETLOG") == "2"
	start := time.Now()
	logf := func(format string, a ...any) {
		if verbose {
			fmt.Fprintf(os.Stderr, "[tt-net +%5dms] "+format+"\n", append([]any{time.Since(start).Milliseconds()}, a...)...)
		}
	}
	var mu sync.Mutex
	reqURL := make(map[proto.NetworkRequestID]string)      // 所有匹配请求 requestID→URL(给无响应的 loadingFailed 用)
	pending := make(map[proto.NetworkRequestID]string)     // 2xx 待读 body 的请求
	publishSigned := make(map[proto.NetworkRequestID]bool) // /article/publish 是否为正式发布(区别 auto-save)
	go pg.EachEvent(
		func(e *proto.NetworkRequestWillBeSent) {
			if e.Request == nil || !draftAPIFailRE.MatchString(e.Request.URL) {
				return
			}
			signedPublish := isAuthoritativePublishRequest(e.Request.URL, e.Type)
			beginSignedPublish := false
			mu.Lock()
			reqURL[e.RequestID] = cleanURL(e.Request.URL)
			if signedPublish {
				if _, tracked := publishSigned[e.RequestID]; !tracked {
					publishSigned[e.RequestID] = true
					beginSignedPublish = true
				}
			}
			mu.Unlock()
			if beginSignedPublish {
				p.beginSignedPublish()
			}
		},
		func(e *proto.NetworkResponseReceived) {
			if e.Type != proto.NetworkResourceTypeXHR && e.Type != proto.NetworkResourceTypeFetch {
				return
			}
			if e.Response == nil {
				return
			}
			matched := draftAPIFailRE.MatchString(e.Response.URL)
			// verboseAll:记每条 XHR/fetch(含静态资源已被 Type 过滤掉),并对 mp.toutiao.com 的
			// agw/api 端点读 body,以发现规则外的 autosave/commit 端点。
			if verboseAll && !matched && strings.Contains(e.Response.URL, "mp.toutiao.com/") {
				logf("xhr  %s HTTP %d", cleanURL(e.Response.URL), e.Response.Status)
				mu.Lock()
				pending[e.RequestID] = cleanURL(e.Response.URL)
				mu.Unlock()
				return
			}
			if !matched {
				return
			}
			u := cleanURL(e.Response.URL)
			logf("resp %s HTTP %d", u, e.Response.Status)
			if e.Response.Status >= 400 {
				p.lastDraftAPIFail.Store(fmt.Sprintf("%s → HTTP %d", u, e.Response.Status))
				mu.Lock()
				signed := publishSigned[e.RequestID]
				delete(publishSigned, e.RequestID)
				mu.Unlock()
				if signed {
					p.finishSignedPublish()
				}
				return
			}
			// 2xx:登记 requestID,待 body 就绪(loadingFinished)后解析业务码(字节系 200+错误码)。
			// ⭐/article/publish 是 auto-save 与正式发布共用端点。旧版正式发布带 _signature;
			// 新版带 msToken+a_bogus 且类型为 fetch。后续只认正式发布的成败、丢弃 XHR auto-save 噪音。
			mu.Lock()
			pending[e.RequestID] = u
			if isAuthoritativePublishRequest(e.Response.URL, e.Type) {
				if _, tracked := publishSigned[e.RequestID]; !tracked {
					publishSigned[e.RequestID] = true
					p.beginSignedPublish()
				}
			}
			mu.Unlock()
		},
		func(e *proto.NetworkLoadingFinished) {
			mu.Lock()
			u, ok := pending[e.RequestID]
			signed := publishSigned[e.RequestID]
			delete(pending, e.RequestID)
			delete(reqURL, e.RequestID)
			delete(publishSigned, e.RequestID)
			mu.Unlock()
			if !ok {
				return
			}
			var body string
			// body 可能已被驱逐 / 流式响应读不到 → rod.Try 兜底,读不到就当没失败信息。
			_ = rod.Try(func() {
				if r, err := (proto.NetworkGetResponseBody{RequestID: e.RequestID}).Call(pg); err == nil && r != nil {
					body = r.Body
				}
			})
			logf("body %s signed=%v %s", u, signed, truncateRunes(strings.ReplaceAll(body, "\n", " "), 200))
			if strings.Contains(u, "/article/publish") {
				// 只认正式发布当成败信号；同端点 XHR auto-save 的 7050 是噪音，绝不当发布失败。
				if signed {
					if out, ok := parsePublishOutcome(body); ok {
						p.publishLast.Store(out)
						p.publishCalls.Add(1)
					}
					p.finishSignedPublish()
				}
				return
			}
			if note := summarizeDraftFailure(u, body); note != "" {
				p.lastDraftAPIFail.Store(note)
			}
		},
		func(e *proto.NetworkLoadingFailed) {
			mu.Lock()
			u, ok := reqURL[e.RequestID]
			signed := publishSigned[e.RequestID]
			delete(reqURL, e.RequestID)
			delete(pending, e.RequestID)
			delete(publishSigned, e.RequestID)
			mu.Unlock()
			if signed {
				p.finishSignedPublish()
			}
			if !ok {
				return
			}
			reason := strings.TrimSpace(e.ErrorText)
			if e.BlockedReason != "" {
				reason += " blocked=" + string(e.BlockedReason)
			}
			logf("FAILED %s → %s canceled=%v", u, reason, e.Canceled)
			// Canceled 多是正常导航打断(抓链接时离开编辑器),不算失败;非 canceled 的网络失败才是
			// 「保存失败」真凶(请求被丢弃/签名被拒/网络断)。
			if !e.Canceled {
				if reason == "" {
					reason = "请求未完成(无响应)"
				}
				p.lastDraftAPIFail.Store(fmt.Sprintf("%s → 请求失败 %s", u, reason))
			}
		},
	)()
	return cancel
}

// cleanURL 去掉 query/fragment(别把 token/签名拼进错误信息)。
func cleanURL(u string) string {
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		return u[:i]
	}
	return u
}

// summarizeDraftFailure 解析草稿/发布接口的 2xx 响应体,若是**业务失败**(非零错误码 / 失败文案)
// 返回简短摘要供拼进错误信息;业务成功 / 解析不出失败信号返回空串(不覆盖既有记录)。
//
// 字节系常见信封:{code|err_no|errno|errcode|no|status_code} == 0 为成功;message|msg 文案为
// success/ok/成功 也算成功。只解析顶层、只取头部,避免大响应拖累。
func summarizeDraftFailure(u, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	if len(body) > 4000 {
		body = body[:4000]
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &m) == nil && len(m) > 0 {
		code, hasCode := firstJSONInt(m, "code", "err_no", "errno", "errcode", "no", "status_code", "dm_error")
		msg := firstJSONString(m, "message", "msg", "errmsg", "prompts", "description")
		if hasCode && code != 0 {
			return fmt.Sprintf("%s → 业务码 %d %s", u, code, truncateRunes(msg, 80))
		}
		if msg != "" && !isSuccessText(msg) {
			return fmt.Sprintf("%s → %s", u, truncateRunes(msg, 80))
		}
		return "" // 业务成功
	}
	// 非 JSON 响应:扫常见失败文案。
	for _, kw := range []string{"保存失败", "频繁", "违规", "敏感", "未登录", "登录"} {
		if strings.Contains(body, kw) {
			return fmt.Sprintf("%s → %s", u, truncateRunes(body, 80))
		}
	}
	return ""
}

// parsePublishOutcome 解析 /article/publish 响应体里的业务码、文案、pgc_id。
// 字节系信封:{code|err_no, message|reason, data:{pgc_id}}。解析失败返回 ok=false。
func parsePublishOutcome(body string) (publishOutcome, bool) {
	body = strings.TrimSpace(body)
	// ⚠ 绝不在 json.Unmarshal 之前按字节截断 body!(2026-06-17 真站+真账号取证的「假失败」根因):
	// 头条部分账号的**发布成功响应**会回带整篇渲染后正文(data.content,常达数 KB),整个信封
	// {"code":0,"data":{"content":"<p>…长正文…"}} 远超 8000 字节。旧代码 body[:8000] 会把 JSON
	// 从字符串中间切断 → json.Unmarshal 失败 → ok=false → code:0 成功信号被丢弃 → publishLast 永不置位
	// → detectResultAndExtract 误判「未发出真正的发布请求」假失败(明明已发布成功)。json.Unmarshal 处理
	// 大 body 毫无问题,这里直接全量解析。(日志侧另有 truncateRunes 截断,不影响解析。)
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(body), &m) != nil || len(m) == 0 {
		return publishOutcome{}, false
	}
	out := publishOutcome{}
	if c, ok := firstJSONInt(m, "code", "err_no", "errno"); ok {
		out.Code = c
	}
	out.Msg = firstJSONString(m, "message", "reason", "msg")
	if raw, ok := m["data"]; ok {
		var d map[string]json.RawMessage
		if json.Unmarshal(raw, &d) == nil {
			out.PgcID = firstJSONString(d, "pgc_id", "pgcId", "id")
		}
	}
	return out, true
}

// firstJSONInt 取信封里第一个能解析成整数的键(兼容数字与字符串数字两种写法)。
func firstJSONInt(m map[string]json.RawMessage, keys ...string) (int64, bool) {
	for _, k := range keys {
		raw, ok := m[k]
		if !ok {
			continue
		}
		var n json.Number
		if json.Unmarshal(raw, &n) == nil {
			if v, err := n.Int64(); err == nil {
				return v, true
			}
		}
		var s string // 有的平台把 code 写成字符串 "1001"
		if json.Unmarshal(raw, &s) == nil {
			if v, err := json.Number(s).Int64(); err == nil {
				return v, true
			}
		}
	}
	return 0, false
}

// firstJSONString 取信封里第一个非空字符串键。
func firstJSONString(m map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			var s string
			if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// isSuccessText 判断业务文案是否表示成功(容忍大小写与尾随标点,如 "Success!"/"OK.")。
func isSuccessText(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimRight(s, "!.！。 \t")
	switch s {
	case "success", "succ", "ok", "成功":
		return true
	}
	return false
}

// truncateRunes 按字符(非字节)截断,避免把中文截半。
func truncateRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// autosaveFailNote 把 watchDraftAPI 记录的最近一次草稿接口失败拼成错误信息后缀;无记录返回空。
func (p *Publisher) autosaveFailNote() string {
	if s, _ := p.lastDraftAPIFail.Load().(string); s != "" {
		return "(最近草稿接口失败: " + s + ")"
	}
	return ""
}

// focusEditor 聚焦 ProseMirror 并把光标折到正文末尾。
//
// 两个作用:① 工具栏图片按钮在编辑器失焦时可能 disabled;② 光标折到末尾保证「确定」
// commit 的 <img>(与后续 paste)都**追加在尾部**,不会插到中间打乱图文顺序。
func (p *Publisher) focusEditor(page *rod.Page) {
	_, _ = page.Eval(`() => {
		const pm = document.querySelector('.ProseMirror');
		if (!pm) return false;
		pm.focus();
		const sel = window.getSelection();
		const r = document.createRange();
		r.selectNodeContents(pm);
		r.collapse(false); // 折到末尾
		sel.removeAllRanges();
		sel.addRange(r);
		return true;
	}`)
}

// pasteHTML 把一段干净 HTML 合成 ClipboardEvent('paste')(text/html)灌进 ProseMirror 当前光标,
// **并验证内容真的进去了**(不只看 dispatch 调用成功)。
//
// ProseMirror 不认 innerHTML 注入,但有完善的 paste 解析(读 clipboardData 的 text/html
// 映射成自身 document model)。先把光标 collapse 到编辑器末尾,保证多段顺序追加。
// 命门:部分 Chromium 不让 ClipboardEvent 构造器传 clipboardData,用 defineProperty 强覆盖。
//
// 2026-06-11 生产翻车修复(「3000字只进699字」):旧实现 dispatch 一调就返回成功,根本不
// 校验 ProseMirror 是否接受——一旦编辑器进了「保存失败/被残留 modal 遮罩/失焦」态,后续
// 段全被静默吞掉,最终只剩第一段。现在每次 paste 后**轮询确认纯文本真增长**,没增长就
// 清 toast + 关残留 modal + 重新聚焦再试(最多 3 次),彻底失败返回明确错误(交由 fillBody
// 中断,绝不发残文)。
func (p *Publisher) pasteHTML(page *rod.Page, html string) error {
	const pasteJS = `(html) => {
		const pm = document.querySelector('.ProseMirror');
		if (!pm) return false;
		pm.focus();
		const sel = window.getSelection();
		const r = document.createRange();
		r.selectNodeContents(pm);
		r.collapse(false); // 折到末尾
		sel.removeAllRanges();
		sel.addRange(r);
		const dt = new DataTransfer();
		dt.setData('text/html', html);
		dt.setData('text/plain', '');
		const evt = new ClipboardEvent('paste', {bubbles: true, cancelable: true});
		Object.defineProperty(evt, 'clipboardData', {value: dt});
		pm.dispatchEvent(evt);
		return true;
	}`
	expected := p.htmlTextLen(page, html)
	minGrowth := (expected*8 + 9) / 10
	if minGrowth < 1 {
		minGrowth = 1
	}
	for attempt := 1; attempt <= 3; attempt++ {
		before := p.proseMirrorTextLen(page)
		res, err := page.Eval(pasteJS, html)
		dispatched := err == nil && res != nil && res.Value.Bool()
		growth := 0
		if dispatched {
			growth = p.waitTextGrowth(page, before, minGrowth, 2500*time.Millisecond)
		}
		if growth >= minGrowth {
			return nil // 该段预期文本已基本全部进入。
		}
		if growth > 0 {
			// 部分进入时不能重贴，否则会复制已插入的前半段。
			return fmt.Errorf("%w: 正文段只写入了部分内容(预期约 %d 字,实际增长 %d 字),"+
				"已在最终提交前中止以避免重复或残文", platform.ErrPlatformDown, expected, growth)
		}
		// dispatch 报错 / 内容没增长 → 清场后重试(对抗保存失败态/残留遮罩/失焦)。
		p.dismissToasts(page)
		p.dismissImageModal(page)
		if err := p.ensureBodyEditorReady(page); err != nil {
			return err
		}
		p.focusEditor(page)
		time.Sleep(time.Duration(attempt) * 400 * time.Millisecond)
	}
	return fmt.Errorf("%w: 正文段 paste 后内容未增长(编辑器疑处于保存失败/不可编辑态,"+
		"已在最终提交前中止)", platform.ErrPlatformDown)
}

func (p *Publisher) htmlTextLen(page *rod.Page, html string) int {
	res, err := page.Eval(`(html) => {
		const box = document.createElement('div');
		box.innerHTML = html;
		return (box.innerText || box.textContent || '').replace(/\s/g, '').length;
	}`, html)
	if err != nil || res == nil || res.Value.Int() < 1 {
		return 1
	}
	return res.Value.Int()
}

// proseMirrorTextLen 当前 ProseMirror 去空白后的纯文本字符数(无 .ProseMirror 返回 -1)。
func (p *Publisher) proseMirrorTextLen(page *rod.Page) int {
	res, err := page.Eval(`() => { const pm = document.querySelector('.ProseMirror'); return pm ? (pm.innerText || '').replace(/\s/g, '').length : -1; }`)
	if err != nil || res == nil {
		return -1
	}
	return res.Value.Int()
}

// waitTextGrew 在 timeout 内轮询 ProseMirror 纯文本是否超过 before(= paste 真灌进去的判据)。
func (p *Publisher) waitTextGrew(page *rod.Page, before int, timeout time.Duration) bool {
	return p.waitTextGrowth(page, before, 1, timeout) > 0
}

func (p *Publisher) waitTextGrowth(page *rod.Page, before, expected int, timeout time.Duration) int {
	deadline := time.Now().Add(timeout)
	largest := 0
	for time.Now().Before(deadline) {
		growth := p.proseMirrorTextLen(page) - before
		if growth > largest {
			largest = growth
		}
		if largest >= expected {
			return largest
		}
		time.Sleep(200 * time.Millisecond)
	}
	return largest
}

// proseMirrorImgCount 当前 ProseMirror 里 <img> 节点数(无 .ProseMirror 返回 -1)。
// 头条 SYL 每图块渲 2 个 img(实图+占位),故此值是"块数×2"量级,只用于判断是否增长。
func (p *Publisher) proseMirrorImgCount(page *rod.Page) int {
	res, err := page.Eval(`() => { const pm = document.querySelector('.ProseMirror'); return pm ? pm.querySelectorAll('img').length : -1; }`)
	if err != nil || res == nil {
		return -1
	}
	return res.Value.Int()
}

// waitImgCountGrew 在 timeout 内轮询 ProseMirror 的 <img> 数是否超过 before(= 图片真 commit)。
func (p *Publisher) waitImgCountGrew(page *rod.Page, before int, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if p.proseMirrorImgCount(page) > before {
			return true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// ── 头条草稿同步(counter)──────────────────────────────────────────────────────
//
// 三轮真站取证(2026-06-11)的核心结论:头条**没有「已保存」稳态**(底部草稿状态文案永远是
// 「草稿保存中…」,空草稿才是「草稿将自动保存」),所以旧 waitDraftSaved 等「已保存」永远超时、
// 完全不保证服务端草稿追上 DOM。而**发布用的是服务端草稿,不是编辑器 DOM**。判断「正文是否
// 真同步到头条服务端」唯一可靠的信号 = 底部「共 N 字」counter:合成 paste 后它会在 1~2s 内
// 跟上并稳定(实测灌 3921 字 →counter 3196 稳定 30s 不变,counter/pmLen≈0.94)。autosave 在
// 大段/草稿冲突时会持续「保存失败」让 counter 卡在早期值(生产 3000 字发成 699 字的真因)。
// 故:① 灌完等 counter 稳定;② 发布前校验 counter 达到 DOM 文字数的合理比例,不足则报错不发。

// readCounter 读编辑器底部「共 N 字」字数(头条服务端草稿字数);无则返回 -1。
func (p *Publisher) readCounter(page *rod.Page) int {
	res, err := page.Eval(`() => { const m = (document.body ? document.body.innerText : '').match(/共\s*(\d+)\s*字/); return m ? parseInt(m[1], 10) : -1; }`)
	if err != nil || res == nil {
		return -1
	}
	return res.Value.Int()
}

// waitCounterStable 等「共 N 字」counter 连续 stableWindow 不变(= 服务端草稿追平并稳定),
// 返回最终 counter 与是否在 timeout 内达到稳定。counter 持续爬升(autosave 追赶中)会一直
// 重置稳定计时,直到它停;若 autosave 卡死/反复失败,超时返回 false + 最后值,交调用方校验比例。
//
// 连续读不到 counter UI(返回 -1)≈2s 即快速退出:旧版面板 / hermetic 假编辑器没有字数计数,
// 不该空等满 timeout(否则每个集成测试白白 +数十秒)。
func (p *Publisher) waitCounterStable(page *rod.Page, stableWindow, timeout time.Duration) (int, bool) {
	deadline := time.Now().Add(timeout)
	last := -1
	stableStart := time.Now()
	negStreak := 0
	for time.Now().Before(deadline) {
		c := p.readCounter(page)
		if c < 0 {
			if negStreak++; negStreak >= 4 {
				return -1, false // 无字数计数的页面,别空等
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}
		negStreak = 0
		if c == last {
			if time.Since(stableStart) >= stableWindow {
				return c, true
			}
		} else {
			last = c
			stableStart = time.Now()
		}
		time.Sleep(500 * time.Millisecond)
	}
	return last, false
}

// clearEditorDraft 清空 ProseMirror(含图片节点)并等服务端把空草稿存下(counter 落到 ~0 稳定)。
//
// 头条编辑器打开时可能自动载入上一篇未删的服务端草稿;若直接在其上覆盖输入,新内容的 autosave
// 会与旧草稿版本冲突、持续「保存失败」→ counter 卡死 → 发布丢内容,且旧草稿的图会混进新文章。
// 开局先彻底清空 + 等空草稿落地,后续灌入就是干净起点。
//
// 命门(2026-06-11 真站验证两次暴露):
//   - `execCommand('delete')` / 合成事件**删不掉 ProseMirror 的图片(原子)节点**;
//   - 单纯 `page.Keyboard` 也不行:它把键盘事件发往 **CDP 焦点元素**,而 JS `pm.focus()`
//     只改 DOM 焦点、不更新 CDP 焦点 → 真实键盘落空(实测旧草稿 36→38 图不减反增)。
//
// 可靠方式 = `el.Focus()`(CDP 聚焦编辑器)+ 真实 Ctrl+A(让 ProseMirror 自己更新 selection
// model,它不认 JS DOM Range 选区)+ 真实 Delete(触发删除 transaction,连图片原子节点一起删),
// 循环到正文与图都清空(最多 6 轮)。
func (p *Publisher) clearEditorDraft(page *rod.Page) {
	el, err := page.Timeout(8 * time.Second).Element(".ProseMirror")
	if err != nil {
		return
	}
	for range 6 {
		if p.proseMirrorTextLen(page) <= 1 && p.proseMirrorImgCount(page) <= 0 {
			break // 已清空(或本就是空编辑器/hermetic 假站)
		}
		_ = el.Focus()                                                       // CDP 聚焦(关键:真实键盘发往 CDP 焦点)
		_ = page.KeyActions().Press(input.ControlLeft).Type(input.KeyA).Do() // 真实 Ctrl+A 全选(必须用 KeyA 键码,'a' 字符不构成组合键)
		_ = page.Keyboard.Type(input.Delete)                                 // 真实 Delete 删全选(含图)
		time.Sleep(450 * time.Millisecond)
	}
	// 等空草稿落地(counter≈0 稳定);best-effort,等不到也继续(灌入后还有 counter 校验兜底)。
	p.waitCounterStable(page, 2*time.Second, 8*time.Second)
}

// uploadInlineImage 把一张本机图经工具栏上传到头条图床,并 commit 成 ProseMirror 真 <img> 节点:
//
//	① 聚焦编辑器激活工具栏;② 按 SVG path 指纹点工具栏「图片」按钮开 modal;
//	③ 隐藏 input[type=file][accept^=image] 直接 SetFiles;④ 等 modal 预览缩略图出头条 CDN URL;
//	⑤ 点「确定」让 ProseMirror 在光标处 commit 真 <img>(头条不渲染 ![](),只有 commit 出真图)。
func (p *Publisher) uploadInlineImage(page *rod.Page, localPath string) error {
	p.focusEditor(page)

	// ② 工具栏图片按钮:① SVG path 起首指纹(最稳,优先)→ ② 指纹漂移兜底(2026-06-11 真站
	//    改版:编辑器加了「头条创作助手」侧栏,工具栏 SVG path 起首可能漂移)。按无障碍标注
	//    (title/aria-label 含「图片/图像/插图/image」)兜底,选择器放宽到泛工具栏,兼容
	//    .syl-toolbar-button class 被改名。
	res, err := page.Eval(`(prefix) => {
		for (const b of document.querySelectorAll('.syl-toolbar-button')) {
			const path = b.querySelector('svg path');
			const d = path ? (path.getAttribute('d') || '') : '';
			if (d.startsWith(prefix)) { b.click(); return 'svg'; }
		}
		const labeled = [...document.querySelectorAll('.syl-toolbar-button,[class*="toolbar"] button,[class*="Toolbar"] button,[class*="toolbar"] [role="button"]')]
			.find(b => /图片|图像|插图|image/i.test((b.getAttribute('title') || '') + '|' + (b.getAttribute('aria-label') || '')));
		if (labeled) { labeled.click(); return 'label'; }
		return '';
	}`, imageBtnSVGPathPrefix)
	if err != nil || res == nil || res.Value.Str() == "" {
		return fmt.Errorf("%w: 找不到工具栏图片按钮(SVG 指纹 %q 与图片标注均未命中,疑改版)", platform.ErrPlatformDown, imageBtnSVGPathPrefix)
	}

	// ③ 隐藏 file input(accept^=image 优先,兼容 accept*=image)直接 SetFiles。
	in, err := page.Timeout(8 * time.Second).Element(`input[type="file"][accept^="image"]`)
	if err != nil {
		in, err = page.Timeout(4 * time.Second).Element(`input[type="file"][accept*="image"]`)
		if err != nil {
			return fmt.Errorf("%w: 图片上传 file input 未出现: %v", platform.ErrPlatformDown, err)
		}
	}
	if err := in.SetFiles([]string{localPath}); err != nil {
		return fmt.Errorf("%w: 插图 SetFiles: %v", platform.ErrUnknown, err)
	}

	// ④ 等 modal 预览缩略图出现头条 CDN URL(= 上传完成信号)。
	if !p.waitImageUploaded(page, 30*time.Second) {
		p.dismissImageModal(page)
		return fmt.Errorf("%w: 插图上传超时(未出现头条 CDN 预览)", platform.ErrPlatformDown)
	}

	// ⑤ 点「确定」commit 到 ProseMirror,并验证真出了 <img>(不只看按钮点到)。
	imgsBefore := p.proseMirrorImgCount(page)
	if _, ok := clickPrimaryByText(page, 6*time.Second, "确定", "确认", "插入"); !ok {
		p.dismissImageModal(page)
		return fmt.Errorf("%w: 图片 modal「确定」按钮未点到", platform.ErrPlatformDown)
	}
	// 等 ProseMirror commit 出新 <img>(SYL 每图块渲 2 个 img,总数增长即 commit 成功)。
	// 比固定 sleep 更准也更可信:commit 慢则多等、快则早走;超时(疑没 commit)返回错误,
	// 由 fillBody 跳过该图——绝不让「点了确定却没 commit」静默丢图(2026-06-11 真站丢图症状)。
	if !p.waitImgCountGrew(page, imgsBefore, 6*time.Second) {
		p.dismissImageModal(page)
		return fmt.Errorf("%w: 图片「确定」后未出现新 <img> 节点(疑 commit 失败)", platform.ErrPlatformDown)
	}
	return nil
}

// waitImageUploaded 轮询图片上传 modal 的预览缩略图,直到 src 是头条 CDN URL 或超时。
func (p *Publisher) waitImageUploaded(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	js := `() => {
		const sels = ['.byte-modal img','.byte-dialog img','[class*="Modal"] img','[class*="modal"] img','[class*="upload"] img','[class*="Upload"] img'];
		const re = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic/;
		for (const s of sels) {
			for (const im of document.querySelectorAll(s)) {
				const src = im.src || im.getAttribute('src') || '';
				if (src && !src.startsWith('data:') && re.test(src)) return src;
			}
		}
		return '';
	}`
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js); err == nil && res != nil && res.Value.Str() != "" {
			return true
		}
		time.Sleep(600 * time.Millisecond)
	}
	return false
}

// dismissImageModal 关闭图片上传 modal(优先点「取消」,失败按 Escape)。
func (p *Publisher) dismissImageModal(page *rod.Page) {
	if _, ok := clickPrimaryByText(page, 3*time.Second, "取消"); ok {
		return
	}
	_, _ = page.Eval(`() => {
		const x = document.querySelector('.byte-modal-close, [class*="Modal"] [class*="close"]');
		if (x) { try { x.click(); } catch(e){} }
		return true;
	}`)
}

// ── 发布 ────────────────────────────────────────────────────────────────────

// hasPublishButton 在 timeout 内只判定「预览并发布」按钮是否存在(dry-run 用,不点击)。
func (p *Publisher) hasPublishButton(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => [...document.querySelectorAll('button')].some(b => b.offsetParent !== null && (b.textContent||'').trim().startsWith('预览并发布'))`)
		if err == nil && res != nil && res.Value.Bool() {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// dismissDesktopNotice 只关闭“温馨提示/请使用电脑访问”弹窗。返回是否见过该弹窗。
func (p *Publisher) dismissDesktopNotice(page *rod.Page) bool {
	seen := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`() => {
			const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
			for (const c of document.querySelectorAll('[role="dialog"],.byte-modal-wrapper,.byte-modal')) {
				if (c.offsetParent === null) continue;
				const text = norm(c.innerText || c.textContent || '');
				if (!text.includes('温馨提示') || !text.includes('电脑访问')) continue;
				const button = [...c.querySelectorAll('button')].find((b) => !b.disabled && norm(b.textContent) === '确定');
				if (button) { try { button.click(); return 'clicked'; } catch (e) {} }
				const close = c.querySelector('.byte-modal-close-icon,[class*="close"],[aria-label*="close"]');
				if (close) { try { close.click(); return 'clicked'; } catch (e) {} }
				return 'present';
			}
			return 'absent';
		}`)
		if err != nil || res == nil {
			return seen
		}
		switch res.Value.Str() {
		case "absent":
			return seen
		case "clicked", "present":
			seen = true
		}
		time.Sleep(250 * time.Millisecond)
	}
	return seen
}

// dismissDesktopNoticeAndWaitEditor 处理冷启动「请使用电脑访问」弹层的重挂载竞态。
// 真站点「确定」后会重新导航图文微前端：标题框/底部设置仍可见，ProseMirror 却短暂
// 卸载并停在 editor-loading。此时尚未写入标题/正文，可安全地重新等待并做一次有界冷加载自救。
func (p *Publisher) dismissDesktopNoticeAndWaitEditor(page *rod.Page) error {
	if !p.dismissDesktopNotice(page) {
		return nil
	}
	return p.waitEditorReady(page, editorReadyTimeout, editorRecoveryReloads)
}

// validatePreSubmit 是 dry-run 与真发共用的最终表单预检，不触发任何提交。
func (p *Publisher) validatePreSubmit(page *rod.Page) error {
	p.dismissDesktopNotice(page)
	res, err := page.Eval(`() => {
		const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
		const pageText = document.body ? (document.body.innerText || '') : '';
		if (pageText.includes('保存失败')) return 'save_failed';
		const dialog = [...document.querySelectorAll('[role="dialog"],.byte-modal-wrapper,.byte-modal')]
			.find((c) => c.offsetParent !== null && norm(c.innerText || c.textContent).includes('电脑访问'));
		if (dialog) return 'desktop_notice';
		const title = document.querySelector('textarea[placeholder*="标题"]');
		if (!title || norm(title.value).length < 2) return 'title';
		const body = document.querySelector('.ProseMirror');
		if (!body || norm(body.innerText || body.textContent).length < 1) return 'body';
		const noCover = [...document.querySelectorAll('.article-cover-radio-group label,label.byte-radio')]
			.some((label) => {
				if (norm(label.textContent) !== '无封面') return false;
				const input = label.querySelector('input[type="radio"]');
				const marker = label.querySelector('.byte-radio-inner');
				return !!(input && input.checked)
					|| !!(marker && /checked|active|selected/i.test(String(marker.className)))
					|| /checked|active|selected/i.test(String(label.className));
			});
		const coverRe = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic|^blob:/;
		const hasCover = [...document.querySelectorAll('.article-cover-images img,.article-cover img,[class*="cover"] img,[class*="Cover"] img')]
			.some((img) => img.offsetParent !== null && coverRe.test(img.src || ''));
		if (!noCover && !hasCover) return 'cover';
		const button = [...document.querySelectorAll('button,[role="button"]')]
			.find((b) => b.offsetParent !== null && !b.disabled && b.getAttribute('aria-disabled') !== 'true'
				&& norm(b.textContent).startsWith('预览并发布'));
		if (!button) return 'publish_button';
		const r = button.getBoundingClientRect();
		if (r.width <= 0 || r.height <= 0) return 'publish_button';
		const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
		if (!hit || (hit !== button && !button.contains(hit))) return 'button_blocked';
		return 'ok';
	}`)
	if err != nil || res == nil {
		return fmt.Errorf("%w: 无法确认头条提交前表单状态: %v", platform.ErrPlatformDown, err)
	}
	switch state := res.Value.Str(); state {
	case "ok":
		return nil
	case "desktop_notice":
		return fmt.Errorf("%w: 头条“请使用电脑访问”遮罩未能关闭", platform.ErrPlatformDown)
	case "button_blocked":
		return fmt.Errorf("%w: 头条发布按钮被页面遮罩挡住", platform.ErrPlatformDown)
	case "save_failed":
		return fmt.Errorf("%w: 头条草稿仍显示保存失败，已阻止最终提交", platform.ErrPlatformDown)
	case "title":
		return fmt.Errorf("%w: 提交前校验失败(标题未正确写入)", platform.ErrContentRejected)
	case "body":
		return fmt.Errorf("%w: 提交前校验失败(正文未正确写入)", platform.ErrContentRejected)
	case "cover":
		return fmt.Errorf("%w: 提交前校验失败(封面未设置)", platform.ErrContentRejected)
	default:
		return fmt.Errorf("%w: 提交前校验失败(未找到可用的预览并发布按钮)", platform.ErrContentRejected)
	}
}

// setupCover 在**灌正文之前**设封面:封面区为空时优先「单图」+真传文章封面图;上传失败兜底
// 「无封面」(头条不强制封面、仍可发,避免封面问题卡死整篇);两路全败才报错。
//
// 命门(2026-06-11 真站取证):必须在 fillBody 灌内联图**之前**调用。若先灌图,头条会检测正文有图、
// 自动生成 3 张相同封面(multi-imgs、点发布被「请勿选择重复的封面」拦),且删除按钮/切 radio/锁
// 「无封面」全部无效或被 autosave 重渲染阻塞、清不掉;先设好单独封面再灌图则头条尊重已设封面、
// 不再自动填,封面 coverCount=1 → 顺利发布。
func (p *Publisher) setupCover(page *rod.Page, coverLocal string, step func(string)) error {
	p.dismissDesktopNotice(page)
	p.dismissToasts(page)
	coverSet := false
	if coverLocal != "" {
		var uploadErr error
		coverSet, uploadErr = p.uploadCover(page, coverLocal, step)
		if uploadErr != nil {
			return uploadErr
		}
		// 上传失败必须留痕:旧版静默回落「无封面」,运营只看到发出去没封面,完全不知道是
		// 封面控件没找到/上传超时(用户报"封面没上传"却无任何线索可查)。
		if !coverSet && step != nil {
			step("封面上传未成功(控件未找到/上传超时),回落「无封面」")
		}
	}
	if !coverSet {
		coverSet = p.selectCoverRadio(page, "无封面", 8*time.Second)
	}
	if !coverSet {
		return fmt.Errorf("%w: 封面设置失败(单图封面上传未成功,「无封面」也选不中)", platform.ErrContentRejected)
	}
	time.Sleep(500 * time.Millisecond)
	return nil
}

// clickPublishAndExtract 点「预览并发布」(= 最终发布)→ 二次确认 → 检测 → 抓链接。封面已由
// setupCover 在 fillBody 之前前置设好,这里不再碰封面。
//
// 命门(2026-06-11 真站取证彻底厘清):**头条不是两段式**。「预览并发布」是最终发布动作、会触发
// 封面等必填校验 —— **封面没设好就点它会被静默拦下**(弹「请添加封面」、页面纹丝不动、URL 不变),
// 既不报错也不发布。故封面必须在点发布前(且在 fillBody 灌图前,见 setupCover)就设好。
//
//	① 等 counter 稳定;② 点「预览并发布」;③ 可能弹二次确认模态(确认发布/确定,可信指针点击);
//	④ 检测成功/被拒 + 到内容管理页抓 toutiao.com/item/<id>。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, title string, beforeFinalSubmit func(step, submitState string) error) (string, error) {
	p.dismissDraftRecovery(page)
	p.dismissToasts(page)

	// (封面已在 Run 内 fillBody **之前**前置设好——见 setupCover 与 Run 内注释,这里不再设封面。)
	// 等草稿 counter 稳定 + 清 toast,否则点「预览并发布」落空。
	p.waitCounterStable(page, 2*time.Second, 8*time.Second)
	// 发布前底部若已亮「保存失败」:先自救一次(nudge 触发全新 autosave)再发。带着失败态的
	// 草稿点发布,头条会一直「保存中…/保存失败」打转,最终静默不发(生产「重试几次都发不出去」
	// 的现场)。
	if p.bodyHasSaveFailed(page) {
		p.dismissToasts(page)
		p.nudgeAutosave(page)
		p.waitCounterStable(page, 2*time.Second, 15*time.Second)
		if p.bodyHasSaveFailed(page) {
			return "", fmt.Errorf("%w: 头条草稿保存失败，自救后仍未恢复，已阻止最终提交", platform.ErrPlatformDown)
		}
	}
	p.dismissToasts(page)
	// 只把本次点击后新出现的可见反馈视为即时错误；历史审核状态/旧 Toast 不参与判定。
	baselineFeedback := p.visiblePublishFeedbackTexts(page)

	// ③ 这是一次真实提交动作:用可信指针事件,不能用 HTMLElement.click()。
	// 头条会在这里异步打开确认面板或直接发起正式请求;两种形态都交给后续检测处理。
	clicked, clickErr := p.realClickButtonWithCheckpoint(page, "预览并发布", 15*time.Second, func() error {
		if beforeFinalSubmit == nil {
			return fmt.Errorf("%w: 缺少最终提交检查点回调，已阻止真实发布", platform.ErrPlatformDown)
		}
		return beforeFinalSubmit("提交今日头条最终发布", "final_submit_started")
	})
	if clickErr != nil {
		return "", clickErr
	}
	if !clicked {
		return "", fmt.Errorf("%w: 找不到「预览并发布」按钮", platform.ErrPlatformDown)
	}

	// ④⑤ 检测结果 + 抓链接。**二次确认弹窗的真实点击并入 detectResultAndExtract 的循环**:
	// 点「预览并发布」后头条异步弹「确认发布」,短文弹得快、长文(草稿大)弹得慢可达数十秒,固定
	// 窗口轮询接不住长文 → 改由检测循环每轮探测+真实点(quickpub 验证 realClickButton→「提交成功」)。
	p.dismissToasts(page)
	return p.detectResultAndExtract(page, title, baselineFeedback, beforeFinalSubmit)
}

// (clickFinalPublish 已删:2026-06-11 真站取证证明头条**非两段式**——「预览并发布」即最终
//  发布动作,点完后页面 URL/按钮不变、不存在独立的「确认发布/立即发布」第二段按钮。)

// realClickButton 用裸 CDP 鼠标事件点首个「可见、未禁用、文案含 text」的 button/role=button。
// 今日头条的最终「确认发布」会拒绝 HTMLElement.click() 产生的 isTrusted=false 合成事件；
// rod 的 Element.Click 又会等待长文 autosave 下持续重渲染的元素稳定，容易卡到超时。因此这里只用
// JS 定位按钮中心坐标，再通过 Input.dispatchMouseEvent 派发 isTrusted=true 的 move/down/up。
func (p *Publisher) realClickButtonWithCheckpoint(page *rod.Page, text string, timeout time.Duration, before func() error) (bool, error) {
	type clickPoint struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(text) => {
			const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
			for (const b of document.querySelectorAll('button,[role="button"]')) {
				if (b.offsetParent === null || b.disabled || b.getAttribute('aria-disabled') === 'true' || !norm(b.textContent).includes(norm(text))) continue;
				b.scrollIntoView({block: 'center', inline: 'center'});
				const r = b.getBoundingClientRect();
				if (r.width <= 0 || r.height <= 0) continue;
				const x = r.left + r.width / 2, y = r.top + r.height / 2;
				const hit = document.elementFromPoint(x, y);
				if (!hit || (hit !== b && !b.contains(hit))) continue;
				return JSON.stringify({x, y});
			}
			return '';
		}`, text)
		if err == nil && res != nil && res.Value.Str() != "" {
			var pt clickPoint
			if json.Unmarshal([]byte(res.Value.Str()), &pt) == nil {
				if before == nil {
					return false, fmt.Errorf("%w: 缺少最终提交检查点", platform.ErrPlatformDown)
				}
				if err := before(); err != nil {
					return false, fmt.Errorf("%w: 最终提交检查点未能持久化: %v", platform.ErrPlatformDown, err)
				}
				if err := p.dispatchTrustedClickErr(page, pt.X, pt.Y); err != nil {
					return false, fmt.Errorf("%w: 最终发布点击结果不确定，禁止再次点击: %v", platform.ErrUnknown, err)
				}
				return true, nil
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false, nil
}

func (p *Publisher) realClickButton(page *rod.Page, text string, timeout time.Duration) bool {
	type clickPoint struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(text) => {
			const norm = (s) => (s || '').replace(/\s+/g, '');
			for (const b of document.querySelectorAll('button,[role="button"]')) {
				if (b.offsetParent === null || b.disabled || b.getAttribute('aria-disabled') === 'true' || !norm(b.textContent).includes(norm(text))) continue;
				b.scrollIntoView({block: 'center', inline: 'center'});
				const r = b.getBoundingClientRect();
				if (r.width <= 0 || r.height <= 0) continue;
				const x = r.left + r.width / 2;
				const y = r.top + r.height / 2;
				const hit = document.elementFromPoint(x, y);
				if (!hit || (hit !== b && !b.contains(hit))) continue;
				return JSON.stringify({x, y});
			}
			return '';
		}`, text)
		if err == nil && res != nil && res.Value.Str() != "" {
			var pt clickPoint
			if json.Unmarshal([]byte(res.Value.Str()), &pt) == nil {
				if err = (proto.InputDispatchMouseEvent{
					Type: proto.InputDispatchMouseEventTypeMouseMoved,
					X:    pt.X,
					Y:    pt.Y,
				}).Call(page); err == nil {
					err = (proto.InputDispatchMouseEvent{
						Type:       proto.InputDispatchMouseEventTypeMousePressed,
						X:          pt.X,
						Y:          pt.Y,
						Button:     proto.InputMouseButtonLeft,
						ClickCount: 1,
					}).Call(page)
				}
				if err == nil {
					err = (proto.InputDispatchMouseEvent{
						Type:       proto.InputDispatchMouseEventTypeMouseReleased,
						X:          pt.X,
						Y:          pt.Y,
						Button:     proto.InputMouseButtonLeft,
						ClickCount: 1,
					}).Call(page)
				}
				if err == nil {
					return true
				}
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// realClickPublishConfirm 只在可见发布确认界面内用可信指针事件点击一次确认按钮。
// 全页面的「确定」可能属于上传抽屉/编辑器引导,不能拿来当发布确认。头条 2026-09 新版
// 把预览确认页内联在 .publish-footer.inline-editor(不是 modal/dialog)。真站已观测到
// 「返回编辑 + 确认发布」和「预览 + 确认发布」两种严格形态；后者的确认键还必须是
// button.publish-btn.publish-btn-last。只有目标是「确认发布/立即发布」且命中其中一种形态
// 时才放行，避免退化为全页面模糊点击。
func (p *Publisher) realClickPublishConfirm(page *rod.Page, text string, timeout time.Duration, beforeFinalSubmit func(step, submitState string) error) (bool, error) {
	type clickPoint struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	js := `([text, selectors]) => {
		const norm = (s) => (s || '').replace(/[\\s\\u200B\\u200C\\u200D\\uFEFF]/g, '');
		const wanted = norm(text);
		for (const selector of selectors) {
			for (const modal of document.querySelectorAll(selector)) {
				if (modal.offsetParent === null) continue;
				const inline = modal.matches('.publish-footer.inline-editor');
				let inlinePreviewVariant = false;
				if (inline) {
					if (wanted !== '确认发布' && wanted !== '立即发布') continue;
					const controls = [...modal.querySelectorAll('button,[role="button"]')]
						.filter(b => b.offsetParent !== null);
					const hasBack = controls.some(b => norm(b.textContent) === '返回编辑');
					const hasPreview = controls.some(b => norm(b.textContent) === '预览');
					if (!hasBack && !hasPreview) continue;
					inlinePreviewVariant = !hasBack && hasPreview;
				}
				for (const b of modal.querySelectorAll('button,[role="button"]')) {
					if (b.offsetParent === null || b.disabled || b.getAttribute('aria-disabled') === 'true') continue;
					if (inline && norm(b.textContent) !== wanted) continue;
					if (inlinePreviewVariant && !b.matches('button.publish-btn.publish-btn-last')) continue;
					if (!norm(b.textContent).includes(wanted)) continue;
					b.scrollIntoView({block: 'center', inline: 'center'});
					const r = b.getBoundingClientRect();
					if (r.width <= 0 || r.height <= 0) continue;
					const x = r.left + r.width / 2;
					const y = r.top + r.height / 2;
					const hit = document.elementFromPoint(x, y);
					if (!hit || (hit !== b && !b.contains(hit))) continue;
					return JSON.stringify({x, y});
				}
			}
		}
		return '';
	}`
	selectors := []string{`[role="dialog"]`, `.byte-modal`, `.byte-dialog`, `[class*="Modal"]`, `.publish-footer.inline-editor`}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(js, []any{text, selectors})
		if err == nil && res != nil && res.Value.Str() != "" {
			var pt clickPoint
			if json.Unmarshal([]byte(res.Value.Str()), &pt) == nil {
				if beforeFinalSubmit == nil {
					return false, fmt.Errorf("%w: 缺少今日头条发布确认检查点回调", platform.ErrPlatformDown)
				}
				if err := beforeFinalSubmit("确认今日头条最终发布", "final_submit_continuation"); err != nil {
					return false, err
				}
				if err := p.dispatchTrustedClickErr(page, pt.X, pt.Y); err != nil {
					return false, fmt.Errorf("%w: 发布确认点击结果不确定，禁止再次点击: %v", platform.ErrUnknown, err)
				}
				return true, nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false, nil
}

func (p *Publisher) dispatchTrustedClick(page *rod.Page, x, y float64) bool {
	return p.dispatchTrustedClickErr(page, x, y) == nil
}

func (p *Publisher) dispatchTrustedClickErr(page *rod.Page, x, y float64) error {
	if err := (proto.InputDispatchMouseEvent{
		Type: proto.InputDispatchMouseEventTypeMouseMoved,
		X:    x,
		Y:    y,
	}).Call(page); err != nil {
		return err
	}
	if err := (proto.InputDispatchMouseEvent{
		Type:       proto.InputDispatchMouseEventTypeMousePressed,
		X:          x,
		Y:          y,
		Button:     proto.InputMouseButtonLeft,
		ClickCount: 1,
	}).Call(page); err != nil {
		return err
	}
	return (proto.InputDispatchMouseEvent{
		Type:       proto.InputDispatchMouseEventTypeMouseReleased,
		X:          x,
		Y:          y,
		Button:     proto.InputMouseButtonLeft,
		ClickCount: 1,
	}).Call(page)
}

// selectWorkDeclaration 选择并严格验证「作品声明」中的目标项。头条当前使用
// ByteDesign checkbox，文字常在 label 的子 span 中；因此按精确文案定位控件容器，
// 用 CDP 可信鼠标事件只点击一次，再回读 input/ARIA/checked 类。无法确认选中时返回
// false，调用方必须在最终提交前失败关闭，不能重复点击导致复选框反向取消。
func (p *Publisher) selectWorkDeclaration(page *rod.Page, want string, timeout time.Duration) bool {
	type declarationPoint struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	find := `(want) => {
		const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
		const controlSelector = 'label,[role="checkbox"],[role="radio"],.byte-checkbox,.byte-radio';
		const candidates = [...document.querySelectorAll(controlSelector + ',span,div')]
			.filter(el => el.offsetParent !== null && norm(el.textContent) === norm(want));
		for (const el of candidates) {
			const owner = el.matches(controlSelector) ? el : el.closest(controlSelector);
			if (!owner || owner.offsetParent === null || norm(owner.textContent) !== norm(want)) continue;
			const input = owner.matches('input[type="checkbox"],input[type="radio"]')
				? owner
				: owner.querySelector('input[type="checkbox"],input[type="radio"]');
			const nodes = [owner, ...owner.querySelectorAll('.byte-checkbox-inner,.byte-radio-inner,[aria-checked]')];
			const selected = !!(input && input.checked)
				|| nodes.some(node => node.getAttribute('aria-checked') === 'true'
					|| /(^|[\s_-])(checked|selected|active)([\s_-]|$)/i.test(String(node.className || '')));
			if (selected) return 'selected';
			owner.scrollIntoView({block: 'center', inline: 'center'});
			const r = owner.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) continue;
			const x = r.left + r.width / 2, y = r.top + r.height / 2;
			const hit = document.elementFromPoint(x, y);
			if (!hit || (hit !== owner && !owner.contains(hit))) continue;
			return JSON.stringify({x, y});
		}
		return '';
	}`

	clicked := false
	expandAttempted := false
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(find, want)
		if err == nil && res != nil {
			state := res.Value.Str()
			if state == "selected" {
				return true
			}
			if state != "" && !clicked {
				var pt declarationPoint
				if json.Unmarshal([]byte(state), &pt) == nil {
					// 复选项只允许点一次；点击结果不明确时必须失败，不能再次点击。
					clicked = true
					if !p.dispatchTrustedClick(page, pt.X, pt.Y) {
						return false
					}
					time.Sleep(150 * time.Millisecond)
				}
			}
			if state == "" && !expandAttempted {
				expandAttempted = true
				if p.realClickExactText(page, "发文设置", 1200*time.Millisecond) {
					time.Sleep(300 * time.Millisecond)
				}
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return false
}

// realClickExactText 仅用于展开非破坏性的编辑器设置区。它要求可见元素文案精确
// 相等，并通过 CDP 派发可信点击，避免宽泛 contains 误点其它控件。
func (p *Publisher) realClickExactText(page *rod.Page, text string, timeout time.Duration) bool {
	type clickPoint struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	js := `(text) => {
		const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
		for (const el of document.querySelectorAll('button,[role="button"],span,div')) {
			if (el.offsetParent === null || norm(el.textContent) !== norm(text)) continue;
			const target = el.closest('button,[role="button"]') || el;
			target.scrollIntoView({block: 'center', inline: 'center'});
			const r = target.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) continue;
			const x = r.left + r.width / 2, y = r.top + r.height / 2;
			const hit = document.elementFromPoint(x, y);
			if (!hit || (hit !== target && !target.contains(hit))) continue;
			return JSON.stringify({x, y});
		}
		return '';
	}`
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(js, text)
		if err == nil && res != nil && res.Value.Str() != "" {
			var pt clickPoint
			if json.Unmarshal([]byte(res.Value.Str()), &pt) == nil {
				return p.dispatchTrustedClick(page, pt.X, pt.Y)
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// selectCoverRadio 在发布设置面板里选中「展示封面」的某个单选(无封面/单图/三图),并验证切换生效。
//
// 命门(2026-06-11 真站翻车实测):旧实现 body 兜底 + includes 匹配,会点中文案为
// 「单图三图无封面」的 radio-group 容器并返回成功 —— 单选实际没切换,默认仍是「单图」
// 且封面为空,发布被头条前端必填校验拦死。现在:
//   - 只认「规范化文案 === 目标值」的 label / 叶子节点(容器含全部选项文案,恒不匹配);
//   - label 内有 input[type=radio] 时必须验证 input.checked(label.click 不生效再补 input.click);
//   - 无 input 的简化结构(旧版面板/假站)无从验证,精确文案点击即视为成功。
func (p *Publisher) selectCoverRadio(page *rod.Page, want string, timeout time.Duration) bool {
	type coverPoint struct {
		X          float64 `json:"x"`
		Y          float64 `json:"y"`
		Verifiable bool    `json:"verifiable"`
	}
	js := `(want) => {
		const norm = (s) => (s || '').replace(/[\s\u200B\u200C\u200D\uFEFF]/g, '');
		const labels = [...document.querySelectorAll('.article-cover-radio-group label,label.byte-radio')]
			.filter((l) => l.offsetParent !== null && norm(l.textContent) === want);
		for (const label of labels) {
			const input = label.querySelector('input[type="radio"]');
			const marker = label.querySelector('.byte-radio-inner');
			const selected = !!(input && input.checked)
				|| !!(marker && /checked|active|selected/i.test(String(marker.className)))
				|| /checked|active|selected/i.test(String(label.className));
			if (selected) return 'selected';
			label.scrollIntoView({block: 'center', inline: 'center'});
			const r = label.getBoundingClientRect();
			if (r.width > 0 && r.height > 0) return JSON.stringify({
				x: r.left + r.width / 2, y: r.top + r.height / 2,
				verifiable: !!input || !!marker
			});
		}
		return '';
	}`
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js, want); err == nil && res != nil {
			state := res.Value.Str()
			if state == "selected" {
				return true
			}
			if state != "" {
				var pt coverPoint
				if json.Unmarshal([]byte(state), &pt) == nil && p.dispatchTrustedClick(page, pt.X, pt.Y) {
					if !pt.Verifiable {
						return true
					}
					time.Sleep(150 * time.Millisecond)
				}
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false
}

// uploadCover 把本地封面图传到「展示封面 · 单图」(2026-06-11 真站取证重写)。
//
// 真站流程:① 选「单图」radio(默认即是);② 点 .article-cover-add(+卡片)弹**右侧 .byte-drawer
// 上传抽屉**(不是 .byte-modal —— 旧代码 hasOpenModal 只认 .byte-modal 认不出 drawer,误判
// 上传成功却没点「确定」、抽屉挂着挡住发布,是封面没真传的根因);③ 抽屉里隐藏 file input
// (parent=upload-handler)直接 SetFiles;④ 等 CDN 图加载完成、进度停止且「确定」稳定可用;
// ⑤ 可信指针只点一次「确定」;⑥ 同时验证抽屉关闭且封面缩略图 commit 到主表单。
// 只有明确失败且抽屉已安全关闭时才返回 false 走无封面回退;状态不明则返回提交前错误。
func (p *Publisher) uploadCover(page *rod.Page, localPath string, step func(string)) (bool, error) {
	if localPath == "" {
		return false, nil
	}
	_ = p.selectCoverRadio(page, "单图", 4*time.Second)
	// ② 点 +卡片开上传抽屉。
	if res, err := page.Eval(`() => { const c = document.querySelector('.article-cover-add'); if (!c) return false; c.click(); return true; }`); err != nil || res == nil || !res.Value.Bool() {
		return false, nil
	}
	time.Sleep(1500 * time.Millisecond)
	// ③ 抽屉内隐藏 file input 直接 SetFiles(优先抽屉内,兜底全局 image input)。
	in, err := page.Timeout(8 * time.Second).Element(`.byte-drawer input[type="file"][accept*="image"]`)
	if err != nil {
		in, err = page.Timeout(3 * time.Second).Element(`input[type="file"][accept*="image"]`)
		if err != nil {
			if !p.dismissCoverDrawer(page) {
				return false, fmt.Errorf("%w: 封面上传控件未找到且上传界面无法关闭", platform.ErrPlatformDown)
			}
			return false, nil
		}
	}
	if err := in.SetFiles([]string{localPath}); err != nil {
		if !p.dismissCoverDrawer(page) {
			return false, fmt.Errorf("%w: 封面文件选择失败且上传界面无法关闭", platform.ErrPlatformDown)
		}
		return false, nil
	}
	// ④ CDN 图可能在进度条完成前就出现。要等图片真加载、进度/旋转
	// 停止、确认按钮可点，并且连续两轮稳定。
	uploadState := p.waitCoverDrawerUploaded(page, 45*time.Second)
	if uploadState == "failed" {
		if !p.dismissCoverDrawer(page) {
			return false, fmt.Errorf("%w: 封面上传失败且上传界面无法关闭", platform.ErrPlatformDown)
		}
		return false, nil
	}
	if uploadState != "ready" {
		_ = p.dismissCoverDrawer(page)
		return false, fmt.Errorf("%w: 封面上传在限时内未完成,已在填写正文前中止", platform.ErrPlatformDown)
	}
	if step != nil {
		step("封面上传完成")
	}
	// ⑤ 点抽屉「确定」提交封面(必须,否则封面不 commit、抽屉挡发布)。
	clicked, clickErr := p.clickCoverDrawerConfirm(page)
	if clickErr != nil {
		return false, clickErr
	}
	if !clicked {
		if !p.dismissCoverDrawer(page) {
			return false, fmt.Errorf("%w: 未能点击封面确认,且上传界面无法关闭", platform.ErrPlatformDown)
		}
		return false, nil
	}
	if step != nil {
		step("封面确认已点击")
	}
	// ⑥ 同时验证抽屉真关闭 + 主表单严格封面区出现 CDN 缩略图。
	if p.waitCoverCommitted(page, 15*time.Second) {
		if step != nil {
			step("封面已提交")
		}
		return true, nil
	}
	if p.coverDrawerVisible(page) {
		return false, fmt.Errorf("%w: 封面确认点击后上传界面仍未关闭,已阻止填写正文", platform.ErrPlatformDown)
	}
	return false, fmt.Errorf("%w: 封面确认点击后未在主表单检测到已提交封面,已阻止填写正文", platform.ErrPlatformDown)
}

func (p *Publisher) coverDrawerUploadState(page *rod.Page) string {
	res, err := page.Eval(`() => {
		const visible = (el) => !!el && el.offsetParent !== null && el.getClientRects().length > 0;
		const containers = [...document.querySelectorAll(
			'.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]'
		)];
		const c = containers.find((el) => visible(el) && (
			el.querySelector('input[type="file"][accept*="image"]')
			|| /(?:上传图片|本地上传|选择图片)/.test(el.innerText || '')
		));
		if (!c) return 'closed';
		const text = (c.innerText || '').replace(/\s+/g, '');
		if (/(?:图片|文件)?上传失败/.test(text)) return 'failed';
		const re = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic/;
		const imageReady = [...c.querySelectorAll('img')].some((im) => {
			const src = im.currentSrc || im.src || im.getAttribute('src') || '';
			return visible(im) && !src.startsWith('data:') && re.test(src)
				&& im.complete && im.naturalWidth > 0;
		});
		if (!imageReady) return 'uploading';
		for (const el of c.querySelectorAll(
			'[role="progressbar"],progress,.byte-spin-spinning,[class*="uploading"],[class*="Uploading"],[class*="loading"],[class*="Loading"]'
		)) {
			if (!visible(el)) continue;
			const raw = el.getAttribute('aria-valuenow') || el.value || '';
			const value = Number(raw);
			if (el.matches('[role="progressbar"],progress') && Number.isFinite(value) && value >= 100) continue;
			return 'uploading';
		}
		const norm = (s) => (s || '').replace(/\s+/g, '');
		const confirm = [...c.querySelectorAll('button,[role="button"]')].find((b) =>
			visible(b) && /^(?:确定|确认|完成)$/.test(norm(b.textContent))
		);
		if (!confirm || confirm.disabled || confirm.getAttribute('aria-disabled') === 'true'
			|| /disabled|loading/i.test(String(confirm.className || ''))
			|| getComputedStyle(confirm).pointerEvents === 'none') return 'uploading';
		return 'ready';
	}`)
	if err != nil || res == nil {
		return "unknown"
	}
	return res.Value.Str()
}

// waitCoverDrawerUploaded 要求上传就绪状态连续两轮稳定，防止 CDN 预览抢跑进度条。
func (p *Publisher) waitCoverDrawerUploaded(page *rod.Page, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	readyStreak := 0
	for time.Now().Before(deadline) {
		state := p.coverDrawerUploadState(page)
		if state == "failed" {
			return state
		}
		if state == "ready" {
			readyStreak++
			if readyStreak >= 2 {
				return "ready"
			}
		} else {
			readyStreak = 0
			if state == "closed" {
				return "closed"
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return "timeout"
}

// clickCoverDrawerConfirm 用 CDP 可信指针点一次封面上传抽屉的「确定」。
func (p *Publisher) clickCoverDrawerConfirm(page *rod.Page) (bool, error) {
	type clickPoint struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	deadline := time.Now().Add(8 * time.Second)
	js := `() => {
		const norm = (s) => (s || '').replace(/\s+/g, '');
		for (const c of document.querySelectorAll('.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]')) {
			if (c.offsetParent === null) continue;
			if (!c.querySelector('input[type="file"][accept*="image"]')
				&& !/(?:上传图片|本地上传|选择图片)/.test(c.innerText || '')) continue;
			const btns = [...c.querySelectorAll('button,[role="button"]')].filter(b =>
				b.offsetParent !== null && !b.disabled && b.getAttribute('aria-disabled') !== 'true'
				&& !/disabled|loading/i.test(String(b.className || ''))
				&& getComputedStyle(b).pointerEvents !== 'none'
			);
			let hit = btns.find(b => /byte-btn-primary/.test(String(b.className)) && /^(确定|确认|完成)$/.test(norm(b.textContent)));
			if (!hit) hit = btns.find(b => /^(确定|确认|完成)$/.test(norm(b.textContent)));
			if (!hit) continue;
			hit.scrollIntoView({block:'center',inline:'center'});
			const r = hit.getBoundingClientRect();
			if (r.width <= 0 || r.height <= 0) continue;
			const x = r.left + r.width / 2, y = r.top + r.height / 2;
			const top = document.elementFromPoint(x, y);
			if (!top || (top !== hit && !hit.contains(top))) continue;
			return JSON.stringify({x, y});
		}
		return '';
	}`
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js); err == nil && res != nil && res.Value.Str() != "" {
			var pt clickPoint
			if json.Unmarshal([]byte(res.Value.Str()), &pt) == nil {
				if err := p.dispatchTrustedClickErr(page, pt.X, pt.Y); err != nil {
					return false, fmt.Errorf("%w: 封面确认点击结果不确定,已阻止继续填写正文: %v", platform.ErrPlatformDown, err)
				}
				return true, nil
			}
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false, nil
}

// dismissCoverDrawer 关封面上传抽屉(取消/关闭按钮;失败按 Escape)。
func (p *Publisher) dismissCoverDrawer(page *rod.Page) bool {
	res, _ := page.Eval(`() => {
		for (const c of document.querySelectorAll('.byte-drawer,.byte-modal,[role="dialog"]')) {
			if (c.offsetParent === null) continue;
			const cancel = [...c.querySelectorAll('button')].find(b => /^(取消|关闭)$/.test((b.textContent || '').replace(/\s+/g, '')));
			if (cancel) { try { cancel.click(); return true; } catch (e) {} }
			const x = c.querySelector('[class*="close"],[aria-label*="close"]');
			if (x) { try { x.click(); return true; } catch (e) {} }
		}
		return false;
	}`)
	if res == nil || !res.Value.Bool() {
		_ = page.Keyboard.Type(input.Escape)
	}
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if !p.coverDrawerVisible(page) {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

func (p *Publisher) coverDrawerVisible(page *rod.Page) bool {
	res, err := page.Eval(`() => [...document.querySelectorAll('.byte-drawer,.byte-modal,.byte-dialog,[role="dialog"],[class*="Modal"]')]
		.some((c) => c.offsetParent !== null && c.getClientRects().length > 0 && (
			c.querySelector('input[type="file"][accept*="image"]')
			|| /(?:上传图片|本地上传|选择图片)/.test(c.innerText || '')
		))`)
	return err == nil && res != nil && res.Value.Bool()
}

func (p *Publisher) waitCoverCommitted(page *rod.Page, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !p.coverDrawerVisible(page) && p.coverThumbnailPresent(page) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}

// coverThumbnailPresent 封面区(.article-cover-images)是否已 commit 可见缩略图(头条 CDN 图)。
// 只看封面区、不看上传抽屉(抽屉里的预览图不算 commit;排除 blob,要真 CDN)。
func (p *Publisher) coverThumbnailPresent(page *rod.Page) bool {
	res, err := page.Eval(`() => {
		const re = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|bdxiguastatic/;
		for (const im of document.querySelectorAll('.article-cover-images img,.article-cover img')) {
			if (im.offsetParent === null) continue;
			const src = im.currentSrc || im.src || '';
			if (src && !src.startsWith('data:') && re.test(src)
				&& im.complete && im.naturalWidth > 0) return true;
		}
		return false;
	}`)
	return err == nil && res != nil && res.Value.Bool()
}

// beginSignedPublish/finishSignedPublish 跟踪带签名真发布请求从发出到 response body 解析完成。
// 新请求开始时清掉旧唤醒信号，防止前一轮非零业务码让检测循环跳过本轮成功回执的解析。
func (p *Publisher) beginSignedPublish() {
	p.publishPending.Add(1)
	if p.publishSignal == nil {
		return
	}
	for {
		select {
		case <-p.publishSignal:
		default:
			return
		}
	}
}

func (p *Publisher) finishSignedPublish() {
	pending := p.publishPending.Add(-1)
	if pending < 0 {
		p.publishPending.Store(0)
		pending = 0
	}
	if pending == 0 && p.publishSignal != nil {
		select {
		case p.publishSignal <- struct{}{}:
		default:
		}
	}
}

// waitPublishOutcome 给 response 监听器一个短窗口读取并解析带签名发布响应的 body。
// publishLast 才是数据源；channel 只负责唤醒，不能据其本身判断成功或失败。
func (p *Publisher) waitPublishOutcome(timeout time.Duration) {
	if timeout <= 0 || p.publishSignal == nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-p.publishSignal:
	case <-timer.C:
	}
}

// visiblePublishFeedbackTexts 只读取当前可见的 Toast/Alert/Dialog 文案。
// 禁止扫描 document.body：内容管理页的筛选项与历史文章状态可能包含“审核未通过”，
// 但它们都不是本次提交的即时错误。
func (p *Publisher) visiblePublishFeedbackTexts(page *rod.Page) []string {
	res, err := page.Eval(`() => {
		const selectors = [
			'[role="alert"]', '[role="dialog"]',
			'.byte-message', '.byte-message-notice', '.byte-message-wrapper',
			'.byte-notification-notice', '.byte-toast', '.byte-modal', '.byte-dialog',
			'[class*="toast"]', '[class*="Toast"]'
		];
		const seen = new Set();
		const out = [];
		for (const el of document.querySelectorAll(selectors.join(','))) {
			if (seen.has(el)) continue;
			seen.add(el);
			const style = getComputedStyle(el);
			if (style.display === 'none' || style.visibility === 'hidden' || style.opacity === '0') continue;
			if (!el.getClientRects().length) continue;
			const text = (el.innerText || el.textContent || '').replace(/\s+/g, ' ').trim().slice(0, 500);
			if (text) out.push(text);
		}
		return JSON.stringify(out);
	}`)
	if err != nil || res == nil {
		return nil
	}
	var texts []string
	if err := json.Unmarshal([]byte(res.Value.Str()), &texts); err != nil {
		return nil
	}
	return texts
}

func normalizePublishFeedback(text string) string {
	return strings.Join(strings.Fields(text), "")
}

// classifyPublishFeedback 只分类本次点击后新出现的即时反馈。
// “审核未通过”属于文章提交后的平台审核状态，不代表本次发布请求失败，故不在失败词表中。
func classifyPublishFeedback(texts, baseline []string) (kind, keyword string) {
	before := make(map[string]struct{}, len(baseline))
	for _, text := range baseline {
		if norm := normalizePublishFeedback(text); norm != "" {
			before[norm] = struct{}{}
		}
	}
	rateWords := []string{"操作过于频繁", "请求过于频繁", "发布过于频繁"}
	failWords := []string{
		"发布失败", "敏感词", "存在违规", "请填写", "请输入", "已达上限",
		"内容过短", "标题过短", "请上传封面", "请设置封面", "封面不能为空",
		"请添加封面", "请选择封面",
	}
	for _, raw := range texts {
		text := normalizePublishFeedback(raw)
		if text == "" {
			continue
		}
		if _, existed := before[text]; existed {
			continue
		}
		for _, word := range rateWords {
			if strings.Contains(text, word) {
				return "rate", word
			}
		}
		for _, word := range failWords {
			if strings.Contains(text, word) {
				return "fail", word
			}
		}
	}
	return "", ""
}

// detectResultAndExtract 点发布后轮询成功/被拒/风控信号,成功则到内容管理页抓文章链接。
func (p *Publisher) detectResultAndExtract(page *rod.Page, title string, baselineFeedback []string, beforeFinalSubmit func(step, submitState string) error) (string, error) {
	// 120s:给瞬时 7050「保存失败」充分的重试自愈窗口(真站取证:重试约 24s/6 次后转 code 0 成功;
	// 旧 90s + saveFailStreak>=6 早停在第~15s 掐断重试,正是「每次发都失败」的真因)。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 120*time.Second)
	defer cancel()
	// 单次提交闩锁:预览按钮已经点击后,无论确认弹窗是否出现,都禁止再次点击预览。
	// 否则每轮无终态都会把发布面板 toggle 一次,表现为页面约每 2 秒刷新/闪回。
	confirmClicked := false
	for {
		select {
		case <-deadlineCtx.Done():
			// 超时报错分两种情形(publishLast 只记**带签名的真发布**,auto-save 7050 噪音已被滤掉):
			if out, ok := p.publishLast.Load().(publishOutcome); ok {
				// 情形①:真发布请求**发出过**但没返 code:0 → 报它的真实业务码。
				msg := out.Msg
				if msg == "" {
					msg = "未知"
				}
				// 真发布持续返 7050 ≈ 短时间发布过多触发软限流(同号约 10 篇/天),只能间隔后再发。
				hint := "请稍后重发"
				if out.Code == 7050 {
					hint = "真发布持续保存失败多为短时间发布过多触发头条软限流(同号约 10 篇/天),请间隔数小时或换号再发"
				}
				return "", fmt.Errorf("%w: 头条真发布接口返回 code %d「%s」(已发起 %d 次签名发布仍未成功);%s%s",
					platform.ErrPlatformDown, out.Code, msg, p.publishCalls.Load(), hint, p.autosaveFailNote())
			}
			// 情形②:**从未发出带签名的真发布请求** = 点「预览并发布」后面板没推进到「确认发布」、
			// 签名发布没机会发出。最常见两因:① **软限流**——同号短时间发太多,点「预览并发布」无响应、
			// 页面无任何限流提示(记忆已记,与本现象完全吻合);② 发布按钮没点中/草稿未就绪。
			tip := "点「预览并发布」后未推进到「确认发布」,签名发布未发出;最常见是同号短时间发布过多触发头条软限流(预览并发布点了无反应也无提示),请间隔数小时或换号再发"
			if hint := p.publishStuckHint(page); hint != "" {
				return "", fmt.Errorf("%w: 未发出真正的发布请求(%s;%s)%s", platform.ErrUnknown, tip, hint, p.autosaveFailNote())
			}
			return "", fmt.Errorf("%w: 未发出真正的发布请求(%s)%s", platform.ErrUnknown, tip, p.autosaveFailNote())
		default:
		}
		// 风控强信号(验证码/登录失效/封号)中途冒出 → 直接归类。
		if signal, fatal := p.classifyPage(page); fatal != nil {
			return "", fmt.Errorf("%w: 发布中命中风控信号 %s", fatal, signal)
		}

		// 网络监听异步读 response body；给本轮真发布回执一个很短的完成窗口，再考虑 UI 兜底信号。
		p.waitPublishOutcome(350 * time.Millisecond)

		// ★ 主信号:**带签名的真发布** /article/publish 的业务码(老 Python 同款,比抓 DOM 文案可靠)。
		//   code==0 → 真发布成功。
		//   - 响应带 pgc_id → 铁定成功,直接拼 URL(老 Python 同款,免反查列表)。
		//   - 响应**无 pgc_id**(头条部分账号发布成功只回 data.content 渲染正文,无 pgc_id)→ 不能空 URL 当成功
		//     (那可能是"预览"未真发,会变回假发布)。**必须去内容管理页确认文章确实入列、拿到真实 pgc_id 才算成功**;
		//     确认不到则报失败(疑似仅预览未真发),绝不假成功。extractArticleURL 会导航离开编辑器,故只在已确认
		//     拿到 code:0 这一刻调用一次、据其结果定成败。
		//   非零码(7050 等)→ auto-save 噪音之外的真发布失败,继续重试到自愈或超时(不在此武断中止)。
		if out, ok := p.publishLast.Load().(publishOutcome); ok && out.Code == 0 {
			if out.PgcID != "" && out.PgcID != "0" {
				return articleURLPrefix + out.PgcID + "/", nil
			}
			if u := p.extractArticleURL(page, title); u != "" {
				return u, nil
			}
			return "", fmt.Errorf("%w: 发布接口返回 code:0 但响应无 pgc_id、内容管理页也未找到该文章,疑似仅生成预览未真正发布(常见于新号/受限号),请稍后重试或换号", platform.ErrPlatformDown)
		}

		// ⚠ 绝不用 DOM 文案/URL 跳转判**成功**。失败兜底也只看本次点击后新出现的
		// 可见 Toast/Alert/Dialog；内容管理页筛选项、历史文章“审核未通过”等全局文字不参与。
		kind, word := classifyPublishFeedback(p.visiblePublishFeedbackTexts(page), baselineFeedback)
		switch kind {
		case "rate":
			return "", fmt.Errorf("%w: 平台限频(%s)", platform.ErrRateLimit, word)
		case "fail":
			return "", fmt.Errorf("%w: 平台拒绝发布(%s)", platform.ErrContentRejected, word)
		}

		// 无终态时只等待/点击一次确认弹层。绝不回点「预览并发布」:
		// 该按钮可能是面板 toggle,重复点击会清空确认面板并造成页面反复重渲染。
		if !confirmClicked {
			for _, text := range []string{"确认发布", "立即发布", "确定"} {
				clicked, err := p.realClickPublishConfirm(page, text, 500*time.Millisecond, beforeFinalSubmit)
				if err != nil {
					return "", err
				}
				if clicked {
					confirmClicked = true
					break
				}
			}
		}
		p.dismissToasts(page)
		time.Sleep(500 * time.Millisecond)
	}
}

// publishStuckHint 发布超时(无成败文案)时收集页面状态线索,拼进错误信息辅助排障。
// 典型场景:展示封面=单图但封面为空,发布被前端必填校验拦下,页面静默不动。
func (p *Publisher) publishStuckHint(page *rod.Page) string {
	res, err := page.Eval(`() => {
		const bits = [];
		const b = (document.body ? document.body.innerText : '');
		if (b.includes('保存失败')) bits.push('草稿保存失败');
		const stillEditor = [...document.querySelectorAll('button')]
			.some(x => x.offsetParent !== null && (x.textContent || '').trim().startsWith('预览并发布'));
		if (stillEditor) bits.push('页面仍停在编辑器');
		if (b.includes('展示封面')) {
			const norm = (s) => (s || '').replace(/\s+/g, '');
			const noCoverOn = [...document.querySelectorAll('label')].some(l => {
				if (norm(l.textContent) !== '无封面') return false;
				const i = l.querySelector('input[type="radio"]');
				return i ? i.checked : /checked|active|selected/i.test(String(l.className));
			});
			const re = /image-tt-private|toutiaoimg\.com|byteimg\.com|tos-cn-i-|p\d+-sign|^blob:/;
			const hasThumb = [...document.querySelectorAll('[class*="cover"] img,[class*="Cover"] img')]
				.some(im => im.offsetParent !== null && re.test(im.src || ''));
			if (!noCoverOn && !hasThumb) bits.push('封面未设置,疑被必填校验拦下');
		}
		// 现场快照:可见按钮文案 + 可见弹窗首 60 字,改版后远程定位卡点全靠这两条。
		const btns = [...document.querySelectorAll('button')]
			.filter(x => x.offsetParent !== null && !x.disabled)
			.map(x => (x.textContent || '').replace(/\s+/g, '').slice(0, 12)).filter(Boolean).slice(0, 8);
		if (btns.length) bits.push('可见按钮[' + btns.join('|') + ']');
		const modal = [...document.querySelectorAll('[role="dialog"],.byte-modal,.byte-dialog,[class*="Modal"]')]
			.find(m => m.offsetParent !== null);
		if (modal) bits.push('弹窗[' + (modal.innerText || '').replace(/\s+/g, ' ').trim().slice(0, 60) + ']');
		return bits.join(';');
	}`)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// extractArticleURL 发布成功后到内容管理页按标题定位文章 id,拼成公开链接
// https://www.toutiao.com/item/<id>/。
//
// 命门(真站实测 2026-06-07):**审核中文章在列表里没有公开 `toutiao.com/item` 链接**
// (审核通过才有),但其 pgc_id 藏在列表行 `div.article-card` 的预览链接
// `/profile_v4/graphic/preview?pgc_id=<id>` 里。取 pgc_id 拼公开链接即可(pgc_id 永久,
// 审核通过后该链接生效)。优先级:①已通过的公开 item 链接 → ②标题前缀匹配的列表行
// 只从标题匹配的列表行提取公开 item/preview pgc_id。绝不退化到页面第一篇，
// 否则 code:0 回执不带 id 时可能把历史文章误记成本次发布结果。
func (p *Publisher) extractArticleURL(page *rod.Page, title string) string {
	head := firstNRunes(truncateToutiaoTitle(title), 12)
	if err := page.Navigate(p.ArticlesURL); err != nil {
		return ""
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	js := `(head) => {
		const cards = [...document.querySelectorAll('[class*=article-card],[class*=content-item],[class*=list-item],[class*=feed-card],[class*=card]')];
		for (const card of cards) {
			if (!head || !(card.innerText || '').includes(head)) continue;
			for (const a of card.querySelectorAll('a[href]')) {
				const href = a.href || '';
				const item = href.match(/toutiao\.com\/item\/(\d+)/);
				if (item) return item[1];
				const preview = href.match(/[?&]pgc_id=(\d+)/);
				if (preview) return preview[1];
			}
		}
		return '';
	}`
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js, head); err == nil && res != nil {
			if id := res.Value.Str(); id != "" {
				return articleURLPrefix + id + "/"
			}
		}
		time.Sleep(1500 * time.Millisecond)
	}
	return ""
}

// ── 风控分类 / 清场 / 草稿 ────────────────────────────────────────────────────

// classifyPage 读当前 url + body,分类登录态/验证码/封号/未开通创作者。
// 返回 (信号串, 致命错误);致命错误只对 登录失效/验证码/封号 三类强信号置位,
// no_creator 是弱信号(可能只是 banner)只回信号串不报错,交由后续真流程判定。
func (p *Publisher) classifyPage(page *rod.Page) (string, error) {
	res, err := page.Eval(`() => {
		const u = (location.href || '').toLowerCase();
		const body = (document.body ? document.body.innerText : '').slice(0, 8000);
		if (/sso\.toutiao\.com|passport|\/login|auth\/page\/login/.test(u)) return 'login';
		const capUrl = /captcha|verify|challenge|seccode/.test(u);
		const capText = ['环境异常','完成验证','请完成下方验证','拖动滑块','向右滑动完成验证','请输入验证码','安全验证'].some(x => body.includes(x));
		const capDom = !!document.querySelector("[class*='captcha'],[class*='Captcha'],[id*='captcha'],iframe[src*='captcha'],.secsdk-captcha");
		if (capUrl || capText || capDom) return 'captcha';
		const ban = ['账号已被封禁','账号被冻结','账号已注销','永久封禁','您的账号存在违规'].find(x => body.includes(x));
		if (ban) return 'ban:' + ban;
		const noCreator = ['申请开通','成为头条号','开通头条号','注册头条号'].find(x => body.includes(x));
		if (noCreator) return 'no_creator:' + noCreator;
		return 'ok';
	}`)
	if err != nil || res == nil {
		return "ok", nil // 读不到就乐观放行,让真流程自己撞错
	}
	s := res.Value.Str()
	switch {
	case s == "login":
		return s, platform.ErrLoginRequired
	case s == "captcha":
		return s, platform.ErrCaptcha
	case strings.HasPrefix(s, "ban:"):
		return s, platform.ErrAccountBanned
	default:
		return s, nil
	}
}

// dismissDraftRecovery 关掉「草稿 [无标题] 继续编辑 | 更多草稿 | X」恢复条(best-effort)。
func (p *Publisher) dismissDraftRecovery(page *rod.Page) {
	_, _ = page.Eval(`() => {
		const tips = [...document.querySelectorAll('div,section')].filter(e => {
			const t = e.textContent || '';
			return (t.includes('继续编辑') || t.includes('[无标题]') || t.includes('更多草稿')) && e.childElementCount <= 8;
		});
		for (const tip of tips) {
			const close = tip.querySelector('[class*="close"],[aria-label*="close"],svg[class*="close"]');
			if (close) { try { close.click(); } catch(e){} }
		}
		return true;
	}`)
}

// dismissToasts 扫一遍 byte-message / toast,关掉「保存失败/网络错误」类提示(best-effort)。
// 头条 auto-save 偶发弹红色「保存失败」toast,会盖住右上区干扰后续点击。
func (p *Publisher) dismissToasts(page *rod.Page) {
	_, _ = page.Eval(`() => {
		const kws = ['保存失败','草稿保存失败','网络错误'];
		document.querySelectorAll('[class*="message"],[class*="Message"],[class*="toast"],[class*="Toast"],[class*="notification"]').forEach(el => {
			const t = (el.innerText || '').slice(0, 50);
			if (kws.some(k => t.includes(k))) { try { el.remove(); } catch(e){} }
		});
		document.querySelectorAll('.byte-message__close,.byte-message-notice-close,.byte-toast__close,[class*="message"] [class*="close"],[class*="Toast"] [class*="close"]').forEach(el => {
			try { el.click(); } catch(e){}
		});
		return true;
	}`)
}

// waitDraftSaved 轮询底部草稿状态等到「已保存」(best-effort,不致命)。
// 命中「保存失败」时清 toast 重试;无草稿状态 UI(假编辑器/旧版)或超时返回最后状态串。
func (p *Publisher) waitDraftSaved(page *rod.Page, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	last := "unknown"
	js := `() => {
		const sels = ['.article-publish-footer','[class*="publishFooter"]','[class*="PublishFooter"]','[class*="draftStatus"]','[class*="DraftStatus"]','body'];
		for (const s of sels) {
			const el = document.querySelector(s);
			if (!el) continue;
			const t = el.innerText || '';
			const m = t.match(/草稿[^\n]{0,8}/);
			if (m) return m[0];
		}
		return '';
	}`
	for time.Now().Before(deadline) {
		txt := ""
		if res, err := page.Eval(js); err == nil && res != nil {
			txt = res.Value.Str()
		}
		switch {
		case strings.Contains(txt, "已保存"):
			return "saved"
		case strings.Contains(txt, "保存失败"):
			last = "failed"
			p.dismissToasts(page)
		case strings.Contains(txt, "保存中"):
			last = "saving"
		}
		time.Sleep(600 * time.Millisecond)
	}
	return last
}

// ── 通用小工具 ────────────────────────────────────────────────────────────────

// clickPrimaryByText 在 timeout 内合成点击首个「文本前缀命中 texts 之一」的可用按钮:
// 先找 byte-btn-primary(主按钮),再退回任意可见按钮。合成 click 走 React 事件委托能收到
// (rod 真点常被字节系浮层命中检测卡超时)。返回命中的按钮文本与是否点到。
func clickPrimaryByText(page *rod.Page, timeout time.Duration, texts ...string) (string, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(texts) => {
			const usable = (b) => b.offsetParent !== null && !b.disabled && !/disabled|loading/i.test(String(b.className));
			const hit = (b) => { const t = (b.textContent || '').trim(); return texts.some(x => t.startsWith(x)) ? t : ''; };
			const btns = [...document.querySelectorAll('button')];
			for (const b of btns) { if (usable(b) && /byte-btn-primary/.test(String(b.className))) { const t = hit(b); if (t) { b.click(); return t; } } }
			for (const b of btns) { if (usable(b)) { const t = hit(b); if (t) { b.click(); return t; } } }
			return '';
		}`, texts)
		if err == nil && res != nil {
			if t := res.Value.Str(); t != "" {
				return t, true
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return "", false
}

// resolveInlineLocal 把正文里的 img URL 映射到本地文件:先精确匹配 InlineImages 的 key,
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

// firstNRunes 取字符串前 n 个 rune(中文按字计)。
func firstNRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}

// checkRequiredCookies 校验头条登录令牌 sessionid/sid_tt/ttwid 是否齐全(生产入口用)。
func checkRequiredCookies(account *platform.Account) error {
	if account == nil {
		return fmt.Errorf("%w: 缺少账号", platform.ErrLoginRequired)
	}
	have := make(map[string]bool, len(account.Cookies.Cookies))
	for _, c := range account.Cookies.Cookies {
		if strings.TrimSpace(c.Value) != "" {
			have[c.Name] = true
		}
	}
	var missing []string
	for _, n := range requiredCookies {
		if !have[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: 缺少头条登录令牌 %v(请在登录态下用 Cookie-Editor 导出 .toutiao.com 全部 cookie)", platform.ErrLoginRequired, missing)
	}
	return nil
}
