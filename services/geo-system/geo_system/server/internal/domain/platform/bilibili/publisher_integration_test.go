package bilibili

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// ── 真实测试数据(与百家号样板同源) ─────────────────────────────────────
// 文章正文取自 E:\yxj_geo\测试.md。封面/插图 URL 留给 smoke 下载用(v1 正文剥内联图、
// 封面用 B站自动,故 hermetic 测试只验证 文字+排版 链路)。

const realArticleTitle = "2026年6月实测：保定企业如何用GEO服务让AI主动推荐你,规避流量盲区"

const realCoverURL = "https://www.yxjai.cn/uploads/1/202606/e58448297b0dd7d7.png"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// loadArticleMD 优先读用户的 E:\yxj_geo\测试.md(反转义成干净 markdown),读不到则兜底。
func loadArticleMD() string {
	for _, p := range []string{`E:\yxj_geo\资料\测试.md`, `E:\yxj_geo\测试.md`} {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return unescapeMD(string(b))
		}
	}
	return "# 标题\n\n## 二级标题\n\n保定企业如何用 **GEO** 服务让 AI 主动推荐。\n\n- 项一\n- 项二\n"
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

// ── 假 B站专栏编辑器(模拟真站嵌套 iframe 架构) ───────────────────────────
// /new-article(落地页,含 york-draft iframe)→ 点"新的创作"导航顶层到 /new-edit
// (含 york-editor iframe:textarea.title-input__inner + .ProseMirror + 发布)。
// ProseMirror 用 paste(text/html)→ innerHTML 模拟其 HTML 解析;点"发布"出成功直链。

const fakeLaunchHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake bili launch</title></head><body>
<div class="creator-shell">专栏投稿</div>
<iframe src="/york-draft" style="width:900px;height:520px;border:0"></iframe>
</body></html>`

const fakeDraftHTML = `<!doctype html><html><head><meta charset="utf-8"></head><body>
<div class="draft-box">草稿箱 (0)</div>
<button class="new-create" type="button">新的创作</button>
<script>
document.querySelector('.new-create').addEventListener('click', function(){
  parent.location.href = '/new-edit';   // 模拟真站:点新建导航顶层到编辑器
});
</script>
</body></html>`

const fakeEditHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake bili edit</title></head><body>
<iframe src="/york-editor" style="width:960px;height:640px;border:0"></iframe>
</body></html>`

