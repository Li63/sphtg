package selfmedia

import (
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestRetryablePreSubmitFailureAllowsExplicitCodes(t *testing.T) {
	for _, code := range []string{
		"content_rejected", "captcha", "rate_limit", "login_required",
		"account_banned", "timeout", "unknown", "submit_result_unknown", "duplicate", "",
	} {
		rec := publish.Record{Status: publish.StatusFailed, ErrorCode: code}
		if retryablePreSubmitFailure(rec) {
			t.Errorf("error_code=%q must not be retryable", code)
		}
	}

	safe := publish.Record{
		Status: publish.StatusFailed, ErrorCode: "platform_down",
		Extra: []byte(`{"retry_safety":"safe_before_submit"}`),
	}
	if !retryablePreSubmitFailure(safe) {
		t.Fatal("pre-submit platform_down should be retryable")
	}
	formatFailure := safe
	formatFailure.ErrorCode = "format_repair_exhausted"
	if !retryablePreSubmitFailure(formatFailure) {
		t.Fatal("pre-submit format_repair_exhausted should reuse the same record")
	}
	prepareFailure := safe
	prepareFailure.ErrorCode = "task_prepare_failed"
	prepareFailure.ExecutionChannel = publish.ExecutionOnline
	if !retryablePreSubmitFailure(prepareFailure) {
		t.Fatal("pre-submit task_prepare_failed should reuse the same record")
	}
	desktopPrepareFailure := prepareFailure
	desktopPrepareFailure.ExecutionChannel = publish.ExecutionDesktop
	if retryablePreSubmitFailure(desktopPrepareFailure) {
		t.Fatal("desktop task_prepare_failed must remain blocked")
	}
	prepareFailure.Extra = []byte(`{"retry_safety":"outcome_unknown"}`)
	if retryablePreSubmitFailure(prepareFailure) {
		t.Fatal("task_prepare_failed without durable safe_before_submit evidence must fail closed")
	}
	legacy := safe
	legacy.Extra = []byte(`{}`)
	if retryablePreSubmitFailure(legacy) {
		t.Fatal("platform_down without durable safe_before_submit evidence must fail closed")
	}

	checkpoint := time.Now()
	safe.FinalSubmitStartedAt = &checkpoint
	if retryablePreSubmitFailure(safe) {
		t.Fatal("platform_down with final-submit checkpoint must not be retryable")
	}
}
