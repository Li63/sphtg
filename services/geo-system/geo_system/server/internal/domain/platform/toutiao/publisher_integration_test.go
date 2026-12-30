package toutiao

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
	"github.com/go-rod/rod/lib/launcher/flags"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platform/browserkit"
)

// ── 真实测试数据(与百家号样板同源) ─────────────────────────────────────────
// 正文取自 E:\yxj_geo\测试.md(含 3 张独立成行的 /uploads 插图,反转义后是标准
// markdown 图片);封面/插图是 yxjai.cn 真实图库网络图。测试真去 yxjai.cn 下载,
// 验证"网络图库图 → 本地文件 → 工具栏 SetFiles → 头条 CDN → ProseMirror commit"整条链路。
//
// 头条**不用封面**(选「无封面」),封面图只为对齐文章数据形态,断言只看 3 张插图。

const realArticleTitle = "2026年6月实测：保定企业如何用GEO服务让AI主动推荐你，规避流量盲区"

const realCoverURL = "https://www.yxjai.cn/uploads/1/202606/e58448297b0dd7d7.png"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// loadArticleMD 读用户的测试素材(反转义成干净 markdown);读不到用最小兜底。
// 候选路径:素材现归档在 E:\yxj_geo\资料\ 下,旧位置 E:\yxj_geo\ 作兜底(防再迁移)。
func loadArticleMD() string {
	for _, p := range []string{`E:\yxj_geo\资料\测试.md`, `E:\yxj_geo\测试.md`} {
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			return unescapeMD(string(b))
		}
	}
	return "## 小标题\n\n保定企业如何用 **GEO 服务**让 AI 主动推荐。" +
		"\n\n![图1](/uploads/1/202606/43af112c157c65ae.png)\n\n正文示例段落一。" +
		"\n\n![图2](/uploads/1/202606/cc8b37fe9f3aa22f.png)\n\n正文示例段落二。" +
		"\n\n![图3](/uploads/1/202606/a676900d34c464ed.png)\n\n正文示例段落三。"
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

// ── 假头条编辑器(只模拟 DOM 契约,不连真站) ──────────────────────────────────
// 选择器与真站一致:textarea[placeholder*=标题] / .ProseMirror / .syl-toolbar-button(含
// 图片 SVG path 指纹)/ byte-modal 图片上传(隐藏 input[accept^=image] + 确定/取消)/
// .article-publish-footer 草稿状态 / 预览并发布 → .article-cover-radio-group 无封面 →
// 确认发布。ProseMirror 用 paste(text/html) 解析追加,工具栏「确定」commit <img>。

const fakePgcID = "1798123456789012345"
const fakeItemURL = "https://www.toutiao.com/item/" + fakePgcID + "/"

const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake toutiao</title></head><body>
<!-- 历史筛选项/旧文章状态会一直存在于页面；不能把它误当成本次提交失败。 -->
<div class="history-filter">审核未通过</div>
<textarea placeholder="请输入文章标题（2-30个字）" class="title-input" rows="1"></textarea>
<div class="syl-toolbar">
  <button class="syl-toolbar-button" type="button" title="加粗"><svg viewBox="0 0 24 24"><path d="M6 4h8a4 4 0 0 1 0 8H6z"></path></svg></button>
  <button class="syl-toolbar-button" type="button" title="图片"><svg viewBox="0 0 24 24"><path d="M1 12.5l7.921-5.469 5.5 4 4-3 4.579 3.969V19a2 2 0 0 1-2 2H3a2 2 0 0 1-2-2z"></path></svg></button>
</div>
<div class="ProseMirror" contenteditable="true" style="min-height:160px;border:1px solid #ccc"></div>
<div class="article-publish-footer">草稿已保存</div>
<div class="article-cover-radio-group" style="display:block">
  <label class="byte-radio"><input type="radio" name="cover" checked />单图</label>
  <label class="byte-radio"><input type="radio" name="cover" />三图</label>
  <label class="byte-radio"><input type="radio" name="cover" />无封面</label>
</div>
<div class="work-declaration"><span>作品声明</span>
  <label class="byte-checkbox"><input id="personal-opinion" type="checkbox" /><span class="byte-checkbox-inner"></span><span>个人观点，仅供参考</span></label>
