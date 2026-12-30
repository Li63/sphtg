package zhihu

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// TestZhihuVerifyPublished 用保存的登录态打开一篇【已发布】的知乎专栏文章,
// 核验线上真实渲染结构(标题/小标题/加粗/列表/插图/零 markdown 字面),
// 用来在真发后独立确认"文章不是空的、排版到位"——因为 smoke 里那条结构核验
// 是发布后跑的(此时页面已离开编辑器,.public-DraftEditor-content 不在→全 0,
// 是假象),真要确认线上效果必须打开已发布页本身。
//
// 运行(PowerShell):
//
//	$env:ZHIHU_VERIFY_URL="https://zhuanlan.zhihu.com/p/2047020491026834197"
//	go test -C E:\yxj_geo\geo_system\server -v -run TestZhihuVerifyPublished ./internal/domain/platform/zhihu/ -timeout 180s
//
// cookie 默认读 %TEMP%\zhihu-cookie.json(交互式登录 smoke 会写),也可设 ZHIHU_COOKIE 指向文件。
func TestZhihuVerifyPublished(t *testing.T) {
	target := strings.TrimSpace(os.Getenv("ZHIHU_VERIFY_URL"))
	if target == "" {
		t.Skip("未设 ZHIHU_VERIFY_URL,跳过已发布文章线上核验")
	}
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}

	// 读 cookie(默认 %TEMP%\zhihu-cookie.json,交互式登录 smoke 写的就是它)。
	cookiePath := strings.TrimSpace(os.Getenv("ZHIHU_COOKIE"))
	if cookiePath == "" {
		cookiePath = filepath.Join(os.TempDir(), "zhihu-cookie.json")
	}
	raw, err := os.ReadFile(cookiePath)
	if err != nil {
		t.Fatalf("读 cookie 文件 %q 失败: %v", cookiePath, err)
	}
	cookies, err := platform.ParseCookieInput(raw)
	if err != nil {
		t.Fatalf("解析 cookie 失败: %v", err)
	}
	t.Logf("已加载 cookie: domain=%s 条数=%d", cookies.Domain, len(cookies.Cookies))

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()

	_, page, cleanup := launchSmokeBrowser(t, bin, true) // headless 即可(只读核验)
	defer cleanup()
	page = page.Context(ctx)

	if err := browserkit.ApplyCookies(page, cookies); err != nil {
		t.Fatalf("注入 cookie 失败: %v", err)
	}
	if err := page.Navigate(target); err != nil {
		t.Fatalf("打开已发布文章失败: %v", err)
	}
	_ = page.WaitLoad()
	time.Sleep(4 * time.Second) // 等知乎客户端把正文渲染出来

	shot := filepath.Join(os.TempDir(), "zhihu_published_verify.png")
	if data, e := page.Screenshot(true, nil); e == nil {
		_ = os.WriteFile(shot, data, 0o644)
		t.Logf("已存截图: %s", shot)
	}

	// 在已发布文章页核验真实渲染结构。知乎专栏正文容器多为 .Post-RichTextContainer .RichText
	// 或 .RichText.ztext;加粗被规范化成 <span style="font-weight:bold">,故 bold 数 font-weight。
	const js = `() => {
		const pick = (sels) => { for (const s of sels) { const el=document.querySelector(s); if(el) return el; } return null; };
		const title = ((pick(['h1.Post-Title','.Post-Title','h1'])||{}).innerText || '').trim();
		const root = pick(['.Post-RichTextContainer .RichText','.RichText.ztext','.Post-RichText','[class*=RichText]','article','main']) || document.body;
		const t = root.innerText || '';
		const heads = Array.from(root.querySelectorAll('h1,h2,h3')).map(h=>(h.innerText||'').trim()).filter(Boolean);
		const imgs = Array.from(root.querySelectorAll('img')).map(im=>im.currentSrc||im.src||im.getAttribute('data-original')||im.getAttribute('data-actualsrc')||'').filter(Boolean);
		const bodyText = (document.body.innerText||'');
		return JSON.stringify({
			url: location.href,
			title: title,
			headingCount: heads.length,
			headings: heads.slice(0,12),
			boldCount: root.querySelectorAll('strong,b,[style*="font-weight"]').length,
			listCount: root.querySelectorAll('ul,ol').length,
			imgCount: imgs.length,
			imgs: imgs.slice(0,12),
			contentChars: t.length,
			rawHashes: (t.match(/##/g)||[]).length,
			rawStars: (t.match(/\*\*/g)||[]).length,
			rawImgSyntax: (t.match(/!\[/g)||[]).length,
			underReview: /审核中|内容审核|审核未通过|正在审核/.test(bodyText),
			notFound: /你访问的页面不存在|内容不存在|已被删除|页面不见了|404/.test(bodyText),
			needLogin: /\/signin|\/login/.test(location.href) || /登录后你可以|首页登录/.test(bodyText)
		});
	}`
	v, err := page.Eval(js)
	if err != nil {
		t.Fatalf("核验 eval 失败: %v", err)
	}
	t.Logf("✅ 已发布文章线上结构核验: %s", v.Value.Str())
}
