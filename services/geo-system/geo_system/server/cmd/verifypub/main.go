// 运维工具:真实发布核验与今日头条已确认假失败记录的精准修复。
// 解密各平台账号 cookie（兼容 legacy 与 AAD-bound v2）→ 浏览器注入 cookie 打开 published_url →
// 核验文章是否真实在线(标题命中 / 非登录页 / 非404)+ 截图。修复模式默认 dry-run，
// 只接受显式 record_id→pgc_id/链接清单，不调用发布接口。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
	_ "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	infrabrowser "github.com/yuanxujie/geo-system/internal/infra/browser"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func main() {
	dsn := flag.String("dsn", "", "mysql dsn")
	key := flag.String("key", "", "master_key hex")
	articleID := flag.Int64("article", 1, "article id")
	headless := flag.Bool("headless", true, "headless browser")
	probeAccount := flag.Int64("probe-account", 0, "诊断模式:用该账号 cookie 打开 probe-url")
	probeURL := flag.String("probe-url", "", "诊断模式:要打开的 URL")
	probeSel := flag.String("probe-sel", "", "诊断模式:检查该 CSS 选择器是否存在")
	probeDump := flag.String("probe-dump", "", "诊断模式:dump 文本含此串的元素结构")
	probeClick := flag.String("probe-click", "", "诊断模式:真实点击文本前缀命中此串的最内层元素,再检查 probe-sel 是否出现")
	probeDumpSel := flag.String("probe-dump-sel", "", "诊断模式:dump 此 CSS 选择器的整棵子树")
	probeClickSel := flag.String("probe-click-sel", "", "诊断模式:真实点击此 CSS 选择器元素,再检查 probe-sel 是否出现")
	probeMkNotebook := flag.String("probe-mknotebook", "", "诊断模式(简书):点新建文章→填文集名=此值→提交→看文章编辑器是否出现")
	probeMgr := flag.Bool("probe-mgr", false, "诊断模式:用系统同款 browser.Manager(incognito+指纹)打开 probe-url,复现系统环境")
	probeBiliCard := flag.Bool("probe-bili-card", false, "诊断模式(B站):打开管理页,进 opus/management iframe,dump 首张专栏卡片的链接/属性")
	repairToutiao := flag.String("repair-toutiao", "", "今日头条精准修复清单(JSON record_id→pgc_id/文章链接；默认 dry-run)")
	repairApply := flag.Bool("apply", false, "配合 --repair-toutiao 执行条件更新；不指定时只核验不写库")
	downloadChromium := flag.Bool("download-chromium", false, "下载 rod 默认版本 chromium(=线上版本 1321438)并打印路径")
	flag.Parse()
	if *repairApply && strings.TrimSpace(*repairToutiao) == "" {
		fmt.Fprintln(os.Stderr, "--apply 只能配合 --repair-toutiao 使用")
		os.Exit(2)
	}

	if *downloadChromium {
		b := launcher.NewBrowser()
		p, err := b.Get()
		if err != nil {
			fmt.Println("下载失败:", err)
			os.Exit(1)
		}
		fmt.Println("chromium:", p)
		return
	}

	cph, err := crypto.New(*key)
	if err != nil {
		panic(err)
	}
	db, err := gorm.Open(mysql.Open(*dsn), &gorm.Config{})
	if err != nil {
		panic(err)
	}
	if strings.TrimSpace(*repairToutiao) != "" {
		entries, loadErr := loadToutiaoRepairManifest(*repairToutiao)
		if loadErr != nil {
			fmt.Fprintln(os.Stderr, "读取修复清单失败:", loadErr)
			os.Exit(1)
		}
		verifier, verifyErr := newToutiaoRepairBrowserVerifier(cph, *headless)
		if verifyErr != nil {
			fmt.Fprintln(os.Stderr, "启动今日头条核验浏览器失败:", verifyErr)
			os.Exit(1)
		}
		defer verifier.Close()
		summary, repairErr := runToutiaoRepair(
			context.Background(),
			&gormToutiaoRepairStore{db: db},
			verifier,
			entries,
			*repairApply,
			time.Now(),
			os.Stdout,
		)
		fmt.Printf("核验完成: 总数=%d 可修复=%d 已更新=%d 拒绝=%d\n", summary.Total, summary.Verified, summary.Updated, summary.Rejected)
		if repairErr != nil {
			verifier.Close() // os.Exit 不执行 defer，先显式释放浏览器进程。
			fmt.Fprintln(os.Stderr, repairErr)
			os.Exit(1)
		}
		return
	}

	// 诊断探针:用某账号 cookie 打开某 URL,报告最终 URL/标题/选择器是否存在/正文片段 + 截图。
	if *probeBiliCard && *probeAccount > 0 {
		probeBiliColumnCard(db, cph, *probeAccount, *headless)
		return
	}
	if *probeMgr && *probeAccount > 0 && *probeURL != "" {
		probeWithManager(db, cph, *probeAccount, *probeURL, *probeSel, *headless)
		return
	}
	if *probeAccount > 0 && *probeURL != "" {
		probe(db, cph, *probeAccount, *probeURL, *probeSel, *probeDump, *probeClick, *probeDumpSel, *probeClickSel, *probeMkNotebook, *headless)
		return
	}

	var artTitle string
	db.Raw("SELECT title FROM articles WHERE id=?", *articleID).Scan(&artTitle)
	fmt.Printf("文章标题: %q\n\n", artTitle)
	// 距离匹配用的几个高区分度词块。
	tokens := distinctiveTokens(artTitle)

	type Rec struct {
		ID           int64
		PlatformCode string
		AccountID    int64
		PublishedURL string
	}
	var recs []Rec
	db.Raw(`SELECT id, platform_code, account_id, published_url FROM publish_records
	        WHERE article_id=? AND status='success' AND published_url<>'' ORDER BY id`, *articleID).Scan(&recs)
	if len(recs) == 0 {
		fmt.Println("没有 status=success 且有 URL 的发布记录")
		return
	}

	bin := findChrome()
	l := launcher.New().Bin(bin).Headless(*headless).NoSandbox(true)
	ctrl, err := l.Launch()
	if err != nil {
		panic(err)
	}
	defer l.Cleanup()
	br := rod.New().ControlURL(ctrl)
	if err := br.Connect(); err != nil {
		panic(err)
	}
	defer br.MustClose()

	tmp := os.TempDir()
	for _, r := range recs {
		cb, _ := loadCredentialBundle(db, cph, r.AccountID)

		page, e := br.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if e != nil {
			fmt.Printf("【%s】开页失败: %v\n\n", r.PlatformCode, e)
			continue
		}
		_ = browserkit.ApplyCookies(page, cb)
		pg := page.Timeout(45 * time.Second)
		_ = pg.Navigate(r.PublishedURL)
		_ = rod.Try(func() { pg.MustWaitLoad() })
		time.Sleep(3500 * time.Millisecond)

		finalURL, pageTitle, body := "", "", ""
		if info, _ := page.Info(); info != nil {
			finalURL, pageTitle = info.URL, info.Title
		}
		if res, e := page.Eval(`() => (document.body && document.body.innerText || '').slice(0,3000)`); e == nil && res != nil {
			body = res.Value.Str()
		}
		shot := filepath.Join(tmp, "verify_"+r.PlatformCode+".png")
		if data, e := page.Screenshot(true, nil); e == nil {
			_ = os.WriteFile(shot, data, 0o644)
		}

		hay := pageTitle + "\n" + body
		hit := matchedTokens(hay, tokens)
		loginLike := containsAny(finalURL, "login", "passport", "signin", "/login", "wappass") ||
			containsAny(pageTitle, "登录", "登陆", "请登录")
		notFound := containsAny(pageTitle, "404", "不存在", "无法访问") ||
			containsAny(body, "页面不存在", "文章不存在", "已删除", "内容已删除", "404")

		verdict := "存疑 ⚠️(人工看截图)"
		switch {
		case len(hit) >= 1 && !notFound:
			verdict = "真实在线 ✅(标题命中)"
		case notFound:
			verdict = "404/已删除 ❌"
		case loginLike:
			verdict = "被弹登录 ❌(cookie 失效/未注入)"
		}

		fmt.Printf("【%s】%s\n  url   = %s\n  final = %s\n  title = %q\n  命中词 = %v  cookies=%d条\n  截图  = %s\n\n",
			r.PlatformCode, verdict, r.PublishedURL, finalURL, pageTitle, hit, len(cb.Cookies), shot)
		_ = page.Close()
	}
}

