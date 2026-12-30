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
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

// fakeRobustEditorHTML 加固验证用假编辑器,针对 2026-06-11 生产翻车(3000字只进699字+保存失败+
// 插图丢)特化两点:
//
//	① **paste 可控拒收**:前 window.__reject_n 次 paste attempt 静默不 append(精确复现
//	   「编辑器进了保存失败/不可编辑态,后续 paste 被吞」),之后正常 append。用来验证
//	   pasteHTML 的「验证纯文本真增长 + 清场重试」——旧实现 dispatch 一调就返回成功,这种
//	   拒收态下会把后续段全部静默丢掉。
//	② **图片按钮无 SVG path 指纹**(path d 不以 M1 12.5l7.921 起首),只有 title/aria-label=
//	   「图片」(复现改版后工具栏 SVG 指纹漂移)。用来验证 uploadInlineImage 的标注兜底分支。
//
// __reject_n 由 URL query ?reject=N 注入(Run 一进来就 fillBody,测试没有中途注入的时机)。
const fakeRobustEditorHTML = `<!doctype html><html><head><meta charset="utf-8"><title>fake robust toutiao</title></head><body>
<textarea placeholder="请输入文章标题（2-30个字）" class="title-input" rows="1"></textarea>
<div class="syl-toolbar">
  <button class="syl-toolbar-button" type="button" title="加粗"><svg viewBox="0 0 24 24"><path d="M6 4h8a4 4 0 0 1 0 8H6z"></path></svg></button>
  <button class="syl-toolbar-button" type="button" title="图片" aria-label="图片"><svg viewBox="0 0 24 24"><path d="M99 3l2 2v14H4V3z"></path></svg></button>
</div>
<div class="ProseMirror" contenteditable="true" style="min-height:160px;border:1px solid #ccc"></div>
<div class="article-publish-footer">草稿已保存</div>
<div class="article-cover-radio-group" style="display:block">
  <label class="byte-radio"><input type="radio" name="cover" />无封面</label>
</div>
<div class="work-declaration"><span>作品声明</span>
  <label class="byte-checkbox"><input type="checkbox" /><span class="byte-checkbox-inner"></span><span>个人观点，仅供参考</span></label>
</div>
<button class="byte-btn-primary publish-btn" type="button">预览并发布</button>
<div id="modal-host"></div>
<script>
(function(){
  var params = new URLSearchParams(location.search);
  window.__reject_n = parseInt(params.get('reject') || '0', 10);
  window.__paste_attempts = 0;
  var pm = document.querySelector('.ProseMirror');
  // paste:前 __reject_n 次 attempt 静默拒收(不 append),之后正常解析 text/html 追加。
  pm.addEventListener('paste', function(e){
    e.preventDefault();
    window.__paste_attempts++;
    if (window.__paste_attempts <= window.__reject_n) return; // 拒收态:吞掉,内容不增长
    var html = e.clipboardData ? e.clipboardData.getData('text/html') : '';
    if (html) pm.insertAdjacentHTML('beforeend', html);
  });
  // 图片按钮:**只有 title=图片,无 SVG 指纹** → 走 publisher 的标注兜底分支。
  document.querySelectorAll('.syl-toolbar-button').forEach(function(b){
    if ((b.getAttribute('title')||'').indexOf('图片') < 0) return;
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
        window.__n = (window.__n || 0) + 1;
        host.querySelector('.upload-preview').src =
          'https://image-tt-private.toutiao.com/tos-cn-i-abc/ROBUST' + window.__n + '~tplv-obj.image?policy=1';
      });
      host.querySelector('.byte-modal-footer .byte-btn-primary').addEventListener('click', function(){
        var src = host.querySelector('.upload-preview').src || '';
        if (src.indexOf('image-tt-private') >= 0) {
          var img = document.createElement('img'); img.src = src; pm.appendChild(img);
        }
        host.innerHTML = '';
      });
      host.querySelector('.byte-modal-footer .byte-btn-default').addEventListener('click', function(){ host.innerHTML = ''; });
    });
  });
})();
</script>
</body></html>`

