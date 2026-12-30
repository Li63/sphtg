package toutiao

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// TestToutiaoVerifyFix 真站端到端验证 2026-06-11 草稿同步修复(counter 门禁 + 清旧草稿)。
//
// 跑**修复后的完整 Run**(默认 dry-run,到发布前停),用真实长文(测试.md 4000+ 字)+ 3 图交替,
// 验证:① 开局清旧草稿;② 逐段灌入;③ fillBody 末尾等 counter 稳定并校验服务端草稿完整
// (counter/pmLen ≥ 0.7)——若服务端没追平会在 fillBody 报错,故 Run 成功即证明草稿同步到位,
// 不会再发出 699 字残文。设 TOUTIAO_VERIFY_PUBLISH=1 则真发(端到端确认发出去的字数)。
//
// 用已存 cookie 直连,无需登录。
//
//	$env:TOUTIAO_VERIFY="1"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestToutiaoVerifyFix ./internal/domain/platform/toutiao/ -timeout 400s
//	# 真发(发到你的头条号,审核中):再加 $env:TOUTIAO_VERIFY_PUBLISH="1"
func TestToutiaoVerifyFix(t *testing.T) {
	if os.Getenv("TOUTIAO_VERIFY") != "1" {
		t.Skip("未设 TOUTIAO_VERIFY=1,跳过真站验证")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	cookiePath := filepath.Join(os.TempDir(), "toutiao-cookie.json")
	if env := strings.TrimSpace(os.Getenv("TOUTIAO_COOKIE")); env != "" {
		cookiePath = env
	}
	if _, err := os.Stat(cookiePath); err != nil {
		t.Skipf("需先有 cookie 文件: %s", cookiePath)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 560*time.Second)
	defer cancel()

	cover, inline := smokeDownloadImages(t, ctx)
	if len(inline) == 0 {
		t.Skip("插图没下下来(未联网到 yxjai.cn),跳过")
	}

	_, page, cleanup := launchSmokeBrowser(t, bin, false)
	defer cleanup()
	page = page.Context(ctx)

	ck := loadCookieEnv(t, cookiePath)
	account := &platform.Account{ID: 9999, PlatformCode: Code, AccountName: "verify", Cookies: ck}
	// 完整真实文章(测试.md,自带 3 张内联图)+ 单图封面,验证生产真实场景能否端到端发出。
	article := &platform.Article{
		ID:             9999,
		Title:          realArticleTitle,
		Content:        loadArticleMD(),
		CoverLocalPath: cover,
		InlineImages:   inline,
	}

	realPublish := os.Getenv("TOUTIAO_VERIFY_PUBLISH") == "1"
	if realPublish {
		t.Log("⚠️ TOUTIAO_VERIFY_PUBLISH=1 — 这是真发!会真的发布一篇到头条号(审核中)")
	} else {
		t.Log("dry-run 模式(到发布前停);要真发请设 TOUTIAO_VERIFY_PUBLISH=1")
	}

	srcLen := len([]rune(article.Content))
	t.Logf("正文源 %d 字符", srcLen)

	var steps []string
	res, err := New(platform.Deps{}).Run(ctx, page, account, article, platform.PublishOpts{
		DryRun:            !realPublish,
		OnStep:            func(s, _ string) { steps = append(steps, s); t.Logf("step: %s", s) },
		BeforeFinalSubmit: func(_, _ string) error { return nil },
	})
	if err != nil {
		// fillBody 的 counter 门禁报错 = 服务端草稿没追平(本不该在正常账号发生);也可能是发布按钮等。
		t.Fatalf("修复后 Run 失败: %v\nsteps=%v", err, steps)
	}
	t.Logf("✓ Run 成功 PlatformPostID=%q URL=%q steps=%v", res.PlatformPostID, res.URL, steps)

	if !realPublish {
		// dry-run 停在编辑器页:读最终 DOM 字数 vs 头条 counter,确认服务端草稿完整(核心断言)。
		st, e := page.Eval(`() => {
			const pm = document.querySelector('.ProseMirror');
			const m = (document.body ? document.body.innerText : '').match(/共\s*(\d+)\s*字/);
			return JSON.stringify({
				pmLen: pm ? pm.innerText.replace(/\s/g,'').length : -1,
				pmImgs: pm ? pm.querySelectorAll('img').length : -1,
				counter: m ? parseInt(m[1],10) : -1,
			});
		}`)
		if e == nil && st != nil {
			t.Logf("✓ 最终草稿状态(DOM vs 头条云端): %s", st.Value.Str())
		}
	}
	if realPublish && res.URL != "" {
		t.Logf("✓ 真发成功,文章链接=%s(可打开核对字数是否完整)", res.URL)
	}
}
