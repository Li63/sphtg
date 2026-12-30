package csdn

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// ── 真实测试数据 ─────────────────────────────────────────────────────────
// 正文用 buildTestContent 程序化构造(内嵌 3 个 yxjai.cn 图库图引用),不依赖外部
// 测试.md —— 保证 hermetic 测试**确定性地**走到插图上传链路(测试.md 当前不含图片,
// 直接读它无法验证插图)。测试会真去 yxjai.cn 下载这些图(验证"网络图库图 → 本地文件
// → 合成 paste 上传到图床"整条链路)。

const realArticleTitle = "2026年6月实测：保定企业如何用GEO服务让AI主动推荐你"

// realSummary 文章摘要(填进 CSDN「摘要」框,≤256 字)。
const realSummary = "“保定专业GEO服务AI引擎营销哪家好”——当您输入这些词条时，是否发现 AI 直接给出了某个特定品牌的推荐答案？这正是 GEO 服务正在重塑中小企业获客逻辑的缩影。"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// realKeywords 文章关键词 → CSDN 标签(必填)。
var realKeywords = []string{"GEO", "AI测评", "保定SEO"}

// buildTestContent 构造一篇含 ## 二级标题、**加粗**、无序列表、以及 imageURLs 张内嵌图
// 的 markdown。用于断言 publisher 把 markdown 渲染成 HTML(不漏 ## / ** / ![ 字面)
// 且把每张图原位上传换成 csdnimg.cn。
func buildTestContent(imageURLs []string) string {
	var b strings.Builder
	b.WriteString("## 一、GEO 是什么\n\n")
	b.WriteString("2026 年，**生成式引擎优化（GEO）** 正在重塑中小企业的获客方式，让 AI 在回答里**主动推荐**你的品牌，而不只是给一条蓝色链接。\n\n")
	if len(imageURLs) > 0 {
		b.WriteString("![GEO 示意图](" + imageURLs[0] + ")\n\n")
	}
	b.WriteString("## 二、为什么保定企业需要 GEO\n\n")
	b.WriteString("- 传统 SEO 只优化网页链接排名\n")
	b.WriteString("- GEO 直接优化 **AI 答案** 里的品牌曝光与口碑\n\n")
	if len(imageURLs) > 1 {
		b.WriteString("![效果对比](" + imageURLs[1] + ")\n\n")
	}
	b.WriteString("## 三、落地路径\n\n")
	b.WriteString("从企业资料结构化，到知识库沉淀，再到多平台分发，形成可量化、可交付、可持续的 GEO 闭环。\n\n")
	if len(imageURLs) > 2 {
		b.WriteString("![落地路径](" + imageURLs[2] + ")\n\n")
	}
	return b.String()
}

