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
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// liveDumpJS 把当前页(登录后/选择页)的真实结构 dump 成 JSON,用来校准 matrixSelectJS:
// 标题文案/区块、可见 img 真实尺寸、当前启发式(不点击)识别到几张卡/叫什么/首卡 outerHTML +
// cursor + 文本长度、账号区 outerHTML。
const liveDumpJS = `() => {
	const norm = s => (s||'').replace(/\s+/g,' ').trim();
	const isVis = el => { if(!el||el.offsetParent===null) return false; const rc=el.getBoundingClientRect(); return rc.width>0&&rc.height>0; };
	const out = {};
	out.url = location.href;
	out.bodyText = norm(document.body && document.body.innerText).slice(0, 500);
	out.headings = [];
	document.querySelectorAll('*').forEach(e=>{ if(e.childElementCount>3) return; const t=norm(e.textContent); if(t && t.length<=24 && /选择账号|我管理的|我的账号|我关注|登录|矩阵/.test(t)) out.headings.push({tag:e.tagName, cls:String(e.className).slice(0,50), text:t}); });
	out.headings = out.headings.slice(0, 24);
	out.imgs = [];
	document.querySelectorAll('img').forEach(im=>{ if(!isVis(im)) return; const rc=im.getBoundingClientRect(); out.imgs.push({w:Math.round(rc.width), h:Math.round(rc.height), src:(im.src||'').slice(0,60), cls:String(im.className).slice(0,40)}); });
	out.imgs = out.imgs.slice(0, 24);
	const cardSet=new Set(), cards=[];
	[...document.querySelectorAll('img')].filter(im=>{ if(!isVis(im)) return false; const rc=im.getBoundingClientRect(); return rc.width>=16&&rc.width<=160&&rc.height>=16&&rc.height<=160; }).forEach(im=>{
		let el=im.parentElement, card=null;
		for(let i=0;i<7&&el&&el!==document.body;i++,el=el.parentElement){ const rc=el.getBoundingClientRect(); const t=norm(el.textContent); if(t&&t.length<=120&&el.querySelectorAll('img').length===1&&rc.width>=90&&rc.width<=640&&rc.height>=32&&rc.height<=260){card=el;break;} }
		if(card&&!cardSet.has(card)){cardSet.add(card);cards.push(card);}
	});
	const list=cards.filter(isVis);
	list.sort((a,b)=>(a.compareDocumentPosition(b)&Node.DOCUMENT_POSITION_FOLLOWING)?-1:1);
	out.heuristicCards = list.length;
	out.heuristicNames = list.map(c=>norm(c.textContent).slice(0,40));
	out.firstCardHTML = list.length ? list[0].outerHTML.slice(0,700) : '';
	out.firstCardCursor = list.length ? getComputedStyle(list[0]).cursor : '';
	out.firstCardTextLen = list.length ? norm(list[0].textContent).length : 0;
	let host=[...document.querySelectorAll('*')].find(e=>/我管理的|我的账号|矩阵/.test((e.textContent||'')) && e.querySelectorAll('img').length>=1 && e.childElementCount<=8);
	if(!host){ const vimg=[...document.querySelectorAll('img')].filter(im=>isVis(im)); host = vimg.length ? (vimg[0].closest('ul,[class]')||vimg[0].parentElement) : null; }
	let p=host;
	if(p){ for(let i=0;i<4&&p.parentElement&&p.parentElement.querySelectorAll('img').length<=5;i++) p=p.parentElement; }
	out.accountAreaHTML = p ? p.outerHTML.slice(0, 3200) : '(none)';
	return JSON.stringify(out);
}`

