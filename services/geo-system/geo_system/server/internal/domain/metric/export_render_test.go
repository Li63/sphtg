package metric

import (
	"strings"
	"testing"
)

// TestRenderHTML_InsightDims 钉住「口径统一」四维(信源/推荐强度/品牌属性/竞争名次)在任务报告
// PDF 模板里能正确渲染。模板字段引用错误只在 Execute 时暴露(html/template 解析期不校验字段),
// 故用一次带四维数据的渲染做回归:断言无错 + 四个新区块标题与样本数据出现在输出里。
func TestRenderHTML_InsightDims(t *testing.T) {
	ctx := &ReportPDFContext{
		Kind:         "task",
		SiteName:     "测试出品方",
		GeneratedAt:  "2026-06-06 12:00",
		BrandName:    "示例品牌",
		TaskName:     "测评任务",
		OverallScore: 82,
		Grade:        "优秀",
		// 四维
		RankRows:      []ReportPDFRankRow{{Label: "Top1", Count: 12}, {Label: "Top2", Count: 5}, {Label: "5 名外", Count: 2}},
		RankTop1Rate:  "63%",
		RankMentioned: 19,
		RecRows:       []ReportPDFRecRow{{Label: "强烈推荐", Count: 8, Pct: "42%"}, {Label: "仅提及", Count: 11, Pct: "58%"}},
		RecTotal:      19,
		Citations:     []ReportPDFCitation{{Source: "百度百科", Count: 7, Share: "35%"}, {Source: "知乎", Count: 4, Share: "20%"}},
		Attributes:    []ReportPDFAttribute{{Word: "专业", Weight: 9}, {Word: "本地化", Weight: 5}},
	}
	html, err := renderHTML(ctx)
	if err != nil {
		t.Fatalf("renderHTML 失败: %v", err)
	}
	for _, want := range []string{
		"竞争名次分布", "Top1 占比 63%", "Top1",
		"推荐强度分布", "强烈推荐", "42%",
		"信源溯源", "百度百科", "35%",
		"品牌属性词", "专业",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("渲染输出缺少 %q", want)
		}
	}
}

// TestRenderHTML_InsightDimsEmpty 四维为空(老报告/无数据)时,对应区块整段不渲染(模板 {{if}} 守卫),
// 避免任务报告 PDF 出现空标题卡片。
func TestRenderHTML_InsightDimsEmpty(t *testing.T) {
	ctx := &ReportPDFContext{Kind: "task", SiteName: "x", OverallScore: 50, Grade: "中等"}
	html, err := renderHTML(ctx)
	if err != nil {
		t.Fatalf("renderHTML 失败: %v", err)
	}
	for _, notWant := range []string{"竞争名次分布", "推荐强度分布", "信源溯源", "品牌属性词"} {
		if strings.Contains(html, notWant) {
			t.Errorf("四维为空时不应渲染区块,但出现了 %q", notWant)
		}
	}
}
