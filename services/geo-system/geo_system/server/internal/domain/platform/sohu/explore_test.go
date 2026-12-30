package sohu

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

// TestSohuExplore 用真 cookie 打开真编辑器,dump 标题/Quill/封面控件/所有 file input/
// 发布 li/工具栏图片按钮的真实 DOM,用来校准 publisher.go 的 selector。
//
//	$env:SOHU_EXPLORE="1"; $env:SOHU_COOKIE="...\sohu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuExplore ./internal/domain/platform/sohu/ -timeout 200s
//
// 关键子探针(回答 publisher.go 里待校准的插图上传机制):
//
//	$env:SOHU_PROBE_PASTE="1"     # 测 .ql-editor 合成 paste 上传:src 前缀 http=图床OK / data=base64内联 / 空=没反应
//	$env:SOHU_PROBE_TOOLBAR="1"   # 测工具栏 .ql-image 按钮上传:点按钮→新 file input→SetFiles→读新 img
//	$env:SOHU_PROBE_CONTENT="1"   # 测内容管理页抓文章公开链接
func TestSohuExplore(t *testing.T) {
	if os.Getenv("SOHU_EXPLORE") != "1" {
		t.Skip("未设 SOHU_EXPLORE=1,跳过")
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

	dump := func(label, js string) {
		res, err := page.Eval(js)
		if err != nil {
			t.Logf("[%s] eval 失败: %v", label, err)
			return
		}
		t.Logf("[%s] %s", label, res.Value.Str())
	}

	// 内容管理「文章列表」页探针(不进编辑器):看我们刚发文章的行结构 + article id 藏哪。
	if os.Getenv("SOHU_PROBE_CONTENT") == "1" {
		listURL := "https://mp.sohu.com/mpfe/v4/contentManagement/news/list"
		if err := page.Navigate(listURL); err != nil {
			t.Fatalf("打开文章列表页: %v", err)
		}
		_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
		time.Sleep(4 * time.Second)
		if info, _ := page.Info(); info != nil {
			t.Logf("[文章列表 URL] %s", info.URL)
		}
		dump("⭐新抓取逻辑(取第一篇content-item的articlepreview id+accountId)", `() => { const a=document.querySelector('[class*="content-item"] a[href*="articlepreview"], a[href*="news/articlepreview"]'); if(!a) return '(没找到文章行)'; const h=a.getAttribute('href')||a.href||''; const id=(h.match(/[?&]id=(\d+)/)||[])[1]; const aid=(h.match(/[?&]accountId=(\d+)/)||[])[1]; return (id&&aid)?('https://www.sohu.com/a/'+id+'_'+aid):'(没抓到id/accountId)'; }`)
		dump("列表-含sohu.com/a链接", `() => { const o=[]; document.querySelectorAll('a[href]').forEach(a=>{const h=a.href||''; if(/sohu\.com\/a\/\d+/.test(h)) o.push(h.slice(0,90));}); return JSON.stringify([...new Set(o)].slice(0,12)); }`)
		dump("列表-第一篇文章行结构", `() => { const row=document.querySelector('[class*=list-item],[class*=article-item],[class*=news-item],[class*=content-item],tbody tr'); return row ? row.outerHTML.slice(0,700) : '(no row)'; }`)
		dump("列表-含我们标题保定的行", `() => { const els=[...document.querySelectorAll('*')].filter(e=>e.childElementCount<3 && (e.textContent||'').includes('保定企业如何用GEO')); if(!els.length) return '(没找到保定文章,可能在审核中tab)'; const row=els[0].closest('[class*=item],tr,li,[class*=card]')||els[0].parentElement; return row.outerHTML.slice(0,900); }`)
		dump("列表-长数字data/属性", `() => { const o=[]; document.querySelectorAll('[class*=item] *,tr *,[class*=card] *').forEach(e=>{for(const at of (e.attributes||[])){if(/\d{8,}/.test(at.value)) o.push({tag:e.tagName, attr:at.name, val:at.value.slice(0,45)});}}); return JSON.stringify(o.slice(0,15)); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "sohu_list.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("文章列表截图: %s", shot)
		}
		return
	}

	// 发布入口专项诊断:直达 addarticle 看是否回弹 + 点首页发布按钮看 URL 流向/弹窗/二次选择。
	if os.Getenv("SOHU_PROBE_ENTRY") == "1" {
		logURL := func(tag string) {
			if info, _ := page.Info(); info != nil {
				t.Logf("[URL-%s] %s", tag, info.URL)
			}
		}
		_ = page.Navigate(defaultEditorURL)
		_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
		time.Sleep(3 * time.Second)
		logURL("直达addarticle")
		dump("直达后-标题框/Quill数", `() => JSON.stringify({title:document.querySelectorAll('input[placeholder*="请输入标题"]').length, ql:document.querySelectorAll('.ql-editor').length})`)
		_ = page.Navigate(defaultHomeURL)
		_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
		time.Sleep(2 * time.Second)
		logURL("首页")
		dump("首页发布候选", `() => { const o=[]; document.querySelectorAll('button[report-attr],a[report-attr],li').forEach(e=>{const t=(e.textContent||'').trim(); if(t.includes('发布')||t==='文章') o.push({tag:e.tagName, ra:(e.getAttribute('report-attr')||'').slice(0,45), text:t.slice(0,12)});}); return JSON.stringify(o.slice(0,12)); }`)
		if r, _ := page.Eval(`() => { const b=document.querySelector('button[report-attr*="content-button-publish"]'); if(b){ b.click(); return 'clicked-publish'; } return 'no-publish-btn'; }`); r != nil {
			t.Logf("点首页发布按钮: %s", r.Value.Str())
		}
		time.Sleep(3 * time.Second)
		logURL("点发布后")
		dump("点发布后-弹窗/选项", `() => { const o=[]; document.querySelectorAll('[class*=dialog],[class*=Dialog],[class*=modal],[class*=popover],[class*=dropdown],[class*=menu],[class*=select]').forEach(e=>{if(e.offsetParent!==null){const t=(e.textContent||'').trim(); if(t) o.push({cls:String(e.className).slice(0,35), text:t.slice(0,40)});}}); return JSON.stringify(o.slice(0,8)); }`)
		dump("点发布后-标题框/Quill数", `() => JSON.stringify({title:document.querySelectorAll('input[placeholder*="请输入标题"]').length, ql:document.querySelectorAll('.ql-editor').length})`)
		dump("点发布后-含'文章'可点项", `() => { const o=[]; document.querySelectorAll('a,button,li,div,span').forEach(e=>{if(e.offsetParent!==null){const t=(e.textContent||'').trim(); if((t==='文章'||t==='写文章'||t==='图文')&&t.length<=6) o.push({tag:e.tagName, text:t, cls:String(e.className).slice(0,30)});}}); return JSON.stringify(o.slice(0,8)); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "sohu_entry.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("发布入口截图: %s", shot)
		}
		return
	}

	// 企业号「选择账号登录」页探针:不自动选号,只 dump 真实 DOM 给 selectMatrixAccount/matrixSelectJS
	// 校准。企业主账号 cookie 落 mp.sohu.com 后若管理多个媒体号会先弹此页(见用户反馈截图)。
	//
	//	$env:SOHU_PROBE_ACCOUNT="1"; $env:SOHU_COOKIE="...\sohu-cookie.json"
	//	go test -C E:\yxj_geo\geo_system\server -v -run TestSohuExplore ./internal/domain/platform/sohu/ -timeout 200s
	if os.Getenv("SOHU_PROBE_ACCOUNT") == "1" {
		// 直达编辑器最易触发选择页(企业号 cookie 直连会被要求先选子账号身份)。
		for _, u := range []string{defaultEditorURL, defaultHomeURL} {
			if err := page.Navigate(u); err != nil {
				t.Logf("打开 %s 失败: %v", u, err)
				continue
			}
			_ = rod.Try(func() { page.Timeout(20 * time.Second).MustWaitLoad() })
			time.Sleep(3 * time.Second)
			cur := ""
			if info, _ := page.Info(); info != nil {
				cur = info.URL
			}
			has, _, _ := page.HasR("*", accountSelectHeadingPattern)
			t.Logf("[导航 %s] 落地 URL=%s 选择页文案命中=%v", u, cur, has)
			if has {
				break // 已在选择页,停在这里 dump
			}
		}
		dump("选择页-标题/区块文案", `() => { const o=[]; document.querySelectorAll('*').forEach(e=>{ if(e.childElementCount>3) return; const t=(e.textContent||'').replace(/\s+/g,' ').trim(); if(t && t.length<=20 && /选择账号|我管理的|我的账号|登录/.test(t)) o.push({tag:e.tagName, cls:String(e.className).slice(0,40), text:t}); }); return JSON.stringify(o.slice(0,12)); }`)
		dump("选择页-可见 img 尺寸(头像?)", `() => { const o=[]; document.querySelectorAll('img').forEach(im=>{ if(im.offsetParent===null) return; const rc=im.getBoundingClientRect(); o.push({w:Math.round(rc.width), h:Math.round(rc.height), src:(im.src||'').slice(0,50), cls:String(im.className).slice(0,30)}); }); return JSON.stringify(o.slice(0,12)); }`)
		dump("选择页-matrixSelectJS 不点击试运行(看会识别到几张卡/叫什么)", `() => {
			const norm = s => (s || '').replace(/\s+/g, ' ').trim();
			const bodyText = norm(document.body && document.body.innerText);
			if (!/选择账号登录|选择登录账号|选择要?登录的账号/.test(bodyText)) return JSON.stringify({screen:false});
			const isVis = el => { if(!el||el.offsetParent===null) return false; const rc=el.getBoundingClientRect(); return rc.width>0&&rc.height>0; };
			const cardSet=new Set(), cards=[];
			[...document.querySelectorAll('img')].filter(im=>{ if(!isVis(im)) return false; const rc=im.getBoundingClientRect(); return rc.width>=16&&rc.width<=160&&rc.height>=16&&rc.height<=160; }).forEach(im=>{
				let el=im.parentElement, card=null;
				for(let i=0;i<7&&el&&el!==document.body;i++,el=el.parentElement){ const rc=el.getBoundingClientRect(); const t=norm(el.textContent); if(t&&t.length<=120&&el.querySelectorAll('img').length===1&&rc.width>=90&&rc.width<=640&&rc.height>=32&&rc.height<=260){card=el;break;} }
				if(card&&!cardSet.has(card)){cardSet.add(card);cards.push(card);}
			});
			const list=cards.filter(isVis);
			list.sort((a,b)=>(a.compareDocumentPosition(b)&Node.DOCUMENT_POSITION_FOLLOWING)?-1:1);
			return JSON.stringify({screen:true, cards:list.length, names:list.map(c=>norm(c.textContent).slice(0,30)), firstCardHTML:list.length?list[0].outerHTML.slice(0,400):''});
		}`)
		dump("选择页-账号区 outerHTML(取含'我管理的'或多头像的容器)", `() => { let host=[...document.querySelectorAll('*')].find(e=>/我管理的|我的账号/.test((e.textContent||'')) && e.querySelectorAll('img').length>=1 && e.childElementCount<=6); if(!host){ const imgs=[...document.querySelectorAll('img')].filter(im=>im.offsetParent!==null); host = imgs.length ? (imgs[0].closest('[class],ul,div')||imgs[0].parentElement) : document.body; } let p=host; for(let i=0;i<4&&p&&p.parentElement&&p.parentElement.querySelectorAll('img').length<=4;i++) p=p.parentElement; return p ? p.outerHTML.slice(0,1400) : '(none)'; }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "sohu_account_select.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("选择页截图: %s", shot)
		}
		return
	}

	// 进编辑器(复用 publisher 两段式 openEditor;失败也继续 dump)。
	p := New(platform.Deps{})
	if err := p.openEditor(page, ""); err != nil {
		t.Logf("openEditor 报错(继续 dump,看截图判断真因): %v", err)
	}
	time.Sleep(2 * time.Second)
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "sohu_editor.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("编辑器截图: %s", shot)
	}

	// paste 上传探针:回答"搜狐 Quill 是否接 paste 上传图床"。
	if os.Getenv("SOHU_PROBE_PASTE") == "1" {
		coverPath := downloadProbeImage(t, ctx)
		if coverPath == "" {
			t.Skip("探针图下载失败")
		}
		data, _ := os.ReadFile(coverPath)
		b64 := base64.StdEncoding.EncodeToString(data)
		pasteJS := `(sel, b64, mime, name) => {
			const el = document.querySelector(sel);
			if (!el) return 'no-editor';
			const arr = Uint8Array.from(atob(b64), c => c.charCodeAt(0));
			const file = new File([arr], name, { type: mime });
			const dt = new DataTransfer(); dt.items.add(file);
			const evt = new ClipboardEvent('paste', { clipboardData: dt, bubbles: true, cancelable: true });
			Object.defineProperty(evt, 'clipboardData', { value: dt });
			el.focus(); el.dispatchEvent(evt);
			return 'pasted';
		}`
		if res, e := page.Eval(pasteJS, quillSelector, b64, "image/png", "probe.png"); e != nil {
			t.Logf("paste 失败: %v", e)
		} else {
			t.Logf("paste 结果: %s", res.Value.Str())
		}
		// 轮询观察 .ql-editor 里 img 的 src 演变(http=图床上传成功;data:=base64内联;空=没反应)。
		readImgsJS := `(sel) => { const el=document.querySelector(sel); if(!el) return '(no editor)'; const o=[]; el.querySelectorAll('img').forEach(im=>{const s=im.getAttribute('src')||im.src||''; o.push(s.slice(0,60));}); return JSON.stringify(o); }`
		for i := range 8 {
			time.Sleep(1500 * time.Millisecond)
			if r, e := page.Eval(readImgsJS, quillSelector); e == nil && r != nil {
				t.Logf("PROBE_PASTE round%d ql-editor imgs: %s", i, r.Value.Str())
			}
		}
		return
	}

	// 封面上传探针:点 .change-cover「编辑封面」→ dump 弹出物(modal/file input/按钮)→
	// SetFiles 真传一张图 → dump 上传后的确认按钮与封面区回填。回答 uploadCover 待校准的真 DOM。
	if os.Getenv("SOHU_PROBE_COVER") == "1" {
		dump("封面区初始", `() => { const o=[]; document.querySelectorAll('[class*=cover],[class*=Cover]').forEach(e=>{ if(!e.className) return; o.push({tag:e.tagName, cls:String(e.className).slice(0,50), text:(e.textContent||'').trim().slice(0,24), vis:e.offsetParent!==null}); }); return JSON.stringify(o.slice(0,12)); }`)
		dump("cover-button 子结构", `() => { const b=document.querySelector('.cover-button'); return b ? b.outerHTML.slice(0,600) : '(no .cover-button)'; }`)
		if r, e := page.Eval(`() => {
			const b = document.querySelector('.cover-button');
			if (!b) return 'no-cover-button';
			b.scrollIntoView({block:'center'});
			const leaf = [...b.querySelectorAll('*')].find(e => e.childElementCount===0 && (e.textContent||'').trim()==='上传图片');
			const target = leaf || b;
			target.click();
			return 'clicked:' + (leaf ? leaf.tagName + '.' + String(leaf.className).slice(0,30) : 'cover-button自身');
		}`); e == nil && r != nil {
			t.Logf("点 上传图片: %s", r.Value.Str())
		}
		time.Sleep(2 * time.Second)
		dump("点开后-可见弹窗", `() => { const o=[]; document.querySelectorAll('[class*=dialog],[class*=Dialog],[class*=modal],[class*=Modal],[class*=drawer]').forEach(e=>{ if(e.offsetParent===null) return; o.push({cls:String(e.className).slice(0,50), text:(e.textContent||'').replace(/\s+/g,' ').trim().slice(0,120)}); }); return JSON.stringify(o.slice(0,6)); }`)
		dump("点开后-file input", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>{o.push({accept:e.accept||'(any)', name:e.name, id:e.id, cls:String(e.className).slice(0,40)});}); return JSON.stringify(o); }`)
		dump("点开后-可见按钮", `() => { const o=[]; document.querySelectorAll('button,.el-button').forEach(e=>{ if(e.offsetParent===null) return; const t=(e.textContent||'').trim(); if(t) o.push({text:t.slice(0,12), cls:String(e.className).slice(0,40)}); }); return JSON.stringify(o.slice(0,15)); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "sohu_cover_open.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("点开封面后截图: %s", shot)
		}
		// 真传一张图看上传链路。
		coverPath := downloadProbeImage(t, ctx)
		if coverPath != "" {
			if in, e := page.Timeout(8 * time.Second).Element(`input[type="file"]`); e == nil {
				if e := in.SetFiles([]string{coverPath}); e != nil {
					t.Logf("SetFiles 失败: %v", e)
				} else {
					t.Logf("SetFiles OK")
				}
				time.Sleep(4 * time.Second)
				dump("上传后-弹窗内 img", `() => { const o=[]; document.querySelectorAll('.el-dialog img').forEach(im=>{o.push({src:(im.src||'').slice(0,70), cls:String(im.className).slice(0,30), parentCls:String(im.parentElement?im.parentElement.className:'').slice(0,40), vis:im.offsetParent!==null});}); return JSON.stringify(o.slice(0,8)); }`)
				dump("上传后-确定/取消按钮形态", `() => { const o=[]; document.querySelectorAll('.el-dialog *').forEach(e=>{ const t=(e.textContent||'').trim(); if((t==='确定'||t==='取消')&&e.childElementCount<=1) o.push({tag:e.tagName, cls:String(e.className).slice(0,40), dis:e.disabled===true||/disabled/i.test(String(e.className))}); }); return JSON.stringify(o.slice(0,8)); }`)
				// 切到「本地上传」tab(刚 SetFiles 的图在这个 pane 里),再选中图。
				if r, e := page.Eval(`() => {
					const tab = [...document.querySelectorAll('.el-dialog *')].find(e => e.childElementCount===0 && (e.textContent||'').trim()==='本地上传');
					if (!tab) return 'no-local-tab';
					tab.click();
					return 'tab-switched';
				}`); e == nil && r != nil {
					t.Logf("切本地上传 tab: %s", r.Value.Str())
				}
				time.Sleep(1500 * time.Millisecond)
				if r, e := page.Eval(`() => {
					const im = [...document.querySelectorAll('.el-dialog img')].find(i => i.offsetParent!==null && /res\.mp\.sohu\.com|sohucs|sohu-img/.test(i.src||''));
					if (!im) return 'no-visible-cdn-img';
					const tile = im.closest('.img-wrapper,li,div[class*=item]')||im;
					tile.click();
					return 'selected:' + String(tile.className).slice(0,40);
				}`); e == nil && r != nil {
					t.Logf("选中上传图: %s", r.Value.Str())
				}
				time.Sleep(1500 * time.Millisecond)
				dump("选中后-确定按钮", `() => { const o=[]; document.querySelectorAll('.el-dialog p.button,.el-dialog button').forEach(e=>{ const t=(e.textContent||'').trim(); if(t==='确定'||t==='取消') o.push({tag:e.tagName, cls:String(e.className).slice(0,40), vis:e.offsetParent!==null}); }); return JSON.stringify(o.slice(0,8)); }`)
				if r, e := page.Eval(`() => {
					const btn = [...document.querySelectorAll('.el-dialog p.button,.el-dialog button')].find(e => (e.textContent||'').trim()==='确定' && e.offsetParent!==null && /positive/.test(String(e.className)));
					if (!btn) return 'no-positive-confirm';
					btn.click();
					return 'confirmed';
				}`); e == nil && r != nil {
					t.Logf("点确定: %s", r.Value.Str())
				}
				time.Sleep(2 * time.Second)
				dump("确定后-封面区回填", `() => { const p=document.querySelector('.pic-cover'); const c=document.querySelector('.change-cover'); return JSON.stringify({picBg:p?String(p.style.backgroundImage).slice(0,80):'(no pic-cover)', picVis:!!(p&&p.offsetParent!==null), changeVis:!!(c&&c.offsetParent!==null), dialogOpen:!![...document.querySelectorAll('.el-dialog')].find(d=>d.offsetParent!==null)}); }`)
				if data, e := page.Screenshot(true, nil); e == nil {
					shot := filepath.Join(os.TempDir(), "sohu_cover_upload.png")
					_ = os.WriteFile(shot, data, 0o644)
					t.Logf("上传后截图: %s", shot)
				}
			} else {
				t.Logf("点开后仍无 file input: %v", e)
			}
		}
		return
	}

	// toolbar .ql-image 上传探针。
	if os.Getenv("SOHU_PROBE_TOOLBAR") == "1" {
		dump("工具栏图片按钮", `() => { const o=[]; document.querySelectorAll('button.ql-image,[class*="ql-image"],[aria-label*="图"],[title*="图"]').forEach(e=>{o.push({tag:e.tagName, cls:String(e.className).slice(0,40), al:e.getAttribute('aria-label')||'', title:e.getAttribute('title')||''});}); return JSON.stringify(o.slice(0,10)); }`)
		_, _ = page.Eval(`() => { const b=document.querySelector('button.ql-image,[class*="ql-image"]'); if(b){ try{ b.click(); }catch(e){} return 'clicked'; } return 'no-ql-image'; }`)
		time.Sleep(2 * time.Second)
		dump("点 ql-image 后的 file input", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>{o.push({accept:e.accept||'(any)', cls:String(e.className).slice(0,40), name:e.name});}); return JSON.stringify(o); }`)
		return
	}

	// ── 基础 DOM dump ──
	dump("标题 input", `() => { const o=[]; document.querySelectorAll('input').forEach(e=>{ const ph=e.placeholder||''; if(ph.includes('标题')||ph.includes('请输入')) o.push({ph, cls:String(e.className).slice(0,40)}); }); return JSON.stringify(o.slice(0,8)); }`)
	dump("Quill 正文容器", `() => { const out={hasWindowQuill:!!window.Quill, editors:[]}; document.querySelectorAll('.ql-editor,[contenteditable=true]').forEach(e=>out.editors.push({tag:e.tagName, cls:String(e.className).slice(0,50), ph:e.getAttribute('data-placeholder')||'', hasQuill:!!(window.Quill&&window.Quill.find&&window.Quill.find(e))||!!e.__quill})); return JSON.stringify(out); }`)
	dump("封面文案元素", `() => { const o=[]; document.querySelectorAll('*').forEach(el=>{ if(el.childElementCount!==0) return; const t=(el.textContent||'').trim(); if(t&&(t.includes('封面')||t.includes('添加封面'))) o.push({tag:el.tagName, cls:String(el.className).slice(0,50), text:t.slice(0,16)}); }); return JSON.stringify(o.slice(0,12)); }`)
	dump("所有 file input(封面/插图入口)", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>{o.push({accept:e.accept||'(any)', name:e.name, id:e.id, cls:String(e.className).slice(0,40)});}); return JSON.stringify(o); }`)
	dump("发布相关 li[report-attr]", `() => { const o=[]; document.querySelectorAll('li[report-attr]').forEach(e=>{o.push({ra:e.getAttribute('report-attr'), text:(e.textContent||'').trim().slice(0,10)});}); return JSON.stringify(o.slice(0,15)); }`)
	dump("发布相关按钮(文案)", `() => { const o=[]; document.querySelectorAll('button,li,[role=button],.el-button').forEach(e=>{ const t=(e.textContent||'').trim(); if(t&&(t.includes('发布')||t.includes('草稿')||t.includes('预览'))&&t.length<=10) o.push({tag:e.tagName, ra:e.getAttribute('report-attr')||'', text:t}); }); return JSON.stringify(o.slice(0,12)); }`)
}

// downloadProbeImage 下载一张真图供 paste 探针用,返回本地路径(失败空串)。
func downloadProbeImage(t *testing.T, ctx context.Context) string {
	t.Helper()
	tmp := t.TempDir()
	dl, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realCoverURL})
	if len(dl) > 0 {
		return dl[0].LocalPath
	}
	return ""
}
