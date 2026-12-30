// Package sohu 搜狐号自媒体浏览器发文适配器(每平台专用 Go publisher,仿旧
// Python worker/geo_worker/publishers/sohu.py + 百家号样板)。
//
// 编辑器形态(2026-05 旧 Python 实测 + 2026-09 改版校准):
//   - 进编辑器:mp.sohu.com 是 v4 SPA;旧 addarticle 直达地址现会落到已登录的
//     “我的内容”页,必须在当前页点击黄色「发布内容」。站点根地址现为公开信息流,
//     不能用作后台兜底。
//   - 标题:普通受控 input `input[placeholder*="请输入标题"]`(5-72 字硬限);
//     用原生 value setter + dispatch input 注入(绕开 React/Vue 受控组件吃键)。
//   - 正文:**Quill** 富文本(`.ql-editor[contenteditable=true]`)。整块灌入优先
//     `Quill.find(el).clipboard.dangerouslyPasteHTML(0, html)`,退路 innerHTML +
//     dispatch input(与旧 sohu.py 一致)。
//   - 正文插图:旧 sohu.py 直接剥图(没做上传),无蓝本。这里参考百家号合成
//     ClipboardEvent('paste') 喂图片文件给 Quill image handler、读回搜狐图床 CDN
//     URL 原位替换。⚠ 该上传机制待真站 explore 校准(见 explore_test.go;若搜狐
//     Quill 不接 paste 上传,切 toolbar `.ql-image` file input 方案)。
//   - 封面:搜狐封面**非强制**(无封面会自动取正文首图),旧 sohu.py 未做;这里
//     best-effort 上传,找不到封面控件只 log 跳过、绝不阻断。控件 selector 待 explore。
//   - 发布按钮:是 `<li>` 不是 `<button>` —— `li[report-attr*="content-button-commit"]`
//     (用 :not 排除「存草稿」的 commitdraft);二次确认走 element-ui `.el-dialog`。
//
// 风控:captcha 三重信号 / 未实名(点发布内容跳 addmoment 或弹「未实名」,搜狐未实名
// 仅能发动态)/ 封号 / passport 重定向,分别归类 platform.ErrXxx。
package sohu

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// Code 平台内部唯一标识。
const Code = "sohu"

// subAccountExtraKey 企业号「目标子账号名」在凭证里的存放键。存于 CookieBundle.Extra(随 cookie
// 一起 AES 加密入库、完整 round-trip 到 publisher),**天然不可被用户在后台编辑**(不像明文
// extra_config)。捕获 cookie 时由登录流程自动从 localStorage.currentAccount.name 记录;为空则发文
// 时随机选一个子账号(向后兼容旧 cookie / 个人号)。
const subAccountExtraKey = "sohu_target_account_name"

// 默认线上 URL(测试可通过字段覆盖指向本地假编辑器)。
const (
	// 2026-09 改版后 mp.sohu.com/ 是公开信息流首页,有效创作中心 cookie 也会显示
	// “登录/注册”;探活和发文兜底必须进入已登录的“我的内容”页。
	defaultHomeURL = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
	// 2026-09 改版后该旧直达地址会落到“我的内容”页,需再点黄色“发布内容”。
	defaultEditorURL = "https://mp.sohu.com/mpfe/v4/contentManagement/news/addarticle?contentStatus=1"
	defaultManageURL = "https://mp.sohu.com/mpfe/v4/contentManagement/first/page"
)

// 关键 selector(旧 sohu.py 2026-05 实测)。
const (
	titleSelector      = `input[placeholder*="请输入标题"]`
	quillSelector      = `.ql-editor[contenteditable="true"]`
	publishBtnSelector = `li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])`
)

// 标题长度硬限(搜狐:5-72 字)。
const (
	titleMinLen = 5
	titleMaxLen = 72
)

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher 搜狐号适配器。
type Publisher struct {
	deps platform.Deps

	// EditorURL/HomeURL/ManageURL 默认线上,测试覆盖成本地假编辑器服务地址。
	EditorURL string
	HomeURL   string
	ManageURL string

	// accountRand 返回 [0,1) 随机数,用于企业号「选择账号登录」页随机挑一个子账号。
	// 默认 math/rand(Go 1.20+ 全局源自动播种);测试可覆盖成定值以断言挑中的子账号。
	accountRand func() float64
}

// New 构造一个搜狐号 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:        deps,
		EditorURL:   defaultEditorURL,
		HomeURL:     defaultHomeURL,
		ManageURL:   defaultManageURL,
		accountRand: rand.Float64,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "搜狐号" }

// Login 搜狐号无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: 搜狐号请用 Cookie-Editor 导入 cookie", platform.ErrUnsupported)
}

// CheckHealth 打开后台首页,看是否被踢到 passport / 命中封号文案来判定登录态。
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
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "passport.sohu.com") {
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 passport,cookie 已失效", QuotaLeft: -1}, nil
	}
	if has, _, _ := page.HasR("*", banTextPattern); has {
		return platform.HealthReport{OK: false, Status: "banned", Note: "页面命中封号/冻结文案", QuotaLeft: -1}, nil
	}
	return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: 搜狐号 stats 未实现", platform.ErrUnsupported)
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

	// 标题长度本地预校验(搜狐 5-72 字硬限,超范围真站会拒)。
	if n := utf8.RuneCountInString(strings.TrimSpace(article.Title)); n < titleMinLen || n > titleMaxLen {
		return platform.PublishResult{}, fmt.Errorf("%w: 标题长度 %d 不在搜狐要求的 [%d,%d] 字", platform.ErrContentRejected, n, titleMinLen, titleMaxLen)
	}

	// 1) 注入登录态(发文前还原 cookie)。
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 注入 cookie: %v", platform.ErrLoginRequired, err)
	}

	// 2) 进编辑器(v4 SPA 两段式:直达→回弹则走首页点「发布内容」),含风控自检。
	//    企业号会先弹「选择账号登录」:有绑定目标子账号则定向选,否则随机选(见 selectMatrixAccount)。
	target := targetSubAccount(account)
	step("打开编辑器")
	if err := p.openEditor(page, target); err != nil {
		return platform.PublishResult{}, err
	}

	// 3) 标题。
	step("填标题")
	if err := p.fillTitle(page, article.Title); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 正文 + 内嵌图(Quill)。
	step("填正文与插图")
	if err := p.fillBody(page, article); err != nil {
		return platform.PublishResult{}, err
	}

	// 4b) 摘要(选填,best-effort;搜狐有独立摘要框 textarea.abstract-main-textarea)。
	step("填摘要")
	p.fillSummary(page, article.Summary)

	// 5) 封面(best-effort,非强制;失败只 log 不阻断)。
	step("上传封面")
	p.uploadCover(page, article.CoverLocalPath, step)

	// 6) 创作声明(搜狐现为必选):勾选 AI 声明时选「含有AI生成内容」,否则默认选
	// 「无需声明」。必须确认选中后才能继续,避免页面改版时仍点发布并得到含糊的必填错误。
	step("填写创作声明")
	declaration, err := p.selectCreationDeclaration(page, opts.DeclareAIGenerated)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("创作声明:" + declaration)

	// 7) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
	if opts.DryRun {
		if _, err := browserkit.WaitVisibleBy(page, "css", publishBtnSelector, "", 15*time.Second); err != nil {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到发布按钮: %v", platform.ErrPlatformDown, err)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if opts.BeforeFinalSubmit == nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 缺少最终提交检查点回调", platform.ErrPlatformDown)
	}
	if err := opts.BeforeFinalSubmit("提交搜狐最终发布", "final_submit_started"); err != nil {
		return platform.PublishResult{}, err
	}
	url, err := p.clickPublishAndExtract(page, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("完成")
	return platform.PublishResult{URL: url, PublishedAt: time.Now()}, nil
}

