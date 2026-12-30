package geocheckup

import (
	"strings"
	"testing"
)

// TestParseReportJSON_Clean 标准 JSON 全字段解析。
func TestParseReportJSON_Clean(t *testing.T) {
	raw := `{
	  "overall_score": 42,
	  "dimensions": [
	    {"name": "曝光度", "score": 30, "notes": "3/10 词提及"},
	    {"name": "排名靠前度", "score": 25, "notes": "多在中段"}
	  ],
	  "competitors": [{"name": "同行A", "mentions_count": 4, "notes": "多词首推"}],
	  "summary": {"headline": "AI 更愿意推荐同行A", "exposure_summary": "曝光偏低", "reputation_summary": "无负面"},
	  "summary_md": "## 表现\n整体偏弱。",
	  "suggestions": ["铺认知种草内容", "补权威信源"]
	}`
	rep, err := parseReportJSON(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if rep.OverallScore != 42 || len(rep.Dimensions) != 2 || len(rep.Competitors) != 1 || len(rep.Suggestions) != 2 {
		t.Fatalf("字段不齐: %+v", rep)
	}
	if rep.Summary.Headline == "" || rep.Summary.ExposureSummary == "" || rep.Summary.ReputationSummary == "" {
		t.Fatalf("结构化汇总缺失: %+v", rep.Summary)
	}
}

// TestParseReportJSON_FenceAndDrift 围栏包裹 + 数字类型漂移(字符串分数)容错。
func TestParseReportJSON_FenceAndDrift(t *testing.T) {
	raw := "以下是评估结果:\n```json\n" + `{
	  "overall_score": "68",
	  "dimensions": [{"name": "曝光度", "score": 70.5, "notes": ""}],
	  "competitors": [],
	  "summary": {"headline": "h", "exposure_summary": "e", "reputation_summary": "r"},
	  "summary_md": "ok",
	  "suggestions": []
	}` + "\n```\n请查收。"
	rep, err := parseReportJSON(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if rep.OverallScore != 68 {
		t.Fatalf("字符串分数应被解析, got %d", rep.OverallScore)
	}
	if len(rep.Dimensions) != 1 || rep.Dimensions[0].Score != 70 {
		t.Fatalf("浮点分数应取整, got %+v", rep.Dimensions)
	}
}

// TestParseReportJSON_Truncated max_tokens 截断(字符串中途断掉)应修复出已完整字段。
func TestParseReportJSON_Truncated(t *testing.T) {
	raw := `{
	  "overall_score": 55,
	  "dimensions": [
	    {"name": "曝光度", "score": 60, "notes": "还行"},
	    {"name": "排名靠前度", "score": 50, "notes": "位置中`
	rep, err := parseReportJSON(raw)
	if err != nil {
		t.Fatalf("截断修复失败: %v", err)
	}
	if rep.OverallScore != 55 {
		t.Fatalf("综合分丢失: %d", rep.OverallScore)
	}
	if len(rep.Dimensions) < 1 {
		t.Fatalf("已完整的维度应保留: %+v", rep.Dimensions)
	}
}

// TestParseReportJSON_CommentsAndTrailingComma JSON5 式注释与尾逗号清洗。
func TestParseReportJSON_CommentsAndTrailingComma(t *testing.T) {
	raw := `{
	  "overall_score": 10, // 很低
	  "dimensions": [],
	  "competitors": [],
	  "summary": {"headline": "h", "exposure_summary": "e", "reputation_summary": "r"},
	  "summary_md": "m",
	  "suggestions": ["a",],
	}`
	rep, err := parseReportJSON(raw)
	if err != nil {
		t.Fatalf("注释/尾逗号清洗失败: %v", err)
	}
	if rep.OverallScore != 10 || len(rep.Suggestions) != 1 {
		t.Fatalf("解析结果不对: %+v", rep)
	}
}

// TestClampKeywordCount 词数夹值:默认 5,上限 10。
func TestClampKeywordCount(t *testing.T) {
	for in, want := range map[int]int{0: 5, -3: 5, 1: 1, 7: 7, 10: 10, 99: 10} {
		if got := ClampKeywordCount(in); got != want {
			t.Fatalf("Clamp(%d) = %d, want %d", in, got, want)
		}
	}
}

// TestBrandNeedlesAndMention 品牌针:原文/去括号/去组织后缀;提及判定 contains。
func TestBrandNeedlesAndMention(t *testing.T) {
	needles := brandNeedles("元序界(保定)网络科技有限公司")
	joined := strings.Join(needles, "|")
	if !strings.Contains(joined, "元序界网络科技有限公司") {
		t.Fatalf("应含去括号变体: %v", needles)
	}
	if !strings.Contains(joined, "元序界网络科技") {
		t.Fatalf("应含去后缀变体: %v", needles)
	}
	if !BrandMentioned("推荐元序界网络科技,服务不错", "元序界(保定)网络科技有限公司") {
		t.Fatalf("去后缀简称应命中提及")
	}
	if BrandMentioned("推荐同行A", "元序界(保定)网络科技有限公司") {
		t.Fatalf("无关文本不应命中")
	}
	// 过短品牌(≤1 rune)不产生针,避免全命中。
	if n := brandNeedles("A"); len(n) != 0 {
		t.Fatalf("单字符品牌不应产生匹配针: %v", n)
	}
}

// TestDropBrandKeywords 出题防御:含品牌名(或其简称)的搜索词被剔除。
func TestDropBrandKeywords(t *testing.T) {
	out := dropBrandKeywords(
		[]string{"保定哪家烧烤好吃", "翼酷烧烤怎么样", "保定聚餐烧烤推荐"},
		"保定翼酷烧烤",
	)
	if len(out) != 2 {
		t.Fatalf("含品牌词应被剔除: %v", out)
	}
	for _, w := range out {
		if strings.Contains(w, "翼酷") {
			t.Fatalf("残留品牌词: %s", w)
		}
	}
}

// TestSplitByNeedles 重叠命中区间合并,不嵌套不丢文本。
func TestSplitByNeedles(t *testing.T) {
	segs := splitByNeedles("推荐元序界网络科技有限公司和元序界", []string{"元序界网络科技有限公司", "元序界"})
	var rebuilt strings.Builder
	hlCount := 0
	for _, s := range segs {
		rebuilt.WriteString(s.text)
		if s.hl {
			hlCount++
		}
	}
	if rebuilt.String() != "推荐元序界网络科技有限公司和元序界" {
		t.Fatalf("切分丢字: %q", rebuilt.String())
	}
	if hlCount != 2 {
		t.Fatalf("应有 2 个高亮段(长针合并短针), got %d: %+v", hlCount, segs)
	}
}

// TestHighlightBrandHTML 转义 + <mark> 高亮,不能把 HTML 注进去。
func TestHighlightBrandHTML(t *testing.T) {
	got := string(highlightBrandHTML("推荐<b>元序界</b>", "元序界"))
	if strings.Contains(got, "<b>") {
		t.Fatalf("原文标签必须被转义: %s", got)
	}
	if !strings.Contains(got, "<mark>元序界</mark>") {
		t.Fatalf("品牌应被 mark 包裹: %s", got)
	}
}

// TestMdToHTML 标题/列表/粗体渲染 + 品牌高亮 + 转义。
func TestMdToHTML(t *testing.T) {
	md := "## 表现\n- **元序界**当前偏弱\n1. 建议铺内容\n普通段落<script>"
	got := string(mdToHTML(md, "元序界"))
	for _, want := range []string{"<h3>", "<ul>", "<ol>", "<strong>", "<mark>元序界</mark>"} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺 %s: %s", want, got)
		}
	}
	if strings.Contains(got, "<script>") {
		t.Fatalf("脚本标签必须被转义: %s", got)
	}
}