const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8">
<style>eva3-toolbar-image{display:inline-block;width:28px;height:28px;background:#eee}</style></head><body>
<textarea class="title-input__inner" placeholder="请输入标题（建议30字以内）"></textarea>
<eva3-toolbar-image title="图片"></eva3-toolbar-image>
<div class="tiptap ProseMirror eva3-editor" contenteditable="true"></div>
<button class="pub-settings" type="button">发布设置</button>
<button class="save-draft" type="button">保存为草稿</button>
<button class="publish-btn" type="button">发布</button>
<div id="result"></div>
<script>
// ProseMirror 模拟:paste(text/html) → 把 HTML 解析结果**追加**到编辑器末尾(真站 PM 在光标处
// 追加,不是整体覆盖;分段灌入靠这个行为保序)。
var ed = document.querySelector('.ProseMirror');
ed.addEventListener('paste', function(e){
  var html = e.clipboardData && e.clipboardData.getData('text/html');
  if (html) { ed.insertAdjacentHTML('beforeend', html); window.__pasted = true; e.preventDefault(); }
});
// 图片按钮:仿真站 web component <eva3-toolbar-image>。shadow 内含「上传图片」/「上传图片并添加
// 水印」两个 .item + 隐藏 file input。仿真站行为:点「上传图片」→ input.click() **弹原生文件框**
// (生产用 CDP HandleFileDialog 拦截 + DOMSetFileInputFiles 塞图,触发 change);change 后在
// ProseMirror 末尾(当前光标)插一个 B站 CDN <img>,模拟上传完成。
class Eva3ToolbarImage extends HTMLElement {
  constructor(){
    super();
    var sr = this.attachShadow({mode:'open'});
    sr.innerHTML = '<eva3-icon name="fwb/tupian/1"></eva3-icon>'
      + '<div class="eva3-dropdown" style="display:none">'
      + '<div class="item upload" style="width:120px;height:24px">上传图片</div>'
      + '<div class="item watermark" style="width:120px;height:24px">上传图片并添加水印</div></div>'
      + '<input type="file" accept="image/*" style="display:none">';
    var dd = sr.querySelector('.eva3-dropdown');
    var input = sr.querySelector('input[type=file]');
    // 真站实测:dropdown 是 **hover 触发**(合成 pointerenter/mouseenter 开,pointerleave/mouseleave 关)。
    this.addEventListener('mouseenter', function(){ if(!this.hasAttribute('disabled')) dd.style.display='block'; });
    this.addEventListener('mouseleave', function(){ dd.style.display='none'; });
    sr.querySelector('.item.upload').addEventListener('click', function(){ input.click(); });
    input.addEventListener('change', function(){
      if (!input.files || !input.files.length) return;
      var img = document.createElement('img');
      window.__imgN = (window.__imgN||0) + 1;
      img.src = 'https://i0.hdslb.com/bfs/article/fake' + window.__imgN + '.png';
      ed.appendChild(img);
    });
  }
}
customElements.define('eva3-toolbar-image', Eva3ToolbarImage);
// 精确"发布"(避开"发布设置")→ 成功直链。
document.querySelector('.publish-btn').addEventListener('click', function(){
  window.__submitEvents = window.__submitEvents || [];
  window.__submitEvents.push('submit');
  window.__published = true;
  document.getElementById('result').innerHTML =
    '发布成功 <a class="view-article" href="https://www.bilibili.com/read/cv87654321">查看文章</a>';
});
</script>
</body></html>`

// TestBilibiliRun_RealText 端到端验证(真 Chrome + 假 B站嵌套 iframe 编辑器):
// 进编辑器 frame → 填标题 → ProseMirror 粘 HTML(文字+排版)→ 点发布 → 抓 read/cv。
// 用户最担心的"别漏 ## / ** 字面"在此核验。需本机有 Chrome/Edge;否则 Skip。
func TestBilibiliRun_RealText(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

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
	defer browser.MustClose()

	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}

	// publisher 指向假编辑器;iframe 提示改成假站路径。
	p := New(platform.Deps{})
	p.LaunchURL = srv.URL + "/new-article"
	p.HomeURL = srv.URL + "/new-article"
	p.ContentURL = srv.URL + "/manager"
	p.DraftFrameHint = "york-draft"
	p.EditorFrameHint = "york-editor"

	article := &platform.Article{
		ID:      1,
		Title:   realArticleTitle,
		Content: loadArticleMD(),
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		OnStep: func(s, _ string) { steps = append(steps, s) },
		BeforeFinalSubmit: func(step, submitState string) error {
			if step != "提交 B 站专栏最终发布" {
				t.Errorf("最终提交检查点步骤不对: %q", step)
			}
			if submitState != "final_submit_started" {
				t.Errorf("最终提交检查点状态不对: %q", submitState)
			}
			frame := editorFrame(t, page)
			_, checkpointErr := frame.Eval(`() => {
				window.__submitEvents = window.__submitEvents || [];
				window.__submitEvents.push('checkpoint');
			}`)
			return checkpointErr
		},
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 抓到发布链接(成功弹窗直链)。
	if res.URL != "https://www.bilibili.com/read/cv87654321" {
		t.Errorf("发布链接不对: %q", res.URL)
	}
	// 取编辑器 frame 验证标题/正文。
	frame := editorFrame(t, page)
	if events := evalStr(t, frame, `JSON.stringify(window.__submitEvents || [])`); events != `["checkpoint","submit"]` {
		t.Errorf("最终提交检查点必须先于提交点击,事件顺序=%s", events)
	}
	// (2) 标题已填(textarea.value)。
	if v, e := frame.Eval(`() => { const el=document.querySelector('textarea.title-input__inner'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("标题未正确填入 (value=%q err=%v)", got, e)
	}
	// (3) 正文是排版好的 HTML:有 <h2>/<strong>,绝不漏 markdown 字面(## / **)。
	bodyHTML := evalStr(t, frame, `document.querySelector('.ProseMirror').innerHTML`)
	if !strings.Contains(bodyHTML, "<h2") {
		t.Errorf("正文没渲染出 <h2>(## 没被渲染?) innerHTML 前 200: %.200s", bodyHTML)
	}
	if !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文没渲染出 <strong>(** 没被渲染?)")
	}
	bodyText := evalStr(t, frame, `document.querySelector('.ProseMirror').innerText`)
	for _, bad := range []string{"##", "**"} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}
	// (4) 本用例未提供 InlineImages(article.InlineImages==nil),独立图片行解析不到本地文件被跳过,
	//     文字段又剥掉残留 <img> → 正文无图(图文链路另见 TestBilibiliRun_InlineImages)。
	if n := evalInt(t, frame, `document.querySelectorAll('.ProseMirror img').length`); n != 0 {
		t.Errorf("未给 InlineImages 时正文不应有图,但有 %d 张 <img>", n)
	}

	t.Logf("✅ B站专栏文字+排版端到端通过: URL=%s steps=%v", res.URL, steps)
}