// TestToutiaoFillBody_PasteRetryAndImageFallback 端到端(假编辑器 + 真 Chrome,dry-run 停编辑器页)
// 验证 2026-06-11 三处加固:
//
//	① 前 2 次 paste 被拒(保存失败态)→ pasteHTML 重试恢复 → 三个文字段 + 两张插图全部进入正文;
//	② paste 永远被拒 → fillBody 明确报「内容未增长」并带段号,绝不静默发残文;
//	③ 图片按钮无 SVG 指纹只有 title → 标注兜底命中,插图照常 commit 出 <img>。
//
// 需本机 Chrome/Edge;无则 Skip。
func TestToutiaoFillBody_PasteRetryAndImageFallback(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	tmp := t.TempDir()
	img1 := filepath.Join(tmp, "img1.png")
	img2 := filepath.Join(tmp, "img2.png")
	for _, p := range []string{img1, img2} {
		if err := os.WriteFile(p, minimalPNG, 0o644); err != nil {
			t.Fatalf("写本地图失败: %v", err)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/editor") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(fakeRobustEditorHTML))
			return
		}
		http.NotFound(w, r)
	}))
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

	account := &platform.Account{ID: 1, PlatformCode: Code, AccountName: "测试号"}
	// 三个文字段被两张独立图片行打断 → splitBodySegments 切成 [文字,图,文字,图,文字],
	// 每个文字段单独 pasteHTML(都会经历 reject 逻辑),两图各 uploadInlineImage。
	body := "## 第一节AAA\n\n第一段正文内容,需要足够长占位让预览并发布可用。\n\n" +
		"![](http://x/img1.png)\n\n" +
		"## 第二节BBB\n\n第二段正文内容,GEO 让 AI 主动推荐企业品牌。\n\n" +
		"![](http://x/img2.png)\n\n" +
		"## 第三节CCC\n\n第三段正文内容,保定企业实战案例收尾。"
	inline := map[string]string{"http://x/img1.png": img1, "http://x/img2.png": img2}

	newPub := func(query string) *Publisher {
		p := New(platform.Deps{})
		p.EditorURL = srv.URL + "/editor" + query
		p.HomeURL = srv.URL + "/editor"
		p.ArticlesURL = srv.URL + "/editor"
		return p
	}

	// 子用例 A:前 2 次 paste 被拒,重试恢复,三段文字 + 两图全部进入正文。
	t.Run("前2次paste被拒_重试恢复内容完整", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		defer func() { _ = page.Close() }()

		article := &platform.Article{ID: 1, Title: "加固验证测试标题", Content: body, InlineImages: inline}
		res, err := newPub("?reject=2").Run(ctx, page.Context(ctx), account, article, platform.PublishOpts{DryRun: true})
		if err != nil {
			t.Fatalf("前2次paste被拒应靠重试恢复,却失败: %v", err)
		}
		if res.PlatformPostID != "dry-run" {
			t.Errorf("dry-run 应返回 PlatformPostID=dry-run,实际 %q", res.PlatformPostID)
		}
		// 断言正文:三段文字标题全在 + 两张图 commit 出 <img>。
		got, e := page.Context(ctx).Eval(`() => { const pm = document.querySelector('.ProseMirror'); return JSON.stringify({text: pm.innerText, imgs: pm.querySelectorAll('img').length, attempts: window.__paste_attempts}); }`)
		if e != nil {
			t.Fatalf("读取正文失败: %v", e)
		}
		s := got.Value.Str()
		for _, kw := range []string{"第一节AAA", "第二节BBB", "第三节CCC"} {
			if !strings.Contains(s, kw) {
				t.Errorf("正文缺失段落 %q(重试未把该段灌进去): %s", kw, s)
			}
		}
		if !strings.Contains(s, `"imgs":2`) {
			t.Errorf("应有 2 张插图 commit(图片按钮标注兜底命中),实际: %s", s)
		}
	})

	// 子用例 B:paste 永远被拒 → 明确报「内容未增长」并带段号,绝不发残文。
	t.Run("paste永远被拒_明确报错不发残文", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		page, err := browser.Page(proto.TargetCreateTarget{URL: "about:blank"})
		if err != nil {
			t.Fatalf("新建 page 失败: %v", err)
		}
		defer func() { _ = page.Close() }()

		article := &platform.Article{ID: 1, Title: "加固验证测试标题", Content: body, InlineImages: inline}
		_, err = newPub("?reject=999").Run(ctx, page.Context(ctx), account, article, platform.PublishOpts{DryRun: true})
		if err == nil {
			t.Fatalf("paste 永远被拒时应报错,却成功了(发了残文)")
		}
		if !strings.Contains(err.Error(), "未增长") {
			t.Errorf("错误应指明内容未增长,实际: %v", err)
		}
		if !strings.Contains(err.Error(), "第 1 个文字段") {
			t.Errorf("错误应带失败段号,实际: %v", err)
		}
	})
}
