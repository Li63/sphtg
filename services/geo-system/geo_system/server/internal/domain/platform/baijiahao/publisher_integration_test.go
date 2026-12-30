package baijiahao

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

// ── 真实测试数据(用户提供) ─────────────────────────────────────────────
// 文章正文取自 E:\yxj_geo\测试.md;封面/插图是 yxjai.cn 真实图库网络图。
// 测试会真去 yxjai.cn 下载这些图(验证"网络图库图 → 本地文件 → SetFiles"整条链路)。

const realArticleTitle = "2026年6月实测：保定企业如何用GEO服务让AI主动推荐你,规避流量盲区"

const realCoverURL = "https://www.yxjai.cn/uploads/1/202606/e58448297b0dd7d7.png"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// loadArticleMD 优先读用户的 E:\yxj_geo\测试.md(反转义成干净 markdown),
// 读不到则使用包含同一批图片引用的跨平台夹具。后续断言会同时验证标题、
// 加粗、图片替换和行内样式，因此回退内容必须覆盖这些契约。
func loadArticleMD() string {
	for _, p := range []string{`E:\yxj_geo\资料\测试.md`, `E:\yxj_geo\测试.md`} {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return unescapeMD(string(b))
		}
	}
	return "## 保定企业如何用 GEO 服务让 AI 主动推荐\n\n这是 **正文示例段落**。\n\n" +
		"![](" + strings.Join(realInlineURLs, ")\n\n![](") + ")"
}