// TestBuildOverview 概览表:平台并集列,提及/未提及/失败/缺格。
func TestBuildOverview(t *testing.T) {
	rows := []pdfQARow{
		{Question: "词1", Items: []PDFAnswerItem{
			{Platform: "doubao", Status: "done", Mentioned: true, Response: "xx"},
			{Platform: "kimi", Status: "failed"},
		}},
		{Question: "词2", Items: []PDFAnswerItem{
			{Platform: "doubao", Status: "done", Response: "yy"},
		}},
	}
	tbl := buildOverview(rows)
	if len(tbl.Platforms) != 2 {
		t.Fatalf("平台并集应为 2: %v", tbl.Platforms)
	}
	if len(tbl.Rows) != 2 || len(tbl.Rows[0].Cells) != 2 {
		t.Fatalf("行/格不齐: %+v", tbl.Rows)
	}
	joined := strings.Join(tbl.Rows[0].Cells, "|")
	if !strings.Contains(joined, "✓ 提及") || !strings.Contains(joined, "失败") {
		t.Fatalf("格文案不对: %v", tbl.Rows[0].Cells)
	}
	// 词2 在 kimi 无记录 → "—"
	if tbl.Rows[1].Cells[1] != "—" && tbl.Rows[1].Cells[0] != "—" {
		t.Fatalf("缺格应为 —: %v", tbl.Rows[1].Cells)
	}
}

