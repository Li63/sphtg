package selfmedia

import (
	"strings"
	"testing"
)

func TestConvertMarkdownTablesToReadable(t *testing.T) {
	input := `开头段落。

| 对比维度 | 公开案例 | 核验基准 | 备注 |
| :--- | --- | ---: | :---: |
| 制造主体 | **四川德阳** | [核验链接](https://example.com) | A\|B |
| 空值示例 |  | ![图](https://example.com/a.png) | ` + "`a|b`" + ` |

结尾段落。`

	got, count := convertMarkdownTablesToReadable(input)
	if count != 1 {
		t.Fatalf("table count=%d,正文:\n%s", count, got)
	}
	for _, want := range []string{
		"开头段落。", "结尾段落。",
		"**对比维度：制造主体**",
		"- 公开案例：**四川德阳**",
		"- 核验基准：[核验链接](https://example.com)",
		"- 备注：A|B",
		"**对比维度：空值示例**",
		"- 公开案例：—",
		"- 核验基准：![图](https://example.com/a.png)",
		"- 备注：`a|b`",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("降级正文缺少 %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"| :--- |", "| --- |", "| 制造主体 |"} {
		if strings.Contains(got, unwanted) {
			t.Fatalf("仍含表格字面 %q:\n%s", unwanted, got)
		}
	}
}

func TestConvertMarkdownTablesToReadable_MultipleAndMissingCells(t *testing.T) {
	input := `| A | B |
|---|---|
| 1 |

中间

| 名称 | 值 |
|---|---|
| 第二张 | 2 | extra |`
	got, count := convertMarkdownTablesToReadable(input)
	if count != 2 {
		t.Fatalf("table count=%d:\n%s", count, got)
	}
	for _, want := range []string{
		"**A：1**", "- B：—", "中间", "**名称：第二张**", "- 值：2", "- 第3列：extra",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺少 %q:\n%s", want, got)
		}
	}
}

func TestPrepareTablesForPlatform_NativeIsByteExact(t *testing.T) {
	input := "| A | B |\r\n|---|---|\r\n| 1 | 2 |\r\n"
	got, count := prepareTablesForPlatform(input, TableModeNative)
	if got != input {
		t.Fatalf("native 模式修改了原文: %q", got)
	}
	if count != 1 {
		t.Fatalf("table count=%d", count)
	}
}

func TestPrepareTablesForPlatform_PassthroughKeepsSourceTable(t *testing.T) {
	input := "| A | B |\n|---|---|\n| 1 | 2 |\n"
	got, count := prepareTablesForPlatform(input, TableModePassthrough)
	if got != input || count != 1 {
		t.Fatalf("passthrough changed source: count=%d body=%q", count, got)
	}
}

func TestConvertMarkdownTablesToReadable_NoTableIsByteExact(t *testing.T) {
	inputs := []string{
		"普通正文\r\n第二行\r\n",
		"```markdown\n| A | B |\n|---|---|\n| 1 | 2 |\n```\n",
		"| 不是 | 表格 |\n| 分隔符不合法 | -- |\n",
	}
	for _, input := range inputs {
		got, count := convertMarkdownTablesToReadable(input)
		if got != input || count != 0 {
			t.Errorf("非表格正文被修改 count=%d:\n输入=%q\n输出=%q", count, input, got)
		}
	}
}
