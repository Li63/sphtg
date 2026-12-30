package sohu

import (
	"context"
	"encoding/json"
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

// loadArticleMD 优先读用户的 E:\yxj_geo\测试.md(反转义成干净 markdown),读不到则
// 用自带 3 图的测试正文(buildTestMarkdown,真发也能验证插图链路)。
func loadArticleMD() string {
	for _, p := range []string{`E:\yxj_geo\资料\测试.md`, `E:\yxj_geo\测试.md`} {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return unescapeMD(string(b))
		}
	}
	return buildTestMarkdown(realInlineURLs)
}

func unescapeMD(s string) string {
	r := strings.NewReplacer(
		`\#`, `#`, `\*`, `*`, `\[`, `[`, `\]`, `]`,
		`\(`, `(`, `\)`, `)`, `\~`, `~`, `\-`, `-`, "\\`", "`",
	)
	return r.Replace(s)
}

// ── 真账号 smoke:交互式登录(不用 cookie,直接在弹出的浏览器里登录) ──────────
//
// 运行(PowerShell):
//
//	$env:SOHU_LOGIN="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuSmoke_InteractiveLogin ./internal/domain/platform/sohu/ -timeout 400s
//
// 会弹出有头 Chrome → 你手动登录搜狐号 → 程序自动检测登录成功 → 跑 dry-run
// (填标题/上传封面/上传插图,真传到图床,但**不点最终发布**)→ 校准真站 selector。
// 登录成功后会把登录态存成 %TEMP%\sohu-cookie.json,下次可设 SOHU_COOKIE 复用。
func TestSohuSmoke_InteractiveLogin(t *testing.T) {
	if os.Getenv("SOHU_LOGIN") != "1" {
		t.Skip("未设 SOHU_LOGIN=1,跳过交互式登录 smoke")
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
func TestSohuSmoke_RealAccount(t *testing.T) {
	v := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if v == "" {
		t.Skip("未设 SOHU_COOKIE,跳过 cookie 直连 smoke(想直接登录请用 TestSohuSmoke_InteractiveLogin)")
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

	headless := os.Getenv("SOHU_SMOKE_HEADLESS") == "1"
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

// waitManualLogin 打开 homeURL,等用户在有头浏览器里手动登录,轮询到离开 passport
// 且回到 mp.sohu.com 后台即判定登录成功。
func waitManualLogin(t *testing.T, ctx context.Context, page *rod.Page, homeURL string, timeout time.Duration) error {
	t.Helper()
	t.Logf(">>> 浏览器窗口已弹出,请在里面登录搜狐号(扫码或账密)。登录成功后会自动继续,最多等 %s ...", timeout)
	if err := page.Navigate(homeURL); err != nil {
		return err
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
		if strings.Contains(u, "passport.sohu.com") || strings.Contains(u, "/login") {
			continue // 还在登录页
		}
		if strings.Contains(u, "mp.sohu.com") {
			t.Logf("检测到已登录: %s", u)
			return nil
		}
	}
	return context.DeadlineExceeded
}

// collectAndSaveCookies 登录成功后导出登录态到 %TEMP%\sohu-cookie.json,便于下次复用。
func collectAndSaveCookies(t *testing.T, page *rod.Page) {
	t.Helper()
	cks, err := page.Cookies([]string{})
	if err != nil {
		t.Logf("收集 cookie 失败(不影响本次): %v", err)
		return
	}
	bundle := platform.CookieBundle{Domain: "mp.sohu.com"}
	for _, c := range cks {
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain,
			Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	path := filepath.Join(os.TempDir(), "sohu-cookie.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Logf("保存 cookie 失败: %v", err)
		return
	}
	t.Logf("已保存登录态(%d cookies)到 %s — 下次可设 $env:SOHU_COOKIE=\"%s\" 免登录复用", len(bundle.Cookies), path, path)
}

// smokeDryRunAndReport 跑 dry-run 发文(到发布前停),存截图并报告;SOHU_REAL_PUBLISH=1 才真发。
func smokeDryRunAndReport(t *testing.T, ctx context.Context, page *rod.Page, cover string, inline map[string]string, cookies platform.CookieBundle) {
	t.Helper()
	p := New(platform.Deps{}) // 真实默认 EditorURL/HomeURL/ManageURL
	article := &platform.Article{
		Title:          realArticleTitle,
		Summary:        realArticleSummary,
		Content:        loadArticleMD(),
		CoverLocalPath: cover,
		InlineImages:   inline,
	}
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "smoke", Cookies: cookies}

	realPublish := os.Getenv("SOHU_REAL_PUBLISH") == "1"
	if realPublish {
		t.Log("⚠️ SOHU_REAL_PUBLISH=1 — 这是真发!会真的发布一篇文章到搜狐号")
	} else {
		t.Log("dry-run 模式(到发布前停);要真发请设 SOHU_REAL_PUBLISH=1")
	}
	var steps []string
	res, runErr := p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: !realPublish,
		OnStep: func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
	})

	shotPath := filepath.Join(os.TempDir(), "sohu_smoke.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("已存截图: %s", shotPath)
	}

	if runErr != nil {
		t.Fatalf("dry-run 失败(steps=%v): %v\n截图见 %s — 多半是真站 selector 漂移,按截图修 publisher.go 选择器", steps, runErr, shotPath)
	}

	// 核验真 Quill 正文排版(用户关心:别漏 ## / ** / ![ 字面,标题/加粗/图要在)。
	if v, e := page.Eval(`() => { const b=document.querySelector('.ql-editor'); if(!b) return '{}'; const t=b.innerText||''; return JSON.stringify({h2h3:b.querySelectorAll('h1,h2,h3').length, strong:b.querySelectorAll('strong,b').length, ul:b.querySelectorAll('ul,ol').length, img:b.querySelectorAll('img').length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length, rawImgSyntax:(t.match(/!\[/g)||[]).length}); }`); e == nil {
		t.Logf("✅ 真Quill正文结构核验: %s", v.Value.Str())
	}

	if realPublish {
		t.Logf("✅✅ 真搜狐号【真发成功】:封面+%d插图 URL=%s steps=%v", len(inline), res.URL, steps)
	} else {
		t.Logf("✅ 真搜狐号 dry-run 通过(未真发):封面+%d插图 steps=%v post=%s", len(inline), steps, res.PlatformPostID)
	}
}