// probeBiliColumnCard B站诊断:打开专栏管理页,进 opus/management iframe,dump 首张卡片的
// outerHTML / 全部 <a href> / data-* 属性,用来找审核中可用的预览/草稿链或文章 id。
func probeBiliColumnCard(db *gorm.DB, cph *crypto.Cipher, accountID int64, headless bool) {
	cb, _ := loadCredentialBundle(db, cph, accountID)
	bin := findChrome()
	l := launcher.New().Bin(bin).Headless(headless).NoSandbox(true)
	ctrl, err := l.Launch()
	if err != nil {
		panic(err)
	}
	defer l.Cleanup()
	br := rod.New().ControlURL(ctrl)
	if err := br.Connect(); err != nil {
		panic(err)
	}
	defer br.MustClose()
	page, _ := br.Page(proto.TargetCreateTarget{URL: "about:blank"})
	_ = browserkit.ApplyCookies(page, cb)
	_ = page.Timeout(45 * time.Second).Navigate("https://member.bilibili.com/platform/upload-manager/opus")
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	time.Sleep(5 * time.Second)

	// 进 opus/management iframe。
	var mfr *rod.Page
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) && mfr == nil {
		ifrs, _ := page.Elements("iframe")
		for _, ifr := range ifrs {
			if s, _ := ifr.Attribute("src"); s != nil && strings.Contains(*s, "opus/management") {
				if fr, e := ifr.Frame(); e == nil {
					mfr = fr.Context(page.GetContext())
				}
			}
		}
		if mfr == nil {
			time.Sleep(1 * time.Second)
		}
	}
	if mfr == nil {
		fmt.Println("没进到 opus/management iframe")
		return
	}
	// 切「专栏」子 tab。
	_, _ = mfr.Eval(`() => { const el=[...document.querySelectorAll('*')].find(e=>(e.textContent||'').trim()==='专栏' && e.offsetParent!==null); if(el) el.click(); return true; }`)
	time.Sleep(3 * time.Second)
	if res, e := mfr.Eval(`() => {
		const card = document.querySelector('[class*=opus-card], [class*=card]');
		if(!card) return JSON.stringify({err:'no card', bodylen:(document.body.innerText||'').length, sample:(document.body.innerText||'').slice(0,200)});
		const links=[...card.querySelectorAll('a[href]')].map(a=>a.getAttribute('href'));
		const dataAttrs=[]; card.querySelectorAll('*').forEach(e=>{ for(const at of (e.attributes||[])){ if(at.name.startsWith('data-')||/\d{6,}/.test(at.value)) dataAttrs.push(at.name+'='+at.value.slice(0,40)); } });
		const title=(card.querySelector('h3,[class*=title]')||{}).textContent||'';
		return JSON.stringify({title:title.trim().slice(0,30), links, dataAttrs:[...new Set(dataAttrs)].slice(0,20), html:card.outerHTML.slice(0,600)});
	}`); e == nil && res != nil {
		fmt.Printf("⟪B站首张卡片⟫ %s\n", res.Value.Str())
	}
	// 点卡片标题,看打开什么 URL(审核中可能是预览/草稿链)。
	_, _ = mfr.Eval(`() => { const h=document.querySelector('.opus-card-meta__title h3, [class*=card] h3, h3'); if(h){ (h.closest('a')||h).click(); } return true; }`)
	time.Sleep(4 * time.Second)
	urls := []string{}
	if pages, _ := br.Pages(); pages != nil {
		for _, pg := range pages {
			if info, _ := pg.Info(); info != nil {
				urls = append(urls, info.URL)
			}
		}
	}
	fmt.Printf("⟪点卡片后所有 tab URL⟫ %v\n", urls)
}

