// shotprobe 是 AI 测评「回复截图」的独立调试工具(不依赖 DB / 不起 server)。
//
// 用途:复现并定位「除 deepseek 外各平台回复截图有问题」的根因,改 seed.go 截图配置前后对比。
//
// 用法:
//
//	# 1) 在浏览器登录目标平台(如 qianwen),用 Cookie-Editor 扩展「Export → JSON」导出 cookies,存 qianwen.json
//	# 2) 跑:
//	go run ./cmd/shotprobe -platform qianwen -cookies qianwen.json -out qianwen.png
//	# 看 qianwen.png:是空白 / 只截外壳 / 截断首屏 / sidebar 没排除,对应不同根因。
//	# 加 -headful 可看到 chromium 实时操作;-q 改提问;-proxy 走代理。
//
// 平台 code:doubao / deepseek / qianwen / tencent_yuanbao(取自 metric/rule/seed.go 内置规则)。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/metric/rule"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

func main() {
	platformCode := flag.String("platform", "", "平台 code:doubao/deepseek/qianwen/tencent_yuanbao")
	cookiesPath := flag.String("cookies", "", "Cookie-Editor 导出的 JSON 文件路径(或 CookieBundle/snake_case 数组)")
	question := flag.String("q", "你好,请简单介绍一下你自己", "提问内容")
	outPath := flag.String("out", "shot.png", "截图输出路径")
	headful := flag.Bool("headful", false, "带界面运行(看 chromium 实时操作)")
	proxyURL := flag.String("proxy", "", "可选出口代理 URL(http://user:pass@host:port)")
	chromium := flag.String("chromium", "", "chromium 可执行路径(空=自动解析 env/PATH)")
	timeout := flag.Duration("timeout", 4*time.Minute, "整体超时")
	flag.Parse()

	if *platformCode == "" || *cookiesPath == "" {
		fmt.Fprintln(os.Stderr, "用法: shotprobe -platform <code> -cookies <file.json> [-out shot.png] [-q 问题] [-headful] [-proxy URL]")
		os.Exit(2)
	}

	// 1) 取内置规则
	var r *rule.Rule
	for i, br := range rule.BuiltinRules() {
		if br.PlatformCode == *platformCode {
			rr := rule.BuiltinRules()[i]
			r = &rr
			break
		}
	}
	if r == nil {
		fmt.Fprintf(os.Stderr, "未知平台 %q(内置:doubao/deepseek/qianwen/tencent_yuanbao)\n", *platformCode)
		os.Exit(1)
	}

	// 2) 解析 cookies
	raw, err := os.ReadFile(*cookiesPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读 cookies 文件失败: %v\n", err)
		os.Exit(1)
	}
	bundle, err := platform.ParseCookieInput(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析 cookies 失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("[shotprobe] 平台=%s cookies=%d 条 domain=%s\n", *platformCode, len(bundle.Cookies), bundle.Domain)

	// 3) 起 chromium(独立临时 UserDataDir,避免污染)
	tmpDir, _ := os.MkdirTemp("", "shotprobe-*")
	defer os.RemoveAll(tmpDir)
	mgr := browser.New(browser.Options{
		Headless:     !*headful,
		ChromiumPath: *chromium,
		UserDataDir:  tmpDir,
	})
	defer mgr.Close()
	if !mgr.Available() {
		fmt.Fprintln(os.Stderr, "chromium 不可用:请用 -chromium 指定路径,或确保 PATH 里有 chrome/chromium")
		os.Exit(1)
	}

	// 4) 跑 Ask(走真实截图链路),输出到绝对路径
	absOut, _ := filepath.Abs(*outPath)
	acct := &platform.Account{ID: -999, PlatformCode: *platformCode, Cookies: bundle}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	p := prober.NewRuleProber(r)
	start := time.Now()
	res, err := p.Ask(ctx, mgr, prober.AskInput{
		Question:       *question,
		Account:        acct,
		ProxyURL:       *proxyURL,
		ScreenshotPath: absOut,
		Debug:          true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "[shotprobe] Ask 失败(%.1fs): %v\n", time.Since(start).Seconds(), err)
		os.Exit(1)
	}

	// 5) 报告
	fmt.Printf("[shotprobe] 完成 %.1fs\n", time.Since(start).Seconds())
	fmt.Printf("  截图: %s\n", res.ScreenshotPath)
	if fi, e := os.Stat(absOut); e == nil {
		fmt.Printf("  大小: %d bytes\n", fi.Size())
	} else {
		fmt.Printf("  ⚠️ 截图文件不存在(截图阶段可能失败)\n")
	}
	fmt.Printf("  回复文本长度: %d\n", len(res.ResponseText))
	preview := res.ResponseText
	if len(preview) > 200 {
		preview = preview[:200] + "…"
	}
	fmt.Printf("  回复预览: %s\n", preview)
	fmt.Println("\n打开截图肉眼判断:空白=虚拟列表未展开/flatten 误伤;只到首屏=截断;含 sidebar=裁剪没排除。")
}
