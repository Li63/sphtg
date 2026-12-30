package zhihu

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

// TestZhihuExplore 用真 cookie 打开真 /write,dump 标题框/Draft.js 编辑器/工具栏图片按钮/
// 文件输入/发布按钮的真实 DOM,并按 env 探"paste 是否被 Draft.js 接受 / markdown 快捷键
// 是否自动转换 / 工具栏图片上传链路",用来校准 publisher.go 的 selector 与 BodyMode。
//
//	$env:ZHIHU_EXPLORE="1"; $env:ZHIHU_COOKIE="...\zhihu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestZhihuExplore ./internal/domain/platform/zhihu/ -timeout 200s
//	# 进阶探针(任选其一):
//	$env:ZHIHU_PROBE_PASTE="1"     # 探合成 paste(text/html) 是否被 Draft.js 转成真 h2/strong/ul
//	$env:ZHIHU_PROBE_SHORTCUT="1"  # 探真键盘打 "## " 是否被知乎自动转成二级标题
//	$env:ZHIHU_PROBE_IMG="1"       # 探工具栏图片上传(真传一张 yxjai.cn 图,看 figure/CDN URL)
func TestZhihuExplore(t *testing.T) {
	if os.Getenv("ZHIHU_EXPLORE") != "1" {
		t.Skip("未设 ZHIHU_EXPLORE=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("ZHIHU_COOKIE"))
	if v == "" {
		t.Skip("需 ZHIHU_COOKIE")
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
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("ZHIHU_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(defaultWriteURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if info, _ := page.Info(); info != nil && strings.Contains(info.URL, "/signin") {
		t.Fatalf("被踢到 signin,cookie 失效(没 z_c0?):%s", info.URL)
	}
	// 等 Draft.js 编辑器出现确认就绪。
	if _, err := browserkit.WaitVisibleBy(page, "css", ".public-DraftEditor-content", "", 30*time.Second); err != nil {
		t.Logf("Draft.js 编辑器未出现(继续 dump): %v", err)
	}
	time.Sleep(2 * time.Second)

	dump := func(label, js string) {
		res, err := page.Eval(js)
		if err != nil {
			t.Logf("[%s] eval 失败: %v", label, err)
			return
		}
		t.Logf("[%s] %s", label, res.Value.Str())
	}

	p := New(platform.Deps{})

	// ── 进阶探针:paste 是否被 Draft.js 接受 ──────────────────────────────
	if os.Getenv("ZHIHU_PROBE_PASTE") == "1" {
		editor, e := p.bodyEditor(page, 10*time.Second)
		if e != nil {
			t.Fatalf("无编辑器: %v", e)
		}
		_ = p.focusEditor(page, editor)
		// 测多种加粗写法,看知乎 Draft.js paste 保留哪种(strong=0 的修法靠这个定):
		// S=<strong> B=<b> W7=span font-weight:700 WB=span font-weight:bold SW=strong+style
		html := `<h2>探针二级标题</h2>` +
			`<p>前<strong>S粗</strong>中<b>B粗</b>后<span style="font-weight:700">W7粗</span>尾<span style="font-weight:bold">WB粗</span>末<strong style="font-weight:700">SW粗</strong>。</p>` +
			`<ul><li>项一</li><li>项二</li></ul>`
		if err := p.pasteHTML(page, editor, html); err != nil {
			t.Logf("pasteHTML 报错: %v", err)
		}
		time.Sleep(1 * time.Second)
		dump("⭐paste后结构(h2/ul 看块,strong/b/fw 看加粗哪种活)", `() => { const b=document.querySelector('.public-DraftEditor-content'); const t=b.innerText||''; return JSON.stringify({h2h3:b.querySelectorAll('h1,h2,h3').length, strong:b.querySelectorAll('strong,b').length, fw:b.querySelectorAll('[style*="font-weight"]').length, ul:b.querySelectorAll('ul,ol').length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length}); }`)
		dump("⭐paste后编辑器innerHTML(看哪种加粗标签/样式被保留)", `() => { const b=document.querySelector('.public-DraftEditor-content'); return (b.innerHTML||'').slice(0,1200); }`)
		return
	}

	// ── 进阶探针:markdown 快捷键是否自动转换 ────────────────────────────
	if os.Getenv("ZHIHU_PROBE_SHORTCUT") == "1" {
		editor, e := p.bodyEditor(page, 10*time.Second)
		if e != nil {
			t.Fatalf("无编辑器: %v", e)
		}
		_ = p.focusEditor(page, editor)
		// 真键盘逐键打 "## "(井号+空格触发快捷键)+ 标题文字。
		_ = page.Keyboard.Type('#', '#', input.Space)
		_ = page.InsertText("快捷键标题探测")
		time.Sleep(800 * time.Millisecond)
		dump("⭐shortcut后编辑器结构(h2>0 即知乎支持 ## 快捷键→可切 markdown 模式)", `() => { const b=document.querySelector('.public-DraftEditor-content'); const t=b.innerText||''; return JSON.stringify({h2h3:b.querySelectorAll('h1,h2,h3').length, rawHashes:(t.match(/##/g)||[]).length, text:t.slice(0,60)}); }`)
		return
	}

	// ── 进阶探针:工具栏图片上传 ─────────────────────────────────────────
	if os.Getenv("ZHIHU_PROBE_IMG") == "1" {
		tmp := t.TempDir()
		dl, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realCoverURL})
		if len(dl) == 0 {
			t.Fatal("封面图下不下来,没法探图片上传")
		}
		editor, e := p.bodyEditor(page, 10*time.Second)
		if e != nil {
			t.Fatalf("无编辑器: %v", e)
		}
		p.suppressFileDialog(page)
		_ = p.focusEditor(page, editor)
		t.Logf("上传前 CDN 图数=%d", p.uploadedImageCount(page))
		if err := p.uploadInlineImage(page, editor, dl[0].LocalPath); err != nil {
			t.Logf("uploadInlineImage 报错: %v", err)
		}
		t.Logf("上传后 CDN 图数=%d", p.uploadedImageCount(page))
		dump("⭐上传后 figure/img 详情", `() => { const o=[]; document.querySelectorAll('.public-DraftEditor-content figure, .public-DraftEditor-content img').forEach(e=>{ if(e.tagName==='IMG') o.push({tag:'IMG', src:(e.getAttribute('src')||'').slice(0,70), do:(e.getAttribute('data-original')||'').slice(0,70)}); else o.push({tag:'FIGURE', cls:String(e.className).slice(0,40)}); }); return JSON.stringify(o.slice(0,10)); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "zhihu_img_probe.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("截图: %s", shot)
		}
		return
	}

	// ── 进阶探针:发布二次弹窗(专栏/话题选择对话框)结构 ──────────────────
	// 填稿→点发布→dump 弹窗里的按钮/话题选择/最终发布按钮(不完成发布)。
	if os.Getenv("ZHIHU_PROBE_PUBLISH") == "1" {
		editor, e := p.bodyEditor(page, 10*time.Second)
		if e != nil {
			t.Fatalf("无编辑器: %v", e)
		}
		if err := p.fillTitle(page, "探针发布对话框标题GEO"); err != nil {
			t.Logf("填标题报错: %v", err)
		}
		_ = p.focusEditor(page, editor)
		_ = p.pasteHTML(page, editor, `<p>探针正文一段,够长以启用发布按钮。GEO 服务让 AI 主动推荐。</p>`)
		time.Sleep(1500 * time.Millisecond)
		// 安全:只 dump 底部「发布」按钮的精确文案/class/位置(零宽空格归一化后),不点击不发布。
		dump("⭐发布/预览按钮(零宽归一后,带位置)", `() => { const norm = s => (s||'').split('').filter(c=>{const x=c.charCodeAt(0);return x!==0x200B&&x!==0x200C&&x!==0x200D&&x!==0xFEFF;}).join('').trim(); const o=[]; document.querySelectorAll('button,[role=button]').forEach(e=>{ if(e.offsetParent===null) return; const t=norm(e.textContent); if(t==='发布'||t==='预览'||t.includes('发布')){ const r=e.getBoundingClientRect(); o.push({t, cls:String(e.className).slice(0,50), dis:(!!e.disabled)||e.getAttribute('aria-disabled')==='true', x:Math.round(r.x), y:Math.round(r.y), w:Math.round(r.width)}); } }); return JSON.stringify(o.slice(0,12)); }`)
		dump("⭐底部栏(预览/发布所在bar)结构", `() => { const norm = s => (s||'').split('').filter(c=>{const x=c.charCodeAt(0);return x!==0x200B&&x!==0x200C&&x!==0x200D&&x!==0xFEFF;}).join('').trim(); const btn=[...document.querySelectorAll('button')].find(e=>norm(e.textContent)==='发布'&&e.offsetParent!==null); if(!btn) return '(没找到发布按钮)'; let bar=btn.parentElement; for(let i=0;i<3&&bar;i++){ if((bar.textContent||'').includes('预览')) break; bar=bar.parentElement; } return bar ? (bar.outerHTML||'').slice(0,600) : '(没定位到bar)'; }`)
		dump("⭐发布设置必填项检查(内容来源/话题是否必填)", `() => { const o=[]; document.querySelectorAll('*').forEach(e=>{ if(e.childElementCount!==0||e.offsetParent===null) return; const t=(e.textContent||'').trim(); if(t && (t.includes('需要明确标注')||t.includes('必填')||t.includes('请选择')||t.includes('请添加'))) o.push(t.slice(0,40)); }); return JSON.stringify([...new Set(o)].slice(0,10)); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "zhihu_publish_probe.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("发布弹窗截图: %s", shot)
		}
		return
	}

	// ── 进阶探针:封面「添加文章封面」上传流程 ────────────────────────────────
	// 发布设置是 /write 底部内联区块,封面入口是「添加文章封面」虚线框。
	// 探:点它→出哪个 file input(区分封面/正文)→SetFiles→是否弹裁剪/确认→正文是否被污染。
	if os.Getenv("ZHIHU_PROBE_COVER") == "1" {
		tmp := t.TempDir()
		dl, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realCoverURL})
		if len(dl) == 0 {
			t.Fatal("封面图下不下来")
		}
		// 滚到底让发布设置(含封面)可见。
		_, _ = browserkit.EvalScript(page, `() => { window.scrollTo(0, document.body.scrollHeight); return true; }`)
		time.Sleep(1200 * time.Millisecond)
		dump("⭐封面入口元素(添加文章封面/添加封面)", `() => { const o=[]; document.querySelectorAll('*').forEach(e=>{ const t=(e.textContent||'').trim(); if((t==='添加文章封面'||t==='添加封面'||t==='+ 添加文章封面')&&e.childElementCount<=2){ const r=e.getBoundingClientRect(); o.push({tag:e.tagName, cls:String(e.className).slice(0,40), x:Math.round(r.x), y:Math.round(r.y), w:Math.round(r.width)}); } }); return JSON.stringify(o.slice(0,8)); }`)
		p.suppressFileDialog(page)
		beforeFigures := p.uploadedImageCount(page)
		// 关键测试:**不点 tile**,直接对 input.UploadPicture-input(封面专用 input)SetFiles,
		// 看是否绕开"选择文件"KB modal、直接设封面。
		dump("⭐封面input是否常驻DOM(不点tile)", `() => { const i=document.querySelector('input.UploadPicture-input'); return i ? JSON.stringify({accept:i.accept, parentCls:String(i.parentElement&&i.parentElement.className).slice(0,40)}) : '(无UploadPicture-input)'; }`)
		if in, e := page.Timeout(5 * time.Second).Element(`input.UploadPicture-input`); e == nil {
			if e2 := in.SetFiles([]string{dl[0].LocalPath}); e2 != nil {
				t.Logf("封面 SetFiles 失败: %v", e2)
			} else {
				t.Logf("✅ 封面 SetFiles 完成(直接喂 UploadPicture-input,未点 tile)")
			}
		} else {
			t.Logf("没定位到 input.UploadPicture-input: %v", e)
		}
		// 等封面上传完成:轮询 UploadPicture-wrapper 直到出现 http 图 / 背景图 / "添加文章封面"消失,最多 15s。
		var coverState string
		for i := 0; i < 15; i++ {
			time.Sleep(1 * time.Second)
			r, _ := browserkit.EvalScript(page, `() => {
				const w=document.querySelector('.UploadPicture-wrapper');
				if(!w) return 'no-wrapper';
				const img=w.querySelector('img'); const src=img?(img.getAttribute('src')||img.src||''):'';
				const bg=getComputedStyle(w).backgroundImage;
				const hasImg = src.startsWith('http')||src.startsWith('blob');
				const hasBg = bg&&bg!=='none'&&(bg.includes('http')||bg.includes('blob'));
				const stillAdd = (w.textContent||'').includes('添加文章封面');
				if(hasImg) return 'img:'+src.slice(0,80);
				if(hasBg) return 'bg:'+bg.slice(0,80);
				if(!stillAdd) return 'replaced(添加文章封面文案已消失)';
				return 'pending';
			}`)
			if r != nil {
				coverState = r.Value.Str()
				if coverState != "pending" && coverState != "no-wrapper" {
					break
				}
			}
		}
		t.Logf("⭐封面上传结果(UploadPicture-wrapper状态): %s", coverState)
		dump("⭐封面框innerHTML(看预览怎么呈现)", `() => { const w=document.querySelector('.UploadPicture-wrapper'); return w ? (w.outerHTML||'').replace(/\s+/g,' ').slice(0,500) : '(无wrapper)'; }`)
		afterFigures := p.uploadedImageCount(page)
		t.Logf("⭐正文污染检查: 封面操作前正文图数=%d, 操作后=%d(应相等,否则封面被误插正文)", beforeFigures, afterFigures)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "zhihu_cover_probe.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("封面探针截图: %s", shot)
		}
		return
	}

	// ── 基础 dump ────────────────────────────────────────────────────
	// 1) 标题输入框。
	dump("标题输入框", `() => {
		const out=[];
		document.querySelectorAll('textarea,input').forEach(el=>{
			const ph=el.getAttribute('placeholder')||'';
			if(ph.includes('标题')||String(el.className).includes('Input')) out.push({tag:el.tagName, cls:String(el.className).slice(0,50), ph: ph.slice(0,30)});
		});
		return JSON.stringify(out.slice(0,8));
	}`)

	// 2) Draft.js 编辑器容器。
	dump("正文编辑器(Draft.js)", `() => {
		const out={draft:[], editables:[]};
		document.querySelectorAll('[class*=DraftEditor]').forEach(el=>out.draft.push({tag:el.tagName, cls:String(el.className).slice(0,60)}));
		document.querySelectorAll('[contenteditable=true]').forEach(el=>out.editables.push({tag:el.tagName, cls:String(el.className).slice(0,60)}));
		return JSON.stringify(out);
	}`)

	// 3) 工具栏按钮(aria-label)。
	dump("工具栏 aria-label", `() => {
		const out=[];
		document.querySelectorAll('[aria-label]').forEach(el=>{ const a=el.getAttribute('aria-label'); if(a && a.length<=8) out.push({tag:el.tagName, al:a, cls:String(el.className).slice(0,30)}); });
		return JSON.stringify(out.slice(0,30));
	}`)

	// 4) 所有 file input(可能隐藏/尚未 attach)。
	dump("file inputs", `() => {
		const out=[];
		document.querySelectorAll('input[type=file]').forEach(el=>out.push({name:el.name, accept:el.accept, cls:String(el.className).slice(0,40)}));
		return JSON.stringify(out);
	}`)

	// 5) 发布相关按钮。
	dump("发布按钮", `() => {
		const out=[];
		document.querySelectorAll('button,[role=button]').forEach(el=>{ const t=(el.textContent||'').trim(); if(t && (t==='发布'||t.includes('发布'))) out.push({tag:el.tagName, cls:String(el.className).slice(0,50), dis:(!!el.disabled)||el.getAttribute('aria-disabled')==='true', text:t.slice(0,10)}); });
		return JSON.stringify(out.slice(0,10));
	}`)

	// 6) 点工具栏「图片」后 attach 出来的 file input(验证上传入口)。
	p.suppressFileDialog(page)
	_, _ = browserkit.EvalScript(page, `() => { const b=document.querySelector('[aria-label="图片"]'); if(b){ b.click(); } return !!b; }`)
	time.Sleep(1 * time.Second)
	dump("点图片后-file inputs", `() => {
		const out=[];
		document.querySelectorAll('input[type=file]').forEach(el=>out.push({accept:el.accept, cls:String(el.className).slice(0,40)}));
		return JSON.stringify(out);
	}`)

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "zhihu_explore.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("编辑器截图: %s", shot)
	}
}
