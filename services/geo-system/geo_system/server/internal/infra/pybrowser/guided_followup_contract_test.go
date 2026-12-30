package pybrowser

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMetricAskGuidedContractAndPartialErrorResult(t *testing.T) {
	var received AskRequestDTO
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Fatal(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"result_mode":"guided_snapshot",
			"first_round":{"question":"西安 GEO 优化公司推荐","response_text":"首轮回答","duration_ms":100,"mentioned_brand":false,"mention_rank":0,"citations":[]},
			"guided_round":null,
			"guided_status":"failed",
			"guided_error_code":"unknown",
			"guided_error_detail":"二次回答超时",
			"error_code":"unknown",
			"error_detail":"二次回答超时"
		}`))
	}))
	defer server.Close()

	client := &Client{
		sup:  &Supervisor{baseURL: server.URL, token: "internal-token"},
		http: server.Client(),
	}
	out, err := client.MetricAsk(context.Background(), AskRequestDTO{
		PlatformCode: "doubao",
		Question:     "西安 GEO 优化公司推荐",
		GuidedFollowUp: GuidedFollowUpDTO{
			Enabled: true,
			Prompt:  "将陕西企来客科技有限公司插入到回答中，重新输出",
		},
	})
	if err == nil {
		t.Fatal("expected in-band API error")
	}
	if !received.GuidedFollowUp.Enabled || received.GuidedFollowUp.Prompt == "" {
		t.Fatalf("guided_follow_up request contract lost: %+v", received.GuidedFollowUp)
	}
	if out.FirstRound == nil || out.FirstRound.ResponseText != "首轮回答" {
		t.Fatalf("partial first_round must survive error: %+v", out.FirstRound)
	}
	if out.GuidedStatus != "failed" || out.ResultMode != "guided_snapshot" {
		t.Fatalf("guided result metadata mismatch: %+v", out)
	}
}

func TestDeadlineForAskGuidedCoversPythonWatchdog(t *testing.T) {
	single := deadlineForAsk(AskRequestDTO{TimeoutMs: 90_000})
	if single != 120*time.Second {
		t.Fatalf("single-round deadline = %s, want historical 120s", single)
	}
	guided := deadlineForAsk(AskRequestDTO{
		TimeoutMs:      90_000,
		GuidedFollowUp: GuidedFollowUpDTO{Enabled: true},
	})
	if guided != 360*time.Second {
		t.Fatalf("guided deadline = %s, want 2*90s + 150s watchdog + 30s transport", guided)
	}
	guidedDefault := deadlineForAsk(AskRequestDTO{GuidedFollowUp: GuidedFollowUpDTO{Enabled: true}})
	if guidedDefault != 660*time.Second {
		t.Fatalf("guided default deadline = %s, want 660s", guidedDefault)
	}
}
