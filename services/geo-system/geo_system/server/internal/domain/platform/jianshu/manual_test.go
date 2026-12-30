package jianshu

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// TestJianshuOpenURL 用 cookie + 有头浏览器打开指定 URL,停一会儿供肉眼查看(看文章/审核状态)。
//
//	$env:JIANSHU_OPEN_URL="https://www.jianshu.com/p/a1b2c3d4e5f6"
//	$env:JIANSHU_COOKIE="...\jianshu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestJianshuOpenURL ./internal/domain/platform/jianshu/ -timeout 180s
func TestJianshuOpenURL(t *testing.T) {
	target := strings.TrimSpace(os.Getenv("JIANSHU_OPEN_URL"))
	if target == "" {
		t.Skip("未设 JIANSHU_OPEN_URL")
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

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Logf("注入 cookie(继续): %v", err)
	}
	if err := page.Navigate(target); err != nil {
		t.Fatalf("打开 %s 失败: %v", target, err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })

	// 停留时长可配(JIANSHU_OPEN_SECS,默认 90;绑定手机/微信等耗时操作可设大些,如 240)。
	secs := 90
	if v := strings.TrimSpace(os.Getenv("JIANSHU_OPEN_SECS")); v != "" {
		if n, e := strconv.Atoi(v); e == nil && n > 0 {
			secs = n
		}
	}
	t.Logf(">>> 已用你的 cookie 打开:%s —— 窗口停约 %d 秒供你操作(如绑定手机+微信)", target, secs)
	for i := 0; i < secs/15; i++ {
		time.Sleep(15 * time.Second)
		title, url := "", ""
		if info, _ := page.Info(); info != nil {
			title, url = info.Title, info.URL
		}
		t.Logf("观察#%d title=%q url=%s", i, title, url)
	}
	if data, e := page.Screenshot(true, nil); e == nil {
		shotPath := filepath.Join(os.TempDir(), "jianshu_article_view.png")
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("文章页截图: %s", shotPath)
	}
}

// TestJianshuOpenForManual 开有头浏览器、注入 cookie、打开 Kalamu 编辑器,挂探针,等你**手动**
// 敲一段 markdown(如 `## 标题`、`**加粗**`)并粘贴一张图,实时记录:
//   - 输入事件序列(beforeinput/input 的 inputType,看 Kalamu 靠哪种事件做现场渲染)
//   - 粘贴图后新 <img> 的真实 CDN host(校准 uploadInlineImage 的 jianshu.io 判定)
//
// 用来一举看清简书 Kalamu 的正文渲染与图床上传机制,决定 type vs htmlpaste。
//
//	$env:JIANSHU_MANUAL="1"; $env:JIANSHU_COOKIE="...\jianshu-cookie.json"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestJianshuOpenForManual ./internal/domain/platform/jianshu/ -timeout 250s
func TestJianshuOpenForManual(t *testing.T) {
	if os.Getenv("JIANSHU_MANUAL") != "1" {
		t.Skip("未设 JIANSHU_MANUAL=1,跳过")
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

	ctx, cancel := context.WithTimeout(context.Background(), 240*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 有头
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(defaultEditorURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	(&Publisher{}).clickByTexts(page, 4*time.Second, "新建文章")
	if _, err := browserkit.WaitVisibleBy(page, "css", editorSel, "", 25*time.Second); err != nil {
		t.Logf("Kalamu 编辑器未出现(继续挂探针): %v", err)
	}

	// 探针:记录 Kalamu 上的输入事件序列 + 新 img 的 CDN host。
	_, _ = page.Eval(`(sel) => {
		window.__geoLog = [];
		const ed = document.querySelector(sel);
		if (ed) {
			ed.addEventListener('beforeinput', e => { window.__geoLog.push('beforeinput '+e.inputType+' '+JSON.stringify((e.data||'').slice(0,8))); });
			ed.addEventListener('input', e => { window.__geoLog.push('input '+e.inputType+' '+JSON.stringify((e.data||'').slice(0,8))); });
		}
		const mo = new MutationObserver(ms => ms.forEach(m => m.addedNodes && m.addedNodes.forEach(n => {
			if (n.nodeType !== 1) return;
			if (n.tagName === 'IMG') window.__geoLog.push('NEW-IMG '+((n.getAttribute('src')||n.src||'').slice(0,80)));
			if (n.querySelectorAll) n.querySelectorAll('img').forEach(im => window.__geoLog.push('NEW-NESTED-IMG '+((im.getAttribute('src')||im.src||'').slice(0,80))));
			if (n.tagName === 'INPUT' && n.type === 'file') window.__geoLog.push('NEW-FILE-INPUT accept='+(n.accept||'(any)'));
		})));
		mo.observe(document.body, {childList:true, subtree:true});
		return 'observer-on';
	}`, editorSel)

	t.Log("======================================================================")
	t.Log(">>> 浏览器已打开并停在简书 Kalamu 编辑器。")
	t.Log(">>> 请现在用键盘敲:`## 二级标题`(回车)、`**加粗**`(回车),再粘贴一张图进正文。")
	t.Log(">>> 我在实时观察 beforeinput/input 事件序列与新图 CDN host,约 2 分钟。")
	t.Log("======================================================================")

	seen := map[string]bool{}
	for i := range 8 {
		time.Sleep(15 * time.Second)
		if res, e := page.Eval(`() => JSON.stringify(window.__geoLog||[])`); e == nil && res != nil {
			s := res.Value.Str()
			if s != "" && s != "[]" && !seen[s] {
				seen[s] = true
				t.Logf("观察#%d 累计日志: %s", i, s)
			}
		}
		// 实时核验当前 Kalamu 正文结构。
		if res, e := page.Eval(`(sel) => { const b=document.querySelector(sel); if(!b) return '(no editor)'; const t=b.innerText||''; return JSON.stringify({h1h2h3:b.querySelectorAll('h1,h2,h3').length, strong:b.querySelectorAll('strong,b').length, img:b.querySelectorAll('img').length, rawHashes:(t.match(/##/g)||[]).length, rawStars:(t.match(/\*\*/g)||[]).length}); }`, editorSel); e == nil && res != nil {
			t.Logf("观察#%d Kalamu结构: %s", i, res.Value.Str())
		}
	}

	if data, e := page.Screenshot(true, nil); e == nil {
		shotPath := filepath.Join(os.TempDir(), "jianshu_manual.png")
		_ = os.WriteFile(shotPath, data, 0o644)
		t.Logf("最终截图: %s", shotPath)
	}
}
