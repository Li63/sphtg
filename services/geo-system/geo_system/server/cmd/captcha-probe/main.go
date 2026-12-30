// captcha-probe — 豆包 captcha 救援机制本地 PoC。
//
// 验证假设:扫码完成的豆包账号,在 chromium 里发首条 prompt 触发 captcha 后,
// 客户手动拖滑块通过 → 系统能 collectCookies 拿到带"已通过"通行证的状态 →
// 复用这份状态能正常跑后续询问。
//
// 这是写 portal 端 input 转发完整实现之前的最小验证 — 验证通过再投入 400+ 行代码。
//
// 使用(最简,从零开始):
//
//	go run ./cmd/captcha-probe --proxy "http://user:pass@1.2.3.4:5678"
//
// 工具会:
//  1. 启动 **headed**(非 headless) chromium,代理走给定 proxy
//  2. Navigate 到豆包主页
//  3. **等你在 chromium 窗口里手动扫码登录**(点页面"登录"按钮 → 手机豆包 App 扫码)
//  4. 检测到登录 → 自动输入 prompt "你好" 并发送
//  5. 如果触发 captcha → 等你在 chromium 窗口里手动拖滑块通过
//  6. 收到流式答复 → 导出新 CookieBundle(JSON 打到 stdout)
//
// 可选:已经有 cookies 的话跳过扫码:
//
//	go run ./cmd/captcha-probe \
//	  --proxy "http://user:pass@1.2.3.4:5678" \
//	  --cookies-file "doubao-cookies.json" \
//	  --prompt "你好"
//
// cookies-file 是 platform.CookieBundle 的 JSON 格式,字段跟 DB 里 cookies_cipher
// 解密后内容一致。注入失败/cookies 过期会自动 fallback 到扫码登录路径。
//
// 退出方式:成功取到答复 → 自动退出;或者 Ctrl+C 中断 + 强制导出当前 cookies。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func main() {
	var (
		proxyURL    string
		cookiesFile string
		prompt      string
		maxWait     time.Duration
		loginWait   time.Duration
	)
	flag.StringVar(&proxyURL, "proxy", "", "代理 URL,形如 http://user:pass@ip:port(必填)")
	flag.StringVar(&cookiesFile, "cookies-file", "", "可选:已有的 platform.CookieBundle JSON 路径。不传 = 直接在 chromium 窗口手动扫码登录")
	flag.StringVar(&prompt, "prompt", "你好,请简单介绍一下自己", "发给豆包的测试 prompt")
	flag.DurationVar(&maxWait, "max-wait", 30*time.Minute, "captcha 阶段最长等待时间(给用户拖滑块的时间)")
	flag.DurationVar(&loginWait, "login-wait", 10*time.Minute, "扫码阶段最长等待时间")
	flag.Parse()

	if proxyURL == "" {
		fmt.Fprintln(os.Stderr, "--proxy 必填,用 --help 看说明")
		os.Exit(2)
	}

	var bundle platform.CookieBundle
	if cookiesFile != "" {
		b, err := loadCookieBundle(cookiesFile)
		if err != nil {
			fail("加载 cookies 文件失败: %v", err)
		}
		bundle = b
		log("Cookies 已加载: %d 条 cookies, localStorage %d 项, sessionStorage %d 项",
			len(bundle.Cookies), len(bundle.LocalStorage), len(bundle.SessionStorage))
	} else {
		log("未传 --cookies-file,将在 chromium 窗口里让你手动扫码登录豆包")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// 启动 headed chromium(用户能亲眼看到画面 + 手动拖滑块)。
	// 走跟生产相同的 stealth 注入 + UA 等指纹,只是 Headless=false。
	clean, user, pass := splitProxyAuth(proxyURL)
	l := launcher.New().
		Headless(false). // 关键 — 让用户看到 chromium 窗口
		NoSandbox(true).
		Set("disable-blink-features", "AutomationControlled")
	if clean != "" {
		l = l.Proxy(clean)
	}
	wsURL, err := l.Launch()
	if err != nil {
		fail("启动 chromium 失败: %v", err)
	}
	browser := rod.New().ControlURL(wsURL)
	if err := browser.Connect(); err != nil {
		fail("connect chromium 失败: %v", err)
	}
	defer func() { _ = browser.Close() }()

	// 代理 basic auth 走 CDP Fetch.continueWithAuth(跟 infra/browser 同一套机制)
	if user != "" {
		browser.EnableDomain("", &proto.FetchEnable{
			HandleAuthRequests: true,
			Patterns:           []*proto.FetchRequestPattern{{URLPattern: "*"}},
		})
		go browser.EachEvent(
			func(e *proto.FetchAuthRequired) {
				_ = proto.FetchContinueWithAuth{
					RequestID: e.RequestID,
					AuthChallengeResponse: &proto.FetchAuthChallengeResponse{
						Response: proto.FetchAuthChallengeResponseResponseProvideCredentials,
						Username: user,
						Password: pass,
					},
				}.Call(browser)
			},
			func(e *proto.FetchRequestPaused) {
				_ = proto.FetchContinueRequest{RequestID: e.RequestID}.Call(browser)
			},
		)()
	}

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		fail("new page: %v", err)
	}
	// 视口 + UA(跟生产一致的指纹)
	_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: 1366, Height: 768, DeviceScaleFactor: 1})
	_ = page.SetUserAgent(&proto.NetworkSetUserAgentOverride{
		UserAgent:      "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		AcceptLanguage: "zh-CN,zh;q=0.9",
		Platform:       "Win32",
	})
	if err := prober.InjectStealth(page); err != nil {
		fail("inject stealth: %v", err)
	}

	// 有 cookies 就先注入(免扫码);没有就走扫码路径
	hasCookies := len(bundle.Cookies) > 0 || len(bundle.LocalStorage) > 0
	if hasCookies {
		if err := prober.ApplyCookies(page, bundle); err != nil {
			fail("apply cookies: %v", err)
		}
	}

	// Navigate 到豆包主页
	log("Navigate https://www.doubao.com/chat ...")
	if err := page.Context(ctx).Navigate("https://www.doubao.com/chat"); err != nil {
		fail("navigate: %v", err)
	}
	_ = page.WaitLoad()
	time.Sleep(2 * time.Second)

	// 注入 localStorage + sessionStorage(必须在 navigate 之后,storage 是 origin-scoped)
	if hasCookies {
		if len(bundle.LocalStorage) > 0 {
			_ = prober.ApplyLocalStorage(page, bundle.LocalStorage)
		}
		if len(bundle.SessionStorage) > 0 {
			_ = prober.ApplySessionStorage(page, bundle.SessionStorage)
		}
		if len(bundle.LocalStorage) > 0 || len(bundle.SessionStorage) > 0 {
			log("Reload 让 SPA 重新初始化 auth ...")
			if err := page.Reload(); err != nil {
				fail("reload: %v", err)
			}
			_ = page.WaitLoad()
			time.Sleep(2 * time.Second)
		}
	}

	// 登录态判定逻辑:
	//   - 没传 cookies → **强制走扫码路径**,不依赖 DSL 自动判定
	//     (豆包匿名用户也能看到 textarea,DSL 会误报"已登录",所以这里硬走扫码)
	//   - 传了 cookies → 先用 DSL 判,通过则跳过扫码;失败 fallback 扫码
	loginCheckCfg := doubaoLoginCheck()
	needLogin := !hasCookies
	if hasCookies {
		needLogin = !prober.EvalLoginCheck(page, loginCheckCfg)
		if needLogin {
			log("⚠ 已注入 cookies 但仍判为未登录,fallback 扫码路径")
		}
	}

	if needLogin {
		// 主动跑豆包的 LoginPrepareSteps:点页面"登录"按钮 → 弹二维码 modal,
		// 用户不用自己找登录入口,打开 chromium 直接看到二维码扫即可。
		// 步骤跟 seed.go::buildDoubaoRule 的 loginPrep 完全一致。
		log("============================================================")
		log("主动弹出豆包登录 modal,请在 chromium 窗口扫码 ...")
		log("============================================================")
		prepSteps := []rule.PrepareStep{
			{Action: "click", Selector: `button[class*="login-btn-header"]`},
			{Action: "wait_ms", Value: 800},
			{Action: "click_by_text", Texts: []string{"登录", "登入"}},
			{Action: "wait_ms", Value: 1200},
		}
		for _, step := range prepSteps {
			if err := prober.RunPrepareStep(ctx, page, step); err != nil {
				// prepare 失败不致命 — 可能页面布局有变,但用户仍能手动点登录按钮
				log("prepare 步骤失败(可忽略,自己点登录也行): %v", err)
			}
		}

		log("等扫码登录(最长 %s),工具每 1s 检查一次登录态 ...", loginWait)
		if err := waitForLogin(ctx, page, loginCheckCfg, loginWait); err != nil {
			fail("等扫码登录失败: %v", err)
		}
		log("✅ 检测到已登录,等 SPA 渲染完整 ...")
		// 登录后豆包会关 modal + 渲染聊天主页,给它点时间
		time.Sleep(3 * time.Second)
	}

	cur := currentURL(page)
	log("当前 URL: %s", cur)

	// 查输入框
	log("查输入框 ...")
	inputSels := []string{
		"textarea.semi-input-textarea",
		`textarea[placeholder*="发消息"]`,
		`textarea[placeholder*="发送消息"]`,
		"textarea",
	}
	var inputEl *rod.Element
	for _, sel := range inputSels {
		el, err := page.Timeout(5 * time.Second).Element(sel)
		if err == nil && el != nil {
			inputEl = el
			log("命中输入框 selector: %s", sel)
			break
		}
	}
	if inputEl == nil {
		fail("找不到豆包输入框 — 主页可能还在加载或被 captcha 挡住")
	}

	// 输入 prompt + 发送
	log("输入 prompt: %s", prompt)
	if err := inputEl.Input(prompt); err != nil {
		fail("输入 prompt 失败: %v", err)
	}
	time.Sleep(800 * time.Millisecond)
	log("发送(回车) ...")
	if err := page.Keyboard.Type(input.Enter); err != nil {
		fail("回车发送失败: %v", err)
	}

	// 监视循环
	log("============================================================")
	log("现在请在 chromium 窗口里操作:")
	log("  - 如果出现 captcha 滑块,请手动拖动通过")
	log("  - 如果没出 captcha,等流式回复出完即可")
	log("最长等 %s,Ctrl+C 中断", maxWait)
	log("============================================================")

	deadline := time.Now().Add(maxWait)
	captchaSels := []string{
		".vc-captcha-verify-visibility", ".captcha_verify_bar",
		".vc-captcha-verify-img-prompt", ".captcha-prompt-bar",
		`[class*="vc-captcha"]`, `[class*="captcha_verify"]`,
	}
	respSels := []string{
		`[data-target-id="message-box-target-id"]`,
		`.md-box-root`, `div[data-message-id]`,
		`[data-testid="receive_message"]`,
		`div[class*="receive_message"]`,
	}
	sawCaptcha := false
	lastReportedLen := 0
	stableSince := time.Time{}
	// stableFor=10s + minLen=100 防之前 4s/30 导致流式开头几十字就被截断的问题。
	// 豆包流式正常输出 50-300 字/秒,完整答复 200-2000 字,稳定 10s 才能可靠判完成。
	const stableFor = 10 * time.Second
	const minLen = 100

	tick := time.NewTicker(800 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			log("中断,导出当前 cookies ...")
			dumpBundle(page)
			return
		case <-tick.C:
		}

		if time.Now().After(deadline) {
			log("超过最长等待时间,放弃")
			break
		}

		// captcha 检测
		hasCaptcha := false
		for _, sel := range captchaSels {
			if has, _, _ := page.Has(sel); has {
				hasCaptcha = true
				break
			}
		}
		if hasCaptcha && !sawCaptcha {
			sawCaptcha = true
			log("⚠ 检测到 captcha — 请在 chromium 窗口手动拖滑块通过")
		}
		if !hasCaptcha && sawCaptcha {
			log("✅ Captcha 已通过(selector 消失)")
			sawCaptcha = false
		}

		// 答复文本长度
		l := readMaxRespLen(page, respSels)
		if l > 0 && l != lastReportedLen {
			// 长度变化时重置稳定计时,但不每次都 log(避免刷屏)
			if l > lastReportedLen+50 || l < lastReportedLen {
				log("流式答复: %d 字符(增长中)", l)
			}
			lastReportedLen = l
			stableSince = time.Time{}
		}
		// 连续 stableFor 不变 + 长度达标 → 视为完成
		if l >= minLen {
			if stableSince.IsZero() {
				stableSince = time.Now()
				log("内容达标(%d 字符),开始 %s 稳定计时 — 不再变化即视为完成", l, stableFor)
			} else if time.Since(stableSince) >= stableFor {
				log("✅ 流式答复完成(stable %.0fs, %d 字符)", stableFor.Seconds(), l)
				log("Captcha 是否触发过: %v", sawCaptcha)
				log("导出 cookies bundle ...")
				dumpBundle(page)
				return
			}
		}
	}

	dumpBundle(page)
}

