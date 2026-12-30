package selfmedia

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestValidateDesktopCheckpointPayloadSubmitInitiator(t *testing.T) {
	lease := &DesktopPublishLease{
		RecordID:            41,
		AttemptID:           "attempt-41",
		TaskSnapshotDigest:  strings.Repeat("a", 64),
		CheckpointChallenge: strings.Repeat("b", 64),
	}
	token := desktopCheckpointToken(lease.CheckpointChallenge, lease.TaskSnapshotDigest, lease.RecordID, lease.AttemptID)
	for _, initiator := range []string{"", "human", "agent"} {
		name := initiator
		if name == "" {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			initiatorField := ""
			if initiator != "" {
				initiatorField = fmt.Sprintf(`,"submitInitiator":%q`, initiator)
			}
			raw := json.RawMessage(fmt.Sprintf(`{"articleId":9,"contentFingerprint":%q,"submittedTitle":"最终标题","taskChallenge":%q%s,"humanModified":true}`,
				strings.Repeat("c", 64), token, initiatorField))
			validated, err := validateDesktopCheckpointPayload(9, lease, raw)
			if err != nil {
				t.Fatalf("valid initiator rejected: %v", err)
			}
			if string(validated) != string(raw) {
				t.Fatalf("checkpoint payload was not preserved: got %s want %s", validated, raw)
			}
		})
	}

	invalid := json.RawMessage(fmt.Sprintf(`{"articleId":9,"contentFingerprint":%q,"submittedTitle":"最终标题","taskChallenge":%q,"submitInitiator":"operator"}`,
		strings.Repeat("c", 64), token))
	if _, err := validateDesktopCheckpointPayload(9, lease, invalid); err != ErrDesktopUnsafeCheckpoint {
		t.Fatalf("invalid initiator err=%v, want unsafe checkpoint", err)
	}
}

func TestDesktopManualFinalCheckpointRevisionBoundary(t *testing.T) {
	lease := &DesktopPublishLease{ID: "lease"}
	for _, revision := range []string{"", "0.2.17", "0.2.25"} {
		record := &publish.Record{ExecutorRevision: revision}
		for _, initiator := range []string{"", "agent"} {
			if err := requireDesktopManualFinalCheckpointTx(nil, record, lease, 2, initiator); err != nil {
				t.Fatalf("legacy revision %q initiator %q rejected: %v", revision, initiator, err)
			}
		}
	}
	for _, revision := range []string{"0.2.26", "0.3.0"} {
		record := &publish.Record{ExecutorRevision: revision}
		for _, initiator := range []string{"", "agent"} {
			if err := requireDesktopManualFinalCheckpointTx(nil, record, lease, 2, initiator); err != ErrDesktopUnsafeCheckpoint {
				t.Fatalf("revision %q initiator %q err=%v, want unsafe checkpoint", revision, initiator, err)
			}
		}
	}
}

func TestDesktopCheckpointRequiresCanonicalFinalEditorEvidence(t *testing.T) {
	lease := &DesktopPublishLease{
		RecordID:            41,
		AttemptID:           "attempt-41",
		TaskSnapshotDigest:  strings.Repeat("a", 64),
		CheckpointChallenge: strings.Repeat("b", 64),
	}
	token := desktopCheckpointToken(lease.CheckpointChallenge, lease.TaskSnapshotDigest, lease.RecordID, lease.AttemptID)
	missingTitle := json.RawMessage(fmt.Sprintf(`{"articleId":9,"contentFingerprint":%q,"taskChallenge":%q}`,
		strings.Repeat("c", 64), token))
	if _, err := validateDesktopCheckpointPayload(9, lease, missingTitle); err != ErrDesktopUnsafeCheckpoint {
		t.Fatalf("missing final title err=%v, want unsafe checkpoint", err)
	}
	uppercaseFingerprint := json.RawMessage(fmt.Sprintf(`{"articleId":9,"contentFingerprint":%q,"submittedTitle":"最终标题","taskChallenge":%q}`,
		strings.Repeat("C", 64), token))
	if _, err := validateDesktopCheckpointPayload(9, lease, uppercaseFingerprint); err != ErrDesktopUnsafeCheckpoint {
		t.Fatalf("non-canonical fingerprint err=%v, want unsafe checkpoint", err)
	}
	canonical := json.RawMessage(fmt.Sprintf(`{"articleId":9,"contentFingerprint":%q,"submittedTitle":" 最终   标题 ","taskChallenge":%q}`,
		strings.Repeat("c", 64), token))
	payload, _, err := parseDesktopCheckpointPayload(9, lease, canonical)
	if err != nil {
		t.Fatal(err)
	}
	if payload.SubmittedTitle != "最终 标题" || payload.ContentFingerprint != strings.Repeat("c", 64) {
		t.Fatalf("checkpoint evidence not canonicalized: %+v", payload)
	}
}

func TestSameJSONRequiresEquivalentPayload(t *testing.T) {
	if !sameJSON(json.RawMessage(`{"a":1,"b":"x"}`), json.RawMessage(`{ "b": "x", "a": 1 }`)) {
		t.Fatal("equivalent JSON should be accepted as an exact event replay")
	}
	if sameJSON(json.RawMessage(`{"a":1}`), json.RawMessage(`{"a":2}`)) {
		t.Fatal("changed JSON must not be accepted as an event replay")
	}
}

func TestExpiredDesktopRecordUpdatesAreAlwaysFailClosed(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name        string
		record      publish.Record
		lease       DesktopPublishLease
		wantCode    string
		wantMessage string
	}{
		{
			name: "disconnect before checkpoint",
			record: publish.Record{PlatformCode: "toutiao", Status: publish.StatusRunning,
				Extra: json.RawMessage(`{}`)},
			wantCode: "desktop_lease_expired", wantMessage: "旧客户端可能仍在运行",
		},
		{
			name: "cancel without acknowledgement",
			record: publish.Record{PlatformCode: "toutiao", Status: publish.StatusRunning,
				Extra: json.RawMessage(`{}`)},
			lease:    DesktopPublishLease{CancelRequested: true},
			wantCode: "desktop_cancel_unacknowledged", wantMessage: "不能证明发布已终止",
		},
		{
			name: "disconnect after checkpoint",
			record: func() publish.Record {
				started := now.Add(-time.Second)
				return publish.Record{PlatformCode: "toutiao", Status: publish.StatusRunning,
					FinalSubmitStartedAt: &started, Extra: json.RawMessage(`{}`)}
			}(),
			wantCode: "submit_result_unknown", wantMessage: "最终提交后",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			updates, err := expiredDesktopRecordUpdates(tc.record, tc.lease, now)
			if err != nil {
				t.Fatal(err)
			}
			if updates["status"] != publish.StatusUnknown || updates["control_mode"] != "paused" ||
				updates["error_code"] != tc.wantCode || !strings.Contains(updates["error_message"].(string), tc.wantMessage) {
				t.Fatalf("unsafe expiry transition: %+v", updates)
			}
			var ex recordExtra
			if err := json.Unmarshal(updates["extra"].([]byte), &ex); err != nil {
				t.Fatal(err)
			}
			if ex.RetrySafety != retrySafetyOutcomeUnknown || ex.FailurePhase != "result_verification" ||
				!strings.Contains(ex.FailureFingerprint, tc.wantCode) {
				t.Fatalf("unsafe expiry diagnostics: %+v", ex)
			}
		})
	}
}
