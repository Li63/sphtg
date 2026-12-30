package sohu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// TestSohuOpenURL 用 cookie + 有头浏览器打开指定 URL,停一会儿供肉眼查看(看文章/审核状态)。
//
//	$env:SOHU_OPEN_URL="https://www.sohu.com/a/123456789_456789"
//	$env:SOHU_COOKIE="...\sohu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuOpenURL ./internal/domain/platform/sohu/ -timeout 180s
func TestSohuOpenURL(t *testing.T) {
	target := strings.TrimSpace(os.Getenv("SOHU_OPEN_URL"))
	if target == "" {
		t.Skip("未设 SOHU_OPEN_URL")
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

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Logf("注入 cookie(继续): %v", err)
	}
	if err := page.Navigate(target); err != nil {
		t.Fatalf("打开 %s 失败: %v", target, err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	t.Logf(">>> 已用你的 cookie 打开:%s —— 窗口停约 90 秒供你查看", target)

	for i := range 6 {
		time.Sleep(15 * time.Second)
		title, url := "", ""
		if info, _ := page.Info(); info != nil {
			title, url = info.Title, info.URL
		}
		t.Logf("观察#%d title=%q url=%s", i, title, url)
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "sohu_article_view.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("文章页截图: %s", shot)
	}
}

// TestSohuOpenIdle 纯挂起:有头浏览器 + 注入 cookie + 打开后台首页,**不做任何自动操作**(不选号、
// 不进编辑器),只把窗口停留约 15 分钟,供你手动登录子账号、进内容管理删草稿等。每 20s 记一次 URL。
//
//	$env:SOHU_OPEN_IDLE="1"; $env:SOHU_COOKIE="...\sohu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuOpenIdle ./internal/domain/platform/sohu/ -timeout 1000s
func TestSohuOpenIdle(t *testing.T) {
	if os.Getenv("SOHU_OPEN_IDLE") != "1" {
		t.Skip("未设 SOHU_OPEN_IDLE=1,跳过")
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
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Minute)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头
	defer cleanup()
	page = page.Context(ctx)
	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Logf("注入 cookie(继续): %v", err)
	}
	_ = page.Navigate(defaultHomeURL)
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	t.Log(">>> 浏览器已用你的 cookie 打开搜狐后台,不会自动做任何操作。请手动:选「财源广进客满满」→ 内容管理/草稿箱 → 删掉测试草稿。窗口停约 15 分钟。")
	for i := range 45 {
		time.Sleep(20 * time.Second)
		url := ""
		if info, _ := page.Info(); info != nil {
			url = info.URL
		}
		t.Logf("idle#%d url=%s", i, url)
	}
}

// TestSohuOpenForManual 开一个有头浏览器、注入 cookie、进编辑器,挂探针并等你**手动操作**
// (点封面/插图上传),实时记录:点击落到哪个元素、点后是否新建 file input(及 accept)、
// 是否冒出弹窗/大节点。用来一举看清搜狐封面/插图上传机制。
//
//	$env:SOHU_MANUAL="1"; $env:SOHU_COOKIE="...\sohu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuOpenForManual ./internal/domain/platform/sohu/ -timeout 250s
func TestSohuOpenForManual(t *testing.T) {
	if os.Getenv("SOHU_MANUAL") != "1" {
		t.Skip("未设 SOHU_MANUAL=1,跳过")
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

	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	p := New(platform.Deps{})
	if err := p.openEditor(page, ""); err != nil {
		t.Logf("openEditor 报错(继续观察): %v", err)
	}

	// 探针:记录点击 + 新建 file input / 大节点 / 弹窗。
	_, _ = page.Eval(`() => {
		window.__geoLog=[];
		const path=el=>{ let s=[],n=el; for(let i=0;i<3&&n&&n!==document.body;i++){ s.push(n.tagName+'.'+String(n.className).slice(0,24)); n=n.parentElement; } return s.join(' > '); };
		document.addEventListener('click', e=>{ window.__geoLog.push('CLICK '+path(e.target)); }, true);
		const mo=new MutationObserver(ms=>ms.forEach(m=>m.addedNodes&&m.addedNodes.forEach(n=>{
			if(n.nodeType!==1) return;
			if(n.tagName==='INPUT'&&n.type==='file') window.__geoLog.push('NEW-FILE-INPUT accept='+(n.accept||'(any)'));
			if(n.querySelectorAll) n.querySelectorAll('input[type=file]').forEach(fi=>window.__geoLog.push('NEW-NESTED-FILE accept='+(fi.accept||'(any)')));
			try{ const r=n.getBoundingClientRect(); const c=String(n.className);
				if(r.width>250&&r.height>180) window.__geoLog.push('NEW-BIG '+n.tagName+'.'+c.slice(0,40)+' '+Math.round(r.width)+'x'+Math.round(r.height));
				if(/modal|Modal|dialog|Dialog|drawer|Drawer|crop|upload|el-dialog/.test(c)) window.__geoLog.push('NEW-MODAL '+n.tagName+'.'+c.slice(0,45));
			}catch(e){}
		})));
		mo.observe(document.body,{childList:true,subtree:true});
		return 'observer-on';
	}`)

	t.Log("======================================================================")
	t.Log(">>> 浏览器已打开并停在搜狐号编辑器。")
	t.Log(">>> 请现在用鼠标手动:① 点封面区上传一张图;② 在正文里插入一张图。")
	t.Log(">>> 我在实时观察点击落点与弹窗/文件框,约 3 分钟。")
	t.Log("======================================================================")

	seen := map[string]bool{}
	for i := range 10 {
		time.Sleep(15 * time.Second)
		if res, e := page.Eval(`() => JSON.stringify(window.__geoLog||[])`); e == nil && res != nil {
			s := res.Value.Str()
			if s != "" && !seen[s] {
				seen[s] = true
				t.Logf("观察#%d 累计日志: %s", i, s)
			}
		}
		if res, e := page.Eval(`() => { const o={files:[],modals:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.files.push(e.accept||'(any)')); document.querySelectorAll('[class*=modal],[class*=Modal],[class*=Dialog],[class*=drawer],[class*=upload],[class*=crop]').forEach(e=>{if(e.offsetParent!==null){const r=e.getBoundingClientRect(); if(r.width>200&&r.height>150) o.modals.push(e.tagName+'.'+String(e.className).slice(0,45));}}); return JSON.stringify(o); }`); e == nil && res != nil {
			t.Logf("观察#%d 现状: %s", i, res.Value.Str())
		}
	}

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "sohu_manual.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("最终截图: %s", shot)
	}
}
