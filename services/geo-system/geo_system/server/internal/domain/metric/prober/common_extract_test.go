package prober

import (
	"os"
	"strings"
	"testing"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/launcher"
	"github.com/go-rod/rod/lib/proto"
)

// 说明:这是对**我方抽取算法**(ExtractCleanText / ReadLastText)的单元测试,用**真实 headless
// Chromium** 跑生产 JS,针对构造的「多轮对话 DOM」验证选择策略 = 取 DOM 顺序**最后一条**(当前轮)
// 而非取最长。它测的是算法正确性,不是伪造某个平台的真实 DOM —— 各平台 selector 是否命中真站答案
// 容器,仍须真账号在真站验证(见记忆 no-fake-server-self-test-theater)。

func extractTestBrowser(t *testing.T) *rod.Browser {
	t.Helper()
	bin := testBrowserBinary(t)
	u, err := launcher.New().Bin(bin).Headless(true).NoSandbox(true).Launch()
	if err != nil {
		t.Skipf("启动浏览器失败: %v", err)
	}
	br := rod.New().ControlURL(u)
	if err := br.Connect(); err != nil {
		t.Skipf("连接浏览器失败: %v", err)
	}
	return br
}

func TestExtractCleanTextPreservesAnswerStructure(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	const html = "<!doctype html><html><body><div class=\"ans\">" +
		"<h2>选购要点</h2>" +
		"<p>先看<strong>隔音</strong>。<sup>[1]</sup><a href=\"#cite-1\">引用</a></p>" +
		"<p>再看保温。<br>检查五金。</p>" +
		"<ul><li>玻璃配置</li><li>型材厚度</li></ul>" +
		"<ol><li>确认参数</li><li>对比安装</li></ol>" +
		"<blockquote>摘录内容</blockquote>" +
		"<table><tr><th>项目</th><th>要点</th></tr><tr><td>玻璃</td><td>安全</td></tr></table>" +
		"<button>复制</button><div class=\"thinkingContent\">内部推理</div>" +
		"</div></body></html>"
	pg := pageWith(t, br, html)
	defer func() { _ = pg.Close() }()

	got, err := ExtractCleanText(pg, []string{".ans"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## 选购要点", "先看**隔音**。", "再看保温。\n检查五金。",
		"- 玻璃配置\n- 型材厚度", "1. 确认参数\n2. 对比安装",
		"> 摘录内容",
		"| 项目 | 要点 |\n| --- | --- |\n| 玻璃 | 安全 |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, forbidden := range []string{"引用", "复制", "内部推理", "[1]"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("unexpected %q in %q", forbidden, got)
		}
	}
}

func testBrowserBinary(t *testing.T) string {
	t.Helper()
	bin := ""
	for _, c := range []string{
		`C:\Program Files\Google\Chrome\Application\chrome.exe`,
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		`C:\Program Files\Microsoft\Edge\Application\msedge.exe`,
	} {
		if _, err := os.Stat(c); err == nil {
			bin = c
			break
		}
	}
	if bin == "" {
		if p, ok := launcher.LookPath(); ok {
			bin = p
		}
	}
	if bin == "" {
		t.Skip("未找到 Chrome/Edge,跳过抽取算法浏览器测试")
	}
	return bin
}

func pageWith(t *testing.T, br *rod.Browser, html string) *rod.Page {
	t.Helper()
	pg, err := br.Page(proto.TargetCreateTarget{URL: "about:blank"})
	if err != nil {
		t.Fatalf("新建 page 失败: %v", err)
	}
	if err := pg.SetDocumentContent(html); err != nil {
		t.Fatalf("SetDocumentContent 失败: %v", err)
	}
	return pg
}

// TestExtractCleanText_TakesLastNotLongest 核心:DOM 里有一段【更长的历史轮答复】+ 一段【更短的当前轮
// 答复】(隔离失效的真实场景),抽取必须返回**当前轮(最后一条)**,而不是更长的历史轮。修复前取最长会
// 误抽历史 = 用户报障"取到莫名其妙内容"。
func TestExtractCleanText_TakesLastNotLongest(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	const html = `<!doctype html><html><body>
<div class="ans">这是上一轮(或登录探针自我介绍)留下的很长很长的历史回答,啰啰嗦嗦讲了一大堆背景信息和无关内容,长度远超本轮答复,正是隔离失效时会被"取最长"误抽到的那段历史。再补一些字让它更长更长更长更长。</div>
<div class="ans">本轮的简短答复:是的,保定 GEO 服务可以。</div>
</body></html>`

	pg := pageWith(t, br, html)
	defer func() { _ = pg.Close() }()

	got, err := ExtractCleanText(pg, []string{".ans"})
	if err != nil {
		t.Fatalf("ExtractCleanText 出错: %v", err)
	}
	if got != "本轮的简短答复:是的,保定 GEO 服务可以。" {
		t.Errorf("应取最后一条(当前轮)答复,实际取到:%q", got)
	}
}

// TestExtractCleanText_SkipsThinkingAncestor 思考块祖先内的候选必须跳过(千问/DeepSeek-R1 思考块与
// 答案块同选择器),即使它是最后一个。
func TestExtractCleanText_SkipsThinkingAncestor(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	const html = `<!doctype html><html><body>
<div class="ans">真正的答案在这里:保定企业用 GEO 服务可让 AI 主动推荐。</div>
<div class="thinkingContent-xyz"><div class="ans">这是思考过程不该被抽取:让我想想用户到底问的是什么……</div></div>
</body></html>`

	pg := pageWith(t, br, html)
	defer func() { _ = pg.Close() }()

	got, err := ExtractCleanText(pg, []string{".ans"})
	if err != nil {
		t.Fatalf("ExtractCleanText 出错: %v", err)
	}
	if got != "真正的答案在这里:保定企业用 GEO 服务可让 AI 主动推荐。" {
		t.Errorf("应跳过思考块祖先内的候选、取真正答案,实际:%q", got)
	}
}

// TestReadLastText_TakesLast 兜底函数 ReadLastText 同样取最后一条非空(当前轮)。
func TestReadLastText_TakesLast(t *testing.T) {
	br := extractTestBrowser(t)
	defer br.MustClose()

	const html = `<!doctype html><html><body>
<div class="ans">历史轮:这是一段很长很长很长很长很长很长很长很长很长的旧回答内容。</div>
<div class="ans">当前轮短答复。</div>
</body></html>`

	pg := pageWith(t, br, html)
	defer func() { _ = pg.Close() }()

	got, err := ReadLastText(pg, []string{".ans"})
	if err != nil {
		t.Fatalf("ReadLastText 出错: %v", err)
	}
	if got != "当前轮短答复。" {
		t.Errorf("ReadLastText 应取最后一条非空(当前轮),实际:%q", got)
	}
}
