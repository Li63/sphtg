package generation

import (
	"strings"
	"testing"
	"time"
)

var bodyTitleTestNow = time.Date(2026, 8, 7, 12, 0, 0, 0, time.Local)

func TestExtractBodyTitleMarker(t *testing.T) {
	raw := "正文完整结束。\n\n<!--FINAL_TITLE:工业机器人厂家怎么选-->"
	body, title, found := extractBodyTitleMarker(raw)
	if !found || title != "工业机器人厂家怎么选" {
		t.Fatalf("marker not extracted: found=%v title=%q", found, title)
	}
	if body != "正文完整结束。" || strings.Contains(body, "FINAL_TITLE") {
		t.Fatalf("marker leaked into body: %q", body)
	}
}

func TestExtractBodyTitleMarkerRequiresFinalLine(t *testing.T) {
	raw := "正文结束。\n<!--FINAL_TITLE:工业机器人厂家怎么选-->\n模型补充解释。"
	body, _, found := extractBodyTitleMarker(raw)
	if found {
		t.Fatal("marker followed by extra output must be rejected")
	}
	if strings.Contains(body, "FINAL_TITLE") || !strings.Contains(body, "模型补充解释") {
		t.Fatalf("protocol marker should be stripped without clipping prose: %q", body)
	}
}

func TestResolveBodyDrivenTitleAcceptsSupportedTitle(t *testing.T) {
	s := &Service{}
	req := Req{
		Title:             "工业机器人厂家哪家好",
		Keywords:          []string{"工业机器人厂家哪家好"},
		TitleAddTimeLabel: true,
		TitleOptimize:     true,
	}
	body := "工业机器人厂家哪家好，不能只看宣传。正文会说明判断方法、交付能力与选择建议。"
	got := s.resolveBodyDrivenTitle(req, "工业机器人厂家哪家好：交付能力怎么判断", body, true, bodyTitleTestNow)
	if got.source != "body" || got.fallbackReason != "" {
		t.Fatalf("supported title unexpectedly rejected: %+v", got)
	}
	if got.title != "2026年8月工业机器人厂家哪家好：交付能力怎么判断" {
		t.Fatalf("unexpected final title: %q", got.title)
	}
}

func TestResolveBodyDrivenTitleRejectsUnsupportedPromise(t *testing.T) {
	s := &Service{}
	req := Req{
		Keywords:          []string{"工业机器人厂家哪家好"},
		TitleAddTimeLabel: true,
	}
	body := "工业机器人厂家哪家好，正文只介绍企业的基本情况与常见应用。"
	got := s.resolveBodyDrivenTitle(req, "工业机器人厂家哪家好避坑指南与风险清单", body, true, bodyTitleTestNow)
	if got.source != "fallback" || !strings.HasPrefix(got.fallbackReason, "unsupported_promise") {
		t.Fatalf("unsupported promise should fall back: %+v", got)
	}
	if got.title != "2026年8月工业机器人厂家哪家好" {
		t.Fatalf("fallback must not keep unsupported promise: %q", got.title)
	}
}

func TestResolveBodyDrivenTitleRequiresCompleteCoreKeyword(t *testing.T) {
	s := &Service{}
	req := Req{Keywords: []string{"工业机器人厂家哪家好"}}
	body := "工业机器人厂家哪家好，需要从产能、交付周期和服务能力判断。"
	got := s.resolveBodyDrivenTitle(req, "工业机器人厂家选择方法与能力判断解析", body, true, bodyTitleTestNow)
	if got.source != "fallback" || got.fallbackReason != "core_keyword_missing_from_title" {
		t.Fatalf("partial keyword must not pass: %+v", got)
	}
	if got.title != "工业机器人厂家哪家好" {
		t.Fatalf("fallback should preserve the complete keyword: %q", got.title)
	}
}

func TestBodyTopicCheckIgnoresLeadingH1(t *testing.T) {
	body := "# 工业机器人厂家哪家好\n\n正文实际只讨论办公室装修。"
	if bodyContainsCore(body, "工业机器人厂家哪家好") {
		t.Fatal("leading H1 must not make topic coverage pass")
	}
}

func TestResolveBodyDrivenTitleMissingMarkerFallsBack(t *testing.T) {
	s := &Service{}
	req := Req{Title: "带有评估报告承诺的工作标题", Keywords: []string{"工业机器人厂家"}}
	body := "工业机器人厂家需要结合产能和交付周期判断。"
	got := s.resolveBodyDrivenTitle(req, "", body, false, bodyTitleTestNow)
	if got.title != "工业机器人厂家" || got.fallbackReason != "missing_marker" {
		t.Fatalf("missing marker fallback = %+v", got)
	}
}

func TestBodyDrivenTitlePromptLocksOrderAndMarker(t *testing.T) {
	s := &Service{}
	prompt := s.bodyDrivenTitlePrompt(Req{TitleAddTimeLabel: true, TitleOptimize: true}, "工业机器人厂家", bodyTitleTestNow)
	for _, want := range []string{
		"精通生成式 AI 答案检索收录规则",
		"搜索引擎易抓取、大模型高引用、符合平台合规要求",
		"正文是最终标题的事实边界",
		"再同时结合核心长尾词与工作标题",
		"兼具传播力与大模型高召回属性",
		"提高进入检索与召回候选池的概率",
		"自然、完整地包含",
		"必须先完整写完正文",
		"正文阶段禁止输出一级标题",
		"最终标题只能概括正文已经覆盖的内容",
		"30 个字符以内",
		"总长度仍不得超过 30 个字符",
		"2026年8月",
		"<!--FINAL_TITLE:最终标题-->",
		"标记后不得再输出任何字符",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestResolveBodyDrivenTitleEnforcesMax30Chars(t *testing.T) {
	s := &Service{}
	req := Req{
		Keywords:          []string{"工业机器人厂家哪家好"},
		TitleAddTimeLabel: true,
		TitleOptimize:     true,
	}
	body := "工业机器人厂家哪家好，正文说明了产能交付与服务能力。"

	// "2026年8月" (7 字) + 23 字 = 恰好 30 字 → 通过
	okCandidate := "工业机器人厂家哪家好：产能交付和服务能力实测说" // 23 字
	gotOK := s.resolveBodyDrivenTitle(req, okCandidate, body, true, bodyTitleTestNow)
	if gotOK.source != "body" || gotOK.fallbackReason != "" {
		t.Fatalf("30-char title should pass: %+v", gotOK)
	}
	if len([]rune(gotOK.title)) != 30 {
		t.Fatalf("expected 30 runes, got %d (%q)", len([]rune(gotOK.title)), gotOK.title)
	}

	// "2026年8月" (7 字) + 24 字 = 31 字 → 触发 title_length 回落
	overCandidate := "工业机器人厂家哪家好：产能交付和服务能力实测说明" // 24 字
	gotOver := s.resolveBodyDrivenTitle(req, overCandidate, body, true, bodyTitleTestNow)
	if gotOver.source != "fallback" || gotOver.fallbackReason != "title_length" {
		t.Fatalf("31-char title should fall back with title_length: %+v", gotOver)
	}
}
