package generation

import (
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestSingleCallMaxTokensFor(t *testing.T) {
	for _, tc := range []struct {
		wordRange string
		want      int
	}{
		{wordRange: "500", want: 16384},
		{wordRange: "1800", want: 16384},
		{wordRange: "7000-9000", want: 28024},
	} {
		if got := singleCallMaxTokensFor(tc.wordRange); got != tc.want {
			t.Fatalf("singleCallMaxTokensFor(%q)=%d want %d", tc.wordRange, got, tc.want)
		}
	}
}

func TestContentLooksComplete(t *testing.T) {
	complete := "# 标题\n\n## 小节\n\n正文完整结束。"
	if !contentLooksComplete(complete, "stop", false, false) {
		t.Fatal("complete article rejected")
	}
	for name, content := range map[string]string{
		"length":        complete,
		"open fence":    complete + "\n\n```go\nfmt.Println(1)",
		"dangling list": complete + "\n\n- 尚未写完",
		"unfinished":    "# 标题\n\n正文写到一半",
	} {
		finish := "stop"
		if name == "length" {
			finish = "length"
		}
		if contentLooksComplete(content, finish, false, false) {
			t.Fatalf("%s should be incomplete", name)
		}
	}
}

func TestContentCompleteMarkdownEndings(t *testing.T) {
	for _, ending := range []string{
		"| 项目 | 价格 |\n| --- | --- |\n| 方案 | 100 元 |",
		"| 单列 |",
		"---", "***", "___", "- - -", "*  *  *", "_\t_ _",
		"```go\nreturn 1\n```", "~~~text\n示例\n~~~", "````md\n```\n`````",
		"| 内容 |\n\n---\n![配图](inline://2)\n<!-- 备注 -->",
	} {
		if !contentLooksComplete("正文结束。\n\n"+ending, "stop", false, false) {
			t.Errorf("rejected Markdown ending %q", ending)
		}
	}
}

func TestIncompleteReasonsAndDraftNotes(t *testing.T) {
	const body = "正文结束。"
	const marker = "\n<!--FINAL_TITLE:正文标题-->"
	for _, tc := range []struct {
		name, raw, finish string
		partial, failed   bool
		reason, message   string
	}{
		{"empty first", marker, "timeout", true, true, "empty", "正文为空"},
		{"timeout", body + marker, "timeout", true, true, "stream_timeout", "超时"},
		{"interrupted", body + marker, "interrupted", false, false, "stream_interrupted", "中断"},
		{"length", body + marker, "length", true, false, "max_tokens", "容量不足"},
		{"max tokens", body + marker, " MAX_TOKENS ", true, true, "max_tokens", "容量不足"},
		{"filtered", body + marker, "content_filter", true, false, "content_filter", "拦截"},
		{"provider error", body + marker, "error", false, true, "provider_error", "报错"},
		{"cancelled", body, "cancelled", false, false, "provider_error", "取消"},
		{"canceled", body, "canceled", false, false, "provider_error", "取消"},
		{"partial", body + marker, "stop", true, false, "stream_interrupted", "中断"},
		{"failed", body + marker, "stop", false, true, "stream_interrupted", "中断"},
		{"open fence", "```go\n正文。" + marker, "stop", false, false, "unclosed_fence", "未闭合"},
		{"wrong fence", "~~~\n正文。\n```" + marker, "stop", false, false, "unclosed_fence", "未闭合"},
		{"short fence", "````md\n正文。\n```" + marker, "stop", false, false, "unclosed_fence", "未闭合"},
		{"fence with suffix", "```go\n正文。\n```go" + marker, "stop", false, false, "unclosed_fence", "未闭合"},
		{"broken image", body + "\n![配图](inline://1" + marker, "stop", false, false, "broken_inline_image", "插图"},
		{"invalid index", "![图](inline://0)\n" + body, "stop", false, false, "broken_inline_image", "插图"},
		{"heading", body + "\n## 结语\n---\n![图](inline://1)" + marker, "stop", false, false, "dangling_heading", "标题"},
		{"unfinished", "这句话还没有\n***", "stop", false, false, "abrupt_ending", "末句"},
		{"list", "1. 尚未写完", "stop", false, false, "abrupt_ending", "末句"},
		{"partial table", "| 项目 | 未写完", "stop", false, false, "abrupt_ending", "末句"},
		{"metadata only", "<!-- 备注 -->\n---\n![图](inline://1)" + marker, "stop", false, false, "empty", "正文为空"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, assessment := (&Service{}).finalizeAndAssess(Req{BodyDrivenTitle: true}, tc.raw, tc.finish, tc.partial, tc.failed)
			var result GenOutcome
			applyAssessment(&result, assessment)
			if result.ContentComplete || result.Complete || result.IncompleteReason != tc.reason || result.FinishReason != strings.TrimSpace(tc.finish) {
				t.Fatalf("unexpected outcome: %+v", result)
			}
			status, note := initialArticleStatus(assessment)
			if status != "draft" || !strings.Contains(result.Warning, tc.message) || !strings.Contains(note, result.Warning) {
				t.Fatalf("status=%q warning=%q note=%q", status, result.Warning, note)
			}
			if tc.reason == "max_tokens" {
				if result.Warning != "模型输出容量不足，已保留结果" || note != "模型输出容量不足，已保留结果；请人工检查补全后再发布" {
					t.Fatalf("changed token limit message: %q / %q", result.Warning, note)
				}
			} else if strings.Contains(note, "容量不足") {
				t.Fatalf("misleading token limit note: %q", note)
			}
		})
	}
}

