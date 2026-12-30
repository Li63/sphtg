package netease

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// imgDumpJS dump 编辑器内图片 + 全页大图(含 CDN host),判图床上传是否成功。
const imgDumpJS = `() => {
	const o=[];
	document.querySelectorAll('.public-DraftEditor-content img,[class*=editor] img,[class*=rich-editor] img,figure img').forEach(e=>{const s=e.getAttribute('src')||'';if(s)o.push(s.slice(0,90));});
	const all=[];
	document.querySelectorAll('img').forEach(e=>{const s=e.getAttribute('src')||'';if(s.startsWith('http')&&(e.naturalWidth||0)>50)all.push(s.slice(0,80));});
	return JSON.stringify({editorImgs:o.slice(0,8), allBigImgs:[...new Set(all)].slice(0,12)});
}`

// TestNeteaseExplore 用真 cookie 打开真编辑器,dump 标题框/正文编辑器(iframe?
// contenteditable?Quill/ProseMirror?)/封面控件/文件输入/发布按钮的真实 DOM,
// 用来校准 publisher.go 的 selector —— 网易号 publish 的 DOM 从未在真站确认过,
// **真发前先跑这个**。移植旧 Python scripts/explore_netease_editor.py 思路。
//
//	$env:NETEASE_EXPLORE="1"; $env:NETEASE_COOKIE="...\netease-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestNeteaseExplore ./internal/domain/platform/netease/ -timeout 240s
//
// 子探针:
//
//	$env:NETEASE_PROBE_EDIT="1"   # 探正文编辑器对 insertHTML(h2/strong/ul/img)的接受度
//	$env:NETEASE_PROBE_COVER="1"  # 点封面控件,观察弹窗/file input/确定按钮文案
func TestNeteaseExplore(t *testing.T) {
	if os.Getenv("NETEASE_EXPLORE") != "1" {
		t.Skip("未设 NETEASE_EXPLORE=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("NETEASE_COOKIE"))
	if v == "" {
		t.Skip("需 NETEASE_COOKIE")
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

	ctx, cancel := context.WithTimeout(context.Background(), 220*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("NETEASE_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	// 打开编辑器(逐个候选 URL 尝试,记录哪个真出了标题框)。
	editorURL := os.Getenv("NETEASE_EDITOR_URL")
	if editorURL != "" {
		openAndWait(t, page, editorURL)
	} else {
		for _, u := range editorURLCandidates {
			final := openAndWait(t, page, u)
			t.Logf("候选编辑器 URL %s -> final=%s", u, final)
			if has, _ := browserkit.HasElementBy(page, "css", titleSelector, "", 5*time.Second); has {
				t.Logf("⭐ 该 URL 出现了标题框,认定为编辑器:%s", u)
				break
			}
		}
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

	// 当前 URL + 风控判定(用真 publisher 的 classifyGate)。
	if info, _ := page.Info(); info != nil {
		t.Logf("当前 URL=%s title=%q", info.URL, info.Title)
	}
	p := New(platform.Deps{})
	sig := p.classifyGate(page)
	t.Logf("classifyGate => kind=%d detail=%s", sig.kind, sig.detail)

	if os.Getenv("NETEASE_PROBE_EDIT") == "1" {
		probeEditorInsertHTML(t, page)
		return
	}
	if os.Getenv("NETEASE_PROBE_COVER") == "1" {
		probeCover(t, ctx, page)
		return
	}
	if os.Getenv("NETEASE_PROBE_SPA") == "1" {
		probeSPA(t, page)
		return
	}
	if os.Getenv("NETEASE_PROBE_IMG") == "1" {
		probeImageUpload(t, ctx, page)
		return
	}
	if os.Getenv("NETEASE_PROBE_CONTENT") == "1" {
		probeContent(t, page)
		return
	}
	if os.Getenv("NETEASE_PROBE_PUBLISH") == "1" {
		probePublishDialog(t, ctx, page, cookies)
		return
	}
	if os.Getenv("NETEASE_PROBE_TITLE") == "1" {
		probeTitle(t, page)
		return
	}
	if os.Getenv("NETEASE_PROBE_INSPECT") == "1" {
		probeInspect(t, ctx, page, cookies)
		return
	}

	// 1) 标题输入框候选命中情况。
	dump("标题候选", `() => {
		const sels = ["input[placeholder*='标题']","textarea[placeholder*='标题']","input[placeholder*='请输入']","input.title","[contenteditable=true][data-placeholder*='标题']"];
		const out=[];
		for (const s of sels) { const e=document.querySelector(s); if(e) out.push({sel:s, tag:e.tagName, ph:e.getAttribute('placeholder')||e.getAttribute('data-placeholder')||'', cls:String(e.className).slice(0,60)}); }
		return JSON.stringify(out);
	}`)

	// 2) 正文编辑器候选(全面 dump:contenteditable 含隐藏、textarea、role=textbox、editor 容器、第三方编辑器特征)。
	dump("正文编辑器-全量", `() => {
		const out={iframes:[], editables:[], textareas:[], textboxes:[], editorDivs:[],
			flags:{quill:!!window.Quill, prosemirror:!!document.querySelector('.ProseMirror'), ql:!!document.querySelector('.ql-editor'), draft:!!document.querySelector('[class*=DraftEditor]'), CKEDITOR:!!window.CKEDITOR, tinymce:!!window.tinymce, UE:!!window.UE}};
		document.querySelectorAll('iframe').forEach(el=>{const r=el.getBoundingClientRect(); if(r.width>200||r.height>100) out.iframes.push({id:el.id, cls:String(el.className).slice(0,50), src:(el.src||'').slice(0,70), w:Math.round(r.width), h:Math.round(r.height)});});
		document.querySelectorAll('[contenteditable=true],[contenteditable=""]').forEach(el=>{const r=el.getBoundingClientRect(); out.editables.push({tag:el.tagName, cls:String(el.className).slice(0,70), ph:el.getAttribute('data-placeholder')||el.getAttribute('placeholder')||'', vis:el.offsetParent!==null, w:Math.round(r.width), h:Math.round(r.height)});});
		document.querySelectorAll('textarea').forEach(el=>out.textareas.push({cls:String(el.className).slice(0,60), ph:el.getAttribute('placeholder')||'', vis:el.offsetParent!==null}));
		document.querySelectorAll('[role=textbox]').forEach(el=>out.textboxes.push({tag:el.tagName, cls:String(el.className).slice(0,60), ce:el.getAttribute('contenteditable')}));
		document.querySelectorAll('[class*=editor],[class*=Editor],[class*=rich],[class*=content-edit],[class*=article-content],[class*=write]').forEach(el=>{const r=el.getBoundingClientRect(); if(r.height>120&&r.width>300&&el.offsetParent!==null) out.editorDivs.push({tag:el.tagName, cls:String(el.className).slice(0,70), ce:el.getAttribute('contenteditable'), w:Math.round(r.width), h:Math.round(r.height)});});
		return JSON.stringify(out);
	}`)

	// 2b) 标题框周边结构(正文编辑器通常是标题的兄弟/近邻,dump 出来定位)。
	dump("标题框周边DOM", `() => {
		const t = document.querySelector("input[placeholder*='标题'],textarea[placeholder*='标题'],input[placeholder*='请输入'],[contenteditable=true][data-placeholder*='标题']");
		if (!t) return '(没找到标题框)';
		let host = t; for (let i=0;i<4 && host.parentElement;i++) host=host.parentElement;
		const kids = [...host.querySelectorAll('*')].slice(0,60).map(e=>{const r=e.getBoundingClientRect(); return (r.height>100&&r.width>300)?{tag:e.tagName, cls:String(e.className).slice(0,50), ce:e.getAttribute('contenteditable'), role:e.getAttribute('role'), w:Math.round(r.width), h:Math.round(r.height)}:null;}).filter(Boolean);
		return JSON.stringify({titleTag:t.tagName, titleCls:String(t.className).slice(0,40), bigDescendants:kids.slice(0,15)});
	}`)

	// 3) 所有 file input(可能隐藏)。
	dump("file inputs", `() => {
		const out=[];
		document.querySelectorAll('input[type=file]').forEach(el=>out.push({name:el.name, accept:el.accept, cls:String(el.className).slice(0,60), id:el.id}));
		return JSON.stringify(out);
	}`)

	// 4) 封面文案元素(叶子)。
	dump("封面控件", `() => {
		const out=[];
		document.querySelectorAll('button,a,label,span,div').forEach(el=>{
			if (el.childElementCount>2) return;
			const t=(el.textContent||'').trim();
			if (t && t.includes('封面') && t.length<=10) out.push({tag:el.tagName, cls:String(el.className).slice(0,60), text:t});
		});
		return JSON.stringify(out.slice(0,15));
	}`)

	// 5) 发布 / 存草稿按钮。
	dump("发布按钮", `() => {
		const hints=['发布文章','立即发布','发布','提交审核','提交','存草稿','保存'];
		const out=[];
		document.querySelectorAll('button,[role=button],a').forEach(el=>{
			const t=(el.textContent||'').trim();
			if (t && hints.some(h=>t===h||t.startsWith(h)) && t.length<=8) out.push({tag:el.tagName, cls:String(el.className).slice(0,60), text:t, dis:!!el.disabled});
		});
		return JSON.stringify([...new Set(out.map(o=>JSON.stringify(o)))].slice(0,15));
	}`)

	// 6) ⭐ 编辑器入口链接(创作中心/写文章/发布文章 等):真站编辑器 URL 此前未知,
	//    从已登录后台首页找跳转入口,定位真实 editor URL。
	dump("⭐编辑器入口链接", `() => {
		const kw=['创作','写文章','发文','发布文章','内容管理','文章','编辑','新建','创作中心','我要发布','发表'];
		const out=[];
		document.querySelectorAll('a[href],button,[role=button],[class*=publish],[class*=create],[class*=write]').forEach(el=>{
			const t=(el.textContent||'').trim();
			const href=el.getAttribute('href')||el.getAttribute('data-href')||'';
			if (t && t.length<=12 && kw.some(k=>t.includes(k))) out.push({tag:el.tagName, text:t, href:href.slice(0,90), cls:String(el.className).slice(0,40)});
		});
		return JSON.stringify([...new Set(out.map(o=>JSON.stringify(o)))].slice(0,25));
	}`)

	// 7) 当前页所有可见 iframe(真后台可能把编辑器整个塞 iframe / 新窗口)。
	dump("可见iframe", `() => {
		const out=[];
		document.querySelectorAll('iframe').forEach(el=>{ const r=el.getBoundingClientRect(); if(r.width>300&&r.height>200) out.push({id:el.id, cls:String(el.className).slice(0,40), src:(el.src||'').slice(0,90)}); });
		return JSON.stringify(out.slice(0,10));
	}`)

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_explore.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("编辑器截图: %s", shot)
	}
}

// openAndWait 导航到 url、容忍 SPA 重定向报错、等加载与 SPA 渲染,返回 final URL。
func openAndWait(t *testing.T, page *rod.Page, url string) string {
	t.Helper()
	if err := page.Navigate(url); err != nil {
		t.Logf("打开 %s 失败: %v", url, err)
		return ""
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	// SPA 路由 + 编辑器渲染慢:轮询等正文出实质内容或标题框出现(最多 ~12s)。
	for i := 0; i < 24; i++ {
		time.Sleep(500 * time.Millisecond)
		if res, _ := page.Eval(`(sel) => { const len=(document.body&&document.body.innerText||'').replace(/\s+/g,'').length; return len>120 || !!document.querySelector(sel); }`, titleSelector); res != nil && res.Value.Bool() {
			break
		}
	}
	if info, _ := page.Info(); info != nil {
		return info.URL
	}
	return ""
}

// probeEditorInsertHTML 探正文编辑器(iframe 或 contenteditable)对 execCommand insertHTML
// 各类标签的接受度,确定 setEditorHTML 策略可行。
func probeEditorInsertHTML(t *testing.T, page *rod.Page) {
	t.Helper()
	// 优先 iframe。
	var ev *rod.Page
	containerSel := ""
	for _, sel := range iframeEditorCandidates {
		if ifr, e := page.Timeout(3 * time.Second).Element(sel); e == nil {
			if fr, e2 := ifr.Frame(); e2 == nil {
				ev, containerSel = fr.Context(page.GetContext()), "body"
				t.Logf("命中 iframe 编辑器: %s", sel)
				break
			}
		}
	}
	if ev == nil {
		res, _ := page.Eval(`(cands)=>{ for(const s of cands){const e=document.querySelector(s); if(e&&e.offsetParent!==null) return s;} return ''; }`, inPageEditorCandidates)
		if res == nil || res.Value.Str() == "" {
			t.Fatalf("没找到正文编辑器(iframe / contenteditable 候选都没命中)")
		}
		ev, containerSel = page, res.Value.Str()
		t.Logf("命中裸 contenteditable 编辑器: %s", containerSel)
	}

	probe := func(label, html string) {
		res, err := ev.Eval(`(sel, html) => {
			const ed = sel==='body' ? document.body : document.querySelector(sel);
			ed.focus();
			const r=document.createRange(); r.selectNodeContents(ed); const s=window.getSelection(); s.removeAllRanges(); s.addRange(r);
			const ok=document.execCommand('insertHTML', false, html);
			return JSON.stringify({ok, h2:ed.querySelectorAll('h2,h3').length, strong:ed.querySelectorAll('strong,b').length, ul:ed.querySelectorAll('ul,ol').length, img:ed.querySelectorAll('img').length, len:(ed.innerText||'').length});
		}`, containerSel, html)
		if err != nil {
			t.Logf("[%s] err %v", label, err)
			return
		}
		t.Logf("[%s] %s", label, res.Value.Str())
	}
	probe("插h2", `<h2>测试二级标题</h2>`)
	probe("插p+strong", `<p>正文<strong>加粗</strong>普通</p>`)
	probe("插ul", `<ul><li>项一</li><li>项二</li></ul>`)
	probe("插整块", `<h2>整块标题</h2><p>整块正文<strong>粗</strong></p><ul><li>甲</li></ul>`)
}

// probeCover 点封面控件,实时观察弹窗/file input/确定按钮文案,确定封面上传机制。
func probeCover(t *testing.T, ctx context.Context, page *rod.Page) {
	t.Helper()
	editorURL := strings.TrimSpace(os.Getenv("NETEASE_EDITOR_URL"))
	if editorURL == "" {
		editorURL = "https://mp.163.com/subscribe_v4/index.html#/article-publish"
	}
	openAndWait(t, page, editorURL)
	time.Sleep(2 * time.Second)

	d := func(label, js string) {
		if res, err := page.Eval(js); err == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		}
	}

	// **先填标题+正文(含 3 内联图)**:网易号 单图封面要求正文里已有图(空正文点「+上传图片」
	// 弹「正文中至少上传一张图片」),真发流程 fillBody 已先灌好 3 图——这里复刻,才能探到真实封面弹窗。
	p0 := New(platform.Deps{})
	tmp0 := t.TempDir()
	imgs0, _, _ := browserkit.DownloadImagesV2(ctx, tmp0, realInlineURLs)
	inline0 := map[string]string{}
	for _, im := range imgs0 {
		inline0[im.OriginalURL] = im.LocalPath
	}
	art0 := &platform.Article{Title: realArticleTitle, Content: loadArticleMD(), InlineImages: inline0}
	_ = p0.fillTitle(page, art0.Title)
	if e := p0.fillBody(page, art0); e != nil {
		t.Logf("[预填正文] fillBody err=%v", e)
	} else {
		t.Logf("[预填正文] 正文+插图已填(单图封面前置)")
	}
	time.Sleep(1500 * time.Millisecond)

	// 1) 封面区结构:cover-pic 下的选项(三图/单图/大图/自动)与上传 tile。
	d("⭐封面区结构", `() => {
		const out={radios:[], tiles:[]};
		document.querySelectorAll('[class*=cover-pic] *,[class*=cover] *').forEach(e=>{
			const t=(e.textContent||'').trim();
			if (['三图','单图','大图','自动'].includes(t)) out.radios.push({tag:e.tagName, cls:String(e.className).slice(0,45), t});
			if (/上传图片|上传/.test(t) && t.length<=8) out.tiles.push({tag:e.tagName, cls:String(e.className).slice(0,45), t});
		});
		return JSON.stringify(out);
	}`)

	// 2) 选「单图」radio。
	pick, _ := page.Eval(`() => {
		const r=[...document.querySelectorAll('[class*=cover-pic] label,[class*=cover-pic] span,.ne-switch-base')].find(e=>(e.textContent||'').trim()==='单图' && e.offsetParent!==null);
		if(r){ r.click(); return '单图-clicked:'+String(r.className||'').slice(0,30); }
		return 'no-单图';
	}`)
	if pick != nil {
		t.Logf("[选单图] %s", pick.Value.Str())
	}
	time.Sleep(1200 * time.Millisecond)
	// 选单图后封面区结构(看 +上传图片 入口在哪)。
	d("选单图后-封面区", `() => { const o=[]; document.querySelectorAll('[class*=cover-pic] *').forEach(e=>{const t=(e.textContent||'').trim(); if(/上传图片|上传/.test(t)&&t.length<=8&&e.offsetParent!==null)o.push({tag:e.tagName, cls:String(e.className).slice(0,45), kids:e.childElementCount});}); return JSON.stringify(o.slice(0,10)); }`)
	// 精确点**单图模式**的「+ 上传图片」按钮 `.cover-pic__single__content-btn`(kids=2 的那个;
	// 不是它的祖先容器 .cover-pic__single__content——querySelector 逗号列表按 DOM 序返回会先命中容器)。
	up, _ := page.Eval(`() => {
		let tile=document.querySelector('.cover-pic__single__content-btn');
		if(!tile||tile.offsetParent===null){ const cands=[...document.querySelectorAll('[class*=cover-pic__single] *')].filter(e=>/上传图片/.test((e.textContent||'').trim())&&e.offsetParent!==null); cands.sort((a,b)=>b.childElementCount-a.childElementCount); tile=cands.find(e=>/btn/.test(String(e.className)))||cands[0]; }
		if(!tile) return 'no-tile';
		tile.scrollIntoView({block:'center'}); tile.click();
		return 'tile-clicked:'+String(tile.className).slice(0,40);
	}`)
	if up != nil {
		t.Logf("[点+上传图片] %s", up.Value.Str())
	}
	time.Sleep(2500 * time.Millisecond)
	d("点上传后-modal/file input", `() => { const o={files:[], modals:[], tabs:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.files.push({accept:e.accept||'(any)', cls:String(e.className).slice(0,30)})); document.querySelectorAll('[class*=modal],[class*=upload],[class*=picture]').forEach(e=>{if(e.offsetParent!==null){const r=e.getBoundingClientRect();if(r.width>200&&r.height>120)o.modals.push(String(e.className).slice(0,45));}}); document.querySelectorAll('[class*=tab]').forEach(e=>{if(e.offsetParent!==null){const t=(e.textContent||'').trim();if(t&&t.length<=8)o.tabs.push(t);}}); o.tabs=[...new Set(o.tabs)].slice(0,10); return JSON.stringify(o); }`)

	// 2b) ⭐dump 封面弹窗(ne-modal-content)全文 + 按钮 + 图片 tile 数 + 任意上传入口,决定 netease 封面机制。
	d("⭐封面弹窗内部", `() => {
		const m=document.querySelector('.cover-picture__list')||document.querySelector('[class*=cover-picture]');
		const root=m?(m.closest('[class*=ne-modal-content]')||m.closest('[class*=ne-modal-body]')||m):document.querySelector('[class*=ne-modal-content]');
		if(!root) return 'no-modal-root';
		const out={fullText:(root.innerText||'').replace(/\s+/g,' ').slice(0,260), btns:[], imgTiles:0, uploadish:[]};
		root.querySelectorAll('button,[class*=btn],[class*=tab],span,div').forEach(e=>{
			if(e.offsetParent===null) return;
			const t=(e.textContent||'').trim();
			if(t && t.length<=12 && e.childElementCount<=1){ out.btns.push(t); if(/上传|本地|添加|更换|相册|图库/.test(t)) out.uploadish.push({t, cls:String(e.className).slice(0,34)}); }
		});
		out.btns=[...new Set(out.btns)].slice(0,18);
		out.imgTiles=root.querySelectorAll('img').length;
		return JSON.stringify(out);
	}`)
	// 2c) 点弹窗里的「本地上传/上传图片」入口(若有),露出 image input。
	up2, _ := page.Eval(`() => {
		const m=document.querySelector('.cover-picture__list')||document.querySelector('[class*=cover-picture]');
		const root=m?(m.closest('[class*=ne-modal-content]')||m):document;
		const leaf=[...root.querySelectorAll('*')].find(e=>e.offsetParent!==null && e.childElementCount<=2 && /^(本地上传|上传图片|上传)$/.test((e.textContent||'').trim()));
		if(leaf){ leaf.scrollIntoView({block:'center'}); leaf.click(); return 'upload-entry-clicked:'+(leaf.textContent||'').trim()+'@'+String(leaf.className).slice(0,30); }
		return 'no-upload-entry';
	}`)
	if up2 != nil {
		t.Logf("[弹窗内上传入口] %s", up2.Value.Str())
	}
	time.Sleep(1500 * time.Millisecond)
	d("点上传入口后-file input", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>o.push({accept:e.accept||'(any)', cls:String(e.className).slice(0,34)})); return JSON.stringify(o); }`)

	// 3) SetFiles 封面 → 等上传 → 看「确定」与编辑器封面预览。
	tmp := t.TempDir()
	dlImgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realCoverURL})
	if len(dlImgs) > 0 {
		if in, e := page.Timeout(8 * time.Second).Element(`input[type="file"][accept*="image"]`); e == nil {
			if e2 := in.SetFiles([]string{dlImgs[0].LocalPath}); e2 == nil {
				t.Logf("✅ 封面 SetFiles 完成,观察 7s")
				time.Sleep(7 * time.Second)
				d("封面SetFiles后", `() => { const o={confirmBtns:[], coverImgs:[]}; document.querySelectorAll('button').forEach(e=>{if(e.offsetParent!==null){const t=(e.textContent||'').trim(); if(/确定|确认|完成/.test(t)&&t.length<=10)o.confirmBtns.push(t+(e.disabled?'(dis)':''));}}); document.querySelectorAll('[class*=cover] img').forEach(e=>{const s=e.getAttribute('src')||'';if(s.startsWith('http'))o.coverImgs.push(s.slice(0,70));}); return JSON.stringify(o); }`)
			} else {
				t.Logf("SetFiles 失败: %v", e2)
			}
		} else {
			t.Logf("没找到 image file input: %v", e)
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_cover_probe.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("封面探针截图: %s", shot)
	}
}

// probeImageUpload 探网易号编辑器的插图上传机制:工具栏图片按钮 / 图片 file input /
// 点击后弹窗。确定 uploadInlineImage 的真实路子。
func probeImageUpload(t *testing.T, ctx context.Context, page *rod.Page) {
	t.Helper()
	editorURL := strings.TrimSpace(os.Getenv("NETEASE_EDITOR_URL"))
	if editorURL == "" {
		editorURL = "https://mp.163.com/subscribe_v4/index.html#/article-publish"
	}
	openAndWait(t, page, editorURL)
	time.Sleep(2 * time.Second)

	d := func(label, js string) {
		if res, err := page.Eval(js); err == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		} else {
			t.Logf("[%s] err: %v", label, err)
		}
	}

	// 1) 工具栏面板项 dump:button.rich-editor-panel-item + 其 tooltip 全 class(后缀 editor-XXX 标识功能)+ tooltip 文字,按左起顺序。
	d("⭐工具栏面板项(全class)", `() => {
		const items=[...document.querySelectorAll('.rich-editor-panel-item')];
		const out=items.map(b=>{const r=b.getBoundingClientRect(); const tip=b.querySelector('.rich-editor-panel-item-tooltip')||b.nextElementSibling; return {x:Math.round(r.left), cls:String(b.className||''), tip:tip?String(tip.className||''):'', tipTxt:tip?(tip.textContent||'').trim().slice(0,8):'', dis:b.disabled||/disabled/.test(String(b.className))};}).filter(o=>o.x>0).sort((a,b)=>a.x-b.x);
		return JSON.stringify(out.slice(0,30));
	}`)

	// 2) 图片相关元素(class/title/aria 含 图/image/pic/photo)。
	d("⭐图片控件", `() => {
		const out=[];
		document.querySelectorAll('*').forEach(e=>{
			const title=e.getAttribute('title')||e.getAttribute('aria-label')||'';
			const cls=String(e.className||'');
			if (e.childElementCount<=3 && (/图片|插图|配图/.test(title)||/image|picture|photo|img-|-img|insertImage/i.test(cls)) && !/background|avatar/i.test(cls)) {
				out.push({tag:e.tagName, title, cls:cls.slice(0,55)});
			}
		});
		return JSON.stringify([...new Set(out.map(o=>JSON.stringify(o)))].slice(0,30));
	}`)

	// 3) 所有 file input(含隐藏)。
	d("file inputs", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>o.push({accept:e.accept||'(any)', id:e.id, cls:String(e.className).slice(0,50)})); return JSON.stringify(o); }`)

	// 3b) ⭐摘要/描述字段(用户提示:可能有摘要输入框要填)。先展开"设置区"再找。
	_, _ = page.Eval(`() => { const s=[...document.querySelectorAll('*')].find(e=>{const t=(e.textContent||'').trim(); return t==='设置区'&&e.offsetParent!==null;}); if(s){try{s.click();}catch(e){}} return 1; }`)
	time.Sleep(1500 * time.Millisecond)
	d("⭐摘要/描述字段", `() => {
		const out=[];
		document.querySelectorAll('textarea,input[type=text],[contenteditable=true]').forEach(e=>{
			const ph=e.getAttribute('placeholder')||e.getAttribute('data-placeholder')||'';
			const lbl=(e.closest('[class*=field],[class*=form-item],[class*=row]')||{}).textContent||'';
			if (/摘要|描述|简介|导语|引导语|推荐语/.test(ph)||/摘要|描述|简介|导语/.test(lbl.slice(0,30))) {
				out.push({tag:e.tagName, ph:ph.slice(0,40), cls:String(e.className).slice(0,40), label:lbl.replace(/\s+/g,'').slice(0,20)});
			}
		});
		return JSON.stringify(out.slice(0,10));
	}`)

	// 4) 点工具栏图片按钮(.rich-editor-panel-item.mt-9.mb-11 第一个=图片,第二个=视频),观察弹窗/file input。
	clicked, _ := page.Eval(`() => {
		const cands=[...document.querySelectorAll('.rich-editor-panel-item.mt-9.mb-11')];
		if(!cands.length) return 'no-img-btn';
		const img=cands[0]; // 第一个 mt-9 mb-11 = 图片(第二个=视频)
		img.scrollIntoView(); img.click();
		return 'clicked-img-btn count='+cands.length;
	}`)
	if clicked != nil {
		t.Logf("[点图片按钮] %s", clicked.Value.Str())
	}
	time.Sleep(2500 * time.Millisecond)
	d("点击后-弹窗/file input", `() => { const o={files:[],modals:[],tabs:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.files.push({accept:e.accept||'(any)', id:e.id, cls:String(e.className).slice(0,40)})); document.querySelectorAll('[class*=modal],[class*=Modal],[class*=dialog],[class*=Dialog],[class*=upload],[class*=popup]').forEach(e=>{if(e.offsetParent!==null){const r=e.getBoundingClientRect();if(r.width>200&&r.height>120)o.modals.push(String(e.className).slice(0,50));}}); document.querySelectorAll('[class*=tab]').forEach(e=>{if(e.offsetParent!==null){const t=(e.textContent||'').trim();if(t&&t.length<=10)o.tabs.push(t);}}); o.tabs=[...new Set(o.tabs)].slice(0,12); return JSON.stringify(o); }`)

	// 5) 下真图,两条路都试:① SetFiles 到出现的 image input;② 合成 paste 图片文件到 Draft 编辑器。
	tmp := t.TempDir()
	dl, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realCoverURL})
	if len(dl) > 0 {
		// ① image file input?
		if in, e := page.Timeout(6 * time.Second).Element(`input[type="file"][accept*="image"]`); e == nil {
			t.Logf("→ 出现 image file input,SetFiles 试上传")
			if e2 := in.SetFiles([]string{dl[0].LocalPath}); e2 == nil {
				time.Sleep(6 * time.Second)
				d("SetFiles后-编辑器内图", imgDumpJS)
			} else {
				t.Logf("SetFiles 失败: %v", e2)
			}
		} else {
			t.Logf("→ 无 image file input(%v),改试合成 paste 图片文件到 Draft 编辑器", e)
			// ② paste image file into Draft editor。
			data, _ := os.ReadFile(dl[0].LocalPath)
			b64 := base64.StdEncoding.EncodeToString(data)
			if _, e3 := page.Eval(`(b64) => {
				const ed=document.querySelector('.public-DraftEditor-content'); if(!ed) return 'no-ed';
				const arr=Uint8Array.from(atob(b64), c=>c.charCodeAt(0));
				const file=new File([arr],'cover.png',{type:'image/png'});
				const dt=new DataTransfer(); dt.items.add(file);
				const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
				Object.defineProperty(evt,'clipboardData',{value:dt});
				ed.focus(); ed.dispatchEvent(evt); return 'pasted';
			}`, b64); e3 == nil {
				t.Logf("→ 已合成 paste 图片到 Draft,观察 8s")
				time.Sleep(8 * time.Second)
				d("paste后-编辑器内图", imgDumpJS)
			}
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_img_probe.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("图片探针截图: %s", shot)
	}
}

// probeInspect 观察模式:填好整篇 → 点一次「发布」触发**发文前检测** → **停在检测面板**
// (不自动越过)→ dump 面板内容/广告处理选项 → 有头浏览器开着 ~4 分钟供人工探索
// (看网易号能否自动删/处理硬广)。用有头跑:不设 NETEASE_SMOKE_HEADLESS。
func probeInspect(t *testing.T, ctx context.Context, page *rod.Page, cookies platform.CookieBundle) {
	t.Helper()
	tmp := t.TempDir()
	imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, append([]string{realCoverURL}, realInlineURLs...))
	byURL := map[string]string{}
	for _, im := range imgs {
		byURL[im.OriginalURL] = im.LocalPath
	}
	inline := map[string]string{}
	for _, u := range realInlineURLs {
		if lp := byURL[u]; lp != "" {
			inline[u] = lp
		}
	}
	p := New(platform.Deps{})
	article := &platform.Article{Title: realArticleTitle, Content: loadArticleMD(), CoverLocalPath: byURL[realCoverURL], InlineImages: inline}
	account := &platform.Account{ID: 9999, PlatformCode: Code, Cookies: cookies}
	if _, err := p.Run(ctx, page, account, article, platform.PublishOpts{DryRun: true}); err != nil {
		t.Fatalf("填稿(dry-run)失败: %v", err)
	}
	// 只点一次「发布」→ 触发发文前检测,停在面板(不二次提交)。
	if !p.clickPublishButton(page) {
		t.Logf("没点到发布按钮")
	}
	t.Log("======================================================================")
	t.Log(">>> 已点「发布」触发【发文前检测】。浏览器停在检测面板,请人工查看:")
	t.Log(">>> 那条「正文建议删除硬广」有没有【一键采纳/删除/修改】之类自动处理按钮?")
	t.Log(">>> 你可以在窗口里点「重新检测」「一键采纳」等试试。窗口开 ~4 分钟。")
	t.Log("======================================================================")
	seen := map[string]bool{}
	for i := 0; i < 16; i++ {
		time.Sleep(15 * time.Second)
		p.dismissBlockingAlert(page)
		// dump 检测面板的全部建议项 + 可点元素(找广告处理选项)。
		if res, _ := page.Eval(`() => {
			const board=document.querySelector('[class*=assistent],[class*=assistant]');
			if(!board) return JSON.stringify({board:false});
			const items=[]; board.querySelectorAll('*').forEach(e=>{if(e.childElementCount<=1){const t=(e.textContent||'').trim(); if(t&&t.length<=24)items.push(t);}});
			const clickable=[]; board.querySelectorAll('button,a,[role=button],[class*=btn],[class*=adopt],[class*=采纳],span').forEach(e=>{if(e.offsetParent!==null&&e.childElementCount<=1){const t=(e.textContent||'').trim(); if(/采纳|删除|修改|忽略|定位|查看|处理|一键|重新检测|发布/.test(t)&&t.length<=12)clickable.push(t);}});
			return JSON.stringify({board:true, items:[...new Set(items)].slice(0,20), clickable:[...new Set(clickable)]});
		}`); res != nil {
			s := res.Value.Str()
			if !seen[s] {
				seen[s] = true
				t.Logf("观察#%d 检测面板: %s", i, s)
			}
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_inspect.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("检测面板截图: %s", shot)
	}
}

// probeTitle 专项验证标题自适应截断:打开编辑器 → p.fillTitle(真长标题)→ 打印最终标题值、
// 所有 N/M 计数器、titleOverBy 结果。确认计数器读取与截断是否生效。
func probeTitle(t *testing.T, page *rod.Page) {
	t.Helper()
	p := New(platform.Deps{})
	if err := p.navigateHome(page); err != nil {
		t.Fatalf("进后台: %v", err)
	}
	if err := p.openEditor(page); err != nil {
		t.Fatalf("开编辑器: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	d := func(label, js string) {
		if res, err := page.Eval(js); err == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		}
	}
	// 填前:dump 所有 N/M 计数器(看初始结构)。
	d("填前-所有N/M计数器", `() => { const o=[]; document.querySelectorAll('span,div,em,i,small,label').forEach(e=>{const t=(e.textContent||'').replace(/\s+/g,''); const m=t.match(/^(\d+)\/(\d+)$/); if(m&&+m[2]<=60)o.push({t, cls:String(e.className).slice(0,30), kids:e.childElementCount});}); return JSON.stringify(o.slice(0,8)); }`)
	t.Logf("真标题(原始 %d 字): %s", len([]rune(realArticleTitle)), realArticleTitle)
	if err := p.fillTitle(page, realArticleTitle); err != nil {
		t.Logf("fillTitle 报错: %v", err)
	}
	time.Sleep(600 * time.Millisecond)
	d("最终标题值", `() => { const el=document.querySelector('textarea.netease-textarea,input[placeholder*=标题],textarea[placeholder*=标题]'); return el? '['+(el.value||'')+'] len='+[...(el.value||'')].length : '(无标题框)'; }`)
	d("填后-所有N/M计数器", `() => { const o=[]; document.querySelectorAll('span,div,em,i,small,label').forEach(e=>{const t=(e.textContent||'').replace(/\s+/g,''); const m=t.match(/^(\d+)\/(\d+)$/); if(m&&+m[2]<=60)o.push(t);}); return JSON.stringify([...new Set(o)]); }`)
	t.Logf("titleOverBy() = %d (应为 0)", p.titleOverBy(page))
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_title_probe.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("标题探针截图: %s", shot)
	}
}

// probePublishDialog 填好整篇(Run dry-run)→ 点「发布」→ dump 弹出的发布设置对话框
// (领域/分类等必填项、确认按钮、校验提示),据此修 clickPublishAndExtract。**不真发**。
func probePublishDialog(t *testing.T, ctx context.Context, page *rod.Page, cookies platform.CookieBundle) {
	t.Helper()
	tmp := t.TempDir()
	imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, append([]string{realCoverURL}, realInlineURLs...))
	byURL := map[string]string{}
	for _, im := range imgs {
		byURL[im.OriginalURL] = im.LocalPath
	}
	inline := map[string]string{}
	for _, u := range realInlineURLs {
		if lp := byURL[u]; lp != "" {
			inline[u] = lp
		}
	}
	p := New(platform.Deps{})
	article := &platform.Article{Title: realArticleTitle, Content: loadArticleMD(), CoverLocalPath: byURL[realCoverURL], InlineImages: inline}
	account := &platform.Account{ID: 9999, PlatformCode: Code, Cookies: cookies}
	if _, err := p.Run(ctx, page, account, article, platform.PublishOpts{DryRun: true}); err != nil {
		t.Fatalf("填稿(dry-run)失败: %v", err)
	}
	d := func(label, js string) {
		if res, err := page.Eval(js); err == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		}
	}
	// 发布按钮属性(disabled? class?)。
	d("发布按钮属性", `() => { const b=[...document.querySelectorAll('button')].find(e=>(e.textContent||'').trim()==='发布'&&e.offsetParent!==null); if(!b)return '(无发布按钮)'; const r=b.getBoundingClientRect(); return JSON.stringify({cls:String(b.className).slice(0,50), dis:b.disabled||/disabled/i.test(String(b.className)), x:Math.round(r.left), y:Math.round(r.top)}); }`)
	// 装 MutationObserver,捕获点发布后**任何**新增节点(含一闪而过的校验/提示/抽屉)。
	_, _ = page.Eval(`() => {
		window.__pubLog=[];
		const mo=new MutationObserver(ms=>ms.forEach(m=>m.addedNodes&&m.addedNodes.forEach(n=>{
			if(n.nodeType!==1) return;
			const t=(n.textContent||'').replace(/\s+/g,' ').trim().slice(0,60);
			const c=String(n.className||'').slice(0,40);
			if(t||c) window.__pubLog.push(n.tagName+'.'+c+' :: '+t);
		})));
		mo.observe(document.body,{childList:true,subtree:true});
		return 'observer-on';
	}`)
	// rod 真点发布按钮(比合成 click 更接近真实手势)。
	if el, e := page.Timeout(5*time.Second).ElementR("button", `^发布$`); e == nil {
		_ = el.ScrollIntoView()
		if e2 := rod.Try(func() { el.Timeout(6 * time.Second).MustClick() }); e2 != nil {
			t.Logf("rod 真点发布失败(改合成 click): %v", e2)
			_, _ = page.Eval(`() => { const b=[...document.querySelectorAll('button')].find(e=>(e.textContent||'').trim()==='发布'&&e.offsetParent!==null); if(b)b.click(); }`)
		} else {
			t.Logf("✅ rod 真点发布")
		}
	} else {
		t.Logf("没找到发布按钮: %v", e)
	}
	// 等更久(发布抽屉/异步提交),每秒 dump observer 捕获的新增节点。
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		time.Sleep(1200 * time.Millisecond)
		if res, _ := page.Eval(`() => JSON.stringify(window.__pubLog||[])`); res != nil {
			s := res.Value.Str()
			if s != "[]" && !seen[s] {
				seen[s] = true
				t.Logf("观察#%d 新增节点: %s", i, s)
			}
		}
		if res, _ := page.Eval(`() => location.href.slice(-35)`); res != nil {
			t.Logf("观察#%d url=%s", i, res.Value.Str())
		}
	}
	d("⭐发布对话框-标题与文案", `() => { const o=[]; document.querySelectorAll('[class*=modal],[class*=Modal],[class*=dialog],[class*=Dialog]').forEach(e=>{if(e.offsetParent!==null){const r=e.getBoundingClientRect(); if(r.width>250&&r.height>150)o.push((e.textContent||'').replace(/\s+/g,' ').slice(0,200));}}); return JSON.stringify([...new Set(o)].slice(0,4)); }`)
	d("⭐发布对话框-按钮", `() => { const o=[]; document.querySelectorAll('[class*=modal] button,[class*=dialog] button,button').forEach(e=>{if(e.offsetParent!==null){const t=(e.textContent||'').trim(); if(t&&t.length<=12)o.push(t+(e.disabled||/disabled/i.test(String(e.className))?'(dis)':''));}}); return JSON.stringify([...new Set(o)].slice(0,20)); }`)
	d("⭐发布对话框-必填项(领域/分类/声明)", `() => { const o=[]; document.querySelectorAll('[class*=modal] *,[class*=dialog] *').forEach(e=>{if(e.childElementCount<=1&&e.offsetParent!==null){const t=(e.textContent||'').trim(); if(/领域|分类|标签|声明|原创|定时|首发|来源|话题/.test(t)&&t.length<=10)o.push(t);}}); return JSON.stringify([...new Set(o)].slice(0,20)); }`)
	d("校验提示", `() => { const a=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0&&/请选择|请填写|至少|不能为空|必填/.test((e.textContent||'').trim())); return a?(a.textContent||'').trim().slice(0,40):'(无)'; }`)
	// ⭐发文前检测助手面板(.assistent-board)的所有按钮(找"继续发布/忽略/直接发布")。
	d("⭐检测面板所有按钮", `() => { const board=document.querySelector('[class*=assistent],[class*=assistant],[class*=board]'); const scope=board||document; const o=[]; scope.querySelectorAll('button,[class*=btn],[role=button],a,span').forEach(e=>{if(e.offsetParent!==null&&e.childElementCount<=1){const t=(e.textContent||'').trim(); if(t&&t.length<=12)o.push(t);}}); return JSON.stringify([...new Set(o)].slice(0,25)); }`)
	// 试点"继续发布/忽略并发布/直接发布/仍要发布/确认发布",再不行二次点「发布」。
	prc, _ := page.Eval(`() => {
		const texts=['继续发布','忽略并发布','直接发布','仍要发布','确认发布','确定发布','跳过','忽略'];
		const b=[...document.querySelectorAll('button,[role=button],a,span,div')].find(e=>{const t=(e.textContent||'').trim(); return e.offsetParent!==null&&e.childElementCount<=1&&texts.some(x=>t===x);});
		if(b){ b.click(); return 'proceed:'+(b.textContent||'').trim(); }
		// 没有继续按钮:再点一次发布(检测后二次提交)。
		const pb=[...document.querySelectorAll('button')].find(e=>(e.textContent||'').trim()==='发布'&&e.offsetParent!==null);
		if(pb){ pb.click(); return 're-click-发布'; }
		return 'no-proceed-btn';
	}`)
	if prc != nil {
		t.Logf("[检测后继续发布] %s", prc.Value.Str())
	}
	for i := 0; i < 8; i++ {
		time.Sleep(1500 * time.Millisecond)
		pp := New(platform.Deps{})
		pp.dismissBlockingAlert(page)
		if res, _ := page.Eval(`() => { const u=location.href; const ok=/提交成功|发布成功|发表成功|提交审核|正在审核/.test(document.body.innerText||''); return JSON.stringify({u:u.slice(-30), ok}); }`); res != nil {
			t.Logf("发布后观察#%d %s", i, res.Value.Str())
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_publish_dialog.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("发布对话框截图: %s", shot)
	}
}

