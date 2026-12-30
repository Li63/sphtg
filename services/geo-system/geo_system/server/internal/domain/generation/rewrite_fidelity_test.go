package generation

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/prompt"
)

func TestValidateRewriteFidelity(t *testing.T) {
	draft := `# 2025 年的工作标题

## 交付范围

方案仍在测试，预计 2026 年完成。报价为 1,200 元，详情见[说明](https://example.com/spec)。

- 第一项
- 第二项
- 第三项

运行 ` + "`go test ./...`" + ` 后查看结果。

` + "```sh" + `
go test ./...
` + "```" + `
`
	cases := []struct {
		name       string
		candidate  string
		allowedCTA string
		wantError  string
	}{
		{"unchanged prose", draft, "", ""},
		{"valid prose and title edit", strings.Replace(strings.Replace(draft, "# 2025 年的工作标题", "# 交付安排", 1), "报价为 1,200 元", "费用为 1,200 元", 1), "", ""},
		{"list numbering and inline image", strings.Replace(draft, "- 第一项\n- 第二项\n- 第三项", "1. 第一项\n2. 第二项\n3. 第三项\n\n![示意图](inline://1)", 1), "", ""},
		{"added date", strings.Replace(draft, "预计 2026 年完成", "预计 2027 年完成", 1), "", "数字或日期"},
		{"removed amount", strings.Replace(draft, "1,200 元", "一笔费用", 1), "", "数字或日期"},
		{"changed link target", strings.Replace(draft, "https://example.com/spec", "https://example.com/other", 1), "", "链接目标"},
		{"changed inline code", strings.Replace(draft, "`go test ./...`", "`go test ./pkg/...`", 1), "", "代码"},
		{"changed fenced code", strings.Replace(draft, "go test ./...\n```", "go test ./pkg/...\n```", 1), "", "代码"},
		{"explicit CTA addition", draft + "\n\n预约请访问[预约页](https://example.com/book)，预计 2027 年开放。", "预约页：https://example.com/book；预计 2027 年开放。", ""},
		{"unapproved CTA addition", draft + "\n\n预约请访问[预约页](https://example.com/book)。", "预约页：https://example.com/other", "链接目标"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateRewriteFidelity(draft, tc.candidate, tc.allowedCTA)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("unexpected fidelity error: %v before=%+v after=%+v allowed=%+v", err, collectRewriteAnchors(draft), collectRewriteAnchors(tc.candidate), collectRewriteAnchors(tc.allowedCTA))
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("error=%v, want %q", err, tc.wantError)
			}
		})
	}
}

func TestRewritePolicyPreservesMeaningAndAllowsNoOp(t *testing.T) {
	s := &Service{}
	sys, user := s.buildRewriteMessages(Req{}, &prompt.Template{Content: "保留事实。"}, "先保存文件，再关闭窗口。", "原始任务", "", nil)
	for _, want := range []string{"可以原样保留", "不确定程度", "三项列表", "不从中补写初稿没有的新事实"} {
		if !strings.Contains(sys, want) {
			t.Fatalf("rewrite policy missing %q", want)
		}
	}
	if !strings.Contains(user, "最终润色稿") || strings.Contains(user, "完整重写") {
		t.Fatalf("rewrite instruction is inconsistent: %s", user)
	}
}