func TestFinalTitleOnlyRelaxesPunctuationAtNormalEnd(t *testing.T) {
	const marker = "\n<!--FINAL_TITLE:工业机器人选购建议-->"
	for _, tc := range []struct {
		name, ending, finish string
		bodyDriven, want     bool
	}{
		{"CTA", "立即预约体验" + marker, "stop", true, true},
		{"list", "- 预约现场演示" + marker, "stop", true, true},
		{"not body driven", "立即预约体验" + marker, "stop", false, false},
		{"not at end", marker + "\n写到一半", "stop", true, false},
		{"empty marker", "立即预约体验\n<!--FINAL_TITLE: -->", "stop", true, false},
		{"missing finish", "立即预约体验" + marker, "", true, false},
		{"tool call", "立即预约体验" + marker, "tool_calls", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := Req{BodyDrivenTitle: tc.bodyDriven, Keywords: []string{"工业机器人"}}
			_, assessment := (&Service{}).finalizeAndAssess(req, "工业机器人选购建议。\n"+tc.ending, tc.finish, false, false)
			if assessment.contentComplete != tc.want || assessment.complete != tc.want || (assessment.incompleteReason == "") != tc.want {
				t.Fatalf("assessment=%+v", assessment)
			}
		})
	}
}

func TestFinalizeAndAssessEmptyDraft(t *testing.T) {
	want := contentAssessment{
		targetMin: 1200, targetMax: 1800, finishReason: "timeout",
		incompleteReason: "empty", warning: incompleteWarning("empty"),
	}
	for _, raw := range []string{
		"", " \n\t", "[DONE]", "<!--FINAL_TITLE:模型标题-->",
		"# 模型标题", "![配图](inline://1)", "# 标题\n\n## 联系我们\n电话：13800138000",
	} {
		req := Req{Title: "工作标题", BodyDrivenTitle: true, Keywords: []string{"关键词"}, WordCountRange: "1200-1800"}
		content, got := (&Service{}).finalizeAndAssess(req, raw, " timeout ", true, true)
		if content != "" || got != want {
			t.Errorf("raw=%q content=%q assessment=%+v, want empty draft with %+v", raw, content, got, want)
		}
	}
}

func TestFinalizeAndAssessSanitization(t *testing.T) {
	for _, tc := range []struct {
		name, raw, sensitive, reason string
	}{
		{"contact ending", "正文结束。\n## 联系我们\n电话：13800138000", "", ""},
		{"contact after unfinished sentence", "正文写到一半\n## 联系我们\n电话：13800138000", "", "abrupt_ending"},
		{"contact only", "## 联系我们\n电话：13800138000", "", "empty"},
		{"non-contact heading", "正文结束。\n## 其他事项\n电话：13800138000。", "", "dangling_heading"},
		{"raw heading", "正文结束。\n## 联系我们", "", "dangling_heading"},
		{"sensitive suffix", "请阅读相关说明。", "相关说明。", ""},
		{"sensitive only", "敏感内容。", "敏感内容。", "empty"},
		{"broken fence after cleanup", "```go\nreturn 1\n```", "```go", "unclosed_fence"},
		{"broken image after cleanup", "正文结束。\n![配图](inline://1)", "1)", "broken_inline_image"},
		{"raw broken image", "正文结束。\n电话：![配图](inline://1", "", "broken_inline_image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := Req{Title: "标题", SensitivePhrases: []string{tc.sensitive}}
			content, assessment := (&Service{}).finalizeAndAssess(req, tc.raw, "stop", false, false)
			if assessment.incompleteReason != tc.reason || assessment.contentComplete != (tc.reason == "") {
				t.Fatalf("content=%q assessment=%+v", content, assessment)
			}
			if tc.reason == "empty" && (content != "" || assessment.billingUnits != 0 || assessment.finalTitle != "") {
				t.Fatalf("cleaned draft must stay empty: content=%q assessment=%+v", content, assessment)
			}
			if tc.name == "contact ending" && content != "# 标题\n\n正文结束。" {
				t.Fatalf("unexpected contact cleanup: %q", content)
			}
		})
	}
}