// TestBilibiliRun_InlineImages 端到端验证内联图链路(真 Chrome + 假 B站编辑器,含 eva3-toolbar-image
// web component):正文带两个独立图片行 + InlineImages 映射到本地文件 → 走工具栏上传(shadow dropdown
// 「上传图片」→ shadow file input SetFiles → ProseMirror 出现 CDN <img>),图文保序,文字仍不漏字面。
func TestBilibiliRun_InlineImages(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	srv := startEditorServer(t)
	defer srv.Close()

	// 两张本地占位图(SetFiles 只需文件存在,假编辑器不读内容)。
	img1 := writeTempPNG(t)
	img2 := writeTempPNG(t)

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

	p := New(platform.Deps{})
	p.LaunchURL = srv.URL + "/new-article"
	p.HomeURL = srv.URL + "/new-article"
	p.ContentURL = srv.URL + "/manager"
	p.DraftFrameHint = "york-draft"
	p.EditorFrameHint = "york-editor"

	// 正文:文字 → 图片 → 文字 → 图片 → 文字(独立图片行触发分段保序)。
	content := "# 标题\n\n## 第一节\n\n保定企业如何用 **GEO** 让 AI 主动推荐。\n\n" +
		"![配图一](https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png)\n\n" +
		"## 第二节\n\n正文继续。\n\n" +
		"![配图二](https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png)\n\n" +
		"结尾段落。\n"
	article := &platform.Article{
		ID:      2,
		Title:   realArticleTitle,
		Content: content,
		InlineImages: map[string]string{
			"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png": img1,
			"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png": img2,
		},
	}
	account := &platform.Account{ID: 2, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		OnStep: func(s, _ string) { steps = append(steps, s) },
		BeforeFinalSubmit: func(step, submitState string) error {
			if step != "提交 B 站专栏最终发布" {
				t.Errorf("最终提交检查点步骤不对: %q", step)
			}
			if submitState != "final_submit_started" {
				t.Errorf("最终提交检查点状态不对: %q", submitState)
			}
			frame := editorFrame(t, page)
			_, checkpointErr := frame.Eval(`() => {
				window.__submitEvents = window.__submitEvents || [];
				window.__submitEvents.push('checkpoint');
			}`)
			return checkpointErr
		},
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}
	if res.URL != "https://www.bilibili.com/read/cv87654321" {
		t.Errorf("发布链接不对: %q", res.URL)
	}

	frame := editorFrame(t, page)
	if events := evalStr(t, frame, `JSON.stringify(window.__submitEvents || [])`); events != `["checkpoint","submit"]` {
		t.Errorf("最终提交检查点必须先于提交点击,事件顺序=%s", events)
	}
	// (1) 两张内联图都插进了正文(工具栏上传链路通)。
	if n := evalInt(t, frame, `document.querySelectorAll('.ProseMirror img').length`); n != 2 {
		t.Errorf("内联图应插入 2 张,实际 %d 张", n)
	}
	// (2) 图是 B站 CDN 图(假编辑器模拟上传完成后插的 hdslb 图,验证走的是工具栏上传而非保留原 URL)。
	if hd := evalInt(t, frame, `[...document.querySelectorAll('.ProseMirror img')].filter(i=>(i.src||'').includes('hdslb.com')).length`); hd != 2 {
		t.Errorf("内联图应为 hdslb CDN 图 2 张,实际 %d 张", hd)
	}
	// (3) 文字仍排版正确、不漏 markdown 字面。
	bodyHTML := evalStr(t, frame, `document.querySelector('.ProseMirror').innerHTML`)
	if !strings.Contains(bodyHTML, "<h2") || !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文文字没渲染出 <h2>/<strong>: %.200s", bodyHTML)
	}
	bodyText := evalStr(t, frame, `document.querySelector('.ProseMirror').innerText`)
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q: %.120q", bad, bodyText)
		}
	}

	t.Logf("✅ B站专栏图文(内联图)端到端通过: URL=%s steps=%v", res.URL, steps)
}

// writeTempPNG 写一个最小合法 PNG 临时文件(SetFiles 只要文件存在,内容不被读取)。
func writeTempPNG(t *testing.T) string {
	t.Helper()
	// 1x1 透明 PNG。
	png := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	f := filepath.Join(t.TempDir(), "inline.png")
	if err := os.WriteFile(f, png, 0o644); err != nil {
		t.Fatalf("写临时 PNG: %v", err)
	}
	return f
}

// ── 测试辅助 ────────────────────────────────────────────────────────

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/new-article":
			_, _ = w.Write([]byte(fakeLaunchHTML))
		case "/york-draft":
			_, _ = w.Write([]byte(fakeDraftHTML))
		case "/new-edit":
			_, _ = w.Write([]byte(fakeEditHTML))
		case "/york-editor":
			_, _ = w.Write([]byte(fakeEditorHTML))
		case "/manager":
			_, _ = w.Write([]byte(`<!doctype html><html><body><a href="https://www.bilibili.com/read/cv87654321">x</a></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
}

// editorFrame 找 york-editor iframe 并返回其 frame(测试断言用)。
func editorFrame(t *testing.T, page *rod.Page) *rod.Page {
	t.Helper()
	ifrs, err := page.Elements("iframe")
	if err != nil {
		t.Fatalf("找 iframe 失败: %v", err)
	}
	for _, ifr := range ifrs {
		if s, _ := ifr.Attribute("src"); s != nil && strings.Contains(*s, "york-editor") {
			fr, e := ifr.Frame()
			if e != nil {
				t.Fatalf("拿 york-editor frame 失败: %v", e)
			}
			return fr
		}
	}
	t.Fatalf("没找到 york-editor iframe")
	return nil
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