// TestSohuLiveAccountProbe 有头浏览器:打开搜狐后台 → 等你手动登录【会弹「选择账号登录」的企业号】
// → 实时把选择页真实 DOM dump 到 SOHU_LIVE_OUT 目录(供校准 matrixSelectJS)→ 保存企业号 cookie 到
// %TEMP%\sohu-cookie.json。**不自动选号**(纯抓取,登到选择页停住别点)。
//
//	$env:SOHU_LIVE_PROBE="1"; $env:SOHU_LIVE_OUT="<scratchpad>"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuLiveAccountProbe ./internal/domain/platform/sohu/ -timeout 700s
func TestSohuLiveAccountProbe(t *testing.T) {
	if os.Getenv("SOHU_LIVE_PROBE") != "1" {
		t.Skip("未设 SOHU_LIVE_PROBE=1,跳过有头实时探针")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	outDir := os.Getenv("SOHU_LIVE_OUT")
	if outDir == "" {
		outDir = os.TempDir()
	}
	statusPath := filepath.Join(outDir, "sohu_live_status.json")
	domPath := filepath.Join(outDir, "sohu_live_dom.json")
	shotPath := filepath.Join(outDir, "sohu_live.png")

	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头,让你能登录
	defer cleanup()

	if err := page.Navigate(defaultHomeURL); err != nil {
		t.Fatalf("打开后台首页失败: %v", err)
	}

	writeJSON := func(path string, v any) {
		b, _ := json.MarshalIndent(v, "", "  ")
		_ = os.WriteFile(path, b, 0o644)
	}

	t.Logf(">>> 有头浏览器已弹出。请用【会弹「选择账号登录」的企业号】登录,登到选择页后停住别点。我会实时抓取真实 DOM。")
	deadline := time.Now().Add(10 * time.Minute)
	cookieSaved := false
	captured := false
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		url := ""
		if info, _ := page.Info(); info != nil {
			url = info.URL
		}
		loggedIn := strings.Contains(url, "mp.sohu.com") && !strings.Contains(url, "passport") && !strings.Contains(url, "/login")
		selDetected := false
		if has, _, _ := page.HasR("*", accountSelectHeadingPattern); has {
			selDetected = true
		}
		writeJSON(statusPath, map[string]any{
			"ts": time.Now().Format("15:04:05"), "url": url,
			"loggedIn": loggedIn, "selectionDetected": selDetected,
			"cookieSaved": cookieSaved, "captured": captured,
		})
		if loggedIn && !cookieSaved {
			collectAndSaveCookies(t, page)
			cookieSaved = true
		}
		if loggedIn {
			// 登录后每轮 dump 当前 DOM(选择页会含子账号卡片;首页也 dump 便于诊断)。
			if res, err := page.Eval(liveDumpJS); err == nil && res != nil {
				_ = os.WriteFile(domPath, []byte(res.Value.Str()), 0o644)
			}
		}
		if selDetected {
			if data, e := page.Screenshot(true, nil); e == nil {
				_ = os.WriteFile(shotPath, data, 0o644)
			}
			if res, err := page.Eval(liveDumpJS); err == nil && res != nil {
				_ = os.WriteFile(domPath, []byte(res.Value.Str()), 0o644)
			}
			captured = true
			writeJSON(statusPath, map[string]any{
				"ts": time.Now().Format("15:04:05"), "url": url,
				"loggedIn": true, "selectionDetected": true,
				"cookieSaved": cookieSaved, "captured": true,
				"note": "已抓到选择页真实 DOM,见 sohu_live_dom.json",
			})
			break
		}
	}
	// 抓到后(或超时)停留几秒再关,避免突然关窗。
	time.Sleep(3 * time.Second)
	if captured {
		t.Logf("✅ 已抓到「选择账号登录」真实 DOM: %s ;cookie: %s", domPath, filepath.Join(os.TempDir(), "sohu-cookie.json"))
	} else {
		t.Logf("超时:未检测到选择页(可能没登录/该企业号没有矩阵选择)。已尽力 dump 当前页: %s", domPath)
	}
}

