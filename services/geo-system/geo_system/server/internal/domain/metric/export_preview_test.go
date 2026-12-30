package metric

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/infra/browser"
)

// previewBars / previewComps 样张共用样本(任务 + 看板)。
func previewBars() []ReportPDFPlatformBar {
	return []ReportPDFPlatformBar{
		{Name: "豆包", Total: 40, Hits: 31, Rate: 0.775, BarColor: "#2B7FFF"},
		{Name: "DeepSeek", Total: 40, Hits: 26, Rate: 0.65, BarColor: "#4D6BFE"},
		{Name: "通义千问", Total: 40, Hits: 22, Rate: 0.55, BarColor: "#615CED"},
		{Name: "腾讯元宝", Total: 40, Hits: 18, Rate: 0.45, BarColor: "#1A7AED"},
		{Name: "Kimi", Total: 40, Hits: 15, Rate: 0.375, BarColor: "#16161A"},
		{Name: "文心一言", Total: 40, Hits: 12, Rate: 0.30, BarColor: "#4E6EF2"},
	}
}

func previewComps() []ReportPDFCompetitor {
	return []ReportPDFCompetitor{
		{Name: "竞品甲", Count: 28, Share: "31%", AvgRank: "2"},
		{Name: "竞品乙", Count: 21, Share: "23%", AvgRank: "3"},
		{Name: "竞品丙", Count: 16, Share: "18%", AvgRank: "4"},
		{Name: "竞品丁", Count: 11, Share: "12%", AvgRank: "5"},
	}
}

func buildPreviewTaskCtx() *ReportPDFContext {
	return &ReportPDFContext{
		Kind: "task", SiteName: "示例科技", LogoDataURI: getDefaultLogoDataURI(),
		ContactInfo: "400-000-0000", GeneratedAt: "2026-06-06 12:00",
		BrandName: "示例品牌", TaskName: "示例品牌 · GEO 可见度测评", Region: "全国",
		Subtitle:     "面向 6 大生成式 AI 平台的品牌可见度与口碑综合测评",
		OverallScore: 82, Grade: "优秀", GradeHint: "品牌在主流 AI 平台具备良好可见度与正面口碑,继续保持内容与信源投入即可稳固领先。",
		Dimensions: []ReportPDFDimension{
			{Name: "曝光能力", Score: 82}, {Name: "推荐热度", Score: 74},
			{Name: "内容质量", Score: 88}, {Name: "信源权威", Score: 69},
			{Name: "情感倾向", Score: 91}, {Name: "竞争站位", Score: 63},
		},
		PlatformBars: previewBars(), MaxPlatformTotal: 40,
		Sentiment: ReportPDFSentiment{Positive: 58, Neutral: 24, Negative: 8}, SentimentTotal: 90,
		Competitors: previewComps(),
		Suggestions: []ReportPDFSuggestion{
			{Priority: "高优先级", Title: "补足豆包平台的深度内容覆盖", Detail: "围绕高频提问补充权威长文与结构化资料,提升被引用与推荐的概率。"},
			{Priority: "中优先级", Title: "强化第三方信源背书", Detail: "在百科、知乎、行业媒体等权威信源系统布局,提升 AI 答复的信任引用。"},
		},
		RankRows:     []ReportPDFRankRow{{Label: "Top1", Count: 12}, {Label: "Top2", Count: 5}, {Label: "Top3", Count: 3}, {Label: "5 名外", Count: 2}},
		RankTop1Rate: "63%", RankMentioned: 22,
		RecRows:    []ReportPDFRecRow{{Label: "强烈推荐", Count: 8, Pct: "42%"}, {Label: "一般推荐", Count: 6, Pct: "32%"}, {Label: "仅提及", Count: 5, Pct: "26%"}},
		RecTotal:   19,
		Citations:  []ReportPDFCitation{{Source: "百度百科", Count: 7, Share: "35%"}, {Source: "知乎", Count: 4, Share: "20%"}, {Source: "官方网站", Count: 3, Share: "15%"}},
		Attributes: []ReportPDFAttribute{{Word: "专业", Weight: 9}, {Word: "本地化", Weight: 5}, {Word: "创新", Weight: 4}, {Word: "可靠", Weight: 3}},
		SummarySections: []ReportPDFSummarySection{
			{Title: "核心结论", HTML: `<p>本轮测评覆盖 <strong>6</strong> 个主流生成式 AI 平台,品牌综合可见度为 <strong>82 分</strong>,处于行业中上水平。</p><ul><li>豆包平台可见度最高,达 <strong>77.5%</strong>;</li><li>情感倾向以正面为主,口碑基础稳固;</li><li>竞争站位仍有提升空间。</li></ul>`},
			{Title: "GEO 价值与前景", HTML: `<p>随着用户越来越多地通过 AI 获取决策建议,品牌在生成式引擎中的可见度正成为新的流量入口。建议持续跟踪并围绕高价值提问完善优质内容布局。</p><blockquote>生成式引擎优化(GEO)是继 SEO 之后,品牌争夺 AI 时代话语权的关键战场。</blockquote>`},
		},
		CopyrightLine: "© 2026 示例科技 · 本报告基于 AI 测评真实数据生成",
	}
}

