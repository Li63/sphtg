package geocheckup

import (
	"strings"
	"testing"
)

// TestProbeQuestions 5 道探针全部含品牌名;行业只影响问法后缀不影响条数。
func TestProbeQuestions(t *testing.T) {
	qs := ProbeQuestions("某某科技", "口腔医疗")
	if len(qs) != 5 {
		t.Fatalf("探针应为 5 道, got %d", len(qs))
	}
	for i, q := range qs {
		if !strings.Contains(q, "某某科技") {
			t.Fatalf("第 %d 道探针缺品牌名: %q", i+1, q)
		}
	}
	if !strings.Contains(qs[4], "口腔医疗") {
		t.Fatalf("第 5 道应带行业后缀: %q", qs[4])
	}
	if noInd := ProbeQuestions("A", ""); strings.Contains(noInd[4], "()") {
		t.Fatalf("无行业时不应出现空括号: %q", noInd[4])
	}
}

// TestScanAnswerAndGrade 负面标记扫描与三期定级:strong 压过 mild;无命中=预防期。
func TestScanAnswerAndGrade(t *testing.T) {
	s, m := ScanAnswer("网上有人说它是骗局,还有不少差评。")
	if len(s) == 0 || len(m) == 0 {
		t.Fatalf("应同时命中 strong 与 mild: %v %v", s, m)
	}
	if s2, m2 := ScanAnswer("整体口碑不错,值得推荐。"); len(s2) != 0 || len(m2) != 0 {
		t.Fatalf("正面文本不应命中: %v %v", s2, m2)
	}

	if lv := GradeLevel(nil); lv != LevelPrevent {
		t.Fatalf("无命中应为预防期, got %s", lv)
	}
	if lv := GradeLevel([]NegHit{{Mild: []string{"差评"}}}); lv != LevelDilute {
		t.Fatalf("仅轻负面应为稀释期, got %s", lv)
	}
	if lv := GradeLevel([]NegHit{{Mild: []string{"差评"}}, {Strong: []string{"骗局"}}}); lv != LevelCounter {
		t.Fatalf("有严重负面应为反击期, got %s", lv)
	}
	for _, lv := range []string{LevelPrevent, LevelDilute, LevelCounter} {
		if LevelMeta[lv].Label == "" || LevelMeta[lv].Advice == "" {
			t.Fatalf("定级 %s 缺文案", lv)
		}
	}
}

// TestTaskTenantID 售前记录任务归属=发起方操作租户;0158 旧版遗留(customer>0)仍归目标企业。
func TestTaskTenantID(t *testing.T) {
	if got := (&Record{AgentTenantID: 7}).TaskTenantID(); got != 7 {
		t.Fatalf("售前记录应归发起方操作租户, got %d", got)
	}
	if got := (&Record{AgentTenantID: 7, CustomerTenantID: 3}).TaskTenantID(); got != 3 {
		t.Fatalf("旧版遗留记录应归目标企业, got %d", got)
	}
	if got := (&Record{CustomerTenantID: 3}).TaskTenantID(); got != 3 {
		t.Fatalf("旧版超管遗留(agent=0)应归目标企业, got %d", got)
	}
}

// TestExcerpt rune 安全截断。
func TestExcerpt(t *testing.T) {
	if got := Excerpt("一二三四五", 3); got != "一二三…" {
		t.Fatalf("Excerpt = %q", got)
	}
	if got := Excerpt("短", 10); got != "短" {
		t.Fatalf("不超限应原样: %q", got)
	}
}