// TestSohuTargetMatchReturn 真站直证「按名定向选对号」:对两个不同 target 各在真 accountSelect 页直接
// 读 matrixSelectJS 的返回(matched/name/clicked),证明 target=A→点中 A、target=B→点中 B(不靠落地后
// 那个时机不稳的 currentAccount 读)。每次先清 localStorage 让 accountSelect 重新出现。只读 DOM+点选号,
// 不填内容、不发布。
//
//	$env:SOHU_COOKIE="...\sohu-cookie.json"; $env:SOHU_TARGET_MATCH="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuTargetMatchReturn ./internal/domain/platform/sohu/ -timeout 250s
func TestSohuTargetMatchReturn(t *testing.T) {
	if os.Getenv("SOHU_TARGET_MATCH") != "1" {
		t.Skip("未设 SOHU_TARGET_MATCH=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if v == "" {
		t.Skip("需 SOHU_COOKIE")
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
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	headless := os.Getenv("SOHU_SMOKE_HEADLESS") == "1"

	// 一个浏览器、一张 accountSelect 页;用 dry=true 只读核验(不真点,避免选号后搜狐记住、下个 target
	// 不再弹选择页的副作用),两个不同 target 都验 + 一个不存在的验"不猜"。
	_, page, cleanup := launchSmokeBrowser(t, bin, headless)
	defer cleanup()
	page = page.Context(ctx)
	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	_ = page.Navigate(defaultEditorURL)
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	ok := false
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if has, _, _ := page.Has(".account-item"); has {
			ok = true
			break
		}
		time.Sleep(400 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("没落到 accountSelect 选择页(无 .account-item)")
	}

	type matchOut struct {
		Screen  bool     `json:"screen"`
		Cards   int      `json:"cards"`
		Name    string   `json:"name"`
		Names   []string `json:"names"`
		Matched bool     `json:"matched"`
		Clicked string   `json:"clicked"`
	}
	dryMatch := func(target string) matchOut {
		res, e := page.Eval(matrixSelectJS, 0.0, target, true) // r=0 随机本会选第一个;dry=true 只读不点
		if e != nil || res == nil {
			t.Fatalf("[target=%q] eval matrixSelectJS(dry) 失败: %v", target, e)
		}
		var out matchOut
		_ = json.Unmarshal([]byte(res.Value.Str()), &out)
		t.Logf("[target=%q] dry 返回: cards=%d matched=%v name=%q clicked=%q names=%v",
			target, out.Cards, out.Matched, out.Name, out.Clicked, out.Names)
		return out
	}

	// ① 两个真实子账号:各自精确命中对应卡(A→A,B→B),点的是 .login-btn。
	for _, target := range []string{"财源广进客满满", "阿水啊多多"} {
		out := dryMatch(target)
		if !out.Matched || out.Name != target {
			t.Fatalf("[target=%q] 定向命中错:matched=%v name=%q(应=%q)", target, out.Matched, out.Name, target)
		}
		if out.Clicked != "login-btn" {
			t.Fatalf("[target=%q] 会点的不是 .login-btn 而是 %q", target, out.Clicked)
		}
		t.Logf("✅ [target=%q] 真站定向命中正确卡 + 会点 .login-btn", target)
	}
	// ② 不存在的子账号:不匹配、不猜。
	if out := dryMatch("根本不存在的子账号"); out.Matched {
		t.Fatalf("不存在的子账号却 matched(name=%q),绝不能猜", out.Name)
	}
	t.Logf("✅✅ 真站直证通过:A→A、B→B 各自精确命中对应卡,不存在的目标不猜。定向选号无误。")
}

// TestSohuVerifyProductionExtract 真站验证「生产路径」:模拟交互式登录产出的凭证(cookie + 通用抓取的
// localStorage,其中 currentAccount 带选中的子账号名)→ 用生产函数 targetSubAccount 派生目标子账号名
// → openEditor 定向选号进编辑器。证明:**捕获侧零改动**(localStorage 已被 collectBundle 通用抓取)即可
// 让发文直达绑定子账号。**只导航/选号,不填内容、不发布**。
//
//	$env:SOHU_COOKIE="...\sohu-cookie.json"; $env:SOHU_LS="<scratchpad>\sohu_ls.json"; $env:SOHU_VERIFY_PROD="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuVerifyProductionExtract ./internal/domain/platform/sohu/ -timeout 200s
func TestSohuVerifyProductionExtract(t *testing.T) {
	if os.Getenv("SOHU_VERIFY_PROD") != "1" {
		t.Skip("未设 SOHU_VERIFY_PROD=1,跳过")
	}
	ck := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if ck == "" {
		t.Skip("需 SOHU_COOKIE")
	}
	lsPath := strings.TrimSpace(os.Getenv("SOHU_LS"))
	if lsPath == "" {
		out := os.Getenv("SOHU_LIVE_OUT")
		if out == "" {
			out = os.TempDir()
		}
		lsPath = filepath.Join(out, "sohu_ls.json")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("无浏览器")
	}
	ckRaw, err := os.ReadFile(ck)
	if err != nil {
		t.Fatalf("读 cookie: %v", err)
	}
	bundle, err := platform.ParseCookieInput(ckRaw)
	if err != nil {
		t.Fatalf("解析 cookie: %v", err)
	}
	// 把捕获的 localStorage(含 currentAccount)塞进 bundle —— 模拟生产 collectBundle 的产物。
	if lsRaw, e := os.ReadFile(lsPath); e == nil {
		var ls map[string]string
		if json.Unmarshal(lsRaw, &ls) == nil && len(ls) > 0 {
			bundle.LocalStorage = ls
		}
	} else {
		t.Logf("没读到 localStorage dump(%s):%v —— 将退化为随机选号", lsPath, e)
	}

	account := &platform.Account{ID: 9999, PlatformCode: Code, Cookies: bundle}
	target := targetSubAccount(account) // ← 生产同款派生逻辑
	t.Logf("生产路径派生目标子账号 targetSubAccount=%q", target)
	if target == "" {
		t.Fatalf("没能从凭证派生出目标子账号名(localStorage.currentAccount 缺失?)——本测旨在验证生产派生")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("SOHU_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)
	if err := browserkit.ApplyCookies(page, account.Cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	p := New(platform.Deps{})
	if err := p.openEditor(page, target); err != nil {
		t.Fatalf("❌ 生产派生 target=%q 的 openEditor 失败: %v", target, err)
	}
	if has, _, _ := page.Has(titleSelector); !has {
		t.Fatalf("❌ 进编辑器失败(标题框不在)")
	}
	// 尽量确证落在派生的那个子账号(读 currentAccount,带重试;读不到也不判败,选号逻辑只会选对或报错)。
	curAcc := ""
	for range 5 {
		if r, e := page.Eval(`() => { try { const v=localStorage.getItem('currentAccount')||''; const n=v.match(/"name"\s*:\s*"([^"]*)"/); return n?n[1]:''; } catch(e){ return ''; } }`); e == nil && r != nil {
			if s := strings.TrimSpace(r.Value.Str()); s != "" {
				curAcc = s
				break
			}
		}
		time.Sleep(800 * time.Millisecond)
	}
	if curAcc != "" && !strings.Contains(curAcc, target) && !strings.Contains(target, curAcc) {
		t.Fatalf("❌ 落到了错误子账号:派生目标=%q 实际=%q", target, curAcc)
	}
	t.Logf("✅✅ 生产路径真站验证通过:凭证 localStorage→派生 target=%q→定向选号→进编辑器(当前子账号=%q)", target, curAcc)
}

// TestSohuCaptureSubAccountCookie 有头浏览器:等你手动完成【企业号登录 → 选子账号 → 过短信验证
// → 进到子账号后台】整条链路,**只有真正进到子账号后台才保存 cookie**(子账号会话态)。这样发文时
// 这份 cookie 直达编辑器,不再弹「选择账号登录」、不再触发短信(根因:每次新会话选子账号=新登录=
// 触发短信,机器过不了;故把选号+过短信前置到人工登录一次)。
//
// 阶段(写进 SOHU_LIVE_OUT/sohu_capture_status.json,供实时监看):
//
//	await-login        还在登录页 → 请登录企业号
//	await-subaccount   在「选择账号登录」页 → 请手动点一个子账号的「进入」
//	await-sms          在短信验证页 → 请完成短信验证
//	backend-ready      已进子账号后台 → 自动保存 cookie 并结束
//
//	$env:SOHU_CAPTURE_SUBACCOUNT="1"; $env:SOHU_LIVE_OUT="<scratchpad>"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuCaptureSubAccountCookie ./internal/domain/platform/sohu/ -timeout 900s
func TestSohuCaptureSubAccountCookie(t *testing.T) {
	if os.Getenv("SOHU_CAPTURE_SUBACCOUNT") != "1" {
		t.Skip("未设 SOHU_CAPTURE_SUBACCOUNT=1,跳过子账号 cookie 捕获")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	outDir := os.Getenv("SOHU_LIVE_OUT")
	if outDir == "" {
		outDir = os.TempDir()
	}
	statusPath := filepath.Join(outDir, "sohu_capture_status.json")

	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 必须有头,人工登录+选号+短信
	defer cleanup()
	if err := page.Navigate(defaultHomeURL); err != nil {
		t.Fatalf("打开后台首页失败: %v", err)
	}

	writeJSON := func(path string, v any) {
		b, _ := json.MarshalIndent(v, "", "  ")
		_ = os.WriteFile(path, b, 0o644)
	}

	t.Logf(">>> 请在弹出的浏览器里:① 登录企业号 → ② 点一个子账号的「进入」 → ③ 完成短信验证 → 进到后台。我只在真正进到子账号后台后才保存 cookie。")
	deadline := time.Now().Add(14 * time.Minute)
	stableBackend := 0
	for time.Now().Before(deadline) {
		time.Sleep(2 * time.Second)
		url := ""
		if info, _ := page.Info(); info != nil {
			url = info.URL
		}
		// 页面信号:短信验证页文案、子账号后台「发布内容」入口/标题框。
		var sig struct {
			SMS     bool `json:"sms"`
			Backend bool `json:"backend"`
		}
		if r, e := page.Eval(`() => { const t=(document.body&&document.body.innerText)||''; const sms=/完成短信验证|短信验证|为保障您的账号安全/.test(t); const backend=!!document.querySelector('button[report-attr*="content-button-publish"]')||!!document.querySelector('input[placeholder*="请输入标题"]'); return JSON.stringify({sms:sms, backend:backend}); }`); e == nil && r != nil {
			_ = json.Unmarshal([]byte(r.Value.Str()), &sig)
		}
		stage := classifySohuStage(url, sig.SMS, sig.Backend)
		writeJSON(statusPath, map[string]any{
			"ts": time.Now().Format("15:04:05"), "url": url, "stage": stage,
		})
		if stage == "backend-ready" {
			stableBackend++ // 连续 2 次(~4s)确认稳定在后台再存,避开中间态
			if stableBackend >= 2 {
				// 自动从 localStorage.currentAccount 读"当前子账号名",绑进 Cookies.Extra(随 cookie 加密
				// 入库、用户不可改);发文时 publisher 据此定向选这个子账号。
				subName := ""
				if r, e := page.Eval(`() => { try { const v=localStorage.getItem('currentAccount')||''; const n=v.match(/"name"\s*:\s*"([^"]*)"/)||v.match(/"nickName"\s*:\s*"([^"]*)"/); return n?n[1]:''; } catch(e){ return ''; } }`); e == nil && r != nil {
					subName = strings.TrimSpace(r.Value.Str())
				}
				saveCookiesWithSubAccount(t, page, subName)
				writeJSON(statusPath, map[string]any{
					"ts": time.Now().Format("15:04:05"), "url": url, "stage": "saved",
					"subAccount": subName,
					"note":       "已在子账号后台保存 cookie(绑定目标子账号)到 %TEMP%\\sohu-cookie.json",
				})
				t.Logf("✅ 已保存 cookie(子账号会话态,绑定目标子账号=%q): %s", subName, filepath.Join(os.TempDir(), "sohu-cookie.json"))
				time.Sleep(2 * time.Second)
				return
			}
		} else {
			stableBackend = 0
		}
	}
	t.Fatalf("超时:未走到子账号后台(看 %s 的 stage 卡在哪)", statusPath)
}

// saveCookiesWithSubAccount 把当前浏览器 cookie 存成完整 CookieBundle JSON 到 %TEMP%\sohu-cookie.json,
// 并把"目标子账号名"写进 Extra[subAccountExtraKey](随 cookie 一起 round-trip;生产导入这份完整 JSON
// 时 ParseCookieInput 会保留 Extra)。发文时 publisher 读 Extra 定向选这个子账号。
func saveCookiesWithSubAccount(t *testing.T, page *rod.Page, subName string) {
	t.Helper()
	cks, err := page.Cookies([]string{})
	if err != nil {
		t.Logf("收集 cookie 失败: %v", err)
		return
	}
	bundle := platform.CookieBundle{Domain: "mp.sohu.com"}
	for _, c := range cks {
		bundle.Cookies = append(bundle.Cookies, platform.Cookie{
			Name: c.Name, Value: c.Value, Domain: c.Domain,
			Path: c.Path, Secure: c.Secure, HttpOnly: c.HTTPOnly,
		})
	}
	if subName != "" {
		bundle.Extra = map[string]string{subAccountExtraKey: subName}
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	path := filepath.Join(os.TempDir(), "sohu-cookie.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Logf("保存 cookie 失败: %v", err)
		return
	}
	t.Logf("已保存 %d cookies(目标子账号=%q)→ %s", len(bundle.Cookies), subName, path)
}

// classifySohuStage 由 URL + 页面信号判断当前处于登录链路哪个阶段。
func classifySohuStage(url string, sms, backend bool) string {
	low := strings.ToLower(url)
	if url == "" || !strings.Contains(url, "mp.sohu.com") || strings.Contains(low, "passport") || strings.Contains(low, "/login") {
		return "await-login"
	}
	if strings.Contains(url, accountSelectURLToken) {
		return "await-subaccount"
	}
	if sms || strings.Contains(low, "safecheck") || strings.Contains(low, "securitycenter") || strings.Contains(low, "smsverify") {
		return "await-sms"
	}
	if backend || strings.Contains(url, "contentManagement") {
		return "backend-ready"
	}
	return "loading"
}

// TestSohuVerifyAccountSelect 用已保存的企业号 cookie 真站验证「选择账号登录」随机选子账号:
// ① 注入 cookie 直达编辑器,确认真站确实落到 accountSelect 选择页(= 企业号矩阵门禁存在)并
// 列出识别到的子账号;② 跑生产 openEditor(内含随机选号),确认它点「进入」选中一个子账号、
// 离开选择页、真正进到文章编辑器(标题框出现)。这是对本次改动的真站契约验证(非假站)。
//
//	$env:SOHU_COOKIE="C:\Users\Administrator\AppData\Local\Temp\sohu-cookie.json"; $env:SOHU_VERIFY_ACCOUNT="1"
//	# 可加 $env:SOHU_SMOKE_HEADLESS="1" 跑无头
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuVerifyAccountSelect ./internal/domain/platform/sohu/ -timeout 200s
func TestSohuVerifyAccountSelect(t *testing.T) {
	if os.Getenv("SOHU_VERIFY_ACCOUNT") != "1" {
		t.Skip("未设 SOHU_VERIFY_ACCOUNT=1,跳过真站账号选择验证")
	}
	v := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if v == "" {
		t.Skip("需 SOHU_COOKIE(企业号 cookie 文件)")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	raw, err := os.ReadFile(v)
	if err != nil {
		t.Fatalf("读 cookie: %v", err)
	}
	cookies, err := platform.ParseCookieInput(raw)
	if err != nil {
		t.Fatalf("解析 cookie: %v", err)
	}

	outDir := os.Getenv("SOHU_LIVE_OUT")
	if outDir == "" {
		outDir = os.TempDir()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	headless := os.Getenv("SOHU_SMOKE_HEADLESS") == "1"
	_, page, cleanup := launchSmokeBrowser(t, bin, headless)
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	// ① 直达编辑器,确认真站落到 accountSelect(企业号矩阵门禁存在)+ 列出子账号。
	if err := page.Navigate(defaultEditorURL); err != nil {
		t.Fatalf("打开编辑器 URL: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	time.Sleep(2 * time.Second)
	gateURL := ""
	if info, _ := page.Info(); info != nil {
		gateURL = info.URL
	}
	if r, e := page.Eval(`() => { const norm=s=>(s||'').replace(/\s+/g,' ').trim(); const cards=[...document.querySelectorAll('.account-item')]; return JSON.stringify({url:location.href, onSelect:/accountSelect/i.test(location.href||''), cards:cards.length, names:cards.map(c=>{const n=c.querySelector('.account-item-title-name'); return norm((n&&n.textContent)||c.textContent).slice(0,30);})}); }`); e == nil && r != nil {
		t.Logf("① 直达后:%s", r.Value.Str())
	}
	t.Logf("① 落地 URL=%s(含 accountSelect=%v)", gateURL, strings.Contains(gateURL, "accountSelect"))

	// ② 跑生产 openEditor。SOHU_TARGET_SUB 非空 → 定向选该子账号(验证按名定向);空 → 随机。
	target := strings.TrimSpace(os.Getenv("SOHU_TARGET_SUB"))
	if target != "" {
		t.Logf("② 目标子账号 SOHU_TARGET_SUB=%q(定向选号)", target)
	}
	p := New(platform.Deps{})
	openErr := p.openEditor(page, target)
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(outDir, "sohu_verify_account.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("openEditor 后截图: %s", shot)
	}
	if openErr != nil {
		t.Fatalf("❌ openEditor 失败(过不了选择页/进不了编辑器): %v", openErr)
	}
	// 验收:已离开选择页 + 标题框出现 = 选中了一个子账号并进到文章编辑器。
	finalURL := ""
	if info, _ := page.Info(); info != nil {
		finalURL = info.URL
	}
	hasTitle, _, _ := page.Has(titleSelector)
	if !hasTitle {
		t.Fatalf("❌ openEditor 返回成功但标题框不在(finalURL=%s)", finalURL)
	}
	if strings.Contains(finalURL, "accountSelect") {
		t.Fatalf("❌ 仍停在选择页(finalURL=%s)", finalURL)
	}
	curAcc := ""
	if r, e := page.Eval(`() => { try { const v=localStorage.getItem('currentAccount')||''; const n=v.match(/"name"\s*:\s*"([^"]*)"/); return n?n[1]:''; } catch(e){ return ''; } }`); e == nil && r != nil {
		curAcc = r.Value.Str()
	}
	if target != "" && curAcc != "" && !strings.Contains(curAcc, target) && !strings.Contains(target, curAcc) {
		t.Fatalf("❌ 定向选号落到了错误子账号:目标=%q 实际=%q", target, curAcc)
	}
	t.Logf("✅✅ 真站验证通过:openEditor 进到文章编辑器 finalURL=%s 标题框=%v 当前子账号=%q(目标=%q)", finalURL, hasTitle, curAcc, target)
}

// TestSohuLocalStorageInject 可行性验证「cookie + localStorage 注入能否直达固定子账号、跳过选择页」:
// browser1 用 cookie 自动选号(第一个=阿水啊多多)进后台 → dump 那一刻 localStorage 到文件;browser2
// 全新浏览器,注入 cookie + 该 localStorage → 看导航到编辑器是否**跳过 accountSelect、直达该子账号**。
// **全程不填内容、不发布、不存草稿**。
//
//	$env:SOHU_COOKIE="...\sohu-cookie.json"; $env:SOHU_LS_INJECT="1"; $env:SOHU_LIVE_OUT="<scratchpad>"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuLocalStorageInject ./internal/domain/platform/sohu/ -timeout 250s
func TestSohuLocalStorageInject(t *testing.T) {
	if os.Getenv("SOHU_LS_INJECT") != "1" {
		t.Skip("未设 SOHU_LS_INJECT=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if v == "" {
		t.Skip("需 SOHU_COOKIE")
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
	outDir := os.Getenv("SOHU_LIVE_OUT")
	if outDir == "" {
		outDir = os.TempDir()
	}
	lsPath := filepath.Join(outDir, "sohu_ls.json")

	curAccountJS := `() => { try { const v=localStorage.getItem('currentAccount')||''; const m=v.match(/"id"\s*:\s*(\d+)/); const n=v.match(/"name"\s*:\s*"([^"]*)"/)||v.match(/"nickName"\s*:\s*"([^"]*)"/); return JSON.stringify({id:m?m[1]:'', name:n?n[1]:'', has:!!v}); } catch(e){ return '{}'; } }`
	dumpLSJS := `() => { const o={}; for(let i=0;i<localStorage.length;i++){const k=localStorage.key(i); o[k]=localStorage.getItem(k);} return JSON.stringify(o); }`

	// ── browser1:cookie → 自动选第一个子账号进后台 → dump localStorage ──
	func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, page, cleanup := launchSmokeBrowser(t, bin, true)
		defer cleanup()
		page = page.Context(ctx)
		if err := browserkit.ApplyCookies(page, cookies); err != nil {
			t.Fatalf("注入 cookie: %v", err)
		}
		p := New(platform.Deps{})
		p.accountRand = func() float64 { return 0.0 } // 固定选第一个(阿水啊多多),便于断言
		if err := p.openEditor(page, ""); err != nil {
			t.Fatalf("browser1 openEditor(自动选号)失败: %v", err)
		}
		if r, e := page.Eval(curAccountJS); e == nil && r != nil {
			t.Logf("browser1 选中账号 currentAccount=%s", r.Value.Str())
		}
		r, e := page.Eval(dumpLSJS)
		if e != nil || r == nil {
			t.Fatalf("dump localStorage 失败: %v", e)
		}
		if err := os.WriteFile(lsPath, []byte(r.Value.Str()), 0o644); err != nil {
			t.Fatalf("写 localStorage 文件失败: %v", err)
		}
		t.Logf("browser1 已 dump localStorage(%d 字节)→ %s", len(r.Value.Str()), lsPath)
	}()

	lsRaw, err := os.ReadFile(lsPath)
	if err != nil {
		t.Fatalf("读回 localStorage 文件: %v", err)
	}

	// ── browser2:全新浏览器,cookie + 注入 localStorage → 导航编辑器看是否跳过选择页 ──
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, true)
	defer cleanup()
	page = page.Context(ctx)
	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("browser2 注入 cookie: %v", err)
	}
	// 必须先落到 mp.sohu.com origin 才能写它的 localStorage。
	_ = page.Navigate(defaultHomeURL)
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	time.Sleep(1500 * time.Millisecond)
	before := ""
	if r, e := page.Eval(curAccountJS); e == nil && r != nil {
		before = r.Value.Str()
	}
	t.Logf("browser2 注入前 currentAccount=%s (此刻应在 accountSelect)", before)
	// 注入 localStorage。
	if r, e := page.Eval(`(json) => { let n=0; try { const o=JSON.parse(json); for(const k in o){ try{ localStorage.setItem(k,o[k]); n++; }catch(e){} } } catch(e){ return 'parse-err'; } return 'set:'+n; }`, string(lsRaw)); e == nil && r != nil {
		t.Logf("browser2 注入 localStorage: %s", r.Value.Str())
	}
	// 导航到编辑器,看是否直达(跳过 accountSelect)。
	_ = page.Navigate(defaultEditorURL)
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	time.Sleep(3 * time.Second)
	finalURL := ""
	if info, _ := page.Info(); info != nil {
		finalURL = info.URL
	}
	onSelect := strings.Contains(finalURL, accountSelectURLToken)
	hasTitle, _, _ := page.Has(titleSelector)
	curAfter := ""
	if r, e := page.Eval(curAccountJS); e == nil && r != nil {
		curAfter = r.Value.Str()
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(filepath.Join(outDir, "sohu_ls_inject.png"), data, 0o644)
	}
	t.Logf("browser2 注入后:finalURL=%s 仍在选择页=%v 标题框=%v currentAccount=%s", finalURL, onSelect, hasTitle, curAfter)
	if onSelect {
		t.Logf("❌ 注入 localStorage 仍落到 accountSelect —— 说明子账号态不止靠 localStorage(服务端会重新校验),localStorage 捆绑方案不成立,应继续用自动选号。")
	} else {
		t.Logf("✅✅ 注入 cookie+localStorage 跳过了选择页(finalURL=%s)—— localStorage 捆绑方案成立,可据此改凭证存储。", finalURL)
	}
}

// TestSohuSelectionStateProbe 取证「为什么存了子账号 cookie 还是回到选择页」:在选号前(accountSelect)
// 和选号后(子账号后台)各 dump 一次 cookie/localStorage/sessionStorage,对比"选中哪个子账号"这个状态
// 到底存在哪。若它存 localStorage/sessionStorage(SPA 本地态)而非 cookie,那么任何新会话(空白浏览器)
// 必回选择页 —— 这就是 cookie 跳不过选择页的根因。
//
//	$env:SOHU_COOKIE="...\sohu-cookie.json"; $env:SOHU_STATE_PROBE="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuSelectionStateProbe ./internal/domain/platform/sohu/ -timeout 200s
func TestSohuSelectionStateProbe(t *testing.T) {
	if os.Getenv("SOHU_STATE_PROBE") != "1" {
		t.Skip("未设 SOHU_STATE_PROBE=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if v == "" {
		t.Skip("需 SOHU_COOKIE")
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
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("SOHU_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)
	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	dumpState := func(tag string) {
		if r, e := page.Eval(`() => {
			const dump = st => { const o={}; try { for(let i=0;i<st.length;i++){const k=st.key(i); o[k]=(st.getItem(k)||'').slice(0,100);} } catch(e){ return {err:String(e)}; } return o; };
			return JSON.stringify({url:location.href, localStorage:dump(localStorage), sessionStorage:dump(sessionStorage)});
		}`); e == nil && r != nil {
			t.Logf("[%s] storage: %s", tag, r.Value.Str())
		}
		if cks, e := page.Cookies([]string{}); e == nil {
			names := make([]string, 0, len(cks))
			for _, c := range cks {
				names = append(names, c.Name+"@"+c.Domain+"(len="+itoa(len(c.Value))+")")
			}
			t.Logf("[%s] cookies(%d): %s", tag, len(cks), strings.Join(names, " "))
		}
	}

	// ① 选号前:落到 accountSelect。
	_ = page.Navigate(defaultEditorURL)
	_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
	time.Sleep(3 * time.Second)
	dumpState("①选号前")

	// ② 自动选号(点第一个子账号 .login-btn),等进后台/短信。
	_, _ = page.Eval(matrixSelectJS, 0.0)
	deadline := time.Now().Add(20 * time.Second)
	landed := "?"
	for time.Now().Before(deadline) {
		u := ""
		if info, _ := page.Info(); info != nil {
			u = info.URL
		}
		if has, _, _ := page.HasR("*", smsVerifyTextPattern); has {
			landed = "sms"
			break
		}
		if has, _, _ := page.Has(titleSelector); has || strings.Contains(u, "contentManagement") {
			landed = "backend"
			break
		}
		if !strings.Contains(u, accountSelectURLToken) && strings.Contains(u, "mp.sohu.com") {
			landed = "left-select:" + u
			break
		}
		time.Sleep(700 * time.Millisecond)
	}
	t.Logf("选号后落点 = %s", landed)
	time.Sleep(1500 * time.Millisecond)
	dumpState("②选号后")
}

// itoa 极简 int→string(避免引 strconv 只为日志)。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// TestSohuClickStrategy 真站经验诊断:accountSelect 页的「进入」按钮(.login-btn)是 hover 才显示、
// 默认隐藏,卡片容器 cursor:auto。本测按顺序试几种点击,谁能让页面离开 accountSelect 就报谁(选号
// 是 sticky 的,一旦某策略成功后 accountSelect 不再出现,故第一个成功即停)。结论用来定 matrixSelectJS
// 的点击方式。
//
//	$env:SOHU_COOKIE="...\sohu-cookie.json"; $env:SOHU_CLICK_DIAG="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuClickStrategy ./internal/domain/platform/sohu/ -timeout 200s
func TestSohuClickStrategy(t *testing.T) {
	if os.Getenv("SOHU_CLICK_DIAG") != "1" {
		t.Skip("未设 SOHU_CLICK_DIAG=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("SOHU_COOKIE"))
	if v == "" {
		t.Skip("需 SOHU_COOKIE")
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
	ctx, cancel := context.WithTimeout(context.Background(), 190*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("SOHU_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)
	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	onSelect := func() bool {
		u := ""
		if info, _ := page.Info(); info != nil {
			u = info.URL
		}
		return strings.Contains(u, "accountSelect")
	}
	gotoSelect := func() {
		_ = page.Navigate(defaultEditorURL)
		_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
		time.Sleep(2 * time.Second)
	}
	// worked:6s 内离开 accountSelect 或出现标题框 = 选号生效。
	worked := func() (bool, string) {
		deadline := time.Now().Add(7 * time.Second)
		for time.Now().Before(deadline) {
			if has, _, _ := page.Has(titleSelector); has {
				return true, "title-appeared"
			}
			if !onSelect() {
				u := ""
				if info, _ := page.Info(); info != nil {
					u = info.URL
				}
				return true, "left-accountSelect:" + u
			}
			time.Sleep(500 * time.Millisecond)
		}
		return false, "still-on-accountSelect"
	}

	gotoSelect()
	if !onSelect() {
		t.Fatalf("注入 cookie 后没落到 accountSelect(企业号矩阵门禁未出现?)")
	}
	// 先 dump 第一张卡的 .login-btn 真实可见性/样式。
	if r, e := page.Eval(`() => { const c=document.querySelector('.account-item'); if(!c) return 'no-card'; const b=c.querySelector('.login-btn'); if(!b) return 'no-login-btn'; const rc=b.getBoundingClientRect(); const cs=getComputedStyle(b); return JSON.stringify({offsetParentNull:b.offsetParent===null, w:Math.round(rc.width), h:Math.round(rc.height), display:cs.display, visibility:cs.visibility, opacity:cs.opacity, cardCursor:getComputedStyle(c).cursor, btnCursor:cs.cursor}); }`); e == nil && r != nil {
		t.Logf("login-btn 样式: %s", r.Value.Str())
	}

	type strat struct {
		name string
		do   func() string
	}
	strats := []strat{
		{"A:合成 .login-btn.click()(忽略隐藏)", func() string {
			r, _ := page.Eval(`() => { const c=document.querySelector('.account-item'); const b=c&&c.querySelector('.login-btn'); if(!b) return 'no-btn'; b.click(); return 'clicked'; }`)
			if r != nil {
				return r.Value.Str()
			}
			return "eval-nil"
		}},
		{"B:合成 hover 卡片 + .login-btn.click()", func() string {
			r, _ := page.Eval(`() => {
				const c=document.querySelector('.account-item'); if(!c) return 'no-card';
				['pointerenter','mouseenter','mouseover','mousemove'].forEach(t=>{ try{ c.dispatchEvent(new MouseEvent(t,{bubbles:true})); }catch(e){} });
				const b=c.querySelector('.login-btn'); if(!b) return 'no-btn';
				['pointerenter','mouseenter','mouseover','mousemove','mousedown','mouseup','click'].forEach(t=>{ try{ b.dispatchEvent(new MouseEvent(t,{bubbles:true,cancelable:true})); }catch(e){} });
				return 'dispatched';
			}`)
			if r != nil {
				return r.Value.Str()
			}
			return "eval-nil"
		}},
		{"C:rod 真实 hover 卡片 + 真实点 .login-btn", func() string {
			card, e := page.Timeout(5 * time.Second).Element(".account-item")
			if e != nil {
				return "no-card:" + e.Error()
			}
			_ = card.Hover()
			time.Sleep(700 * time.Millisecond)
			btn, e := card.Timeout(5 * time.Second).Element(".login-btn")
			if e != nil {
				return "no-btn:" + e.Error()
			}
			if e := btn.Click(proto.InputMouseButtonLeft, 1); e != nil {
				return "click-err:" + e.Error()
			}
			return "real-clicked-btn"
		}},
		{"D:rod 真实点卡片本身", func() string {
			card, e := page.Timeout(5 * time.Second).Element(".account-item")
			if e != nil {
				return "no-card:" + e.Error()
			}
			if e := card.Click(proto.InputMouseButtonLeft, 1); e != nil {
				return "click-err:" + e.Error()
			}
			return "real-clicked-card"
		}},
	}

	winner := ""
	for _, s := range strats {
		if !onSelect() {
			break
		}
		did := s.do()
		ok, how := worked()
		t.Logf("[%s] 动作=%s → %s (%s)", s.name, did, map[bool]string{true: "✅生效", false: "❌无效"}[ok], how)
		if ok {
			winner = s.name
			break
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(filepath.Join(os.TempDir(), "sohu_click_diag.png"), data, 0o644)
	}
	if winner == "" {
		t.Fatalf("❌ 所有点击策略都没能离开 accountSelect —— 需要换思路(看 sohu_click_diag.png)")
	}
	t.Logf("✅✅ 真站可用的点击策略 = 【%s】。据此改 matrixSelectJS。", winner)
}
