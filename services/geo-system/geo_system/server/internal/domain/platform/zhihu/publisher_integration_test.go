package zhihu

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

// ── 真实测试数据(与百家号同源:E:\yxj_geo\测试.md + yxjai.cn 真图库网络图) ──────
// 验证"网络图库图 → 本地文件 → 工具栏 SetFiles → Draft.js figure"整条链路。

const realArticleTitle = "2026年6月实测：知乎专栏如何用GEO服务让AI主动推荐你,规避流量盲区"

const realCoverURL = "https://www.yxjai.cn/uploads/1/202606/e58448297b0dd7d7.png"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// loadArticleMD 读用户真文章 E:\yxj_geo\测试.md(反转义成干净 markdown),读不到用兜底。
func loadArticleMD() string {
	for _, p := range []string{`E:\yxj_geo\资料\测试.md`, `E:\yxj_geo\测试.md`} {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return unescapeMD(string(b))
		}
	}
	// 兜底:含 ## 标题、**加粗**、3 张相对路径图(basename 对齐 realInlineURLs)。
	return strings.Join([]string{
		"# 知乎 GEO 实测",
		"",
		"## GEO 是什么",
		"",
		"**第一**,让 AI 主动推荐你。普通正文一段。",
		"",
		"![图一](/uploads/1/202606/43af112c157c65ae.png)",
		"",
		"## 四大痛点",
		"",
		"详见正文。",
		"",
		"![图二](/uploads/1/202606/cc8b37fe9f3aa22f.png)",
		"",
		"![图三](/uploads/1/202606/a676900d34c464ed.png)",
	}, "\n")
}

func unescapeMD(s string) string {
	r := strings.NewReplacer(
		`\#`, `#`, `\*`, `*`, `\[`, `[`, `\]`, `]`,
		`\(`, `(`, `\)`, `)`, `\~`, `~`, `\-`, `-`, "\\`", "`",
	)
	return r.Replace(s)
}

// ── 假知乎编辑器(只模拟 DOM 契约,不连真站) ───────────────────────────────
// 选择器与真站一致:textarea.Input 标题 / [aria-label="图片"] 工具栏 /
// .public-DraftEditor-content(Draft.js;paste 模拟成 HTML 转块)/ Button--primary 发布 /
// .Modal-backdrop + .Modal-wrapper 二次确认 / 跳转 /p/<id>。
const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake zhihu</title></head><body>
<div class="WriteIndex-titleInput"><textarea rows="1" class="Input" placeholder="请输入标题（最多 100 个字）"></textarea></div>
<div class="Editable-toolbar">
  <button type="button" aria-label="加粗">B</button>
  <button type="button" aria-label="图片">图片</button>
</div>
<div class="public-DraftEditorPlaceholder-root">请输入正文</div>
<div class="DraftEditor-root"><div class="DraftEditor-editorContainer">
  <div class="public-DraftEditor-content" contenteditable="true" spellcheck="false"></div>
