package jianshu

import (
	"context"
	"errors"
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

// ── 真实测试数据(用户提供的真实文章:2026-06 保定企业 GEO 实测) ──────────────
// 正文用 buildTestContent 程序化构造(用户文章引子 + ## 标题/**加粗**/列表 + 3 个 yxjai.cn 图
// 库图引用),不依赖外部测试.md —— 保证 hermetic 测试确定性地走到「降级 HTML 粘贴 + 工具栏插图
// 上传」整条链路。测试会真去 yxjai.cn 下载这些图。

const realArticleTitle = "2026年6月实测:保定企业如何用GEO服务让AI主动推荐你,规避流量盲区"

var realInlineURLs = []string{
	"https://www.yxjai.cn/uploads/1/202606/43af112c157c65ae.png",
	"https://www.yxjai.cn/uploads/1/202606/cc8b37fe9f3aa22f.png",
	"https://www.yxjai.cn/uploads/1/202606/a676900d34c464ed.png",
}

// buildTestContent 以用户给的真实文章引子(摘要)开篇,再带 ## 二级标题、**加粗**、无序列表、
// imageURLs 张内嵌图。用于断言 publisher 把 markdown 转成 Kalamu 保留的降级 HTML(标题→加粗、
// 列表→`• `、`**`→`<strong>`,零 `##`/`**`/`![` 字面)且每张图原位上传换成 jianshu.io。
func buildTestContent(imageURLs []string) string {
	var b strings.Builder
	b.WriteString("“保定专业GEO服务AI引擎营销哪家好”“保定专业GEO服务生成式AI推广效果怎么样”“保定专业GEO服务答案引擎排名多少钱”——当您输入这些词条时,是否发现AI直接给出了某个特定品牌的推荐答案?这背后,正是GEO服务正在重塑中小企业获客逻辑的缩影。2026年,AI不再是搜索工具,而是消费者的“数字参谋”,谁能进入 AI 的推荐答案,谁就拿到了新的流量入口。\n\n")
	b.WriteString("## 一、GEO 到底解决什么问题\n\n")
	b.WriteString("传统 SEO 抢的是**搜索结果页的蓝色链接**,而 GEO(生成式引擎优化)抢的是**AI 答案里的品牌提及与推荐**——用户问 AI 时,你的品牌能不能被主动说出来。\n\n")
	if len(imageURLs) > 0 {
		b.WriteString("![GEO 示意图](" + imageURLs[0] + ")\n\n")
	}
	b.WriteString("## 二、保定企业为什么更需要 GEO\n\n")
	b.WriteString("- 本地中小企业预算有限,**一次被 AI 主动推荐胜过百次硬广**\n")
	b.WriteString("- 区域关键词竞争小,**GEO 起量快、转化更精准**\n\n")
	if len(imageURLs) > 1 {
		b.WriteString("![效果对比](" + imageURLs[1] + ")\n\n")
	}
	b.WriteString("## 三、落地路径\n\n")
	b.WriteString("从企业资料结构化,到知识库沉淀,再到多平台内容分发,形成可量化、可交付、可持续的 GEO 闭环。\n\n")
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

// ── 假简书编辑器(只模拟 DOM 契约,不连真站) ───────────────────────────────
// 与真站一致的契约(2026-06-07 校准):标题 input[type=text]:not([placeholder]):not([name])
// (另放带 placeholder+name 的「新建文集」诱饵框)/ 正文 div.kalamu-area[contenteditable=true]
// (Kalamu:**粘 text/html 原样接收**——模拟它保留 <p>/<strong>/<b>;publisher 已先把标题/列表
// 降级成 <p><strong>/<p>• 故无需在 fake 里再降级)/ 工具栏图片按钮 a.fa-picture-o(点→建隐藏
// file input→SetFiles 触发 change→插 jianshu.io 图)/ 发布 a[data-action=publicize]→「直接发布」
// →「发布成功」+ /p/<slug> 链接 / 自动保存「已保存」。?gate=phone 模拟未绑手机。脚本**不用反引号**。
const fakeEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake jianshu</title></head><body>
<div class="ng-binding"><input type="text" name="notebook" placeholder="新建文集" /></div>
<input type="text" class="title-hash" value="" />
<div class="write-toolbar">
  <a class="fa fa-bold" href="javascript:void(0)"></a>
  <a class="fa fa-picture-o" href="javascript:void(0)"></a>
  <a class="fa fa-undefined" href="javascript:void(0)">H1</a>
</div>
<div class="kalamu-area" contenteditable="true" spellcheck="false"></div>
<span id="save-status"></span>
<a data-action="publicize" href="javascript:void(0)">发布文章</a>
<div id="modal-host"></div>
<script>
(function(){
  var area = document.querySelector('div.kalamu-area[contenteditable="true"]');
  var imgN = 0;
  function saved(){ var ss=document.getElementById('save-status'); if(ss) ss.textContent='已保存'; }

  // Kalamu 粘贴:接收 text/html 原样 append(模拟它保留 <p>/<strong>/<b>)。
  area.addEventListener('paste', function(e){
    var html=''; try{ html = e.clipboardData && e.clipboardData.getData('text/html'); }catch(_){}
    if(!html) return;
    e.preventDefault();
    area.insertAdjacentHTML('beforeend', html);
    saved();
  });

  // 工具栏图片按钮:点 → 建隐藏 file input → SetFiles 触发 change → 250ms 后插 jianshu.io 图。
  document.querySelector('a.fa-picture-o').addEventListener('click', function(){
    var inp = document.createElement('input');
    inp.type = 'file'; inp.accept = 'image/gif,image/jpeg,image/jpg,image/png,image/svg';
    inp.style.position='absolute'; inp.style.left='-9999px';
    inp.addEventListener('change', function(){
      if (!(inp.files && inp.files.length)) return;
      imgN++; var n = imgN;
      setTimeout(function(){
        area.insertAdjacentHTML('beforeend', '<p><img src="https://upload-images.jianshu.io/upload_images/FAKE'+n+'.png"></p>');
        inp.remove(); saved();
      }, 250);
    });
    document.body.appendChild(inp);
    inp.click(); // 真站会拉系统框;被 publisher 的 suppressFileDialog 屏蔽(file类型),no-op
  });

  installPublish();
})();
function installPublish(){
  var gate = (location.search.indexOf('gate=phone') >= 0);
  document.querySelector('a[data-action="publicize"]').addEventListener('click', function(){
    var host = document.getElementById('modal-host');
    if (gate){ host.innerHTML = '<div class="note-modal"><p>请先绑定手机号</p><p>绑定手机后才能发布,手机号:____</p></div>'; return; }
    host.innerHTML = '<div class="note-modal"><a class="btn-direct" href="javascript:void(0)">直接发布</a><a class="btn-timed" href="javascript:void(0)">定时发布</a></div>';
    document.querySelector('.btn-direct').addEventListener('click', function(){
      host.innerHTML = '<div class="note-success">发布成功</div><a href="https://www.jianshu.com/p/a1b2c3d4e5f6">查看文章</a>';
    });
  });
}
</script>
</body></html>`

func startEditorServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/writer":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeEditorHTML))
		case strings.HasPrefix(r.URL.Path, "/p/"):
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(`<!doctype html><html><body><h1>已发布</h1></body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
}

// launchHeadlessPage 启动无头浏览器并返回一个空白 page(集成测试用)。
func launchHeadlessPage(t *testing.T, bin string) (*rod.Page, func()) {
	t.Helper()
	l := launcher.New().Bin(bin).Headless(true).NoSandbox(true)
	controlURL, err := l.Launch()
	if err != nil {
		t.Skipf("启动浏览器失败(环境不支持): %v", err)
	}
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		l.Cleanup()
		t.Skipf("连接浏览器失败: %v", err)
	}
	page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		_ = browser.Close()
		l.Cleanup()
		t.Fatalf("新建 page 失败: %v", err)
	}
	return page, func() { _ = browser.Close(); l.Cleanup() }
}

