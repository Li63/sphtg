package toutiao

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

// TestToutiaoQuickPublish 含图真发探针(细粒度):封面前置(setupCover)→ 正文含 3 内联图(fillBody)→
// 发布(clickPublishAndExtract),验证「封面必须在 fillBody 灌图前设好,避开头条对图文文章自动生成的
// 3 张重复封面(multi-imgs、'请勿选择重复的封面')」这条命门。用已存 cookie 直连,会真发到头条号。
//
// 与 TestToutiaoVerifyFix(走完整 Run)互补:这里分步调用便于定位是封面/正文/发布哪一步出问题。
//
//	$env:TOUTIAO_QUICKPUB="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestToutiaoQuickPublish ./internal/domain/platform/toutiao/ -timeout 250s
func TestToutiaoQuickPublish(t *testing.T) {
	if os.Getenv("TOUTIAO_QUICKPUB") != "1" {
		t.Skip("未设 TOUTIAO_QUICKPUB=1,跳过")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("无浏览器")
	}
	cookiePath := filepath.Join(os.TempDir(), "toutiao-cookie.json")
	if env := strings.TrimSpace(os.Getenv("TOUTIAO_COOKIE")); env != "" {
		cookiePath = env
	}
	if _, err := os.Stat(cookiePath); err != nil {
		t.Skipf("需 cookie: %s", cookiePath)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 230*time.Second)
	defer cancel()
	cover, inline := smokeDownloadImages(t, ctx)
	if cover == "" {
		t.Skip("封面图没下下来")
	}

	_, page, cleanup := launchSmokeBrowser(t, bin, false)
	defer cleanup()
	page = page.Context(ctx)
	ck := loadCookieEnv(t, cookiePath)
	if err := browserkit.ApplyCookies(page, ck); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(defaultEditorURL); err != nil {
		t.Fatalf("打开编辑器: %v", err)
	}
	_ = rod.Try(func() { page.Timeout(30 * time.Second).MustWaitLoad() })
	if _, err := browserkit.WaitVisibleBy(page, "css", ".ProseMirror", "", 30*time.Second); err != nil {
		t.Fatalf("ProseMirror 未出现: %v", err)
	}
	time.Sleep(3 * time.Second)

	pp := New(platform.Deps{})
	start := time.Now()
	el := func() string { return time.Since(start).Round(time.Second).String() }

	// 顺序复刻生产 Run:清旧草稿 → 标题 → **封面前置** → 正文含图 → 发布。
	pp.clearEditorDraft(page)
	_ = pp.fillTitle(page, realArticleTitle)
	if err := pp.setupCover(page, cover, nil); err != nil {
		t.Fatalf("setupCover(封面前置): %v", err)
	}
	if err := pp.fillBody(page, &platform.Article{Content: loadArticleMD(), InlineImages: inline}); err != nil {
		t.Fatalf("fillBody(含图): %v", err)
	}
	t.Logf("[%s] 标题+封面+正文(含图)就绪,开始发布", el())

	url, err := pp.clickPublishAndExtract(page, realArticleTitle, func(step, submitState string) error {
		t.Logf("[%s] 真发检查点: %s (%s)", el(), step, submitState)
		return nil
	})
	t.Logf("[%s] clickPublishAndExtract => url=%q err=%v", el(), url, err)
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(filepath.Join(os.TempDir(), "toutiao_quickpub.png"), data, 0o644)
	}
}
