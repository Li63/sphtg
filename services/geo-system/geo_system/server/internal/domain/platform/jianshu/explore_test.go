package jianshu

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/input"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// TestJianshuExplore 用真 cookie 打开真编辑器,dump 标题/Kalamu/发布按钮/图片上传机制的
// 真实 DOM,用来校准 publisher.go 的 selector 与正文灌入模式。
//
//	$env:JIANSHU_EXPLORE="1"; $env:JIANSHU_COOKIE="...\jianshu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestJianshuExplore ./internal/domain/platform/jianshu/ -timeout 200s
//
// 子模式(各自单独跑,验证真 Kalamu 到底认哪种正文灌入):
//
//	$env:JIANSHU_PROBE_TYPE="1"       # 逐行 InsertText 喂 markdown + Enter,看 Kalamu 是否现场转 h2/strong(默认 type 模式)
//	$env:JIANSHU_PROBE_HTMLPASTE="1"  # 合成 paste(text/html) 喂 HTML,看 Kalamu 是否保留 h2/strong(htmlpaste 模式)
//	$env:JIANSHU_PROBE_PASTE="1"      # 合成 paste 图片 File,看简书是否上传并落 jianshu.io src(uploadInlineImage)
func TestJianshuExplore(t *testing.T) {
	if os.Getenv("JIANSHU_EXPLORE") != "1" {
		t.Skip("未设 JIANSHU_EXPLORE=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("JIANSHU_COOKIE"))
	if v == "" {
		t.Skip("需 JIANSHU_COOKIE")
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
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("JIANSHU_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(defaultEditorURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	// 简书会跳到最近草稿;点「新建文章」开空白草稿便于探针。
	(&Publisher{}).clickByTexts(page, 4*time.Second, "新建文章")
	if _, err := browserkit.WaitVisibleBy(page, "css", editorSel, "", 25*time.Second); err != nil {
		t.Logf("Kalamu 编辑器未出现(继续 dump): %v", err)
	}
	time.Sleep(1500 * time.Millisecond)

	dump := func(label, js string) {
		res, err := page.Eval(js)
		if err != nil {
			t.Logf("[%s] eval 失败: %v", label, err)
			return
		}
		t.Logf("[%s] %s", label, res.Value.Str())
	}

	switch {
	case os.Getenv("JIANSHU_PROBE_TOOLBAR") == "1":
		probeToolbar(t, page)
		return
	case os.Getenv("JIANSHU_PROBE_TYPE") == "1":
		probeTypeMode(t, page)
		return
	case os.Getenv("JIANSHU_PROBE_HTMLPASTE") == "1":
		probeHTMLPasteMode(t, page)
		return
	case os.Getenv("JIANSHU_PROBE_PASTE") == "1":
		probePasteUpload(t, ctx, page)
		return
	}

	// ── 基础 dump:校准各 selector ─────────────────────────────────────────
	// 1) 标题框候选(本包用 input[type=text]:not([placeholder]):not([name]))。
	dump("标题框候选", `() => {
		const o=[];
		document.querySelectorAll('input[type="text"]').forEach(el=>o.push({
			name:el.name||'', ph:el.getAttribute('placeholder')||'', cls:String(el.className).slice(0,50),
			val:(el.value||'').slice(0,20), visible:el.offsetParent!==null
		}));
		return JSON.stringify(o.slice(0,10));
	}`)

	// 2) 正文编辑器(Kalamu contenteditable)。
	dump("正文编辑器", `() => {
		const out={editables:[]};
		document.querySelectorAll('[contenteditable=true]').forEach(el=>out.editables.push({
			tag:el.tagName, cls:String(el.className).slice(0,80), kalamu:String(el.className).includes('kalamu')
		}));
		return JSON.stringify(out);
	}`)

	// 3) 所有 file input(可能隐藏;判图片上传是否走 input)。
	dump("file inputs", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(el=>o.push({name:el.name, accept:el.accept, cls:String(el.className).slice(0,50)})); return JSON.stringify(o); }`)

	// 4) 发布按钮(a[data-action=publicize])与「新建文章」入口。
	dump("发布/新建按钮", `() => {
		const o=[];
		document.querySelectorAll('a,button,[role="button"]').forEach(b=>{
			const t=(b.textContent||'').trim();
			const act=b.getAttribute&&b.getAttribute('data-action')||'';
			if(act==='publicize'||t==='发布文章'||t==='新建文章'||t==='直接发布') o.push({tag:b.tagName, act:act, text:t.slice(0,12), visible:b.offsetParent!==null});
		});
		return JSON.stringify(o.slice(0,12));
	}`)

	// 5) 自动保存指示(「已保存」文本)。
	dump("自动保存指示", `() => { const t=document.body.innerText||''; return JSON.stringify({has已保存: t.includes('已保存'), has保存中: t.includes('保存中')}); }`)

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "jianshu_editor.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("编辑器截图: %s", shot)
	}
}

// probeToolbar 自动探简书工具栏:dump 所有工具栏按钮(标题/类/svg)→ 输入一行文字选中后点
// 「标题」按钮看是否变 heading → dump file input 前后,点「图片」按钮看是否出隐藏 file input。
// 用来确定 Kalamu 原生格式化/上传入口(敲 markdown 不转、粘 HTML 降级后的可靠路径)。
func probeToolbar(t *testing.T, page *rod.Page) {
	editor, err := page.Element(editorSel)
	if err != nil {
		t.Fatalf("没找到 Kalamu 编辑器: %v", err)
	}

	// 1) dump 工具栏所有 fa 图标按钮(全类 + rect.x 排序),据此定位「图片」按钮(无文本图标)。
	res, _ := page.Eval(`() => {
		const o=[];
		document.querySelectorAll('a,button,i,span').forEach(b=>{
			const cls=String(b.className||'');
			if(!/\bfa\b|fa-|write-icon|icon/i.test(cls)) return;
			const r=b.getBoundingClientRect();
			if(r.width===0&&r.height===0) return;
			o.push({tag:b.tagName, txt:(b.textContent||'').trim().slice(0,6), cls:cls.slice(0,50), x:Math.round(r.x), y:Math.round(r.y)});
		});
		o.sort((a,b)=> a.y-b.y || a.x-b.x);
		return JSON.stringify(o.slice(0,30));
	}`)
	if res != nil {
		t.Logf("⭐ 工具栏 fa 图标(按位置): %s", res.Value.Str())
	}

	// 2) 标题测试:输入文字 → 全选 → JS .click() 文本精确「H2」的 fa 链接(无视可见性) → 看 DOM。
	_ = editor.Focus()
	_, _ = page.Eval(`(sel)=>{const e=document.querySelector(sel); if(e){e.focus();} }`, editorSel)
	_ = page.InsertText("探针测试标题文字")
	time.Sleep(500 * time.Millisecond)
	_, _ = page.Eval(`(sel)=>{const e=document.querySelector(sel); if(e){e.focus(); const r=document.createRange(); r.selectNodeContents(e); const s=getSelection(); s.removeAllRanges(); s.addRange(r);} }`, editorSel)
	time.Sleep(300 * time.Millisecond)
	clicked, _ := page.Eval(`() => {
		// 先点开标题下拉(可见的 H1 按钮),再点 H2 选项;两步都用 JS .click()。
		const heads=[...document.querySelectorAll('a,button,li,span')].filter(e=>/^(H1|H2|H3)$/.test((e.textContent||'').trim()));
		const open=heads.find(e=>(e.textContent||'').trim()==='H1');
		if(open) open.click();
		const h2=heads.find(e=>(e.textContent||'').trim()==='H2');
		if(!h2) return '(没找到H2)';
		h2.click();
		return '已点H2 cls='+String(h2.className).slice(0,30);
	}`)
	if clicked != nil {
		t.Logf("标题H2按钮: %s", clicked.Value.Str())
	}
	time.Sleep(800 * time.Millisecond)
	res2, _ := page.Eval(`(sel)=>{const b=document.querySelector(sel); if(!b) return '(no editor)'; return JSON.stringify({h1h2h3:b.querySelectorAll('h1,h2,h3').length, htmlHead:(b.innerHTML||'').slice(0,200)});}`, editorSel)
	if res2 != nil {
		t.Logf("⭐ 点H2后编辑器 DOM: %s", res2.Value.Str())
	}

	// 3) 图片测试:dump file input 前 → 点工具栏第 2 个 fa 图标(图片)→ dump file input 后。
	before, _ := page.Eval(`() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>o.push({accept:e.accept||'(any)', cls:String(e.className).slice(0,30)})); return JSON.stringify(o); }`)
	t.Logf("点图片前 file inputs: %s", strOf(before))
	imgClick, _ := page.Eval(`() => {
		// 工具栏 fa 图标按 x 排序,跳过加粗(B/fa-bold),取图片(fa-image/picture 或第 2 个)。
		const icons=[...document.querySelectorAll('a,button,i')].filter(b=>{
			const cls=String(b.className||''); const r=b.getBoundingClientRect();
			return /\bfa\b|fa-/i.test(cls) && r.width>0 && r.y<200 && (b.textContent||'').trim()==='';
		}).sort((a,b)=>a.getBoundingClientRect().x-b.getBoundingClientRect().x);
		let img=icons.find(b=>/image|picture|img|photo/i.test(String(b.className)));
		if(!img) img=icons[1]; // 第 2 个图标多半是图片(第 1 个是加粗)
		if(!img) return '(没找到图片图标)';
		img.click();
		return '已点图标 cls='+String(img.className).slice(0,40);
	}`)
	if imgClick != nil {
		t.Logf("图片按钮: %s", imgClick.Value.Str())
	}
	time.Sleep(1500 * time.Millisecond)
	after, _ := page.Eval(`() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>o.push({accept:e.accept||'(any)', cls:String(e.className).slice(0,30), vis:e.offsetParent!==null})); return JSON.stringify(o); }`)
	t.Logf("⭐ 点图片后 file inputs: %s", strOf(after))
	// 也看是否弹了上传 modal。
	modal, _ := page.Eval(`() => { const o=[]; document.querySelectorAll('[class*=modal],[class*=Modal],[class*=dialog],[class*=upload]').forEach(e=>{if(e.offsetParent!==null){const r=e.getBoundingClientRect(); if(r.width>150&&r.height>100) o.push(e.tagName+'.'+String(e.className).slice(0,40));}}); return JSON.stringify(o.slice(0,6)); }`)
	t.Logf("点图片后弹窗: %s", strOf(modal))

	shot(t, page, "jianshu_probe_toolbar.png")
}

// strOf 取 eval 结果字符串(nil 安全)。
func strOf(res *proto.RuntimeRemoteObject) string {
	if res == nil {
		return "(nil)"
	}
	return res.Value.Str()
}

// probeTypeMode 逐行 InsertText 喂 markdown + 真 Enter,看真 Kalamu 是否现场转成 h2/strong
// (验证默认 type 模式在真站是否成立 —— 这是本平台最大的不确定点)。
func probeTypeMode(t *testing.T, page *rod.Page) {
	editor, err := page.Element(editorSel)
	if err != nil {
		t.Fatalf("没找到 Kalamu 编辑器: %v", err)
	}
	_ = editor.Focus()
	_, _ = page.Eval(`(sel)=>{const e=document.querySelector(sel); if(e){e.focus(); const r=document.createRange(); r.selectNodeContents(e); r.collapse(false); const s=getSelection(); s.removeAllRanges(); s.addRange(r);} }`, editorSel)

	steps := []string{"## 探针二级标题", "这是**探针加粗**与普通文字。", "- 探针列表项一", "- 探针列表项二"}
	for _, ln := range steps {
		_ = page.InsertText(ln)
		_ = page.Keyboard.Type(input.Enter)
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(1500 * time.Millisecond)

	res, _ := page.Eval(`(sel)=>{
		const b=document.querySelector(sel); if(!b) return '(no editor)';
		const t=b.innerText||'';
		return JSON.stringify({
			h2:b.querySelectorAll('h2').length,
			h1h2h3:b.querySelectorAll('h1,h2,h3').length,
			strong:b.querySelectorAll('strong,b').length,
			ul:b.querySelectorAll('ul,ol').length,
			rawHashes:(t.match(/##/g)||[]).length,
			rawStars:(t.match(/\*\*/g)||[]).length,
			htmlHead: (b.innerHTML||'').slice(0,300)
		});
	}`, editorSel)
	if res != nil {
		t.Logf("⭐ type 模式探针结果: %s", res.Value.Str())
		s := res.Value.Str()
		if strings.Contains(s, `"rawHashes":0`) && strings.Contains(s, `"rawStars":0`) && !strings.Contains(s, `"h1h2h3":0`) {
			t.Logf("✅✅ type 模式在真 Kalamu 成立:markdown 被现场转成 h2/strong(默认 BodyMode=type 可用)")
		} else {
			t.Logf("⚠️ type 模式疑似不成立(还残留 ## / ** 或没出 h2)—— 改用 JIANSHU_BODY_MODE=htmlpaste,并跑 JIANSHU_PROBE_HTMLPASTE 验证")
		}
	}
	shot(t, page, "jianshu_probe_type.png")
}

// probeHTMLPasteMode 合成 paste(text/html) 喂 HTML,看真 Kalamu 是否保留 h2/strong(验证
// htmlpaste 退化模式是否成立)。
func probeHTMLPasteMode(t *testing.T, page *rod.Page) {
	editor, err := page.Element(editorSel)
	if err != nil {
		t.Fatalf("没找到 Kalamu 编辑器: %v", err)
	}
	_ = editor.Focus()
	html := `<h2>探针二级标题</h2><p>这是<strong>探针加粗</strong>与普通文字。</p><ul><li>列表项一</li><li>列表项二</li></ul>`
	_, err = page.Eval(`(sel, html) => {
		const ed=document.querySelector(sel)||document.activeElement; if(!ed) return false;
		ed.focus();
		const dt=new DataTransfer();
		try{dt.setData('text/html',html);}catch(e){}
		try{dt.setData('text/plain','');}catch(e){}
		const evt=new ClipboardEvent('paste',{bubbles:true,cancelable:true});
		Object.defineProperty(evt,'clipboardData',{value:dt});
		ed.dispatchEvent(evt);
		return true;
	}`, editorSel, html)
	if err != nil {
		t.Fatalf("派发 paste(text/html): %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	res, _ := page.Eval(`(sel)=>{
		const b=document.querySelector(sel); if(!b) return '(no editor)';
		const t=b.innerText||'';
		return JSON.stringify({
			h1h2h3:b.querySelectorAll('h1,h2,h3').length,
			strong:b.querySelectorAll('strong,b').length,
			ul:b.querySelectorAll('ul,ol').length,
			rawHashes:(t.match(/##/g)||[]).length,
			htmlHead:(b.innerHTML||'').slice(0,300)
		});
	}`, editorSel)
	if res != nil {
		t.Logf("⭐ htmlpaste 模式探针结果: %s", res.Value.Str())
		if strings.Contains(res.Value.Str(), `"h1h2h3":0`) {
			t.Logf("⚠️ Kalamu 没接受 HTML 粘贴(h2 为 0)—— htmlpaste 也不行的话,回到 type 模式并细调逐字 InsertText 节奏")
		} else {
			t.Logf("✅ htmlpaste 模式可用:Kalamu 接受 paste(text/html) 保留 h2/strong(可设 JIANSHU_BODY_MODE=htmlpaste)")
		}
	}
	shot(t, page, "jianshu_probe_htmlpaste.png")
}

// probePasteUpload 下载一张真图,合成 paste 喂进 Kalamu,轮询看简书是否把它上传并落了
// jianshu.io 的 img src —— 验证 uploadInlineImage 的可行性。
func probePasteUpload(t *testing.T, ctx context.Context, page *rod.Page) {
	editor, err := page.Element(editorSel)
	if err != nil {
		t.Fatalf("没找到 Kalamu 编辑器: %v", err)
	}
	_ = editor.Focus()

	tmp := t.TempDir()
	imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, realInlineURLs[:1])
	if len(imgs) == 0 {
		t.Fatalf("测试图下载失败(检查联网 yxjai.cn)")
	}
	data, err := os.ReadFile(imgs[0].LocalPath)
	if err != nil {
		t.Fatalf("读图: %v", err)
	}
	b64 := base64.StdEncoding.EncodeToString(data)

	_, _ = page.Eval(`() => { document.querySelectorAll('img').forEach(im=>im.setAttribute('data-geo-seen','1')); return true; }`)
	if _, err := page.Eval(`(sel, b64) => {
		const ed=document.querySelector(sel)||document.activeElement;
		const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
		const file = new File([arr], 'probe.png', {type:'image/png'});
		const dt = new DataTransfer(); dt.items.add(file);
		const evt = new ClipboardEvent('paste', {clipboardData: dt, bubbles:true, cancelable:true});
		Object.defineProperty(evt, 'clipboardData', {value: dt});
		ed.focus(); ed.dispatchEvent(evt);
		return true;
	}`, editorSel, b64); err != nil {
		t.Fatalf("派发 paste: %v", err)
	}

	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		res, _ := page.Eval(`() => { const o=[]; document.querySelectorAll('img:not([data-geo-seen])').forEach(im=>o.push((im.getAttribute('src')||im.src||'').slice(0,90))); return JSON.stringify(o); }`)
		if res != nil {
			s := res.Value.Str()
			if s != "[]" {
				t.Logf("paste 后新 img src: %s", s)
				if strings.Contains(s, "jianshu.io") {
					t.Logf("✅✅ 合成 paste 上传可行:已落 jianshu.io URL(uploadInlineImage 可用)")
					return
				}
			}
		}
		time.Sleep(1500 * time.Millisecond)
	}
	t.Logf("⚠️ 30s 内未拿到 jianshu.io URL —— 简书可能不支持合成 paste 上传,需改走工具栏图片对话框。看上面 dump 的真实 img src 调整 uploadInlineImage")
	shot(t, page, "jianshu_paste_probe.png")
}

// shot 存全屏截图到 %TEMP%\<name>。
func shot(t *testing.T, page *rod.Page, name string) {
	t.Helper()
	if data, e := page.Screenshot(true, nil); e == nil {
		p := filepath.Join(os.TempDir(), name)
		_ = os.WriteFile(p, data, 0o644)
		t.Logf("截图: %s", p)
	}
}