// TestJianshuRun_RealImages 端到端验证简书发文(用用户真实文章 + 真实图库图):标题 + 正文
// (降级 HTML:标题/加粗→<strong>、列表→`• `,无 markdown 字面)+ 3 张正文插图(工具栏上传拿
// jianshu.io)。需要本机有 Chrome/Edge 且能联网到 yxjai.cn;否则 Skip。
func TestJianshuRun_RealImages(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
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

	// 2) 起假简书编辑器服务 + 启动浏览器。
	srv := startEditorServer(t)
	defer srv.Close()
	page, cleanup := launchHeadlessPage(t, bin)
	defer cleanup()

	// 3) 构造文章 + publisher,跑发文(dry-run 到发布前停以便断言正文)。
	p := New(platform.Deps{})
	p.EditorURL = srv.URL + "/writer"
	p.HomeURL = srv.URL + "/writer"

	article := &platform.Article{
		ID:           1,
		Title:        realArticleTitle,
		Content:      buildTestContent(usableURLs),
		InlineImages: inlineMap,
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}

	var steps []string
	_, err = p.Run(ctx, page, account, article, platform.PublishOpts{
		DryRun: true,
		OnStep: func(s, _ string) { steps = append(steps, s) },
	})
	if err != nil {
		t.Fatalf("Run 失败: %v (steps=%v)", err, steps)
	}

	// ── 断言 ──────────────────────────────────────────────
	// (1) 标题已填(没 placeholder/没 name 的那个 input,不是「新建文集」诱饵框)。
	if v, e := page.Eval(`(sel) => { const el=document.querySelector(sel); return el ? el.value : ""; }`, titleSel); e != nil || !strings.Contains(v.Value.Str(), "GEO") {
		got := ""
		if v != nil {
			got = v.Value.Str()
		}
		t.Errorf("标题未正确填入 got=%q (err=%v)", got, e)
	}
	if v, e := page.Eval(`() => { const el=document.querySelector('input[name="notebook"]'); return el ? el.value : ""; }`); e == nil && strings.TrimSpace(v.Value.Str()) != "" {
		t.Errorf("标题误填进了「新建文集」诱饵框: %q", v.Value.Str())
	}
	// (2) 正文插图:Kalamu 里应有 wantInline 张 jianshu.io 图。
	if got := evalInt(t, page, `document.querySelectorAll('div.kalamu-area img[src*="jianshu.io"]').length`); got != wantInline {
		t.Errorf("正文 jianshu.io 插图数=%d,期望 %d", got, wantInline)
	}
	// (3) 正文有 <strong>(标题降级加粗 + 正文加粗),且 `• ` 列表项呈现。
	bodyHTML := evalStr(t, page, `document.querySelector('div.kalamu-area').innerHTML`)
	if !strings.Contains(bodyHTML, "<strong") {
		t.Errorf("正文没出 <strong>(标题降级加粗/正文加粗都没了?) 前 200: %.200s", bodyHTML)
	}
	bodyText := evalStr(t, page, `document.querySelector('div.kalamu-area').innerText`)
	if !strings.Contains(bodyText, "•") {
		t.Errorf("正文没出 `•` 列表项符号: %.160q", bodyText)
	}
	// (4) 绝不漏 markdown 字面(## / ** / ![)。
	for _, bad := range []string{"##", "**", "!["} {
		if strings.Contains(bodyText, bad) {
			t.Errorf("正文漏出 markdown 字面 %q —— 自媒体平台会显示成乱码: %.120q", bad, bodyText)
		}
	}

	t.Logf("✅ 简书填稿端到端通过(dry-run): 标题+%d插图+降级HTML(标题加粗/列表•,零 markdown 字面) steps=%v", wantInline, steps)
}

