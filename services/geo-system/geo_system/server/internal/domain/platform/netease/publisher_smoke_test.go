package netease

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// 极简反自动化检测脚本(真账号 smoke 用;生产走 infra/browser 的完整指纹栈)。
const smokeStealthJS = `Object.defineProperty(navigator,'webdriver',{get:()=>undefined});
window.chrome = window.chrome || { runtime: {} };
Object.defineProperty(navigator,'languages',{get:()=>['zh-CN','zh']});
Object.defineProperty(navigator,'plugins',{get:()=>[1,2,3,4,5]});`

// ── 真账号 smoke:交互式登录(不用 cookie,直接在弹出的浏览器里登录) ──────────
//
// 运行(PowerShell):
//
//	$env:NETEASE_LOGIN="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestNeteaseSmoke_InteractiveLogin ./internal/domain/platform/netease/ -timeout 400s
//
// 会弹出有头 Chrome → 你手动登录网易号(mp.163.com,扫码/账密,过网易盾验证)→ 程序
// 自动检测登录成功 → 跑 dry-run(填标题/上传封面/上传插图,真传图床,但**不点最终发布**)
// → 校准真站 selector。登录成功后会把登录态存成 %TEMP%\netease-cookie.json,
// 下次可设 NETEASE_COOKIE 复用。未设 NETEASE_LOGIN=1 时跳过(避免 CI 卡在等登录)。
func TestNeteaseSmoke_InteractiveLogin(t *testing.T) {
	if os.Getenv("NETEASE_LOGIN") != "1" {
		t.Skip("未设 NETEASE_LOGIN=1,跳过交互式登录 smoke")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	cover, inline := smokeDownloadImages(t, ctx)

	// 交互式登录必须有头(无头没法手动扫码/输账密/过网易盾)。
	browser, page, cleanup := launchSmokeBrowser(t, bin, false)
	defer cleanup()

	if err := waitManualLogin(t, ctx, page, defaultHomeURL, 5*time.Minute); err != nil {
		t.Fatalf("等待登录失败: %v", err)
	}
	collectAndSaveCookies(t, page)

	// 登录态已在浏览器上下文里,account 不带 cookie。
	smokeDryRunAndReport(t, ctx, page, cover, inline, platform.CookieBundle{})
	_ = browser
}

// ── 真账号 smoke:cookie 直连(若你已有导出的 cookie) ────────────────────────
func TestNeteaseSmoke_RealAccount(t *testing.T) {
	v := strings.TrimSpace(os.Getenv("NETEASE_COOKIE"))
	if v == "" {
		t.Skip("未设 NETEASE_COOKIE,跳过 cookie 直连 smoke(想直接登录请用 TestNeteaseSmoke_InteractiveLogin)")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	var raw []byte
	if strings.HasPrefix(v, "[") || strings.HasPrefix(v, "{") {
		raw = []byte(v)
	} else {
		b, err := os.ReadFile(v)
		if err != nil {
			t.Fatalf("读 cookie 文件 %q 失败: %v", v, err)
		}
		raw = b
	}
	cookies, err := platform.ParseCookieInput(raw)
	if err != nil {
		t.Fatalf("解析 cookie 失败: %v", err)
	}
	t.Logf("已加载 cookie:domain=%s 条数=%d", cookies.Domain, len(cookies.Cookies))

	ctx, cancel := context.WithTimeout(context.Background(), 280*time.Second)
	defer cancel()
	cover, inline := smokeDownloadImages(t, ctx)

	headless := os.Getenv("NETEASE_SMOKE_HEADLESS") == "1"
	_, page, cleanup := launchSmokeBrowser(t, bin, headless)
	defer cleanup()

	smokeDryRunAndReport(t, ctx, page, cover, inline, cookies)
}

// ── 共用辅助 ────────────────────────────────────────────────────────────

// smokeDownloadImages 真去 yxjai.cn 下封面+插图到本地 tmp。
func smokeDownloadImages(t *testing.T, ctx context.Context) (cover string, inline map[string]string) {
	t.Helper()
	tmp := t.TempDir()
	coverURL := realCoverURL
	if u := strings.TrimSpace(os.Getenv("GEO_COVER_URL")); u != "" {
		coverURL = u
		t.Logf("封面 URL 覆盖为 GEO_COVER_URL=%s", coverURL)
	}
	allURLs := append([]string{coverURL}, realInlineURLs...)
	imgs, failures, err := browserkit.DownloadImagesV2(ctx, tmp, allURLs)
	if err != nil {
		t.Fatalf("下载网络图失败: %v", err)
	}
	for _, f := range failures {
		t.Logf("下载失败 %s: %s", f.URL, f.Reason)
	}
	byURL := map[string]string{}
	for _, im := range imgs {
		byURL[im.OriginalURL] = im.LocalPath
	}
	cover = byURL[coverURL]
	if cover == "" {
		t.Fatalf("封面下载失败,无法 smoke")
	}
	inline = map[string]string{}
	for _, u := range realInlineURLs {
		if lp := byURL[u]; lp != "" {
			inline[u] = lp
		}
	}
	return cover, inline
}

// launchSmokeBrowser 启动浏览器并返回一个注入了 stealth 的 page。
func launchSmokeBrowser(t *testing.T, bin string, headless bool) (*rod.Browser, *rod.Page, func()) {
	t.Helper()
	l := launcher.New().Bin(bin).Headless(headless)
	if headless {
		l = l.NoSandbox(true)
	}
	controlURL, err := l.Launch()
	if err != nil {
		t.Fatalf("启动浏览器失败: %v", err)
	}
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		l.Cleanup()
		t.Fatalf("连接浏览器失败: %v", err)
	}
	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		_ = browser.Close()
		l.Cleanup()
		t.Fatalf("新建 page 失败: %v", err)
	}
	if _, err := page.EvalOnNewDocument(smokeStealthJS); err != nil {
		t.Logf("注入 stealth 失败(继续): %v", err)
	}
	cleanup := func() {
		_ = browser.Close()
		l.Cleanup()
	}
	return browser, page, cleanup
}