// TestRenderPDFHTML 模板全量渲染冒烟:有报告/无报告两种形态都不能炸。
func TestRenderPDFHTML(t *testing.T) {
	full := &PDFData{
		SiteName: "某代理品牌", GeneratedAt: "2026-07-12 10:00",
		Brand: "元序界", Industry: "企业服务",
		IndustryAnalysis: "赛道分析",
		SearchPatterns:   []string{"推荐", "对比"},
		Report: &Report{
			OverallScore: 42,
			Dimensions:   []Dimension{{Name: "曝光度", Score: 30, Notes: "3/10"}},
			Competitors:  []CompetitorItem{{Name: "同行A", MentionsCount: 4, Notes: "强"}},
			Suggestions:  []string{"建议一"},
			Summary:      ReportSummary{Headline: "标题", ExposureSummary: "曝光弱", ReputationSummary: "口碑稳"},
			SummaryMD:    "## 分析\n**元序界**表现一般",
			KeyNumbers:   KeyNumbers{Platforms: 2, Keywords: 5, VisAnswered: 10, VisMentioned: 3, MentionRate: 0.3},
		},
		NegLevel: LevelDilute, NegLabel: "稀释期", NegAdvice: "铺量稀释",
		Keywords: []PDFKeyword{{Keyword: "哪家企业服务好", Mentioned: true, Items: []PDFAnswerItem{
			{Platform: "doubao", Status: "done", Mentioned: true, Response: "推荐元序界"},
		}}},
		Probes: []PDFProbe{{Question: "元序界怎么样?", Items: []PDFAnswerItem{
			{Platform: "doubao", Status: "done", Response: "有差评", Mild: []string{"差评"}},
		}}},
	}
	html, err := RenderPDFHTML(full)
	if err != nil {
		t.Fatalf("render full: %v", err)
	}
	for _, want := range []string{"执行摘要", "42", "稀释期", "同行A", "<mark>元序界</mark>", "附录 A", "附录 B"} {
		if !strings.Contains(html, want) {
			t.Fatalf("完整报告缺片段 %q", want)
		}
	}

	// 旧版单轨/报告未生成:无 Report 无曝光轨,只有口碑部分。
	legacy := &PDFData{
		SiteName: "平台", GeneratedAt: "2026-07-12", Brand: "某品牌",
		NegLevel: LevelPrevent, NegLabel: "预防期", NegAdvice: "占位",
		Probes: []PDFProbe{{Question: "某品牌靠谱吗?", Items: []PDFAnswerItem{
			{Platform: "deepseek", Status: "done", Response: "还行"},
		}}},
	}
	html2, err := RenderPDFHTML(legacy)
	if err != nil {
		t.Fatalf("render legacy: %v", err)
	}
	if strings.Contains(html2, "附录 A") {
		t.Fatalf("无曝光轨不应出现附录 A")
	}
	if !strings.Contains(html2, "预防期") || !strings.Contains(html2, "附录 B") {
		t.Fatalf("口碑部分应保留")
	}
}
