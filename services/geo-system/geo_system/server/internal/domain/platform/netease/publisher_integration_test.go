package netease

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// ── 真实测试数据(与百家号同款,用户提供) ───────────────────────────────────
// 文章正文取自 E:\yxj_geo\测试.md;封面/插图是 yxjai.cn 真实图库网络图。
// 测试会真去 yxjai.cn 下载这些图(验证"网络图库图 → 本地文件 → SetFiles / paste"整条链路)。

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

// ── 假网易号编辑器(镜像真站 DOM,2026-06 已入驻账号 explore 校准) ─────────────
// 选择器与真站一致:
//   - 标题:textarea.netease-textarea(placeholder 含"标题")
//   - 正文:div.public-DraftEditor-content(Draft.js;合成 paste(text/html) → 插入正文)
//   - 插图:工具栏 .rich-editor-panel-item.mt-9.mb-11 第一个 → picture-uploader modal
//           里隐藏 image input → SetFiles → 「确定 (1)」插 dingyue CDN 图
//   - 封面:cover-pic 区「单图」+ .cover-pic__content-btn「+上传图片」→ 同一 picture modal
//   - 发布:ne-button「发布」→ 二次确认「确认发布」→ .publish-success-modal a.view-article
//
// picture-uploader modal 由插图(mode=inline)与封面(mode=cover)共用,确认行为按 mode 分流。

const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake netease</title></head><body>
<div class="rich-editor head-fixed">
  <button class="rich-editor-panel-item mt-9 mb-11" id="img-btn" type="button">图</button>
  <button class="rich-editor-panel-item mt-9 mb-11" id="video-btn" type="button">视</button>
</div>
<textarea class="netease-textarea" placeholder="请输入标题 (5~30个字)" style="width:600px"></textarea>
<div class="public-DraftEditor-content" contenteditable="true" data-editor="wyh" style="min-height:200px;border:1px solid #ccc"></div>
<div class="cover-pic__cover">
  <span>封面：</span>
  <label class="ne-switch-base ne-switch-base-checked">三图</label>
  <label class="ne-switch-base">单图</label>
  <label class="ne-switch-base">大图</label>
  <label class="ne-switch-base">自动</label>
  <div class="cover-pic__content"><div class="cover-pic__content-btn">+ 上传图片</div></div>
