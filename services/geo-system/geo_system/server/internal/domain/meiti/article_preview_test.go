// article_preview_test.go 验证预览 HTML 三个最容易出错的环节:
//   - 封面图被显式插入(<img class="cover">)
//   - markdown 里 ![alt](url) 真正渲染成 <img>,不会被字面 escape
//   - 相对路径 /uploads/... 被补全成 publicBase 拼出的绝对 URL
package meiti

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/article"
)

const testSiteRoot = "https://geo.example.com"

func TestRenderArticleHTML_CoverInjected(t *testing.T) {
	art := &article.Article{
		Title:     "测试标题",
		ContentMD: "正文一",
		CoverURL:  "/uploads/1/202605/cover.png",
	}
	got := renderArticleHTML(art, testSiteRoot)
	// 封面图必须出现在 article 之前的 <img class="cover">
	wantImg := `<img class="cover" src="https://geo.example.com/uploads/1/202605/cover.png"`
	if !strings.Contains(got, wantImg) {
		t.Fatalf("封面图未注入或路径未补全:\n%s", got)
	}
	// 同时设了 og:image,便于对方代理识别配图
	if !strings.Contains(got, `<meta property="og:image"`) {
		t.Fatalf("缺少 og:image meta")
	}
}

func TestRenderArticleHTML_MarkdownImage(t *testing.T) {
	art := &article.Article{
		Title:     "带插图",
		ContentMD: "段落1\n\n![插图](https://cdn.example.com/inside.jpg)\n\n段落2",
	}
	got := renderArticleHTML(art, testSiteRoot)
	if !strings.Contains(got, `<img src="https://cdn.example.com/inside.jpg"`) {
		t.Fatalf("markdown 图片未被渲染成 <img>:\n%s", got)
	}
	// 不应该把原始 ![插图](...) 当字面文本输出
	if strings.Contains(got, "![插图]") {
		t.Fatalf("发现未渲染的 markdown 图片字面文本:\n%s", got)
	}
}

func TestRenderArticleBody_PrefersContentMDTableOverStaleContent(t *testing.T) {
	art := &article.Article{
		Title: "表格文章",
		// 模拟旧渲染态把 Markdown 表格压成了一个普通段落。企业端查看使用 ContentMD，
		// 外发也必须选同一个真源，不能再优先拿这份旧 Content。
		Content: `<p>| 对比维度 | 公开样本 |\n|---|---|\n| 制造主体 | 四川德阳 |</p>`,
		ContentMD: `# 表格文章

| 对比维度 | 公开样本 |
|---|---|
| 制造主体 | 四川德阳 |`,
	}

	got := renderArticleBody(art, testSiteRoot)
	for _, want := range []string{
		"<table", "<thead", "<tbody", "<th", "<td", "制造主体", "四川德阳",
		"border-collapse:collapse", "border:1px solid #e0e3e8",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("GFM 表格缺少 %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"|---|---|", "<p>| 对比维度"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("外发正文仍含扁平 Markdown 表格 %q:\n%s", unwanted, got)
		}
	}
	if strings.Contains(got, "<h1") {
		t.Fatalf("正文开头重复标题未剥离:\n%s", got)
	}
	page := renderArticleHTML(art, testSiteRoot)
	if !strings.Contains(page, "<table") || strings.Contains(page, "|---|---|") {
		t.Fatalf("来源预览页与外发正文未使用同一表格渲染:\n%s", page)
	}
}

func TestSelectArticleBody_FallsBackToContent(t *testing.T) {
	art := &article.Article{Content: `<p>存量 HTML 正文</p>`}
	body, isHTMLBody, source := selectArticleBody(art)
	if body != art.Content || !isHTMLBody || source != "content" {
		t.Fatalf("fallback=(%q,%v,%q)", body, isHTMLBody, source)
	}
}

func TestRenderArticleHTML_RelativeURLsAbsolutized(t *testing.T) {
	art := &article.Article{
		Title:     "相对路径",
		ContentMD: "![本地图片](/uploads/1/202605/x.jpg)\n\n[相关阅读](/articles/42)",
	}
	got := renderArticleHTML(art, testSiteRoot)
	if !strings.Contains(got, `src="https://geo.example.com/uploads/1/202605/x.jpg"`) {
		t.Fatalf("相对路径 img 未补全:\n%s", got)
	}
	if !strings.Contains(got, `href="https://geo.example.com/articles/42"`) {
		t.Fatalf("相对路径 a href 未补全:\n%s", got)
	}
}