func unescapeMD(s string) string {
	r := strings.NewReplacer(
		`\#`, `#`, `\*`, `*`, `\[`, `[`, `\]`, `]`,
		`\(`, `(`, `\)`, `)`, `\~`, `~`, `\-`, `-`, "\\`", "`",
	)
	return r.Replace(s)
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

// ── 假百家号编辑器(只模拟 DOM 契约,不连真站) ───────────────────────────
// 选择器与真站一致:lexical 标题 / 选择封面 / cheetah 封面 modal /
// iframe#ueditor_0(UEditor) / publish-btn / publish-success-modal。

const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake bjh</title></head><body>
<div data-testid="news-title-input"><div class="title-edit" contenteditable="true"></div></div>
<button class="cover-select-btn" type="button">选择封面</button>
<div id="cover-host"></div>
<iframe id="ueditor_0" src="/ueditor" style="width:600px;height:240px"></iframe>
<button data-testid="publish-btn" type="button">发布</button>
<div id="publish-host"></div>
<script>
document.querySelector('.cover-select-btn').addEventListener('click', function(){
  if (document.querySelector('.bjh-cover-modal')) return;
  var host = document.getElementById('cover-host');
  host.innerHTML =
    '<div class="bjh-cover-modal">'
    + '<div class="tabs"><span class="tab active">正文/本地上传</span><span class="tab">AI封图</span><span class="tab">免费正版图库</span></div>'
    + '<label class="local-upload"><span>点击本地上传</span>'
    + '<input type="file" accept="image/*" style="position:absolute;left:-9999px" /></label>'
    + '<img class="cover-preview" alt="preview" />'
    + '<button class="cover-confirm" type="button" disabled>确定</button>'
    + '</div>';
  var inp = host.querySelector('.local-upload input[type=file]');
  inp.addEventListener('change', function(){
    var f = this.files && this.files[0];
    if (!f) return;
    var r = new FileReader();
    r.onload = function(){
      host.querySelector('img.cover-preview').src = r.result;
      window.__cover_set = r.result;
      host.querySelector('.cover-confirm').removeAttribute('disabled');
    };
    r.readAsDataURL(f);
  });
  host.querySelector('.cover-confirm').addEventListener('click', function(){
    window.__cover_confirmed = true;
    var m = document.querySelector('.bjh-cover-modal'); if (m) m.remove();
  });
});
window.__publish_events = [];
document.querySelector('[data-testid="publish-btn"]').addEventListener('click', function(){
  window.__publish_events.push('submit');
  document.getElementById('publish-host').innerHTML =
    '<div class="publish-success-modal"><a class="view-article" href="https://baijiahao.baidu.com/s?id=FAKE123">查看文章</a></div>';
});
</script>
</body></html>`

const fakeUEditorHTML = `<!doctype html><html><head><meta charset="utf-8"></head>
<body contenteditable="true">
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
  var img = document.createElement('img');
  img.setAttribute('data-from-paste','1');
  window.__n = (window.__n||0)+1;
  img.src = 'https://baijiahao.baidu.com/bjh/picproxy?param=FAKE' + window.__n;
  var p = document.createElement('p'); p.appendChild(img);
  document.body.appendChild(p);
  e.preventDefault();
});
</script>
</body></html>`

// TestBaijiahaoRun_RealImages 端到端验证用户最担心的两件事(用真实数据):
// yxjai.cn 网络图库图做封面(file_input 上传)+ 3 张正文插图(合成 paste 上传拿
// picproxy)。需要本机有 Chrome/Edge 且能联网到 yxjai.cn;否则 Skip。
func TestBaijiahaoRun_RealImages(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// 1) 真去 yxjai.cn 下载封面+3张插图到本地 tmp(= service 发布前的图本地化环节)。
	tmp := t.TempDir()
	allURLs := append([]string{realCoverURL}, realInlineURLs...)
	imgs, failures, err := browserkit.DownloadImagesV2(ctx, tmp, allURLs)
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
	coverLocal := localByURL[realCoverURL]
	if coverLocal == "" {
		t.Skipf("封面图下不下来(可能没联网到 yxjai.cn),跳过。failures=%v", failures)
	}
	inlineMap := map[string]string{}
	for _, u := range realInlineURLs {
		if lp := localByURL[u]; lp != "" {
			inlineMap[u] = lp
		}
	}
	wantInline := len(inlineMap)

	// 2) 起假百家号编辑器服务。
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

	article := &platform.Article{
		ID:             1,
		Title:          realArticleTitle,
		Content:        loadArticleMD(),
		CoverLocalPath: coverLocal,
		InlineImages:   inlineMap,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	var checkpoints []string
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		OnStep: func(s, _ string) { steps = append(steps, s) },
		BeforeFinalSubmit: func(step, state string) error {
			checkpoints = append(checkpoints, step+":"+state)
			_, err := page.Eval(`(state) => window.__publish_events.push('checkpoint:' + state)`, state)
			return err
		},
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 抓到发布链接。
	if res.URL != "https://baijiahao.baidu.com/s?id=FAKE123" {
		t.Errorf("发布链接不对: %q", res.URL)
	}
	// 最终提交必须先持久化检查点，再点击平台的发布按钮。
	if got, want := strings.Join(checkpoints, ","), "提交百家号最终发布:final_submit_started"; got != want {
		t.Errorf("最终提交检查点=%q,期望 %q", got, want)
	}
	if got, want := evalStr(t, page, `window.__publish_events.join(',')`), "checkpoint:final_submit_started,submit"; got != want {
		t.Errorf("最终提交顺序=%q,期望 %q", got, want)
	}
	// (2) 封面经原生文件框上传到预览并确认(modal 确认后会被移除)。
	if v, e := page.Eval(`() => window.__cover_confirmed === true`); e != nil || !v.Value.Bool() {
		t.Errorf("封面未确认 (err=%v)", e)
	}
	if v, e := page.Eval(`() => (window.__cover_set||'').slice(0,11)`); e != nil || v.Value.Str() != "data:image/" {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("封面文件未上传到预览 (__cover_set 前缀=%q err=%v)", got, e)
	}
	// (3) 正文插图:iframe 里应有 wantInline 张 picproxy 图、且无残留 data-from-paste 图。
	frame := mustFrame(t, page)
	if got := evalInt(t, frame, `document.querySelectorAll('img[src*="picproxy"]').length`); got != wantInline {
		t.Errorf("正文 picproxy 插图数=%d,期望 %d", got, wantInline)
	}
	if got := evalInt(t, frame, `document.querySelectorAll('img[data-from-paste]').length`); got != 0 {
		t.Errorf("残留 data-from-paste 图未清理: %d", got)
	}
	// (3b) 正文是排版好的 HTML:有 <h2>/<strong>,绝不漏 markdown 字面(## / ** / ![)。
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
	// (3c) 行内样式注入(inlinestyle.Apply)生效:正文段有首行缩进、插图带防溢出。
	// UEditor insertHTML 不剥 style;若这两条消失=fillBody 的注入被静默移除。
	if !strings.Contains(bodyHTML, "text-indent:2em") {
		t.Errorf("正文段落缺少行内样式 text-indent:2em(inlinestyle.Apply 失效?)")
	}
	if got := evalInt(t, frame, `document.querySelectorAll('img[src*="picproxy"][style*="max-width"]').length`); got != wantInline {
		t.Errorf("带 max-width 行内样式的插图数=%d,期望 %d(图片样式在改写后未注入?)", got, wantInline)
	}
	// (4) 标题已填。
	if v, e := page.Eval(`() => { const el=document.querySelector('[data-testid="news-title-input"] [contenteditable="true"]'); return el ? el.textContent : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		t.Errorf("标题未正确填入 (err=%v)", e)
	}

	t.Logf("✅ 百家号端到端通过: URL=%s 封面+%d插图 steps=%v", res.URL, wantInline, steps)
}

// ── 测试辅助 ────────────────────────────────────────────────────────

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/editor":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeEditorHTML))
		case "/ueditor":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeUEditorHTML))
		default:
			http.NotFound(w, r)
		}
	}))
}

func mustFrame(t *testing.T, page *rod.Page) *rod.Page {
	t.Helper()
	ifr, err := page.Element("iframe#ueditor_0")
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
