package jianshu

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
//	$env:JIANSHU_LOGIN="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestJianshuSmoke_InteractiveLogin ./internal/domain/platform/jianshu/ -timeout 400s
//
// 会弹出有头 Chrome → 你手动登录简书 → 程序自动检测离开 /sign_in → 跑 dry-run(填标题/
// 正文/3 插图,真传到图床,但**不点最终发布**)→ 校准真站 selector。登录成功后会把登录态
// 存成 %TEMP%\jianshu-cookie.json,下次可设 JIANSHU_COOKIE 复用。
func TestJianshuSmoke_InteractiveLogin(t *testing.T) {
	if os.Getenv("JIANSHU_LOGIN") != "1" {
		t.Skip("未设 JIANSHU_LOGIN=1,跳过交互式登录 smoke")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	inline := smokeDownloadInline(t, ctx)

	// 交互式登录必须有头(无头没法手动扫码/输账密)。
	_, page, cleanup := launchSmokeBrowser(t, bin, false)
	defer cleanup()

	if err := waitManualLogin(t, ctx, page, defaultHomeURL, 5*time.Minute); err != nil {
		t.Fatalf("等待登录失败: %v", err)
	}
	collectAndSaveCookies(t, page)

	// 登录态已在浏览器上下文里,account 不带 cookie。
	smokeDryRunAndReport(t, ctx, page, inline, platform.CookieBundle{})
}

// ── 真账号 smoke:cookie 直连(若你已有导出的 cookie) ────────────────────────
func TestJianshuSmoke_RealAccount(t *testing.T) {
	v := strings.TrimSpace(os.Getenv("JIANSHU_COOKIE"))
	if v == "" {
		t.Skip("未设 JIANSHU_COOKIE,跳过 cookie 直连 smoke(想直接登录请用 TestJianshuSmoke_InteractiveLogin)")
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
	inline := smokeDownloadInline(t, ctx)

	headless := os.Getenv("JIANSHU_SMOKE_HEADLESS") == "1"
	_, page, cleanup := launchSmokeBrowser(t, bin, headless)
	defer cleanup()

	smokeDryRunAndReport(t, ctx, page, inline, cookies)
}

// ── 共用辅助 ────────────────────────────────────────────────────────────

// smokeDownloadInline 真去 yxjai.cn 下 3 张插图到本地 tmp,返回 原URL→本地路径 映射。
func smokeDownloadInline(t *testing.T, ctx context.Context) map[string]string {
	t.Helper()
	tmp := t.TempDir()
	imgs, failures, err := browserkit.DownloadImagesV2(ctx, tmp, realInlineURLs)
	if err != nil {
		t.Fatalf("下载网络图失败: %v", err)
	}
	for _, f := range failures {
		t.Logf("下载失败 %s: %s", f.URL, f.Reason)
	}
	inline := map[string]string{}
	for _, im := range imgs {
		inline[im.OriginalURL] = im.LocalPath
	}
	if len(inline) == 0 {
		t.Fatalf("插图一张都没下来,无法 smoke(检查是否联网到 yxjai.cn)")
	}
	return inline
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

// jianshuAuthCookieNames 简书**登录后才会种**的 auth cookie:只认 `remember_user_token`
// (Devise「记住我」持久令牌,登录态强信号)。⚠️ 不要把 `_m7e_session_core`/`web_session`
// 当登录信号——它们给**匿名访客也设**,会让登录检测在用户还没登录时就误判(实测踩过)。
// 主信号是 DOM 内容(jianshuLoggedInDOM),cookie 仅作补充。
var jianshuAuthCookieNames = map[string]bool{
	"remember_user_token": true,
}

// waitManualLogin 打开 homeURL,等用户在有头浏览器里手动登录。
//
// ⚠️ 命门:简书 `/writer` 是 **hash 路由**,未登录时 URL 也停在 `/writer#/`(不会立刻把 URL
// 变成 /sign_in),所以**不能只看 URL 判已登录**——初始导航就会误判。改成看 **DOM 内容**:
// 创作中心/Kalamu 编辑器在场且没有登录表单,或出现 auth cookie。
func waitManualLogin(t *testing.T, ctx context.Context, page *rod.Page, homeURL string, timeout time.Duration) error {
	t.Helper()
	t.Logf(">>> 浏览器窗口已弹出,请在里面登录简书(短信验证码/扫码/账密均可)。登录成功后会自动继续,最多等 %s ...", timeout)
	if err := page.Navigate(homeURL); err != nil {
		return fmt.Errorf("打开登录页失败: %w", err)
	}
	deadline := time.Now().Add(timeout)
	lastDiag := time.Now()
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
		}
		// 信号 1:auth cookie 出现(remember_user_token 等)。
		if cks, err := page.Cookies([]string{}); err == nil {
			for _, c := range cks {
				if jianshuAuthCookieNames[c.Name] && strings.TrimSpace(c.Value) != "" {
					t.Logf("检测到已登录:auth cookie %q 已出现(共 %d cookies)", c.Name, len(cks))
					return nil
				}
			}
		}
		// 信号 2:页面出现「已登录」内容(创作中心/编辑器在场)且没有登录表单。
		if confirmed, _ := jianshuLoggedInDOM(page); confirmed {
			t.Logf("检测到已登录:创作中心/编辑器已在场")
			return nil
		}
		if time.Since(lastDiag) > 15*time.Second {
			u := ""
			if info, _ := page.Info(); info != nil {
				u = info.URL
			}
			t.Logf("仍未检测到登录(请在窗口里完成登录),当前 URL=%s", u)
			lastDiag = time.Now()
		}
	}
	return fmt.Errorf("等待登录超时(%s):未检测到创作中心/编辑器与 auth cookie", timeout)
}

// jianshuLoggedInDOM 判定当前页是否「已登录」:有 Kalamu 编辑器或创作中心标记,且没有登录
// 表单文案(简书 /writer 是 hash 路由,未登录 URL 也停 /writer#/,只能看 DOM 内容确认)。
func jianshuLoggedInDOM(page *rod.Page) (bool, error) {
	res, err := page.Eval(`() => {
		const t = (document.body && document.body.innerText || '');
		const hasEditor = !!document.querySelector('div.kalamu-area,[class*="kalamu"]');
		const loginForm = /扫码登录|短信登录|密码登录|注册简书|登录简书|使用手机号|找回密码|手机号登录/.test(t);
		const writerMark = hasEditor || /新建文章|我的文章|私密文章|写文章|个人设置|创作中心/.test(t);
		return writerMark && !loginForm;
	}`)
	if err != nil || res == nil {
		return false, err
	}
	return res.Value.Bool(), nil
}

// collectAndSaveCookies 登录成功后导出登录态到 %TEMP%\jianshu-cookie.json,便于下次复用。
func collectAndSaveCookies(t *testing.T, page *rod.Page) {
	t.Helper()
	cks, err := page.Cookies([]string{})
	if err != nil {
		t.Logf("收集 cookie 失败(不影响本次): %v", err)
		return
	}
	bundle := platform.CookieBundle{Domain: "jianshu.com"}
	for _, c := range cks {
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain,
			Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	path := filepath.Join(os.TempDir(), "jianshu-cookie.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Logf("保存 cookie 失败: %v", err)
		return
	}
	t.Logf("已保存登录态(%d cookies)到 %s — 下次可设 $env:JIANSHU_COOKIE=\"%s\" 免登录复用", len(bundle.Cookies), path, path)
}

// smokeDryRunAndReport 跑 dry-run 发文(到发布前停),核验真 Kalamu 正文结构,存截图并报告。
func smokeDryRunAndReport(t *testing.T, ctx context.Context, page *rod.Page, inline map[string]string, cookies platform.CookieBundle) {
	t.Helper()
	p := New(platform.Deps{}) // 真实默认 EditorURL/HomeURL

	// 正文用构造内容(内嵌 3 张图)以验证真站图床上传。
	var urls []string
	for _, u := range realInlineURLs {
		if _, ok := inline[u]; ok {
			urls = append(urls, u)
		}
	}
	article := &platform.Article{
		Title:        realArticleTitle,
		Content:      buildTestContent(urls),
		InlineImages: inline,
	}
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "smoke", Cookies: cookies}

	realPublish := os.Getenv("JIANSHU_REAL_PUBLISH") == "1"
	if realPublish {
		t.Log("⚠️ JIANSHU_REAL_PUBLISH=1 — 这是真发!会真的发布一篇文章到简书")
	} else {
		t.Log("dry-run 模式(到发布前停);要真发请设 JIANSHU_REAL_PUBLISH=1")
	}
	var steps []string
	res, runErr := p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: !realPublish,
		OnStep: func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
	})

	shotPath := filepath.Join(os.TempDir(), "jianshu_smoke.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("已存截图: %s", shotPath)
	}

	if runErr != nil {
		t.Fatalf("dry-run 失败(steps=%v): %v\n截图见 %s — 多半是真站 selector 漂移或 Kalamu 不认本模式,按截图修 publisher.go 或换 JIANSHU_BODY_MODE", steps, runErr, shotPath)
	}

	// 核验真 Kalamu 正文排版(别漏 ## / ** / ![ 字面,标题/加粗/图要在)。
	if v, e := page.Eval(`() => {
		const b=document.querySelector('div.kalamu-area'); if(!b) return '(no kalamu-area)';
		const t=b.innerText||'';
		return JSON.stringify({
			h1h2h3:b.querySelectorAll('h1,h2,h3').length,
			strong:b.querySelectorAll('strong,b').length,
			ul:b.querySelectorAll('ul,ol').length,
			img:b.querySelectorAll('img').length,
			cdnImg:[...b.querySelectorAll('img')].filter(im=>/jianshu\.io/i.test(im.getAttribute('src')||im.src||'')).length,
			rawHashes:(t.match(/##/g)||[]).length,
			rawStars:(t.match(/\*\*/g)||[]).length,
			rawImgSyntax:(t.match(/!\[/g)||[]).length
		});
	}`); e == nil && v != nil {
		t.Logf("✅ 真 Kalamu 正文结构核验: %s", v.Value.Str())
	}

	if realPublish {
		t.Logf("✅✅ 真简书【真发成功】:%d插图 URL=%s slug=%s steps=%v", len(inline), res.URL, res.PlatformPostID, steps)
	} else {
		t.Logf("✅ 真简书 dry-run 通过(未真发):%d插图 steps=%v post=%s", len(inline), steps, res.PlatformPostID)
	}
}
