// Package baijiahao 百家号自媒体浏览器发文适配器(每平台专用 Go publisher,仿旧
// Python worker/geo_worker/publishers/baijiahao.py)。
//
// 编辑器形态:
//   - 标题:lexical contenteditable,必须 execCommand('insertText') 注入
//     (keyboard.type 会被新手引导浮层吞键)。
//   - 正文:经典 UEditor,在 iframe#ueditor_0 里。工具栏「插入图片」是死的
//     (点开只 attach 空 popup),只能合成 ClipboardEvent('paste') 让 UEditor
//     自己 POST 到 materialui/picture/uploadProxy 上传,再读 DOM 里
//     img[data-from-paste] 的 src 拿 picproxy 公网 URL(规避抓 CDP 网络包)。
//   - 封面:cheetah modal 里隐藏 input[name=media] file input,**强制要封面**,
//     无封面 publish-btn 静默拒。
//
// 命门见 docs/platform-publisher-rules.md 3.1 与旧 baijiahao.py。
package baijiahao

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
	"github.com/yuanxujie/geo-system/internal/render/inlinestyle"
)

// Code 平台内部唯一标识。
const Code = "baijiahao"

// 默认线上 URL(测试可通过字段覆盖指向本地假编辑器)。
const (
	defaultEditorURL  = "https://baijiahao.baidu.com/builder/rc/edit?type=news"
	defaultHomeURL    = "https://baijiahao.baidu.com/builder/rc/home"
	defaultContentURL = "https://baijiahao.baidu.com/builder/rc/content"
	// 文章公开链接格式:s?id=<文章id>(审核中也是这个格式,审核通过后可访问)。
	articleURLPrefix = "https://baijiahao.baidu.com/s?id="
)

// 标题框选择器(lexical contenteditable)与字数上限。
//
// titleMaxRunes:真站标题计数器实测为 N/64(2026-06-20 生产截图),取 64 作为**防失控
// 截断带**——正常文章标题(~20 字)不受影响,仅在异常超长时兜底,避免发出去被平台拒。
// 真正止血靠 fillTitle 的「清空再插入」(见下),截断只是安全带。
const (
	titleSel      = `[data-testid="news-title-input"] [contenteditable="true"]`
	titleMaxRunes = 64
)

func init() {
	platform.Register(Code, func(deps platform.Deps) (platform.Publisher, error) {
		return New(deps), nil
	})
}

// Publisher 百家号适配器。
type Publisher struct {
	deps platform.Deps

	// EditorURL/HomeURL/ContentURL 默认线上,测试覆盖成本地假编辑器服务地址。
	EditorURL  string
	HomeURL    string
	ContentURL string
}

// New 构造一个百家号 publisher。
func New(deps platform.Deps) *Publisher {
	return &Publisher{
		deps:       deps,
		EditorURL:  defaultEditorURL,
		HomeURL:    defaultHomeURL,
		ContentURL: defaultContentURL,
	}
}

func (p *Publisher) Code() string { return Code }
func (p *Publisher) Name() string { return "百家号" }

// Login 百家号无账密/TOTP 自动登录,cookie 全靠人工 Cookie-Editor 导入。
// 这里不做扫码登录(交互式登录走 metric viewer 复用,后续接入)。
func (p *Publisher) Login(_ context.Context, _ *platform.Account, _ platform.LoginOpts) (platform.CookieBundle, error) {
	return platform.CookieBundle{}, fmt.Errorf("%w: 百家号请用 Cookie-Editor 导入 cookie", platform.ErrUnsupported)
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
	if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "passport.baidu.com") {
		return platform.HealthReport{OK: false, Status: "expired", Note: "被重定向到 passport,cookie 已失效", QuotaLeft: -1}, nil
	}
	return platform.HealthReport{OK: true, Status: "healthy", Note: "已登录", QuotaLeft: -1}, nil
}

// FetchStats 暂未实现。
func (p *Publisher) FetchStats(_ context.Context, _ *platform.Account, _ string) (platform.PostStats, error) {
	return platform.PostStats{}, fmt.Errorf("%w: 百家号 stats 未实现", platform.ErrUnsupported)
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
	step("打开编辑器")
	if err := page.Navigate(p.EditorURL); err != nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 打开编辑器: %v", platform.ErrPlatformDown, err)
	}
	// 百家号编辑器是 SPA,导航后常再做客户端重定向,直接 WaitLoad 易撞
	// "target navigated or closed";容忍其报错,真正"加载好"以关键元素出现为准(见 fillTitle)。
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	p.dismissTour(page) // 关百家号新手引导遮罩(best-effort;假编辑器无此元素=no-op)

	// 2) 标题(lexical execCommand insertText)。
	step("填标题")
	if err := p.fillTitle(page, article.Title); err != nil {
		return platform.PublishResult{}, err
	}

	// 3) 封面(强制要)。
	step("上传封面")
	if article.CoverLocalPath == "" {
		return platform.PublishResult{}, fmt.Errorf("%w: 百家号必须有封面图", platform.ErrContentRejected)
	}
	if err := p.uploadCover(page, article.CoverLocalPath); err != nil {
		return platform.PublishResult{}, err
	}

	// 4) 正文 + 内嵌图(UEditor iframe)。
	step("填正文与插图")
	if err := p.fillBody(page, article); err != nil {
		return platform.PublishResult{}, err
	}

	// 5) 发布并抓链接。dry-run 到此为止:只验证发布按钮还在,不真发。
	if opts.DryRun {
		if _, err := browserkit.WaitVisibleBy(page, "css", `button[data-testid="publish-btn"]`, "", 15*time.Second); err != nil {
			return platform.PublishResult{}, fmt.Errorf("%w: dry-run 未找到发布按钮: %v", platform.ErrPlatformDown, err)
		}
		step("dry-run:已到发布前(未点发布)")
		return platform.PublishResult{PlatformPostID: "dry-run"}, nil
	}
	step("发布")
	if opts.BeforeFinalSubmit == nil {
		return platform.PublishResult{}, fmt.Errorf("%w: 缺少最终提交检查点回调", platform.ErrPlatformDown)
	}
	if err := opts.BeforeFinalSubmit("提交百家号最终发布", "final_submit_started"); err != nil {
		return platform.PublishResult{}, err
	}
	url, err := p.clickPublishAndExtract(page, opts.BeforeFinalSubmit)
	if err != nil {
		return platform.PublishResult{}, err
	}
	step("完成")
	return platform.PublishResult{URL: url, PublishedAt: time.Now()}, nil
}