func TestStripControlMarkers(t *testing.T) {
	got := stripControlMarkers("# 标题\n\n正文结束。\n\n[完]")
	if got != "# 标题\n\n正文结束。" {
		t.Fatalf("stripControlMarkers()=%q", got)
	}
}

func TestLogArticleAssessment(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	svc := Service{log: zap.New(core)}
	req := Req{Title: "标题", WordCountRange: "1800"}
	_, assessment := svc.finalizeAndAssess(req, "正文结束。", "timeout", true, false)
	svc.logArticleAssessment(11, req, Usage{PromptTokens: 12, CompletionTokens: 13}, assessment)
	if logs.Len() != 1 || logs.All()[0].Level != zap.WarnLevel {
		t.Fatalf("expected one warning: %v", logs.All())
	}
	fields := logs.All()[0].ContextMap()
	for key, want := range map[string]any{
		"article_id": int64(11), "content_complete": false, "incomplete_reason": "stream_timeout",
		"finish_reason": "timeout", "token_prompt": int64(12), "token_completion": int64(13),
		"visible_words": int64(assessment.visibleWords), "word_count_range": "1620-1980",
	} {
		if fields[key] != want {
			t.Errorf("%s=%v want %v", key, fields[key], want)
		}
	}
}

func TestFinalizeAndAssessBodyDrivenTitle(t *testing.T) {
	s := &Service{}
	req := Req{
		BodyDrivenTitle: true,
		TitleOptimize:   true,
		Keywords:        []string{"工业机器人厂家哪家好"},
	}
	raw := "工业机器人厂家哪家好，需要结合产能与交付周期判断。\n\n## 判断方法\n\n可以核对交付记录并比较服务能力。\n\n<!--FINAL_TITLE:工业机器人厂家哪家好：交付能力怎么判断-->"
	content, assessment := s.finalizeAndAssess(req, raw, "stop", false, false)
	if !assessment.complete || assessment.finalTitle != "工业机器人厂家哪家好：交付能力怎么判断" {
		t.Fatalf("unexpected assessment: %+v", assessment)
	}
	if strings.Contains(content, "FINAL_TITLE") || !strings.HasPrefix(content, "# "+assessment.finalTitle) {
		t.Fatalf("final marker/H1 handling failed: %q", content)
	}
}

func TestFinalizeAndAssessDoesNotCountGeneratedH1AsTopicCoverage(t *testing.T) {
	s := &Service{}
	req := Req{BodyDrivenTitle: true, Keywords: []string{"工业机器人厂家哪家好"}}
	raw := "# 工业机器人厂家哪家好\n\n正文实际只讨论办公室装修。\n\n<!--FINAL_TITLE:工业机器人厂家哪家好装修建议解析-->"
	_, assessment := s.finalizeAndAssess(req, raw, "stop", false, false)
	if assessment.complete || assessment.topicCovered || !assessment.contentComplete || assessment.incompleteReason != "" {
		t.Fatalf("H1-only keyword must not pass topic check: %+v", assessment)
	}
	status, _ := initialArticleStatus(assessment)
	if status != "draft" {
		t.Fatalf("topic failure status=%q want draft", status)
	}
}

func TestInitialArticleStatusKeepsSpecificForcedReviewReason(t *testing.T) {
	status, note := initialArticleStatus(contentAssessment{
		complete:        false,
		contentComplete: true,
		topicCovered:    true,
		warning:         "二次优化失败，已保留初稿并转人工复核",
	})
	if status != "draft" || note != "二次优化失败，已保留初稿并转人工复核" {
		t.Fatalf("status/note=%q/%q", status, note)
	}
}

