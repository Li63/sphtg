package toutiao

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
)

func TestSelectWorkDeclarationUsesTrustedClickAndVerifiesChecked(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/missing" {
			_, _ = w.Write([]byte(`<!doctype html><html><body><div>作品声明</div></body></html>`))
			return
		}
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<div><span>作品声明</span><label class="byte-checkbox">
  <input id="personal" type="checkbox"><span class="byte-checkbox-inner"></span><span>个人观点，仅供参考</span>
</label></div>
<script>document.getElementById('personal').addEventListener('click', e => document.body.dataset.trusted = String(e.isTrusted));</script>
</body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	p := &Publisher{}
	if !p.selectWorkDeclaration(page, personalOpinionStatement, 2*time.Second) {
		t.Fatal("应选择并确认作品声明")
	}
	checked := page.MustEval(`() => document.getElementById('personal').checked`).Bool()
	trusted := page.MustEval(`() => document.body.dataset.trusted || ''`).Str()
	if !checked || trusted != "true" {
		t.Fatalf("作品声明点击状态不对: checked=%v trusted=%q", checked, trusted)
	}

	if err := page.Navigate(srv.URL + "/missing"); err != nil {
		t.Fatalf("打开缺失声明页面失败: %v", err)
	}
	if p.selectWorkDeclaration(page, personalOpinionStatement, 300*time.Millisecond) {
		t.Fatal("缺少目标声明时必须失败关闭")
	}
}

func TestRealClickButtonWithCheckpointDispatchesTrustedPointerEvent(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<button id="confirm">确认发布</button>
<script>
document.getElementById('confirm').addEventListener('click', function (event) {
  document.body.dataset.clicked = 'yes';
  document.body.dataset.trusted = String(event.isTrusted);
});
</script></body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	publisher := &Publisher{}
	checkpointCalls := 0
	clicked, err := publisher.realClickButtonWithCheckpoint(page, "确认发布", 2*time.Second, func() error {
		checkpointCalls++
		return nil
	})
	if err != nil || !clicked {
		t.Fatalf("未点击到确认发布按钮: clicked=%v err=%v", clicked, err)
	}
	if checkpointCalls != 1 {
		t.Fatalf("最终提交检查点必须恰好执行一次,got=%d", checkpointCalls)
	}
	res, err := page.Eval(`() => document.body.dataset.clicked === 'yes' && document.body.dataset.trusted === 'true'`)
	if err != nil {
		t.Fatalf("读取点击结果失败: %v", err)
	}
	if !res.Value.Bool() {
		t.Fatalf("点击必须由可信指针事件触发,页面状态: %#v", res.Value)
	}

	// 重新加载假页面清掉第一次点击痕迹；检查点持久化失败时必须零点击，且不得在
	// 同一次调用里再次尝试检查点或指针事件。
	if err := page.Navigate(srv.URL); err != nil {
		t.Fatalf("重新加载假页面失败: %v", err)
	}
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待假页面重新加载失败: %v", err)
	}
	checkpointCalls = 0
	clicked, err = publisher.realClickButtonWithCheckpoint(page, "确认发布", 2*time.Second, func() error {
		checkpointCalls++
		return errors.New("checkpoint write failed")
	})
	if clicked || err == nil || !strings.Contains(err.Error(), "checkpoint write failed") {
		t.Fatalf("检查点失败必须阻止点击: clicked=%v err=%v", clicked, err)
	}
	if checkpointCalls != 1 {
		t.Fatalf("失败检查点也只能调用一次,got=%d", checkpointCalls)
	}
	res, err = page.Eval(`() => document.body.dataset.clicked || ''`)
	if err != nil || res.Value.Str() != "" {
		t.Fatalf("检查点失败后页面不应收到点击,got=%q err=%v", res.Value.Str(), err)
	}
}

func TestRealClickPublishConfirmAcceptsStrictInlineConfirmationFooter(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<button id="outside">确认发布</button>
<div class="publish-footer inline-editor">
  <button id="back">返回编辑</button><button id="confirm">确认发布</button>
</div>
<script>
for (const id of ['outside','confirm']) {
  document.getElementById(id).addEventListener('click', function (event) {
    document.body.dataset.clicked = id;
    document.body.dataset.trusted = String(event.isTrusted);
  });
}
</script></body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	clicked, err := (&Publisher{}).realClickPublishConfirm(page, "确认发布", 2*time.Second, func(string, string) error { return nil })
	if err != nil || !clicked {
		t.Fatalf("未点击到内联确认页按钮: clicked=%v err=%v", clicked, err)
	}
	res, err := page.Eval(`() => document.body.dataset.clicked + ':' + document.body.dataset.trusted`)
	if err != nil || res.Value.Str() != "confirm:true" {
		t.Fatalf("必须只点击内联确认页内的可信按钮,got=%q err=%v", res.Value.Str(), err)
	}
}