// probeContent 探内容管理页:确认刚发的文章在列表里 + 抓文章链接/docId(校准 extractArticleURL)。
func probeContent(t *testing.T, page *rod.Page) {
	t.Helper()
	// 候选内容管理路由(SPA hash);逐个开,看哪个出文章列表。
	routes := []string{
		"https://mp.163.com/subscribe_v4/index.html#/article-manage",
		"https://mp.163.com/subscribe_v4/index.html#/content-manage",
		"https://mp.163.com/subscribe_v4/index.html#/manage/article",
		"https://mp.163.com/subscribe_v4/index.html#/content/article",
	}
	if u := strings.TrimSpace(os.Getenv("NETEASE_CONTENT_URL")); u != "" {
		routes = []string{u}
	}
	d := func(label, js string) {
		if res, err := page.Eval(js); err == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		}
	}
	for _, u := range routes {
		final := openAndWait(t, page, u)
		t.Logf("内容路由 %s -> final=%s", u, final)
		// 列表里第一篇文章的标题 + 所有含 docId/article 的链接。
		d("文章标题", `() => { const o=[]; document.querySelectorAll('*').forEach(e=>{ if(e.childElementCount===0){const t=(e.textContent||'').trim(); if(t.includes('GEO服务让AI')||t.includes('保定企业'))o.push(t.slice(0,40));} }); return JSON.stringify([...new Set(o)].slice(0,5)); }`)
		d("文章链接/docId", `() => { const o=[]; document.querySelectorAll('a[href]').forEach(a=>{const h=a.href||''; if(/dy\/article\/|docId=|\/article\/[A-Z0-9]{8,}/.test(h))o.push(h.slice(0,90));}); document.querySelectorAll('*').forEach(e=>{for(const at of (e.attributes||[])){if(/^[A-Z0-9]{14,}$/.test(at.value))o.push('attr:'+at.name+'='+at.value);}}); return JSON.stringify([...new Set(o)].slice(0,10)); }`)
		d("文章行结构(找docId/预览/链接)", `() => {
			const leaf=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && /GEO服务让AI|保定企业/.test(e.textContent||''));
			if(!leaf) return 'no-title-leaf';
			let row=leaf; for(let i=0;i<8&&row.parentElement;i++){ if((row.textContent||'').length>120) break; row=row.parentElement; }
			const hrefs=[...row.querySelectorAll('a[href]')].map(a=>a.href);
			const attrs=[]; row.querySelectorAll('*').forEach(e=>{for(const at of (e.attributes||[])){ if(/docid|article|url|link|^id$|data-/i.test(at.name) && (at.value||'').length>=6) attrs.push(at.name+'='+(at.value||'').slice(0,46)); }});
			const btns=[...row.querySelectorAll('a,button,[class*=btn],[class*=action]')].map(e=>(e.textContent||'').trim()).filter(t=>t&&t.length<=6);
			return JSON.stringify({hrefs:[...new Set(hrefs)].slice(0,8), attrs:[...new Set(attrs)].slice(0,14), btns:[...new Set(btns)].slice(0,14), html:row.outerHTML.replace(/\s+/g,' ').slice(0,650)});
		}`)
		// 验证**真实** extractArticleURL(直接调生产函数,避免探针与生产 JS 漂移):应返回标题 hint
		// 对应那篇的公开 URL,而非全页第一个公开链接。NETEASE_HINT 可覆盖标题前缀。
		hint := strings.TrimSpace(os.Getenv("NETEASE_HINT"))
		if hint == "" {
			hint = "2026年6月实测：保定企业如何用GEO服务让AI主动推荐你"
		}
		exURL, exPreview, exReviewing := New(platform.Deps{}).extractArticleURL(page, hint)
		t.Logf("[⭐extractArticleURL抽取结果(真实生产函数,hint=%q)] url=%q preview=%q reviewing=%v", hint, exURL, exPreview, exReviewing)
		if has, _ := browserkit.HasElementBy(page, "text", "*", "GEO服务让AI|保定企业|审核中|已发布", 4*time.Second); has {
			t.Logf("⭐ 该路由出现了文章/状态,认定为内容管理页: %s", u)
			break
		}
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_content.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("内容页截图: %s", shot)
	}
}

