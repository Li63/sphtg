package baijiahao

import (
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// TestBaijiahaoFillTitle_ClearsRestoredDraft 回归护栏(我方逻辑,非真站凭据):
// 复现 2026-06-20 生产 bug —— 百家号草稿恢复把上一篇标题带回标题框,旧版 fillTitle 用
// insertText「在光标处插入」把新标题追加到旧标题后,跨多篇雪崩成 356/64 超长标题。
//
// 本测试先往假编辑器标题框预置一段「已恢复的旧草稿标题」(且故意含多篇标题相连,贴近真站现象),
// 再调修复后的 fillTitle 填新标题,断言:① 结果**恰等于**新标题(被替换,不是被追加);
// ② 不含任何旧草稿片段。验证「清空再插入 + 校验」止血逻辑。
//
// 用真浏览器(headless),无浏览器则 Skip;不连真站,纯本地假编辑器 DOM 契约。
func TestBaijiahaoFillTitle_ClearsRestoredDraft(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过")
	}
	srv := startEditorServer(t)
	defer srv.Close()

	l := launcher.New().Bin(bin).Headless(true).NoSandbox(true)
	controlURL, err := l.Launch()
	if err != nil {
		t.Skipf("启动浏览器失败(环境不支持): %v", err)
	}
	defer l.Cleanup()
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		t.Skipf("连接浏览器失败: %v", err)
	}
	defer func() { _ = browser.Close() }()

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	if err := page.Navigate(srv.URL + "/editor"); err != nil {
		t.Fatalf("打开假编辑器失败: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(15 * time.Second).MustWaitLoad() })

	// 预置「草稿恢复」的旧标题(模拟真站累积:本篇标题 + 上几篇标题相连)。
	staleDraft := "在烟台中幸口腔做种植牙前要核对哪些关键点2026年6月烟台中幸口腔医院种植牙实战指南2026年6月烟台中幸口腔医院洗牙评估报告"
	if _, err := page.Eval(`(t) => {
		const el = document.querySelector('`+titleSel+`');
		el.focus();
		el.textContent = t;
		return el.textContent.length;
	}`, staleDraft); err != nil {
		t.Fatalf("预置旧草稿标题失败: %v", err)
	}

	newTitle := "在烟台中幸口腔做种植牙前,要核对哪些关键点?"
	p := New(platform.Deps{})
	if err := p.fillTitle(page, newTitle); err != nil {
		t.Fatalf("fillTitle 失败: %v", err)
	}

	got := strings.TrimSpace(p.titleText(page))
	if got != newTitle {
		t.Fatalf("标题未被替换为新标题:\n  期望=%q\n  实得=%q", newTitle, got)
	}
	// 双保险:旧草稿独有的片段绝不能残留。
	for _, frag := range []string{"实战指南", "洗牙评估报告", "种植牙实战"} {
		if strings.Contains(got, frag) {
			t.Fatalf("结果残留旧草稿片段 %q(发生了追加而非替换):%q", frag, got)
		}
	}
	t.Logf("✅ 草稿恢复场景下 fillTitle 正确替换:%q", got)
}

// TestTruncateBaijiahaoTitle 纯函数:防失控截断到 titleMaxRunes,正常标题不动。
func TestTruncateBaijiahaoTitle(t *testing.T) {
	short := "在烟台中幸口腔做种植牙前,要核对哪些关键点?"
	if got := truncateBaijiahaoTitle(short); got != short {
		t.Errorf("正常标题被改动:%q -> %q", short, got)
	}
	long := strings.Repeat("口", 200)
	got := truncateBaijiahaoTitle(long)
	if n := len([]rune(got)); n > titleMaxRunes {
		t.Errorf("超长标题未截断到 %d:实得 %d", titleMaxRunes, n)
	}
}