</div>
<button class="byte-btn-primary publish-btn" type="button">预览并发布</button>
<div id="result"></div>
<div id="modal-host"></div>
<script>
(function(){
  var pm = document.querySelector('.ProseMirror');
  // ProseMirror 模拟:paste(text/html) → 解析追加(真 ProseMirror 读 clipboardData 的 text/html)。
  pm.addEventListener('paste', function(e){
    var html = e.clipboardData ? e.clipboardData.getData('text/html') : '';
    if (html) { pm.insertAdjacentHTML('beforeend', html); e.preventDefault(); }
  });
  // 工具栏:仅图片按钮(SVG path 起首 M1 12.5l7.921)开图片上传 modal。
  document.querySelectorAll('.syl-toolbar-button').forEach(function(b){
    var path = b.querySelector('svg path');
    var d = path ? (path.getAttribute('d') || '') : '';
    if (d.indexOf('M1 12.5l7.921') !== 0) return;
    b.addEventListener('click', function(){
      if (document.querySelector('.byte-modal')) return;
      var host = document.getElementById('modal-host');
      host.innerHTML =
        '<div class="byte-modal">'
        + '<input type="file" accept="image/*" style="position:absolute;left:-9999px" />'
        + '<div class="byte-modal-body"><img class="upload-preview" alt="preview" /></div>'
        + '<div class="byte-modal-footer">'
        + '<button class="byte-btn-default" type="button">取消</button>'
        + '<button class="byte-btn-primary" type="button">确定</button>'
        + '</div></div>';
      var input = host.querySelector('input[type=file]');
      input.addEventListener('change', function(){
        if (!this.files || !this.files[0]) return;
        window.__tt_n = (window.__tt_n || 0) + 1;
        host.querySelector('.upload-preview').src =
          'https://image-tt-private.toutiao.com/tos-cn-i-abc/FAKE' + window.__tt_n + '~tplv-obj.image?policy=1';
      });
      host.querySelector('.byte-modal-footer .byte-btn-primary').addEventListener('click', function(){
        var src = host.querySelector('.upload-preview').src || '';
        if (src.indexOf('image-tt-private') >= 0) {
          var img = document.createElement('img');
          img.src = src;
          pm.appendChild(img);
          window.__tt_committed = (window.__tt_committed || 0) + 1;
        }
        host.innerHTML = '';
      });
      host.querySelector('.byte-modal-footer .byte-btn-default').addEventListener('click', function(){
        host.innerHTML = '';
      });
    });
  });
  // 点预览并发布后异步弹出限定于 dialog 内的确认按钮。
  var stage = 1;
  var pubBtn = document.querySelector('.publish-btn');
  document.querySelectorAll('.article-cover-radio-group label').forEach(function(l){
    l.addEventListener('click', function(){
      if ((l.textContent || '').indexOf('无封面') >= 0) window.__tt_no_cover = true;
    });
  });
  pubBtn.addEventListener('click', function(){
    if (stage !== 1 || !window.__tt_no_cover || !document.getElementById('personal-opinion').checked) return;
    stage = 2;
    var modal = document.createElement('div');
    modal.setAttribute('role', 'dialog');
    modal.innerHTML = '<button class="confirm-publish">确认发布</button>';
    document.body.appendChild(modal);
    modal.querySelector('.confirm-publish').addEventListener('click', function(){
      if (stage !== 2) return;
      window.__tt_published = true;
      // 模拟新版真站:点「确认发布」触发带 msToken+a_bogus 的 fetch 正式发布,返回 code:0 + pgc_id。
      // 这是发布成功的唯一权威信号(publisher 不再用 DOM 文案判成功);DOM 文案只作展示。
      fetch('/mp/agw/article/publish?msToken=faketoken&a_bogus=fakesig', { method: 'POST' })
        .then(function(r){ return r.json(); })
        .then(function(){ document.getElementById('result').textContent = '发布成功，审核中'; })
        .catch(function(){});
      pubBtn.textContent = '已发布';
      pubBtn.disabled = true;
      stage = 3;
      modal.remove();
    });
  });
})();
</script>
</body></html>`

// fakeArticlesHTML 内容管理列表:仿真站审核中文章行(div.article-card + preview?pgc_id=<id>,
// **无公开 item 链接**——审核中文章正是这形态),文案含标题前缀。最新一篇在最上面。
const fakeArticlesHTML = `<!doctype html><html><head><meta charset="utf-8"><title>articles</title></head><body>
<div class="article-list">
  <div class="article-card">
    <a class="title" href="https://www.toutiao.com/item/1600000000000000000/">历史文章：不能误判为本次发布结果</a>
  </div>
  <div class="article-card">
    <a class="image" href="/profile_v4/graphic/preview?pgc_id=` + fakePgcID + `" target="_blank"><img src="https://image-tt-private.toutiao.com/x~tplv.image"></a>
    <div class="article-card-bone"><a class="title" href="/profile_v4/graphic/preview?pgc_id=` + fakePgcID + `">2026年6月实测：保定企业如何用GEO服务让AI主动推…</a><span class="status">审核中</span></div>
  </div>
  <div class="article-card">
    <a class="image" href="/profile_v4/graphic/preview?pgc_id=1700000000000000000"><img src="x"></a>
    <div class="article-card-bone"><a class="title" href="/profile_v4/graphic/preview?pgc_id=1700000000000000000">一篇更早的旧文章标题占位</a></div>
  </div>
