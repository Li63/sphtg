package zhihu

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// TestZhihuManual 用真 cookie 开有头浏览器停在某 URL,供人工观察/操作(校准用)。
//
//	$env:ZHIHU_MANUAL="1"; $env:ZHIHU_COOKIE="...\zhihu-cookie.json"
//	# 可选:$env:ZHIHU_OPEN_URL="https://zhuanlan.zhihu.com/p/<id>"(默认开 /write)
//	# 可选:$env:ZHIHU_MANUAL_SECONDS="180"(停留秒数,默认 120)
//	go test -C E:\yxj_geo\geo_system\server -v -run TestZhihuManual ./internal/domain/platform/zhihu/ -timeout 600s
func TestZhihuManual(t *testing.T) {
	if os.Getenv("ZHIHU_MANUAL") != "1" {
		t.Skip("未设 ZHIHU_MANUAL=1,跳过")
	}
	v := strings.TrimSpace(os.Getenv("ZHIHU_COOKIE"))
	if v == "" {
		t.Skip("需 ZHIHU_COOKIE")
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

	openURL := strings.TrimSpace(os.Getenv("ZHIHU_OPEN_URL"))
	if openURL == "" {
		openURL = defaultWriteURL
	}
	secs := 120
	if s := strings.TrimSpace(os.Getenv("ZHIHU_MANUAL_SECONDS")); s != "" {
		if n, e := time.ParseDuration(s + "s"); e == nil {
			secs = int(n.Seconds())
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs+60)*time.Second)
	defer cancel()
	_, page, cleanup := launchSmokeBrowser(t, bin, false) // 必须有头
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie: %v", err)
	}
	if err := page.Navigate(openURL); err != nil {
		t.Fatalf("打开 %s 失败: %v", openURL, err)
	}
	_ = rod.Try(func() { page.Timeout(25 * time.Second).MustWaitLoad() })
	t.Logf(">>> 已打开 %s,浏览器停留 %d 秒供人工观察/操作 ...", openURL, secs)
	time.Sleep(time.Duration(secs) * time.Second)
	if info, _ := page.Info(); info != nil {
		t.Logf("停留结束,当前 URL: %s", info.URL)
	}
}