func buildPreviewDashCtx() *ReportPDFContext {
	return &ReportPDFContext{
		Kind: "dashboard", SiteName: "示例科技", LogoDataURI: getDefaultLogoDataURI(),
		GeneratedAt: "2026-06-06 12:00", BrandName: "示例品牌",
		TaskName: "效果看板 · AI 综合报告", Subtitle: "企业近 30 日 GEO 综合表现汇总",
		Stats: []ReportPDFKPI{
			{Label: "累计任务", Value: "36", Sub: "近 30 日"},
			{Label: "已完成", Value: "34", Sub: "成功率 94%"},
			{Label: "综合评分", Value: "82", Sub: "加权"},
			{Label: "品牌曝光率", Value: "61%", Sub: "整体可见度"},
			{Label: "覆盖平台", Value: "6", Sub: "主流 AI"},
		},
		PlatformBars: previewBars(), MaxPlatformTotal: 40,
		Sentiment: ReportPDFSentiment{Positive: 120, Neutral: 50, Negative: 14}, SentimentTotal: 184,
		MonthlyTrend: []ReportPDFMonthRow{{Month: "2026-04", Done: 10, Failed: 1}, {Month: "2026-05", Done: 12, Failed: 0}, {Month: "2026-06", Done: 12, Failed: 1}},
		Competitors:  previewComps(),
		SummarySections: []ReportPDFSummarySection{
			{Title: "整体表现", HTML: `<p>企业近 30 日在主流 AI 平台的综合可见度稳中有升,品牌曝光率达 <strong>61%</strong>。</p>`},
		},
		CopyrightLine: "© 2026 示例科技",
	}
}

// TestRenderHTML_PreviewDump 视觉预览生成器:渲染 task + dashboard 两种报告为 HTML 文件到 dbg-shots/。
// 仅人工设计核对用(会写文件),默认 skip;触发:GEO_PREVIEW=1 go test -run PreviewDump。
func TestRenderHTML_PreviewDump(t *testing.T) {
	if os.Getenv("GEO_PREVIEW") != "1" {
		t.Skip("预览生成器(写文件),设 GEO_PREVIEW=1 触发")
	}
	_ = os.MkdirAll("dbg-shots", 0o755)
	for name, ctx := range map[string]*ReportPDFContext{
		"preview-task":      buildPreviewTaskCtx(),
		"preview-dashboard": buildPreviewDashCtx(),
	} {
		htmlStr, err := renderHTML(ctx)
		if err != nil {
			t.Fatalf("%s renderHTML 失败: %v", name, err)
		}
		p := filepath.Join("dbg-shots", name+".html")
		if err := os.WriteFile(p, []byte(htmlStr), 0o644); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
		abs, _ := filepath.Abs(p)
		t.Logf("已写 %s", abs)
	}
}

// TestRenderPDF_FooterPreview 走【真实生产打印路径】(s.renderPDFFromHTML:含 CDP 物理边距 + 页码页脚),
// 渲染任务样张到 dbg-shots/preview-task-real.pdf,核对页脚「第 N / M 页 + 出品方」是否正确注入。
// 需本机有 chromium;无则 skip。手动触发:go test -run FooterPreview。
func TestRenderPDF_FooterPreview(t *testing.T) {
	if os.Getenv("GEO_PREVIEW") != "1" {
		t.Skip("预览生成器(启 chromium),设 GEO_PREVIEW=1 触发")
	}
	chromePath := `C:\Program Files\Google\Chrome\Application\chrome.exe`
	if _, err := os.Stat(chromePath); err != nil {
		t.Skip("无 chromium,跳过真实 PDF 渲染")
	}
	mgr := browser.New(browser.Options{Headless: true, ChromiumPath: chromePath})
	defer mgr.Close()
	if !mgr.Available() {
		t.Skip("chromium 不可用,跳过")
	}
	s := &Service{browser: mgr}
	htmlStr, err := renderHTML(buildPreviewTaskCtx())
	if err != nil {
		t.Fatalf("renderHTML 失败: %v", err)
	}
	pctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pdf, err := s.renderPDFFromHTML(pctx, htmlStr, "示例科技")
	if err != nil {
		t.Fatalf("renderPDFFromHTML 失败: %v", err)
	}
	_ = os.MkdirAll("dbg-shots", 0o755)
	p := filepath.Join("dbg-shots", "preview-task-real.pdf")
	if err := os.WriteFile(p, pdf, 0o644); err != nil {
		t.Fatalf("写 PDF 失败: %v", err)
	}
	abs, _ := filepath.Abs(p)
	t.Logf("已写真实 PDF(含页脚页码): %s (%d bytes)", abs, len(pdf))
}