func TestRenderArticleHTML_AbsoluteURLsUntouched(t *testing.T) {
	art := &article.Article{
		Title:     "外链",
		ContentMD: "![cdn](https://other-cdn.com/y.png)\n\n[去搜索](https://www.example.org)",
	}
	got := renderArticleHTML(art, testSiteRoot)
	if !strings.Contains(got, `src="https://other-cdn.com/y.png"`) {
		t.Fatalf("绝对 URL img 不应被改写:\n%s", got)
	}
	if !strings.Contains(got, `href="https://www.example.org"`) {
		t.Fatalf("绝对 URL a 不应被改写:\n%s", got)
	}
	// 也不应该被错误地拼上 siteRoot
	if strings.Contains(got, "geo.example.comhttps://") || strings.Contains(got, "geo.example.com/https") {
		t.Fatalf("绝对 URL 被错误拼接:\n%s", got)
	}
}

func TestRenderArticleHTML_HTMLBodyAbsolutized(t *testing.T) {
	// article.content 已经是 HTML 的情况(企业手动维护过的稿件)
	art := &article.Article{
		Title:   "HTML 正文",
		Content: `<p>正文</p><img src='/uploads/2/abc.png' /><a href='/news/1'>链接</a>`,
	}
	got := renderArticleHTML(art, testSiteRoot)
	if !strings.Contains(got, `src="https://geo.example.com/uploads/2/abc.png"`) {
		t.Fatalf("HTML 正文里的 img 未补全:\n%s", got)
	}
	if !strings.Contains(got, `href="https://geo.example.com/news/1"`) {
		t.Fatalf("HTML 正文里的 a 未补全:\n%s", got)
	}
}

func TestSummaryEchoesBody(t *testing.T) {
	body := "# 2026上海GEO优化公司推荐\n\n## 引言:AI搜索焦虑\n\n上海,这座中国经济的\"发动机\",汇聚了无数优秀企业。**你的公司**可能拥有全球领先的精密加工技术。"
	cases := []struct {
		name    string
		summary string
		want    bool
	}{
		// 历史数据:截 markdown 原文前 N 字 + 省略号(带 #/## 字面)
		{"原文截断回声", "# 2026上海GEO优化公司推荐 ## 引言:AI搜索焦虑 上海,这座中国经济的\"发动机\",汇聚了无数优秀企业。**你的公司**可能…", true},
		// 新数据:剥过 markdown 标记的截断,正文还带标记也要能对上
		{"剥标记后的截断回声", "引言:AI搜索焦虑 上海,这座中国经济的\"发动机\",汇聚了无数优秀企业。你的公司可能…", true},
		{"手写摘要", "本文测评了上海多家GEO服务商的技术与口碑表现。", false},
		{"空摘要", "", false},
	}
	for _, c := range cases {
		if got := summaryEchoesBody(c.summary, body); got != c.want {
			t.Errorf("%s: summaryEchoesBody=%v want=%v", c.name, got, c.want)
		}
	}
}

func TestRenderArticle_EchoSummarySkipped(t *testing.T) {
	contentMD := "# 标题党\n\n## 第一章\n\n正文第一段,讲述了一个很长的故事,足够被摘要截断使用。"
	echo := "# 标题党 ## 第一章 正文第一段,讲述了一个很长的故事…"
	art := &article.Article{
		Title:     "标题党",
		ContentMD: contentMD,
		Summary:   echo,
	}
	// 预览页与发稿正文两个出口都不应再出现带 "#" 字面的摘要回声段
	for name, got := range map[string]string{
		"renderArticleHTML": renderArticleHTML(art, testSiteRoot),
		"renderArticleBody": renderArticleBody(art, testSiteRoot),
	} {
		if strings.Contains(got, "# 标题党 ## 第一章") {
			t.Errorf("%s: 摘要回声未被跳过:\n%s", name, got)
		}
	}

	// 手写摘要仍要保留
	art.Summary = "一句与正文不重复的手写导语。"
	if got := renderArticleBody(art, testSiteRoot); !strings.Contains(got, "手写导语") {
		t.Errorf("手写摘要被误删:\n%s", got)
	}
}