// dismissTour 关掉百家号编辑器的新手引导(实测真凶=cheetah-tour-mask:z-index 1001
// 的全屏 SVG 遮罩,会吞掉封面/正文区所有 click)。best-effort,失败忽略。
//
// 三招齐下:①点掉「我知道了/知道了/跳过/完成」类引导按钮;②直接 remove cheetah-tour
// 遮罩与引导浮层;③兜底隐藏剩余大尺寸高 z 固定遮罩。
func (p *Publisher) dismissTour(page *rod.Page) {
	js := `() => {
		document.querySelectorAll('button,[class*="btn"],[role="button"]').forEach(el => {
			const t = (el.textContent||'').trim();
			if (t==='我知道了'||t==='知道了'||t==='跳过'||t==='不再提示'||t==='完成'||t==='知道啦') {
				try { el.click(); } catch(e){}
			}
		});
		document.querySelectorAll('[class*="cheetah-tour"],[class*="guide-mask"],[class*="driver-overlay"],[class*="newbie"]').forEach(el => {
			try { el.remove(); } catch(e){}
		});
		document.querySelectorAll('svg,div,section').forEach(el => {
			try {
				const cs = getComputedStyle(el);
				const z = parseInt(cs.zIndex)||0;
				const r = el.getBoundingClientRect();
				const cls = String(el.className);
				if (z >= 1000 && (cs.position==='fixed'||cs.position==='absolute') && r.width>500 && r.height>500
					&& /mask|overlay|tour|guide/i.test(cls)) {
					el.style.display='none'; el.style.pointerEvents='none';
				}
			} catch(e){}
		});
		return true;
	}`
	_, _ = browserkit.EvalScript(page, js)
}