</div>
</body></html>`

// TestToutiaoRun_RealImages 端到端验证(真实数据),分两阶段:
//
//	阶段一(dry-run,停在编辑器页):断言标题截断填入 + 3 张 yxjai 插图经工具栏上传 commit 成
//	  ProseMirror 真 <img> + 正文有 h2/strong 且无 markdown 字面。dry-run 不发布、不导航,
//	  编辑器 DOM 仍在当前页可断言。
//	阶段二(完整发布,会导航到内容管理页):断言抓到的 item 链接。res.URL 正确即隐含证明
//	  「选无封面 + 两段发布 + 抓链接」整条链路通(假编辑器没选无封面就不放行发布)。
//
// 需本机有 Chrome/Edge 且能联网到 yxjai.cn;否则 Skip。
func TestToutiaoRun_RealImages(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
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
	inlineMap := map[string]string{}
	for _, u := range realInlineURLs {
		if lp := localByURL[u]; lp != "" {
			inlineMap[u] = lp
		}
	}
	wantInline := len(inlineMap)
	if wantInline == 0 {
		t.Skipf("插图全下不下来(可能没联网到 yxjai.cn),跳过。failures=%v", failures)
	}

	// 2) 起假头条编辑器服务。
	srv := startEditorServer(t)
	defer srv.Close()

	// 3) 启动真浏览器。
	profileDir := filepath.Join(t.TempDir(), "chrome-profile")
	l := launcher.New().Bin(bin).Set(flags.UserDataDir, profileDir).Headless(true).NoSandbox(true)
	controlURL, err := l.Launch()
	if err != nil {
		t.Skipf("启动浏览器失败(环境不支持): %v", err)
	}
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		l.Kill()
		_ = os.RemoveAll(profileDir)
		t.Skipf("连接浏览器失败: %v", err)
	}
	// Launcher.Cleanup waits for cmd.Wait, which can remain blocked on output
	// pipes inherited by Chrome children after the parent process is killed.
	// Kill the test-owned process group and remove its temporary profile without
	// waiting on those pipes, so a successful test cannot hang during teardown.
	defer func() {
		l.Kill()
		_ = browser.Close()
		_ = os.RemoveAll(profileDir)
	}()

	// 4) 构造文章 + publisher,指向假编辑器。
	p := New(platform.Deps{})
	p.EditorURL = srv.URL + "/editor"
	p.HomeURL = srv.URL + "/editor"
	p.ArticlesURL = srv.URL + "/articles"

	article := &platform.Article{
		ID:             1,
		Title:          realArticleTitle,
		Content:        loadArticleMD(),
		CoverLocalPath: localByURL[realCoverURL], // 头条不用,仅对齐数据形态
		InlineImages:   inlineMap,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	// ── 阶段一:dry-run,停在编辑器页断言标题/正文/插图 ──────────────────────
	page1, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page1 失败: %v", err)
	}
	var steps1 []string
	if _, err := p.Run(ctx, page1, account, article, platform.PublishOpts{
		DryRun: true,
		OnStep: func(s, _ string) { steps1 = append(steps1, s) },
	}); err != nil {
		t.Fatalf("dry-run Run 失败: %v (steps=%v)", err, steps1)
	}

	// (1) 标题:截断到 ≤30 字、保留前缀、确实填进 textarea。
	titleVal := evalStr(t, page1, `document.querySelector('textarea[placeholder*="标题"]').value`)
	if r := []rune(titleVal); len(r) > 30 {
		t.Errorf("标题未截断到 30 字: %d 字 %q", len(r), titleVal)
	}
	if !strings.HasPrefix(titleVal, "2026年6月实测") {
		t.Errorf("标题前缀丢失: %q", titleVal)
	}
	// (2) 正文插图:ProseMirror 里应有 wantInline 张头条 CDN <img>,且 commit 计数一致。
	if got := evalInt(t, page1, `document.querySelectorAll('.ProseMirror img[src*="image-tt-private"]').length`); got != wantInline {
		t.Errorf("ProseMirror 插图数=%d,期望 %d", got, wantInline)
	}
	if got := evalInt(t, page1, `window.__tt_committed||0`); got != wantInline {
		t.Errorf("commit 的插图数=%d,期望 %d", got, wantInline)
	}
	// (3) 正文是排版好的 HTML:有 <h2>/<strong>,绝不漏 markdown 字面(## / ** / ![)。
	bodyHTML := evalStr(t, page1, `document.querySelector('.ProseMirror').innerHTML`)
	if !strings.Contains(bodyHTML, "<h2") {
		t.Errorf("正文没渲染出 <h2>(## 没被渲染?) innerHTML 前 200: %.200s", bodyHTML)
	}
	if !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文没渲染出 <strong>(** 没被渲染?)")
	}
	bodyText := evalStr(t, page1, `document.querySelector('.ProseMirror').innerText`)
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}
	if v := evalInt(t, page1, `document.getElementById('personal-opinion').checked?1:0`); v != 1 {
		t.Errorf("dry-run 到发布前必须已选择作品声明“个人观点，仅供参考”")
	}
	// dry-run 不该走到发布:无封面未选、未发布。
	if v := evalInt(t, page1, `window.__tt_published?1:0`); v != 0 {
		t.Errorf("dry-run 不应真发布,但 __tt_published=1")
	}
	_ = page1.Close()

	// ── 阶段二:完整发布,断言抓到 item 链接 ─────────────────────────────────
	page2, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page2 失败: %v", err)
	}
	var steps2 []string
	res, err := p.Run(ctx, page2, account, article, platform.PublishOpts{
		OnStep:            func(s, _ string) { steps2 = append(steps2, s) },
		BeforeFinalSubmit: func(_, _ string) error { return nil },
	})
	if err != nil {
		t.Fatalf("完整发布 Run 失败: %v (steps=%v)", err, steps2)
	}
	if res.URL != fakeItemURL {
		t.Errorf("发布链接不对: got %q want %q", res.URL, fakeItemURL)
	}
	// 关闭第二阶段页面再关闭 browser。否则某些 Chrome 版本会在
	// browser.MustClose 的 target drain 中长期等待，测试主体已经成功却
	// 直到全局超时才退出。
	if err := page2.Close(); err != nil {
		t.Logf("关闭 page2: %v", err)
	}

	t.Logf("✅ 头条端到端通过: dry-run标题=%q %d插图; 发布URL=%s steps=%v", titleVal, wantInline, res.URL, steps2)
}

// ── 测试辅助 ────────────────────────────────────────────────────────

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/editor":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeEditorHTML))
		case "/articles":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeArticlesHTML))
		case "/mp/agw/article/publish":
			// 带 _signature 的真发布返回 code:0，但故意不带 pgc_id：强制走标题匹配的
			// 内容管理页回查，并验证不会误拿上面的历史公开文章。
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"content":"rendered"}}`))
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
