package bilibili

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
	"github.com/yuanxujie/geo-system/internal/domain/platform/captchaocr"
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
//	$env:BILIBILI_LOGIN="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliSmoke_InteractiveLogin ./internal/domain/platform/bilibili/ -timeout 400s
//
// 会弹出有头 Chrome → 你手动登录 B站(扫码/账密)→ 程序自动检测登录成功 → 跑 dry-run
// (填标题/上传封面/上传插图,真传到图床,但**不点最终投稿**)→ 校准真站 selector。
// 登录成功后会把登录态存成 %TEMP%\bilibili-cookie.json,下次可设 BILIBILI_COOKIE 复用。
// 未设 BILIBILI_LOGIN=1 时跳过(避免 CI 卡在等登录)。
func TestBilibiliSmoke_InteractiveLogin(t *testing.T) {
	if os.Getenv("BILIBILI_LOGIN") != "1" {
		t.Skip("未设 BILIBILI_LOGIN=1,跳过交互式登录 smoke")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	cover, inline := smokeDownloadImages(t, ctx)

	// 交互式登录必须有头(无头没法手动扫码/输账密)。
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
func TestBilibiliSmoke_RealAccount(t *testing.T) {
	v := strings.TrimSpace(os.Getenv("BILIBILI_COOKIE"))
	if v == "" {
		t.Skip("未设 BILIBILI_COOKIE,跳过 cookie 直连 smoke(想直接登录请用 TestBilibiliSmoke_InteractiveLogin)")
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

	headless := os.Getenv("BILIBILI_SMOKE_HEADLESS") == "1"
	_, page, cleanup := launchSmokeBrowser(t, bin, headless)
	defer cleanup()

	smokeDryRunAndReport(t, ctx, page, cover, inline, cookies)
}

// TestBilibiliSmoke_InteractivePublish 交互式真发:填好稿→点发布→**等你在浏览器里手动
// 完成图片验证码并点确定**→检测发布成功+抓 read/cv 链接。
//
//	$env:BILIBILI_INTERACTIVE_PUBLISH="1"; $env:BILIBILI_COOKIE="...\bilibili-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliSmoke_InteractivePublish ./internal/domain/platform/bilibili/ -timeout 380s
//
// B站专栏发布会弹**字符图片验证码**(反自动化),全自动发布会被 ErrCaptcha 挡;本测试走交互式:
// 程序填好稿+点发布后暂停,你在弹出的浏览器里读图填验证码点确定,程序检测成功后抓链接。
func TestBilibiliSmoke_InteractivePublish(t *testing.T) {
	if os.Getenv("BILIBILI_INTERACTIVE_PUBLISH") != "1" {
		t.Skip("未设 BILIBILI_INTERACTIVE_PUBLISH=1,跳过交互式真发")
	}
	v := strings.TrimSpace(os.Getenv("BILIBILI_COOKIE"))
	if v == "" {
		t.Skip("需 BILIBILI_COOKIE")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("无浏览器")
	}
	raw, err := os.ReadFile(v)
	if err != nil {
		t.Fatalf("读 cookie: %v", err)
	}
	cookies, err := platform.ParseCookieInput(raw)
	if err != nil {
		t.Fatalf("解析 cookie: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	cover, inline := smokeDownloadImages(t, ctx)
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 交互式必须有头
	defer cleanup()
	page = page.Context(ctx)

	// 装载验证码 OCR:字符码自动过,滑块/「请完成验证」由你在窗口手动完成(需 CGO=1 + onnxruntime 库)。
	var deps platform.Deps
	lib := os.Getenv("ONNXRUNTIME_LIB")
	if lib == "" {
		lib = `E:\Program Files\anaconda3\Lib\site-packages\onnxruntime\capi\onnxruntime.dll`
	}
	if eng, err := captchaocr.New(lib); err != nil {
		t.Logf("⚠️ 验证码 OCR 引擎未装载(%v) → 字符码也需你手动过", err)
	} else {
		defer eng.Close()
		deps.Captcha = eng
	}
	p := New(deps)
	article := &platform.Article{
		Title:          realArticleTitle,
		Content:        weaveInlineImages(loadArticleMD(), realInlineURLs),
		CoverLocalPath: cover,
		InlineImages:   inline,
	}
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "interactive", Cookies: cookies}

	// 1) 先 dry-run 填好稿(进编辑器+标题+正文),停在发布前。
	var steps []string
	if _, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: true,
		OnStep: func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
	}); err != nil {
		t.Fatalf("填稿(dry-run)失败: %v", err)
	}

	// 2) 重新拿编辑器 frame,精确点"发布"。
	frame := p.findEditorFrame(page)
	if frame == nil {
		t.Fatalf("填稿后找不到编辑器 frame")
	}
	if res, err := frame.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return 'no'; b.setAttribute('data-geo-pub','1'); return 'ok'; }`); err != nil || res == nil || res.Value.Str() != "ok" {
		t.Fatalf("没找到发布按钮: %v", err)
	}
	if el, e := frame.Timeout(4 * time.Second).Element(`[data-geo-pub="1"]`); e == nil {
		_ = el.ScrollIntoView()
		_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
	}

	t.Log("======================================================================")
	t.Log(">>> 已点【发布】,B站弹出了图片验证码。")
	t.Log(">>> 请在浏览器窗口里读图、输入验证码、点【确定】完成发布。")
	t.Log(">>> 我在等发布成功(最多 4 分钟)...")
	t.Log("======================================================================")

	// 3) 轮询发布成功(验证码解完后)+ 抓 read/cv 链接。
	deadline := time.Now().Add(4 * time.Minute)
	url, success := "", false
	for time.Now().Before(deadline) {
		if u := p.findReadCVLink(page, frame); u != "" {
			url, success = u, true
			break
		}
		if has, _, _ := page.HasR("*", `发布成功|投稿成功|提交成功|审核中|正在审核`); has {
			success = true
			break
		}
		if has, _, _ := frame.HasR("*", `发布成功|投稿成功|提交成功|审核中|正在审核`); has {
			success = true
			break
		}
		if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "member.bilibili.com") && !strings.Contains(info.URL, "new-edit") {
			success = true
			break
		}
		time.Sleep(2 * time.Second)
	}

	shot := filepath.Join(os.TempDir(), "bilibili_published.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("截图: %s", shot)
	}
	if !success {
		t.Fatalf("等发布成功超时(验证码没解完?或发布被拒)。截图见 %s", shot)
	}
	if url == "" {
		url = p.extractArticleURL(page, realArticleTitle)
	}
	t.Logf("✅✅ B站专栏【真发成功】URL=%s steps=%v", url, steps)
}

// ── 共用辅助 ────────────────────────────────────────────────────────────

// weaveInlineImages 把图片 URL 作为独立图片行(`![](url)`)织进 markdown 正文(每隔 2 段插一张,
// 余下追加末尾),让 publisher 的 splitBodySegments 切出图片块走工具栏上传,真站校验内联图链路。
func weaveInlineImages(md string, urls []string) string {
	if len(urls) == 0 {
		return md
	}
	paras := strings.Split(md, "\n\n")
	out := make([]string, 0, len(paras)+len(urls))
	ui := 0
	for i, para := range paras {
		out = append(out, para)
		if ui < len(urls) && i%2 == 1 {
			out = append(out, fmt.Sprintf("![配图%d](%s)", ui+1, urls[ui]))
			ui++
		}
	}
	for ; ui < len(urls); ui++ {
		out = append(out, fmt.Sprintf("![配图%d](%s)", ui+1, urls[ui]))
	}
	return strings.Join(out, "\n\n")
}

// smokeDownloadImages 真去 yxjai.cn 下封面+插图到本地 tmp。
func smokeDownloadImages(t *testing.T, ctx context.Context) (cover string, inline map[string]string) {
	t.Helper()
	tmp := t.TempDir()
	allURLs := append([]string{realCoverURL}, realInlineURLs...)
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
	cover = byURL[realCoverURL]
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

// waitManualLogin 打开 homeURL,等用户在有头浏览器里手动登录,轮询到离开 passport
// 且回到 member.bilibili.com 创作中心后即判定登录成功。
func waitManualLogin(t *testing.T, ctx context.Context, page *rod.Page, homeURL string, timeout time.Duration) error {
	t.Helper()
	t.Logf(">>> 浏览器窗口已弹出,请在里面登录 B站(扫码或账密)。登录成功后会自动继续,最多等 %s ...", timeout)
	if err := page.Navigate(homeURL); err != nil {
		return fmt.Errorf("打开登录页失败: %w", err)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		info, err := page.Info()
		if err != nil || info == nil {
			continue
		}
		u := info.URL
		if u == "" {
			continue
		}
		if strings.Contains(u, "passport") || strings.Contains(u, "/login") {
			continue // 还在登录页
		}
		if strings.Contains(u, "member.bilibili.com") {
			t.Logf("检测到已登录: %s", u)
			return nil
		}
	}
	return fmt.Errorf("等待登录超时(%s)", timeout)
}

// collectAndSaveCookies 登录成功后导出登录态到 %TEMP%\bilibili-cookie.json,便于下次复用。
func collectAndSaveCookies(t *testing.T, page *rod.Page) {
	t.Helper()
	cks, err := page.Cookies([]string{})
	if err != nil {
		t.Logf("收集 cookie 失败(不影响本次): %v", err)
		return
	}
	bundle := platform.CookieBundle{Domain: "bilibili.com"}
	for _, c := range cks {
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain,
			Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	path := filepath.Join(os.TempDir(), "bilibili-cookie.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Logf("保存 cookie 失败: %v", err)
		return
	}
	t.Logf("已保存登录态(%d cookies)到 %s — 下次可设 $env:BILIBILI_COOKIE=\"%s\" 免登录复用", len(bundle.Cookies), path, path)
}

// smokeDryRunAndReport 跑 dry-run 发文(到投稿前停),存截图并报告。
func smokeDryRunAndReport(t *testing.T, ctx context.Context, page *rod.Page, cover string, inline map[string]string, cookies platform.CookieBundle) {
	t.Helper()
	realPublish := os.Getenv("BILIBILI_REAL_PUBLISH") == "1"
	// 真发会弹 gaia 字符验证码 → 装载本地 OCR 引擎自动过码(dry-run 不发布不触发,无需)。
	// 需 CGO=1 编译(captchaocr 真实现);ONNXRUNTIME_LIB 指向 onnxruntime 共享库(默认本机 Anaconda)。
	var deps platform.Deps
	if realPublish {
		lib := os.Getenv("ONNXRUNTIME_LIB")
		if lib == "" {
			lib = `E:\Program Files\anaconda3\Lib\site-packages\onnxruntime\capi\onnxruntime.dll`
		}
		if eng, err := captchaocr.New(lib); err != nil {
			t.Logf("⚠️ 验证码 OCR 引擎构造失败(%v) → 真发遇验证码将回落人工(需 CGO=1 + onnxruntime 库)", err)
		} else {
			defer eng.Close()
			deps.Captcha = eng
			t.Logf("已装载验证码 OCR 引擎(onnxruntime=%s)", lib)
		}
	}
	p := New(deps) // 真实默认 EditorURL/HomeURL
	// 把真实插图作为**独立图片行**织进正文(测试.md 本身纯文字无图)→ splitBodySegments 切出图片块
	// → 走工具栏上传,真站校验内联图链路;InlineImages 已把这些 URL 映射到本地文件。
	content := weaveInlineImages(loadArticleMD(), realInlineURLs)
	article := &platform.Article{
		Title:          realArticleTitle,
		Content:        content,
		CoverLocalPath: cover,
		InlineImages:   inline,
		Keywords:       []string{"GEO", "保定", "AI测评"},
	}
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "smoke", Cookies: cookies}

	if realPublish {
		t.Log("⚠️ BILIBILI_REAL_PUBLISH=1 — 这是真发!会真的投稿一篇专栏文章到 B站")
	} else {
		t.Log("dry-run 模式(到投稿前停);要真发请设 BILIBILI_REAL_PUBLISH=1")
	}
	var steps []string
	res, runErr := p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: !realPublish,
		OnStep: func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
	})

	shotPath := filepath.Join(os.TempDir(), "bilibili_smoke.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("已存截图: %s", shotPath)
	}

	if runErr != nil {
		t.Fatalf("dry-run 失败(steps=%v): %v\n截图见 %s — 多半是真站 selector 漂移,按截图修 publisher.go 选择器", steps, runErr, shotPath)
	}

	// 核验真编辑器正文排版(用户关心:别漏 ## / ** 字面,标题/加粗/列表要在)+ **内联图真插入**。
	// 正文在 york-editor iframe 内。
	for _, ifr := range func() []*rod.Element { e, _ := page.Elements("iframe"); return e }() {
		s, _ := ifr.Attribute("src")
		if s == nil || !strings.Contains(*s, "york/read-editor") {
			continue
		}
		fr, e := ifr.Frame()
		if e != nil {
			break
		}
		v, e2 := fr.Eval(`() => { const b=document.querySelector('.ProseMirror'); if(!b) return '(没找到ProseMirror)'; const t=b.innerText||''; return JSON.stringify({h2h3:b.querySelectorAll('h1,h2,h3').length, strong:b.querySelectorAll('strong,b').length, ul:b.querySelectorAll('ul,ol').length, img:b.querySelectorAll('img').length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length}); }`)
		if e2 != nil || v == nil {
			break
		}
		t.Logf("✅ 真编辑器正文结构核验: %s", v.Value.Str())
		// 内联图断言:正文织入了 len(inline) 张图,ProseMirror 应至少有这么多 <img>(真站上传成功才有)。
		if imgN, e3 := fr.Eval(`() => document.querySelectorAll('.ProseMirror img').length`); e3 == nil && imgN != nil {
			got := imgN.Value.Int()
			if got < len(inline) {
				t.Errorf("❌ 内联图未全部上传:织入 %d 张,正文仅 %d 张 <img>(真站工具栏上传/文件框拦截可能没接住,看截图 %s)", len(inline), got, shotPath)
			} else {
				t.Logf("✅ 内联图真站上传成功:正文 %d 张 <img>(织入 %d 张)", got, len(inline))
			}
		}
		break
	}

	if realPublish {
		t.Logf("✅✅ 真 B站【真发成功】:封面+%d插图 URL=%s steps=%v", len(inline), res.URL, steps)
	} else {
		t.Logf("✅ 真 B站 dry-run 通过(未真发):封面+%d插图 steps=%v post=%s", len(inline), steps, res.PlatformPostID)
	}
}