// fillTitle 把标题注入 lexical 标题框——**纯 JS 清空再插入,不用真实键盘**。
//
// ⭐根因(2026-06-20 生产实时画面取证:标题累积成 356/64、多篇标题首尾相连):百家号
// /builder/rc/edit?type=news 打开会**自动恢复上一篇未发布的服务端草稿**(标题已带回标题框)。
// 旧版只 insertText(光标处插入,从不清空)→ 新标题被追加到旧标题后;封面步骤每次失败→发布从未
// 完成→草稿一直不清→跨多篇雪崩超长标题,撑爆布局并连带「找不到选择封面」。
//
// ⭐⭐稳定性命门(2026-06-20 用户提点:自动发布常不稳=元素操作在生产抢焦点下落空):**全程 JS**
// (focus → execCommand selectAll → execCommand insertText 替换选区),在页面 JS 上下文同步执行,
// **不依赖 CDP 焦点/前台 tab**。生产共享 headless 多 tab + 实时画面 viewer 不停 bringToFront 抢前台,
// 真实键盘(Ctrl+A/Delete 发往 CDP 焦点元素)极易落到错 tab 或没焦点的元素而静默落空(「本地无
// viewer 不复现」的那一类);execCommand 走 beforeinput 让 lexical 自己替换选区,与发布按钮同源
// (合成路径,React 委托能收到),抗抢焦点。最后**校验标题文本 == 期望**(没被追加/残留),不达标
// deadline 内重试。truncateBaijiahaoTitle 兜底防失控超长。
func (p *Publisher) fillTitle(page *rod.Page, rawTitle string) error {
	title := truncateBaijiahaoTitle(rawTitle)
	if _, err := browserkit.WaitVisibleBy(page, "css", titleSel, "", 30*time.Second); err != nil {
		return fmt.Errorf("%w: 标题框未出现: %v", platform.ErrPlatformDown, err)
	}
	// focus → 全选当前内容(含恢复的旧草稿)→ insertText 用新标题替换选区,返回替换后的可见文本。
	setJS := `(t) => {
		const el = document.querySelector('` + titleSel + `');
		if (!el) return '__noel__';
		el.focus();
		try { document.execCommand('selectAll', false, null); } catch (e) {}
		try { document.execCommand('insertText', false, t); } catch (e) {}
		return (el.textContent || '');
	}`
	deadline := time.Now().Add(20 * time.Second)
	last := ""
	for {
		if res, err := page.Eval(setJS, title); err == nil && res != nil {
			last = strings.TrimSpace(res.Value.Str())
		}
		if last == title {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: 标题清空后仍异常(草稿未清干净/追加?):实得%d字 期望%d字 内容=%q",
				platform.ErrPlatformDown, len([]rune(last)), len([]rune(title)), truncForLog(last))
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// titleText 读标题框当前可见文本(读不到返回空)。
func (p *Publisher) titleText(page *rod.Page) string {
	res, err := page.Eval(`() => { const el=document.querySelector('` + titleSel + `'); return el ? (el.textContent||'') : ''; }`)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// truncateBaijiahaoTitle 防失控截断到 titleMaxRunes,尽量在标点处断。正常标题不受影响。
func truncateBaijiahaoTitle(raw string) string {
	t := strings.TrimSpace(raw)
	r := []rune(t)
	if len(r) <= titleMaxRunes {
		return t
	}
	return strings.TrimRight(string(r[:titleMaxRunes]), "，。！？、,.;:; ")
}

// truncForLog 截断错误日志里的长串(防把 356 字异常标题整段塞进错误信息)。
func truncForLog(s string) string {
	r := []rune(s)
	if len(r) <= 60 {
		return s
	}
	return string(r[:60]) + "…"
}

// uploadCover 2026 版百家号封面上传:
//
//	① 等封面区(惰性渲染在编辑器下方)出现后定位「选择封面」tile 点击 → 弹出封面 modal
//	   (见 openCoverModal:文字在 tile 最内层叶子,从叶子向上爬到 ~198×134 方框 tile 再点;
//	   带 deadline 轮询是因为封面区常晚于标题框渲染,抢点会落空);
//	② modal 里有隐藏 input[type=file][accept=image/*],**直接 SetFiles**(CDP
//	   DOM.setFileInputFiles,隐藏也生效,无需点「点击本地上传」也不踩 HandleFileDialog 竞态);
//	③ 等 3:2 预览/裁剪就绪 →「确定」按钮变可用 → 点确定。封面强制、≤5M。
func (p *Publisher) uploadCover(page *rod.Page, coverPath string) error {
	// ① 点 tile 打开封面 modal。
	if err := p.openCoverModal(page); err != nil {
		return err
	}
	// ② 等 modal 里的 image 文件输入,直接 SetFiles。
	in, err := page.Timeout(15 * time.Second).Element(`input[type="file"][accept*="image"]`)
	if err != nil {
		return fmt.Errorf("%w: 封面 image 文件输入未出现: %v", platform.ErrPlatformDown, err)
	}
	if err := in.SetFiles([]string{coverPath}); err != nil {
		return fmt.Errorf("%w: 封面 SetFiles: %v", platform.ErrUnknown, err)
	}
	// ③ 等预览/裁剪就绪 →「确定」可用 → 点确定。
	return p.confirmCoverModal(page, 30*time.Second)
}

// locateAndClickCoverTileJS 在页面里定位封面「选择封面」tile、滚入视野、标记
// data-geo-cover-tile 并合成点击(有副作用,非纯查询)。返回 'no'(还没渲染出来)或 tile 信息 JSON。
//
// 定位策略(容真站文案/层级漂移):先找**可见叶子**元素(childElementCount===0 且
// offsetParent!==null,与本文件其它助手一致)且其文字恰为 选择封面/选择封面图/添加封面/上传封面
// 之一 —— 真站 tile 文字落在最内层 `FeEditorApp-…-text` 叶子 div,排除了区头「设置封面」label
// 这类带子节点的容器、也排除隐藏的同文案元素。再从叶子向上**最多爬 6 层**找尺寸像封面方框
// (真站 ~198×134;放宽 120~620 宽、90~320 高)的祖先当点击 tile,爬不到合尺寸祖先(或撞到整页
// 大容器)则回退点叶子本身(容器宽 612px、文字中心在右侧空白,必须点 tile)。
const locateAndClickCoverTileJS = `() => {
	const TXT = ['选择封面','选择封面图','添加封面','上传封面'];
	const leaf = [...document.querySelectorAll('div,span,button')].find(e => {
		if (e.childElementCount !== 0) return false;
		if (e.offsetParent === null) return false;
		return TXT.includes((e.textContent||'').trim());
	});
	if (!leaf) return 'no';
	let tile = leaf;
	for (let n = leaf, i = 0; n && i < 6; n = n.parentElement, i++) {
		const r = n.getBoundingClientRect();
		if (r.width >= 120 && r.width <= 620 && r.height >= 90 && r.height <= 320) { tile = n; break; }
	}
	tile.setAttribute('data-geo-cover-tile', '1');
	try { tile.scrollIntoView({block: 'center'}); } catch (e) {}
	try { tile.click(); } catch (e) {}
	return JSON.stringify({tag: tile.tagName, cls: String(tile.className).slice(0, 40)});
}`

// openCoverModal 打开百家号封面选择 modal。
//
// ⭐根因(真站 explore 探针反证):封面表单区在编辑器(600px iframe + 标题)**下方惰性渲染**,
// 常晚于标题框出现。旧版是一次性 page.Eval —— 零等待零滚动,fillTitle 一返回就立刻 find
// 「选择封面」,抢在封面区渲染完成前落空 → 报「找不到选择封面」(正是用户截图那一刻)。
// explore 探针能成功只因它先 ElementR 等元素出现 + ScrollIntoView + sleep 再定位。
//
// 这里对齐探针已在真站验证过的「先等元素出现 + 滚入视野 + 再定位 tile」时序:带 deadline
// 轮询,每轮先清迟到冒出的引导/AI 封面遮罩(tour 会吞封面区点击),再定位 tile 合成+真实点击,
// 以封面 modal 里出现 image 文件输入(`input[type=file][accept*=image]`,modal 开了才有)为
// 「已打开」的权威信号。封面强制、≤5M。
func (p *Publisher) openCoverModal(page *rod.Page) error {
	deadline := time.Now().Add(30 * time.Second)
	for {
		p.dismissTour(page) // 清掉迟到冒出的引导/评分/AI 封面遮罩(会吞封面区点击)
		res, err := page.Eval(locateAndClickCoverTileJS)
		got := ""
		if res != nil {
			got = res.Value.Str()
		}
		if err == nil && got != "no" && got != "" {
			// 合成 click 开了吗?image 文件输入出现即判定 modal 已开。
			if _, e := page.Timeout(3 * time.Second).Element(`input[type="file"][accept*="image"]`); e == nil {
				return nil
			}
			// 没开:**合成完整鼠标事件序列**兜底(pointerdown→mousedown→pointerup→mouseup→click)。
			// 不用 rod 真点:真点发往 CDP 焦点/前台 tab,生产里 viewer 抢前台时落空,且会被迟到浮层
			// 命中检测卡超时;合成序列在页面 JS 上下文执行,免疫抢焦点。
			_, _ = page.Eval(`() => {
				const el = document.querySelector('[data-geo-cover-tile="1"]');
				if (!el) return false;
				try { el.scrollIntoView({block:'center'}); } catch (e) {}
				const r = el.getBoundingClientRect();
				const o = {bubbles:true, cancelable:true, view:window, clientX:r.left+r.width/2, clientY:r.top+r.height/2};
				for (const t of ['pointerdown','mousedown','pointerup','mouseup','click']) {
					try { el.dispatchEvent(new MouseEvent(t, o)); } catch (e) {}
				}
				return true;
			}`)
			if _, e3 := page.Timeout(3 * time.Second).Element(`input[type="file"][accept*="image"]`); e3 == nil {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: 找不到「选择封面」或打不开封面弹窗(封面区未渲染?)%s", platform.ErrPlatformDown, p.coverAreaDiag(page))
		}
		time.Sleep(800 * time.Millisecond)
	}
}

// coverAreaDiag 抓封面区当前真实 DOM 现状(含「封面」文案叶子元素及其可见性、可见 file input、
// 高 z 大遮罩),拼进 openCoverModal 的报错——生产/真站失败时用户只看得到错误信息,带上真站 DOM
// 才能远程判断是 UI 文案漂移、遮罩吞点击、还是封面区根本没渲染。best-effort,读不到返回空串。
func (p *Publisher) coverAreaDiag(page *rod.Page) string {
	res, err := page.Eval(`() => {
		const cov=[];
		document.querySelectorAll('div,span,button').forEach(e => {
			if (e.childElementCount !== 0) return;
			const t=(e.textContent||'').trim();
			if (t && t.includes('封面')) cov.push(t.slice(0,12)+(e.offsetParent===null?'(隐藏)':''));
		});
		const files=[]; document.querySelectorAll('input[type=file]').forEach(e => files.push(e.accept||'(any)'));
		const masks=[];
		document.querySelectorAll('div,svg').forEach(e => {
			const cs=getComputedStyle(e); const z=parseInt(cs.zIndex)||0; const r=e.getBoundingClientRect();
			if (z>=1000 && r.width>400 && r.height>400 && (cs.position==='fixed'||cs.position==='absolute'))
				masks.push('z'+z+' '+String(e.className).slice(0,24));
		});
		return JSON.stringify({封面文案:[...new Set(cov)].slice(0,8), file输入:files, 高z遮罩:masks.slice(0,4)});
	}`)
	if err != nil || res == nil {
		return ""
	}
	return " 封面区现状=" + res.Value.Str()
}

// confirmCoverModal 轮询封面 modal 的「确定」按钮变可用并**合成点击**,以**封面 modal 关闭**
// (image 文件输入消失)为权威成功信号。
//
// 稳定性命门(2026-06-20):旧版用 rod 真实点击 + Timeout 兜底——真点发往 CDP 焦点/前台 tab,
// 生产里 viewer 不停 bringToFront 抢前台时落空,且会被迟到浮层命中检测卡超时。改**合成 click**
// (与发布按钮同源,React 委托能收到,免疫抢焦点);并且**不以「点了」为成功**,而是以「modal
// 关掉」为成功——避免点击被吞却假成功(封面其实没确认,发布被静默拒)。
func (p *Publisher) confirmCoverModal(page *rod.Page, timeout time.Duration) error {
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), timeout)
	defer cancel()
	clicked := false
	for {
		select {
		case <-deadlineCtx.Done():
			return fmt.Errorf("%w: 封面「确定」点击未生效/modal 没关(预览没出来/被遮挡?)", platform.ErrPlatformDown)
		default:
		}
		// 权威成功:封面 modal 已关(image 文件输入随 modal 一起消失)。仅在点过确定后才认,
		// 避免「还没点」时因 input 短暂不在而误判。
		if clicked {
			if _, e := page.Timeout(1 * time.Second).Element(`input[type="file"][accept*="image"]`); e != nil {
				time.Sleep(500 * time.Millisecond)
				return nil
			}
		}
		p.dismissTour(page) // 清迟到引导/AI 封面浮层(会遮「确定」)。白名单不含确定/确认,不误点。
		res, err := page.Eval(`() => {
			// 上传后确认按钮文案是「确定 (1)」带数量,必须前缀匹配,不能 ===。
			const b=[...document.querySelectorAll('button')].find(e=>{const t=(e.textContent||'').trim(); return (t.startsWith('确定')||t.startsWith('确认')) && e.offsetParent!==null;});
			if(!b) return 'none';
			const dis = b.disabled || b.getAttribute('aria-disabled')==='true' || /\bdisabled\b/i.test(String(b.className));
			if(dis) return 'disabled';
			b.click(); // 合成点击:免疫抢焦点;真点会被迟到浮层命中检测卡超时
			return 'clicked';
		}`)
		if err == nil && res != nil && res.Value.Str() == "clicked" {
			clicked = true
		}
		time.Sleep(700 * time.Millisecond)
	}
}

// fillBody 把文章正文灌进 UEditor(保证发出去是排版正确的图文,不漏 markdown 字面):
//
//	① 标题已单独填,去掉正文开头的一级标题;用 goldmark(与系统媒体广场同款)把
//	   markdown 渲染成干净 HTML(<h2>/<p>/<strong>/<ul>/<img> …),绝不让 ## / **
//	   / ![]() 字面漏进自媒体正文;
//	② 正文里每张内嵌图先上传到百家号图床(paste→picproxy URL),按**原位置**替换 src;
//	   无本地文件或上传失败的整个 <img> 删掉(不留外链、不留语法);
//	③ 一次性 execCommand insertHTML 灌入,保留标题/加粗/列表/图片的结构与顺序。
func (p *Publisher) fillBody(page *rod.Page, article *platform.Article) error {
	iframeEl, err := page.Timeout(15 * time.Second).Element("iframe#ueditor_0")
	if err != nil {
		return fmt.Errorf("%w: UEditor iframe 未出现: %v", platform.ErrPlatformDown, err)
	}
	frame, err := iframeEl.Frame()
	if err != nil {
		return fmt.Errorf("%w: 拿 UEditor iframe 失败: %v", platform.ErrPlatformDown, err)
	}
	frame = frame.Context(page.GetContext())

	// 等编辑区就绪再操作:图片 paste 上传与正文 insertHTML 都依赖 UEditor 的 iframe
	// contenteditable 已生效。生产发布带实时画面 viewer(screencast+bringToFront)抢
	// CDP/焦点 + 服务器负载时,UEditor 初始化常晚于 iframe 元素出现,抢在就绪前操作 →
	// paste/insertHTML 静默落空 → 正文与插图全丢(本地无 viewer 不复现)。
	if err := waitEditorEditable(frame, 20*time.Second); err != nil {
		return err
	}

	md := browserkit.StripLeadingTitle(article.Content)
	html := browserkit.RenderMarkdownToHTML(md)
	if strings.TrimSpace(html) == "" {
		html = "<p></p>"
	}
	html = p.uploadAndRewriteImages(frame, html, article.InlineImages)
	// 行内样式注入(行距/段距/首行缩进/图片留白):UEditor 走 execCommand insertHTML
	// 不过 paste 过滤器,style 属性能进编辑器。必须放在 uploadAndRewriteImages 之后——
	// 它会把 <img> 重建成裸 `<img src="cdn" />`,先注入的话图片样式会被静默丢掉。
	html = inlinestyle.Apply(html)
	return p.setUEditorBody(frame, html)
}

var (
	htmlImgTagRE = regexp.MustCompile(`(?i)<img\b[^>]*>`)
	imgSrcRE     = regexp.MustCompile(`(?i)\bsrc\s*=\s*"([^"]*)"`)
	htmlTagRE    = regexp.MustCompile(`(?s)<[^>]*>`)
)

// visibleRuneLen 粗估 HTML 去标签、去空白后的可见正文字数,用于校验 insertHTML 真灌进去了。
func visibleRuneLen(html string) int {
	t := htmlTagRE.ReplaceAllString(html, "")
	return len([]rune(strings.Join(strings.Fields(t), "")))
}

// waitEditorEditable 轮询等 UEditor 的 iframe 正文区初始化成可编辑(contentEditable 生效)。
func waitEditorEditable(frame *rod.Page, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		res, err := frame.Eval(`() => !!(document.body && document.body.isContentEditable)`)
		if err == nil && res != nil && res.Value.Bool() {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: UEditor 正文区未就绪(contentEditable 未生效)", platform.ErrPlatformDown)
		}
		time.Sleep(400 * time.Millisecond)
	}
}

// uploadAndRewriteImages 把 HTML 里每个 <img> 上传到百家号图床、原位换成 picproxy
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

// setUEditorBody 把结构化 HTML 灌进 UEditor 并**校验正文真的进去了**,不行就重试,
// 绝不把空正文当成功发出去。
//
// 命门(真站实测):必须 focus → selectAll(选中当前正文,初次是空 <p><br></p>)→ insertHTML
// **整块一次**(insertHTML 替换选区,故重试是幂等替换、不会插重复)。坑:① selectAll 后**别再
// delete**(delete 会 collapse 掉选区,insertHTML 落空导致正文全空);② 必须一次性插整块,逐块插
// 会让后插的块嵌进前一块致结构错乱。execCommand 走 input pipeline,UEditor 才 sync 进 model
// (纯 innerHTML 注入不认)。
//
// ⭐生产竞态(本地无 viewer 不复现):生产发布带实时画面 viewer(screencast+bringToFront)抢
// CDP/焦点 + 服务器负载时,UEditor 没就绪或 focus 被夺,单次 insertHTML 会**静默落空**
// (execCommand 返回 false 也被忽略)→ 正文全空仍 return nil → 发出字数<40 的空文(用户实测)。
// 故改成:循环 insert → 校验 body 可见文本达标(≥期望一半)→ settle 后复核(防 UEditor 异步
// init 在 insert 之后又把正文清空)→ 超时仍空则报错(宁可失败重排队也不发空文)。
//
// 命门(对抗 review 抓出):**重插只在"确认 body 已空/过短"时做**。复核读取若被 viewer 抢 CDP
// 瞬时报错,"读不到"≠"正文没了",绝不据此重插——否则下一轮 insert 遇 selectAll 在抢焦点下偶发
// 折叠会变成**追加**,把整段正文翻倍成 2x(2x 又≥wantMin 会被当成功发出)。故读失败只重试读。
func (p *Publisher) setUEditorBody(frame *rod.Page, html string) error {
	wantMin := visibleRuneLen(html) / 2 // 达标线=期望可见正文字数的一半,足以捕获"整段落空"
	insertJS := `(html) => {
		try { document.body.focus(); } catch(e){}
		try { document.execCommand('selectAll', false, null); } catch(e){}
		try { document.execCommand('insertHTML', false, html); } catch(e){}
		return ((document.body.innerText||'').replace(/\s+/g,'')).length;
	}`
	lenJS := `() => ((document.body.innerText||'').replace(/\s+/g,'')).length`
	// ⭐硬重置清掉内嵌图上传残留的 bjh-image-container(真站实测):内嵌图经 paste 上传后 UEditor
	// 会把它容器化成 <p class="bjh-image-container">…<img>…</p> 并**剥掉 img 的 data-from-paste**,
	// 致 uploadInlineImage 末尾的删除 querySelector('img[data-from-paste]') 找不到、删不掉 → 编辑器
	// 残留一个 contenteditable=false 的图容器,撞上下面 selectAll+insertHTML 会**静默落空**(正文只剩
	// 标题数字,插图文章稳定失败;无插图文章 body 本就干净不受影响)。故 bulk 注入前先硬重置清残留。
	clearJS := `() => { try { document.body.innerHTML = '<p><br></p>'; } catch(e){} }`
	_, _ = frame.Eval(clearJS)
	deadline := time.Now().Add(25 * time.Second)
	last := -1
	for time.Now().Before(deadline) {
		// 注入(selectAll+insertHTML 替换语义,空 body 上不会追加)。
		last = -1
		if res, err := frame.Eval(insertJS, html); err == nil && res != nil {
			last = res.Value.Int()
		}
		if last < wantMin {
			// 同步就没灌进去(编辑器没就绪 / eval 报错)→ body 仍空,重插安全。
			time.Sleep(700 * time.Millisecond)
			continue
		}
		// 同步已达标 → 正文在位。settle 后复核是否被 UEditor 异步清空:
		// 读到且达标=成功;读到但不足=真被清空(body 已空,重插不翻倍);读失败=只重试读。
		time.Sleep(1200 * time.Millisecond)
		reinsert := false
		for time.Now().Before(deadline) {
			r2, e2 := frame.Eval(lenJS)
			if e2 != nil || r2 == nil {
				time.Sleep(400 * time.Millisecond)
				continue // 读失败(瞬时抢 CDP):只重试读,绝不据此重插
			}
			if r2.Value.Int() >= wantMin {
				return nil // 确认正文稳定在位
			}
			reinsert = true // 确认被清空 → 出去重插(此时 body 已空)
			break
		}
		if !reinsert {
			break // deadline 到了仍未确认在位 → 报错
		}
	}
	return fmt.Errorf("%w: 正文注入后为空/过短(UEditor 未就绪或焦点被夺?实得%d字,期望≥%d)", platform.ErrPlatformDown, last, wantMin)
}

// uploadInlineImage 合成 ClipboardEvent('paste') 喂 UEditor → 读 img[data-from-paste].src
// 拿 picproxy 公网 URL → 删掉该残留 img。返回公网 URL。
func (p *Publisher) uploadInlineImage(frame *rod.Page, localPath string) (string, error) {
	data, err := os.ReadFile(localPath)
	if err != nil {
		return "", fmt.Errorf("读图失败: %w", err)
	}
	b64 := base64.StdEncoding.EncodeToString(data)
	mime := mimeFromExt(localPath)
	name := filepath.Base(localPath)

	pasteJS := `(b64, mime, name) => {
		const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
		const file = new File([arr], name, {type: mime});
		const dt = new DataTransfer();
		dt.items.add(file);
		const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles: true, cancelable: true});
		Object.defineProperty(evt, 'clipboardData', {value: dt}); // 部分 Chromium 不让 ctor 传,强覆盖兜底
		document.body.focus();
		document.body.dispatchEvent(evt);
		return true;
	}`
	if _, err := frame.Eval(pasteJS, b64, mime, name); err != nil {
		return "", fmt.Errorf("派发 paste: %w", err)
	}

	// 轮询读 picproxy URL(UEditor 上传完成会把 img[data-from-paste] 插进 DOM)。
	readJS := `() => { const im = document.querySelector('img[data-from-paste]'); return im ? (im.getAttribute('src')||im.src||'') : ''; }`
	deadline := time.Now().Add(25 * time.Second)
	var cdnURL string
	for time.Now().Before(deadline) {
		res, err := frame.Eval(readJS)
		if err == nil && res != nil {
			if s := res.Value.Str(); s != "" {
				cdnURL = s
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if cdnURL == "" {
		return "", fmt.Errorf("未拿到 picproxy URL(上传超时)")
	}
	// 删掉粘贴产生的 img(连同只含它的空 <p>),避免污染后续正文。
	_, _ = frame.Eval(`() => {
		const im = document.querySelector('img[data-from-paste]');
		if (!im) return;
		const p = im.closest('p');
		im.remove();
		if (p && !p.textContent.trim() && !p.querySelector('img')) p.remove();
	}`)
	return cdnURL, nil
}

// clickPublishAndExtract 点「发布」→ 处理二次确认 → 检测成功/被拒 → 抓原文链接。
func (p *Publisher) clickPublishAndExtract(page *rod.Page, beforeFinalSubmit func(string, string) error) (string, error) {
	if _, err := browserkit.WaitVisibleBy(page, "css", `button[data-testid="publish-btn"]`, "", 15*time.Second); err != nil {
		return "", fmt.Errorf("%w: 发布按钮未出现: %v", platform.ErrPlatformDown, err)
	}
	p.dismissTour(page) // 清掉可能挡住发布按钮的引导/评分浮层
	// 用合成 click(React 委托能收到;rod 真点会被浮层命中检测卡超时,同封面 tile)。
	if res, err := browserkit.EvalScript(page, `() => { const b=document.querySelector('button[data-testid="publish-btn"]'); if(!b) return false; b.click(); return true; }`); err != nil || res == nil || !res.Value.Bool() {
		return "", fmt.Errorf("%w: 点发布失败: %v", platform.ErrUnknown, err)
	}

	// 百家号点发布后常弹二次确认(确认发布/继续发布/确定);best-effort 点掉。
	time.Sleep(1500 * time.Millisecond)
	if _, err := p.clickButtonByTexts(page, 6*time.Second, beforeFinalSubmit, "确认发布", "继续发布", "确定发布"); err != nil {
		return "", err
	}

	// 轮询发布结果:成功(URL跳走/成功弹窗/「发布成功」)或被拒(配额/质量/违规)。
	deadlineCtx, cancel := context.WithTimeout(page.GetContext(), 45*time.Second)
	defer cancel()
	for {
		select {
		case <-deadlineCtx.Done():
			return "", fmt.Errorf("%w: 点发布后未检测到成功信号(可能仍在处理)", platform.ErrUnknown)
		default:
		}
		// 兜底成功弹窗(假编辑器 + 部分真站):.publish-success-modal a.view-article。
		if el, e := page.Timeout(500 * time.Millisecond).Element(".publish-success-modal a.view-article"); e == nil {
			if href, _ := el.Attribute("href"); href != nil && *href != "" {
				return *href, nil
			}
		}
		// 被平台拒(配额/内容质量/违规/不符合要求)→ 不重试。把页面原话带回错误信息:
		// 发布记录的错误码只会翻译成「内容不符合平台要求」这种归类话术,用户无从知道具体
		// 违规点(敏感词/配额用尽/质量分),必须透传百家号自己的提示原文才能排障。
		if msg := p.rejectionText(page); msg != "" {
			return "", fmt.Errorf("%w: 平台拒绝发布: %s", platform.ErrContentRejected, msg)
		}
		// 真站成功:出现「提交成功/正在审核/发布成功」,或跳到 builder/rc/clue 成功页/离开编辑器。
		ok := false
		if has, _, _ := page.HasR("*", `提交成功|正在审核|提交审核|发布成功|发表成功`); has {
			ok = true
		}
		if !ok {
			if info, _ := page.Info(); info != nil {
				u := info.URL
				if strings.Contains(u, "/builder/rc/clue") ||
					(strings.Contains(u, "baijiahao.baidu.com") && !strings.Contains(u, "/edit")) {
					ok = true
				}
			}
		}
		if ok {
			// 成功后到内容管理页抓真正的文章链接 https://baijiahao.baidu.com/s?id=<id>。
			return p.extractArticleURL(page), nil
		}
		time.Sleep(1 * time.Second)
	}
}

// rejectionText 检测页面是否出现平台拒绝文案;命中返回**包含关键词的提示原文**(截 120 字),
// 未命中返回空。优先扫可见弹窗/toast 容器(原话最完整),兜底逐行扫 body 文本。
// 关键词与旧 HasR 正则同源,另补「内容不符合/不符合…要求」(百家号内容风控的常见话术)。
func (p *Publisher) rejectionText(page *rod.Page) string {
	res, err := page.Eval(`() => {
		const re = /今日.{0,6}0\s*篇|内容质量不足|存在违规|不能发布|发布失败|内容不符合|不符合.{0,8}要求/;
		for (const sel of ['[class*="dialog"]','[class*="Dialog"]','[class*="modal"]','[class*="Modal"]','[class*="toast"]','[class*="Toast"]','[class*="message"]','[class*="Message"]']) {
			for (const el of document.querySelectorAll(sel)) {
				if (el.offsetParent === null) continue;
				const t = (el.innerText || '').replace(/\s+/g, ' ').trim();
				if (t && re.test(t)) return t.slice(0, 120);
			}
		}
		const body = document.body ? document.body.innerText : '';
		for (const line of body.split('\n')) {
			const t = line.replace(/\s+/g, ' ').trim();
			if (t && re.test(t)) return t.slice(0, 120);
		}
		return '';
	}`)
	if err != nil || res == nil {
		return ""
	}
	return res.Value.Str()
}

// extractArticleURL 发布成功后到内容管理页取**最新一篇**文章的 id,拼成公开链接
// https://baijiahao.baidu.com/s?id=<id>。审核中文章在列表里是 builder/preview/s?id=<id>,
// 取其 id 即可(审核通过后该公开链接可访问)。抓不到返回空串(发文已成功,链接可稍后补)。
func (p *Publisher) extractArticleURL(page *rod.Page) string {
	if err := page.Navigate(p.ContentURL); err != nil {
		return ""
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	js := `() => { for (const a of document.querySelectorAll('a[href]')) { const m=(a.href||'').match(/\/s\?id=(\d{15,})/); if(m) return m[1]; } return ''; }`
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if res, err := page.Eval(js); err == nil && res != nil {
			if id := res.Value.Str(); id != "" {
				return articleURLPrefix + id
			}
		}
		time.Sleep(1 * time.Second)
	}
	return ""
}

// clickButtonByTexts 在 timeout 内找到首个可见、文本前缀命中 texts 之一的按钮并**合成点击**
// (best-effort)。合成 click 与发布按钮同源(React 委托能收到),不依赖前台/焦点,免疫生产抢焦点。
func (p *Publisher) clickButtonByTexts(page *rod.Page, timeout time.Duration, beforeFinalSubmit func(string, string) error, texts ...string) (bool, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, err := page.Eval(`(texts) => {
			document.querySelectorAll('[data-geo-final-confirm="1"]').forEach(e=>e.removeAttribute('data-geo-final-confirm'));
			const scopes=[...document.querySelectorAll('[role="dialog"],[class*="dialog"],[class*="Dialog"],[class*="modal"],[class*="Modal"],[class*="confirm"],[class*="Confirm"]')]
				.filter(e=>e.offsetParent!==null);
			const inner=scopes.filter(s=>!scopes.some(o=>o!==s&&s.contains(o)));
			const cands=[];
			for(const s of inner) for(const b of s.querySelectorAll('button,[role="button"]')){
				if(b.offsetParent===null||b.disabled||b.getAttribute('aria-disabled')==='true') continue;
				const t=(b.textContent||'').trim();
				if(texts.includes(t)&&!cands.includes(b)) cands.push(b);
			}
			if(cands.length>1) return '__ambiguous__';
			if(cands.length!==1) return '';
			cands[0].setAttribute('data-geo-final-confirm','1'); return (cands[0].textContent||'').trim();
		}`, texts)
		if err != nil {
			return false, fmt.Errorf("%w: 百家号最终确认定位结果不明", platform.ErrUnknown)
		}
		if res != nil && res.Value.Str() == "__ambiguous__" {
			return false, fmt.Errorf("%w: 百家号存在多个最终确认候选", platform.ErrUnknown)
		}
		if res != nil && res.Value.Str() != "" {
			if beforeFinalSubmit == nil {
				return false, fmt.Errorf("%w: 缺少最终确认检查点回调", platform.ErrPlatformDown)
			}
			if err := beforeFinalSubmit("确认百家号最终发布", "final_submit_continuation"); err != nil {
				return false, err
			}
			clicked, clickErr := page.Eval(`() => { const b=document.querySelector('[data-geo-final-confirm="1"]'); if(!b) return false; b.click(); return true; }`)
			if clickErr != nil || clicked == nil || !clicked.Value.Bool() {
				return false, fmt.Errorf("%w: 百家号最终确认点击结果不明", platform.ErrUnknown)
			}
			return true, nil
		}
		time.Sleep(400 * time.Millisecond)
	}
	return false, nil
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
