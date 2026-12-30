package queue

import (
	"encoding/json"
	"testing"
)

func TestGenerateJobOldPayloadDefaultsBodyTitlePolicy(t *testing.T) {
	var job GenerateJob
	if err := json.Unmarshal([]byte(`{"title":"旧任务工作标题"}`), &job); err != nil {
		t.Fatal(err)
	}
	if job.Title != "旧任务工作标题" || job.BodyDrivenTitle || job.TitleAddTimeLabel || job.TitleOptimize || job.TitleIncludeBrand || job.OptimizeForLLM {
		t.Fatalf("unexpected old payload decode: %+v", job)
	}
}

func TestGenerateJobBodyTitlePolicyRoundTrip(t *testing.T) {
	want := GenerateJob{
		Title: "工作标题", BodyDrivenTitle: true, TitleAddTimeLabel: true,
		TitleOptimize: true, TitleIncludeBrand: true, OptimizeForLLM: true,
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	var got GenerateJob
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Title != want.Title || !got.BodyDrivenTitle || !got.TitleAddTimeLabel || !got.TitleOptimize || !got.TitleIncludeBrand || !got.OptimizeForLLM {
		t.Fatalf("round trip mismatch: got=%+v want=%+v", got, want)
	}
}