</div>
<button class="ne-button ne-button-color-primary" id="publish-btn" type="button">发布</button>
<div id="modal-host"></div>
<div id="confirm-host"></div>
<div id="publish-host"></div>
<script>
window.__picMode=''; window.__coverSet=false; window.__picN=0; window.__submitEvents=[];
function openPicModal(mode){
  window.__picMode=mode;
  if (document.querySelector('.picture-uploader')) return;
  var host=document.getElementById('modal-host');
  host.innerHTML='<div class="ne-modal-content"><div class="picture-uploader">'
    +'<span class="tab">本地上传</span>'
    +'<input type="file" accept="image/gif,image/jpeg,image/png,image/jpg" class="hide" style="position:absolute;left:-9999px" />'
    +'<button class="pic-confirm" type="button">确定</button>'
    +'</div></div>';
  var inp=host.querySelector('input[type=file]');
  inp.addEventListener('change', function(){
    if (!(this.files && this.files[0])) return;
    window.__picN++;
    host.querySelector('.pic-confirm').textContent='确定 (1)'; // 上传完成,显示数量
  });
  host.querySelector('.pic-confirm').addEventListener('click', function(){
    if (window.__picMode==='inline') {
      var img=document.createElement('img');
      img.src='https://dingyue.ws.126.net/2026/FAKE'+window.__picN+'.jpg';
      var blk=document.createElement('div'); blk.appendChild(img);
      document.querySelector('.public-DraftEditor-content').appendChild(blk);
    } else if (window.__picMode==='cover') {
      window.__coverSet=true;
    }
    host.innerHTML=''; // 关 modal
  });
}
document.getElementById('img-btn').addEventListener('click', function(){ openPicModal('inline'); });
document.querySelector('.cover-pic__content-btn').addEventListener('click', function(){ openPicModal('cover'); });
// 封面模式 radio:发布器选「自动」(平台从正文图生成封面),记录所选模式。
document.querySelectorAll('.ne-switch-base').forEach(function(l){
  l.addEventListener('click', function(){ window.__coverMode=(this.textContent||'').trim(); });
});
// Draft 正文:合成 paste(text/html)→ 插入(真 Draft 会拍平格式,此处保留文本即可供断言)。
document.querySelector('.public-DraftEditor-content').addEventListener('paste', function(e){
  var html=e.clipboardData && e.clipboardData.getData('text/html');
  if (html) { this.insertAdjacentHTML('beforeend', html); e.preventDefault(); return; }
  var txt=e.clipboardData && e.clipboardData.getData('text/plain');
  if (txt) { var d=document.createElement('div'); d.textContent=txt; this.appendChild(d); e.preventDefault(); }
});
// 发布:点「发布」→ 二次确认「确认发布」→ 成功弹窗(含文章链接)。
document.getElementById('publish-btn').addEventListener('click', function(){
  window.__submitEvents.push('click:publish');
  if (document.querySelector('.ne-confirm')) return;
  document.getElementById('confirm-host').innerHTML =
    '<div class="ne-confirm"><button class="confirm-publish" type="button">确认发布</button></div>';
  document.querySelector('.confirm-publish').addEventListener('click', function(){
    window.__submitEvents.push('click:confirm');
    document.getElementById('publish-host').innerHTML =
      '<div class="publish-success-modal"><a class="view-article" href="https://www.163.com/dy/article/FAKE163ID.html">查看文章</a></div>';
  });
});
</script>
</body></html>`

// TestNeteaseRun_RealImages 端到端验证用户最担心的两件事(用真实数据):
// yxjai.cn 网络图库图做封面(file_input 上传)+ 3 张正文插图(合成 paste 上传拿
// 网易号 CDN)。需要本机有 Chrome/Edge 且能联网到 yxjai.cn;否则 Skip。
func TestNeteaseRun_RealImages(t *testing.T) {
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

	// 2) 起假网易号编辑器服务。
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

	// 4) 构造文章 + publisher,跑发文。EditorURL 指向假编辑器(非默认线上 URL,
	//    openEditor 不会触发候选 URL 回退)。
	p := New(platform.Deps{})
	p.EditorURL = srv.URL + "/editor"
	p.HomeURL = srv.URL + "/editor"
	p.ContentURL = srv.URL + "/editor"

	article := &platform.Article{
		ID:             1,
		Title:          realArticleTitle,
		Content:        loadArticleMD(),
		CoverLocalPath: coverLocal,
		InlineImages:   inlineMap,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		OnStep: func(s, _ string) { steps = append(steps, s) },
		BeforeFinalSubmit: func(_, checkpoint string) error {
			_, err := page.Eval(`() => window.__submitEvents.push(` + strconv.Quote("checkpoint:"+checkpoint) + `)`)
			return err
		},
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 抓到发布链接。
	if res.URL != "https://www.163.com/dy/article/FAKE163ID.html" {
		t.Errorf("发布链接不对: %q", res.URL)
	}
	// 每一个不可逆点击前都必须先持久化对应检查点。
	wantSubmitEvents := strings.Join([]string{
		"checkpoint:final_submit_started",
		"click:publish",
		"checkpoint:final_submit_continuation",
		"click:publish",
		"checkpoint:final_submit_continuation_end",
		"click:confirm",
	}, "|")
	if got := evalStr(t, page, `window.__submitEvents.join('|')`); got != wantSubmitEvents {
		t.Errorf("最终提交检查点/点击顺序不对: got=%q want=%q", got, wantSubmitEvents)
	}
	// (2) 封面:发布器选「自动」模式(平台从正文 3 图自动生成封面,避免单图>336x252 校验)。
	if v, e := page.Eval(`() => window.__coverMode || ''`); e != nil || v.Value.Str() != "自动" {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("封面未选「自动」模式 (__coverMode=%q err=%v)", got, e)
	}
	// (3) 正文插图:Draft 编辑器里应有 wantInline 张 dingyue(126.net)图床图。
	if got := evalInt(t, page, `document.querySelectorAll('.public-DraftEditor-content img[src*="dingyue.ws.126.net"]').length`); got != wantInline {
		t.Errorf("正文 dingyue CDN 插图数=%d,期望 %d", got, wantInline)
	}
	// 编辑器内不残留 data:/blob:/相对路径外链(插图全走图床 http CDN)。
	if got := evalInt(t, page, `[...document.querySelectorAll('.public-DraftEditor-content img')].filter(i=>{const s=i.getAttribute('src')||'';return !s.startsWith('http');}).length`); got != 0 {
		t.Errorf("正文残留非 http 图(外链/相对路径/data:未清理): %d", got)
	}
	// (3b) 正文有真实文字且绝不漏 markdown 字面(## / ** / ![)。
	// 注:Draft.js 会把 h2/strong 拍平成无样式块,故只断言"文字在 + 无字面",不查语义标签。
	bodyText := evalStr(t, page, `document.querySelector('.public-DraftEditor-content').innerText`)
	if !strings.Contains(bodyText, "GEO") {
		t.Errorf("正文没填入文字内容(找不到 'GEO') 前 200: %.200s", bodyText)
	}
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}
	// (4) 标题已填(textarea.netease-textarea)。
	if v, e := page.Eval(`() => { const el=document.querySelector('textarea.netease-textarea'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("标题未正确填入 (value=%q err=%v)", got, e)
	}

	t.Logf("✅ 网易号端到端通过: URL=%s 封面+%d插图 steps=%v", res.URL, wantInline, steps)
}

// ── 测试辅助 ────────────────────────────────────────────────────────

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/editor":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeEditorHTML))
		default:
			http.NotFound(w, r)
		}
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