// selectCreationDeclaration 选择搜狐发布页必填的「创作声明」。平台把声明做成自定义
// radio,所以按可见文案定位到「创作声明」区域,点击 label/role=radio/原生 input 后再严格
// 回读选中态。declareAI=false 也必须主动选「无需声明」,不能沿用其它平台的 false=no-op。
func (p *Publisher) selectCreationDeclaration(page *rod.Page, declareAI bool) (string, error) {
	target := "无需声明"
	if declareAI {
		target = "含有AI生成内容"
	}

	const selectJS = `(target) => {
		const norm = (v) => String(v || '').replace(/\s+/g, '');
		const visible = (el) => !!el && el.offsetParent !== null;
		const all = [...document.querySelectorAll('section,div,li,label,span,p,h1,h2,h3,h4,h5,h6')];
		const heading = all.find((el) => visible(el) && norm(el.innerText || el.textContent) === '创作声明');
		if (!heading) return 'missing-section';
		let scope = heading;
		for (let i = 0; i < 10 && scope; i++, scope = scope.parentElement) {
			const text = norm(scope.innerText || scope.textContent);
			if (text.includes('无需声明') && text.includes('含有AI生成内容')) break;
		}
		if (!scope) return 'missing-section';
		const candidates = [...scope.querySelectorAll('label,span,div,li,p')]
			.filter((el) => visible(el) && norm(el.innerText || el.textContent) === target)
			.sort((a, b) => a.children.length - b.children.length);
		const textEl = candidates[0];
		if (!textEl) return 'missing-option';
		let clickable = textEl.closest('label,[role="radio"]');
		if (!clickable || !scope.contains(clickable)) {
			clickable = textEl;
			for (let i = 0; i < 4 && clickable && clickable !== scope; i++, clickable = clickable.parentElement) {
				if (clickable.querySelector && clickable.querySelector('input[type="radio"],[role="radio"],[class*="radio"]')) break;
			}
		}
		const host = clickable && scope.contains(clickable) ? clickable : textEl;
		const input = host.matches && host.matches('input[type="radio"]')
			? host : host.querySelector && host.querySelector('input[type="radio"]');
		if (input && input.checked) return 'selected';
		try { (input || host).click(); } catch (_) { return 'click-failed'; }
		return 'clicked';
	}`
	res, err := page.Eval(selectJS, target)
	if err != nil {
		return "", fmt.Errorf("%w: 选择搜狐创作声明 %q: %v", platform.ErrPlatformDown, target, err)
	}
	status := ""
	if res != nil {
		status = res.Value.Str()
	}
	if status != "clicked" && status != "selected" {
		return "", fmt.Errorf("%w: 搜狐创作声明 %q 不可用(%s),页面结构可能已变化", platform.ErrPlatformDown, target, status)
	}

	const verifyJS = `(target) => {
		const norm = (v) => String(v || '').replace(/\s+/g, '');
		const visible = (el) => !!el && el.offsetParent !== null;
		const all = [...document.querySelectorAll('section,div,li,label,span,p,h1,h2,h3,h4,h5,h6')];
		const heading = all.find((el) => visible(el) && norm(el.innerText || el.textContent) === '创作声明');
		if (!heading) return false;
		let scope = heading;
		for (let i = 0; i < 10 && scope; i++, scope = scope.parentElement) {
			const text = norm(scope.innerText || scope.textContent);
			if (text.includes('无需声明') && text.includes('含有AI生成内容')) break;
		}
		if (!scope) return false;
		const textEl = [...scope.querySelectorAll('label,span,div,li,p')]
			.filter((el) => visible(el) && norm(el.innerText || el.textContent) === target)
			.sort((a, b) => a.children.length - b.children.length)[0];
		if (!textEl) return false;
		for (let el = textEl, i = 0; el && scope.contains(el) && i < 6; el = el.parentElement, i++) {
			const input = el.matches && el.matches('input[type="radio"]') ? el : el.querySelector && el.querySelector('input[type="radio"]');
			if (input && input.checked) return true;
			if (el.getAttribute && el.getAttribute('aria-checked') === 'true') return true;
			if (/(^|\s)(is-checked|checked|selected|active)(\s|$)/i.test(String(el.className || ''))) return true;
		}
		return false;
	}`
	for i := 0; i < 12; i++ {
		verified, evalErr := page.Eval(verifyJS, target)
		if evalErr == nil && verified != nil && verified.Value.Bool() {
			return target, nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "", fmt.Errorf("%w: 搜狐创作声明 %q 点击后未进入选中状态,已停止发布", platform.ErrPlatformDown, target)
}

// openEditor 进搜狐 v4 编辑器。2026-09 改版后旧 addarticle 直达地址会落到已登录的
// “我的内容”页:① 先试直达,标题框出现即就绪;② 在当前落地页点新版“发布内容”;
// ③ 当前页无入口/点击无效才重新打开创作中心首页再点。每段都做风控自检。
func (p *Publisher) openEditor(page *rod.Page, target string) error {
	// ① 试直达。
	if err := page.Navigate(p.EditorURL); err != nil {
		return fmt.Errorf("%w: 打开编辑器: %v", platform.ErrPlatformDown, err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if err := p.handleAccountGate(page, target); err != nil { // 关浮层 + 企业号「选择账号登录」定向/随机选子账号
		return err
	}
	if err := p.guardRiskControl(page); err != nil {
		return err
	}
	if _, err := browserkit.WaitVisibleBy(page, "css", titleSelector, "", 8*time.Second); err == nil {
		time.Sleep(800 * time.Millisecond) // 等 SPA 的 addmoment 重定向/未实名弹窗稳定再确认
		return p.guardRiskControl(page)    // 确认进的是文章 addarticle,不是未实名被踢到的 addmoment
	}

	// ② 改版后的正常路径:保留当前已登录“我的内容”页,直接点击黄色“发布内容”。
	p.dismissOverlays(page)
	if p.clickPublishEntry(page) {
		if err := p.handleAccountGate(page, target); err != nil {
			return err
		}
		if _, err := browserkit.WaitVisibleBy(page, "css", titleSelector, "", 20*time.Second); err == nil {
			time.Sleep(800 * time.Millisecond)
			return p.guardRiskControl(page)
		}
		if err := p.guardRiskControl(page); err != nil {
			return err
		}
	}

	// ③ 当前落地页没有入口/点击未进入编辑器:从创作中心首页再试一次。
	if err := page.Navigate(p.HomeURL); err != nil {
		return fmt.Errorf("%w: 打开后台首页: %v", platform.ErrPlatformDown, err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if err := p.handleAccountGate(page, target); err != nil { // 企业号 cookie 落首页也会先弹「选择账号登录」
		return err
	}
	if err := p.guardRiskControl(page); err != nil {
		return err
	}
	p.clickPublishEntry(page)
	if _, err := browserkit.WaitVisibleBy(page, "css", titleSelector, "", 20*time.Second); err != nil {
		// 点「发布内容」后可能又弹「选择账号登录」(企业号矩阵号):再处理一次后重试等标题框。
		if gerr := p.handleAccountGate(page, target); gerr != nil {
			return gerr
		}
		if _, err2 := browserkit.WaitVisibleBy(page, "css", titleSelector, "", 20*time.Second); err2 == nil {
			time.Sleep(800 * time.Millisecond)
			return p.guardRiskControl(page)
		}
		// 未实名时点「发布内容」会跳 addmoment(仅能发动态)→ guardRiskControl 归类。
		if rcErr := p.guardRiskControl(page); rcErr != nil {
			return rcErr
		}
		return fmt.Errorf("%w: 编辑器标题框未出现(可能未实名/改版): %v", platform.ErrPlatformDown, err)
	}
	time.Sleep(800 * time.Millisecond)
	return p.guardRiskControl(page) // 点「发布内容」后确认进的是文章 addarticle 而非 addmoment(未实名)
}

// targetSubAccount 取本次发文要定向进入的企业号子账号名:
//
//	① 优先 Cookies.Extra[subAccountExtraKey](显式绑定,如引导捕获工具写入);
//	② 回落解析 Cookies.LocalStorage["currentAccount"].name —— 交互式登录(selfmedia/collectBundle)
//	   已**通用抓取 localStorage** 并随 bundle 加密入库、完整 round-trip 到这里。运维登录时选好子账号
//	   进后台再点「我已完成登录」,这里就拿到了绑定的子账号名,**无需额外录入、且在加密 blob 里
//	   不可被用户编辑**(满足"目标子账号名不让用户改")。
//	③ 都没有(个人号 / 未选子账号的旧 cookie)→ 空 → selectMatrixAccount 随机选,向后兼容。
func targetSubAccount(account *platform.Account) string {
	if account == nil {
		return ""
	}
	if account.Cookies.Extra != nil {
		if v := strings.TrimSpace(account.Cookies.Extra[subAccountExtraKey]); v != "" {
			return v
		}
	}
	if account.Cookies.LocalStorage != nil {
		if raw := strings.TrimSpace(account.Cookies.LocalStorage["currentAccount"]); raw != "" {
			var ca struct {
				Name     string `json:"name"`
				NickName string `json:"nickName"`
			}
			if json.Unmarshal([]byte(raw), &ca) == nil {
				if n := strings.TrimSpace(ca.Name); n != "" {
					return n
				}
				if n := strings.TrimSpace(ca.NickName); n != "" {
					return n
				}
			}
		}
	}
	return ""
}

// handleAccountGate 在导航落地后做两件事:① 关新手浮层;② 企业号「选择账号登录」页随机选
// 一个子账号(企业主账号 cookie 照常复用,选中后页面会跳转到该子账号后台/编辑器,等加载稳定
// 再继续)。返回错误仅当选择页存在却选不动子账号(selector 漂移)。
func (p *Publisher) handleAccountGate(page *rod.Page, target string) error {
	p.dismissOverlays(page)
	selected, err := p.selectMatrixAccount(page, target)
	if err != nil {
		return err
	}
	if selected {
		_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
		p.dismissOverlays(page)
	}
	return nil
}

// selectMatrixAccount 处理企业号「选择账号登录」页(见用户反馈截图):企业主账号 cookie 登录
// 后,若该主体下管理多个媒体号(矩阵号/子账号),搜狐会先弹「选择账号登录」让你选一个子账号
// 身份再进后台/编辑器。本函数检测到该页就**随机**点一个子账号卡片进入(满足"企业号 cookie 照
// 常保存、发文时随机用一个子账号"的需求);非该页返回 (false, nil);该页存在却找不到任何子账号
// 卡片(selector 漂移)→ 返回 ErrPlatformDown 并提示跑 SOHU_PROBE_ACCOUNT 校准。
//
// 命门:① 必须在 guardRiskControl 之前调用 —— 选择页虽在 mp.sohu.com(非 passport),但下面
// 的子账号卡片选不到就该明确报错而非被后续误判;② 检测/选择/点击都在一段原子 JS 里完成(随机
// 索引由 Go 传入),避免两次 eval 之间卡片重排导致点错。
func (p *Publisher) selectMatrixAccount(page *rod.Page, target string) (bool, error) {
	r := 0.0
	if p.accountRand != nil {
		r = p.accountRand()
	}
	var out struct {
		Screen  bool     `json:"screen"`
		Cards   int      `json:"cards"`
		Idx     int      `json:"idx"`
		Name    string   `json:"name"`
		Names   []string `json:"names"`
		Matched bool     `json:"matched"`
	}
	sawScreen, sawCards := false, false
	var lastNames []string
	start := time.Now()
	deadline := start.Add(8 * time.Second)
	for time.Now().Before(deadline) {
		// 标题框已出现 = 已在编辑器,肯定不是选择页,早退。
		if has, _, _ := page.Has(titleSelector); has {
			return false, nil
		}
		res, err := page.Eval(matrixSelectJS, r, target)
		if err != nil {
			return false, fmt.Errorf("%w: 选择子账号 eval 失败: %v", platform.ErrPlatformDown, err)
		}
		out.Screen, out.Cards, out.Name, out.Names, out.Matched = false, 0, "", nil, false
		if res != nil {
			_ = json.Unmarshal([]byte(res.Value.Str()), &out)
		}
		if out.Screen {
			sawScreen = true
			if out.Cards > 0 {
				sawCards = true
			}
			if len(out.Names) > 0 {
				lastNames = out.Names
			}
			// 有目标:仅在 JS 命中目标子账号(已点其「进入」)才算选中;未命中则继续轮询(卡片可能
			//   还在渲染),绝不退而点错号。无目标:JS 已随机点一张,cards>0 即选中。
			if out.Cards > 0 && (target == "" || out.Matched) {
				p.waitAccountScreenCleared(page)
				return true, nil
			}
		} else if !sawScreen && time.Since(start) > 2500*time.Millisecond {
			// 明确不是选择页(2.5s 宽限内 SPA 也没跳 accountSelect)→ 个人号/已选子账号/回弹首页,
			// 别空等满 8s(否则每次非企业号发文白搭 ~8s×两段)。
			return false, nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	if sawScreen {
		switch {
		case !sawCards:
			// 在选择页但一张子账号卡都没枚举出来 = 选择器/平台结构漂移(不是 cookie 绑错号)。
			return false, fmt.Errorf("%w: 企业号「选择账号登录」页未识别到子账号卡片(请跑 SOHU_PROBE_ACCOUNT 校准 selector)", platform.ErrPlatformDown)
		case strings.TrimSpace(target) != "":
			// 卡片在、但没有绑定的目标子账号 = cookie 捕获于错误/失效子账号(凭证问题,需重导,
			// 与 passport 失效/短信墙同归 ErrLoginRequired 让派发层翻账号健康+提示重导)。
			return false, fmt.Errorf("%w: 企业号选择页未匹配到绑定的目标子账号「%s」(实际子账号:%v)——请用该子账号重新捕获 cookie",
				platform.ErrLoginRequired, target, lastNames)
		default:
			return false, fmt.Errorf("%w: 企业号「选择账号登录」页未识别到子账号卡片(请跑 SOHU_PROBE_ACCOUNT 校准 selector)", platform.ErrPlatformDown)
		}
	}
	return false, nil
}

// waitAccountScreenCleared 点中子账号后等「选择账号登录」页消失(标题框出现 = 已进编辑器,
// 或选择页文案已不在 = 跳到了首页/中间页)。best-effort,超时即返回交上层继续。
func (p *Publisher) waitAccountScreenCleared(page *rod.Page) {
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if has, _, _ := page.Has(titleSelector); has {
			return
		}
		url := ""
		if info, _ := page.Info(); info != nil {
			url = info.URL
		}
		// 离开 accountSelect 页(URL 不再含 token 且选择页文案没了)= 已选中并跳转。
		if !strings.Contains(url, accountSelectURLToken) {
			if has, _, _ := page.HasR("*", accountSelectHeadingPattern); !has {
				return
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// guardRiskControl 风控自检:passport 重定向 / 未实名 / captcha / 封号,命中即归类返回。
// 未命中返回 nil。可在导航后、发布后多次调用。
func (p *Publisher) guardRiskControl(page *rod.Page) error {
	url := ""
	if info, _ := page.Info(); info != nil {
		url = info.URL
	}
	if strings.Contains(url, "passport.sohu.com") {
		return fmt.Errorf("%w: 被重定向到 passport,cookie 已失效", platform.ErrLoginRequired)
	}
	// 未实名:点「发布内容」跳到 addmoment(动态),搜狐未实名仅能发动态,文章发不了。
	if strings.Contains(url, "addmoment") {
		return fmt.Errorf("%w: 账号未实名认证,搜狐仅允许发动态", platform.ErrAccountBanned)
	}
	// 短信验证墙:企业号在新会话里选子账号会触发(机器过不了)。明确提示换「已登录子账号」cookie,
	// 而非莫名超时/误报 captcha。须在通用 captcha(safecheck/verify)判定之前给出专属可操作报错。
	if has, _, _ := page.HasR("*", smsVerifyTextPattern); has {
		return fmt.Errorf("%w: 触发短信验证(企业号选子账号需短信,机器无法自动完成)——请用「已登录子账号」的 cookie 重新导入(人工登录→选子账号→过短信→进后台后再导出)", platform.ErrLoginRequired)
	}
	lowerURL := strings.ToLower(url)
	for _, h := range []string{"captcha", "verify", "safecheck"} {
		if strings.Contains(lowerURL, h) {
			return fmt.Errorf("%w: 触发安全验证(url:%s)", platform.ErrCaptcha, h)
		}
	}
	if has, _, _ := page.HasR("*", captchaTextPattern); has {
		return fmt.Errorf("%w: 触发安全验证(滑块/图形码)", platform.ErrCaptcha)
	}
	if has, _, _ := page.Has(captchaDOMSelector); has {
		return fmt.Errorf("%w: 触发安全验证(captcha DOM)", platform.ErrCaptcha)
	}
	if has, _, _ := page.HasR("*", banTextPattern); has {
		return fmt.Errorf("%w: 账号被封禁/冻结", platform.ErrAccountBanned)
	}
	if has, _, _ := page.HasR("*", unverifiedTextPattern); has {
		return fmt.Errorf("%w: 账号未实名认证,搜狐仅允许发动态", platform.ErrAccountBanned)
	}
	return nil
}

// guardAfterPublish 发布阶段的轻量风控自检:只看 URL(passport/captcha)+ captcha DOM,
// **不扫页面文案**——此时正文已灌入编辑器,扫 ban/未实名文案会被正文内容误伤。
func (p *Publisher) guardAfterPublish(page *rod.Page) error {
	url := ""
	if info, _ := page.Info(); info != nil {
		url = info.URL
	}
	if strings.Contains(url, "passport.sohu.com") {
		return fmt.Errorf("%w: 发布时被踢到 passport,cookie 已失效", platform.ErrLoginRequired)
	}
	lowerURL := strings.ToLower(url)
	for _, h := range []string{"captcha", "verify", "safecheck"} {
		if strings.Contains(lowerURL, h) {
			return fmt.Errorf("%w: 发布时触发安全验证(url:%s)", platform.ErrCaptcha, h)
		}
	}
	if has, _, _ := page.Has(captchaDOMSelector); has {
		return fmt.Errorf("%w: 发布时触发安全验证(captcha DOM)", platform.ErrCaptcha)
	}
	return nil
}

// fillTitle 把标题注入受控 input。用原生 value setter + dispatch input/change,
// 绕开 React/Vue 受控组件吞键(等价旧 sohu.py 的 fill(”)+press_sequentially)。
func (p *Publisher) fillTitle(page *rod.Page, title string) error {
	if _, err := browserkit.WaitVisibleBy(page, "css", titleSelector, "", 20*time.Second); err != nil {
		return fmt.Errorf("%w: 标题框未出现: %v", platform.ErrPlatformDown, err)
	}
	js := `(sel, val) => {
		const el = document.querySelector(sel);
		if (!el) return '';
		el.focus();
		const set = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value').set;
		set.call(el, val);
		el.dispatchEvent(new Event('input', { bubbles: true }));
		el.dispatchEvent(new Event('change', { bubbles: true }));
		return el.value || '';
	}`
	res, err := page.Eval(js, titleSelector, title)
	if err != nil {
		return fmt.Errorf("%w: 注入标题: %v", platform.ErrUnknown, err)
	}
	if res == nil || strings.TrimSpace(res.Value.Str()) == "" {
		return fmt.Errorf("%w: 标题填入后为空(selector 漂移?)", platform.ErrUnknown)
	}
	return nil
}

// fillBody 把文章正文灌进 Quill(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头的一级标题;用 goldmark(与系统媒体广场同款)把
//	   markdown 渲染成干净 HTML(<h2>/<p>/<strong>/<ul>/<img> …);
//	② 正文里每张内嵌图先上传到搜狐图床(paste→CDN URL),按**原位置**替换 src;
//	   无本地文件或上传失败的整个 <img> 删掉(不留外链、不留语法);
//	③ Quill dangerouslyPasteHTML(0, html) 整块灌入(退路 innerHTML)。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) error {
	if _, err := browserkit.WaitVisibleBy(page, "css", quillSelector, "", 20*time.Second); err != nil {
		return fmt.Errorf("%w: Quill 编辑器未就绪: %v", platform.ErrPlatformDown, err)
	}
	md := browserkit.StripLeadingTitle(article.Content)
	html := browserkit.RenderMarkdownToHTML(md)
	if strings.TrimSpace(html) == "" {
		html = "<p></p>"
	}
	html = demoteHeadingsToBold(html) // 搜狐 Quill paste 丢 <h2>,标题降级为加粗段落保住
	html = p.uploadAndRewriteImages(page, html, article.InlineImages)
	return p.setQuillBody(page, html)
}

var (
	htmlImgTagRE = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	imgSrcRE     = regexp.MustCompile(`(?i)\bsrc\s*=\s*"([^"]*)"`)
	headingRE    = regexp.MustCompile(`(?is)<h[1-6]\b[^>]*>(.*?)</h[1-6]>`)
)

// demoteHeadingsToBold 把 <h1>~<h6> 降级成加粗段落 <p><strong>…</strong></p>。搜狐 Quill
// 的 clipboard 解析 paste(text/html) 时不保留 header 格式(标题会被丢弃),降级后标题文字
// 与加粗视觉层级都保住(Quill 一定保留 strong)。
func demoteHeadingsToBold(html string) string {
	return headingRE.ReplaceAllString(html, `<p><strong>$1</strong></p>`)
}

// uploadAndRewriteImages 把 HTML 里每个 <img> 上传到搜狐图床、原位换成 CDN <img>;
// 无本地文件或上传失败的 <img> 整段删除(绝不把外链/相对路径/markdown 语法留在正文)。
func (p *Publisher) uploadAndRewriteImages(page *rod.Page, html string, inline map[string]string) string {
	return htmlImgTagRE.ReplaceAllStringFunc(html, func(tag string) string {
		m := imgSrcRE.FindStringSubmatch(tag)
		if len(m) < 2 || m[1] == "" {
			return ""
		}
		local := resolveInlineLocal(m[1], inline)
		if local == "" {
			return ""
		}
		cdnURL, err := p.uploadInlineImage(page, local)
		if err != nil || cdnURL == "" {
			return ""
		}
		return `<img src="` + escapeHTML(cdnURL) + `" />`
	})
}

// setQuillBody 整块灌入结构化 HTML。优先 Quill 官方 API
// clipboard.dangerouslyPasteHTML(0, html)(走 Quill 的 input pipeline、同步进 model);
// 退路直接 innerHTML + 去 ql-blank + dispatch input(与旧 sohu.py 一致)。
func (p *Publisher) setQuillBody(page *rod.Page, html string) error {
	js := `(sel, html) => {
		const el = document.querySelector(sel);
		if (!el) return 'no-editor';
		el.focus();
		// ① Quill 官方 API(实例可达时,model 直接同步)。
		const q = (window.Quill && window.Quill.find && window.Quill.find(el)) || el.__quill || null;
		if (q && q.clipboard && q.clipboard.dangerouslyPasteHTML) {
			try { if (q.setContents) q.setContents([]); q.clipboard.dangerouslyPasteHTML(0, html); return 'quill'; } catch (e) {}
		}
		// ② 合成 paste(text/html):让 Quill clipboard 模块把 HTML 解析进 Delta model
		//    (真站 window.Quill 不暴露走这条 —— 纯 innerHTML 改 DOM 不更新 model,真发会丢
		//    正文;与知乎/头条同款)。先清空再 paste。
		try { document.execCommand('selectAll', false, null); document.execCommand('delete', false, null); } catch (e) {}
		try {
			const dt = new DataTransfer();
			dt.setData('text/html', html);
			const evt = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true });
			Object.defineProperty(evt, 'clipboardData', { value: dt });
			el.dispatchEvent(evt);
		} catch (e) {}
		return 'paste-html';
	}`
	res, err := page.Eval(js, quillSelector, html)
	if err != nil {
		return fmt.Errorf("%w: 灌正文 HTML: %v", platform.ErrUnknown, err)
	}
	if res != nil && res.Value.Str() == "no-editor" {
		return fmt.Errorf("%w: 找不到 Quill 编辑器", platform.ErrPlatformDown)
	}
	time.Sleep(800 * time.Millisecond) // 等 Quill clipboard 异步把 paste 解析进 model
	// ③ DOM 仍空(paste 未被接受)→ innerHTML 兜底(至少 DOM 对;Quill MutationObserver 多半拾取)。
	if r, e := page.Eval(`(sel) => { const el = document.querySelector(sel); return el ? el.querySelectorAll('h1,h2,h3,p,img,li').length : 0; }`, quillSelector); e == nil && r != nil && r.Value.Int() < 1 {
		_, _ = page.Eval(`(sel, html) => {
			const el = document.querySelector(sel);
			if (!el) return;
			el.innerHTML = html;
			el.classList.remove('ql-blank');
			el.dispatchEvent(new Event('input', { bubbles: true }));
		}`, quillSelector, html)
	}
	return nil
}

// uploadInlineImage 合成 ClipboardEvent('paste') 把本地图喂给搜狐 Quill 的 image
// handler,轮询读回新出现的 http(s) 图床 URL(拒绝 data: base64,那说明没走图床),
// 拿到后把这张临时图删掉(最终正文整块灌)。返回搜狐图床公网 URL。
//
// ⚠ 该机制待真站 explore 校准:若搜狐 Quill 不接 paste 上传(只内联 base64 或无反
// 应),返回错误→该 <img> 在 uploadAndRewriteImages 里被删,改走 toolbar `.ql-image`
// file input 方案(探针见 explore_test.go)。
func (p *Publisher) uploadInlineImage(page *rod.Page, localPath string) (string, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", fmt.Errorf("读图失败: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	mime := mimeFromExt(localPath)
	name := filepath.Base(localPath)

	// 记录 paste 前 .ql-editor 里已有的 img src,派发 paste 让 Quill 上传。
	pasteJS := `(sel, b64, mime, name) => {
		const el = document.querySelector(sel);
		if (!el) return 'no-editor';
		const before = new Set();
		el.querySelectorAll('img').forEach(im => { const s = im.getAttribute('src') || im.src || ''; if (s) before.add(s); });
		window.__geoSohuBeforeImgs = before;
		const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
		const file = new File([arr], name, { type: mime });
		const dt = new DataTransfer();
		dt.items.add(file);
		const evt = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true });
		Object.defineProperty(evt, 'clipboardData', { value: dt }); // 部分 Chromium 不让 ctor 传,强覆盖兜底
		el.focus();
		el.dispatchEvent(evt);
		return 'ok';
	}`
	res, err := page.Eval(pasteJS, quillSelector, b64, mime, name)
	if err != nil {
		return "", fmt.Errorf("派发 paste: %w", err)
	}
	if res != nil && res.Value.Str() == "no-editor" {
		return "", fmt.Errorf("找不到 Quill 编辑器")
	}

	// 轮询找"新出现且是 http(s) CDN 的 img"(data: base64 不算上传成功)。
	readJS := `(sel) => {
		const el = document.querySelector(sel);
		if (!el) return '';
		const before = window.__geoSohuBeforeImgs || new Set();
		for (const im of el.querySelectorAll('img')) {
			const s = im.getAttribute('src') || im.src || '';
			if (!s || before.has(s)) continue;
			// 搜狐图床 src 是 protocol-relative(//res.mp.sohu.com/...);http(s) 也接受;拒 data: base64。
			if (s.startsWith('http') || s.startsWith('//')) return s;
		}
		return '';
	}`
	deadline := time.Now().Add(25 * time.Second)
	var rawSrc string
	for time.Now().Before(deadline) {
		r, e := page.Eval(readJS, quillSelector)
		if e == nil && r != nil {
			if s := r.Value.Str(); s != "" {
				rawSrc = s
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if rawSrc == "" {
		return "", fmt.Errorf("未拿到搜狐图床 URL(paste 上传超时/未走图床)")
	}
	// 删掉这张临时 paste 图(连同只含它的空段;用 DOM 里的原始 src 匹配),避免污染最终整块灌入的正文。
	_, _ = page.Eval(`(sel, url) => {
		const el = document.querySelector(sel);
		if (!el) return;
		el.querySelectorAll('img').forEach(im => {
			const s = im.getAttribute('src') || im.src || '';
			if (s === url) {
				const box = im.closest('p,div');
				im.remove();
				if (box && !(box.textContent || '').trim() && !box.querySelector('img')) box.remove();
			}
		});
	}`, quillSelector, rawSrc)
	// protocol-relative(//res.mp.sohu.com)补成 https: 绝对 URL,便于入库/ExtractImageURLs 识别。
	if strings.HasPrefix(rawSrc, "//") {
		return "https:" + rawSrc, nil
	}
	return rawSrc, nil
}

// fillSummary 填摘要(选填,best-effort)。搜狐摘要是 textarea.abstract-main-textarea
// (placeholder 含「摘要」);用原生 value setter + dispatch input(受控组件)。找不到/为空
// 都静默跳过(摘要非必填)。
func (p *Publisher) fillSummary(page *rod.Page, summary string) {
	if strings.TrimSpace(summary) == "" {
		return
	}
	js := `(val) => {
		const el = document.querySelector('textarea.abstract-main-textarea') || document.querySelector('textarea[placeholder*="摘要"]');
		if (!el) return 'no-summary';
		el.focus();
		const set = Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, 'value').set;
		set.call(el, val);
		el.dispatchEvent(new Event('input', { bubbles: true }));
		el.dispatchEvent(new Event('change', { bubbles: true }));
		return 'ok';
	}`
	_, _ = page.Eval(js, summary)
}

// uploadCover best-effort 上传封面(2026-06-12 真站校准,流程证据见 explore_test 的
// SOHU_PROBE_COVER 探针,端到端在真编辑器验证过 .pic-cover 回填 CDN 图):
//
//	① 封面区入口 = `.cover-button`(report-attr content-button-cover)里的「上传图片」叶子
//	  (.upload-file;**是 DIV 不是 button**,旧版扫 button 列表点「添加封面」类文案恒 miss——
//	  生产「封面控件未找到」的根因);封面已设时入口变 .change-cover「编辑封面」,同样进弹窗。
//	② 弹出 el-dialog(tab:正文图片/本地上传/素材库),内有 input#new-file → SetFiles 直传。
//	③ 传完的图挂在「本地上传」pane(默认 tab 是「正文图片」,DOM 在但不可见)→ 切 tab。
//	④ 点图 tile(.img-wrapper)选中 —— 不选中「确定」恒 disable。
//	⑤ 「确定」是 `p.button`(positive-button=解禁/disable-button=禁用,**不是 button 元素**),
//	  点可见的 positive;⑥ 弹窗自关 + .pic-cover 背景图回填 res.mp.sohu.com = commit 成功。
//
// 搜狐封面非强制(无封面自动取正文首图),任一步失败记 step + 关弹窗,绝不因封面卡死发文。
func (p *Publisher) uploadCover(page *rod.Page, coverPath string, step func(string)) {
	if coverPath == "" {
		return
	}
	// ① 打开封面上传弹窗(「上传图片」/已设封面时「编辑封面」双态入口)。
	res, err := page.Eval(`() => {
		const b = document.querySelector('.cover-button');
		if (!b) return '';
		b.scrollIntoView({block:'center'});
		const leaf = [...b.querySelectorAll('*')].find(e =>
			e.childElementCount === 0 && /上传图片|编辑封面/.test((e.textContent||'').trim()));
		(leaf || b).click();
		return 'opened';
	}`)
	if err != nil || res == nil || res.Value.Str() == "" {
		step("封面入口(.cover-button)未找到,跳过(搜狐会自动取正文首图)")
		return
	}
	// ② 弹窗内 file input(真站 id=new-file;兜底弹窗内任意 image input)。
	in, err := page.Timeout(8 * time.Second).Element(`input#new-file`)
	if err != nil {
		if in, err = page.Timeout(3 * time.Second).Element(`.el-dialog input[type="file"]`); err != nil {
			step("封面弹窗 file input 未出现,跳过")
			p.dismissCoverDialog(page)
			return
		}
	}
	if err := in.SetFiles([]string{coverPath}); err != nil {
		step("封面 SetFiles 失败,跳过:" + err.Error())
		p.dismissCoverDialog(page)
		return
	}
	// ③④ 等图传到搜狐图床 → 切「本地上传」tab → 点 tile 选中。
	deadline := time.Now().Add(30 * time.Second)
	selected := false
	for time.Now().Before(deadline) && !selected {
		r, e := page.Eval(`() => {
			const dlg = [...document.querySelectorAll('.el-dialog')].find(d => d.offsetParent !== null);
			if (!dlg) return 'dialog-gone';
			const cdn = /res\.mp\.sohu\.com|sohucs/;
			const vis = [...dlg.querySelectorAll('img')].find(i => cdn.test(i.src||'') && i.offsetParent !== null);
			if (vis) { (vis.closest('.img-wrapper,li,[class*=item]') || vis).click(); return 'selected'; }
			if (![...dlg.querySelectorAll('img')].some(i => cdn.test(i.src||''))) return 'uploading';
			const tab = [...dlg.querySelectorAll('*')].find(e => e.childElementCount === 0 && (e.textContent||'').trim() === '本地上传');
			if (tab) tab.click();
			return 'tab-switched';
		}`)
		if e == nil && r != nil {
			switch r.Value.Str() {
			case "selected":
				selected = true
			case "dialog-gone":
				step("封面弹窗意外关闭,跳过")
				return
			}
		}
		if !selected {
			time.Sleep(800 * time.Millisecond)
		}
	}
	if !selected {
		step("封面上传超时(图床未回填),跳过")
		p.dismissCoverDialog(page)
		return
	}
	// ⑤ 点可见且解禁的「确定」(p.button.positive-button;未选图时是 disable-button)。
	confirmed := false
	for range 10 {
		r, e := page.Eval(`() => {
			const btn = [...document.querySelectorAll('.el-dialog p.button,.el-dialog button')].find(e =>
				(e.textContent||'').trim() === '确定' && e.offsetParent !== null && /positive/.test(String(e.className)));
			if (!btn) return false;
			btn.click();
			return true;
		}`)
		if e == nil && r != nil && r.Value.Bool() {
			confirmed = true
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !confirmed {
		step("封面「确定」未解禁,跳过")
		p.dismissCoverDialog(page)
		return
	}
	// ⑥ 验证封面区回填(记录结果便于排障;不回填也不阻断,搜狐有自动封面兜底)。
	// 轮询而非固定等待:确定后封面区先「加载中...」再渲染出背景图,8s 内多半回填好。
	filled := false
	rbDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(rbDeadline) {
		if r, e := page.Eval(`() => { const pc = document.querySelector('.pic-cover'); return !!(pc && pc.offsetParent !== null && /sohu/.test(String(pc.style.backgroundImage))); }`); e == nil && r != nil && r.Value.Bool() {
			filled = true
			break
		}
		time.Sleep(800 * time.Millisecond)
	}
	if filled {
		step("封面已上传")
	} else {
		step("封面已提交(回填确认超时,通常仍生效)")
	}
}

// dismissCoverDialog 关闭封面上传弹窗(点可见「取消」或右上角 X;best-effort)。
func (p *Publisher) dismissCoverDialog(page *rod.Page) {
	_, _ = page.Eval(`() => {
		const dlg = [...document.querySelectorAll('.el-dialog')].find(d => d.offsetParent !== null);
		if (!dlg) return true;
		const cancel = [...dlg.querySelectorAll('p.button,button')].find(e => (e.textContent||'').trim() === '取消' && e.offsetParent !== null);
		if (cancel) { cancel.click(); return true; }
		const x = dlg.querySelector('.el-dialog__headerbtn,.el-dialog__close');
		if (x) { x.click(); }
		return true;
	}`)
}

// clickPublishAndExtract 点「发布」li → 处理 el-dialog 二次确认 → 检测成功/被拒 → 抓原文链接。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, beforeFinalSubmit func(string, string) error) (string, error) {
	if _, err := browserkit.WaitVisibleBy(page, "css", publishBtnSelector, "", 15*time.Second); err != nil {
		return "", fmt.Errorf("%w: 发布按钮未出现: %v", platform.ErrPlatformDown, err)
	}
	p.dismissOverlays(page)
	beforeURL := ""
	if info, _ := page.Info(); info != nil {
		beforeURL = info.URL
	}
	// 合成 click(SPA 事件委托能收到;rod 真点易被浮层命中检测卡超时)。
	clickJS := `(sel) => { const b = document.querySelector(sel); if (!b) return false; b.click(); return true; }`
	if res, err := page.Eval(clickJS, publishBtnSelector); err != nil || res == nil || !res.Value.Bool() {
		return "", fmt.Errorf("%w: 点发布失败: %v", platform.ErrUnknown, err)
	}

	// 搜狐点发布后常弹 element-ui 二次确认(确认发布/确定);best-effort 点掉。
	time.Sleep(1500 * time.Millisecond)
	if _, err := p.clickButtonByTexts(page, 6*time.Second, beforeFinalSubmit, "确认发布", "确定发布", "继续发布"); err != nil {
		return "", err
	}

	// 轮询发布结果:成功(URL 跳 list/first/article 或成功 toast)或被拒(频繁/敏感/违规)。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 60*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			return "", fmt.Errorf("%w: 点发布后未检测到成功信号(可能仍在处理)", platform.ErrUnknown)
		default:
		}
		// 限流(操作频繁)→ 退避重试。
		if has, _, _ := page.HasR("*", `操作过于频繁|请稍后再试|发布频繁`); has {
			return "", fmt.Errorf("%w: 操作过于频繁", platform.ErrRateLimit)
		}
		// 内容被拒(敏感/违规/必填缺失)→ 不重试。
		if has, _, _ := page.HasR("*", `内容包含敏感词|存在违规|标题不能为空|正文不能为空|发布失败|审核不通过`); has {
			return "", fmt.Errorf("%w: 发布被拒(敏感词/违规/必填缺失)", platform.ErrContentRejected)
		}
		// 发布阶段风控:被踢 passport / captcha(只看 URL+DOM,不扫正文文案以防误判)。
		if err := p.guardAfterPublish(page); err != nil {
			return "", err
		}
		// 假编辑器成功弹窗兜底(集成测试用)。
		if el, e := page.Timeout(300 * time.Millisecond).Element(".publish-success-modal a.view-article"); e == nil {
			if href, _ := el.Attribute("href"); href != nil && *href != "" {
				return *href, nil
			}
		}
		// 真站成功:URL 跳到内容管理/详情页,或出现成功 toast。
		ok := false
		cur := ""
		if info, _ := page.Info(); info != nil {
			cur = info.URL
		}
		if cur != beforeURL && (strings.Contains(cur, "contentManagement/news/list") ||
			strings.Contains(cur, "contentManagement/first") ||
			strings.Contains(cur, "/article/")) {
			ok = true
		}
		if !ok {
			if has, _, _ := page.HasR("*", `发布成功|提交成功|已发布|发表成功`); has {
				ok = true
			}
		}
		if ok {
			return p.extractArticleURL(page), nil
		}
		time.Sleep(1 * time.Second)
	}
}

// extractArticleURL 发布成功后抓文章公开链接。搜狐文章公开格式为
// https://www.sohu.com/a/<id>_<authorid>。当前页已是详情/公开链接直接用;否则去内容
// 管理页抓最新一篇。抓不到返回内容管理页(发文已成功,链接可稍后补)。
func (p *Publisher) extractArticleURL(page *rod.Page) string {
	// 当前页若已是公开详情链接直接用。
	if info, _ := page.Info(); info != nil {
		if u := info.URL; strings.Contains(u, "www.sohu.com/a/") {
			return u
		}
	}
	if err := page.Navigate(p.ManageURL); err != nil {
		return ""
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	// 命门(同头条 pgc_id):审核中文章在管理列表里**没有公开 sohu.com/a/ 链接**(那种只属于
	// 顶部公告区,直接扫 a[href*=sohu.com/a] 会抓串到搜狐官方公告);只有预览链接
	// articlepreview?id=<articleId>&accountId=<accountId>。取列表第一篇(最新发的)文章行的
	// 这两个 id,拼公开链接 https://www.sohu.com/a/<articleId>_<accountId>。
	js := `() => {
		const a = document.querySelector('[class*="content-item"] a[href*="articlepreview"], [class*="article-item"] a[href*="articlepreview"], a[href*="news/articlepreview"]');
		if (!a) return '';
		const h = a.getAttribute('href') || a.href || '';
		const id = (h.match(/[?&]id=(\d+)/) || [])[1];
		const aid = (h.match(/[?&]accountId=(\d+)/) || [])[1];
		return (id && aid) ? (id + '_' + aid) : '';
	}`
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js); err == nil && res != nil {
			if s := res.Value.Str(); s != "" {
				return "https://www.sohu.com/a/" + s
			}
		}
		time.Sleep(1 * time.Second)
	}
	return p.ManageURL
}

// dismissOverlays 关掉新手引导浮层(best-effort)。只点引导类文案 + remove 引导遮罩,
// **绝不碰 element-ui .el-dialog**(那是发布二次确认弹窗,误关会导致发不出去)。
func (p *Publisher) dismissOverlays(page *rod.Page) {
	js := `() => {
		document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
			const t = (el.textContent || '').trim();
			if (t === '我知道了' || t === '知道了' || t === '跳过' || t === '下次再说' || t === '暂不' || t === '不再提示' || t === '知道啦') {
				try { el.click(); } catch (e) {}
			}
		});
		document.querySelectorAll('[class*="guide-mask"],[class*="guide-overlay"],[class*="newbie"],[class*="driver-overlay"]').forEach(el => {
			try { el.remove(); } catch (e) {}
		});
		return true;
	}`
	_, _ = browserkit.EvalScript(page, js)
}

// clickButtonByTexts 在 timeout 内找到首个可见、文本前缀命中 texts 之一的可点元素并
// 合成 click(best-effort)。选择器覆盖 button/li/a/.el-button 等(搜狐发布是 <li>、
// 确认弹窗是 <button>);用 childElementCount/文本长度过滤掉大容器。命中返回 true。
func (p *Publisher) clickButtonByTexts(page *rod.Page, timeout time.Duration, beforeFinalSubmit func(string, string) error, texts ...string) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(texts) => {
			document.querySelectorAll('[data-geo-final-confirm="1"]').forEach(e=>e.removeAttribute('data-geo-final-confirm'));
			const scopes=[...document.querySelectorAll('[role="dialog"],.el-dialog,[class*="dialog"],[class*="Dialog"],[class*="modal"],[class*="Modal"]')].filter(e=>e.offsetParent!==null);
			const inner=scopes.filter(s=>!scopes.some(o=>o!==s&&s.contains(o)));
			const cands=[];
			for(const s of inner) for(const b of s.querySelectorAll('button,[role="button"],.el-button')){
				if(b.offsetParent===null||b.disabled||b.getAttribute('aria-disabled')==='true') continue;
				const t=(b.textContent||'').trim();
				if(texts.includes(t)&&!cands.includes(b)) cands.push(b);
			}
			if(cands.length>1) return '__ambiguous__';
			if(cands.length!==1) return '';
			cands[0].setAttribute('data-geo-final-confirm','1'); return (cands[0].textContent||'').trim();
		}`, texts)
		if err != nil {
			return false, fmt.Errorf("%w: 搜狐最终确认定位结果不明", platform.ErrUnknown)
		}
		if res != nil && res.Value.Str() == "__ambiguous__" {
			return false, fmt.Errorf("%w: 搜狐存在多个最终确认候选", platform.ErrUnknown)
		}
		if res != nil && res.Value.Str() != "" {
			if beforeFinalSubmit == nil {
				return false, fmt.Errorf("%w: 缺少最终确认检查点回调", platform.ErrPlatformDown)
			}
			if err := beforeFinalSubmit("确认搜狐最终发布", "final_submit_continuation"); err != nil {
				return false, err
			}
			clicked, clickErr := page.Eval(`() => { const b=document.querySelector('[data-geo-final-confirm="1"]'); if(!b) return false; b.click(); return true; }`)
			if clickErr != nil || clicked == nil || !clicked.Value.Bool() {
				return false, fmt.Errorf("%w: 搜狐最终确认点击结果不明", platform.ErrUnknown)
			}
			return true, nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false, nil
}

// clickPublishEntry 点搜狐创作中心的「发布内容」按钮进文章编辑器。2026-09 新版移除了
// 旧 report-attr,因此同一轮先按旧属性、再按可见且文案精确等于“发布内容”的 button/a
// 定位。返回是否实际找到并点击了入口;最终仍由标题框 + guardRiskControl 判断是否进编辑器。
func (p *Publisher) clickPublishEntry(page *rod.Page) bool {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		res, _ := page.Eval(`() => {
			const btn = document.querySelector('button[report-attr*="content-button-publish"]');
			if (btn && btn.offsetParent !== null) { try { btn.click(); } catch (e) {} return 'btn-publish'; }
			const norm = s => String(s || '').replace(/\s+/g, ' ').trim();
			const cands = [...document.querySelectorAll('button,a,[role="button"],.el-button')]
				.filter(e => e.offsetParent !== null && norm(e.textContent) === '发布内容');
			if (cands.length) { try { cands[0].click(); } catch (e) {} return 'text-publish'; }
			return 'wait';
		}`)
		if res != nil && (res.Value.Str() == "btn-publish" || res.Value.Str() == "text-publish") {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	// 兜底:文本含「发布内容」的可点 button/a(不取左侧菜单 <li>,避免只展开菜单)。
	res, _ := page.Eval(`() => {
		const cands = [...document.querySelectorAll('button,a,[role="button"]')]
			.filter(e => e.offsetParent !== null && (e.textContent || '').includes('发布内容'));
		if (cands.length) { try { cands[0].click(); } catch (e) {} return true; }
		return false;
	}`)
	return res != nil && res.Value.Bool()
}

// ── 风控文案/DOM 模式(JS 正则字面;旧 sohu.py 实测词表) ──────────────────────
const (
	captchaTextPattern    = `安全验证|请完成验证|请按住滑块|拖动滑块|向右滑动|环境异常|异常登录|为了您的账号安全`
	banTextPattern        = `账号已封禁|账号被封|账号已被封禁|暂停使用|账号异常|申诉解封|禁止登录|账号已被冻结`
	unverifiedTextPattern = `您的账号未实名|立即实名认证|仅支持发布动态|未实名认证|请先完成实名`
	captchaDOMSelector    = `[class*="captcha"],[class*="Captcha"],[class*="slide-verify"],[class*="verify-img"]`
	// 短信验证墙(2026-06-24 真站实测:在新会话里选子账号=新登录会触发「安全中心-短信验证」,
	// 机器无法自动完成)。命门:企业号 cookie 必须是「已登录子账号」态(人工选号+过短信后导出),
	// 发文才直达;若仍是企业主账号态撞上此墙,给出可操作报错而非莫名超时。
	smsVerifyTextPattern = `完成短信验证|短信验证|为保障您的账号安全`
	// 企业号「选择账号登录」页标题文案(用于判定是否落在子账号选择页)。
	accountSelectHeadingPattern = `选择账号登录|选择登录账号|选择要?登录的账号`
	// 选择页独立 URL token(2026-06-24 真站实测:mp.sohu.com/mpfe/v4/accountSelect);最稳判定。
	accountSelectURLToken = "accountSelect"
)

// matrixSelectJS 企业号「选择账号登录」页的检测 + 选子账号(原子 JS:随机数 r∈[0,1) 与目标子账号名
// target 由 Go 传入)。返回 JSON:{screen,cards,idx,name,names,matched,clicked}。screen=false 表示不是
// 选择页;screen=true&cards=0 表示在选择页但识别不到卡片(selector 漂移)。**有 target 时:仅当某卡
// 名匹配 target 才点其「进入」并 matched=true;不匹配则绝不点(matched=false),交 Go 侧轮询/报错**。
// 无 target 时:按 r 随机点一张。
//
// 2026-06-24 真站(mp.sohu.com/mpfe/v4/accountSelect)实测的真实结构:
//
//	<div class="account-item solid-line">
//	  <section class="account-img"><img src="//q9.itc.cn/..."></section>
//	  <section class="account-item-title"><span class="account-item-title-name">阿水啊多多</span></section>
//	  <p class="account-item-desc">喜欢吃面食…</p>
//	  <div class="login-btn">进入</div>          ← 真正可点(卡片容器 .account-item 是 cursor:auto 不可点!)
//	</div>
//
// 故:① 检测靠 URL 含 accountSelect 或正文含「选择账号登录」;② 卡片直接取 .account-item,名称取
// .account-item-title-name;③ **点卡内 .login-btn「进入」而非整卡**(点整卡触发不了 Vue @click)。
// 真站 selector 漂移时退化为"头像尺寸 img 向上找单图卡片"的启发式兜底。
const matrixSelectJS = `(r, target, dry) => {
	const norm = s => (s || '').replace(/\s+/g, ' ').trim();
	const onSelect = /accountSelect/i.test(location.href || '') ||
		/选择账号登录|选择登录账号|选择要?登录的账号/.test(norm(document.body && document.body.innerText));
	if (!onSelect) return JSON.stringify({screen:false});
	const isVis = el => {
		if (!el || el.offsetParent === null) return false;
		const rc = el.getBoundingClientRect();
		return rc.width > 0 && rc.height > 0;
	};
	// ① 真站实测选择器:子账号卡片 = .account-item。
	let list = [...document.querySelectorAll('.account-item')].filter(isVis);
	// ② 兜底启发式(改版后 .account-item 漂移):头像尺寸 img → 最近的"只含 1 img、文本≤120、
	//    尺寸合理"的祖先 = 一张卡。
	if (!list.length) {
		const cardSet = new Set(), cards = [];
		[...document.querySelectorAll('img')].filter(im => {
			if (!isVis(im)) return false;
			const rc = im.getBoundingClientRect();
			return rc.width >= 16 && rc.width <= 160 && rc.height >= 16 && rc.height <= 160;
		}).forEach(im => {
			let el = im.parentElement, card = null;
			for (let i = 0; i < 7 && el && el !== document.body; i++, el = el.parentElement) {
				const rc = el.getBoundingClientRect();
				const t = norm(el.textContent);
				if (t && t.length <= 120 && el.querySelectorAll('img').length === 1 &&
					rc.width >= 90 && rc.width <= 640 && rc.height >= 32 && rc.height <= 260) {
					card = el; break;
				}
			}
			if (card && !cardSet.has(card)) { cardSet.add(card); cards.push(card); }
		});
		list = cards.filter(isVis);
	}
	if (!list.length) return JSON.stringify({screen:true, cards:0});
	list.sort((a,b) => (a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING) ? -1 : 1);
	const nameOf = c => {
		const n = c.querySelector('.account-item-title-name');
		return norm((n && n.textContent) || c.textContent); // 不截断:全名参与匹配,避免长名被切后误判
	};
	const names = list.map(nameOf);
	// 选哪张:有 target → 安全名匹配;无 target → 按 r 随机。
	//   匹配铁律(宁可失败也不能猜错):① 全名精确相等优先;② 退而只认「卡名包含 target」一个方向
	//   (去掉危险的「target 包含卡名」——否则较短的兄弟号名「阿水」会被「阿水啊多多」误命中),且
	//   **必须唯一命中**(0 或 >1 一律按不匹配,交 Go 报错,绝不在歧义里挑首个)。
	let idx = -1, matched = false;
	const tn = norm(target || '');
	if (tn) {
		idx = names.findIndex(n => norm(n) === tn);
		if (idx < 0) {
			const cand = [];
			names.forEach((n, i) => { const nn = norm(n); if (nn && nn.indexOf(tn) >= 0) cand.push(i); });
			if (cand.length === 1) idx = cand[0];
		}
		matched = idx >= 0;
		if (!matched) return JSON.stringify({screen:true, cards:list.length, names:names, matched:false}); // 不点,交 Go 轮询/报错
	} else {
		idx = Math.min(list.length - 1, Math.max(0, Math.floor((r || 0) * list.length)));
	}
	const card = list[idx];
	// 命门(2026-06-24 真站实测策略 A):「进入」按钮 .login-btn 默认 display:none(hover 才显示),
	// 但**合成 .click() 对隐藏元素照样触发 Vue @click**,故有 .login-btn 就直接点、**绝不按可见性
	// 过滤**(过滤掉就会回落点 cursor:auto 的卡片容器=点不动→卡死,这正是初版的 bug)。退路:文案
	// 「进入」元素;再退路点卡片本身。
	const clickTarget = card.querySelector('.login-btn')
		|| [...card.querySelectorAll('*')].find(e => norm(e.textContent) === '进入')
		|| card;
	const clicked = (clickTarget === card ? 'card' : 'login-btn');
	// dry=true:只回报"会点哪张/是否匹配",不真点(给真站只读核验用,免产生选号副作用)。生产调用只传
	// (r,target) 两参,dry=undefined→falsy→照常点击。
	if (!dry) {
		try { card.scrollIntoView({block:'center'}); } catch (e) {}
		try { clickTarget.click(); } catch (e) {}
	}
	return JSON.stringify({screen:true, cards:list.length, idx:idx, name:names[idx], names:names, matched:matched, clicked:clicked});
}`

// ── 小工具(与百家号同款,各平台子包自包含,不跨包引用私有函数) ───────────────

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

// escapeHTML 极简转义,防 URL 里的 < & " 破坏拼出的 <img> 字符串。
func escapeHTML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;")
	return r.Replace(s)
}
