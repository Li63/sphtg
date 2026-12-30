package bilibili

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

// TestBilibiliOpenURL 用 cookie + 有头浏览器打开指定 URL,停一会儿供肉眼查看
// (看已发文章 read/cv、审核状态等)。
//
//	$env:BILIBILI_OPEN_URL="https://www.bilibili.com/read/cv12345678"
//	$env:BILIBILI_COOKIE="...\bilibili-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliOpenURL ./internal/domain/platform/bilibili/ -timeout 180s
func TestBilibiliOpenURL(t *testing.T) {
	target := strings.TrimSpace(os.Getenv("BILIBILI_OPEN_URL"))
	if target == "" {
		t.Skip("未设 BILIBILI_OPEN_URL")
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
		shot := filepath.Join(os.TempDir(), "bili_article_view.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("文章页截图: %s", shot)
	}
}

// TestBilibiliOpenForManual 开一个有头浏览器、注入 cookie、打开专栏编辑器、关引导浮层,
// 然后挂探针并等你**手动写稿/点提交/选封面**,实时记录:点击落到哪个元素、是否新建
// file input(及 accept)、是否冒出投稿面板/大节点。用来一举看清真站投稿流程。
//
//	$env:BILIBILI_MANUAL="1"; $env:BILIBILI_COOKIE="...\bilibili-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliOpenForManual ./internal/domain/platform/bilibili/ -timeout 250s
func TestBilibiliOpenForManual(t *testing.T) {
	if os.Getenv("BILIBILI_MANUAL") != "1" {
		t.Skip("未设 BILIBILI_MANUAL=1,跳过")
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

	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(defaultLaunchURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })

	p := New(platform.Deps{})
	for range 3 {
		p.dismissPopups(page)
		time.Sleep(700 * time.Millisecond)
	}

	// 探针:记录点击 + 新建 file input / 大节点 / 投稿面板。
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
				if(/modal|Modal|dialog|Dialog|drawer|Drawer|panel|Panel|crop|upload/.test(c)) window.__geoLog.push('NEW-PANEL '+n.tagName+'.'+c.slice(0,45));
			}catch(e){}
		})));
		mo.observe(document.body,{childList:true,subtree:true});
		return 'observer-on';
	}`)

	t.Log("======================================================================")
	t.Log(">>> 浏览器已打开并停在 B站专栏编辑器。")
	t.Log(">>> 请现在手动写标题/正文,点【提交文章】,在投稿面板里选封面/分类/标签。")
	t.Log(">>> 我在实时观察点击落点与投稿面板/文件框,约 2 分钟。")
	t.Log("======================================================================")

	seen := map[string]bool{}
	for i := range 8 {
		time.Sleep(15 * time.Second)
		if res, e := page.Eval(`() => JSON.stringify(window.__geoLog||[])`); e == nil && res != nil {
			s := res.Value.Str()
			if s != "" && !seen[s] {
				seen[s] = true
				t.Logf("观察#%d 累计日志: %s", i, s)
			}
		}
		if res, e := page.Eval(`() => { const o={files:[],panels:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.files.push(e.accept||'(any)')); document.querySelectorAll('[class*=modal],[class*=Modal],[class*=Dialog],[class*=drawer],[class*=panel],[class*=Panel],[class*=upload],[class*=crop]').forEach(e=>{if(e.offsetParent!==null){const r=e.getBoundingClientRect(); if(r.width>200&&r.height>150) o.panels.push(e.tagName+'.'+String(e.className).slice(0,45));}}); return JSON.stringify(o); }`); e == nil && res != nil {
			t.Logf("观察#%d 现状: %s", i, res.Value.Str())
		}
	}

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "bili_manual.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("最终截图: %s", shot)
	}
}