// dumpBundle 导出当前 page 的 cookies + storage 到 stdout(JSON 格式)。
func dumpBundle(page *rod.Page) {
	out, err := prober.CollectCookies(page)
	if err != nil {
		log("collect cookies 失败: %v", err)
		return
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	fmt.Println()
	fmt.Println("===== NEW COOKIE BUNDLE (复制下面整段保存,或 diff 跟原始对比) =====")
	fmt.Println(string(b))
	fmt.Println("===== END =====")
}

// doubaoLoginCheck 返回豆包的登录态判定 DSL,跟 seed.go::buildDoubaoRule 完全一致。
//
// 不从 BuiltinRules() 拿是想让 PoC 工具不依赖 admin metric rule 服务的初始化,
// 直接 hardcode 比较干净。如果 seed.go 改了这条规则,这里手动同步即可。
func doubaoLoginCheck() rule.LoginCheckConfig {
	return rule.LoginCheckConfig{
		AllOf: []rule.LoginCheckRule{
			{Kind: "no_text", Texts: []string{"登录", "登入"}, MinWidth: 1, MinHeight: 1},
			{Kind: "has_visible", Selectors: []string{"textarea"}, MinWidth: 100, MinHeight: 10},
		},
	}
}

// waitForLogin 轮询 LoginCheck DSL,登录成功立刻返回。
// 给用户手动扫码用,1s 检查一次,超过 maxWait 返回 timeout。
func waitForLogin(ctx context.Context, page *rod.Page, cfg rule.LoginCheckConfig, maxWait time.Duration) error {
	deadline := time.Now().Add(maxWait)
	tick := time.NewTicker(1 * time.Second)
	defer tick.Stop()
	lastLog := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
		if time.Now().After(deadline) {
			return errors.New("等扫码登录超时")
		}
		if prober.EvalLoginCheck(page, cfg) {
			return nil
		}
		// 每 10s 打一次进度,让用户知道工具还在跑
		if time.Since(lastLog) > 10*time.Second {
			lastLog = time.Now()
			log("仍在等扫码登录,当前 URL: %s", currentURL(page))
		}
	}
}