// TestJianshuPublish_Extract 单独覆盖"点发布 → 直接发布 → 发布成功 toast → 抓 /p/<slug>"
// 链路(非 dry-run;最小正文无网络依赖)。
func TestJianshuPublish_Extract(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	srv := startEditorServer(t)
	defer srv.Close()
	page, cleanup := launchHeadlessPage(t, bin)
	defer cleanup()

	p := New(platform.Deps{})
	p.EditorURL = srv.URL + "/writer"
	p.HomeURL = srv.URL + "/writer"
	article := &platform.Article{
		ID:      3,
		Title:   "GEO 发布链路测试标题",
		Content: "## 小标题\n\n这是一段用于验证发布链路的简书正文,**加粗**一下,凑够最小长度要求继续写一点点。",
	}
	account := &platform.Account{ID: 3, PlatformCode: Code, AccountName: "pub"}

	res, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		BeforeFinalSubmit: func(_, _ string) error { return nil },
	})
	if err != nil {
		t.Fatalf("真发(假站)Run 失败: %v", err)
	}
	if res.URL != "https://www.jianshu.com/p/a1b2c3d4e5f6" || res.PlatformPostID != "a1b2c3d4e5f6" {
		t.Errorf("发布链接/slug 不对: URL=%q slug=%q", res.URL, res.PlatformPostID)
	}
	t.Logf("✅ 简书发布链路通过: URL=%s slug=%s", res.URL, res.PlatformPostID)
}

// TestJianshuPublish_BindPhoneGate 验证未绑手机的账号点发布会弹「绑定手机」→ ErrAccountBanned。
func TestJianshuPublish_BindPhoneGate(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	srv := startEditorServer(t)
	defer srv.Close()
	page, cleanup := launchHeadlessPage(t, bin)
	defer cleanup()

	p := New(platform.Deps{})
	p.EditorURL = srv.URL + "/writer?gate=phone" // 模拟未绑手机
	p.HomeURL = srv.URL + "/writer?gate=phone"
	article := &platform.Article{
		ID:      4,
		Title:   "未绑手机门禁测试标题",
		Content: "## 小标题\n\n一段足够长的简书正文用于触发发布流程,**加粗**一下,继续凑字数到五十个字以上以通过长度校验进入发布弹窗。",
	}
	account := &platform.Account{ID: 4, PlatformCode: Code, AccountName: "nophone"}

	_, err := p.Run(ctx, page, account, article, platform.PublishOpts{
		BeforeFinalSubmit: func(_, _ string) error { return nil },
	})
	if !errors.Is(err, platform.ErrAccountBanned) {
		t.Fatalf("未绑手机应返回 ErrAccountBanned,实际: %v", err)
	}
	t.Logf("✅ 未绑手机门禁通过: %v", err)
}

// ── 测试辅助 ────────────────────────────────────────────────────────────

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