// probeWithManager 用系统**完全相同**的 browser.Manager(incognito 隔离上下文 + 全套指纹/stealth
// 注入)打开 URL,复现系统发布时的浏览器环境,与普通探针(无指纹)对比定位是否指纹害的。
func probeWithManager(db *gorm.DB, cph *crypto.Cipher, accountID int64, url, sel string, headless bool) {
	cb, _ := loadCredentialBundle(db, cph, accountID)
	mgr := infrabrowser.New(infrabrowser.Options{Headless: headless})
	defer func() { _ = mgr.Close() }()
	prov := infrabrowser.NewProvider(mgr)
	sess, err := prov.NewPageForAccount(accountID, "")
	if err != nil {
		fmt.Printf("NewPageForAccount(指纹) 失败: %v\n", err)
		return
	}
	defer sess.Release()
	page := sess.Page()
	_ = browserkit.ApplyCookies(page, cb)
	start := time.Now()
	_ = rod.Try(func() { page.Timeout(60 * time.Second).MustNavigate(url) })
	loadErr := rod.Try(func() { page.Timeout(30 * time.Second).MustWaitLoad() })
	navDur := time.Since(start)
	time.Sleep(6 * time.Second)

	if res, e := page.Eval(`() => navigator.userAgent + ' | platform=' + navigator.platform`); e == nil && res != nil {
		fmt.Printf("  实际 UA/platform = %s\n", res.Value.Str())
	}
	if res, e := page.Eval(`() => { const d=navigator.userAgentData; return d ? ('brands='+JSON.stringify(d.brands)+' platform='+d.platform) : 'userAgentData=undefined'; }`); e == nil && res != nil {
		fmt.Printf("  userAgentData = %s\n", res.Value.Str())
	}
	finalURL, pageTitle, body := "", "", ""
	if info, _ := page.Info(); info != nil {
		finalURL, pageTitle = info.URL, info.Title
	}
	if res, e := page.Eval(`() => (document.body && document.body.innerText || '').slice(0,400)`); e == nil && res != nil {
		body = res.Value.Str()
	}
	selp := "(未指定)"
	if sel != "" {
		if res, e := page.Eval(`(s)=>{try{const el=document.querySelector(s);return el?('存在 vis='+(el.offsetParent!==null)):'不存在';}catch(e){return 'err';}}`, sel); e == nil && res != nil {
			selp = res.Value.Str()
		}
	}
	shot := filepath.Join(os.TempDir(), fmt.Sprintf("probemgr_acct%d.png", accountID))
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shot, data, 0o644)
	}
	fmt.Printf("探针[系统同款 browser.Manager 指纹][account=%d]\n  导航+WaitLoad 耗时=%s  load超时=%v\n  最终=%s  标题=%q\n  选择器 %q → %s\n  cookies=%d条\n  正文片段=%q\n  截图=%s\n",
		accountID, navDur.Round(time.Millisecond), loadErr != nil, finalURL, pageTitle, sel, selp, len(cb.Cookies), strings.TrimSpace(body), shot)

	// 跑系统 maybeNewArticle 同款完整流程(指纹浏览器):建文集 → 新建文章,逐步看标题框。
	clk := func(want string) bool {
		r, _ := page.Eval(`(want)=>{document.querySelectorAll('[data-geo-na]').forEach(e=>e.removeAttribute('data-geo-na'));const norm=s=>(s||'').replace(/\s+/g,'');const t=[...document.querySelectorAll('div,a,button,span')].find(e=>e.offsetParent!==null&&norm(e.textContent)===want&&(e.onclick||getComputedStyle(e).cursor==='pointer'));if(!t)return false;t.setAttribute('data-geo-na','1');return true;}`, want)
		if r == nil || !r.Value.Bool() {
			fmt.Printf("  ⚠️ 没找到可点「%s」\n", want)
			return false
		}
		if el, e := page.Timeout(3 * time.Second).Element(`[data-geo-na="1"]`); e == nil {
			_ = rod.Try(func() { el.MustClick() })
			return true
		}
		return false
	}
	titlePresent := func() string {
		if res, e := page.Eval(`(s)=>{try{const el=document.querySelector(s);return el?'存在':'不存在';}catch(e){return 'err';}}`, sel); e == nil && res != nil {
			return res.Value.Str()
		}
		return "?"
	}
	clk("新建文章")
	time.Sleep(2 * time.Second)
	fmt.Printf("  点新建文章后:标题框→%s\n", titlePresent())
	if titlePresent() != "存在" {
		clk("新建文集")
		time.Sleep(1 * time.Second)
		if in, e := page.Timeout(4 * time.Second).Element(`input[name="name"]`); e == nil {
			_ = in.Input("指纹测试集")
			time.Sleep(400 * time.Millisecond)
		} else {
			fmt.Println("  ⚠️ 指纹浏览器下没出现文集名输入框")
		}
		clk("提交")
		time.Sleep(3 * time.Second)
		clk("新建文章")
		time.Sleep(2 * time.Second)
		nu := ""
		if info, _ := page.Info(); info != nil {
			nu = info.URL
		}
		fmt.Printf("  ⭐建文集+新建文章后:url=%s 标题框→%s\n", nu, titlePresent())
	}
}

