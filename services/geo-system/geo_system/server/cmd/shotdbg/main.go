// shotdbg 是 AI 测评「回复截图」的有头(可见)交互式调试服务(不依赖 DB/不起主 server)。
//
// 它用生产同款 go-rod 引擎开一个【可见 chromium 窗口】(用户可手动操作),并在本地起一个
// HTTP 控制端点。典型用法:
//
//	go run ./cmd/shotdbg -platform qianwen
//	# 1) 在弹出的 chromium 窗口里【手动登录】+ 发一条消息,等 AI 回复出现
//	# 2) 让 agent 调:
//	#    curl localhost:9223/info        → 看回复 DOM 结构/虚拟列表/滚动容器(定位坏因)
//	#    curl localhost:9223/capture     → 跑【与生产完全一致】的 prober 截图,落 dbg-shots/capture-N.png
//	#    curl localhost:9223/fullpage    → 对比:rod 原生整页截图
//	#    curl 'localhost:9223/eval?js=...'→ 跑任意 JS 实验抓图配方(改 Go 前先验证)
//	# 3) 改 seed.go/rule_prober.go 截图逻辑后,重启本服务(profile 持久化,无需重新登录),再 /capture 验证
//
// profile 目录持久化登录态,改代码重启后用户不必重新登录。
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

var (
	page   *rod.Page
	pb     *prober.RuleProber
	curR   *rule.Rule
	outDir = "dbg-shots"
	shotN  int
	mu     sync.Mutex
)

func main() {
	platform := flag.String("platform", "", "doubao/deepseek/qianwen/tencent_yuanbao")
	chromium := flag.String("chromium", `C:\Program Files\Google\Chrome\Application\chrome.exe`, "chromium 可执行路径")
	port := flag.Int("port", 9223, "本地 HTTP 控制端口")
	startURL := flag.String("url", "", "起始 URL(空=规则 HomeURL)")
	profile := flag.String("profile", "shotdbg-profile", "持久化 chromium 用户目录(登录态跨重启保留)")
	flag.Parse()

	for i, br := range rule.BuiltinRules() {
		if br.PlatformCode == *platform {
			rr := rule.BuiltinRules()[i]
			curR = &rr
			break
		}
	}
	if curR == nil {
		fmt.Fprintf(os.Stderr, "未知平台 %q(doubao/deepseek/qianwen/tencent_yuanbao)\n", *platform)
		os.Exit(1)
	}
	_ = os.MkdirAll(outDir, 0o755)

	mgr := browser.New(browser.Options{Headless: false, ChromiumPath: *chromium, UserDataDir: *profile})
	defer mgr.Close()
	if !mgr.Available() {
		fmt.Fprintln(os.Stderr, "chromium 不可用:用 -chromium 指定路径")
		os.Exit(1)
	}
	pg, err := mgr.NewPage()
	if err != nil {
		fmt.Fprintf(os.Stderr, "开页失败: %v\n", err)
		os.Exit(1)
	}
	page = pg
	_ = prober.InjectStealth(page)        // 与生产一致(强制 visibilityState=visible 等)
	prober.EnableFocusEmulation(page)     // 与生产一致:hasFocus()=true,分享复制链接/剪贴板才能用
	prober.ApplyChineseDesktopUA(page)    // 与生产一致:中文 Windows 桌面 UA(Navigate 前),防重定向英文版
	url := *startURL
	if url == "" {
		url = curR.HomeURL
	}
	_ = page.Navigate(url)
	_ = page.WaitLoad()
	pb = prober.NewRuleProber(curR)

	http.HandleFunc("/capture", hCapture)
	http.HandleFunc("/fullpage", hFullpage)
	http.HandleFunc("/clip", hClip)
	http.HandleFunc("/eval", hEval)
	http.HandleFunc("/info", hInfo)
	http.HandleFunc("/url", hURL)
	http.HandleFunc("/goto", hGoto)
	http.HandleFunc("/prep", hPrep)   // 跑 PrepareSteps(含"新建对话")验证会话隔离
	http.HandleFunc("/send", hSend)   // 输入+发送一个问题(走生产同款发送兜底)
	http.HandleFunc("/share", hShare) // 跑生产 createShareLink 抓分享链接
	http.HandleFunc("/hover", hHover) // 真实鼠标 hover 末位匹配元素(调试 hover 工具栏)

	addr := "127.0.0.1:" + strconv.Itoa(*port)
	fmt.Printf("[shotdbg] 平台=%s 起始=%s\n", *platform, url)
	fmt.Printf("[shotdbg] 控制端点 http://%s\n", addr)
	fmt.Println("[shotdbg]   截图调试: /info /capture /fullpage /clip?sel= /eval?js= /goto?url= /url")
	fmt.Println("[shotdbg]   测评调试: /prep(新建对话+开关) /send?q=问题 /share(取分享链接)")
	fmt.Println("[shotdbg] 用法:手动登录后,curl /prep → /send?q=... → 等回复渲染完 → /share")
	if err := http.ListenAndServe(addr, nil); err != nil {
		fmt.Fprintf(os.Stderr, "http 退出: %v\n", err)
	}
}

