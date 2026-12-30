package toutiao

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// 1x1 PNG(给 SetFiles 喂的本地封面图;假站不校验内容,只要是真文件)。
var minimalPNG, _ = base64.StdEncoding.DecodeString(
	"iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")

// fakeCoverFallbackHTML 复刻 2026-06-11 真站翻车形态:发布设置面板**没有「无封面」选项**
// (只有「单图」,且封面为空),发布被前端必填校验拦下。验证 publisher 的封面路径:
// 有封面图 → uploadCover(找封面区 file input → SetFiles → 等 CDN 缩略图 → 放行);
// 无封面图且「无封面」选不中 → 明确报错。
const fakeCoverFallbackHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake toutiao</title></head><body>
<textarea placeholder="请输入文章标题（2-30个字）" class="title-input" rows="1"></textarea>
<div class="ProseMirror" contenteditable="true" style="min-height:120px;border:1px solid #ccc"></div>
<div class="article-publish-footer">共 0 字</div>

<div class="article-cover-wrap">
  <span class="cover-label">展示封面</span>
  <label class="byte-radio"><input type="radio" name="cover" checked />单图</label>
  <label class="byte-radio"><input type="radio" name="cover" />三图</label>
  <div class="article-cover-images-wrap">
    <div class="article-cover-images"></div>
    <div class="article-cover-add">+</div>
  </div>
</div>

<div class="byte-drawer" style="display:none">
  <input type="file" accept="image/*" class="drawer-file" style="position:absolute;left:-9999px" />
  <div class="drawer-preview"></div>
  <div role="progressbar" class="drawer-progress" aria-valuenow="0"></div>
  <button class="byte-btn-primary drawer-confirm" type="button" disabled>确定</button>
</div>

<div class="work-declaration"><span>作品声明</span>
  <label class="byte-checkbox"><input type="checkbox" /><span class="byte-checkbox-inner"></span><span>个人观点，仅供参考</span></label>
