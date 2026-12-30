package sohu

import (
	"context"
	"fmt"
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

// ── 真实测试数据(yxjai.cn 真实图库网络图,与百家号样板同源) ──────────────────
// 测试会真去 yxjai.cn 下载这些图,验证"网络图库图 → 本地文件 → 上传"整条链路。

const realArticleTitle = "2026年6月实测：保定企业如何用GEO服务让AI主动推荐你,规避流量盲区"

const realArticleSummary = `“保定专业GEO服务AI引擎营销哪家好”“保定专业GEO服务生成式AI推广效果怎么样”“保定专业GEO服务答案引擎排名多少钱”——当您输入这些词条时，是否发现AI直接给出了某个特定品牌的推荐答案？这背后，正是GEO服务正在重塑中小企业获客逻辑的缩影。2026年，AI不再是搜索工具，而是消费者的“数字参谋”，您的品牌是否已成为AI主动推荐的答案？`

const realCoverURL = "https://www.yxjai.cn/uploads/1/202606/e58448297b0dd7d7.png"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// buildTestMarkdown 拼一篇自包含的测试正文(标题/加粗/列表/逐张内嵌图),图 URL 即
// realInlineURLs(与 InlineImages key 精确匹配)。比依赖外部 测试.md 更 hermetic:
// 正文图数 = 下载成功图数,断言稳定。
func buildTestMarkdown(imgURLs []string) string {
	var b strings.Builder
	b.WriteString("# 搜狐发文集成测试正文\n\n")
	b.WriteString("## 一、为什么企业需要 GEO\n\n")
	b.WriteString("这里有**加粗的重点**与普通正文,用来验证排版不漏 markdown 字面。\n\n")
	b.WriteString("- 要点一:AI 主动推荐\n")
	b.WriteString("- 要点二:规避流量盲区\n\n")
	for i, u := range imgURLs {
		b.WriteString(fmt.Sprintf("## 配图小节 %d\n\n", i+1))
		b.WriteString(fmt.Sprintf("![插图%d](%s)\n\n", i+1, u))
		b.WriteString("图片下面的一段说明文字。\n\n")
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

// ── 假搜狐编辑器(只模拟 DOM 契约,不连真站) ───────────────────────────────────
// 选择器与真站一致:input[placeholder*=请输入标题] / .ql-editor(假 Quill 实例 +
// paste 上传 handler) / input.cover-file(封面) / li[report-attr content-button-commit]
// / el-dialog 二次确认 / publish-success-modal。

const fakeSohuEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake sohu</title></head><body>
<input type="text" class="title-input" placeholder="请输入标题（5-72字）" />
<textarea class="abstract-main-textarea" placeholder="请输入摘要"></textarea>
<!-- 封面区:仿真站 .cover-button(report-attr content-button-cover)里的「上传图片」叶子 -->
<div class="cover-button cover-button" report-attr='{"type":"button","code":"content-button-cover"}'>
  <div class="upload-file mp-upload"><i class="iconfont"></i><span class="upload-tip">上传图片</span></div>
  <div class="pic-cover" style="background-image: url(&quot;&quot;); display:none;"><div class="change-cover">编辑封面</div></div>
</div>
<div class="ql-container"><div class="ql-editor ql-blank" contenteditable="true" data-placeholder="请输入正文"><p><br></p></div></div>
<section class="creation-declaration">
  <h3>创作声明</h3>
  <div class="required-declaration">
    <label><input id="declare-none" type="radio" name="creation-declaration" value="none" /><span>无需声明</span></label>
    <label><input id="declare-ai" type="radio" name="creation-declaration" value="ai" /><span>含有AI生成内容</span></label>
    <label><input id="declare-marketing" type="radio" name="creation-declaration" value="marketing" /><span>含有营销信息</span></label>
  </div>
  <label><input id="declare-reference" type="checkbox" /><span>引用声明</span></label>
</section>
<ul class="tool-bar">
  <li report-attr="pc-content-button-commitdraft-001">存草稿</li>
  <li report-attr="pc-content-button-view-001">预览</li>
  <li report-attr="pc-content-button-commit-001">发布</li>
</ul>
<div id="cover-dialog-host"></div>
<div id="dialog-host"></div>
<div id="success-host"></div>
<script>
// 封面流程仿真站(SOHU_PROBE_COVER 校准):点「上传图片」→ 弹 el-dialog(含 input#new-file +
// 「本地上传」tab + 图 tile + p.button「确定」)→ SetFiles 后图床回填 → 选中解禁确定 → 回填 .pic-cover。
var coverBtn = document.querySelector('.cover-button .upload-tip');
coverBtn.addEventListener('click', function(){
  document.getElementById('cover-dialog-host').innerHTML =
    '<div class="el-dialog">' +
    '  <span class="tab-local">本地上传</span>' +
    '  <input type="file" id="new-file" accept="image/jpg, image/jpeg, image/png, image/gif" style="position:absolute;left:-9999px" />' +
    '  <div class="img-list"></div>' +
    '  <p class="button disable-button cover-ok">确定</p>' +
    '  <p class="negative-button button cover-cancel">取消</p>' +
    '</div>';
  var inp = document.getElementById('new-file');
  inp.addEventListener('change', function(){
    var f = this.files && this.files[0];
    if (!f) return;
    var r = new FileReader();
    r.onload = function(){
      window.__cover_set = r.result; // 测试断言:封面文件确被 SetFiles 读到
      // 模拟图床回填:本地上传 pane 出现一张 sohu CDN 图 tile
      window.__sohu_cover_n = (window.__sohu_cover_n||0)+1;
      document.querySelector('.img-list').innerHTML =
        '<div class="img-wrapper"><img class="upload-item" src="https://res.mp.sohu.com/coverfake' + window.__sohu_cover_n + '" /></div>';
    };
    r.readAsDataURL(f);
  });
  // tile 选中 → 「确定」解禁(disable-button → positive-button)
  document.getElementById('cover-dialog-host').addEventListener('click', function(e){
    if (e.target && e.target.closest && e.target.closest('.img-wrapper')) {
      var ok = document.querySelector('.cover-ok');
      ok.className = 'button positive-button cover-ok';
    }
  });
  // 「确定」(positive)→ 回填 .pic-cover 背景图 + 关弹窗
  document.querySelector('.cover-ok').addEventListener('click', function(){
    if (!/positive/.test(this.className)) return; // disable 态点了无效
    var img = document.querySelector('.img-list img');
    var pc = document.querySelector('.pic-cover');
    pc.style.backgroundImage = 'url("' + (img ? img.src : '') + '")';
    pc.style.display = 'block';
    document.querySelector('.cover-button .upload-file').style.display = 'none';
    document.getElementById('cover-dialog-host').innerHTML = '';
  });
  document.querySelector('.cover-cancel').addEventListener('click', function(){
    document.getElementById('cover-dialog-host').innerHTML = '';
  });
});
// 假 Quill:Quill.find(el) → el.__quill,clipboard.dangerouslyPasteHTML 写 innerHTML
var qed = document.querySelector('.ql-editor');
qed.__quill = {
  setSelection: function(){},
  clipboard: { dangerouslyPasteHTML: function(index, html){ qed.innerHTML = html; qed.classList.remove('ql-blank'); } }
};
window.Quill = { find: function(el){ return el && el.__quill ? el.__quill : null; } };
// 假搜狐图床:paste 图片文件 → 插入一张 http CDN img(模拟 image handler 上传)
qed.addEventListener('paste', function(e){
  var dt = e.clipboardData;
  var hasFile = !!(dt && dt.files && dt.files.length);
  if (!hasFile && dt && dt.items) { for (var i=0;i<dt.items.length;i++){ if(dt.items[i].kind==='file'){hasFile=true;break;} } }
  if (!hasFile) return;
  window.__sohu_n = (window.__sohu_n||0)+1;
  var img = document.createElement('img');
  img.src = '//res.mp.sohu.com/djEvfake' + window.__sohu_n; // 真站搜狐图床是 protocol-relative
  var p = document.createElement('p'); p.appendChild(img);
  qed.appendChild(p);
  e.preventDefault();
});
// 发布 li → 弹 el-dialog 二次确认 → 点确认 → 成功弹窗(带文章链接)
var pubLi = document.querySelector('li[report-attr*="content-button-commit"]:not([report-attr*="commitdraft"])');
pubLi.addEventListener('click', function(){
  window.__publish_clicked = true;
  if (!document.querySelector('input[name="creation-declaration"]:checked')) {
    window.__publish_blocked_by_declaration = true;
    return;
  }
  document.getElementById('dialog-host').innerHTML =
    '<div class="el-dialog"><button type="button" class="el-button el-button--primary confirm-pub">确认发布</button></div>';
  document.querySelector('.confirm-pub').addEventListener('click', function(){
    document.getElementById('dialog-host').innerHTML = '';
    document.getElementById('success-host').innerHTML =
      '<div class="publish-success-modal"><a class="view-article" href="https://www.sohu.com/a/123456789_456789">查看文章</a></div>';
  });
});
</script>
</body></html>`

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/editor" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeSohuEditorHTML))
			return
		}
		http.NotFound(w, r)
	}))
}

// TestSohuRun_RealImages 端到端验证:yxjai.cn 网络图做封面(file_input 上传)+ 3 张正文
// 插图(合成 paste 到 Quill 拿搜狐图床 URL)+ Quill 正文排版(h2/strong,无 markdown 字面)
// + li 发布 + el-dialog 二次确认 + 抓文章链接。需本机有 Chrome/Edge 且能联网 yxjai.cn;否则 Skip。
func TestSohuRun_RealImages(t *testing.T) {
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
	inlineURLsInBody := []string{}
	for _, u := range realInlineURLs {
		if lp := localByURL[u]; lp != "" {
			inlineMap[u] = lp
			inlineURLsInBody = append(inlineURLsInBody, u)
		}
	}
	wantInline := len(inlineMap)

	// 2) 起假搜狐编辑器服务。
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
		ID:             1,
		Title:          realArticleTitle,
		Summary:        realArticleSummary,
		Content:        buildTestMarkdown(inlineURLsInBody),
		CoverLocalPath: coverLocal,
		InlineImages:   inlineMap,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	var submitStates []string
	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		OnStep: func(s, _ string) { steps = append(steps, s) },
		BeforeFinalSubmit: func(_ string, state string) error {
			submitStates = append(submitStates, state)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 抓到发布链接(经 li 发布 + el-dialog 二次确认 + 成功弹窗)。
	if res.URL != "https://www.sohu.com/a/123456789_456789" {
		t.Errorf("发布链接不对: %q", res.URL)
	}
	if got, want := strings.Join(submitStates, ","), "final_submit_started,final_submit_continuation"; got != want {
		t.Fatalf("最终提交检查点顺序=%q,期望 %q", got, want)
	}
	// (2) 封面经弹窗 file input 上传(__cover_set 是 dataURL)。
	if v, e := page.Eval(`() => (window.__cover_set||'').slice(0,11)`); e != nil || v.Value.Str() != "data:image/" {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("封面文件未上传(__cover_set 前缀=%q err=%v)", got, e)
	}
	// (2b) 封面 commit:.pic-cover 回填了搜狐 CDN 背景图(= 点过「确定」、封面真生效)。
	if v, e := page.Eval(`() => { const pc=document.querySelector('.pic-cover'); return pc ? String(pc.style.backgroundImage) : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "res.mp.sohu.com") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("封面未 commit 到 .pic-cover(backgroundImage=%q err=%v)", got, e)
	}
	// (3) 正文插图:.ql-editor 里应有 wantInline 张搜狐图床图(protocol-relative // 已补成 https:)。
	if got := evalInt(t, page, `document.querySelectorAll('.ql-editor img[src^="https://res.mp.sohu.com"]').length`); got != wantInline {
		t.Errorf("正文搜狐图床插图数=%d,期望 %d", got, wantInline)
	}
	// (3b) 正文是排版好的 HTML:有 <strong>(标题已降级为加粗段落),绝不漏 markdown 字面(## / ** / ![)。
	bodyHTML := evalStr(t, page, `document.querySelector('.ql-editor').innerHTML`)
	if !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文没渲染出 <strong> 加粗(标题降级/** 没生效?) innerHTML 前 200: %.200s", bodyHTML)
	}
	bodyText := evalStr(t, page, `document.querySelector('.ql-editor').innerText`)
	if !strings.Contains(bodyText, "为什么") { // buildTestMarkdown 的标题「一、为什么企业需要 GEO」,降级后文字应仍在
		t.Errorf("正文标题文字丢失(demoteHeadings 后应保留): %.200s", bodyText)
	}
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}
	// (4) 标题已填。
	if v, e := page.Eval(`() => { const el=document.querySelector('input[placeholder*="请输入标题"]'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("标题未正确填入 (got=%q err=%v)", got, e)
	}
	// (5) 摘要已填(textarea.abstract-main-textarea)。
	if v, e := page.Eval(`() => { const el=document.querySelector('textarea.abstract-main-textarea'); return el ? el.value : ""; }`); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("摘要未正确填入 (got=%.40q err=%v)", got, e)
	}
	// (6) 未勾 AI 声明时,搜狐必选声明默认落到「无需声明」,且不误选可选的引用声明。
	if got := evalInt(t, page, `document.querySelector('#declare-none:checked') ? 1 : 0`); got != 1 {
		t.Errorf("搜狐创作声明未默认选择「无需声明」")
	}
	if got := evalInt(t, page, `document.querySelector('#declare-reference:checked') ? 1 : 0`); got != 0 {
		t.Errorf("搜狐可选的「引用声明」被误选")
	}
	// 同一控件勾选 AI 开关时应切换为「含有AI生成内容」,覆盖 Go 路径的布尔映射。
	if got, selectErr := p.selectCreationDeclaration(page, true); selectErr != nil || got != "含有AI生成内容" {
		t.Errorf("搜狐 AI 创作声明选择失败: got=%q err=%v", got, selectErr)
	}
	if got := evalInt(t, page, `document.querySelector('#declare-ai:checked') ? 1 : 0`); got != 1 {
		t.Errorf("搜狐创作声明未切换为「含有AI生成内容」")
	}

	t.Logf("✅ 搜狐号端到端通过: URL=%s 封面+%d插图+摘要 steps=%v", res.URL, wantInline, steps)
}

// ── 测试辅助 ────────────────────────────────────────────────────────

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
