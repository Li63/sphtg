package bilibili

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// ocrViaDdddocr 调本机 python 的 ddddocr 识别字符验证码图(原型用)。
// 生产应换常驻 sidecar(避免每次 import+载模型 ~1-3s)或 Go-ONNX 内嵌。
func ocrViaDdddocr(t *testing.T, imgPath string) string {
	out, err := exec.Command("python", "-c",
		"import ddddocr,sys;print(ddddocr.DdddOcr(show_ad=False).classification(open(sys.argv[1],'rb').read()),end='')",
		imgPath).Output()
	if err != nil {
		t.Logf("ddddocr 调用失败: %v", err)
		return ""
	}
	return strings.TrimSpace(string(out))
}

// enterBilibiliEditorFrame 从已在落地页的 page,进 york/read-draft 点"新的创作",
// 等顶层导航到 new-edit、york/read-editor iframe 出现且 ProseMirror 就绪,返回该编辑器 frame。
//
// 直接**复用生产 enterEditor**(real/synth 轮流点 + .ProseMirror 存在性检测):真站此按钮的
// real click 偶发"成功却不导航",生产路径靠轮流两种点击更稳;探针曾自带一个 real-only 弱版
// 导致进编辑器约 50% 失败,已删除改委托。
func enterBilibiliEditorFrame(page *rod.Page, ctx context.Context) *rod.Page {
	page = page.Context(ctx)
	if fr, err := New(platform.Deps{}).enterEditor(page); err == nil {
		return fr
	}
	// 回落:新建被"达到当日投稿上限"弹窗挡住(LV1-3 每天 1 篇)时,改打开草稿箱现有草稿进编辑器
	// —— 编辑草稿不算新投稿、不受额度限制,足够探工具栏/图片上传(只有真·发布才受额度限)。
	return openDraftEditorFrame(page, ctx)
}

