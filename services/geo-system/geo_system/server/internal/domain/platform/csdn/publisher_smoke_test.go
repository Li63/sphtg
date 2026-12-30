package csdn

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
//	$env:CSDN_LOGIN="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestCsdnSmoke_InteractiveLogin ./internal/domain/platform/csdn/ -timeout 400s
//
// 会弹出有头 Chrome → 你手动登录 CSDN → 程序自动检测登录成功 → 跑 dry-run
// (填标题/正文/3 插图,真传到图床/填标签,但**不点最终发布**)→ 校准真站 selector。
// 登录成功后会把登录态存成 %TEMP%\csdn-cookie.json,下次可设 CSDN_COOKIE 复用。
// 未设 CSDN_LOGIN=1 时跳过(避免 CI 卡在等登录)。
func TestCsdnSmoke_InteractiveLogin(t *testing.T) {
	if os.Getenv("CSDN_LOGIN") != "1" {
		t.Skip("未设 CSDN_LOGIN=1,跳过交互式登录 smoke")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()

	inline := smokeDownloadInline(t, ctx)

	// 交互式登录必须有头(无头没法手动扫码/输账密)。
	browser, page, cleanup := launchSmokeBrowser(t, bin, false)
	defer cleanup()

	if err := waitManualLogin(t, ctx, page, defaultHomeURL, 5*time.Minute); err != nil {
		t.Fatalf("等待登录失败: %v", err)
	}
	collectAndSaveCookies(t, page)

	// 登录态已在浏览器上下文里,account 不带 cookie。
	smokeDryRunAndReport(t, ctx, page, inline, platform.CookieBundle{})
	_ = browser
}

// ── 真账号 smoke:cookie 直连(若你已有导出的 cookie) ────────────────────────
func TestCsdnSmoke_RealAccount(t *testing.T) {
	v := strings.TrimSpace(os.Getenv("CSDN_COOKIE"))
	if v == "" {
		t.Skip("未设 CSDN_COOKIE,跳过 cookie 直连 smoke(想直接登录请用 TestCsdnSmoke_InteractiveLogin)")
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

	headless := os.Getenv("CSDN_SMOKE_HEADLESS") == "1"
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

// csdnAuthCookieNames CSDN 登录后才会种的 auth cookie(未登录只有 c_*/dc_*/SESSION 等匿名
// cookie)。任一出现且非空即判定登录成功 —— 比看 URL/DOM 稳:CSDN 登录弹窗是 passport
// 的 **iframe**,URL 一直停在 mp.csdn.net,扫顶层 DOM 也看不到 iframe 里的弹窗。
var csdnAuthCookieNames = map[string]bool{
	"UserName": true, "UserToken": true, "UserNick": true,
	"UserInfo": true, "p-uid": true, "dc_user": true,
}

// waitManualLogin 打开 homeURL,等用户在有头浏览器里手动登录,**轮询 cookie 出现 auth
// cookie** 判定登录成功(绕开 iframe 弹窗/URL 不变的坑)。
func waitManualLogin(t *testing.T, ctx context.Context, page *rod.Page, homeURL string, timeout time.Duration) error {
	t.Helper()
	t.Logf(">>> 浏览器窗口已弹出,请在里面登录 CSDN(短信验证码/扫码/账密均可)。登录成功后会自动继续,最多等 %s ...", timeout)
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
		cks, err := page.Cookies([]string{})
		if err != nil {
			continue
		}
		for _, c := range cks {
			if csdnAuthCookieNames[c.Name] && strings.TrimSpace(c.Value) != "" {
				t.Logf("检测到已登录:auth cookie %q 已出现(共 %d cookies)", c.Name, len(cks))
				return nil
			}
		}
		// 每 ~15s dump 一次当前 cookie 名,万一 auth cookie 名变了便于诊断。
		if time.Since(lastDiag) > 15*time.Second {
			names := make([]string, 0, len(cks))
			for _, c := range cks {
				names = append(names, c.Name)
			}
			t.Logf("仍未检测到 auth cookie,当前 cookie 名:%s", strings.Join(names, ","))
			lastDiag = time.Now()
		}
	}
	return fmt.Errorf("等待登录超时(%s):未出现 auth cookie,可能没登录成功", timeout)
}

// collectAndSaveCookies 登录成功后导出登录态到 %TEMP%\csdn-cookie.json,便于下次复用。
func collectAndSaveCookies(t *testing.T, page *rod.Page) {
	t.Helper()
	cks, err := page.Cookies([]string{})
	if err != nil {
		t.Logf("收集 cookie 失败(不影响本次): %v", err)
		return
	}
	bundle := platform.CookieBundle{Domain: "csdn.net"}
	for _, c := range cks {
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain,
			Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	path := filepath.Join(os.TempDir(), "csdn-cookie.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Logf("保存 cookie 失败: %v", err)
		return
	}
	t.Logf("已保存登录态(%d cookies)到 %s — 下次可设 $env:CSDN_COOKIE=\"%s\" 免登录复用", len(bundle.Cookies), path, path)
}

// smokeDryRunAndReport 跑 dry-run 发文(到发布前停),存截图并报告。
func smokeDryRunAndReport(t *testing.T, ctx context.Context, page *rod.Page, inline map[string]string, cookies platform.CookieBundle) {
	t.Helper()
	p := New(platform.Deps{}) // 真实默认 EditorURL/HomeURL/ManageURL

	// 正文用构造内容(内嵌 3 张图)以验证真站图床上传 + 标签必填。
	var urls []string
	for _, u := range realInlineURLs {
		if _, ok := inline[u]; ok {
			urls = append(urls, u)
		}
	}
	article := &platform.Article{
		Title:        realArticleTitle,
		Content:      buildTestContent(urls),
		Summary:      realSummary,
		InlineImages: inline,
		Keywords:     realKeywords,
	}
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "smoke", Cookies: cookies}

	realPublish := os.Getenv("CSDN_REAL_PUBLISH") == "1"
	if realPublish {
		t.Log("⚠️ CSDN_REAL_PUBLISH=1 — 这是真发!会真的发布一篇文章到 CSDN")
	} else {
		t.Log("dry-run 模式(到发布前停);要真发请设 CSDN_REAL_PUBLISH=1")
	}
	var steps []string
	res, runErr := p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: !realPublish,
		OnStep: func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
	})

	shotPath := filepath.Join(os.TempDir(), "csdn_smoke.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("已存截图: %s", shotPath)
	}

	if runErr != nil {
		t.Fatalf("dry-run 失败(steps=%v): %v\n截图见 %s — 多半是真站 selector 漂移,按截图修 publisher.go 选择器", steps, runErr, shotPath)
	}

	// 摘要 + 正文结构核验只在 dry-run 做:真发后页面已离开编辑器跳到成功页,编辑器
	// iframe 不存在,**page.Element 无超时会死等到测试超时**(曾因此误判真发"失败")。
	if !realPublish {
		if v, e := page.Eval(`() => { const el=document.querySelector('textarea[placeholder*="摘要"]'); return el ? (el.value||'').slice(0,40) : "(无摘要框)"; }`); e == nil && v != nil {
			t.Logf("✅ 摘要框当前值(前40字): %q", v.Value.Str())
		}
		if ifr, e := page.Timeout(5 * time.Second).Element("iframe.cke_wysiwyg_frame"); e == nil {
			if fr, e2 := ifr.Frame(); e2 == nil {
				if v, e3 := fr.Eval(`() => { const b=document.body; const t=b.innerText||''; const all=[...b.querySelectorAll('img')]; const real=all.filter(x=>/csdnimg\.cn/.test((x.getAttribute('src')||x.src||'')+(x.getAttribute('data-cke-saved-src')||''))); return JSON.stringify({h2h3:b.querySelectorAll('h1,h2,h3').length, strong:b.querySelectorAll('strong,b').length, ul:b.querySelectorAll('ul,ol').length, realImg:real.length, totalImg:all.length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length, rawImgSyntax:(t.match(/!\[/g)||[]).length}); }`); e3 == nil {
					t.Logf("✅ 真CKEditor正文结构核验: %s", v.Value.Str())
				}
			}
		}
	}

	if realPublish {
		t.Logf("✅✅ 真 CSDN【真发成功】:%d插图 URL=%s steps=%v", len(inline), res.URL, steps)
	} else {
		t.Logf("✅ 真 CSDN dry-run 通过(未真发):%d插图 steps=%v post=%s", len(inline), steps, res.PlatformPostID)
	}
}
