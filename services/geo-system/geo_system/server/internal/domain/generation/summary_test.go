// summary_test.go 验证摘要(可选功能)的关键约束:
//   - 摘要为空时落库就是空,【没有】机械截取兜底(把正文前 N 字当摘要外发是产品红线)
//   - 摘要无条件不带联系方式(stripSummaryContacts 行内清洗,与 IncludeContactInfo 开关无关)
//   - LLM 摘要轻量清洗(cleanSummaryText)与超长输入截断(clampSummaryInput)
package generation

import (
	"strings"
	"testing"
)

func TestCleanSummaryText(t *testing.T) {
	cases := map[string]string{
		"：**加粗的摘要**结尾":    "加粗的摘要结尾",
		"  多  个   空白\t压缩": "多 个 空白 压缩",
		"`代码`标记剥掉":        "代码标记剥掉",
		"摘要：本文概括了核心结论。":   "本文概括了核心结论。",
		"“整段裹引号的摘要。”":     "整段裹引号的摘要。",
	}
	for in, want := range cases {
		if got := cleanSummaryText(in); got != want {
			t.Errorf("cleanSummaryText(%q)=%q want=%q", in, got, want)
		}
	}
	// 超长截断到 summaryMaxRunes
	long := strings.Repeat("长", summaryMaxRunes+50)
	if got := cleanSummaryText(long); len([]rune(got)) != summaryMaxRunes+1 {
		t.Errorf("超长摘要未截断: len=%d", len([]rune(got)))
	}
}

func TestFinalizeSummary_StripsContactsUnconditionally(t *testing.T) {
	// LLM 摘要里混进了联系方式(prompt 已约束,这里测双保险):必须被剔除
	got := finalizeSummary("本文介绍产品优势,咨询热线:400-123-4567,微信:abc12345。")
	for _, bad := range []string{"400-123-4567", "abc12345", "咨询热线", "微信"} {
		if strings.Contains(got, bad) {
			t.Errorf("摘要残留联系方式 %q: %q", bad, got)
		}
	}
	if !strings.Contains(got, "本文介绍产品优势") {
		t.Errorf("正常摘要文字被误删: %q", got)
	}
}

func TestFinalizeSummary_EmptyStaysEmpty(t *testing.T) {
	// 摘要是可选功能:空摘要落库就是空,【绝不】机械截取正文兜底(产品红线)
	for _, in := range []string{"", "   ", "\n\t"} {
		if got := finalizeSummary(in); got != "" {
			t.Errorf("空摘要应保持为空(无机械兜底), in=%q got=%q", in, got)
		}
	}
}

func TestFinalizeSummary_AllContactCollapsesToEmpty(t *testing.T) {
	// 极端:摘要整句就是一条联系方式 → 清洗后为空(可接受,优于把联系方式漏出去)
	if got := finalizeSummary("咨询热线:400-888-8888"); got != "" {
		t.Errorf("纯联系方式摘要应被清空, got=%q", got)
	}
}

func TestClampSummaryInput(t *testing.T) {
	short := "短正文,不截断。"
	if got := clampSummaryInput(short); got != short {
		t.Fatalf("短正文不应截断: %q", got)
	}
	long := strings.Repeat("头", summaryInputHeadRunes) + strings.Repeat("中", 5000) + strings.Repeat("尾", summaryInputTailRunes)
	got := clampSummaryInput(long)
	if !strings.Contains(got, "中间部分已省略") {
		t.Fatalf("超长正文应标注省略")
	}
	if !strings.HasPrefix(got, "头") || !strings.HasSuffix(got, "尾") {
		t.Fatalf("截断应保留开头与结尾")
	}
	if strings.Contains(got, "中中") { // 中段全是连续的"中";省略标注里的"中间"单字不算
		t.Fatalf("中段应被省略")
	}
}

func TestBuildSummaryPrompt(t *testing.T) {
	p := buildSummaryPrompt("某标题", "正文内容。")
	for _, want := range []string{"80-120 字", "某标题", "正文内容。", "不要照抄文章开头", "联系方式"} {
		if !strings.Contains(p, want) {
			t.Errorf("摘要 prompt 缺少 %q", want)
		}
	}
}

func TestNormalizeHeadings_PromoteCollapsedLevels(t *testing.T) {
	// 线上实拍结构(2026-06-10 订单 ugHvafIH9ovDn5kE4W0yFQ):H1 之外全是 ###/####,没有一个 ##。
	content := "# 主标题\n\n开头段。\n\n### 引言:AI搜索盲区\n\n段落。\n\n### 必要性:越晚做代价越高\n\n段落。\n\n#### 维度一:技术实力\n\n段落。\n\n#### 维度二:实战效果\n\n段落。"
	got := normalizeHeadings(content)
	for _, want := range []string{"\n## 引言:AI搜索盲区", "\n## 必要性:越晚做代价越高", "\n### 维度一:技术实力", "\n### 维度二:实战效果"} {
		if !strings.Contains(got, want) {
			t.Errorf("层级未上提,缺 %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "####") {
		t.Errorf("仍残留四级标题:\n%s", got)
	}
	if !strings.Contains(got, "# 主标题") || strings.Contains(got, "## 主标题") {
		t.Errorf("一级标题不应被改动:\n%s", got)
	}
}

func TestNormalizeHeadings_KeepWhenH2Exists(t *testing.T) {
	// 已有 ## 的正常结构:层级原样保留(### 是有意的子标题)
	content := "# 主标题\n\n## 小节A\n\n### 子节A1\n\n段落。"
	if got := normalizeHeadings(content); got != content {
		t.Fatalf("正常层级不应被改写:\n%s", got)
	}
}

func TestNormalizeHeadings_DropEmptyHeading(t *testing.T) {
	// 线上实拍:结尾出现孤行 "##" 空标题
	content := "## 小节\n\n段落。\n\n##\n\n结尾段。"
	got := normalizeHeadings(content)
	for _, ln := range strings.Split(got, "\n") {
		if strings.TrimSpace(ln) == "##" {
			t.Fatalf("空标题行未删除:\n%s", got)
		}
	}
	if !strings.Contains(got, "## 小节") || !strings.Contains(got, "结尾段。") {
		t.Fatalf("正常内容被误删:\n%s", got)
	}
}

func TestNormalizeHeadings_FencedCodeUntouched(t *testing.T) {
	content := "## 小节\n\n```\n### 代码块里的井号不是标题\n```\n\n段落。"
	if got := normalizeHeadings(content); got != content {
		t.Fatalf("代码块内容不应被改写:\n%s", got)
	}
}

func TestNormalizeHeadings_HashWithoutSpaceNotHeading(t *testing.T) {
	// "#话题" 这种 # 后无空白的行不是 CommonMark 标题,不应参与层级计算
	content := "# 主标题\n\n#话题标签不是标题\n\n### 真小节\n\n段落。"
	got := normalizeHeadings(content)
	if !strings.Contains(got, "## 真小节") {
		t.Fatalf("### 应上提为 ##:\n%s", got)
	}
	if !strings.Contains(got, "#话题标签不是标题") {
		t.Fatalf("非标题行被误改:\n%s", got)
	}
}