// tryWithin 在硬墙钟超时内跑 fn(rod 交互)。rod 的 Hover/ScrollIntoView 内部 WaitStableRAF 在页面
// 有持续动画(如"达到当日投稿上限"弹窗的吉祥物)时会无视 element.Timeout 永久挂起 —— 用 goroutine +
// time.After 强制兜底(超时则放弃该次交互,泄漏的 goroutine 在探针进程退出时回收,可接受)。
func tryWithin(d time.Duration, fn func()) {
	done := make(chan struct{})
	go func() { defer close(done); _ = rod.Try(fn) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// allFrames 返回 page 下所有可取的 iframe Frame。
func allFrames(page *rod.Page) []*rod.Page {
	var out []*rod.Page
	ifrs, _ := page.Elements("iframe")
	for _, ifr := range ifrs {
		if fr, e := ifr.Frame(); e == nil {
			out = append(out, fr)
		}
	}
	return out
}

// openDraftEditorFrame 在 york/read-draft iframe 内点开第一张草稿卡片,等 .ProseMirror 就绪返回编辑器 frame。
// 先点掉"达到当日投稿上限"弹窗的「确认」(否则遮罩挡住草稿卡片)。
func openDraftEditorFrame(page *rod.Page, ctx context.Context) *rod.Page {
	deadline := time.Now().Add(40 * time.Second)
	var lastClick time.Time
	for time.Now().Before(deadline) {
		for _, fr := range allFrames(page) {
			if has, _, _ := fr.Has(".ProseMirror"); has {
				return fr.Context(ctx)
			}
		}
		if time.Since(lastClick) > 4*time.Second {
			// 关"达到当日投稿上限"弹窗(点掉所有 frame 里可见的「确认」)。
			for _, fr := range allFrames(page) {
				_, _ = fr.Eval(`() => { const b=[...document.querySelectorAll('button,[class*=btn],[role=button],span,div')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='确认'); if(b) try{b.click();}catch(_){} }`)
			}
			// 在 york/read-draft iframe 里 real click 草稿卡片的「编辑」按钮(真站每条草稿带「编辑」「删除」)。
			for _, fr := range allFrames(page) {
				if res, e := fr.Eval(`() => {
					const el=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && (e.textContent||'').trim()==='编辑');
					if(!el) return false;
					el.setAttribute('data-geo-draft','1'); return true;
				}`); e == nil && res != nil && res.Value.Bool() {
					if el, e2 := fr.Timeout(4 * time.Second).Element(`[data-geo-draft="1"]`); e2 == nil {
						_ = rod.Try(func() { el.Timeout(4 * time.Second).ScrollIntoView() })
						_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
						_, _ = fr.Eval(`() => { const el=document.querySelector('[data-geo-draft="1"]'); if(el) el.removeAttribute('data-geo-draft'); }`)
					}
				}
			}
			lastClick = time.Now()
		}
		time.Sleep(1 * time.Second)
	}
	return nil
}

// enterDraftEditorForProbe 探针专用:跳过被"达到当日投稿上限"挡住的"新的创作",直接在草稿箱
// 真实 Hover 草稿卡片露出「编辑」按钮 → 点开进编辑器(同页 iframe 或新标签页都检测)。带完整日志。
func enterDraftEditorForProbe(t *testing.T, page *rod.Page, ctx context.Context) *rod.Page {
	browser := page.Browser()
	findPM := func() *rod.Page {
		pages, _ := browser.Pages()
		for _, pg := range pages {
			ifrs, _ := pg.Elements("iframe")
			for _, ifr := range ifrs {
				if fr, e := ifr.Frame(); e == nil {
					if has, _, _ := fr.Has(".ProseMirror"); has {
						return fr.Context(ctx)
					}
				}
			}
		}
		return nil
	}
	deadline := time.Now().Add(55 * time.Second)
	var last time.Time
	for time.Now().Before(deadline) {
		if fr := findPM(); fr != nil {
			return fr
		}
		if time.Since(last) > 5*time.Second {
			// 关"达到当日投稿上限"弹窗。
			for _, fr := range allFrames(page) {
				_, _ = fr.Eval(`() => { const b=[...document.querySelectorAll('button,[class*=btn],[role=button],span,div')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='确认'); if(b) try{b.click();}catch(_){} }`)
			}
			for _, fr := range allFrames(page) {
				if has, _, _ := fr.Has(`.draft-list`); !has {
					continue
				}
				// 标记草稿卡片(draft-list 下含"最后修改"的项的根)。
				if mk, e := fr.Eval(`() => {
					const leaf=[...document.querySelectorAll('.draft-list *')].find(el=>/最后修改/.test(el.textContent||'') && el.childElementCount<=4);
					if(!leaf) return 'no-card';
					let root=leaf; for(let i=0;i<6&&root.parentElement;i++){ root=root.parentElement; if(/最后修改/.test(root.textContent||'') && (root.textContent||'').includes('编辑')) break; }
					root.setAttribute('data-geo-card','1'); return 'ok:'+root.tagName+'.'+String(root.className).slice(0,30);
				}`); e == nil && mk != nil {
					t.Logf("标记草稿卡片: %s", mk.Value.Str())
				}
				if card, e := fr.Timeout(3 * time.Second).Element(`[data-geo-card="1"]`); e == nil {
					tryWithin(4*time.Second, func() { card.Hover() }) // 真实 hover 露出「编辑/删除」(硬超时兜底)
					time.Sleep(700 * time.Millisecond)
				}
				if res, _ := fr.Eval(`() => JSON.stringify([...document.querySelectorAll('.draft-list *')].filter(e=>e.offsetParent!==null && /^(编辑|删除)$/.test((e.textContent||'').trim())).map(e=>({t:(e.textContent||'').trim(), tag:e.tagName, cls:String(e.className).slice(0,30)})))`); res != nil {
					t.Logf("hover后编辑/删除按钮: %s", res.Value.Str())
				}
				// real click「编辑」。
				if res, e := fr.Eval(`() => { const el=[...document.querySelectorAll('.draft-list *')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='编辑'); if(!el) return false; el.setAttribute('data-geo-edit','1'); return true; }`); e == nil && res != nil && res.Value.Bool() {
					if el, e2 := fr.Timeout(4 * time.Second).Element(`[data-geo-edit="1"]`); e2 == nil {
						err := rod.Try(func() { el.Timeout(5 * time.Second).MustClick() })
						t.Logf("点草稿「编辑」 err=%v", err)
					}
				} else {
					t.Logf("hover后仍没找到可见「编辑」(可能不是 hover 触发,看截图)")
				}
			}
			pages, _ := browser.Pages()
			for _, pg := range pages {
				u := ""
				if info, _ := pg.Info(); info != nil {
					u = info.URL
				}
				t.Logf("  tab=%.72s", u)
			}
			if data, e := page.Screenshot(true, nil); e == nil {
				_ = os.WriteFile(filepath.Join(os.TempDir(), "bili_draftentry.png"), data, 0o644)
			}
			last = time.Now()
		}
		time.Sleep(1 * time.Second)
	}
	return nil
}

// TestBilibiliExplore 用真 cookie 打开真站,按子探针 dump 真实 DOM,校准 publisher.go。
//
//	$env:BILIBILI_EXPLORE="1"; $env:BILIBILI_COOKIE="...\bilibili-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestBilibiliExplore ./internal/domain/platform/bilibili/ -timeout 200s
//
// 子探针(任选其一,不设则默认 dump 落地页结构):
//   - BILIBILI_PROBE_ENTER=1    进编辑器后枚举标签页/iframe 真实结构
//   - BILIBILI_PROBE_EDIT=1     编辑器 frame 内:标题填充 / ProseMirror 粘 HTML / 图片 paste / 发布设置面板
//   - BILIBILI_PROBE_IMG=1      dump 工具栏指纹(找图片按钮)+ 可选 BILIBILI_IMG_BTN_IDX=N 点该项试 SetFiles
//   - BILIBILI_PROBE_CONTENT=1  专栏管理页探最新 read/cv id
func TestBilibiliExplore(t *testing.T) {
	if os.Getenv("BILIBILI_EXPLORE") != "1" {
		t.Skip("未设 BILIBILI_EXPLORE=1,跳过")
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

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	browser, page, cleanup := launchSmokeBrowser(t, bin, os.Getenv("BILIBILI_SMOKE_HEADLESS") == "1")
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}

	dump := func(label, js string) {
		if res, e := page.Eval(js); e == nil && res != nil {
			t.Logf("[%s] %s", label, res.Value.Str())
		} else {
			t.Logf("[%s] eval 失败: %v", label, e)
		}
	}

	// PROBE_CONTENT 走专栏管理页(内容管理→图文管理),不必开编辑器。
	if os.Getenv("BILIBILI_PROBE_CONTENT") == "1" {
		// 图文/专栏管理在 upload-manager/opus(article 那个是视频管理)。
		opusURL := "https://member.bilibili.com/platform/upload-manager/opus"
		if err := page.Navigate(opusURL); err != nil {
			t.Fatalf("打开 opus 管理页: %v", err)
		}
		_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
		time.Sleep(6 * time.Second)
		dump("opus管理页-全文", `() => (document.body.innerText||'').replace(/\n{2,}/g,' | ').slice(0,500)`)
		dump("opus管理页-顶层含id链接", `() => { const o=[]; document.querySelectorAll('a[href]').forEach(a=>{ if(/cv\d{3,}|read\/|opus\/|\d{8,}/.test(a.href||'')) o.push((a.href||'').slice(0,100)); }); return JSON.stringify([...new Set(o)].slice(0,15)); }`)
		dump("opus管理页-含长数字data属性", `() => { const o=[]; document.querySelectorAll('*').forEach(e=>{ for(const at of (e.attributes||[])){ if(/\d{10,}/.test(at.value||'')) o.push({attr:at.name, val:(at.value||'').slice(0,44)}); } }); return JSON.stringify([...new Map(o.map(x=>[x.val,x])).values()].slice(0,12)); }`)
		// 进 opus/management iframe 深挖文章行(已通过文章应有公开链接)。
		var mfr *rod.Page
		if ifrs2, _ := page.Elements("iframe"); ifrs2 != nil {
			for _, ifr := range ifrs2 {
				if s, _ := ifr.Attribute("src"); s != nil && strings.Contains(*s, "opus/management") {
					if fr, e := ifr.Frame(); e == nil {
						mfr = fr.Context(ctx)
						break
					}
				}
			}
		}
		if mfr == nil {
			t.Fatalf("没找到 opus/management iframe")
		}
		dumpM := func(label, js string) {
			if res, e := mfr.Eval(js); e == nil && res != nil {
				t.Logf("[mgmt %s] %s", label, res.Value.Str())
			} else {
				t.Logf("[mgmt %s] err %v", label, e)
			}
		}
		// 先点「专栏」子 tab(真实点击)。
		if el, e := mfr.Timeout(5*time.Second).ElementR("*", `^专栏$`); e == nil {
			_ = rod.Try(func() { el.MustClick() })
		}
		time.Sleep(5 * time.Second)
		dumpM("当前全文", `() => (document.body.innerText||'').replace(/\n{2,}/g,' | ').slice(0,300)`)
		dumpM("标题元素的可点祖先与全行html", `() => {
			let leaf=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && (e.textContent||'').includes('保定企业如何用GEO'));
			if(!leaf) return 'no-title-leaf';
			// 向上找列表行
			let row=leaf; for(let i=0;i<8&&row.parentElement;i++){ if((row.textContent||'').length>120) break; row=row.parentElement; }
			const links=[...row.querySelectorAll('a[href]')].map(a=>a.href);
			const allAttrs=[]; row.querySelectorAll('*').forEach(e=>{for(const at of (e.attributes||[])){const m=(at.value||'').match(/\b\d{8,}\b/);if(m)allAttrs.push(at.name+'='+m[0]);}});
			return JSON.stringify({links:[...new Set(links)].slice(0,10), ids:[...new Set(allAttrs)].slice(0,15), html:row.outerHTML.replace(/\s+/g,' ').slice(0,700)});
		}`)
		// 点标题试试跳转(看会不会开新标签到 read/cv 或 opus)。
		_, _ = mfr.Eval(`() => { const leaf=[...document.querySelectorAll('*')].find(e=>e.childElementCount===0 && (e.textContent||'').includes('保定企业如何用GEO')); if(leaf){ const a=leaf.closest('a')||leaf; a.setAttribute('data-geo-title','1'); } }`)
		if el, e := mfr.Timeout(4 * time.Second).Element(`[data-geo-title="1"]`); e == nil {
			_ = rod.Try(func() { el.MustClick() })
			time.Sleep(4 * time.Second)
			if pages, _ := browser.Pages(); pages != nil {
				for _, pg := range pages {
					if info, _ := pg.Info(); info != nil && (strings.Contains(info.URL, "read/cv") || strings.Contains(info.URL, "/opus/")) {
						t.Logf("⭐点标题打开了文章页: %s", info.URL)
					}
				}
			}
		}
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_opus.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("opus管理页截图: %s", shot)
		}
		return
	}

	// 打开专栏投稿落地页。
	if err := page.Navigate(defaultLaunchURL); err != nil {
		t.Fatalf("打开落地页: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	if info, _ := page.Info(); info != nil && (strings.Contains(info.URL, "passport") || strings.Contains(info.URL, "/login")) {
		t.Fatalf("cookie 失效,被重定向到登录页: %s", info.URL)
	}
	p := New(platform.Deps{})
	for range 3 {
		p.dismissPopups(page)
		time.Sleep(700 * time.Millisecond)
	}

	// PROBE_DRAFT:dump york/read-draft iframe 的草稿箱结构(找草稿卡片可点选择器)。
	// 落地页即可见草稿箱,无需触发"达到当日投稿上限"弹窗。
	if os.Getenv("BILIBILI_PROBE_DRAFT") == "1" {
		time.Sleep(3 * time.Second)
		hitDraft := false
		for _, fr := range allFrames(page) {
			href := ""
			if res, _ := fr.Eval(`() => location.href`); res != nil {
				href = res.Value.Str()
			}
			if !strings.Contains(href, "read-draft") {
				continue
			}
			hitDraft = true
			if res, e := fr.Eval(`() => {
				const out={};
				out.text=(document.body.innerText||'').replace(/\n+/g,' | ').slice(0,400);
				out.hasLastMod=/最后修改/.test(document.body.innerText||'');
				const leaf=[...document.querySelectorAll('*')].find(el=>el.childElementCount===0 && /最后修改/.test(el.textContent||''));
				if(leaf){ let root=leaf; for(let i=0;i<6&&root.parentElement;i++){ if((root.textContent||'').length>260) break; root=root.parentElement;} out.card={tag:root.tagName,cls:String(root.className).slice(0,70),html:root.outerHTML.replace(/\s+/g,' ').slice(0,700)}; }
				out.clickables=[...document.querySelectorAll('a,[class*=card],[class*=draft],[class*=item],[class*=list]')].slice(0,14).map(e=>({tag:e.tagName,cls:String(e.className).slice(0,46),t:(e.textContent||'').trim().slice(0,18)}));
				return JSON.stringify(out);
			}`); e == nil && res != nil {
				t.Logf("[draft iframe] %s", res.Value.Str())
			}
		}
		if !hitDraft {
			t.Logf("没找到 read-draft iframe;顶层 iframe srcs:")
			for _, fr := range allFrames(page) {
				if res, _ := fr.Eval(`() => location.href`); res != nil {
					t.Logf("  frame href=%.80s", res.Value.Str())
				}
			}
		}
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_draft.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("草稿箱截图: %s", shot)
		}
		return
	}

	// PROBE_RETRY:复刻生产 enterEditor 的重试循环,逐迭代日志(诊断"点新建不导航")。
	if os.Getenv("BILIBILI_PROBE_RETRY") == "1" {
		deadline := time.Now().Add(40 * time.Second)
		var lastClick time.Time
		for i := 0; time.Now().Before(deadline); i++ {
			topURL := ""
			if info, _ := page.Info(); info != nil {
				topURL = info.URL
			}
			ifrs, _ := page.Elements("iframe")
			var srcs []string
			pmFound := false
			for _, ifr := range ifrs {
				ss := ""
				if s, _ := ifr.Attribute("src"); s != nil {
					ss = *s
				}
				if len(ss) > 34 {
					ss = ss[len(ss)-34:]
				}
				srcs = append(srcs, ss)
				if fr, e := ifr.Frame(); e == nil {
					if has, _, _ := fr.Has(".ProseMirror"); has {
						pmFound = true
					}
				}
			}
			// 枚举所有标签页(编辑器可能在新标签页打开)。
			var tabURLs []string
			if pages, _ := browser.Pages(); pages != nil {
				for _, pg := range pages {
					if info, _ := pg.Info(); info != nil {
						u := info.URL
						if len(u) > 40 {
							u = u[len(u)-40:]
						}
						tabURLs = append(tabURLs, u)
					}
				}
			}
			t.Logf("iter%d top=%.46s ifr=%d srcs=%v pm=%v tabs=%v", i, topURL, len(ifrs), srcs, pmFound, tabURLs)
			if pmFound {
				t.Log("✅ ProseMirror 出现")
				break
			}
			if time.Since(lastClick) > 6*time.Second {
				for _, ifr := range ifrs {
					s, _ := ifr.Attribute("src")
					if s == nil || !strings.Contains(*s, "york/read-draft") {
						continue
					}
					fr, e := ifr.Frame()
					if e != nil {
						continue
					}
					// 标记 新的创作 元素,然后用 rod **真实点击**(isTrusted=true)。
					mode := os.Getenv("BILIBILI_CLICK_MODE") // "real"(默认) / "synth"
					if res, e2 := fr.Eval(`() => { const el=[...document.querySelectorAll('button,a,div,span')].find(e=>{const t=(e.textContent||'').trim(); return t==='新的创作'||(t.includes('新的创作')&&t.length<=10);}); if(el){ el.setAttribute('data-geo-new','1'); return true;} return false; }`); e2 == nil && res != nil && res.Value.Bool() {
						if mode == "synth" {
							_, _ = fr.Eval(`() => { const el=document.querySelector('[data-geo-new="1"]'); if(el) el.click(); }`)
							t.Logf("  [synth] 点了新建")
						} else if el, e3 := fr.Timeout(5 * time.Second).Element(`[data-geo-new="1"]`); e3 == nil {
							_ = el.ScrollIntoView()
							err := rod.Try(func() { el.Timeout(6 * time.Second).MustClick() })
							t.Logf("  [real] 点新建 err=%v", err)
						}
					} else {
						t.Logf("  没找到新建按钮")
					}
				}
				lastClick = time.Now()
			}
			time.Sleep(1 * time.Second)
		}
		return
	}

	// PROBE_PUBDUMP:用**生产 fillTitle/fillBody 灌满整篇(文字+3 内联图)**后点「发布」,逐秒 dump 完整
	// 后续状态(可见按钮/弹窗/iframe/「请完成验证」/.bili-img-verify/geetest/URL),诊断"满篇真发卡住"
	// 与"短文 PROBE_PUBLISH 出滑块"的差异。**不解验证码、不真发**(只触发 + dump)。
	if os.Getenv("BILIBILI_PROBE_PUBDUMP") == "1" {
		fr := enterBilibiliEditorFrame(page, ctx)
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		pub := New(platform.Deps{})
		tmp := t.TempDir()
		imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, realInlineURLs)
		inline := map[string]string{}
		for _, im := range imgs {
			inline[im.OriginalURL] = im.LocalPath
		}
		art := &platform.Article{Title: realArticleTitle, Content: weaveInlineImages(loadArticleMD(), realInlineURLs), InlineImages: inline}
		if e := pub.fillTitle(fr, art.Title); e != nil {
			t.Logf("fillTitle err=%v", e)
		}
		if e := pub.fillBody(fr, art); e != nil {
			t.Logf("fillBody err=%v", e)
		}
		if r, _ := fr.Eval(`() => JSON.stringify({n:document.querySelectorAll('.ProseMirror img').length, srcs:[...document.querySelectorAll('.ProseMirror img')].map(i=>(i.getAttribute('src')||i.src||'').slice(0,46))})`); r != nil {
			t.Logf("灌完正文 img: %s", r.Value.Str())
		}
		// 精确点「发布」。
		if r, _ := fr.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return 'no-btn'; try{b.click();}catch(_){return 'click-err';} return 'clicked'; }`); r != nil {
			t.Logf("点发布: %s", r.Value.Str())
		}
		dumpAll := func(label string) {
			js := `() => {
				const out={url:location.href.slice(0,80)};
				out.btns=[...document.querySelectorAll('button,[role=button]')].filter(e=>e.offsetParent!==null).map(e=>(e.textContent||'').trim()).filter(t=>t&&t.length<=14).slice(0,18);
				out.modals=[...document.querySelectorAll('[class*=modal],[class*=Modal],[class*=dialog],[class*=Dialog],[class*=popup],[class*=Popup],[class*=verify],[class*=Verify],[class*=gaia],[class*=geetest]')].filter(e=>e.offsetParent!==null).map(e=>({cls:String(e.className).slice(0,40),t:(e.innerText||'').replace(/\s+/g,' ').slice(0,80)})).slice(0,8);
				out.biliImgVerify=!!document.querySelector('.bili-img-verify');
				out.verifyText=['请完成验证','安全验证','滑块','拖动','向右','请输入','验证码','审核','成功','频繁','违规','封面','失败'].filter(k=>(document.body.innerText||'').includes(k));
				out.iframes=[...document.querySelectorAll('iframe')].map(f=>(f.getAttribute('src')||'').slice(-40)).slice(0,8);
				return JSON.stringify(out);
			}`
			if r, _ := page.Eval(js); r != nil {
				t.Logf("[top %s] %s", label, r.Value.Str())
			}
			if r, _ := fr.Eval(js); r != nil {
				t.Logf("[frame %s] %s", label, r.Value.Str())
			}
		}
		for i := range 18 {
			time.Sleep(1500 * time.Millisecond)
			dumpAll(strconv.Itoa((i+1)*15) + "ds")
		}
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_pubdump.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("截图: %s", shot)
		}
		return
	}

	// PROBE_PUBLISH:进编辑器,填标题+短正文,点"发布",dump 弹窗真容(确认框?geetest 滑块?)。
	if os.Getenv("BILIBILI_PROBE_PUBLISH") == "1" {
		fr := enterBilibiliEditorFrame(page, ctx)
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		_, _ = fr.Eval(`() => { const el=document.querySelector('textarea.title-input__inner'); if(el){ el.focus(); const s=Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set; s.call(el,'GEO探针发布测试标题'); el.dispatchEvent(new Event('input',{bubbles:true})); } }`)
		_, _ = fr.Eval(`() => { const ed=document.querySelector('.ProseMirror'); ed.focus(); const dt=new DataTransfer(); dt.setData('text/html','<p>这是发布探针的正文内容,用于探查发布弹窗。GEO 测评保定企业。</p>'); const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true}); Object.defineProperty(evt,'clipboardData',{value:dt}); ed.dispatchEvent(evt); }`)
		time.Sleep(1500 * time.Millisecond)
		// 精确点"发布"。
		clicked, _ := fr.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return 'no-btn'; b.setAttribute('data-geo-pub','1'); return 'marked'; }`)
		if clicked != nil && clicked.Value.Str() == "marked" {
			if el, e := fr.Timeout(3 * time.Second).Element(`[data-geo-pub="1"]`); e == nil {
				_ = el.ScrollIntoView()
				_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
			}
		} else {
			t.Logf("没找到发布按钮: %v", clicked)
		}
		time.Sleep(3 * time.Second)
		dumpBoth := func(label, js string) {
			if res, e := fr.Eval(js); e == nil && res != nil {
				t.Logf("[frame %s] %s", label, res.Value.Str())
			}
			if res, e := page.Eval(js); e == nil && res != nil {
				t.Logf("[top %s] %s", label, res.Value.Str())
			}
		}
		dumpBoth("弹窗全文", `() => { const ms=[...document.querySelectorAll('[class*=modal],[class*=Modal],[class*=dialog],[class*=Dialog],[class*=popup],[class*=Popup]')].filter(e=>e.offsetParent!==null); return ms.map(m=>(m.innerText||'').replace(/\n+/g,' ').slice(0,160)).join(' || ').slice(0,400); }`)
		dumpBoth("可见按钮", `() => { const o=[]; document.querySelectorAll('button,[role=button]').forEach(e=>{const t=(e.textContent||'').trim(); if(e.offsetParent!==null&&t&&t.length<=12)o.push(t);}); return JSON.stringify([...new Set(o)].slice(0,20)); }`)
		dumpBoth("geetest元素", `() => { const sels=['.geetest_box','#gt-box','.gt_slider_knob','.gt_holder','[class*=geetest]','[class*=captcha]','[class*=slider]']; const hit=sels.filter(s=>{try{return document.querySelector(s)&&document.querySelector(s).offsetParent!==null;}catch(_){return false;}}); return JSON.stringify(hit); }`)
		dumpBoth("含验证/安全文案", `() => { const t=document.body.innerText||''; const o=[]; ['安全验证','请完成验证','滑块','拖动','验证码','请拖','向右滑'].forEach(k=>{if(t.includes(k))o.push(k);}); return JSON.stringify(o); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_publish.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("发布后截图: %s", shot)
		}
		return
	}

	// PROBE_ENTER:进编辑器后枚举标签页 + 各页 iframe 真实结构。
	if os.Getenv("BILIBILI_PROBE_ENTER") == "1" {
		fr := enterBilibiliEditorFrame(page, ctx)
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		if res, e := fr.Eval(`() => { const ti=document.querySelector('textarea.title-input__inner'); const pm=document.querySelector('.ProseMirror'); const btns=[...document.querySelectorAll('button')].map(b=>(b.textContent||'').trim()).filter(t=>t&&t.length<=8); return JSON.stringify({title:!!ti, pm:!!pm, buttons:[...new Set(btns)].slice(0,15)}); }`); e == nil && res != nil {
			t.Logf("[编辑器 frame 结构] %s", res.Value.Str())
		}
		if info, _ := page.Info(); info != nil {
			t.Logf("顶层URL: %s", info.URL)
		}
		_ = browser
		return
	}

	// PROBE_EDIT:编辑器 frame 内实测 标题 / ProseMirror 粘 HTML / 图片 paste / 发布设置面板。
	if os.Getenv("BILIBILI_PROBE_EDIT") == "1" {
		fr := enterBilibiliEditorFrame(page, ctx)
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		t.Log("✅ 已进编辑器 frame")
		dump2 := func(label, js string) {
			if res, e := fr.Eval(js); e == nil && res != nil {
				t.Logf("[%s] %s", label, res.Value.Str())
			} else {
				t.Logf("[%s] err: %v", label, e)
			}
		}
		dump2("填标题", `() => { const el=document.querySelector('textarea.title-input__inner'); if(!el) return 'no-title'; el.focus(); const setter=Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set; setter.call(el,'探针标题GEO测评'); el.dispatchEvent(new Event('input',{bubbles:true})); return 'val='+el.value; }`)
		dump2("PM粘HTML", `() => { const ed=document.querySelector('.ProseMirror'); if(!ed) return 'no-pm'; ed.focus(); const html='<h2>二级标题</h2><p>正文<strong>加粗</strong>普通</p><ul><li>项一</li><li>项二</li></ul>'; const dt=new DataTransfer(); dt.setData('text/html',html); dt.setData('text/plain','二级标题'); const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true}); Object.defineProperty(evt,'clipboardData',{value:dt}); ed.dispatchEvent(evt); return 'dispatched'; }`)
		time.Sleep(1500 * time.Millisecond)
		dump2("PM粘HTML后结构", `() => { const ed=document.querySelector('.ProseMirror'); return JSON.stringify({h2:ed.querySelectorAll('h1,h2,h3').length, strong:ed.querySelectorAll('strong,b').length, ul:ed.querySelectorAll('ul,ol').length, img:ed.querySelectorAll('img').length, txt:(ed.innerText||'').slice(0,50)}); }`)

		// 图片文件 paste:看 src 是否进 hdslb(对比已知的合成 paste 上传超时问题)。
		tmp := t.TempDir()
		if imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realInlineURLs[0]}); len(imgs) > 0 {
			data, _ := os.ReadFile(imgs[0].LocalPath)
			b64 := base64.StdEncoding.EncodeToString(data)
			_, _ = fr.Eval(`(b64) => { const ed=document.querySelector('.ProseMirror'); ed.focus(); const arr=Uint8Array.from(atob(b64),c=>c.charCodeAt(0)); const file=new File([arr],'inline.png',{type:'image/png'}); const dt=new DataTransfer(); dt.items.add(file); const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true}); Object.defineProperty(evt,'clipboardData',{value:dt}); ed.dispatchEvent(evt); return true; }`, b64)
			time.Sleep(8 * time.Second)
			dump2("文件img paste 8s后img src", `() => JSON.stringify([...document.querySelectorAll('.ProseMirror img')].map(i=>(i.getAttribute('src')||i.src||'').slice(0,70)))`)
		}

		// 发布设置面板。
		_, _ = fr.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],span,div')].find(e=>(e.textContent||'').trim()==='发布设置'); if(b){b.click();} return !!b; }`)
		time.Sleep(2500 * time.Millisecond)
		dump2("发布设置面板全文", `() => (document.body.innerText||'').replace(/\n{2,}/g,' | ').slice(0,500)`)
		dump2("发布设置-封面/分类/话题/file", `() => { const o={files:[],cover:[],cat:[],topic:[]}; document.querySelectorAll('input[type=file]').forEach(e=>o.files.push(e.accept||'(any)')); document.querySelectorAll('*').forEach(e=>{ if(e.childElementCount>2) return; const t=(e.textContent||'').trim(); if(t&&t.length<=12){ if(/封面|头图|上传/.test(t)) o.cover.push(t); if(/分类|频道/.test(t)) o.cat.push(t); if(/话题|标签/.test(t)) o.topic.push(t);} }); return JSON.stringify({files:o.files, cover:[...new Set(o.cover)].slice(0,6), cat:[...new Set(o.cat)].slice(0,6), topic:[...new Set(o.topic)].slice(0,6)}); }`)
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_edit.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("编辑器操作后截图: %s", shot)
		}
		return
	}

	// PROBE_UPLOAD:真站直接调生产 uploadInlineImage,精确定位内联图卡在哪一步(file chooser 是否弹/
	// shadow 点击是否中/CDN 图是否插入)。返回的 error 文案即定位:
	//   "未找到/点不到 shadow「上传图片」" = clickShadowUpload 失败;
	//   "文件框塞图失败" = HandleFileDialog 没接到 fileChooserOpened(点击未触发原生文件框/非 user-gesture);
	//   "插图上传超时(ProseMirror 未出现新图)" = 上传发起了但 CDN 图没插进编辑器。
	if os.Getenv("BILIBILI_PROBE_UPLOAD") == "1" {
		var fr *rod.Page
		if os.Getenv("BILIBILI_VIA_NEW") == "1" {
			fr = enterBilibiliEditorFrame(page, ctx)
		} else {
			fr = enterDraftEditorForProbe(t, page, ctx)
		}
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		pub := New(platform.Deps{})
		tmp := t.TempDir()
		imgs, _, derr := browserkit.DownloadImagesV2(ctx, tmp, []string{realInlineURLs[0]})
		if len(imgs) == 0 {
			t.Fatalf("下载测试图失败: %v", derr)
		}
		countImg := func() int {
			if r, _ := fr.Eval(`() => document.querySelectorAll('.ProseMirror img').length`); r != nil {
				return r.Value.Int()
			}
			return -1
		}
		t.Logf("上传前 ProseMirror img=%d", countImg())
		uerr := pub.uploadInlineImage(fr, imgs[0].LocalPath)
		t.Logf("⭐ uploadInlineImage 返回 err=%v;上传后 ProseMirror img=%d", uerr, countImg())
		// dump 上传后 ProseMirror 里的图 src(看真站 CDN host)。
		if r, _ := fr.Eval(`() => JSON.stringify([...document.querySelectorAll('.ProseMirror img')].map(i=>(i.getAttribute('src')||i.src||'').slice(0,80)))`); r != nil {
			t.Logf("上传后 img src: %s", r.Value.Str())
		}
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_upload.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("截图: %s", shot)
		}
		return
	}

	// PROBE_IMG:dump 工具栏指纹(找图片按钮);可选 BILIBILI_IMG_BTN_IDX=N 点该项试 file input。
	if os.Getenv("BILIBILI_PROBE_IMG") == "1" {
		// 今日投稿额度满时"新的创作"被挡 → 走草稿入口(带 hover + 日志);额度未满可设 BILIBILI_VIA_NEW=1 走正常新建。
		var fr *rod.Page
		if os.Getenv("BILIBILI_VIA_NEW") == "1" {
			fr = enterBilibiliEditorFrame(page, ctx)
		} else {
			fr = enterDraftEditorForProbe(t, page, ctx)
		}
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		dump2 := func(label, js string) {
			if res, e := fr.Eval(js); e == nil && res != nil {
				t.Logf("[%s] %s", label, res.Value.Str())
			}
		}
		dump2("eva3-toolbar-item指纹(mask/svg/outerHTML)", `() => JSON.stringify([...document.querySelectorAll('.eva3-toolbar-item')].map((b,i)=>{
			const cs=getComputedStyle(b);
			const mask=(cs.maskImage||cs.webkitMaskImage||'none');
			const use=b.querySelector('use'); const href=use?(use.getAttribute('xlink:href')||use.getAttribute('href')||''):'';
			return {i, vis:b.offsetParent!==null, title:b.getAttribute('title')||'', mask:mask.replace(/"/g,'').slice(0,46), svg:!!b.querySelector('svg'), href, html:b.outerHTML.replace(/\s+/g,' ').slice(0,70)};
		}))`)
		// 兜底:不限 eva3-toolbar-item,扫编辑器里所有"含 svg 的可点小元素"(真工具栏按钮),看 title/use href。
		dump2("含svg的工具栏按钮候选", `() => {
			const set=new Set();
			document.querySelectorAll('svg').forEach(s=>{ let b=s; for(let i=0;i<4&&b.parentElement;i++){ if(b.getAttribute&&b.getAttribute('class')&&/item|btn|button|tool|menu/i.test(b.className)) break; b=b.parentElement; } set.add(b); });
			return JSON.stringify([...set].filter(e=>e.offsetParent!==null && (e.textContent||'').length<6).slice(0,40).map((e,i)=>{
				const use=e.querySelector('use'); const href=use?(use.getAttribute('xlink:href')||use.getAttribute('href')||''):'';
				return {i, cls:String(e.className).slice(0,40), title:e.getAttribute('title')||'', href, html:e.outerHTML.replace(/\s+/g,' ').slice(0,90)};
			}));
		}`)
		items, _ := fr.Elements(`.eva3-toolbar-item`)
		t.Logf("toolbar item 数: %d", len(items))

		// 图片按钮 = 自定义元素 <eva3-toolbar-image>(指纹 dump 确认)。dump 其属性/shadowRoot/是否 disabled,
		// 并尝试:hover 看 tooltip(禁用原因)+ 强制去 disabled 点击 + shadow 里找 file input。
		dump2("图片按钮eva3-toolbar-image详情", `() => {
			const el=document.querySelector('eva3-toolbar-image');
			if(!el) return 'no-eva3-toolbar-image';
			const attrs={}; for(const a of el.attributes) attrs[a.name]=a.value;
			const sr=el.shadowRoot;
			return JSON.stringify({
				attrs, disabled:el.hasAttribute('disabled'),
				shadow: sr?('has, files='+sr.querySelectorAll('input[type=file]').length+', html='+sr.innerHTML.replace(/\s+/g,' ').slice(0,160)):'(no shadowRoot)',
				childFiles: el.querySelectorAll('input[type=file]').length,
				childHtml: el.innerHTML.replace(/\s+/g,' ').slice(0,160)
			});
		}`)
		if img, e := fr.Timeout(3 * time.Second).Element(`eva3-toolbar-image`); e == nil {
			tryWithin(3*time.Second, func() { img.Hover() })
			time.Sleep(800 * time.Millisecond)
			dump2("hover图片按钮后tooltip/全页提示", `() => { const t=document.body.innerText||''; const ts=[...document.querySelectorAll('[class*=tooltip],[class*=Tooltip],[class*=popper],[role=tooltip]')].filter(e=>e.offsetParent!==null).map(e=>(e.innerText||'').trim()).filter(Boolean); return JSON.stringify({tips:ts.slice(0,4), limitTxt:/上限|额度|等级|实名|权限|LV/.test(t)? (t.match(/[^。\n]{0,30}(上限|额度|等级|实名|权限|LV)[^。\n]{0,20}/)||[''])[0]:''}); }`)
			// 图片按钮非禁用时(额度未满)走完整上传校准:真实点击打开 shadow dropdown → 点「上传图片」
			// → 找 file input(light/shadow)→ SetFiles → 轮询 ProseMirror 出现的 B站 CDN 图。
			// 禁用时(今日额度满"只能保存草稿"态)跳过,留待额度重置/LV4+ 账号再跑——这是写 insertImages 的最后一步。
			disabledNow := true
			if r, _ := fr.Eval(`() => !!document.querySelector('eva3-toolbar-image[disabled]')`); r != nil {
				disabledNow = r.Value.Bool()
			}
			if disabledNow {
				t.Logf("⚠️ eva3-toolbar-image 当前 disabled(页面=「已达到当日投稿上限,只能保存草稿」)→ 跳过图片上传校准。" +
					"路已探明:图片按钮=<eva3-toolbar-image>,shadow 内 <eva3-dropdown> 含「上传图片」「上传图片并添加水印」。" +
					"待今日额度重置或换 LV4+ 账号(无日上限),重跑本探针即自动完成上传校准 + 落 CDN host。")
			} else {
				tryWithin(3*time.Second, func() { img.MustClick() }) // 打开图片 dropdown
				time.Sleep(800 * time.Millisecond)
				_, _ = fr.Eval(`() => { const h=document.querySelector('eva3-toolbar-image'); const sr=h&&h.shadowRoot; if(!sr) return; const it=[...sr.querySelectorAll('*')].find(e=>e.childElementCount===0 && (e.textContent||'').trim()==='上传图片'); if(it) it.click(); }`)
				time.Sleep(1500 * time.Millisecond)
				dump2("点「上传图片」后file input(light+shadow)", `() => { const all=[...document.querySelectorAll('input[type=file]')]; const h=document.querySelector('eva3-toolbar-image'); if(h&&h.shadowRoot) all.push(...h.shadowRoot.querySelectorAll('input[type=file]')); return JSON.stringify(all.map(e=>({accept:e.accept, cls:String(e.className).slice(0,30)}))); }`)
				tmp := t.TempDir()
				var local string
				if imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realInlineURLs[0]}); len(imgs) > 0 {
					local = imgs[0].LocalPath
				}
				if in, e := fr.Timeout(3 * time.Second).Element(`input[type=file]`); e == nil && local != "" {
					_ = in.SetFiles([]string{local})
					t.Log("✅ SetFiles 完成,轮询 ProseMirror 图(记下 CDN host 写进 insertImages)...")
					for s := range 10 {
						time.Sleep(2 * time.Second)
						if res, _ := fr.Eval(`() => JSON.stringify([...document.querySelectorAll('.ProseMirror img')].map(i=>(i.getAttribute('src')||i.src||'')))`); res != nil {
							t.Logf("   [%ds] ProseMirror img: %s", (s+1)*2, res.Value.Str())
						}
					}
				} else {
					t.Logf("点「上传图片」后 light DOM 无 file input(可能在 shadow,需 rod ShadowRoot 取;见上方 dump)")
				}
			}
		}

		if idxStr := os.Getenv("BILIBILI_IMG_BTN_IDX"); idxStr != "" {
			idx, _ := strconv.Atoi(idxStr)
			if idx >= 0 && idx < len(items) {
				_ = items[idx].Click("left", 1)
				time.Sleep(2 * time.Second)
				dump2("点该项后-file input", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>o.push({accept:e.accept, cls:String(e.className).slice(0,30)})); return JSON.stringify(o); }`)
				if in, e := fr.Timeout(3 * time.Second).Element(`input[type=file]`); e == nil {
					tmp := t.TempDir()
					if imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realInlineURLs[0]}); len(imgs) > 0 {
						_ = in.SetFiles([]string{imgs[0].LocalPath})
						t.Log("✅ SetFiles 完成,等上传...")
						for _, w := range []int{4, 12, 22} {
							time.Sleep(time.Duration(w) * time.Second / 3)
							if res, _ := fr.Eval(`() => JSON.stringify([...document.querySelectorAll('.ProseMirror img')].map(i=>(i.getAttribute('src')||i.src||'').slice(0,70)))`); res != nil {
								t.Logf("SetFiles后img src: %s", res.Value.Str())
							}
						}
					}
				} else {
					t.Logf("点该项后没出现 file input: %v", e)
				}
			}
		} else if os.Getenv("BILIBILI_IMG_SCAN") == "1" {
			// 图片按钮已确认是 <eva3-toolbar-image>(见上方详情 dump),此全量逐项真实点击扫描仅在
			// BILIBILI_IMG_SCAN=1 时跑(慢,~140s)。图标用 CSS mask 渲染、DOM 无文字指纹,JS click
			// 不触发 → 真实 rod 点击(hover+click,带超时)逐项试,检测新增 file input / 上传 modal。
			countFiles := func() int {
				if res, e := fr.Eval(`() => document.querySelectorAll('input[type=file]').length`); e == nil && res != nil {
					return res.Value.Int()
				}
				return 0
			}
			newModal := func() string {
				res, _ := fr.Eval(`() => { const ms=[...document.querySelectorAll('[class*=modal],[class*=Modal],[class*=dialog],[class*=Dialog],[class*=popup],[class*=Popup],[class*=upload],[class*=Upload]')].filter(e=>e.offsetParent!==null); for(const m of ms){ const t=(m.innerText||''); if(/上传|图片|本地|拖.*到此|jpg|png/.test(t)) return (t).replace(/\s+/g,' ').slice(0,80);} return ''; }`)
				if res != nil {
					return res.Value.Str()
				}
				return ""
			}
			closeModal := func() {
				_, _ = fr.Eval(`() => { const x=[...document.querySelectorAll('[class*=close],[class*=Close],[aria-label=关闭],[class*=icon-close]')].find(e=>e.offsetParent!==null); if(x){try{x.click();}catch(_){}}}`)
			}
			tmp := t.TempDir()
			var local string
			if imgs, _, _ := browserkit.DownloadImagesV2(ctx, tmp, []string{realInlineURLs[0]}); len(imgs) > 0 {
				local = imgs[0].LocalPath
			}
			base := countFiles()
			found := -1
			for i := range items {
				if vis, _ := items[i].Visible(); !vis {
					continue
				}
				// 真实 hover+click(带超时,不卡)。
				_ = rod.Try(func() { items[i].Timeout(2 * time.Second).Hover() })
				_ = rod.Try(func() { items[i].Timeout(2500 * time.Millisecond).MustClick() })
				time.Sleep(1200 * time.Millisecond)
				nf, modal := countFiles(), newModal()
				if nf > base || modal != "" {
					found = i
					t.Logf("⭐ 命中 toolbar item[%d]: file input %d→%d, modal=%q", i, base, nf, modal)
					dump2("命中后-file input", `() => { const o=[]; document.querySelectorAll('input[type=file]').forEach(e=>o.push({accept:e.accept, cls:String(e.className).slice(0,40)})); return JSON.stringify(o); }`)
					if in, e := fr.Timeout(3 * time.Second).Element(`input[type=file]`); e == nil && local != "" {
						_ = in.SetFiles([]string{local})
						t.Log("   ✅ SetFiles 完成,轮询 ProseMirror 图(看 src 落到哪个 CDN host)...")
						for s := range 10 {
							time.Sleep(2 * time.Second)
							if res, _ := fr.Eval(`() => JSON.stringify([...document.querySelectorAll('.ProseMirror img')].map(i=>(i.getAttribute('src')||i.src||'')))`); res != nil {
								t.Logf("   [%ds] ProseMirror img: %s", (s+1)*2, res.Value.Str())
							}
						}
					}
					break
				}
				closeModal() // 没命中:关掉可能弹出的别的 popover 再试下一项
			}
			if found < 0 {
				t.Logf("⚠️ 逐项真实点击均未冒 file input/上传 modal —— 看指纹 dump 与 bili_img.png 截图,或 BILIBILI_PROBE_CAPTCHA 抓上传接口")
			}
		}
		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_img.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("图片探针截图: %s", shot)
		}
		return
	}

	// PROBE_CAPTCHA:验证码逆向专用抓包探针(JS 逆向第一步——把目标仪表化)。
	// 进编辑器→填稿→开 CDP 全程网络抓包→点「发布」触发验证码→dump 验证码真容:
	//   ① 全程网络请求(URL/方法/状态/POST体,关键请求带响应体)——逆向"取图+提交"流程的核心;
	//   ② 验证码弹窗 outerHTML + input 框 + 页内 iframe(看验证码渲染在哪);
	//   ③ 验证码相关全局对象 + 已加载资源 URL(判类型:极验?自研字符码?);
	//   ④ 把弹窗里的验证码图(data:base64 / canvas)解码存盘,供 OCR 试验;
	//   ⑤ 整页截图。
	// 默认**只触发不求解**(不会真发)。设 BILIBILI_CAPTCHA_INTERACTIVE=1 则等你手动解码点确定
	// (⚠ 会真发一篇),好把"提交答案"那条请求也抓进网络日志(逆向提交流程的关键一环)。
	if os.Getenv("BILIBILI_PROBE_CAPTCHA") == "1" {
		fr := enterBilibiliEditorFrame(page, ctx)
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		// 填标题 + 短正文(够触发发布即可)。
		_, _ = fr.Eval(`() => { const el=document.querySelector('textarea.title-input__inner'); if(el){ el.focus(); const s=Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set; s.call(el,'GEO验证码逆向抓包探针'); el.dispatchEvent(new Event('input',{bubbles:true})); } }`)
		_, _ = fr.Eval(`() => { const ed=document.querySelector('.ProseMirror'); if(!ed) return; ed.focus(); const dt=new DataTransfer(); dt.setData('text/html','<p>验证码逆向抓包探针正文,仅用于触发发布弹窗。</p>'); const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true}); Object.defineProperty(evt,'clipboardData',{value:dt}); ed.dispatchEvent(evt); }`)
		time.Sleep(1500 * time.Millisecond)

		// ── CDP 全程网络抓包(必须在点发布前挂上)──────────────────────────
		type netRec struct {
			URL, Method, Mime, PostData, Body, Type string
			Status                                  int
		}
		var mu sync.Mutex
		recs := map[proto.NetworkRequestID]*netRec{}
		var order []proto.NetworkRequestID
		interesting := func(u string) bool {
			lu := strings.ToLower(u)
			for _, k := range []string{"captcha", "verify", "geetest", "gt/", "gaia", "/risk", "submit", "creative", "article", "validate", "seccode", "register", "/img", "/x/"} {
				if strings.Contains(lu, k) {
					return true
				}
			}
			return false
		}
		if err := (proto.NetworkEnable{}).Call(page); err != nil {
			t.Logf("开 Network 抓包失败(继续): %v", err)
		}
		// EachEvent 在当前 goroutine 同步订阅(点发布前生效),返回的 wait 放后台 goroutine 分发。
		go page.EachEvent(
			func(e *proto.NetworkRequestWillBeSent) {
				mu.Lock()
				recs[e.RequestID] = &netRec{URL: e.Request.URL, Method: e.Request.Method, PostData: e.Request.PostData, Type: string(e.Type)}
				order = append(order, e.RequestID)
				mu.Unlock()
			},
			func(e *proto.NetworkResponseReceived) {
				mu.Lock()
				if r := recs[e.RequestID]; r != nil {
					r.Status = e.Response.Status
					r.Mime = e.Response.MIMEType
				}
				mu.Unlock()
			},
			func(e *proto.NetworkLoadingFinished) {
				mu.Lock()
				r := recs[e.RequestID]
				mu.Unlock()
				if r == nil || !interesting(r.URL) {
					return
				}
				body, err := (proto.NetworkGetResponseBody{RequestID: e.RequestID}).Call(page)
				if err != nil || body == nil {
					return
				}
				b := body.Body
				if body.Base64Encoded {
					b = "(base64 二进制 " + strconv.Itoa(len(b)) + " 字节,疑似图片)"
				} else if len(b) > 1500 {
					b = b[:1500] + "…(截断)"
				}
				mu.Lock()
				r.Body = b
				mu.Unlock()
			},
		)()

		// 点「发布」触发验证码。
		if res, _ := fr.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return 'no-btn'; b.setAttribute('data-geo-pub','1'); return 'marked'; }`); res != nil && res.Value.Str() == "marked" {
			if el, e := fr.Timeout(3 * time.Second).Element(`[data-geo-pub="1"]`); e == nil {
				_ = el.ScrollIntoView()
				_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
			}
		} else {
			t.Logf("没找到发布按钮: %v", res)
		}

		if os.Getenv("BILIBILI_CAPTCHA_INTERACTIVE") == "1" {
			t.Log(">>> 交互模式:请在浏览器里手动完成验证码并点确定(⚠ 会真发一篇)。我抓全程网络包,最多等 3 分钟…")
			time.Sleep(3 * time.Minute)
		} else {
			t.Log(">>> 触发模式:只触发验证码、不求解(不会真发)。等 6 秒抓挑战包…")
			time.Sleep(6 * time.Second)
		}

		// ── dump 验证码真容(frame + 顶层都看)──────────────────────────────
		dumpBothC := func(label, js string) {
			if res, e := fr.Eval(js); e == nil && res != nil {
				t.Logf("[frame %s] %s", label, res.Value.Str())
			}
			if res, e := page.Eval(js); e == nil && res != nil {
				t.Logf("[top   %s] %s", label, res.Value.Str())
			}
		}
		dumpBothC("已加载验证码资源", `() => JSON.stringify(performance.getEntriesByType('resource').map(r=>r.name).filter(n=>/captcha|geetest|gt[\.\/]|gaia|verify|risk|register-img|hcaptcha|recaptcha/i.test(n)).slice(0,40))`)
		dumpBothC("验证码全局对象", `() => { const ks=Object.keys(window).filter(k=>/geetest|captcha|gaia|risk|gee|tcaptcha/i.test(k)); return JSON.stringify({globals:ks.slice(0,30), initGeetest:typeof window.initGeetest, Geetest:typeof window.Geetest, gt:typeof window.gt}); }`)
		dumpBothC("验证码弹窗outerHTML", `() => { const m=[...document.querySelectorAll('[class*=captcha],[class*=Captcha],[class*=geetest],[id*=captcha],[class*=verify],[class*=Verify],[class*=modal],[class*=Modal],[class*=dialog],[class*=Dialog]')].filter(e=>e.offsetParent!==null); return m.map(e=>e.outerHTML).join('\n====\n').slice(0,5000); }`)
		dumpBothC("验证码input框", `() => JSON.stringify([...document.querySelectorAll('input')].filter(e=>e.offsetParent!==null).map(e=>({type:e.type,name:e.name,id:e.id,ph:e.placeholder,cls:String(e.className).slice(0,40)})))`)
		dumpBothC("页内iframe", `() => JSON.stringify([...document.querySelectorAll('iframe')].map(f=>(f.src||'').slice(0,90)).filter(Boolean))`)

		// 保存验证码图(弹窗里的 <img> / <canvas>;data:base64 直接解码存盘,http 链接打印出来)。
		if res, e := fr.Eval(`() => { const cs=[...document.querySelectorAll('[class*=captcha] img,[class*=verify] img,[class*=modal] img,[class*=dialog] img,[class*=captcha] canvas,canvas')]; for(const el of cs){ if(el.offsetParent===null) continue; if(el.tagName==='CANVAS'){ try{return el.toDataURL('image/png');}catch(_){continue;} } const s=el.getAttribute('src')||el.src||''; if(s) return s; } return ''; }`); e == nil && res != nil {
			src := res.Value.Str()
			switch {
			case strings.HasPrefix(src, "data:image"):
				if i := strings.Index(src, ","); i > 0 {
					if data, err := base64.StdEncoding.DecodeString(src[i+1:]); err == nil {
						shot := filepath.Join(os.TempDir(), "bili_captcha_img.png")
						_ = os.WriteFile(shot, data, 0o644)
						t.Logf("✅ 验证码图(base64)已存: %s (%d 字节) —— 可拿去试 OCR", shot, len(data))
					}
				}
			case src != "":
				t.Logf("验证码图是 URL(非内联 base64): %s —— 见网络日志里这条的响应", src)
			default:
				t.Logf("弹窗里没抓到 <img>/<canvas>(可能在跨域 iframe 内,看 iframe 列表 + 网络日志)")
			}
		}

		if data, e := page.Screenshot(true, nil); e == nil {
			shot := filepath.Join(os.TempDir(), "bili_captcha.png")
			_ = os.WriteFile(shot, data, 0o644)
			t.Logf("验证码页面截图: %s", shot)
		}

		// ── 打印网络日志(POST 体 = 逆向"提交答案"的关键)────────────────────
		mu.Lock()
		t.Logf("──────── 验证码相关网络请求(总抓 %d 条)────────", len(order))
		for _, id := range order {
			r := recs[id]
			if r == nil || !interesting(r.URL) {
				continue
			}
			line := r.Method + " " + strconv.Itoa(r.Status) + " " + r.URL
			if r.PostData != "" {
				pd := r.PostData
				if len(pd) > 500 {
					pd = pd[:500] + "…"
				}
				line += "\n      ↳ POST体: " + pd
			}
			if r.Body != "" {
				line += "\n      ↳ 响应: " + r.Body
			}
			t.Logf("[NET] %s", line)
		}
		mu.Unlock()
		return
	}

	// PROBE_SOLVE:验证码自动求解闭环原型(OCR 回填)。进编辑器→填稿→点发布→等 .bili-img-verify
	// →dump 弹窗结构(img 剥掉防截断)→读验证码图 base64 存盘→调 ddddocr 识别→原生 setter 填进
	// input.code-input。**默认到此为止(不点确定、不发布,安全)**;设 BILIBILI_DO_SOLVE=1 才点确定+
	// 重试循环(⚠ 成功会真发一篇,DO_SOLVE 时用真实 GEO 内容)。
	if os.Getenv("BILIBILI_PROBE_SOLVE") == "1" {
		doSolve := os.Getenv("BILIBILI_DO_SOLVE") == "1"
		fr := enterBilibiliEditorFrame(page, ctx)
		if fr == nil {
			t.Fatalf("进编辑器 frame 失败")
		}
		// 填稿:DO_SOLVE 用真内容(成功会真发);否则短探针文本。
		title, bodyHTML := "GEO验证码求解探针", "<p>验证码自动求解探针正文,仅用于触发验证码。</p>"
		if doSolve {
			title = realArticleTitle
			bodyHTML = browserkit.StripMarkdownImages(browserkit.RenderMarkdownToHTML(browserkit.StripLeadingTitle(loadArticleMD())))
		}
		_, _ = fr.Eval(`(t) => { const el=document.querySelector('textarea.title-input__inner'); if(el){ el.focus(); const s=Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype,'value').set; s.call(el,t); el.dispatchEvent(new Event('input',{bubbles:true})); } }`, title)
		_, _ = fr.Eval(`(html) => { const ed=document.querySelector('.ProseMirror'); if(!ed) return; ed.focus(); const r=document.createRange(); r.selectNodeContents(ed); r.collapse(false); const sel=window.getSelection(); sel.removeAllRanges(); sel.addRange(r); const dt=new DataTransfer(); dt.setData('text/html',html); dt.setData('text/plain',''); const evt=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true}); Object.defineProperty(evt,'clipboardData',{value:dt}); ed.dispatchEvent(evt); }`, bodyHTML)
		time.Sleep(1500 * time.Millisecond)

		// 点「发布」。
		if res, _ := fr.Eval(`() => { const b=[...document.querySelectorAll('button,[role=button],[class*=button]')].find(e=>e.offsetParent!==null && (e.textContent||'').trim()==='发布'); if(!b) return false; b.setAttribute('data-geo-pub','1'); return true; }`); res != nil && res.Value.Bool() {
			if el, e := fr.Timeout(3 * time.Second).Element(`[data-geo-pub="1"]`); e == nil {
				_ = el.ScrollIntoView()
				_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
			}
		}

		// 等字符验证码弹窗(.bili-img-verify)出现(编辑器 frame 内)。
		var verifyFrame *rod.Page
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if has, _, _ := fr.Has(`.bili-img-verify`); has {
				verifyFrame = fr
				break
			}
			if has, _, _ := page.Has(`.bili-img-verify`); has {
				verifyFrame = page
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if verifyFrame == nil {
			if data, e := page.Screenshot(true, nil); e == nil {
				_ = os.WriteFile(filepath.Join(os.TempDir(), "bili_solve_noverify.png"), data, 0o644)
			}
			t.Fatalf("点发布后没等到字符验证码弹窗 .bili-img-verify(可能本次给了极验/或没触发,看截图)")
		}

		// dump 弹窗结构(img src 剥掉防 base64 截断)+ 可点元素。
		if res, e := verifyFrame.Eval(`() => { const v=document.querySelector('.bili-img-verify'); if(!v) return '(no)'; const c=v.cloneNode(true); c.querySelectorAll('img').forEach(i=>i.setAttribute('src','<stripped>')); return c.outerHTML.replace(/\s+/g,' ').slice(0,2500); }`); e == nil && res != nil {
			t.Logf("[验证码弹窗结构] %s", res.Value.Str())
		}
		if res, e := verifyFrame.Eval(`() => JSON.stringify([...document.querySelectorAll('.bili-img-verify button, .bili-img-verify [class*=btn], .bili-img-verify [class*=button], .bili-img-verify [class*=submit], .bili-img-verify [class*=refresh]')].map(b=>({t:(b.textContent||'').trim().slice(0,10), c:String(b.className).slice(0,50)})))`); e == nil && res != nil {
			t.Logf("[验证码可点元素] %s", res.Value.Str())
		}

		// 求解循环:读图→OCR→填 input(→DO_SOLVE 时点确定+判成功/重试)。
		const maxTries = 5
		passed := false
		for attempt := 1; attempt <= maxTries; attempt++ {
			srcRes, _ := verifyFrame.Eval(`() => { const i=document.querySelector('.bili-img-verify img'); return i ? (i.getAttribute('src')||i.src||'') : ''; }`)
			src := ""
			if srcRes != nil {
				src = srcRes.Value.Str()
			}
			if !strings.HasPrefix(src, "data:image") {
				t.Logf("attempt %d: 没读到验证码图(src=%.30q),停", attempt, src)
				break
			}
			b64 := src[strings.Index(src, ",")+1:]
			data, derr := base64.StdEncoding.DecodeString(b64)
			if derr != nil {
				t.Logf("attempt %d: 验证码图 base64 解码失败: %v", attempt, derr)
				break
			}
			imgPath := filepath.Join(os.TempDir(), fmt.Sprintf("bili_cap_try%d.png", attempt))
			_ = os.WriteFile(imgPath, data, 0o644)
			code := ocrViaDdddocr(t, imgPath)
			t.Logf("attempt %d: OCR=%q (图存 %s)", attempt, code, imgPath)
			if code == "" {
				continue
			}
			// 原生 setter 填进 input.code-input。
			fres, _ := verifyFrame.Eval(`(code) => { const el=document.querySelector('.bili-img-verify input.code-input, .bili-img-verify input[type=text]'); if(!el) return 'no-input'; el.focus(); const s=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set; s.call(el, code); el.dispatchEvent(new Event('input',{bubbles:true})); el.dispatchEvent(new Event('change',{bubbles:true})); return 'val='+el.value; }`, code)
			if fres != nil {
				t.Logf("attempt %d: 回填输入框 → %s", attempt, fres.Value.Str())
			}

			if !doSolve {
				if data, e := page.Screenshot(true, nil); e == nil {
					shot := filepath.Join(os.TempDir(), "bili_solve_filled.png")
					_ = os.WriteFile(shot, data, 0o644)
					t.Logf("✅ 安全模式:已 OCR 并回填输入框,未点确定/未发布。截图: %s", shot)
				}
				return
			}

			// 点确定(真站实测:确定是 <a class="confirm">,不是 button)。
			cres, _ := verifyFrame.Eval(`() => { const b=document.querySelector('.bili-img-verify .confirm'); if(!b) return 'no-btn'; if(b.offsetParent===null) return 'hidden'; try{b.click();}catch(_){return 'click-fail';} return 'clicked'; }`)
			t.Logf("attempt %d: 点确定 → %v", attempt, cres)
			time.Sleep(2500 * time.Millisecond)
			// 验证码消失 = 通过。
			goneRes, _ := verifyFrame.Eval(`() => { const v=document.querySelector('.bili-img-verify'); return !v || v.offsetParent===null; }`)
			if goneRes != nil && goneRes.Value.Bool() {
				t.Logf("✅ attempt %d: 验证码弹窗消失,疑似通过!", attempt)
				passed = true
				break
			}
			// 未过:点「换一张」(span.img-reset)刷新图,等新图加载再重试。
			t.Logf("attempt %d: 未通过(弹窗还在),点「换一张」刷新重试…", attempt)
			_, _ = verifyFrame.Eval(`() => { const r=document.querySelector('.bili-img-verify .img-reset'); if(r) r.click(); }`)
			time.Sleep(1500 * time.Millisecond)
		}

		if doSolve {
			if !passed {
				t.Logf("⚠️ %d 次未过码(看各 attempt 的 OCR 与截图;可能图太糊/确定按钮选择器需校准)", maxTries)
			}
			// 等发布成功 + 抓链接。
			pub := New(platform.Deps{})
			pdl := time.Now().Add(60 * time.Second)
			for time.Now().Before(pdl) {
				if u := pub.findReadCVLink(page, fr); u != "" {
					t.Logf("✅✅ B站【真发成功】URL=%s", u)
					break
				}
				if has, _, _ := page.HasR("*", `发布成功|投稿成功|提交成功|发表成功|正在审核|审核中`); has {
					t.Logf("✅✅ B站【发布成功】(链接审核后可取)")
					break
				}
				if has, _, _ := fr.HasR("*", `发布成功|投稿成功|提交成功|发表成功|正在审核|审核中`); has {
					t.Logf("✅✅ B站【发布成功】(链接审核后可取)")
					break
				}
				time.Sleep(2 * time.Second)
			}
			if data, e := page.Screenshot(true, nil); e == nil {
				shot := filepath.Join(os.TempDir(), "bili_solve_published.png")
				_ = os.WriteFile(shot, data, 0o644)
				t.Logf("求解后截图: %s", shot)
			}
		}
		return
	}

	// ── 默认(无子探针):dump 落地页基础结构 ──────────────────────────────
	dump("落地页-iframe", `() => { const o=[]; document.querySelectorAll('iframe').forEach(el=>o.push((el.src||'').slice(0,70))); return JSON.stringify(o); }`)
	dump("落地页-按钮", `() => { const o=[]; document.querySelectorAll('button,[role=button]').forEach(el=>{const t=(el.textContent||'').trim(); if(t&&t.length<=12) o.push(t);}); return JSON.stringify([...new Set(o)].slice(0,15)); }`)
	if data, e := page.Screenshot(true, nil); e == nil {
		shot := filepath.Join(os.TempDir(), "bili_launch.png")
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("落地页截图: %s", shot)
	}
}
