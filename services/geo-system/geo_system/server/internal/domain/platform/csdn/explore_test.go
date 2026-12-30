package csdn

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// TestCsdnExplore 用真 cookie 打开真编辑器,dump 标题/CKEditor/标签控件/发布按钮/图片
// 上传机制的真实 DOM,用来校准 publisher.go 的 selector。
//
//	$env:CSDN_EXPLORE="1"; $env:CSDN_COOKIE="...\csdn-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestCsdnExplore ./internal/domain/platform/csdn/ -timeout 200s
//
// 子模式(各自单独跑):
//
//	$env:CSDN_PROBE_PASTE="1"    # 验证合成 paste 是否能让 CSDN 上传图并落 csdnimg.cn URL
//	$env:CSDN_PROBE_CONTENT="1"  # 探内容管理页的 article/details 文章链接
func TestCsdnExplore(t *testing.T) {
	if os.Getenv("CSDN_EXPLORE") != "1" {
		t.Skip("未设 CSDN_EXPLORE=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("CSDN_COOKIE"))
	if v == "" {
		t.Skip("需 CSDN_COOKIE")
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
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("CSDN_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	dump := func(label, js string) {
		res, err := page.Eval(js)
		if err != nil {
			t.Logf("[%s] eval 失败: %v", label, err)
			return
		}
		t.Logf("[%s] %s", label, res.Value.Str())
	}

	// ── 子模式:探内容管理页文章链接(非破坏) ──────────────────────────────
	if os.Getenv("CSDN_PROBE_CONTENT") == "1" {
		if err := page.Navigate(defaultManageURL); err != nil {
			t.Fatalf("打开内容页: %v", err)
		}
		_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
		time.Sleep(4 * time.Second)
		dump("⭐抓取结果(extractArticleURL逻辑)", `() => { for (const a of document.querySelectorAll('a[href]')) { const h=a.href||''; if(/\/article\/details\/\d+/.test(h)) return h; } return '(没抓到)'; }`)
		dump("内容页-article/details 链接", `() => { const o=[]; document.querySelectorAll('a[href]').forEach(a=>{ if(/\/article\/details\/\d+/.test(a.href||'')) o.push(a.href.slice(0,110)); }); return JSON.stringify([...new Set(o)].slice(0,15)); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "csdn_content.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("内容页截图: %s", shot)
		}
		return
	}

	// 以下模式都要先进编辑器。
	if err := page.Navigate(defaultEditorURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if _, err := browserkit.WaitVisibleBy(page, "css", "#txtTitle", "", 30*time.Second); err != nil {
		t.Logf("标题框 #txtTitle 未出现(继续 dump): %v", err)
	}
	time.Sleep(2 * time.Second)

	// ── 子模式:验证 paste 上传机制(我方 uploadInlineImage 的真站校准) ─────────
	if os.Getenv("CSDN_PROBE_PASTE") == "1" {
		probePasteUpload(t, ctx, page)
		return
	}

	// ── 子模式:校准标签流程(点「添加文章标签」→ input 可见 → type+Enter → chip) ──
	if os.Getenv("CSDN_PROBE_TAG") == "1" {
		probeTagFlow(t, page)
		return
	}

	// ── 基础 dump:校准各 selector ─────────────────────────────────────────
	// 1) 标题框。
	dump("标题框", `() => { const el=document.querySelector('#txtTitle'); return el ? JSON.stringify({tag:el.tagName, ph:el.getAttribute('placeholder'), cls:String(el.className).slice(0,60)}) : 'no #txtTitle'; }`)

	// 2) 正文编辑器(找 CKEditor iframe / contenteditable)。
	dump("正文编辑器", `() => {
		const out = {iframes: [], editables: []};
		document.querySelectorAll('iframe').forEach(el => out.iframes.push({cls: String(el.className).slice(0,60), src: (el.src||'').slice(0,60)}));
		document.querySelectorAll('[contenteditable=true]').forEach(el => out.editables.push({tag: el.tagName, cls: String(el.className).slice(0,80)}));
		out.hasCKEDITOR = !!(window.CKEDITOR && window.CKEDITOR.instances) && Object.keys(window.CKEDITOR.instances||{});
		return JSON.stringify(out);
	}`)

	// 3) 所有 file input(可能隐藏)。
	dump("file inputs", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(el=>o.push({name:el.name, accept:el.accept, cls:String(el.className).slice(0,60)})); return JSON.stringify(o); }`)

	// 4) 标签控件(触发按钮 + input)。
	dump("标签控件", `() => {
		const trig=[...document.querySelectorAll('button,span,div,a')].filter(e=>{const t=(e.textContent||'').trim(); return e.childElementCount===0 && (t==='添加文章标签'||t.includes('添加标签'));}).map(e=>({tag:e.tagName, text:(e.textContent||'').trim().slice(0,12), cls:String(e.className).slice(0,40)}));
		const inputs=[...document.querySelectorAll('input')].filter(e=>/标签|Enter/.test(e.placeholder||'')).map(e=>({ph:(e.placeholder||'').slice(0,40), cls:String(e.className).slice(0,40), visible:e.offsetParent!==null}));
		return JSON.stringify({triggers:trig.slice(0,8), inputs:inputs.slice(0,8)});
	}`)

	// 4b) 摘要框(textarea,placeholder 含「摘要」;旧蓝本 #txtSammary)。
	dump("摘要框", `() => { const ts=[...document.querySelectorAll('textarea')].map(e=>({id:e.id, ph:(e.getAttribute('placeholder')||'').slice(0,30), cls:String(e.className).slice(0,40), vis:e.offsetParent!==null})); return JSON.stringify(ts.slice(0,8)); }`)

	// 5) 发布/草稿按钮。
	dump("发布/草稿按钮", `() => {
		const o=[];
		document.querySelectorAll('button').forEach(b=>{
			const s=b.querySelector('span'); const t=(s? s.textContent : b.textContent||'').trim();
			if(t==='发布博客'||t==='保存草稿'||t.includes('发布')) o.push({text:t.slice(0,12), cls:String(b.className).slice(0,50), visible:b.offsetParent!==null});
		});
		return JSON.stringify(o.slice(0,12));
	}`)

	// 6) 工具栏图片按钮(正文插图入口,辅助判断上传方式)。
	dump("CKEditor 工具栏图片按钮", `() => {
		const o=[];
		document.querySelectorAll('.cke_toolbar a,.cke_button,[class*=image],[title*=图],[aria-label*=图]').forEach(e=>{
			const tt=e.getAttribute('title')||e.getAttribute('aria-label')||'';
			if(tt) o.push({tag:e.tagName, title:tt.slice(0,16), cls:String(e.className).slice(0,40)});
		});
		return JSON.stringify([...new Set(o.map(x=>JSON.stringify(x)))].slice(0,10));
	}`)

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "csdn_editor.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("编辑器截图: %s", shot)
	}
}

// probePasteUpload 直接调生产方法 uploadInlineImage **连传 3 张**真图,逐张报告拿到的
// csdnimg URL / 失败原因 / 耗时 —— 复现"3 张只成 2 张"的丢图问题,定位是哪张、为什么。
func probePasteUpload(t *testing.T, ctx context.Context, page *rod.Page) {
	ifr, e := page.Timeout(15 * time.Second).Element("iframe.cke_wysiwyg_frame")
	if e != nil {
		t.Fatalf("没找到 CKEditor iframe: %v", e)
	}
	fr, e := ifr.Frame()
	if e != nil {
		t.Fatalf("拿 iframe frame: %v", e)
	}
	fr = fr.Context(page.GetContext())

	tmp := t.TempDir()
	imgs, failures, _ := browserkit.DownloadImagesV2(ctx, tmp, realInlineURLs)
	for _, f := range failures {
		t.Logf("下载失败 %s: %s", f.URL, f.Reason)
	}
	if len(imgs) == 0 {
		t.Fatalf("测试图下载失败(检查联网 yxjai.cn)")
	}

	p := New(platform.Deps{})
	for i, im := range imgs {
		start := time.Now()
		url, err := p.uploadInlineImage(fr, im.LocalPath)
		t.Logf("第%d张 uploadInlineImage: url=%q err=%v 耗时=%s", i+1, url, err, time.Since(start).Round(time.Millisecond))
		// 每张传完 dump 当前编辑器里 csdnimg 真图数 / 总 img 数(看 widget 残留与丢图)。
		res, _ := fr.Eval(`() => { const all=[...document.querySelectorAll('img')]; const real=all.filter(x=>/csdnimg\.cn/.test(x.getAttribute('src')||x.src||'')||/csdnimg\.cn/.test(x.getAttribute('data-cke-saved-src')||'')); return JSON.stringify({total:all.length, real:real.length}); }`)
		if res != nil {
			t.Logf("  → 编辑器当前 img: %s", res.Value.Str())
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "csdn_paste_probe.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("paste 探针截图: %s", shot)
	}
}

// probeTagFlow 校准标签流程:点「添加文章标签」→ 输入框是否变可见 → type+Enter → 是否生成
// chip。dump 触发元素、点击后的标签 input、添加后的标签 chip,据此定 fillTags 的选择器。
func probeTagFlow(t *testing.T, page *rod.Page) {
	dump := func(label, js string) {
		res, err := page.Eval(js)
		if err != nil {
			t.Logf("[%s] eval 失败: %v", label, err)
			return
		}
		t.Logf("[%s] %s", label, res.Value.Str())
	}
	_, _ = page.Eval(`() => { window.scrollTo(0, document.body.scrollHeight); return true; }`)
	time.Sleep(800 * time.Millisecond)

	// 1) 点击前:触发元素 + 既有可见标签 input。
	dump("点击前-触发元素", `() => {
		const els=[...document.querySelectorAll('button,span,div,a')].filter(e=>(e.textContent||'').trim()==='添加文章标签');
		return JSON.stringify(els.map(e=>{const r=e.getBoundingClientRect(); return {tag:e.tagName, cls:String(e.className).slice(0,40), parentTag:e.parentElement&&e.parentElement.tagName, parentCls:e.parentElement&&String(e.parentElement.className).slice(0,40), vis:e.offsetParent!==null, w:Math.round(r.width)};}).slice(0,5));
	}`)
	dump("点击前-标签input", `() => { const ins=[...document.querySelectorAll('input')].filter(e=>/标签|Enter键入/.test(e.placeholder||'')); return JSON.stringify(ins.map(e=>({ph:(e.placeholder||'').slice(0,30), cls:String(e.className).slice(0,40), vis:e.offsetParent!==null}))); }`)

	// 2) rod 真实点击 button.tag__btn-tag(真正的触发按钮;合成 .click() 在 div 上不生效)。
	if btn, e := page.Timeout(5 * time.Second).Element(`button.tag__btn-tag`); e == nil {
		_ = btn.ScrollIntoView()
		if e2 := rod.Try(func() { btn.Timeout(5 * time.Second).MustClick() }); e2 != nil {
			t.Logf("rod 点击 button.tag__btn-tag 失败,改合成 click: %v", e2)
			_, _ = page.Eval(`() => { const b=document.querySelector('button.tag__btn-tag'); if(b) b.click(); }`)
		} else {
			t.Logf("已 rod 点击 button.tag__btn-tag")
		}
	} else {
		t.Logf("没找到 button.tag__btn-tag: %v", e)
	}
	time.Sleep(1200 * time.Millisecond)

	// 3) 点击后:标签 input 是否变可见。
	dump("点击后-标签input", `() => { const ins=[...document.querySelectorAll('input')].filter(e=>/标签|Enter键入/.test(e.placeholder||'')); return JSON.stringify(ins.map(e=>({ph:(e.placeholder||'').slice(0,30), cls:String(e.className).slice(0,40), vis:e.offsetParent!==null}))); }`)

	// 4) 对可见标签 input type + Enter。
	mark, _ := page.Eval(`() => {
		const el=[...document.querySelectorAll('input')].find(e=>/标签|Enter键入/.test(e.placeholder||'') && e.offsetParent!==null);
		if(!el) return 'no visible input';
		el.setAttribute('data-geo-tag','1');
		return 'ok';
	}`)
	if mark != nil && mark.Value.Str() == "ok" {
		if el, e := page.Element(`[data-geo-tag="1"]`); e == nil {
			_ = el.Focus()
			_ = el.Input("测试标签GEO")
			time.Sleep(400 * time.Millisecond)
			_ = el.Type(input.Enter)
			time.Sleep(1 * time.Second)
			t.Logf("已对可见 input type+Enter")
		}
	} else if mark != nil {
		t.Logf("找可见 input: %s", mark.Value.Str())
	}

	// 5) 添加后:dump 标签 chip(找出 chip 的真实选择器)。
	dump("添加后-chips候选", `() => {
		const sels=['.el_mcm-tag','[class*=tag-item]','[class*=tagItem]','[class*=articleTag] span','[class*=tagList] span','[class*=tag] span'];
		const out={};
		for(const s of sels){ try{ const t=[...document.querySelectorAll(s)].map(e=>(e.textContent||'').trim()).filter(x=>x&&x.length<=16); if(t.length) out[s]=[...new Set(t)].slice(0,8); }catch(e){} }
		return JSON.stringify(out);
	}`)
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "csdn_tag_probe.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("标签探针截图: %s", shot)
	}
}