</div></div>
<button class="Button Button--primary" type="button" disabled>发布</button>
<div class="save-status">刚刚 · 草稿</div>
<div id="modal-host"></div>
<script>
(function(){
  var titleEl = document.querySelector('textarea.Input');
  var editor  = document.querySelector('.public-DraftEditor-content');
  var pubBtn  = document.querySelector('.Button--primary');
  var imgN = 0;

  // 标题填入 → 启用发布按钮(真站填够内容才 enable)。
  titleEl.addEventListener('input', function(){
    if ((titleEl.value||'').trim()) pubBtn.removeAttribute('disabled');
  });

  // Draft.js 的 editOnPaste 等效:合成 paste(text/html) → 转成真 h2/strong/ul 块。
  editor.addEventListener('paste', function(e){
    var html = '';
    try { html = e.clipboardData && e.clipboardData.getData('text/html'); } catch(_){}
    if (!html) return;
    editor.insertAdjacentHTML('beforeend', html);
    e.preventDefault();
  });

  // 工具栏「图片」→ 建隐藏 file input(知乎页内 JS 行为);SetFiles 触发 change →
  // 模拟 OSS 上传完成、Draft.js 在编辑器插入 <figure><img CDN>。
  document.querySelector('[aria-label="图片"]').addEventListener('click', function(){
    var inp = document.createElement('input');
    inp.type = 'file'; inp.accept = 'image/*';
    inp.style.position='absolute'; inp.style.left='-9999px';
    inp.addEventListener('change', function(){
      if (!(inp.files && inp.files.length)) return;
      imgN++;
      var fig = document.createElement('figure');
      fig.innerHTML = '<img src="https://pic1.zhimg.com/v2-fake'+imgN+'.jpg" />';
      editor.appendChild(fig);
      inp.remove();
    });
    document.body.appendChild(inp);
    inp.click(); // 真站会拉系统文件框;被 publisher 的 suppressFileDialog 置空,这里 no-op
  });

  // 发布 → 弹二次确认(.Modal-backdrop 透明遮罩 + .Modal-wrapper);主按钮置灰。
  var confirmClicks = 0;
  pubBtn.addEventListener('click', function(){
    if (pubBtn.hasAttribute('disabled')) return;
    pubBtn.setAttribute('disabled','');
    document.getElementById('modal-host').innerHTML =
      '<div class="Modal-backdrop"></div>'
      + '<div class="Modal-wrapper"><div class="Modal"><button class="Button Button--primary" type="button">立即发布</button></div></div>';
    document.querySelector('.Modal-wrapper .Button--primary').addEventListener('click', function(){
      confirmClicks++;
      // 留出一个轮询周期：旧实现会在跳转前重复点确认，新实现必须只点一次。
      setTimeout(function(){ window.location.href = '/p/1234567890?confirmClicks=' + confirmClicks; }, 1800);
    });
  });
})();
</script>
</body></html>`

// TestZhihuRun_RealImages 端到端验证(用真实数据):标题 + Draft.js 正文(goldmark 排版,
// 不漏 ## / ** / ![)+ 3 张正文插图(工具栏上传成 figure)+ 发布抓 /p/<id> 链接。
// 需要本机 Chrome/Edge 且能联网到 yxjai.cn;否则 Skip。
func TestZhihuRun_RealImages(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// 1) 真去 yxjai.cn 下封面+3 插图到本地 tmp(= service 发布前的图本地化环节)。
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
	inlineMap := map[string]string{}
	for _, u := range realInlineURLs {
		if lp := localByURL[u]; lp != "" {
			inlineMap[u] = lp
		}
	}
	if len(inlineMap) == 0 {
		t.Skipf("插图全下不下来(可能没联网到 yxjai.cn),跳过。failures=%v", failures)
	}

	// 2) 起假知乎编辑器服务。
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

	// 4) 构造文章 + publisher,跑发文(默认 paste 模式)。
	p := New(platform.Deps{})
	p.WriteURL = srv.URL + "/write"
	p.HomeURL = srv.URL + "/write"

	article := &platform.Article{
		ID:           1,
		Title:        realArticleTitle,
		Content:      loadArticleMD(),
		InlineImages: inlineMap,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	// 预期插图数:正文里能 resolve 到本地文件的独立图片行数(精确,不靠猜)。
	expectedFigures := 0
	for _, s := range splitBodySegments(browserkit.StripLeadingTitle(article.Content)) {
		if s.isImage && resolveInlineLocal(s.imgURL, inlineMap) != "" {
			expectedFigures++
		}
	}
	if expectedFigures == 0 {
		t.Skip("正文里没有能对齐到已下载插图的图片行,跳过(测试数据问题)")
	}

	// dry-run:跑完填标题/正文/上传插图,到发布前停 —— 这样编辑器还在,可断言正文结构。
	// (发布跳转 /p/<id> 的链路由 TestZhihuPublish_RedirectExtract 单独覆盖。)
	var steps []string
	_, err = p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: true,
		OnStep: func(s, _ string) { steps = append(steps, s) },
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 标题已填(原生 textarea)。
	if v, e := page.Eval(`() => { const el=document.querySelector('textarea.Input'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("标题未正确填入: %q (err=%v)", got, e)
	}
	// (2) 正文插图:编辑器里 figure 内 CDN 图数 == 预期。
	if got := evalInt(t, page, `document.querySelectorAll('.public-DraftEditor-content figure img[src^="http"]').length`); got != expectedFigures {
		t.Errorf("正文 CDN 插图数=%d,期望 %d", got, expectedFigures)
	}
	// (3) 正文是排版好的 HTML:有 <h2>/<strong>,绝不漏 markdown 字面 ## / ** / ![。
	bodyHTML := evalStr(t, page, `document.querySelector('.public-DraftEditor-content').innerHTML`)
	if !strings.Contains(bodyHTML, "<h2") {
		t.Errorf("正文没渲染出 <h2> 二级标题(## 没经 paste 转块?) 前 200: %.200s", bodyHTML)
	}
	if !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文没渲染出 <strong> 加粗(** 没经 paste 转块?)")
	}
	bodyText := evalStr(t, page, `document.querySelector('.public-DraftEditor-content').innerText`)
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}

	t.Logf("✅ 知乎填稿端到端通过(dry-run): 标题+%d插图+goldmark排版(paste 模式,零 markdown 字面) steps=%v", expectedFigures, steps)
}

