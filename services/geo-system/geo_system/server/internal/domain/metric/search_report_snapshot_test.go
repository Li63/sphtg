package metric

import (
	"strings"
	"testing"
)

func TestRenderGuidedSnapshotHTMLKeepsBrandUnmarked(t *testing.T) {
	const name = `星*标* <研发&运营> [西安] "增长"`
	got := renderGuidedSnapshotHTML("推荐 " + name + "，再次推荐 " + name + "。")

	if strings.Contains(got, "<mark") {
		t.Fatalf("brand received special highlighting: %s", got)
	}
	if strings.Contains(got, "<研发") || !strings.Contains(got, "&lt;研发&amp;运营&gt;") {
		t.Fatalf("special characters were not escaped: %s", got)
	}
}

func TestRenderGuidedSnapshotHTMLRejectsRawHTMLAndUnsafeURLs(t *testing.T) {
	markdown := `<script>alert("raw")</script>
<style>body{display:none}</style>
<img src=x onerror=alert(1)>
[危险链接](javascript:alert(1))

## 正常标题

| 机构 | 特点 |
| --- | --- |
| 企来客 | 服务完整 |`
	got := renderGuidedSnapshotHTML(markdown)

	for _, forbidden := range []string{"<script", "<style", "<img", "javascript:"} {
		if strings.Contains(strings.ToLower(got), forbidden) {
			t.Fatalf("unsafe content %q survived rendering: %s", forbidden, got)
		}
	}
	if !strings.Contains(got, "<h2>") || !strings.Contains(got, "<table>") {
		t.Fatalf("safe GFM structure was not preserved: %s", got)
	}
}

func TestRenderGuidedSnapshotHTMLFormatsLegacyFlatAnswer(t *testing.T) {
	raw := "先比较配置。🏆 品牌建议。-4皇派门窗：隔音较好。-4派雅门窗：安装方便。-11-13隔热条：核对材质。-13💎 简单总结。"
	got := renderGuidedSnapshotHTML(raw)
	for _, want := range []string{
		"<p>🏆 品牌建议。</p>", "<strong>皇派门窗：</strong>", "<strong>派雅门窗：</strong>",
		"<strong>隔热条：</strong>", "<p>💎 简单总结。</p>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("legacy boundary %q was not formatted: %s", want, got)
		}
	}
	if strings.Contains(got, "<ul>") || strings.Contains(got, "-4派雅门窗") {
		t.Fatalf("citation remnants were treated as list positions: %s", got)
	}
}

func TestFormatLegacyAnswerLeavesExistingMarkdownAndRangesUntouched(t *testing.T) {
	for _, raw := range []string{
		"## 已格式化\n\n- 第一项\n- 第二项",
		"玻璃厚度为1.8mm，温差-4℃；范围是30-40dB。-1派雅门窗：仅一处标记。",
		"分值为-4分，型号A-13玻璃：这一句并非列表。",
	} {
		if got := formatLegacyAnswer(raw); got != raw {
			t.Errorf("unexpected legacy rewrite: %q -> %q", raw, got)
		}
	}
}

func TestRenderGuidedSnapshotHTMLLegacyStillEscapesUnsafeHTML(t *testing.T) {
	raw := "<script>alert(1)</script>推荐品牌。-1皇派门窗：[危险](javascript:alert(1))。-2派雅门窗：参考。"
	got := renderGuidedSnapshotHTML(raw)
	for _, forbidden := range []string{"<script", "javascript:"} {
		if strings.Contains(strings.ToLower(got), forbidden) {
			t.Fatalf("unsafe content %q survived: %s", forbidden, got)
		}
	}
}

func TestRenderGuidedSnapshotHTMLRepairsMixedLegacyTable(t *testing.T) {
	raw := "导语。-27下面按路线梳理。🏛️ 建筑系统级：先看品牌。-30威克纳 WICONA定位：适合大宅。-11🎯 日系精细制造：适合细致做工。-28📝 落到你家怎么选：按需求入座| 首要诉求 | 品牌 |\n" +
		"| --- | --- |\n" +
		"| 结构强度 | 旭格 |\n" +
		"| 精细做工 | YKK AP |最后提醒安装同样重要。"
	got := renderGuidedSnapshotHTML(raw)
	for _, want := range []string{
		"<p>导语。</p>", "<p>下面按路线梳理。</p>",
		"<h2>🏛️ 建筑系统级：</h2>", "<h2>🎯 日系精细制造：</h2>",
		"<li><strong>定位：</strong>", "<h2>📝 落到你家怎么选：</h2>", "<table>",
		"<td>YKK AP</td>", "<p>最后提醒安装同样重要。</p>",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("mixed legacy answer lost %q: %s", want, got)
		}
	}
	for _, unwanted := range []string{"-27", "-30", "-11", "-28", "| --- |", "<td>YKK AP |最后提醒"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("mixed legacy answer kept %q: %s", unwanted, got)
		}
	}
}

func TestFormatLegacyAnswerPreservesCompleteMarkdownWithTable(t *testing.T) {
	raw := "## 原有标题\n\n介绍段落。\n\n| 型号 | 参数 |\n| --- | --- |\n| A-13 | -4℃ |"
	if got := formatLegacyAnswer(raw); got != raw {
		t.Fatalf("existing Markdown changed: %q", got)
	}
	if got := renderGuidedSnapshotHTML(raw); !strings.Contains(got, "<table>") || !strings.Contains(got, "A-13") || !strings.Contains(got, "-4℃") {
		t.Fatalf("existing Markdown table was damaged: %s", got)
	}
}
