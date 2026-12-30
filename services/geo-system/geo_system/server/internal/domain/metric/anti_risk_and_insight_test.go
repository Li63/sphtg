package metric

import (
	"strings"
	"testing"
)

func TestBuildInsightPromptResolvesUnmentionedContradiction(t *testing.T) {
	prompt := buildInsightPrompt(
		&Query{PlatformCode: "doubao", ResponseText: "推荐某竞品公司，服务响应快。"},
		&Question{Dimension: "口碑评价", Question: "西安有哪些好的企业服务商？"},
		[]string{"企来客"},
	)
	if strings.Contains(prompt, "必须对上述 10 个固定维度逐一打分") {
		t.Fatal("prompt still contains contradictory mandatory 10-dimension scoring instruction")
	}
	if !strings.Contains(prompt, "若 brand_mentioned=false: dimension_hits、evidence_quotes、brand_attributes 均必须返回空数组 []") {
		t.Fatal("prompt missing explicit empty-array constraint for brand_mentioned=false")
	}
}

func TestInflightInsightTrackingGatesAnalysisUntilDone(t *testing.T) {
	s := &Scheduler{}
	const taskID int64 = 88

	if s.hasInflightInsight(taskID) {
		t.Fatal("expected no inflight insight initially")
	}
	s.beginInflightInsight(taskID)
	s.beginInflightInsight(taskID)
	if !s.hasInflightInsight(taskID) {
		t.Fatal("expected inflight insight to be active")
	}
	s.endInflightInsight(taskID)
	if !s.hasInflightInsight(taskID) {
		t.Fatal("expected inflight insight to stay active while second worker runs")
	}
	s.endInflightInsight(taskID)
	if s.hasInflightInsight(taskID) {
		t.Fatal("expected inflight insight to clear after last worker finishes")
	}
}

func TestNaturalProbeQuestionsPreserveVerifiableExpectedAnswer(t *testing.T) {
	seenPhrases := map[string]bool{}
	for i := 0; i < 40; i++ {
		pq, err := chooseProbeQuestion()
		if err != nil {
			t.Fatalf("chooseProbeQuestion error: %v", err)
		}
		if pq.text == "" || pq.answer == "" {
			t.Fatalf("empty probe question or expected answer: %+v", pq)
		}
		if strings.Contains(pq.text, "请直接回答阿拉伯数字，不要解释") {
			t.Fatalf("probe question still uses robotic fingerprint template: %q", pq.text)
		}
		if !answerMatchesProbe(pq.answer, pq.answer) {
			t.Fatalf("expected answer %q failed self-match", pq.answer)
		}
		if !answerMatchesProbe("算了一下，结果是 "+pq.answer+" 份。", pq.answer) {
			t.Fatalf("conversational answer failed match for %q", pq.answer)
		}
		seenPhrases[pq.text] = true
	}
	if len(seenPhrases) < 2 {
		t.Fatalf("expected varied natural probe templates, got %v", seenPhrases)
	}
}

func TestResolveLoginFingerprintSeedStability(t *testing.T) {
	svc := &Service{}
	seed := svc.resolveLoginFingerprintSeed(1, 0, 99)
	if seed < 1_000_000_000 || seed >= 2_000_000_000 {
		t.Fatalf("unexpected generated fingerprint seed: %d", seed)
	}
	if got := svc.resolveLoginFingerprintSeed(1, 5678, 99); got != 5678 {
		t.Fatalf("expected fallback seed 5678 for existing account, got %d", got)
	}
}