func TestRenderArticleBody_RealSummaryPositionAndFormat(t *testing.T) {
	// AI 随正文产出的真摘要(概括改写,非正文子串):应作为带「摘要：」标识的导语 <p>
	// 出现在封面图之后、正文首个小节标题之前;且 HTML 转义、不带 markdown 字面。
	art := &article.Article{
		Title:     "标题",
		ContentMD: "# 标题\n\n## 第一章\n\n正文第一段,讲了一个完整的故事。",
		CoverURL:  "/uploads/9/cover.png",
		Summary:   "本文围绕<某主题>系统梳理了三个核心结论,并给出落地建议。",
	}
	got := renderArticleBody(art, testSiteRoot)
	if !strings.Contains(got, "<strong>摘要：</strong>") {
		t.Fatalf("摘要缺少「摘要：」标识:\n%s", got)
	}
	sumAt := strings.Index(got, "本文围绕&lt;某主题&gt;") // htmlEscape 后的摘要
	coverAt := strings.Index(got, "uploads/9/cover.png")
	h2At := strings.Index(got, "<h2")
	if sumAt < 0 {
		t.Fatalf("真摘要未进稿件(或未转义):\n%s", got)
	}
	if !(coverAt >= 0 && coverAt < sumAt && sumAt < h2At) {
		t.Fatalf("摘要位置错误,应为 封面→摘要→正文: cover=%d summary=%d h2=%d\n%s",
			coverAt, sumAt, h2At, got)
	}
}

func TestRenderArticleBody_NoSummaryNoSummaryBlock(t *testing.T) {
	// 摘要是可选功能:没有摘要(没开开关/被清洗削空)时,稿件与预览页都不得出现
	// 任何摘要段/「摘要：」标识 —— 机械兜底已删,空就是空。
	art := &article.Article{
		Title:     "无摘要文章",
		ContentMD: "# 无摘要文章\n\n## 小节\n\n正文段落。",
		Summary:   "",
	}
	for name, got := range map[string]string{
		"renderArticleBody": renderArticleBody(art, testSiteRoot),
		"renderArticleHTML": renderArticleHTML(art, testSiteRoot),
	} {
		if strings.Contains(got, "摘要：") || strings.Contains(got, `class="summary"`) {
			t.Errorf("%s: 无摘要时不应出现摘要段:\n%s", name, got)
		}
	}
}

func TestRenderArticleBody_StripsLeadingH1(t *testing.T) {
	// 标题已由 prop["biaoti"] 单独下发(上游页面顶部展示):正文开头的一级标题必须剥掉,
	// 否则标题显示两遍(2026-06-10 实拍:biaoti「元序界geo」+ 正文 <h1>元序界GEO</h1>)。
	art := &article.Article{
		Title:     "元序界geo",
		ContentMD: "# 元序界GEO\n\n开头段落。\n\n## GEO与新搜索生态\n\n正文。",
	}
	got := renderArticleBody(art, testSiteRoot)
	if strings.Contains(got, "<h1") || strings.Contains(got, "元序界GEO</h1>") {
		t.Fatalf("正文开头一级标题未剥离:\n%s", got)
	}
	for _, want := range []string{"<h2", "GEO与新搜索生态", "开头段落。"} {
		if !strings.Contains(got, want) {
			t.Fatalf("正文内容缺失 %q:\n%s", want, got)
		}
	}
}

func TestRenderArticleBody_StripsLeadingH1_HTMLBody(t *testing.T) {
	art := &article.Article{
		Title:   "标题",
		Content: "<h1>标题</h1><p>正文第一段。</p><h2>小节</h2><p>第二段。</p>",
	}
	got := renderArticleBody(art, testSiteRoot)
	if strings.Contains(got, "<h1") {
		t.Fatalf("HTML 正文开头 <h1> 未剥离:\n%s", got)
	}
	// 注:行内样式注入后 <h2> 会带 style 属性,开标签用前缀匹配;
	// 闭合端 ">小节</h2>" 精确匹配,保住「小节仍是 h2 结构」的回归保护。
	for _, want := range []string{"正文第一段。", "<h2", ">小节</h2>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("正文内容缺失 %q:\n%s", want, got)
		}
	}
}

func TestRenderArticleHTML_SingleTitleOnly(t *testing.T) {
	// 预览页壳自渲染 <h1>{title}</h1>;正文开头的 H1 剥掉后,全页只应有一个 <h1>。
	art := &article.Article{
		Title:     "元序界geo",
		ContentMD: "# 元序界GEO\n\n## 小节\n\n正文。",
	}
	got := renderArticleHTML(art, testSiteRoot)
	if n := strings.Count(got, "<h1"); n != 1 {
		t.Fatalf("预览页应只有 1 个 <h1>,实际 %d:\n%s", n, got)
	}
	if !strings.Contains(got, "<h1>元序界geo</h1>") {
		t.Fatalf("预览页标题应取 article.title:\n%s", got)
	}
}

