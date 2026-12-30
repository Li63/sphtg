package selfmedia

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/infra/pybrowser"
)

type postSubmitExtraArg struct {
	want, sohu bool
	safety     string
}

func (a postSubmitExtraArg) Match(value driver.Value) bool {
	var data []byte
	switch v := value.(type) {
	case []byte:
		data = v
	case string:
		data = []byte(v)
	default:
		return false
	}
	var extra recordExtra
	if json.Unmarshal(data, &extra) != nil {
		return false
	}
	if extra.Verification != nil || extra.RetrySafety != a.safety || (extra.PostSubmitDiagnostic != nil) != a.want {
		return false
	}
	if !a.want {
		return true
	}
	d := extra.PostSubmitDiagnostic
	if a.sohu {
		return d.SohuResult == "review_pending" && d.RequestState == "" && d.BusinessState == "" && d.Route == "" && d.ListSurface == ""
	}
	return d.RequestState == "response_2xx" && d.BusinessState == "accepted" &&
		d.Route == "content_list" && d.ListSurface == "candidate_cards_visible" &&
		d.SubmitPhase == "confirmation" && d.ConfirmationState == "clicked" &&
		d.ReceiptPostID == "present"
}

func TestOnlineFailurePersistsProtectedDiagnosticsWithoutVerification(t *testing.T) {
	for _, tc := range []struct {
		name       string
		platform   string
		checkpoint bool
		want       bool
		cause      error
	}{
		{name: "click timeout", platform: "toutiao", checkpoint: true, want: true, cause: context.DeadlineExceeded},
		{name: "explicit rejection", platform: "toutiao", checkpoint: true, cause: platform.ErrContentRejected},
		{name: "current Bilibili checkpoint", platform: "bilibili", checkpoint: true, want: true, cause: platform.ErrUnknown},
		{name: "Bilibili before checkpoint", platform: "bilibili", cause: platform.ErrUnknown},
		{name: "current Sohu checkpoint", platform: "sohu", checkpoint: true, want: true, cause: platform.ErrUnknown},
		{name: "pre-submit failure", platform: "toutiao", cause: platform.ErrUnknown},
		{name: "other platform", platform: "zhihu", checkpoint: true, cause: platform.ErrUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			started := any(nil)
			if tc.checkpoint {
				started = time.Now().UTC()
			}
			diagnostic := &platform.PublishPostSubmitDiagnostic{
				RequestState: "response_2xx", BusinessState: "accepted",
				Route: "content_list", ListSurface: "candidate_cards_visible",
				SubmitPhase: "confirmation", ConfirmationState: "clicked",
				ReceiptPostID: "present",
			}
			if tc.platform == "sohu" {
				diagnostic = &platform.PublishPostSubmitDiagnostic{SohuResult: "review_pending"}
			}
			cause := &postSubmitDiagnosticError{err: tc.cause, diagnostic: diagnostic}
			code, safety := "submit_not_completed", retrySafetyOutcomeUnknown
			if tc.cause == platform.ErrContentRejected {
				code, safety = "content_rejected", retrySafetyManualActionRequired
			}
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `publish_records` .* FOR UPDATE").
				WithArgs("current", int64(17), 1).
				WillReturnRows(sqlmock.NewRows([]string{
					"id", "tenant_id", "account_id", "platform_code", "execution_channel",
					"status", "extra", "final_submit_started_at", "attempt_id",
				}).AddRow(17, 1, 2, tc.platform, publish.ExecutionOnline,
					publish.StatusRunning, []byte(`{"kind":"selfmedia","verification":{"stage":"auto_checking"}}`), started, "current"))
			mock.ExpectExec("UPDATE `publish_records` SET").
				WithArgs("agent", sqlmock.AnyArg(), code, sqlmock.AnyArg(), postSubmitExtraArg{want: tc.want, sohu: tc.platform == "sohu", safety: safety},
					publish.StatusFailed, sqlmock.AnyArg(), int64(17), publish.StatusRunning, "current").
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
			if flipped := svc.failRecord(17, cause, "current"); flipped != !tc.checkpoint {
				t.Fatalf("unexpected pre-submit failover eligibility: %v", flipped)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPostSubmitDiagnosticRejectsStaleAttempt(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	cause := &postSubmitDiagnosticError{err: platform.ErrUnknown, diagnostic: &platform.PublishPostSubmitDiagnostic{
		RequestState: "response_2xx", BusinessState: "accepted",
		Route: "content_list", ListSurface: "candidate_cards_visible",
		SubmitPhase: "confirmation", ConfirmationState: "clicked",
		ReceiptPostID: "present",
	}}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records` .* FOR UPDATE").
		WithArgs("old", int64(17), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "attempt_id"}))
	mock.ExpectRollback()
	if svc.failRecord(17, cause, "old") {
		t.Fatal("stale attempt altered record")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPostSubmitDiagnosticExecutorErrorMappingAndRetryReset(t *testing.T) {
	err := publishExecutorError(&pybrowser.APIError{Code: "unknown", Status: 200,
		PostSubmitDiagnostic: &pybrowser.PostSubmitDiagnosticDTO{
			RequestState: "response_2xx", BusinessState: "accepted",
			Route: "content_list", ListSurface: "candidate_cards_visible",
			SubmitPhase: "confirmation", ConfirmationState: "clicked",
			ReceiptPostID: "present",
		}})
	if d := validatedPostSubmitDiagnostic("toutiao", postSubmitDiagnosticOf(err)); d == nil || d.BusinessState != "accepted" {
		t.Fatalf("executor error lost bounded post-submit evidence: %+v", d)
	}
	previous, _ := json.Marshal(recordExtra{Kind: "selfmedia", PostSubmitDiagnostic: &postSubmitDiagnostic{
		RequestState: "response_2xx", BusinessState: "accepted",
		Route: "content_list", ListSurface: "candidate_cards_visible",
		SubmitPhase: "confirmation", ConfirmationState: "clicked",
		ReceiptPostID: "present",
	}})
	updates := retryRecordUpdates(publish.Record{Extra: previous})
	var reset recordExtra
	if json.Unmarshal(updates["extra"].([]byte), &reset) != nil || reset.PostSubmitDiagnostic != nil {
		t.Fatal("authorized retry retained previous attempt diagnostic")
	}
}
