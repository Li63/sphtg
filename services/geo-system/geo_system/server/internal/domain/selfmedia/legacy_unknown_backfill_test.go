package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestLegacyOnlineUnknownUpdates(t *testing.T) {
	now := time.Now().UTC()
	checkpoint := now.Add(-time.Hour)
	for _, tc := range []struct {
		name, extra, code     string
		checkpoint, published *time.Time
		status, reason        string
	}{
		{"only checkpoint", "", "", &checkpoint, nil, "success", "final_click_submitted"},
		{"legacy array", `[]`, "", &checkpoint, nil, "success", "final_click_submitted"},
		{"keep published time", `{"verification":{"stage":"waiting_for_adapter"}}`, "unknown", &checkpoint, &now, "success", "final_click_submitted"},
		{"no checkpoint", `{"submit_state":"final_submit_started"}`, "", nil, nil, "failed", "submit_not_completed"},
		{"null extra", `null`, "platform_down", nil, nil, "failed", "submit_not_completed"},
		{"human rejection", `{"manual_review":{"outcome":"failed"}}`, "manual_review_failed", &checkpoint, nil, "failed", "manual_review_failed"},
		{"revoked", `{"verification":{"reason":"verification_revoked","stage":"manual_required"}}`, "submit_result_unknown", &checkpoint, nil, "failed", "verification_revoked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := publish.Record{ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusUnknown,
				Extra: json.RawMessage(tc.extra), ErrorCode: tc.code, FinalSubmitStartedAt: tc.checkpoint, PublishedAt: tc.published}
			updates, err := legacyOnlineUnknownUpdates(record, now)
			if err != nil {
				t.Fatal(err)
			}
			var extra recordExtra
			if err := json.Unmarshal(updates["extra"].([]byte), &extra); err != nil {
				t.Fatal(err)
			}
			if updates["status"] != tc.status || updates["current_step"] != extra.CurrentStep || len(extra.StepHistory) != 1 ||
				extra.Verification == nil || extra.Verification.NextCheckAt != nil || extra.Verification.Reason != tc.reason {
				t.Fatalf("unexpected terminal updates: %+v, %+v", updates, extra.Verification)
			}
			if tc.status == publish.StatusSuccess {
				if updates["error_code"] != "" || updates["error_message"] != "" || extra.CurrentStep != "发布成功" ||
					extra.SubmissionReceipt != "final_click_submitted" || extra.Verification.Stage != "confirmed" {
					t.Fatalf("incomplete success: %+v", extra)
				}
				if stamp, set := updates["published_at"]; set != (tc.published == nil) || (set && stamp != checkpoint) {
					t.Fatalf("published_at update = %v", stamp)
				}
				return
			}
			if extra.Verification.Stage != "failed" || extra.SubmissionReceipt != "" || updates["published_at"] != nil ||
				extra.RetrySafety != retrySafetyOutcomeUnknown || extra.CurrentStep != "发布失败" {
				t.Fatalf("incorrect failure: %+v", extra)
			}
			if code, set := updates["error_code"]; tc.code == "" && code != "submit_not_completed" || tc.code != "" && set {
				t.Fatalf("error code update = %v", code)
			}
		})
	}
}

func TestLegacyOnlineUnknownKeepsAuditMetadataAndStopsPolling(t *testing.T) {
	now := time.Now()
	raw := `{"audit_id":9007199254740993,"step_history":[` + strings.Repeat(`"旧步骤",`, maxStepHistory-1) +
		`"最后步骤"],"verification":{"stage":"auto_checking","next_check_at":"2026-12-18T00:00:00Z","attempts":4}}`
	for _, checkpoint := range []*time.Time{nil, &now} {
		updates, err := legacyOnlineUnknownUpdates(publish.Record{Extra: json.RawMessage(raw), FinalSubmitStartedAt: checkpoint}, now)
		if err != nil {
			t.Fatal(err)
		}
		encoded := updates["extra"].([]byte)
		var extra recordExtra
		if err := json.Unmarshal(encoded, &extra); err != nil {
			t.Fatal(err)
		}
		if len(extra.StepHistory) != maxStepHistory || extra.StepHistory[maxStepHistory-2] != "最后步骤" ||
			!strings.Contains(extra.StepHistory[maxStepHistory-1], extra.CurrentStep) || extra.Verification.Attempts != 4 ||
			!strings.Contains(string(encoded), `"audit_id":9007199254740993`) || !strings.Contains(string(encoded), `"next_check_at":null`) {
			t.Fatalf("unexpected legacy metadata: %s", encoded)
		}
	}
}

func TestReconcileLegacyOnlineUnknownRecordsScopedAtomicAndIdempotent(t *testing.T) {
	const scan = "SELECT `id` FROM `publish_records` WHERE .*execution_channel = .* AND status = .*id > .*ORDER BY id ASC LIMIT"
	const lock = "SELECT .* FROM `publish_records` WHERE .*id IN .*execution_channel = .* AND status = .* FOR UPDATE"
	const update = "UPDATE `publish_records` SET .* WHERE .*id = .* AND tenant_id = .*execution_channel = .* AND status = "
	checkpoint := time.Now().UTC()
	for _, rollback := range []bool{false, true} {
		svc, mock := onlineRolloutMockService(t)
		mock.ExpectQuery(scan).WithArgs("online", "unknown", 0, 100).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11).AddRow(12).AddRow(13))
		mock.ExpectBegin()
		mock.ExpectQuery(lock).WithArgs(11, 12, 13, "online", "unknown").
			WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "article_id", "final_submit_started_at", "extra"}).
				AddRow(11, 2, 31, nil, nil).AddRow(13, 3, 32, checkpoint, []byte(`{}`)))
		mock.ExpectExec(update).WithArgs("发布失败", "submit_not_completed", sqlmock.AnyArg(), sqlmock.AnyArg(), "failed", sqlmock.AnyArg(), 11, 2, "online", "unknown").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(update).WithArgs("发布成功", "", "", sqlmock.AnyArg(), checkpoint, "success", sqlmock.AnyArg(), 13, 3, "online", "unknown").
			WillReturnResult(sqlmock.NewResult(0, 1))
		articleUpdate := mock.ExpectExec("UPDATE `articles` SET .* WHERE .*id = .* AND tenant_id = .* AND status = ").
			WithArgs("published", sqlmock.AnyArg(), 32, 3, "approved")
		var wantErr error
		if rollback {
			wantErr = errors.New("article update failed")
			articleUpdate.WillReturnError(wantErr)
			mock.ExpectRollback()
		} else {
			articleUpdate.WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		}
		if err := svc.ReconcileLegacyOnlineUnknownRecords(context.Background()); !errors.Is(err, wantErr) {
			t.Fatalf("reconcile: %v, want %v", err, wantErr)
		}
		if !rollback {
			mock.ExpectQuery(scan).WithArgs("online", "unknown", 0, 100).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			if err := svc.ReconcileLegacyOnlineUnknownRecords(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
