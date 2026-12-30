package inlinestyle

import (
	"strings"
	"testing"
)

// mustContain 断言 got 含 want,失败时打印完整输出方便定位。
func mustContain(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Fatalf("期望包含 %q\n实际输出:\n%s", want, got)
	}
}

func mustNotContain(t *testing.T, got, want string) {
	t.Helper()
	if strings.Contains(got, want) {
		t.Fatalf("期望不包含 %q\n实际输出:\n%s", want, got)
	}
}

// 正文段落:首行缩进 + 行高 + 两端对齐 + 字号字距颜色全部上齐。
func TestParagraphGetsFullTypography(t *testing.T) {
	got := Apply(`<p>保定企业如何做好GEO优化,这是一个长期工程。</p>`)
	for _, want := range []string{
		"text-indent:2em", "line-height:1.8", "text-align:justify",
		"font-size:16px", "letter-spacing:0.5px", "color:#333333",
		"margin:0 0 18px",
	} {
		mustContain(t, got, want)
	}
	// 文本内容原样保留
	mustContain(t, got, "保定企业如何做好GEO优化,这是一个长期工程。")
}

// 纯图片段落:段落居中去缩进,img 块级居中;混排图保持行内。
func TestImageParagraphCenteredWithoutIndent(t *testing.T) {
	got := Apply(`<p><img src="/uploads/a.png" alt="配图"></p>`)
	mustContain(t, got, "text-align:center")
	mustContain(t, got, "text-indent:0")
	mustContain(t, got, "display:block")
	mustContain(t, got, "max-width:100%")
	mustNotContain(t, got, "text-indent:2em")

	inline := Apply(`<p>文字与<img src="/uploads/icon.png">混排</p>`)
	mustContain(t, inline, "text-indent:2em")
	mustContain(t, inline, "vertical-align:middle")
	// 混排图也要完整自描述 display/margin,否则目标页面的 img 元素级 CSS 会接管
	mustContain(t, inline, "display:inline-block")
	mustNotContain(t, inline, "display:block")
}

// goldmark 不开 WithUnsafe 时,图片行夹带裸 HTML 会渲染成注释节点;
// span 包图是 WYSIWYG 导出常见形态。两者都不能击穿"纯图片段落"判定。
func TestImageParagraphTolerantOfCommentsAndSpan(t *testing.T) {
	withComment := Apply(`<p><img src="/a.png"><!-- raw HTML omitted --></p>`)
	mustContain(t, withComment, "text-align:center")
	mustContain(t, withComment, "display:block")
	mustNotContain(t, withComment, "text-indent:2em")

	spanWrapped := Apply(`<p><span><img src="/a.png"></span></p>`)
	mustContain(t, spanWrapped, "text-align:center")
	mustContain(t, spanWrapped, "display:block")

	// span 里有文字仍是混排段
	mixed := Apply(`<p><span>文字</span><img src="/a.png"></p>`)
	mustContain(t, mixed, "text-indent:2em")
	mustNotContain(t, mixed, "display:block")
}

// 链接包图(<a><img></a>)同样按纯图片段落处理。
func TestLinkedImageParagraphIsImageBlock(t *testing.T) {
	got := Apply(`<p><a href="https://example.com"><img src="/uploads/a.png"></a></p>`)
	mustContain(t, got, "text-align:center")
	mustContain(t, got, "display:block")
}

// 引用内段落:不缩进、margin 收紧;blockquote 本体有左竖线和底色。
func TestBlockquoteContextResetsIndent(t *testing.T) {
	got := Apply(`<blockquote><p>引用的话。</p></blockquote>`)
	mustContain(t, got, "border-left:4px solid")
	mustContain(t, got, "background:#f7f8fa")
	mustContain(t, got, "margin:0 0 9px")
	mustNotContain(t, got, "text-indent:2em")
}

// 列表:ul 缩进、li 行高字号;li 内不出现首行缩进。
func TestListTypography(t *testing.T) {
	got := Apply(`<ul><li>第一项</li><li>第二项<p>松散段</p></li></ul>`)
	mustContain(t, got, "padding-left:2em")
	mustContain(t, got, `<li style="line-height:1.8`)
	mustNotContain(t, got, "text-indent:2em")
}

// 标题:层级字号递减,上间距大于下间距。
func TestHeadingScale(t *testing.T) {
	got := Apply(`<h1>一</h1><h2>二</h2><h3>三</h3><h4>四</h4>`)
	mustContain(t, got, "font-size:24px")     // h1 = 16+8
	mustContain(t, got, "font-size:21px")     // h2 = 16+5
	mustContain(t, got, "font-size:19px")     // h3 = 16+3
	mustContain(t, got, "font-size:17px")     // h4 = 16+1
	mustContain(t, got, "margin:32px 0 16px") // h2 亲下
}