</div>
<button class="byte-btn-primary publish-btn" type="button">预览并发布</button>
<div id="result"></div>
<script>
(function(){
  var pm = document.querySelector(".ProseMirror");
  function upd(){ document.querySelector(".article-publish-footer").textContent = "共 " + pm.innerText.replace(/\s/g,"").length + " 字"; }
  pm.addEventListener("paste", function(e){
    var h = e.clipboardData ? e.clipboardData.getData("text/html") : "";
    if (h) { pm.insertAdjacentHTML("beforeend", h); e.preventDefault(); upd(); }
  });
  pm.addEventListener("input", upd);
  document.querySelector(".article-cover-add").addEventListener("click", function(){
    document.querySelector(".byte-drawer").style.display = "block";
  });
  document.querySelector(".drawer-file").addEventListener("change", function(){
    if (!this.files || !this.files[0]) return;
    var img = document.createElement("img");
    img.src = "https://image-tt-private.toutiao.com/tos-cn-i-abc/COVER~tplv.image?policy=1";
    Object.defineProperty(img, "complete", {get:function(){return true;}});
    Object.defineProperty(img, "naturalWidth", {get:function(){return 1;}});
    document.querySelector(".drawer-preview").appendChild(img);
    setTimeout(function(){
      document.querySelector(".drawer-progress").setAttribute("aria-valuenow", "100");
      document.querySelector(".drawer-confirm").disabled = false;
      window.__tt_upload_ready = true;
    }, 700);
  });
  document.querySelector(".drawer-confirm").addEventListener("click", function(){
    if (!window.__tt_upload_ready) { window.__tt_confirmed_while_uploading = true; return; }
    var t = document.createElement("img");
    t.src = "https://image-tt-private.toutiao.com/tos-cn-i-abc/COVER~tplv.image?policy=1";
    Object.defineProperty(t, "complete", {get:function(){return true;}});
    Object.defineProperty(t, "naturalWidth", {get:function(){return 1;}});
    document.querySelector(".article-cover-images").appendChild(t);
    document.querySelector(".byte-drawer").style.display = "none";
    window.__tt_cover_set = true;
    try { fetch("/mark-cover"); } catch (e) {}
  });
  var pubBtn = document.querySelector(".publish-btn");
  pubBtn.addEventListener("click", function(){
    if (!window.__tt_cover_set) { document.getElementById("result").textContent = "请添加封面"; return; }
    window.__tt_published = true;
    // 带 _signature 的真发布(发布成功唯一权威信号);DOM 文案仅展示。
    fetch("/mp/agw/article/publish?_signature=fakesig", {method:"POST"}).then(function(r){return r.json();}).then(function(){ document.getElementById("result").textContent = "提交成功，审核中"; }).catch(function(){});
    pubBtn.disabled = true;
  });
})();
</script>
</body></html>`

// fakeCoverPreferHTML 「无封面」与封面上传都可用的面板(更接近真站新版形态):
// 闸门 = 封面已传 或 「无封面」radio 真选中,任一满足即放行发布。
// 用 window.__tt_cover_set / __tt_no_cover 记录 publisher 实际走了哪条路径。
const fakeCoverPreferHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake toutiao</title></head><body>
<textarea placeholder="请输入文章标题（2-30个字）" class="title-input" rows="1"></textarea>
<div class="ProseMirror" contenteditable="true" style="min-height:120px;border:1px solid #ccc"></div>
<div class="article-publish-footer">共 0 字</div>

<div class="article-cover-wrap">
  <span class="cover-label">展示封面</span>
  <label class="byte-radio"><input type="radio" name="cover" checked />单图</label>
  <label class="byte-radio"><input type="radio" name="cover" />三图</label>
  <label class="byte-radio"><input type="radio" name="cover" class="nocover-input" />无封面</label>
  <div class="article-cover-images-wrap">
    <div class="article-cover-images"></div>
    <div class="article-cover-add">+</div>
  </div>
</div>

<div class="byte-drawer" style="display:none">
  <input type="file" accept="image/*" class="drawer-file" style="position:absolute;left:-9999px" />
  <div class="drawer-preview"></div>
  <div role="progressbar" class="drawer-progress" aria-valuenow="0"></div>
  <button class="byte-btn-primary drawer-confirm" type="button" disabled>确定</button>
</div>

<div class="work-declaration"><span>作品声明</span>
  <label class="byte-checkbox"><input type="checkbox" /><span class="byte-checkbox-inner"></span><span>个人观点，仅供参考</span></label>
</div>
<button class="byte-btn-primary publish-btn" type="button">预览并发布</button>
<div id="result"></div>
<script>
(function(){
  var pm = document.querySelector(".ProseMirror");
  function upd(){ document.querySelector(".article-publish-footer").textContent = "共 " + pm.innerText.replace(/\s/g,"").length + " 字"; }
  pm.addEventListener("paste", function(e){
    var h = e.clipboardData ? e.clipboardData.getData("text/html") : "";
    if (h) {
      pm.insertAdjacentHTML("beforeend", h); e.preventDefault(); upd();
      // 复刻真站 React 正文重渲染：先前选中的「无封面」被恢复为默认「单图」。
      var noCover = document.querySelector(".nocover-input");
      if (noCover && noCover.checked) {
        noCover.checked = false;
        document.querySelector('input[name="cover"]').checked = true;
        window.__tt_no_cover = false;
      }
    }
  });
  pm.addEventListener("input", upd);
  document.querySelector(".article-cover-add").addEventListener("click", function(){
    document.querySelector(".byte-drawer").style.display = "block";
  });
  document.querySelector(".drawer-file").addEventListener("change", function(){
    if (!this.files || !this.files[0]) return;
    var img = document.createElement("img");
    img.src = "https://image-tt-private.toutiao.com/tos-cn-i-abc/COVER~tplv.image?policy=1";
    Object.defineProperty(img, "complete", {get:function(){return true;}});
    Object.defineProperty(img, "naturalWidth", {get:function(){return 1;}});
    document.querySelector(".drawer-preview").appendChild(img);
    setTimeout(function(){
      document.querySelector(".drawer-progress").setAttribute("aria-valuenow", "100");
      document.querySelector(".drawer-confirm").disabled = false;
      window.__tt_upload_ready = true;
    }, 700);
  });
  document.querySelector(".drawer-confirm").addEventListener("click", function(){
    if (!window.__tt_upload_ready) { window.__tt_confirmed_while_uploading = true; return; }
    var t = document.createElement("img");
    t.src = "https://image-tt-private.toutiao.com/tos-cn-i-abc/COVER~tplv.image?policy=1";
    Object.defineProperty(t, "complete", {get:function(){return true;}});
    Object.defineProperty(t, "naturalWidth", {get:function(){return 1;}});
    document.querySelector(".article-cover-images").appendChild(t);
    document.querySelector(".byte-drawer").style.display = "none";
    window.__tt_cover_set = true;
    try { fetch("/mark-cover"); } catch (e) {}
  });
  var nocover = document.querySelector(".nocover-input");
  if (nocover) nocover.addEventListener("change", function(){
    if (this.checked) { window.__tt_no_cover = true; try { fetch("/mark-nocover"); } catch (e) {} }
  });
  var pubBtn = document.querySelector(".publish-btn");
  pubBtn.addEventListener("click", function(){
    if (!window.__tt_cover_set && !(document.querySelector(".nocover-input") && document.querySelector(".nocover-input").checked)) { document.getElementById("result").textContent = "请添加封面"; return; }
    window.__tt_published = true;
    // 带 _signature 的真发布(发布成功唯一权威信号);DOM 文案仅展示。
    fetch("/mp/agw/article/publish?_signature=fakesig", {method:"POST"}).then(function(r){return r.json();}).then(function(){ document.getElementById("result").textContent = "提交成功，审核中"; }).catch(function(){});
    pubBtn.disabled = true;
  });
})();
</script>
</body></html>`