// waitManualLogin 打开 homeURL,等用户在有头浏览器里手动登录。
//
// 命门:mp.163.com **首页未登录也停在该域名**(是带"登录"按钮的落地页,不会立即跳
// reg.163.com),所以"URL 在 mp.163.com"会误判。判登录成功必须等**网易通行证 auth
// cookie**(S_INFO/P_INFO/NTES_SESS —— 只有真正登录后 reg.163.com 才种)出现;
// 或正向 DOM 信号(创作中心/我的稿件/头像昵称,排除 in_mp_url 这种弱信号)。
func waitManualLogin(t *testing.T, ctx context.Context, page *rod.Page, homeURL string, timeout time.Duration) error {
	t.Helper()
	t.Logf(">>> 浏览器窗口已弹出。请在窗口里点【登录】并完成网易号登录(扫码/账密,如遇网易盾请手动过滑块)。登录成功后会自动继续,最多等 %s ...", timeout)
	if err := page.Navigate(homeURL); err != nil {
		return fmt.Errorf("打开登录页失败: %w", err)
	}
	authNames := map[string]bool{"S_INFO": true, "P_INFO": true, "NTES_SESS": true, "NTES_PASSPORT": true}
	p := New(platform.Deps{})
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		// 还在 reg/login 登录页就继续等。
		if info, _ := page.Info(); info != nil {
			u := strings.ToLower(info.URL)
			if strings.Contains(u, "reg.163.com") || strings.Contains(u, "/login") {
				continue
			}
		}
		// 主信号:出现网易通行证 auth cookie(显式传 163 系 URL,覆盖 .163.com 域 cookie)。
		if cks := read163Cookies(page); len(cks) > 0 {
			for _, c := range cks {
				if authNames[c.Name] {
					t.Logf("检测到登录态 auth cookie:%s(共 %d 条 163 cookie)", c.Name, len(cks))
					return nil
				}
			}
		}
		// 兜底信号:强正向 DOM(关键词/用户元素;不认 in_mp_url 弱信号)。
		if sig := p.classifyGate(page); sig.kind == gateOK && (strings.HasPrefix(sig.detail, "keyword:") || sig.detail == "user_element") {
			t.Logf("检测到登录态 DOM 信号:%s", sig.detail)
			return nil
		}
	}
	return fmt.Errorf("等待登录超时(%s):未检测到网易通行证 auth cookie(S_INFO/P_INFO)或后台登录信号", timeout)
}