// hCapture 跑与生产完全一致的 prober 截图链路,落盘 dbg-shots/capture-N.png。
func hCapture(w http.ResponseWriter, _ *http.Request) {
	mu.Lock()
	shotN++
	n := shotN
	mu.Unlock()
	shot, err := pb.CaptureForDebug(page)
	if err != nil {
		http.Error(w, "capture: "+err.Error(), 500)
		return
	}
	p := filepath.Join(outDir, fmt.Sprintf("capture-%d.png", n))
	if err := os.WriteFile(p, shot, 0o644); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	abs, _ := filepath.Abs(p)
	fmt.Fprintf(w, "ok %s (%d bytes)\n", abs, len(shot))
}

// hFullpage rod 原生整页截图(对照基线)。
func hFullpage(w http.ResponseWriter, _ *http.Request) {
	mu.Lock()
	shotN++
	n := shotN
	mu.Unlock()
	shot, err := prober.ScreenshotFullPage(page)
	if err != nil {
		http.Error(w, "fullpage: "+err.Error(), 500)
		return
	}
	p := filepath.Join(outDir, fmt.Sprintf("fullpage-%d.png", n))
	_ = os.WriteFile(p, shot, 0o644)
	abs, _ := filepath.Abs(p)
	fmt.Fprintf(w, "ok %s (%d bytes)\n", abs, len(shot))
}

// hClip 元素级截图:只截 sel 命中的元素(全长,天然排除左侧 sidebar 等同级元素)。
//
//	vh=<px>  先把 CDP viewport 撑高到该值(h-full 的内层滚动容器会自然长到容纳全文),截后还原。
//	         这是核心配方:不动 height(动 height 会把 flex h-full 容器压成 0)。
//	ovf=1    额外只放开 sel 及祖先的 overflow(visible)+ max-height(none),不动 height。
func hClip(w http.ResponseWriter, r *http.Request) {
	sel := r.URL.Query().Get("sel")
	if sel == "" {
		http.Error(w, "缺 sel 参数", 400)
		return
	}
	restored := false
	if vhStr := r.URL.Query().Get("vh"); vhStr != "" {
		if vh, _ := strconv.Atoi(vhStr); vh > 200 {
			_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: 1280, Height: vh, DeviceScaleFactor: 1})
			restored = true
			time.Sleep(700 * time.Millisecond) // 等重排 + 懒加载
		}
	}
	if restored {
		defer func() {
			_ = page.SetViewport(&proto.EmulationSetDeviceMetricsOverride{Width: 1280, Height: 800, DeviceScaleFactor: 1})
		}()
	}
	if r.URL.Query().Get("ovf") == "1" {
		js := `() => { const c=document.querySelector(` + strconv.Quote(sel) + `); if(!c) return "no-el"; let el=c; while(el && el!==document.body){el.style.overflow="visible";el.style.maxHeight="none";el=el.parentElement;} return String(c.scrollHeight); }`
		if _, err := page.Eval(js); err != nil {
			http.Error(w, "ovf: "+err.Error(), 500)
			return
		}
		time.Sleep(400 * time.Millisecond)
	}
	mu.Lock()
	shotN++
	n := shotN
	mu.Unlock()
	shot, err := prober.ScreenshotElement(page, sel)
	if err != nil {
		http.Error(w, "clip: "+err.Error(), 500)
		return
	}
	p := filepath.Join(outDir, fmt.Sprintf("clip-%d.png", n))
	if err := os.WriteFile(p, shot, 0o644); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	abs, _ := filepath.Abs(p)
	fmt.Fprintf(w, "ok %s (%d bytes)\n", abs, len(shot))
}

// hEval 跑任意 JS(实验抓图配方,改 Go 前先验证)。js 经 query 传入,可为表达式或 () => {...}。
func hEval(w http.ResponseWriter, r *http.Request) {
	js := r.URL.Query().Get("js")
	if js == "" {
		http.Error(w, "缺 js 参数", 400)
		return
	}
	res, err := page.Eval(js)
	if err != nil {
		http.Error(w, "eval: "+err.Error(), 500)
		return
	}
	fmt.Fprintln(w, res.Value.JSON("", "  "))
}