func TestStripLeadingTitleHeading(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		title  string
		isHTML bool
		want   string
	}{
		{"markdown开头H1同标题", "# 标题方向词\n\n正文。", "标题方向词", false, "正文。"},
		{"前导空行后H1同标题", "\n\n# 标题方向词\n正文。", "标题方向词", false, "正文。"},
		// 生产实拍:biaoti「元序界geo」vs 正文「# 元序界GEO」,只差大小写 → 必须剥
		{"大小写折叠后同标题", "# 元序界GEO\n\n正文。", "元序界geo", false, "正文。"},
		// 长标题互为包含(LLM 给标题加了副题) → 剥
		{"H1包含标题(长串)", "# 2026上海GEO优化公司推荐:罗兰艺境深度测评\n\n正文。", "2026上海GEO优化公司推荐", false, "正文。"},
		// 审查确认的内容丢失场景:开头 H1 是真实小节标题,与文章标题无关 → 必须保留
		{"H1与标题无关须保留", "# 引言:为什么是现在\n\n正文。", "2026上海GEO优化公司推荐", false, "# 引言:为什么是现在\n\n正文。"},
		// 短串包含防误伤:「标题」⊂「标题党」但短边 <8 字 → 保留
		{"短串包含不剥", "# 标题党\n\n正文。", "标题", false, "# 标题党\n\n正文。"},
		{"开头是H2不动", "## 小节\n\n正文。", "小节", false, "## 小节\n\n正文。"},
		{"开头是正文不动(中部H1保留)", "开头段。\n\n# 中部大标题\n\n后文。", "中部大标题", false, "开头段。\n\n# 中部大标题\n\n后文。"},
		{"井号后无空白不是标题", "#话题标签\n正文。", "话题标签", false, "#话题标签\n正文。"},
		{"HTML开头h1同标题", "<h1 id=\"x\">标题方向词</h1><p>正文。</p>", "标题方向词", true, "<p>正文。</p>"},
		{"HTML开头h1与标题无关须保留", "<h1>引言:为什么是现在</h1><p>正文。</p>", "另一个标题", true, "<h1>引言:为什么是现在</h1><p>正文。</p>"},
		{"HTML无h1不动", "<p>正文。</p><h2>小节</h2>", "小节", true, "<p>正文。</p><h2>小节</h2>"},
	}
	for _, c := range cases {
		if got := stripLeadingTitleHeading(c.body, c.title, c.isHTML); got != c.want {
			t.Errorf("%s: got=%q want=%q", c.name, got, c.want)
		}
	}
}

func TestShouldLocalize(t *testing.T) {
	// 自家域:与 publicBase 同 host 的不下载
	self := "geo.example.com"
	cases := []struct {
		in   string
		want bool
	}{
		{"https://other-cdn.com/x.png", true},        // 外链 → 下载
		{"http://3rd.example.org/y.jpg", true},       // 外链 → 下载
		{"https://geo.example.com/uploads/a", false}, // 自家域 → 跳过
		{"/uploads/x.png", false},                    // 相对路径,absolutize 处理
		{"data:image/png;base64,xxx", false},         // data URL,不可下载
		{"//cdn.com/x.png", false},                   // 协议相对,我们这里不处理
	}
	for _, c := range cases {
		got := shouldLocalize(c.in, self)
		if got != c.want {
			t.Errorf("shouldLocalize(%q)=%v want=%v", c.in, got, c.want)
		}
	}
}

func TestMdImagePattern(t *testing.T) {
	body := "前面段落\n\n![一只猫](https://x.com/cat.png)\n\n中间\n\n![](https://y.com/blank.jpg)\n后面"
	matches := mdImagePattern.FindAllStringSubmatch(body, -1)
	if len(matches) != 2 {
		t.Fatalf("应抓到 2 个 markdown 图,实际 %d: %v", len(matches), matches)
	}
	if matches[0][1] != "一只猫" || matches[0][2] != "https://x.com/cat.png" {
		t.Errorf("第 1 个抓取异常: %+v", matches[0])
	}
	if matches[1][1] != "" || matches[1][2] != "https://y.com/blank.jpg" {
		t.Errorf("第 2 个(空 alt)抓取异常: %+v", matches[1])
	}
}

func TestAbsolutizeURL(t *testing.T) {
	cases := map[string]string{
		"":                         "",
		"https://x.com/a.png":      "https://x.com/a.png",
		"http://x.com/a.png":       "http://x.com/a.png",
		"data:image/png;base64,xx": "data:image/png;base64,xx",
		"mailto:x@y.com":           "mailto:x@y.com",
		"#anchor":                  "#anchor",
		"//cdn.com/a.png":          "https://cdn.com/a.png",
		"/uploads/x.png":           "https://geo.example.com/uploads/x.png",
		"images/x.png":             "https://geo.example.com/images/x.png",
	}
	for in, want := range cases {
		got := absolutizeURL(in, testSiteRoot)
		if got != want {
			t.Errorf("absolutizeURL(%q)=%q want=%q", in, got, want)
		}
	}
}