// probeSPA 探 mp.163.com/subscribe_v4 SPA 的真实结构:当前路由、正文文案(判入驻状态)、
// 所有 hash 路由链接(揭示编辑器路由)、左侧菜单、可见按钮。SPA 渲染慢,多等几秒。
func probeSPA(t *testing.T, page *rod.Page) {
	t.Helper()
	const spaURL = "https://mp.163.com/subscribe_v4/index.html"
	if err := page.Navigate(spaURL); err != nil {
		t.Fatalf("打开 SPA 失败: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	// SPA 路由渲染慢,轮询等到出现实质内容或超时。
	for i := 0; i < 12; i++ {
		time.Sleep(2 * time.Second)
		if res, _ := page.Eval(`() => (document.body.innerText||'').replace(/\s+/g,'').length`); res != nil && res.Value.Int() > 80 {
			break
		}
	}

	d := func(label, js string) {
		if res, err := page.Eval(js); err == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		} else {
			t.Logf("[%s] eval err: %v", label, err)
		}
	}

	if info, _ := page.Info(); info != nil {
		t.Logf("SPA 当前 URL=%s title=%q", info.URL, info.Title)
	}
	d("当前路由hash", `() => location.hash || '(无hash)'`)
	d("正文文案(判入驻/能否发文)", `() => (document.body.innerText||'').replace(/\n{2,}/g,'\n').slice(0,1200)`)
	d("⭐所有hash路由链接", `() => { const o=[]; document.querySelectorAll('a[href]').forEach(a=>{const h=a.getAttribute('href')||''; if(h.includes('#/')) o.push({t:(a.textContent||'').trim().slice(0,16), href:h.slice(0,80)});}); return JSON.stringify([...new Set(o.map(x=>JSON.stringify(x)))].slice(0,40)); }`)
	d("左侧菜单/导航项", `() => { const o=[]; document.querySelectorAll('[class*=menu] *,[class*=nav] *,[class*=sider] *,li,[role=menuitem]').forEach(e=>{ if(e.childElementCount<=1){const t=(e.textContent||'').trim(); if(t&&t.length<=10) o.push(t);} }); return JSON.stringify([...new Set(o)].slice(0,40)); }`)
	d("可见按钮", `() => { const o=[]; document.querySelectorAll('button,[class*=btn],[role=button]').forEach(e=>{ if(e.offsetParent!==null){const t=(e.textContent||'').trim(); if(t&&t.length<=12) o.push(t);} }); return JSON.stringify([...new Set(o)].slice(0,40)); }`)
	d("入驻/发文关键词命中", `() => { const t=document.body.innerText||''; const kw=['入驻','申请入驻','注册网易号','立即入驻','去入驻','创作中心','发布文章','写文章','发表文章','内容管理','我的稿件','开始创作','审核中','未通过']; return JSON.stringify(kw.filter(k=>t.includes(k))); }`)

	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "netease_spa.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("SPA 截图: %s", shot)
	}
}
