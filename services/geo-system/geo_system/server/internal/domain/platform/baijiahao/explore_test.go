package baijiahao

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

// TestBaijiahaoExplore 用真 cookie 打开真编辑器,dump 封面控件/文件输入/发布按钮/
// 工具栏图片按钮的真实 DOM,用来校准 publisher.go 的 selector。
//
//	$env:BAIJIAHAO_EXPLORE="1"; $env:BAIJIAHAO_COOKIE="...\baijiahao-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestBaijiahaoExplore ./internal/domain/platform/baijiahao/ -timeout 200s
func TestBaijiahaoExplore(t *testing.T) {
	if os.Getenv("BAIJIAHAO_EXPLORE") != "1" {
		t.Skip("未设 BAIJIAHAO_EXPLORE=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("BAIJIAHAO_COOKIE"))
	if v == "" {
		t.Skip("需 BAIJIAHAO_COOKIE")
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
	_, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("BAIJIAHAO_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(defaultEditorURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	// 等标题框出现确认编辑器就绪。
	if _, err := browserkit.WaitVisibleBy(page, "css", `[data-testid="news-title-input"] [contenteditable="true"]`, "", 30*time.Second); err != nil {
		t.Logf("标题框未出现(继续 dump): %v", err)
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

	if os.Getenv("BAIJIAHAO_PROBE_UE") == "1" {
		ifr, e := page.Timeout(10 * time.Second).Element("iframe#ueditor_0")
		if e != nil {
			t.Fatalf("no iframe: %v", e)
		}
		fr, e := ifr.Frame()
		if e != nil {
			t.Fatalf("no frame: %v", e)
		}
		fr = fr.Context(page.GetContext())
		probe := func(label, html string) {
			res, err := fr.Eval(`(html) => {
				document.body.focus();
				const sel=window.getSelection(); const r=document.createRange();
				r.selectNodeContents(document.body); r.collapse(false);
				sel.removeAllRanges(); sel.addRange(r);
				const ok=document.execCommand('insertHTML', false, html);
				const b=document.body;
				return JSON.stringify({ok, h2:b.querySelectorAll('h2,h3').length, strong:b.querySelectorAll('strong,b').length, ul:b.querySelectorAll('ul,ol').length, img:b.querySelectorAll('img').length, len:(b.innerText||'').length});
			}`, html)
			if err != nil {
				t.Logf("[%s] err %v", label, err)
				return
			}
			t.Logf("[%s] %s", label, res.Value.Str())
		}
		probe("插h2", `<h2>测试二级标题</h2>`)
		probe("插p+strong", `<p>正文<strong>加粗</strong>普通</p>`)
		probe("插ul", `<ul><li>项一</li><li>项二</li></ul>`)
		probe("插img", `<p><img src="https://baijiahao.baidu.com/bjh/picproxy?param=X"></p>`)
		probe("插整块", `<h2>整块标题</h2><p>整块正文<strong>粗</strong></p><ul><li>甲</li></ul>`)
		time.Sleep(500 * time.Millisecond)
		if res, _ := fr.Eval(`() => { const b=document.body; return JSON.stringify({h2:b.querySelectorAll('h2,h3').length, strong:b.querySelectorAll('strong,b').length, ul:b.querySelectorAll('ul,ol').length, img:b.querySelectorAll('img').length, html:b.innerHTML.slice(0,300)}); }`); res != nil {
			t.Logf("[最终body] %s", res.Value.Str())
		}
		return
	}

	if os.Getenv("BAIJIAHAO_PROBE_CONTENT") == "1" {
		// 非破坏:打开内容管理页,找文章 id 藏在哪(链接/属性里的长数字)。
		if err := page.Navigate("https://baijiahao.baidu.com/builder/rc/content"); err != nil {
			t.Fatalf("打开内容页: %v", err)
		}
		_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
		time.Sleep(4 * time.Second)
		dump("⭐抓取结果(extractArticleURL逻辑)", `() => { for (const a of document.querySelectorAll('a[href]')) { const m=(a.href||'').match(/\/s\?id=(\d{15,})/); if(m) return 'https://baijiahao.baidu.com/s?id='+m[1]; } return '(没抓到)'; }`)
		dump("内容页-含长数字的链接", `() => { const o=[]; document.querySelectorAll('a[href]').forEach(a=>{ const m=(a.href||'').match(/\d{15,}/); if(m) o.push(a.href.slice(0,110)); }); return JSON.stringify([...new Set(o)].slice(0,15)); }`)
		dump("内容页-含长数字的data属性", `() => { const o=[]; document.querySelectorAll('*').forEach(e=>{ for(const at of (e.attributes||[])){ if(/\d{15,}/.test(at.value)) o.push({tag:e.tagName, attr:at.name, val:at.value.slice(0,50)}); } }); return JSON.stringify(o.slice(0,15)); }`)
		dump("内容页-第一篇文案与更多链接", `() => { const item=document.querySelector('[class*=list] [class*=item], [class*=article], [class*=card]'); if(!item) return 'no item'; const links=[...item.querySelectorAll('a[href]')].map(a=>a.href.slice(0,110)); return JSON.stringify({text:(item.textContent||'').trim().slice(0,40), links:links.slice(0,8), html:item.outerHTML.slice(0,400)}); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bjh_content.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("内容页截图: %s", shot)
		}
		return
	}

	// 1) 含"封面"文案的叶子元素。
	dump("封面文案元素", `() => {
		const out = [];
		document.querySelectorAll('*').forEach(el => {
			if (el.childElementCount !== 0) return;
			const t = (el.textContent||'').trim();
			if (t && (t.includes('封面') || t.includes('选择封面') || t.includes('添加封面'))) {
				out.push({tag: el.tagName, cls: String(el.className).slice(0,80), id: el.id, text: t.slice(0,20)});
			}
		});
		return JSON.stringify(out.slice(0,15));
	}`)

	// 2) 所有 file input(可能隐藏)。
	dump("file inputs", `() => {
		const out = [];
		document.querySelectorAll('input[type=file]').forEach(el => {
			out.push({name: el.name, accept: el.accept, cls: String(el.className).slice(0,80), id: el.id});
		});
		return JSON.stringify(out);
	}`)

	// 3) 发布相关按钮。
	dump("发布按钮", `() => {
		const out = [];
		document.querySelectorAll('button,[role=button]').forEach(el => {
			const t = (el.textContent||'').trim();
			if (t && (t==='发布'||t==='存草稿'||t==='预览'||t.includes('发布'))) {
				out.push({tag: el.tagName, cls: String(el.className).slice(0,80), tid: el.getAttribute('data-testid'), text: t.slice(0,12)});
			}
		});
		return JSON.stringify(out.slice(0,15));
	}`)

	// 4) 工具栏图片/配图按钮(正文插图入口)。
	dump("图片/配图按钮", `() => {
		const out = [];
		document.querySelectorAll('button,[role=button],[class*=image],[class*=pic],span,div').forEach(el => {
			const t = (el.textContent||'').trim();
			const al = el.getAttribute('aria-label')||'';
			if ((t==='配图'||t==='图片'||al.includes('图片')||al.includes('图')) && el.childElementCount<=2) {
				out.push({tag: el.tagName, cls: String(el.className).slice(0,60), al, text: t.slice(0,8)});
			}
		});
		return JSON.stringify(out.slice(0,15));
	}`)

	// 5) 正文编辑器容器(找 contenteditable / iframe)。
	dump("正文编辑器", `() => {
		const out = {iframes: [], editables: []};
		document.querySelectorAll('iframe').forEach(el => out.iframes.push({id: el.id, cls: String(el.className).slice(0,60), src: (el.src||'').slice(0,60)}));
		document.querySelectorAll('[contenteditable=true]').forEach(el => out.editables.push({tag: el.tagName, cls: String(el.className).slice(0,80), tid: el.getAttribute('data-testid')}));
		return JSON.stringify(out);
	}`)

	// 6a) 关引导遮罩(用真 publisher 的 dismissTour 验证)。
	p := New(platform.Deps{})
	for range 3 {
		p.dismissTour(page)
		time.Sleep(800 * time.Millisecond)
	}

	// 6b) 下载真封面 + 用 HandleFileDialog 接管原生文件框(假设点封面=触发文件选择)。
	tmp := t.TempDir()
	dlImgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realCoverURL})
	coverPath := ""
	if len(dlImgs) > 0 {
		coverPath = dlImgs[0].LocalPath
	}
	t.Logf("封面本地: %s", coverPath)

	coverEl, err := page.Timeout(5*time.Second).ElementR("div", `^选择封面$`)
	if err != nil {
		t.Logf("没找到「选择封面」div: %v", err)
		return
	}
	_ = coverEl.ScrollIntoView()
	time.Sleep(400 * time.Millisecond)

	// 诊断:封面按钮正上方是什么?有没有高 z 遮罩在吞点击?
	dump("封面点上方元素", `() => {
		const cands=[...document.querySelectorAll('div')].filter(e=>(e.textContent||'').trim()==='选择封面');
		if(!cands.length) return 'no 选择封面';
		const el=cands[0]; const r=el.getBoundingClientRect();
		const x=r.left+r.width/2, y=r.top+r.height/2;
		const top=document.elementFromPoint(x,y);
		return JSON.stringify({rect:{x:Math.round(x),y:Math.round(y),w:Math.round(r.width),h:Math.round(r.height)}, topEl:{tag:top&&top.tagName, cls:top&&String(top.className).slice(0,60), text:(top&&(top.textContent||'').trim().slice(0,16))}});
	}`)
	dump("高z遮罩", `() => {
		const o=[];
		document.querySelectorAll('div,svg,section').forEach(e=>{
			const cs=getComputedStyle(e); const z=parseInt(cs.zIndex)||0; const r=e.getBoundingClientRect();
			if(z>=1000 && r.width>400 && r.height>400 && (cs.position==='fixed'||cs.position==='absolute')) o.push({z, tag:e.tagName, cls:String(e.className).slice(0,50), w:Math.round(r.width), h:Math.round(r.height)});
		});
		return JSON.stringify(o.slice(0,10));
	}`)

	_ = coverPath
	_ = coverEl.ScrollIntoView()
	time.Sleep(400 * time.Millisecond)
	// 在「选择封面」容器内找尺寸像虚线方框(120~300宽)的子 div(左边那个 tile),rod 真点。
	mark, _ := page.Eval(`() => {
		const cont=[...document.querySelectorAll('span,div')].find(e=>(e.textContent||'').trim()==='选择封面');
		if(!cont) return 'no 选择封面';
		let best=null;
		cont.querySelectorAll('div').forEach(e=>{ const r=e.getBoundingClientRect(); if(!best && r.width>=120&&r.width<=300&&r.height>=90&&r.height<=260) best=e; });
		const target=best||cont;
		target.setAttribute('data-geo-cover','1');
		const r=target.getBoundingClientRect();
		return JSON.stringify({tag:target.tagName, cls:String(target.className).slice(0,30), w:Math.round(r.width), h:Math.round(r.height)});
	}`)
	if mark != nil {
		t.Logf("封面tile: %s", mark.Value.Str())
	}
	if el, e := page.Timeout(5 * time.Second).Element(`[data-geo-cover="1"]`); e == nil {
		_ = el.Click("left", 1)
	} else {
		t.Logf("没点到tile: %v", e)
	}
	if _, e := browserkit.WaitVisibleBy(page, "text", "div,span,button", "点击本地上传", 12*time.Second); e != nil {
		t.Logf("modal「点击本地上传」未出现: %v", e)
	} else {
		t.Logf("✅✅ modal 已开!")
	}
	time.Sleep(1 * time.Second)
	// SetFiles 到 image input,看上传后所有可见按钮(找真正的确认按钮)。
	if in, e := page.Timeout(8 * time.Second).Element(`input[type="file"][accept*="image"]`); e == nil && coverPath != "" {
		if e2 := in.SetFiles([]string{coverPath}); e2 != nil {
			t.Logf("SetFiles 失败: %v", e2)
		} else {
			t.Logf("✅ SetFiles 完成")
		}
	} else {
		t.Logf("image input 没找到: %v", e)
	}
	time.Sleep(5 * time.Second)
	dump("上传后-所有可见按钮", `() => { const o=[]; document.querySelectorAll('button,[role=button],[class*=btn]').forEach(e=>{const t=(e.textContent||'').trim(); if(e.offsetParent!==null && t && t.length<=12) o.push({t, tag:e.tagName, dis:(!!e.disabled)||(e.getAttribute('aria-disabled')==='true')||/disabled/i.test(String(e.className)), cls:String(e.className).slice(0,36)});}); return JSON.stringify(o.slice(0,25)); }`)
	dump("上传后-预览图", `() => { const o=[]; document.querySelectorAll('img').forEach(e=>{const s=e.getAttribute('src')||'';if((s.startsWith('http')||s.startsWith('data:image'))&&(e.naturalWidth||0)>50)o.push({cls:String(e.className).slice(0,30),w:e.naturalWidth})}); return JSON.stringify(o.slice(0,8)); }`)
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "bjh_cover_uploaded.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("上传后截图: %s", shot)
	}
}