// TestZhihuPublish_RedirectExtract 单独覆盖"点发布 → 处理二次确认弹窗 → 跳转 /p/<id> →
// 抓规范链接"的链路(非 dry-run;最小正文,跳转后编辑器已不在,只断言返回的 URL/ID)。
func TestZhihuPublish_RedirectExtract(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	srv := startEditorServer(t)
	defer srv.Close()

	l := launcher.New().Bin(bin).Headless(true).NoSandbox(true)
	controlURL, err := l.Launch()
	if err != nil {
		t.Skipf("启动浏览器失败: %v", err)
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

	p := New(platform.Deps{})
	p.WriteURL = srv.URL + "/write"
	article := &platform.Article{ID: 3, Title: "GEO 发布链路测试标题", Content: "一段正文。"}
	account := &platform.Account{ID: 3, PlatformCode: Code, AccountName: "pub"}

	checkpointCalls := 0
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		BeforeFinalSubmit: func(step, state string) error {
			checkpointCalls++
			wantStep, wantState := "提交知乎最终发布", "final_submit_started"
			if checkpointCalls == 2 {
				wantStep, wantState = "确认知乎最终发布", "final_submit_continuation"
			}
			if step != wantStep || state != wantState {
				t.Fatalf("checkpoint payload=(%q,%q)", step, state)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("真发(假站)Run 失败: %v", err)
	}
	if checkpointCalls != 2 {
		t.Fatalf("checkpoint calls=%d, want 2", checkpointCalls)
	}
	if res.URL != "https://zhuanlan.zhihu.com/p/1234567890" || res.PlatformPostID != "1234567890" {
		t.Errorf("发布链接/ID 不对: URL=%q ID=%q", res.URL, res.PlatformPostID)
	}
	if info, infoErr := page.Info(); infoErr != nil || !strings.Contains(info.URL, "confirmClicks=1") {
		got := ""
		if info != nil {
			got = info.URL
		}
		t.Fatalf("确认点击不是严格一次: url=%q err=%v", got, infoErr)
	}
	t.Logf("✅ 知乎发布链路通过: URL=%s ID=%s", res.URL, res.PlatformPostID)
}

// TestZhihuRun_PlainMode 验证退化的纯文本模式:零 markdown 字面泄漏 + 插图照常上传。
func TestZhihuRun_PlainMode(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	srv := startEditorServer(t)
	defer srv.Close()

	l := launcher.New().Bin(bin).Headless(true).NoSandbox(true)
	controlURL, err := l.Launch()
	if err != nil {
		t.Skipf("启动浏览器失败: %v", err)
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

	p := New(platform.Deps{})
	p.WriteURL = srv.URL + "/write"
	p.BodyMode = bodyModePlain // 纯文本模式
	// 不依赖网络:正文用纯文字 + 内嵌一行无法 resolve 的图(应被静默跳过,不留字面)。
	article := &platform.Article{
		ID:      2,
		Title:   "GEO 纯文本模式测试标题",
		Content: "# 一级标题\n\n## 二级标题\n\n**加粗**的正文,以及[链接](https://x)。\n\n![跳过的图](/uploads/none.png)\n\n结尾段。",
	}
	account := &platform.Account{ID: 2, PlatformCode: Code, AccountName: "plain"}

	// dry-run:填完到发布前停,编辑器还在,可断言正文无 markdown 字面。
	if _, err := p.Run(ctx, page, account, article, platform.PublishOpts{DryRun: true}); err != nil {
		t.Fatalf("plain 模式 Run 失败: %v", err)
	}
	bodyText := evalStr(t, page, `document.querySelector('.public-DraftEditor-content').innerText`)
	for _, bad := range []string{"##", "**", "![", "](http"} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("plain 模式正文漏出 markdown 字面 %q: %.120q", bad, bodyText)
		}
	}
	for _, must := range []string{"二级标题", "加粗", "链接", "结尾段"} {
		if !strings.Contains(bodyText, must) {
			t.Errorf("plain 模式丢了实义内容 %q: %.160q", must, bodyText)
		}
	}
	t.Logf("✅ 知乎 plain 模式通过(零 markdown 字面): %.80q", bodyText)
}

// ── 测试辅助 ────────────────────────────────────────────────────────────

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/write" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeEditorHTML))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/p/") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body><h1>已发布</h1></body></html>`))
			return
		}
		http.NotFound(w, r)
	}))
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