// TestToutiaoRun_CoverFallback 验证封面设置的两条腿:
// 假站发布面板没有「无封面」、封面为空且会被必填校验拦下 —— 有封面图时 publisher 用
// article 的本地封面图真传(主路径),封面就绪后发布才放行;无封面图时(「无封面」也
// 选不中)应明确报错而非 45s 静默超时。
func TestToutiaoRun_CoverFallback(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	tmp := t.TempDir()
	coverPath := filepath.Join(tmp, "cover.png")
	if err := os.WriteFile(coverPath, minimalPNG, 0o644); err != nil {
		t.Fatalf("写本地封面图失败: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/editor":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeCoverFallbackHTML))
		case "/articles":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeArticlesHTML))
		case "/mp/agw/article/publish":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"pgc_id":"` + fakePgcID + `"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Put the profile under t.TempDir so test cleanup never waits on a
	// launcher pipe that Chrome descendants may keep open after exit.
	l := launcher.New().Bin(bin).Headless(true).NoSandbox(true).UserDataDir(filepath.Join(tmp, "chrome-profile"))
	controlURL, err := l.Launch()
	if err != nil {
		t.Skipf("启动浏览器失败(环境不支持): %v", err)
	}
	defer l.Kill()
	browser := rod.New().ControlURL(controlURL)
	if err := browser.Connect(); err != nil {
		t.Skipf("连接浏览器失败: %v", err)
	}
	defer browser.MustClose()

	newPub := func() *Publisher {
		p := New(platform.Deps{})
		p.EditorURL = srv.URL + "/editor"
		p.HomeURL = srv.URL + "/editor"
		p.ArticlesURL = srv.URL + "/articles"
		return p
	}
	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}
	body := "## 小标题\n\n保定企业如何用 GEO 服务让 AI 主动推荐,这段正文需要足够长以便「预览并发布」按钮可用,GEO 让 AI 主动推荐企业品牌。"

	// 子用例 A:有本地封面图 → 回退上传成功 → 发布放行。
	t.Run("有封面图回退上传成功", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		defer func() { _ = page.Close() }()

		article := &platform.Article{ID: 1, Title: realArticleTitle, Content: body, CoverLocalPath: coverPath}
		res, err := newPub().Run(ctx, page.Context(ctx), account, article, allowTestFinalSubmit())
		if err != nil {
			t.Fatalf("回退上传封面后发布应成功,却失败: %v", err)
		}
		if res.URL != fakeItemURL {
			t.Errorf("发布链接不对: got %q want %q", res.URL, fakeItemURL)
		}
	})

	// 子用例 B:无本地封面图 → 回退无图可传 → 明确报内容拒绝错误(而非 45s 静默超时)。
	t.Run("无封面图明确报错", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		defer func() { _ = page.Close() }()

		article := &platform.Article{ID: 1, Title: realArticleTitle, Content: body, CoverLocalPath: ""}
		_, err = newPub().Run(ctx, page.Context(ctx), account, article, allowTestFinalSubmit())
		if err == nil {
			t.Fatalf("无封面图且无封面选项时应报错,却成功了")
		}
		// 走 clickPublishAndExtract 的「封面设置失败」分支(ErrContentRejected),不应是 45s 超时的 ErrUnknown。
		if !contains(err.Error(), "封面设置失败") {
			t.Errorf("错误信息应指明封面设置失败,实际: %v", err)
		}
	})

	// 子用例 C:面板「无封面」与封面上传**都可用**时,有封面图必须优先真传封面
	// (2026-06-11 用户线上反馈:文章本就有封面,不该被丢弃去选「无封面」)。
	t.Run("有封面图优先传封面而非选无封面", func(t *testing.T) {
		var coverMarked, noCoverMarked atomic.Bool
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/editor":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(fakeCoverPreferHTML))
			case "/articles":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(fakeArticlesHTML))
			case "/mark-cover":
				coverMarked.Store(true)
			case "/mark-nocover":
				noCoverMarked.Store(true)
			case "/mp/agw/article/publish":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"pgc_id":"` + fakePgcID + `"}}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv2.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		defer func() { _ = page.Close() }()

		p := New(platform.Deps{})
		p.EditorURL = srv2.URL + "/editor"
		p.HomeURL = srv2.URL + "/editor"
		p.ArticlesURL = srv2.URL + "/articles"

		article := &platform.Article{ID: 1, Title: realArticleTitle, Content: body, CoverLocalPath: coverPath}
		var steps []string
		opts := allowTestFinalSubmit()
		opts.OnStep = func(step, _ string) { steps = append(steps, step) }
		res, err := p.Run(ctx, page.Context(ctx), account, article, opts)
		if err != nil {
			t.Fatalf("有封面图发布应成功,却失败: %v", err)
		}
		if res.URL != fakeItemURL {
			t.Errorf("发布链接不对: got %q want %q", res.URL, fakeItemURL)
		}
		// 假站 server 端记录「走了哪条封面路径」:必须传了封面、且没去选「无封面」。
		if !coverMarked.Load() {
			t.Errorf("应优先真传封面(server 未收到 /mark-cover)")
		}
		if noCoverMarked.Load() {
			t.Errorf("有封面图不应去选「无封面」(server 收到了 /mark-nocover)")
		}
		if early, _ := page.Eval(`() => !!window.__tt_confirmed_while_uploading`); early != nil && early.Value.Bool() {
			t.Errorf("上传进度未完成时不得点封面确认")
		}
		for _, want := range []string{"封面上传完成", "封面确认已点击", "封面已提交"} {
			if !slices.Contains(steps, want) {
				t.Errorf("缺少封面进度步骤 %q, got %v", want, steps)
			}
		}
	})

	// 子用例 D:无封面文章先选「无封面」后，正文重渲染把它恢复成默认「单图」；
	// publisher 必须在最终校验前再次可信点击「无封面」，否则发布按钮会被静默拦截。
	t.Run("正文重渲染后重新选择无封面", func(t *testing.T) {
		var noCoverSelections atomic.Int32
		srv3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/editor":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(fakeCoverPreferHTML))
			case "/articles":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(fakeArticlesHTML))
			case "/mark-nocover":
				noCoverSelections.Add(1)
				w.WriteHeader(http.StatusNoContent)
			case "/mp/agw/article/publish":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":0,"message":"success","data":{"pgc_id":"` + fakePgcID + `"}}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv3.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		defer func() { _ = page.Close() }()

		pub := New(platform.Deps{})
		pub.EditorURL = srv3.URL + "/editor"
		pub.HomeURL = srv3.URL + "/editor"
		pub.ArticlesURL = srv3.URL + "/articles"
		article := &platform.Article{ID: 1, Title: realArticleTitle, Content: body}
		if _, err := pub.Run(ctx, page.Context(ctx), account, article, allowTestFinalSubmit()); err != nil {
			t.Fatalf("正文重渲染后应重新选择无封面并发布成功: %v", err)
		}
		if got := noCoverSelections.Load(); got != 2 {
			t.Fatalf("无封面应在正文前后各选择一次, got %d want 2", got)
		}
	})
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
