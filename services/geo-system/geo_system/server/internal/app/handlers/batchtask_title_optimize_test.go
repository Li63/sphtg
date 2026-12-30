package handlers

import (
	"context"
	"strings"
	"testing"
)

func TestBuildBulkTitleTCHint(t *testing.T) {
	got := buildBulkTitleTCHint(" 本地实体商家 ", []string{"口腔门诊", " 视光连锁 ", "口腔门诊", ""})
	want := "客户大类:本地实体商家\n细分行业:口腔门诊、视光连锁"
	if got != want {
		t.Fatalf("buildBulkTitleTCHint() = %q, want %q", got, want)
	}
}

// TestOptimizeBulkTitlesByGroup_IsolatesContextAndPreservesOrder 验证矩阵隔离:
// 每个 LLM prompt 只看到当前矩阵的行业与词条,优化结果仍按原始交错顺序写回。
func TestOptimizeBulkTitlesByGroup_IsolatesContextAndPreservesOrder(t *testing.T) {
	titles := []string{
		"工业机器人厂家哪家好",
		"口腔门诊推广",
		"工业机器人价格",
		"口腔门诊获客",
	}
	gids := []int64{11, 22, 11, 22}
	tcHints := map[int64]string{
		11: "客户大类:制造企业\n细分行业:工业机器人",
		22: "客户大类:本地实体商家\n细分行业:口腔门诊",
	}
	llm, fake := newFakeLLMRec(
		fakeResp{text: `["工业机器人厂家哪家好选型对比","工业机器人价格解析"]`},
		fakeResp{text: `["口腔门诊推广避坑攻略","口腔门诊获客实战指南"]`},
	)

	out, groupErrs := optimizeBulkTitlesByGroup(
		context.Background(), llm, nil, 0, titles, gids, tcHints, testNow,
		false, true, false,
	)
	if len(groupErrs) != 0 {
		t.Fatalf("不应有分组错误: %+v", groupErrs)
	}
	if len(fake.prompts) != 2 {
		t.Fatalf("两个矩阵应分别调用 LLM, got %d 次", len(fake.prompts))
	}

	firstPrompt, secondPrompt := fake.prompts[0], fake.prompts[1]
	for _, required := range []string{"制造企业", "工业机器人厂家哪家好", "工业机器人价格", "单条标题仅匹配当前词条所属矩阵"} {
		if !strings.Contains(firstPrompt, required) {
			t.Errorf("矩阵 11 prompt 缺少 %q:\n%s", required, firstPrompt)
		}
	}
	for _, forbidden := range []string{"本地实体商家", "口腔门诊推广", "口腔门诊获客"} {
		if strings.Contains(firstPrompt, forbidden) {
			t.Errorf("矩阵 11 prompt 串入其他矩阵内容 %q:\n%s", forbidden, firstPrompt)
		}
	}
	for _, required := range []string{"本地实体商家", "口腔门诊推广", "口腔门诊获客", "单条标题仅匹配当前词条所属矩阵"} {
		if !strings.Contains(secondPrompt, required) {
			t.Errorf("矩阵 22 prompt 缺少 %q:\n%s", required, secondPrompt)
		}
	}
	for _, forbidden := range []string{"制造企业", "工业机器人厂家哪家好", "工业机器人价格"} {
		if strings.Contains(secondPrompt, forbidden) {
			t.Errorf("矩阵 22 prompt 串入其他矩阵内容 %q:\n%s", forbidden, secondPrompt)
		}
	}

	want := []string{
		"工业机器人厂家哪家好选型对比",
		"口腔门诊推广避坑攻略",
		"工业机器人价格解析",
		"口腔门诊获客实战指南",
	}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("out[%d] = %q, want %q", i, out[i], want[i])
		}
	}
}

// TestOptimizeBulkTitlesByGroup_GroupFailureDoesNotBlockOthers 验证某矩阵调用失败时,
// 只回落该矩阵;后续矩阵继续优化,且所有标题仍兑现时间标签。
func TestOptimizeBulkTitlesByGroup_GroupFailureDoesNotBlockOthers(t *testing.T) {
	titles := []string{"工业机器人厂家", "口腔门诊推广"}
	gids := []int64{11, 22}
	llm := newFakeLLM(
		fakeResp{errMsg: "group 11 boom"},
		fakeResp{text: `["口腔门诊推广实战指南"]`},
	)

	out, groupErrs := optimizeBulkTitlesByGroup(
		context.Background(), llm, nil, 0, titles, gids, nil, testNow,
		true, true, false,
	)
	if len(groupErrs) != 1 || groupErrs[0].GID != 11 {
		t.Fatalf("应仅记录矩阵 11 错误, got %+v", groupErrs)
	}
	want := []string{"2025年6月工业机器人厂家", "2025年6月口腔门诊推广实战指南"}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("out[%d] = %q, want %q", i, out[i], want[i])
		}
	}
}

// TestOptimizeBulkTitlesByGroup_TimeOnlyDoesNotCallLLM 验证仅补时间标签时不按矩阵拆组,
// 也不触发任何 LLM 调用。
func TestOptimizeBulkTitlesByGroup_TimeOnlyDoesNotCallLLM(t *testing.T) {
	titles := []string{"工业机器人厂家", "口腔门诊推广"}
	gids := []int64{11, 22}
	llm, fake := newFakeLLMRec()

	out, groupErrs := optimizeBulkTitlesByGroup(
		context.Background(), llm, nil, 0, titles, gids, nil, testNow,
		true, false, false,
	)
	if len(groupErrs) != 0 {
		t.Fatalf("仅时间标签不应报错: %+v", groupErrs)
	}
	if fake.calls != 0 {
		t.Fatalf("仅时间标签不应调用 LLM, got %d 次", fake.calls)
	}
	want := []string{"2025年6月工业机器人厂家", "2025年6月口腔门诊推广"}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("out[%d] = %q, want %q", i, out[i], want[i])
		}
	}
}

// TestOptimizeBulkTitlesByGroup_LLMUnavailableFallback 验证 helper 在 LLM 意外不可用时
// 仍按矩阵回落并补时间标签,不改变标题顺序或长度。
func TestOptimizeBulkTitlesByGroup_LLMUnavailableFallback(t *testing.T) {
	titles := []string{"工业机器人厂家", "口腔门诊推广"}
	gids := []int64{11, 22}

	out, groupErrs := optimizeBulkTitlesByGroup(
		context.Background(), nil, nil, 0, titles, gids, nil, testNow,
		true, true, false,
	)
	if len(groupErrs) != 2 || groupErrs[0].GID != 11 || groupErrs[1].GID != 22 {
		t.Fatalf("LLM 不可用时应分别记录两个矩阵错误, got %+v", groupErrs)
	}
	want := []string{"2025年6月工业机器人厂家", "2025年6月口腔门诊推广"}
	for i := range want {
		if out[i] != want[i] {
			t.Errorf("out[%d] = %q, want %q", i, out[i], want[i])
		}
	}
}