// read163Cookies 显式按 163 系 URL 取 cookie(空参数下 rod 只按当前精确 URL 取,
// 会漏 .163.com 域的 auth cookie)。
func read163Cookies(page *rod.Page) []*proto.NetworkCookie {
	cks, err := page.Cookies([]string{
		"https://mp.163.com", "https://www.163.com", "https://reg.163.com",
		"https://dl.reg.163.com", "https://163.com",
	})
	if err != nil {
		return nil
	}
	return cks
}

// collectAndSaveCookies 登录成功后导出登录态到 %TEMP%\netease-cookie.json,便于下次复用。
func collectAndSaveCookies(t *testing.T, page *rod.Page) {
	t.Helper()
	cks := read163Cookies(page)
	if len(cks) == 0 {
		t.Logf("⚠️ 收集到 0 条 163 cookie — 可能未真正登录,跳过保存(避免覆盖好 cookie)")
		return
	}
	bundle := platform.CookieBundle{Domain: "mp.163.com"}
	for _, c := range cks {
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain,
			Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	path := filepath.Join(os.TempDir(), "netease-cookie.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Logf("保存 cookie 失败: %v", err)
		return
	}
	t.Logf("已保存登录态(%d cookies)到 %s — 下次可设 $env:NETEASE_COOKIE=\"%s\" 免登录复用", len(bundle.Cookies), path, path)
}

// smokeDryRunAndReport 跑 dry-run 发文(到发布前停),存截图并报告。
func smokeDryRunAndReport(t *testing.T, ctx context.Context, page *rod.Page, cover string, inline map[string]string, cookies platform.CookieBundle) {
	t.Helper()
	p := New(platform.Deps{}) // 真实默认 EditorURL/HomeURL
	article := &platform.Article{
		Title:          realArticleTitle,
		Content:        loadArticleMD(),
		CoverLocalPath: cover,
		InlineImages:   inline,
	}
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "smoke", Cookies: cookies}

	realPublish := os.Getenv("NETEASE_REAL_PUBLISH") == "1"
	if realPublish {
		t.Log("⚠️ NETEASE_REAL_PUBLISH=1 — 这是真发!会真的发布一篇文章到网易号")
	} else {
		t.Log("dry-run 模式(到发布前停);要真发请设 NETEASE_REAL_PUBLISH=1")
	}
	var steps []string
	res, runErr := p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: !realPublish,
		OnStep: func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
	})

	shotPath := filepath.Join(os.TempDir(), "netease_smoke.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("已存截图: %s", shotPath)
	}

	if runErr != nil {
		// 账号未入驻是状态问题(非代码 bug):清晰 Skip,别误导成"selector 漂移"。
		if strings.Contains(runErr.Error(), "未入驻") {
			t.Skipf("该网易账号未入驻网易号创作者,无法发文(新号禁止发布)。请换一个**已入驻通过**的网易号账号 cookie 再跑。\n原始错误: %v\n截图: %s", runErr, shotPath)
		}
		t.Fatalf("dry-run 失败(steps=%v): %v\n截图见 %s — 多半是真站 selector 漂移,按截图修 publisher.go 选择器(或先跑 TestNeteaseExplore dump DOM)", steps, runErr, shotPath)
	}

	// 核验真编辑器正文排版(用户关心:别漏 ## / ** / ![ 字面,标题/加粗/图要在)。
	reportBodyStructure(t, page)

	// 核验封面是否上传成功(封面区出现 126.net/dingyue 图床图)。
	if v, e := page.Eval(`() => {
		const imgs=[...document.querySelectorAll('[class*=cover-pic] img,[class*=cover] img')].map(e=>e.getAttribute('src')||'').filter(s=>s.startsWith('http'));
		const cdn=imgs.filter(s=>/126\.net|127\.net|dingyue|nos\./.test(s));
		return JSON.stringify({coverImgs:imgs.slice(0,4), coverCdn:cdn.length});
	}`); e == nil && v != nil {
		t.Logf("✅ 封面状态: %s", v.Value.Str())
	}

	if realPublish {
		t.Logf("✅✅ 真网易号【真发成功】:封面+%d插图 URL=%s steps=%v", len(inline), res.URL, steps)
	} else {
		t.Logf("✅ 真网易号 dry-run 通过(未真发):封面+%d插图 steps=%v post=%s", len(inline), steps, res.PlatformPostID)
	}
}