// hInfo 报告回复 DOM 结构:各 ResponseSelector 命中数/最后一条 rect+文本长度、可滚动容器。
func hInfo(w http.ResponseWriter, _ *http.Request) {
	sels := rule.UnmarshalStringArray(curR.ResponseSelectors)
	selsJSON := "["
	for i, s := range sels {
		if i > 0 {
			selsJSON += ","
		}
		selsJSON += strconv.Quote(s)
	}
	selsJSON += "]"
	js := `() => {
		const sels = ` + selsJSON + `;
		const out = {url: location.href, scrollH: document.documentElement.scrollHeight, innerH: window.innerHeight, innerW: window.innerWidth, sels: []};
		for (const s of sels) {
			let els; try { els = document.querySelectorAll(s); } catch(e){ out.sels.push({sel:s, err:String(e)}); continue; }
			const last = els[els.length-1];
			const rect = last ? last.getBoundingClientRect() : null;
			out.sels.push({sel:s, count: els.length, lastTextLen: last ? (last.innerText||'').length : 0,
				rect: rect ? {top:Math.round(rect.top), bottom:Math.round(rect.bottom), height:Math.round(rect.height), width:Math.round(rect.width)} : null});
		}
		out.scrollers = [...document.querySelectorAll('*')].filter(e=>{const st=getComputedStyle(e); return /(auto|scroll)/.test(st.overflowY) && e.scrollHeight > e.clientHeight + 50;})
			.slice(0,10).map(e=>({tag:e.tagName, cls:(e.className||'').toString().slice(0,100), scrollH:e.scrollHeight, clientH:e.clientHeight}));
		return JSON.stringify(out);
	}`
	res, err := page.Eval(js)
	if err != nil {
		http.Error(w, "info: "+err.Error(), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	fmt.Fprintln(w, res.Value.Str())
}

func hURL(w http.ResponseWriter, _ *http.Request) {
	// 用 panic-safe 的 CurrentURL(CDP RuntimeEvaluate,失败返回空)——MustInfo 在页面崩溃时
	// 会 panic 拖垮整个调试进程。
	fmt.Fprintln(w, prober.CurrentURL(page))
}

func hGoto(w http.ResponseWriter, r *http.Request) {
	u := r.URL.Query().Get("url")
	if u == "" {
		http.Error(w, "缺 url 参数", 400)
		return
	}
	if err := page.Navigate(u); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	_ = page.WaitLoad()
	time.Sleep(800 * time.Millisecond)
	fmt.Fprintf(w, "ok navigated %s\n", u)
}

// hPrep 跑当前规则的 PrepareSteps(含前置"新建对话")——验证发问前是否成功开了全新会话。
// 调完看 chromium 窗口:对话区应清空、URL 应回到不带 conversationId 的主页。
func hPrep(w http.ResponseWriter, _ *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	n, err := pb.RunPrepareStepsForDebug(ctx, page)
	if err != nil {
		http.Error(w, "prep: "+err.Error(), 500)
		return
	}
	fmt.Fprintf(w, "ok 跑完 %d 个 prepare 步骤(含新建对话);看 chromium 窗口是否切到全新空会话\n", n)
}

// hSend 输入并发送一个问题(走生产同款 trySendWithFallback)。免手动打字,验证发送链路。
// q 留空用默认问题。发完等 AI 回复在窗口里渲染完,再调 /share。
func hSend(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if q == "" {
		q = "你好,请简单介绍一下你自己"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	note, err := pb.DebugSend(ctx, page, q)
	if err != nil {
		http.Error(w, "send: "+err.Error(), 500)
		return
	}
	fmt.Fprintf(w, "ok 已发送 q=%q\n  send_note=%s\n  等回复渲染完后调 /share 取分享链接\n", q, note)
}

// hHover 真实 CDP 鼠标 hover sel 的【末位】匹配元素(最新一条回复),触发"hover 才挂载"的
// 工具栏(豆包分享图标)。调完用 /eval 看工具栏/分享图标是否出现。
func hHover(w http.ResponseWriter, r *http.Request) {
	sel := r.URL.Query().Get("sel")
	if sel == "" {
		sel = `[data-target-id="message-box-target-id"]`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// 走生产同款 RunPrepareStep("hover") —— 跟 ShareConfig 里的 hover 步骤 100% 一致。
	if err := prober.RunPrepareStep(ctx, page, rule.PrepareStep{Action: "hover", Selector: sel}); err != nil {
		http.Error(w, "hover: "+err.Error(), 500)
		return
	}
	fmt.Fprintf(w, "ok hovered(生产同款) sel=%s\n", sel)
}

// hShare 跑【与生产完全一致】的 createShareLink 抓分享链接。需先有一条已答复的对话。
// 抓不到时返回提示,可配合 /eval 调试分享点击序列(看 chromium 弹窗卡在哪步)。
func hShare(w http.ResponseWriter, _ *http.Request) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	link, err := pb.ShareForDebug(ctx, page)
	if err != nil {
		http.Error(w, "share: "+err.Error(), 500)
		return
	}
	if link == "" {
		fmt.Fprintln(w, "（未抓到分享链接:看 chromium 分享弹窗卡在哪一步,用 /eval 调点击序列/取链接配方）")
		return
	}
	fmt.Fprintf(w, "ok share_url=%s\n", link)
}