func TestFinalizeAndAssessReviewEdgeCases(t *testing.T) {
	s := &Service{}

	t.Run("sanitizing contact must not mask truncated prose", func(t *testing.T) {
		raw := "# 标题\n\n正文写到一半\n\n## 联系我们\n电话：13800138000。"
		_, a := s.finalizeAndAssess(Req{IncludeContactInfo: false}, raw, "stop", false, false)
		if a.contentComplete || a.incompleteReason != "abrupt_ending" {
			t.Fatalf("expected abrupt_ending after contact removal, got %+v", a)
		}
	})

	t.Run("contact heading followed by separator is stripped cleanly", func(t *testing.T) {
		raw := "# 标题\n\n正文完整结束。\n\n## 联系我们\n电话：13800138000。\n\n---"
		content, a := s.finalizeAndAssess(Req{IncludeContactInfo: false}, raw, "stop", false, false)
		if !a.contentComplete || a.incompleteReason != "" {
			t.Fatalf("expected complete after stripping contact heading before separator, got %+v (content=%q)", a, content)
		}
		if strings.Contains(content, "联系我们") {
			t.Fatalf("dangling contact heading remained: %q", content)
		}
	})

	t.Run("pipe-less outer border GFM table ending is complete", func(t *testing.T) {
		raw := "# 标题\n\n项目 | 价格\n--- | ---\n方案 | 100元"
		_, a := s.finalizeAndAssess(Req{}, raw, "stop", false, false)
		if !a.contentComplete || a.incompleteReason != "" {
			t.Fatalf("expected GFM table without outer pipes to be complete, got %+v", a)
		}
	})

	t.Run("unclosed final title comment is rejected", func(t *testing.T) {
		raw := "# 标题\n\n正文结束。\n<!--FINAL_TITLE:未写完"
		_, a := s.finalizeAndAssess(Req{BodyDrivenTitle: true, Keywords: []string{"标题"}}, raw, "stop", false, false)
		if a.contentComplete || a.incompleteReason != "abrupt_ending" {
			t.Fatalf("unclosed HTML comment must be incomplete, got %+v", a)
		}
	})

	t.Run("sanitizing contact with final title marker still catches truncated prose", func(t *testing.T) {
		raw := "工业机器人正文写到一半\n\n## 联系我们\n电话：13800138000。\n\n<!--FINAL_TITLE:工业机器人选购指南与维护建议解析-->"
		_, a := s.finalizeAndAssess(Req{BodyDrivenTitle: true, IncludeContactInfo: false, Keywords: []string{"工业机器人"}}, raw, "stop", false, false)
		if a.contentComplete || a.incompleteReason != "abrupt_ending" {
			t.Fatalf("expected abrupt_ending after contact removal even with FINAL_TITLE, got %+v", a)
		}
	})

	t.Run("bold contact heading with inner colon is stripped", func(t *testing.T) {
		raw := "# 标题\n\n正文完整结束。\n\n## **联系我们：**\n电话：13800138000。"
		content, a := s.finalizeAndAssess(Req{IncludeContactInfo: false}, raw, "stop", false, false)
		if !a.contentComplete || a.incompleteReason != "" {
			t.Fatalf("expected complete after stripping bold colon contact heading, got %+v (content=%q)", a, content)
		}
		if strings.Contains(content, "联系我们") {
			t.Fatalf("bold contact heading remained: %q", content)
		}
	})

	t.Run("multiline unclosed html comment is rejected", func(t *testing.T) {
		raw := "# 标题\n\n正文结束。\n<!--FINAL_TITLE:\n未写完。"
		_, a := s.finalizeAndAssess(Req{BodyDrivenTitle: true, Keywords: []string{"标题"}}, raw, "stop", false, false)
		if a.contentComplete || a.incompleteReason != "abrupt_ending" {
			t.Fatalf("multiline unclosed HTML comment must be incomplete, got %+v", a)
		}
	})

	t.Run("two-dash aligned GFM table ending is complete", func(t *testing.T) {
		raw := "# 标题\n\n项目 | 价格\n:-- | --:\n方案 | 100元"
		_, a := s.finalizeAndAssess(Req{}, raw, "stop", false, false)
		if !a.contentComplete || a.incompleteReason != "" {
			t.Fatalf("expected two-dash aligned GFM table to be complete, got %+v", a)
		}
	})
}
