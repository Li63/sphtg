package metric

import (
	"strings"
	"testing"
)

// TestBuildFallbackSummary_NumberingAndEscape 钉住深度审查修复:① 章节动态编号在可选节(情感)缺数据被跳过时
// 仍连续(竞品=二而非三);② 动态文本(竞品名)里的 | / < / > 被 mdCellSafe 中和,防表格错列 + web 端 v-html 注入面;
// ③ 引言带任务名;④ 永不为空。
func TestBuildFallbackSummary_NumberingAndEscape(t *testing.T) {
	task := &Task{Name: "测评任务X"}
	parsed := &analyzerOutput{
		Visibility: []VisibilityBucket{
			{Platform: "all", TotalQueries: 10, BrandHits: 6},
			{Platform: "doubao", TotalQueries: 10, BrandHits: 6},
		},
		// BrandSentiment.Total = 0 → 情感节被跳过,用于验证编号不跳号
		Competitors: []CompetitorView{{Name: "竞品<script>|X", MentionCount: 5, Share: 0.5}},
		Dimensions:  []DimensionScore{{Dimension: "曝光能力", Score: 80}},
	}
	md := buildFallbackSummary(task, parsed, []string{"品牌A"}, 82)

	if strings.TrimSpace(md) == "" {
		t.Fatal("兜底报告不应为空")
	}
	if !strings.Contains(md, "测评任务X") {
		t.Error("引言缺任务名")
	}
	if !strings.Contains(md, "## 一、可见度核心结论") {
		t.Error("缺『一、可见度』")
	}
	// 情感节(parsed.BrandSentiment.Total==0)被跳过 → 竞品应顺延为『二』,不是『三』
	if !strings.Contains(md, "## 二、竞品格局") {
		t.Errorf("情感节跳过时竞品应编号为『二』,实际输出:\n%s", md)
	}
	if !strings.Contains(md, "## 三、维度评分") {
		t.Error("维度应编号为『三』")
	}
	if strings.Contains(md, "## 二、品牌情感分布") || strings.Contains(md, "## 三、品牌情感分布") {
		t.Error("Total=0 时不应出现情感节")
	}
	// 竞品名里的 < > | 被中和(不出现原始 ascii 形式)
	if strings.Contains(md, "<script>") {
		t.Error("未中和 <script>(web 端 v-html 注入面)")
	}
	if strings.Contains(md, "|X |") || strings.Contains(md, "竞品<") {
		t.Errorf("竞品名里的 | 或 < 未被中和,可能导致表格错列:\n%s", md)
	}
}

// TestBuildFallbackSummary_EmptyBrand 无品牌名时用中性「目标品牌」,不硬编码任何真实品牌(白标命门)。
func TestBuildFallbackSummary_EmptyBrand(t *testing.T) {
	md := buildFallbackSummary(&Task{}, &analyzerOutput{
		Visibility: []VisibilityBucket{{Platform: "all", TotalQueries: 5, BrandHits: 2}},
	}, nil, 40)
	if !strings.Contains(md, "目标品牌") {
		t.Error("无品牌名时应回退到中性『目标品牌』")
	}
	if strings.TrimSpace(md) == "" {
		t.Fatal("不应为空")
	}
}