// reportBodyStructure 自适应找到正文编辑器(iframe 或裸 contenteditable)并 dump 结构核验
// (h2/strong/ul/img 计数 + ## / ** / ![ 字面残留计数,后者应为 0)。
func reportBodyStructure(t *testing.T, page *rod.Page) {
	t.Helper()
	// 先 iframe 编辑器(正文 = iframe 内 document.body)。
	for _, sel := range iframeEditorCandidates {
		if ifr, e := page.Timeout(2 * time.Second).Element(sel); e == nil {
			if fr, e2 := ifr.Frame(); e2 == nil {
				if v, e3 := fr.Eval(`() => { const b=document.body; const t=b.innerText||''; return JSON.stringify({h2h3:b.querySelectorAll('h1,h2,h3').length, strong:b.querySelectorAll('strong,b').length, ul:b.querySelectorAll('ul,ol').length, img:b.querySelectorAll('img').length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length, rawImgSyntax:(t.match(/!\[/g)||[]).length}); }`); e3 == nil {
					t.Logf("✅ 正文结构核验(iframe %s): %s", sel, v.Value.Str())
					return
				}
			}
		}
	}
	// 再裸 contenteditable(在候选里找首个可见编辑器,就地统计)。
	// Draft.js 不用语义标签:标题/加粗渲染成带样式 div/span,故同时统计语义标签与
	// "Draft header/bold 样式块",并 dump innerHTML 片段供人工核对排版。
	if v, e := page.Eval(`(cands) => {
		for (const s of cands) {
			const ed = document.querySelector(s);
			if (ed && ed.offsetParent !== null) {
				const t = ed.innerText || '';
				const draftHdr = ed.querySelectorAll('[class*=header],[data-block][class*=Header],h1,h2,h3').length;
				const boldish = [...ed.querySelectorAll('span,b,strong')].filter(e=>{const w=getComputedStyle(e).fontWeight; return e.tagName==='B'||e.tagName==='STRONG'||parseInt(w)>=600||w==='bold';}).length;
				return s + ' => ' + JSON.stringify({h2h3:ed.querySelectorAll('h1,h2,h3').length, draftHdr, strong:ed.querySelectorAll('strong,b').length, boldish, ul:ed.querySelectorAll('ul,ol').length, li:ed.querySelectorAll('li').length, img:ed.querySelectorAll('img').length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length, rawImgSyntax:(t.match(/!\[/g)||[]).length, html:ed.innerHTML.replace(/\s+/g,' ').slice(0,700)});
			}
		}
		return '(未找到正文编辑器)';
	}`, inPageEditorCandidates); e == nil {
		t.Logf("✅ 正文结构核验(contenteditable): %s", v.Value.Str())
	}
}