func loadCookieBundle(path string) (platform.CookieBundle, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return platform.CookieBundle{}, err
	}
	var b platform.CookieBundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return platform.CookieBundle{}, fmt.Errorf("解析 JSON: %w", err)
	}
	if len(b.Cookies) == 0 && len(b.LocalStorage) == 0 {
		return platform.CookieBundle{}, errors.New("cookies 和 localStorage 都为空,bundle 无意义")
	}
	return b, nil
}

func currentURL(page *rod.Page) string {
	res, err := proto.RuntimeEvaluate{
		Expression:    "location.href",
		ReturnByValue: true,
	}.Call(page)
	if err != nil || res == nil || res.Result == nil {
		return ""
	}
	return res.Result.Value.Str()
}

func readMaxRespLen(page *rod.Page, sels []string) int {
	maxLen := 0
	for _, sel := range sels {
		els, err := page.Elements(sel)
		if err != nil {
			continue
		}
		for _, el := range els {
			t, err := el.Text()
			if err == nil {
				if n := len(strings.TrimSpace(t)); n > maxLen {
					maxLen = n
				}
			}
		}
	}
	return maxLen
}

func splitProxyAuth(u string) (clean, user, pass string) {
	if u == "" {
		return "", "", ""
	}
	// 简单解析 http://user:pass@host:port
	// 不引入 net/url 包,跟 infra/browser 的实现保持小依赖
	const sep = "://"
	idx := strings.Index(u, sep)
	if idx < 0 {
		return u, "", ""
	}
	scheme := u[:idx]
	rest := u[idx+len(sep):]
	at := strings.LastIndex(rest, "@")
	if at < 0 {
		return u, "", ""
	}
	creds := rest[:at]
	host := rest[at+1:]
	cIdx := strings.Index(creds, ":")
	if cIdx < 0 {
		user = creds
	} else {
		user = creds[:cIdx]
		pass = creds[cIdx+1:]
	}
	return scheme + sep + host, user, pass
}

func log(format string, args ...interface{}) {
	fmt.Fprintf(os.Stderr, "[%s] "+format+"\n", append([]interface{}{time.Now().Format("15:04:05")}, args...)...)
}

func fail(format string, args ...interface{}) {
	log("FATAL: "+format, args...)
	os.Exit(1)
}