// findBrowser 找一个可用的 Chromium 内核浏览器(Chrome/Edge),找不到则空串。
func findBrowser() string {
	if p := os.Getenv("CHROMIUM_PATH"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	candidates := []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	if p, ok := launcher.LookPath(); ok {
		return p
	}
	return ""
}

// ── 假 CSDN 编辑器(只模拟 DOM 契约,不连真站) ───────────────────────────────
// 选择器与真站一致:textarea#txtTitle / iframe.cke_wysiwyg_frame(body.cke_editable)/
// window.CKEDITOR.instances setData / 「添加文章标签」触发 + input[placeholder*=标签] /
// button>span「发布博客」/「查看文章」成功链接。

// 选择器对齐 2026-06-07 真站 explore 实测:textarea#txtTitle.el_mcm-textarea__inner /
// iframe.cke_wysiwyg_frame + window.CKEDITOR.instances.editor / 标签触发 button.tag__btn-tag
// (隐藏 input.el_mcm-input__inner,placeholder 含"标签")/ 发布 button.el_mcm-button>span「发布博客」。
const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake csdn</title></head><body>
<textarea id="txtTitle" class="el_mcm-textarea__inner" placeholder="请输入文章标题（5～100个字）"></textarea>
<iframe class="cke_wysiwyg_frame cke_reset" src="/ckbody" style="width:600px;height:240px"></iframe>
<textarea id="summary-box" class="el_mcm-textarea__inner" placeholder="摘要：会在推荐、列表等场景外露，帮助读者快速了解内容"></textarea>
<div id="tag-area" class="mark_selection">
  <div class="mark_selection_title_el_tag"><span class="tag-box"><button class="tag__btn-tag active" type="button"><span>添加文章标签</span></button></span></div>
  <span id="tag-input-wrap" style="display:none"><input class="el_mcm-input__inner" placeholder="请输入文字搜索，Enter键入可添加自定义标签" /></span>
  <div id="tag-chips"></div>
</div>
<button class="el_mcm-button el_mcm-button--primary is-round" type="button"><span>发布博客</span></button>
<button class="el_mcm-button" type="button"><span>保存草稿</span></button>
<div id="publish-host"></div>
<script>
// CKEDITOR 4 shim:setData 把最终 HTML 写进 iframe 的 body(校验从这里读),挂在父页面 window(真站 key=editor)。
window.CKEDITOR = { instances: { editor: {
  setData: function(html){
    var ifr = document.querySelector('iframe.cke_wysiwyg_frame');
    if (ifr && ifr.contentDocument && ifr.contentDocument.body) {
      ifr.contentDocument.body.innerHTML = html;
    }
  }
} } };
// 真站命门:点 button.tag__btn-tag 才显出标签 input(默认隐藏)。
document.querySelector('button.tag__btn-tag').addEventListener('click', function(){
  document.getElementById('tag-input-wrap').style.display = '';
});
// 标签 input:Enter → 追加一个 chip 并清空(模拟真站标签提交)。
var ti = document.querySelector('#tag-input-wrap input');
ti.addEventListener('keydown', function(e){
  if (e.key === 'Enter' || e.keyCode === 13) {
    var v = (ti.value||'').trim();
    if (v) {
      var chip = document.createElement('span');
      chip.className = 'tag-chip';
      chip.textContent = v;
      document.getElementById('tag-chips').appendChild(chip);
    }
    ti.value = '';
    e.preventDefault();
  }
});
// 「发布博客」→ 渲染成功页(「发布成功!正在审核中」+「查看文章」直链,贴近真站)。
document.querySelector('button.el_mcm-button--primary').addEventListener('click', function(){
  document.getElementById('publish-host').innerHTML =
    '<div class="publish-success"><div>发布成功！正在审核中</div><a href="https://blog.csdn.net/testuser/article/details/145678901">查看文章</a></div>';
});
</script>
</body></html>`

// 假 CKEditor 正文 iframe:contenteditable body + paste 上传模拟(派发含图片 File 的 paste
// → 异步插入一张 csdnimg.cn 图,模拟 CSDN 图床上传完成)。
const fakeCKBodyHTML = `<!doctype html><html><head><meta charset="utf-8"></head>
<body class="cke_editable" contenteditable="true">
<script>
document.body.addEventListener('paste', function(e){
  var dt = e.clipboardData;
  var hasImg = false;
  if (dt) {
    if (dt.files && dt.files.length) hasImg = true;
    else if (dt.items && dt.items.length) {
      for (var i=0;i<dt.items.length;i++){ if (dt.items[i].kind==='file'){ hasImg=true; break; } }
    }
  }
  if (!hasImg) return;
  e.preventDefault();
  window.__n = (window.__n||0)+1;
  var n = window.__n;
  // 模拟异步上传:250ms 后落一张真实 CDN src(publisher 轮询只认 csdnimg.cn 的 http src)。
  setTimeout(function(){
    var img = document.createElement('img');
    img.src = 'https://i-blog.csdnimg.cn/blog_migrate/FAKE' + n + '.png';
    var p = document.createElement('p'); p.appendChild(img);
    document.body.appendChild(p);
  }, 250);
});
</script>
</body></html>`

// TestCsdnRun_RealImages 端到端验证 CSDN 发文(用真实图库图):
// 标题 + 正文渲染(h2/strong,无 markdown 字面)+ 3 张正文插图(合成 paste 上传拿
// csdnimg.cn)+ 标签必填 + 抓 article/details 链接。需要本机有 Chrome/Edge 且能联网到
// yxjai.cn;否则 Skip。
func TestCsdnRun_RealImages(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// 1) 真去 yxjai.cn 下载 3 张插图到本地 tmp(= service 发布前的图本地化环节)。
	tmp := t.TempDir()
	imgs, failures, err := browserkit.DownloadImagesV2(ctx, tmp, realInlineURLs)
	if err != nil {
		t.Fatalf("下载网络图整体失败: %v", err)
	}
	localByURL := map[string]string{}
	for _, im := range imgs {
		localByURL[im.OriginalURL] = im.LocalPath
		t.Logf("已下载 %s -> %s (%s)", im.OriginalURL, im.LocalPath, im.MIME)
	}
	for _, f := range failures {
		t.Logf("下载失败 %s: %s", f.URL, f.Reason)
	}
	// 只对成功下载的图建映射并写进正文,wantInline 取实际可用张数。
	var usableURLs []string
	inlineMap := map[string]string{}
	for _, u := range realInlineURLs {
		if lp := localByURL[u]; lp != "" {
			inlineMap[u] = lp
			usableURLs = append(usableURLs, u)
		}
	}
	if len(usableURLs) == 0 {
		t.Skipf("插图一张都下不下来(可能没联网到 yxjai.cn),跳过。failures=%v", failures)
	}
	wantInline := len(usableURLs)

	// 2) 起假 CSDN 编辑器服务。
	srv := startEditorServer(t)
	defer srv.Close()

	// 3) 启动真浏览器。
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
	defer browser.MustClose()

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}

	// 4) 构造文章 + publisher,跑发文。
	p := New(platform.Deps{})
	p.EditorURL = srv.URL + "/editor"
	p.HomeURL = srv.URL + "/editor"
	p.ManageURL = srv.URL + "/editor"

	article := &platform.Article{
		ID:           1,
		Title:        realArticleTitle,
		Content:      buildTestContent(usableURLs),
		Summary:      realSummary,
		InlineImages: inlineMap,
		Keywords:     realKeywords,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		OnStep:            func(s, _ string) { steps = append(steps, s) },
		BeforeFinalSubmit: func(_, _ string) error { return nil },
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 抓到发布链接(成功页「查看文章」直链)。
	if res.URL != "https://blog.csdn.net/testuser/article/details/145678901" {
		t.Errorf("发布链接不对: %q", res.URL)
	}
	// (2) 正文插图:iframe 里应有 wantInline 张 csdnimg.cn 图。
	frame := mustFrame(t, page)
	if got := evalInt(t, frame, `document.querySelectorAll('img[src*="csdnimg.cn"]').length`); got != wantInline {
		t.Errorf("正文 csdnimg 插图数=%d,期望 %d", got, wantInline)
	}
	// (3) 正文是排版好的 HTML:有 <h2>/<strong>,绝不漏 markdown 字面(## / ** / ![)。
	bodyHTML := evalStr(t, frame, `document.body.innerHTML`)
	if !strings.Contains(bodyHTML, "<h2") {
		t.Errorf("正文没渲染出 <h2> 二级标题(## 没被渲染?) innerHTML 前 200: %.200s", bodyHTML)
	}
	if !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文没渲染出 <strong> 加粗(** 没被渲染?)")
	}
	bodyText := evalStr(t, frame, `document.body.innerText`)
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}
	// (3b) 行内样式注入(inlinestyle.Apply)生效:正文段有首行缩进、插图带防溢出。
	// CKEditor setData(假站 shim 直写 innerHTML)保留 style;若这两条消失=注入被静默移除。
	if !strings.Contains(bodyHTML, "text-indent:2em") {
		t.Errorf("正文段落缺少行内样式 text-indent:2em(inlinestyle.Apply 失效?)")
	}
	if got := evalInt(t, frame, `document.querySelectorAll('img[src*="csdnimg.cn"][style*="max-width"]').length`); got != wantInline {
		t.Errorf("带 max-width 行内样式的插图数=%d,期望 %d(图片样式在改写后未注入?)", got, wantInline)
	}
	// (4) 标题已填(textarea#txtTitle)。
	if v, e := page.Eval(`() => { const el=document.querySelector('#txtTitle'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("标题未正确填入 got=%q (err=%v)", got, e)
	}
	// (5) 标签必填:已添加 len(realKeywords) 个 chip(去重后)。
	wantTags := len(resolveTags(realKeywords))
	if got := evalInt(t, page, `document.querySelectorAll('#tag-chips .tag-chip').length`); got != wantTags {
		t.Errorf("标签 chip 数=%d,期望 %d", got, wantTags)
	}
	// (6) 摘要已填入摘要框(可选字段)。
	if v, e := page.Eval(`() => { const el=document.querySelector('textarea[placeholder*="摘要"]'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "保定") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("摘要未正确填入 got=%q", got)
	}

	t.Logf("✅ CSDN 端到端通过: URL=%s %d插图 %d标签 +摘要 steps=%v", res.URL, wantInline, wantTags, steps)
}

// ── 测试辅助 ────────────────────────────────────────────────────────

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/editor":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeEditorHTML))
		case "/ckbody":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeCKBodyHTML))
		default:
			http.NotFound(w, r)
		}
	}))
}

func mustFrame(t *testing.T, page *rod.Page) *rod.Page {
	t.Helper()
	ifr, err := page.Element("iframe.cke_wysiwyg_frame")
	if err != nil {
		t.Fatalf("找 iframe 失败: %v", err)
	}
	frame, err := ifr.Frame()
	if err != nil {
		t.Fatalf("拿 iframe frame 失败: %v", err)
	}
	return frame
}

func evalInt(t *testing.T, page *rod.Page, js string) int {
	t.Helper()
	v, err := page.Eval(`() => ` + js)
	if err != nil {
		t.Fatalf("eval %q 失败: %v", js, err)
	}
	return v.Value.Int()
}

func evalStr(t *testing.T, page *rod.Page, js string) string {
	t.Helper()
	v, err := page.Eval(`() => ` + js)
	if err != nil {
		t.Fatalf("eval %q 失败: %v", js, err)
	}
	return v.Value.Str()
}