// probe 诊断:用某账号 cookie 打开某 URL,等一会儿,报告最终 URL/页面标题/目标选择器是否存在/
// 正文片段,并截图。用于区分「编辑器没加载(账号/登录态)」vs「加载了但发布逻辑出错」。
func probe(db *gorm.DB, cph *crypto.Cipher, accountID int64, url, sel, dumpText, clickText, dumpSel, clickSel, mkNotebook string, headless bool) {
	cb, _ := loadCredentialBundle(db, cph, accountID)
	bin := findChrome()
	l := launcher.New().Bin(bin).Headless(headless).NoSandbox(true)
	ctrl, err := l.Launch()
	if err != nil {
		panic(err)
	}
	defer l.Cleanup()
	br := rod.New().ControlURL(ctrl)
	if err := br.Connect(); err != nil {
		panic(err)
	}
	defer br.MustClose()

	page, _ := br.Page(proto.TargetCreateTarget{URL: "about:blank"})
	_ = browserkit.ApplyCookies(page, cb)
	pg := page.Timeout(45 * time.Second)
	_ = pg.Navigate(url)
	_ = rod.Try(func() { pg.MustWaitLoad() })
	time.Sleep(6 * time.Second) // 给 SPA 编辑器充分加载/重定向时间

	finalURL, pageTitle, body := "", "", ""
	if info, _ := page.Info(); info != nil {
		finalURL, pageTitle = info.URL, info.Title
	}
	if res, e := page.Eval(`() => (document.body && document.body.innerText || '').slice(0,800)`); e == nil && res != nil {
		body = res.Value.Str()
	}
	chk := func() string {
		if sel == "" {
			return "(未指定)"
		}
		js := `(s) => { try { const el=document.querySelector(s); return el ? ('存在 visible='+(el.offsetParent!==null)) : '不存在'; } catch(e){ return 'err:'+e.message; } }`
		if res, e := page.Eval(js, sel); e == nil && res != nil {
			return res.Value.Str()
		}
		return "(读失败)"
	}
	fmt.Printf("探针[account=%d]\n  打开 = %s\n  最终 = %s\n  标题 = %q\n  选择器 %q → %s\n  cookies=%d条\n  正文片段 = %q\n",
		accountID, url, finalURL, pageTitle, sel, chk(), len(cb.Cookies), strings.TrimSpace(body))

	// dump:把文本含 dumpText 的元素结构(标签/类/href/可见/尺寸/子节点数/是否最内层)打出来,看真正的可点入口。
	if dumpText != "" {
		if res, e := page.Eval(`(t) => {
			const out=[];
			document.querySelectorAll('*').forEach(e => {
				const tx=(e.textContent||'').trim();
				if (!tx.includes(t)) return;
				const r=e.getBoundingClientRect();
				const leaf=![...e.querySelectorAll('*')].some(c=>(c.textContent||'').trim().includes(t)); // 没有同样含该串的后代=最内层
				out.push({tag:e.tagName, cls:String(e.className).slice(0,50), id:e.id, href:e.getAttribute&&e.getAttribute('href'),
					text:tx.slice(0,18), leaf, vis:e.offsetParent!==null, w:Math.round(r.width), h:Math.round(r.height), kids:e.childElementCount});
			});
			return JSON.stringify(out.slice(0,20));
		}`, dumpText); e == nil && res != nil {
			fmt.Printf("  ⟪dump「%s」⟫ %s\n", dumpText, res.Value.Str())
		}
	}

	// click:真实点击文本前缀命中 clickText 的最内层元素,等几秒,再看 sel 是否出现(测「新建文章」能否开编辑器)。
	if clickText != "" {
		clicked, _ := page.Eval(`(t) => {
			const all=[...document.querySelectorAll('button,[role=button],a,span,div')];
			const m=all.filter(b=>b.offsetParent!==null && (b.textContent||'').trim().startsWith(t) && (b.textContent||'').trim().length<=12);
			const leaf=m.find(b=>!m.some(o=>o!==b && b.contains(o)))||m[0];
			if(!leaf) return '';
			leaf.setAttribute('data-geo-probe','1');
			return leaf.tagName+'.'+String(leaf.className).slice(0,30);
		}`, clickText)
		hit := ""
		if clicked != nil {
			hit = clicked.Value.Str()
		}
		fmt.Printf("  点击目标「%s」= %q\n", clickText, hit)
		if hit != "" {
			if el, e := page.Element(`[data-geo-probe="1"]`); e == nil {
				_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
				time.Sleep(4 * time.Second)
				nu := ""
				if info, _ := page.Info(); info != nil {
					nu = info.URL
				}
				fmt.Printf("  点击后:url=%s  选择器 %q → %s\n", nu, sel, chk())
			}
		}
	}

	// dump-sel:把某 CSS 选择器的整棵子树(每个元素 tag/类/文本/可见/可点线索)打出来。
	if dumpSel != "" {
		if res, e := page.Eval(`(s) => {
			const root=document.querySelector(s); if(!root) return 'no root';
			const out=[]; const walk=(el,d)=>{ const r=el.getBoundingClientRect();
				out.push({d, tag:el.tagName, cls:String(el.className).slice(0,40), txt:(el.textContent||'').trim().slice(0,14),
					w:Math.round(r.width), h:Math.round(r.height), vis:el.offsetParent!==null,
					cursor:getComputedStyle(el).cursor, onclick:!!el.onclick, role:el.getAttribute('role')});
				if(d<4) [...el.children].forEach(c=>walk(c,d+1)); };
			walk(root,0); return JSON.stringify(out.slice(0,30));
		}`, dumpSel); e == nil && res != nil {
			fmt.Printf("  ⟪dump-sel「%s」⟫ %s\n", dumpSel, res.Value.Str())
		}
	}

	// click-sel:真实点击某 CSS 选择器元素,再看 sel 是否出现。
	if clickSel != "" {
		if el, e := page.Timeout(5 * time.Second).Element(clickSel); e == nil {
			_ = rod.Try(func() { el.Timeout(4 * time.Second).ScrollIntoView() })
			_ = rod.Try(func() { el.Timeout(4 * time.Second).MustClick() })
			time.Sleep(4 * time.Second)
			nu := ""
			if info, _ := page.Info(); info != nil {
				nu = info.URL
			}
			fmt.Printf("  点击 sel「%s」后:url=%s  选择器 %q → %s\n", clickSel, nu, sel, chk())
			if res, e := page.Eval(`() => { const o=[]; document.querySelectorAll('input,textarea,[contenteditable=true]').forEach(e=>{ const r=e.getBoundingClientRect(); o.push({tag:e.tagName, type:e.type||'', ph:e.placeholder||'', name:e.name||'', cls:String(e.className).slice(0,24), vis:e.offsetParent!==null, w:Math.round(r.width)}); }); return JSON.stringify(o.slice(0,15)); }`); e == nil && res != nil {
				fmt.Printf("  点击后所有输入框: %s\n", res.Value.Str())
			}
		} else {
			fmt.Printf("  点击 sel「%s」:元素未找到\n", clickSel)
		}
	}

	// mknotebook(简书):复刻新 publisher 流程——点「新建文集」展开表单→填名→点「提交」(去空格)
	// →再点「新建文章」→看标题框是否出现。
	if mkNotebook != "" {
		clk := func(want string) bool {
			r, _ := page.Eval(`(want)=>{document.querySelectorAll('[data-geo-mk]').forEach(e=>e.removeAttribute('data-geo-mk'));const norm=s=>(s||'').replace(/\s+/g,'');const t=[...document.querySelectorAll('div,a,button,span')].find(e=>e.offsetParent!==null&&norm(e.textContent)===want&&(e.onclick||getComputedStyle(e).cursor==='pointer'));if(!t)return false;t.setAttribute('data-geo-mk','1');return true;}`, want)
			if r == nil || !r.Value.Bool() {
				fmt.Printf("  ⚠️ 没找到可点「%s」\n", want)
				return false
			}
			if el, e := page.Timeout(4 * time.Second).Element(`[data-geo-mk="1"]`); e == nil {
				_ = rod.Try(func() { el.MustClick() })
				return true
			}
			return false
		}
		clk("新建文集")
		time.Sleep(1 * time.Second)
		if in, e := page.Timeout(5 * time.Second).Element(`input[name="name"]`); e == nil {
			_ = in.Input(mkNotebook)
			time.Sleep(500 * time.Millisecond)
		} else {
			fmt.Println("  ⚠️ 没出现文集名输入框")
		}
		clk("提交")
		time.Sleep(3 * time.Second)
		fmt.Printf("  建文集后:标题框 %q → %s\n", sel, chk())
		clk("新建文章")
		time.Sleep(2 * time.Second)
		nu := ""
		if info, _ := page.Info(); info != nil {
			nu = info.URL
		}
		fmt.Printf("  再点新建文章后:url=%s  标题框 → %s\n", nu, chk())
		if res, e := page.Eval(`() => { const o=[]; document.querySelectorAll('input,textarea,[contenteditable=true]').forEach(e=>{const r=e.getBoundingClientRect(); o.push({tag:e.tagName, ph:e.placeholder||'', name:e.name||'', vis:e.offsetParent!==null, w:Math.round(r.width)});}); return JSON.stringify(o.slice(0,12)); }`); e == nil && res != nil {
			fmt.Printf("  最终所有输入框: %s\n", res.Value.Str())
		}
	}

	shot := filepath.Join(os.TempDir(), fmt.Sprintf("probe_acct%d.png", accountID))
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shot, data, 0o644)
	}
	fmt.Printf("  截图 = %s\n", shot)
}