// 代码:pre 有底色,pre 里的 code 不再套内联底色;正文内联 code 有底色。
func TestCodeStyling(t *testing.T) {
	got := Apply(`<pre><code>fmt.Println("hi")</code></pre><p>内联<code>x := 1</code>代码</p>`)
	mustContain(t, got, `<pre style="background:#f6f8fa`)
	mustContain(t, got, "overflow-x:auto")
	// pre 里的 code 裸着;内联 code 带 padding
	mustContain(t, got, "<code>fmt.Println")
	mustContain(t, got, `<code style="background:#f6f8fa;padding:2px 6px`)
}

// 表格:collapse + 框线 + 表头底色。
func TestTableStyling(t *testing.T) {
	got := Apply(`<table><thead><tr><th>列</th></tr></thead><tbody><tr><td>值</td></tr></tbody></table>`)
	mustContain(t, got, "border-collapse:collapse")
	mustContain(t, got, `<th style="border:1px solid #e0e3e8`)
	mustContain(t, got, `<td style="border:1px solid #e0e3e8`)
	mustContain(t, got, "font-weight:600")
}

// 已有非空 style 的标签绝不覆盖;空 style="" 视同缺失,正常注入。
func TestExistingStyleUntouched(t *testing.T) {
	got := Apply(`<p style="color:red">手工排版</p><p>普通段</p>`)
	mustContain(t, got, `<p style="color:red">`)
	mustContain(t, got, "text-indent:2em") // 第二段仍正常注入

	empty := Apply(`<p style="">空样式段</p>`)
	mustContain(t, empty, "text-indent:2em")
	mustContain(t, empty, "line-height:1.8")
}

// GFM 对齐表格:goldmark 给 th/td 渲染 style="text-align:...",必须合并而非跳过,
// 否则对齐表格整体丢框线/内边距/表头底色;且对齐声明放最后保持作者意图优先。
func TestAlignedTableCellsMergeStyles(t *testing.T) {
	got := Apply(`<table><thead><tr><th style="text-align:center">列</th></tr></thead>` +
		`<tbody><tr><td style="text-align:right">值</td></tr></tbody></table>`)
	mustContain(t, got, `border:1px solid #e0e3e8`)
	mustContain(t, got, `padding:8px 14px`)
	mustContain(t, got, "font-weight:600")    // 表头底色加粗仍注入
	mustContain(t, got, ";text-align:center") // 对齐声明保留且在注入样式之后
	mustContain(t, got, ";text-align:right")

	// 单元格上的其它手工样式仍然跳过不动
	manual := Apply(`<table><tbody><tr><td style="color:red">值</td></tr></tbody></table>`)
	mustContain(t, manual, `<td style="color:red">`)
}

// 整页文档不是片段:按片段解析会剥文档壳、把 <title>/<style> 混进正文,必须原样返回。
func TestFullPageDocumentUntouched(t *testing.T) {
	page := `<!DOCTYPE html><html><head><title>页内标题</title></head><body><p>正文</p></body></html>`
	if got := Apply(page); got != page {
		t.Fatalf("整页文档应原样返回:\n%s", got)
	}
}

// 幂等:二次 Apply 不产生任何变化(所有标签已带 style,全部跳过;
// 对齐单元格合并后的值不再匹配"纯对齐"签名,也不会二次合并)。
func TestIdempotent(t *testing.T) {
	src := `<h2 id="s1">小节</h2><p>正文段落。</p><p><img src="/a.png"></p><ul><li>项</li></ul>` +
		`<table><tbody><tr><td style="text-align:center">值</td></tr></tbody></table>`
	once := Apply(src)
	twice := Apply(once)
	if once != twice {
		t.Fatalf("Apply 不幂等:\n一次:%s\n两次:%s", once, twice)
	}
}

// 不增删内容:goldmark 风格输出装点后,剥掉 style 属性应与原文标签结构一致。
func TestNoContentMutation(t *testing.T) {
	src := `<h2 id="why">为什么</h2><p>因为<strong>重要</strong>。</p><hr><p>结尾&amp;收束</p>`
	got := Apply(src)
	for _, want := range []string{`id="why"`, "<strong>重要</strong>", "结尾&amp;收束", "<hr"} {
		mustContain(t, got, want)
	}
}

// 空输入与纯空白原样返回。
func TestEmptyInput(t *testing.T) {
	if Apply("") != "" {
		t.Fatal("空串应原样返回")
	}
	if Apply("  \n") != "  \n" {
		t.Fatal("纯空白应原样返回")
	}
}

// 关掉可选项:不缩进/不两端对齐/无字距的 Profile 不应输出对应属性。
func TestOptionalKnobsOff(t *testing.T) {
	p := DefaultProfile()
	p.FirstLineIndent = ""
	p.Justify = false
	p.LetterSpacing = ""
	got := p.Apply(`<p>段落</p>`)
	mustNotContain(t, got, "text-indent")
	mustNotContain(t, got, "text-align:justify")
	mustNotContain(t, got, "letter-spacing")
	mustContain(t, got, "line-height:1.8")
}