func TestRealClickPublishConfirmAcceptsInlinePreviewFooter(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<button id="outside">确认发布</button>
<div class="publish-footer inline-editor">
  <button class="publish-btn">预览</button>
  <button id="confirm" class="publish-btn publish-btn-last">确认发布</button>
</div>
<script>
for (const id of ['outside','confirm']) {
  document.getElementById(id).addEventListener('click', function (event) {
    document.body.dataset.clicked = id;
    document.body.dataset.trusted = String(event.isTrusted);
  });
}
</script></body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	clicked, err := (&Publisher{}).realClickPublishConfirm(page, "确认发布", 2*time.Second, func(string, string) error { return nil })
	if err != nil || !clicked {
		t.Fatalf("未点击到「预览 + 确认发布」内联确认键: clicked=%v err=%v", clicked, err)
	}
	res, err := page.Eval(`() => document.body.dataset.clicked + ':' + document.body.dataset.trusted`)
	if err != nil || res.Value.Str() != "confirm:true" {
		t.Fatalf("必须只点击内联确认页的最终可信按钮,got=%q err=%v", res.Value.Str(), err)
	}
}

func TestDismissDesktopNoticeWaitsForRemountedEditor(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<div class="ProseMirror">初始编辑器</div>
<div class="byte-modal-wrapper" role="dialog">
  <div>温馨提示</div><div>为了更好的体验，请使用电脑访问</div><button id="ok">确定</button>
</div>
<script>
document.getElementById('ok').addEventListener('click', function () {
  document.querySelector('.byte-modal-wrapper').remove();
  document.querySelector('.ProseMirror').remove();
  const loading = document.createElement('div'); loading.className = 'editor-loading';
  document.body.appendChild(loading);
  setTimeout(function () {
    loading.remove();
    const editor = document.createElement('div'); editor.className = 'ProseMirror';
    editor.textContent = '重挂载后编辑器'; document.body.appendChild(editor);
  }, 100);
});
</script></body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	if err := (&Publisher{}).dismissDesktopNoticeAndWaitEditor(page); err != nil {
		t.Fatalf("关闭电脑访问提示后应等到编辑器重新挂载: %v", err)
	}
	res, err := page.Eval(`() => document.querySelector('.ProseMirror')?.textContent || ''`)
	if err != nil || res.Value.Str() != "重挂载后编辑器" {
		t.Fatalf("必须在内容写入前等到新编辑器,got=%q err=%v", res.Value.Str(), err)
	}
}

func TestValidatePreSubmitRejectsVisibleSaveFailure(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<div>草稿保存失败</div>
<textarea placeholder="请输入标题">测试标题</textarea>
<div class="ProseMirror">测试正文</div>
<div class="article-cover-radio-group"><label class="byte-radio"><input type="radio" checked>无封面</label></div>
<button>预览并发布</button>
</body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	err = (&Publisher{}).validatePreSubmit(page)
	if err == nil || !strings.Contains(err.Error(), "保存失败") {
		t.Fatalf("可见保存失败必须阻断提交,实际错误: %v", err)
	}
}

func TestWatchDraftAPIRecognizesCurrentSignedFetch(t *testing.T) {
	bin := findBrowser()
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过浏览器集成测试")
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mp/agw/article/publish" {
			w.Header().Set("Content-Type", "application/json")
			if r.Header.Get("X-Test-Outcome") == "success" {
				_, _ = w.Write([]byte(`{"code":0,"data":{"content":"正文"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":7050,"message":"保存失败"}`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body>
<button id="autosave">自动保存</button><button id="publish">确认发布</button>
<script>
const endpoint = '/mp/agw/article/publish?msToken=test-token&a_bogus=test-signature';
document.getElementById('autosave').onclick = function () {
  const xhr = new XMLHttpRequest();
  xhr.open('POST', endpoint);
  xhr.send();
};
document.getElementById('publish').onclick = function () {
  fetch(endpoint, {method: 'POST', headers: {'X-Test-Outcome': 'success'}});
};
</script></body></html>`))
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

	page, err := browser.Page(proto.TargetCreateTarget{URL: srv.URL})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	defer func() { _ = page.Close() }()
	if err := page.WaitLoad(); err != nil {
		t.Fatalf("等待页面加载失败: %v", err)
	}

	publisher := New(platform.Deps{})
	stop := publisher.watchDraftAPI(page)
	defer stop()
	time.Sleep(100 * time.Millisecond)

	page.MustElement("#autosave").MustClick()
	time.Sleep(250 * time.Millisecond)
	if calls := publisher.publishCalls.Load(); calls != 0 {
		t.Fatalf("XHR auto-save 不应计作正式发布,calls=%d", calls)
	}
	if got := publisher.publishLast.Load(); got != nil {
		t.Fatalf("XHR auto-save 不应写入发布结果,got=%+v", got)
	}

	page.MustElement("#publish").MustClick()
	publisher.waitPublishOutcome(3 * time.Second)
	out, ok := publisher.publishLast.Load().(publishOutcome)
	if !ok || out.Code != 0 {
		t.Fatalf("新版 msToken+a_bogus fetch 的 code:0 应识别为成功,got=%+v", publisher.publishLast.Load())
	}
	if calls := publisher.publishCalls.Load(); calls != 1 {
		t.Fatalf("正式发布调用次数应为 1,got=%d", calls)
	}
}