func loadCredentialBundle(db *gorm.DB, cipher *crypto.Cipher, accountID int64) (platform.CookieBundle, error) {
	var account platformaccount.Account
	if err := db.First(&account, accountID).Error; err != nil {
		return platform.CookieBundle{}, err
	}
	bundle, err := platformaccount.NewService(db, cipher).DecodeCredentialBundle(&account)
	if err != nil {
		return platform.CookieBundle{}, err
	}
	return *bundle, nil
}

// distinctiveTokens 从文章标题取几个高区分度词块(去标点,长度≥4),用于在目标页判定"是这篇文章"。
func distinctiveTokens(title string) []string {
	seps := func(r rune) bool {
		return strings.ContainsRune("：:，,。.！!？?、；;（）()【】[]「」\"' 　\t\n", r)
	}
	parts := strings.FieldsFunc(title, seps)
	var out []string
	for _, p := range parts {
		if len([]rune(p)) >= 4 {
			out = append(out, p)
		}
	}
	return out
}

func matchedTokens(hay string, tokens []string) []string {
	var hit []string
	for _, t := range tokens {
		if strings.Contains(hay, t) {
			hit = append(hit, t)
		}
	}
	return hit
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func findChrome() string {
	for _, c := range []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	if p, ok := launcher.LookPath(); ok {
		return p
	}
	return ""
}
