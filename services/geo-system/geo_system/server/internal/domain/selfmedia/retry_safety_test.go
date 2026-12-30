package selfmedia

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestRetryRecordUpdatesClearsPreviousOutcome(t *testing.T) {
	now := time.Now()
	extra, err := json.Marshal(recordExtra{
		Kind:             "selfmedia",
		AccountName:      "测试账号",
		PlatformName:     "今日头条",
		CurrentStep:      "发布失败",
		StepHistory:      []string{"填写正文", "确认发布", "发布失败"},
		Reasons:          []string{"网络异常"},
		SubmitState:      submitStateFinalStarted,
		DesktopAttemptID: "attempt-old",
		DesktopAssets: []DesktopTaskAsset{{
			ID: "cover", SourceRef: "https://cdn.example.test/old.png", Kind: "cover",
		}},
		DesktopSnapshotDigest: "old-digest",
		FailurePhase:          "body_write",
		FailureFingerprint:    "toutiao:body_write:format_repair_exhausted",
		RetrySafety:           retrySafetySafeBeforeSubmit,
		FormatValidation: &formatValidation{
			Strategy: "clipboard_html", Capability: "rich", FormatPreserved: false,
			Reason: "format_repair_exhausted",
		},
	})
	if err != nil {
		t.Fatalf("marshal extra: %v", err)
	}
	rec := publish.Record{
		Status:         publish.StatusFailed,
		ErrorCode:      "unknown",
		ErrorMessage:   "结果未知",
		PlatformPostID: "post-123",
		PublishedURL:   "https://example.com/post-123",
		PublishedAt:    &now,
		Extra:          extra,
	}

	updates := retryRecordUpdates(rec)
	if updates["status"] != publish.StatusPending {
		t.Fatalf("status = %v, want pending", updates["status"])
	}
	for _, key := range []string{"error_code", "error_message", "platform_post_id", "published_url"} {
		if got := updates[key]; got != "" {
			t.Errorf("%s = %#v, want empty", key, got)
		}
	}
	if updates["published_at"] != nil {
		t.Errorf("published_at = %#v, want nil", updates["published_at"])
	}

	var reset recordExtra
	resetRaw, ok := updates["extra"].([]byte)
	if !ok {
		t.Fatalf("extra type = %T, want []byte", updates["extra"])
	}
	if err := json.Unmarshal(resetRaw, &reset); err != nil {
		t.Fatalf("unmarshal reset extra: %v", err)
	}
	if reset.CurrentStep != "排队中" || reset.SubmitState != "" {
		t.Errorf("reset extra = %+v", reset)
	}
	if reset.DesktopAttemptID != "" || len(reset.DesktopAssets) != 0 || reset.DesktopSnapshotDigest != "" {
		t.Errorf("旧桌面执行批次的素材快照未清空: %+v", reset)
	}
	if len(reset.StepHistory) != 0 || len(reset.Reasons) != 0 {
		t.Errorf("步骤或原因未清空: %+v", reset)
	}
	if reset.FailurePhase != "" || reset.FailureFingerprint != "" || reset.RetrySafety != "" || reset.FormatValidation != nil {
		t.Errorf("旧失败诊断未清空: %+v", reset)
	}
	if reset.AccountName != "测试账号" || reset.PlatformName != "今日头条" {
		t.Errorf("展示信息未保留: %+v", reset)
	}
}

func TestReportedDesktopFailureCannotUseGenericRetry(t *testing.T) {
	extra, err := json.Marshal(recordExtra{RetrySafety: retrySafetySafeBeforeSubmit})
	if err != nil {
		t.Fatal(err)
	}
	rec := publish.Record{
		Status: publish.StatusFailed, ErrorCode: "platform_down",
		ExecutionChannel: publish.ExecutionDesktop, Extra: extra,
	}
	if retryablePreSubmitFailure(rec) {
		t.Fatal("desktop failure may have been manually published after the client stopped")
	}
	rec.ExecutionChannel = publish.ExecutionOnline
	if !retryablePreSubmitFailure(rec) {
		t.Fatal("online safe pre-submit failure should retain its retry rule")
	}
}

func TestRecordHasFinalSubmitEvidenceCoversLegacyRows(t *testing.T) {
	now := time.Now()
	checkpointExtra, _ := json.Marshal(recordExtra{SubmitState: submitStateFinalStarted})
	for name, rec := range map[string]publish.Record{
		"checkpoint column":       {FinalSubmitStartedAt: &now},
		"legacy extra":            {Extra: checkpointExtra},
		"post id":                 {PlatformPostID: "post-1"},
		"post url":                {PublishedURL: "https://example.invalid/post-1"},
		"published time":          {PublishedAt: &now},
		"legacy unknown":          {ErrorCode: "unknown"},
		"desktop checkpoint":      {Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop, ErrorCode: "unknown", Extra: checkpointExtra},
		"desktop pending unknown": {Status: publish.StatusPending, ExecutionChannel: publish.ExecutionDesktop, ErrorCode: "unknown"},
		"submit result unknown":   {Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop, ErrorCode: "submit_result_unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			if !RecordHasFinalSubmitEvidence(rec) {
				t.Fatalf("final-submit evidence was not recognized: %+v", rec)
			}
		})
	}
	if RecordHasFinalSubmitEvidence(publish.Record{ErrorCode: "content_rejected", Extra: json.RawMessage(`{}`)}) {
		t.Fatal("explicit pre-submit failure must remain retryable")
	}
	if !RecordHasFinalSubmitEvidence(publish.Record{
		Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop,
		ErrorCode: "unknown", Extra: json.RawMessage(`{}`),
	}) {
		t.Fatal("legacy desktop unknown must remain protected until explicitly reconciled")
	}
}

func TestAllPlatformModesRejectUnknownRetryAndFailover(t *testing.T) {
	for _, platformCode := range AllCodes() {
		t.Run(platformCode, func(t *testing.T) {
			rec := publish.Record{
				PlatformCode: platformCode,
				Status:       publish.StatusUnknown,
				ErrorCode:    "submit_result_unknown",
				Extra:        json.RawMessage(`{"retry_safety":"outcome_unknown"}`),
			}
			if !RecordHasFinalSubmitEvidence(rec) {
				t.Fatal("unknown record was not recognized as immutable submit evidence")
			}
			if retryablePreSubmitFailure(rec) {
				t.Fatal("unknown record was accepted by retry policy")
			}
			if shouldFailover(rec.ErrorCode) || shouldFailover("unknown") {
				t.Fatal("unknown outcome was accepted by account failover policy")
			}
		})
	}
}
