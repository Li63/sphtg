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

func TestDesktopAutoObservationRequiresBothClocksToReach24Hours(t *testing.T) {
	const instant = "2026-10-30T10:00:00Z"
	now, err := time.Parse(time.RFC3339, instant)
	if err != nil {
		t.Fatal(err)
	}
	mature := now.Add(-rolloutObservationPeriod)
	for _, tc := range []struct {
		name    string
		started time.Time
		receipt time.Time
		want    bool
	}{
		{"both clocks exactly 24h", mature, mature, true},
		{"observation one nanosecond short", mature.Add(time.Nanosecond), mature, false},
		{"receipt one nanosecond short", mature, mature.Add(time.Nanosecond), false},
		{"observation missing", time.Time{}, mature, false},
		{"receipt time missing", mature, time.Time{}, false},
		{"both older than 24h", mature.Add(-time.Hour), mature.Add(-time.Second), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := desktopAutoObservationMature(tc.started, tc.receipt, now); got != tc.want {
				t.Fatalf("mature=%v, want %v", got, tc.want)
			}
		})
	}
}

func TestNewDesktopAutoPlatformsRemainManualWithoutApproval(t *testing.T) {
	for _, code := range []string{"zhihu", "eastmoney"} {
		t.Run(code, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			// Old clients cannot acquire an auto mode even if a future event exists.
			approved, err := desktopAutoAdmissionTx(svc.db, code, "0.2.26")
			if err != nil || approved {
				t.Fatalf("old client auto admission=%v err=%v", approved, err)
			}
			mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
				WithArgs(code, 1).
				WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}))
			approved, err = desktopAutoAdmissionTx(svc.db, code, minDesktopAutoRevision)
			if err != nil || approved {
				t.Fatalf("no approval event auto admission=%v err=%v", approved, err)
			}
			mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
				WithArgs(code, 1).
				WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}))
			state, err := svc.DesktopAutoApproval(code)
			if err != nil || state.Status != DesktopAutoRevoked || state.PlatformCode != code {
				t.Fatalf("no approval event state=%+v err=%v", state, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestClickedBatchAutoRequiresNewClientAndRespectsExplicitRevocation(t *testing.T) {
	if _, err := (&Service{}).ClaimDesktopPublishBatchTask(context.Background(), 3, "device", "0.2.93", true); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("old client requested clicked batch auto: %v", err)
	}
	svc, mock := onlineRolloutMockService(t)
	if allowed, err := desktopBatchAutoAdmissionTx(svc.db, "zhihu", "0.2.93"); err != nil || allowed {
		t.Fatalf("old client batch auto=%v err=%v", allowed, err)
	}
	if allowed, err := desktopBatchAutoAdmissionTx(svc.db, "unknown", minDesktopBatchAutoRevision); err != nil || allowed {
		t.Fatalf("unsupported platform batch auto=%v err=%v", allowed, err)
	}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("zhihu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}))
	if allowed, err := desktopBatchAutoAdmissionTx(svc.db, "zhihu", minDesktopBatchAutoRevision); err != nil || !allowed {
		t.Fatalf("clicked batch without global approval=%v err=%v", allowed, err)
	}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("zhihu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}).
			AddRow("zhihu", DesktopAutoRevoked, 0))
	if allowed, err := desktopBatchAutoAdmissionTx(svc.db, "zhihu", minDesktopBatchAutoRevision); err != nil || !allowed {
		t.Fatalf("default unapproved row blocked clicked batch: %v err=%v", allowed, err)
	}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("zhihu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}).
			AddRow("zhihu", DesktopAutoRevoked, 23))
	if allowed, err := desktopBatchAutoAdmissionTx(svc.db, "zhihu", minDesktopBatchAutoRevision); err != nil || allowed {
		t.Fatalf("explicitly revoked platform batch auto=%v err=%v", allowed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClickedBatchAutoRevocationAfterClaimBlocksCheckpoint(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	rec := &publish.Record{ID: 41, TenantID: 3, PlatformCode: "sohu", ExecutorRevision: minDesktopBatchAutoRevision}
	lease := &DesktopPublishLease{FinalSubmitMode: DesktopFinalSubmitBatchAuto}
	if mode := desktopLeaseMode(lease); mode != DesktopFinalSubmitAuto {
		t.Fatalf("batch auto lease must be signed to client as auto_final: %s", mode)
	}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("sohu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}).
			AddRow("sohu", DesktopAutoRevoked, 24))
	if err := requireDesktopManualFinalCheckpointTx(svc.db, rec, lease, 5, "agent"); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("revoked clicked batch admitted at checkpoint: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestClickedBatchAutoCheckpointAcceptsAgentWithoutGlobalApproval(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	rec := &publish.Record{ID: 42, TenantID: 3, PlatformCode: "zhihu", ExecutorRevision: minDesktopBatchAutoRevision}
	lease := &DesktopPublishLease{FinalSubmitMode: DesktopFinalSubmitBatchAuto}
	if err := requireDesktopManualFinalCheckpointTx(svc.db, rec, lease, 5, "human"); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("human click admitted in automatic batch: %v", err)
	}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("zhihu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}))
	if err := requireDesktopManualFinalCheckpointTx(svc.db, rec, lease, 5, "agent"); err != nil {
		t.Fatalf("agent checkpoint blocked without a global approval: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEastmoneyPendingReviewWithoutPostIDOrURLCannotBecomeAutoCanary(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	now := time.Now().UTC()
	extra, err := json.Marshal(recordExtra{ManualReview: &manualRecordReview{PlatformReviewStatus: "pending_review"}})
	if err != nil {
		t.Fatal(err)
	}
	config, err := json.Marshal(map[string]rolloutPlatformConfig{"eastmoney": {
		Phase: rolloutPhaseCanary, CanaryAccountID: 298, CanaryRecordID: 6111}})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_acceptance_events`").
		WithArgs("eastmoney", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "minimum_executor_revision", "evidence_url", "evidence_sha256", "actor_user_id", "created_at"}).
			AddRow("eastmoney", DesktopAcceptanceAccepted, minDesktopAutoRevision,
				"https://reports.example.test/eastmoney.json", strings.Repeat("a", 64), 7, now.Add(-48*time.Hour)))
	mock.ExpectQuery("SELECT .* FROM `system_settings`").
		WithArgs(settingsCategory, keyDesktopRolloutGateConfig, 1).
		WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(string(config)))
	mock.ExpectQuery("SELECT .* FROM `publish_records`").
		WithArgs(int64(6111), "eastmoney", int64(298), publish.ExecutionDesktop, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "article_id", "platform_code", "execution_channel", "status", "final_submit_started_at", "published_at", "updated_at", "platform_post_id", "published_url", "extra"}).
			AddRow(6111, 3, 298, 3931, "eastmoney", publish.ExecutionDesktop, publish.StatusSuccess,
				now.Add(-26*time.Hour), now.Add(-25*time.Hour), now.Add(-25*time.Hour), "", "", extra))
	canaryID, err := desktopAutoCanaryReadyTx(svc.db, "eastmoney", now)
	if canaryID != 0 || err == nil || !strings.Contains(err.Error(), "收稿凭证") {
		t.Fatalf("pending-review success without ID/URL qualified for auto: id=%d err=%v", canaryID, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUnknownOrFailedCanaryCannotBecomeAutoReady(t *testing.T) {
	now := time.Now().UTC()
	for _, tc := range []struct {
		platform string
		status   string
		id       int64
		account  int64
		article  int64
		postID   string
		url      string
	}{
		{"toutiao", publish.StatusUnknown, 6150, 300, 3296, "1234567890123456789", "https://www.toutiao.com/article/1234567890123456789/"},
		{"zhihu", publish.StatusFailed, 6322, 458, 3214, "123456789", "https://zhuanlan.zhihu.com/p/123456789"},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			config, err := json.Marshal(map[string]rolloutPlatformConfig{tc.platform: {
				Phase: rolloutPhaseCanary, CanaryAccountID: tc.account, CanaryRecordID: tc.id}})
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery("SELECT .* FROM `desktop_platform_acceptance_events`").
				WithArgs(tc.platform, 1).
				WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "minimum_executor_revision", "evidence_url", "evidence_sha256", "actor_user_id", "created_at"}).
					AddRow(tc.platform, DesktopAcceptanceAccepted, minDesktopAutoRevision,
						"https://reports.example.test/acceptance.json", strings.Repeat("a", 64), 7, now.Add(-48*time.Hour)))
			mock.ExpectQuery("SELECT .* FROM `system_settings`").
				WithArgs(settingsCategory, keyDesktopRolloutGateConfig, 1).
				WillReturnRows(sqlmock.NewRows([]string{"setting_value"}).AddRow(string(config)))
			mock.ExpectQuery("SELECT .* FROM `publish_records`").
				WithArgs(tc.id, tc.platform, tc.account, publish.ExecutionDesktop, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "article_id", "platform_code", "execution_channel", "status", "final_submit_started_at", "published_at", "updated_at", "platform_post_id", "published_url"}).
					AddRow(tc.id, 3, tc.account, tc.article, tc.platform, publish.ExecutionDesktop, tc.status,
						now.Add(-26*time.Hour), now.Add(-25*time.Hour), now.Add(-25*time.Hour), tc.postID, tc.url))
			canaryID, err := desktopAutoCanaryReadyTx(svc.db, tc.platform, now)
			if canaryID != 0 || err == nil || !strings.Contains(err.Error(), "未成功") {
				t.Fatalf("%s canary qualified for auto: id=%d err=%v", tc.status, canaryID, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDesktopAutoAdmissionRejectsOtherPlatformApproval(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	createdAt := time.Now().UTC()
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("sohu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}).
			AddRow("sohu", DesktopAutoApproved, 19))
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_events`").
		WithArgs(19, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform_code", "status", "minimum_executor_revision", "evidence_url", "evidence_sha256", "canary_record_id", "actor_user_id", "created_at"}).
			AddRow(19, "baijiahao", DesktopAutoApproved, minDesktopAutoRevision,
				"https://reports.example.test/canary.json", strings.Repeat("a", 64), 5963, 7, createdAt))
	approved, err := desktopAutoAdmissionTx(svc.db, "sohu", minDesktopAutoRevision)
	if err != nil || approved {
		t.Fatalf("other platform event admitted to sohu: approved=%v err=%v", approved, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopAutoRevocationAfterClaimBlocksCheckpoint(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	rec := &publish.Record{ID: 41, TenantID: 3, PlatformCode: "sohu", ExecutorRevision: minDesktopAutoRevision}
	lease := &DesktopPublishLease{FinalSubmitMode: DesktopFinalSubmitAuto}
	mock.ExpectQuery("SELECT .* FROM `desktop_platform_auto_approval_states`").
		WithArgs("sohu", 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "status", "event_id"}).
			AddRow("sohu", DesktopAutoRevoked, 20))
	if err := requireDesktopManualFinalCheckpointTx(svc.db, rec, lease, 5, "agent"); !errors.Is(err, ErrDesktopUnsafeCheckpoint) {
		t.Fatalf("revoked auto lease admitted at checkpoint: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopAutoCheckpointRejectsCrossTenantAndPlatformAccount(t *testing.T) {
	for _, tc := range []struct {
		name          string
		tenantID      int64
		platformCode  string
		accountStatus string
		publicPool    bool
		wantErr       bool
	}{
		{"same tenant and platform", 3, "sohu", "healthy", false, false},
		{"other tenant", 4, "sohu", "healthy", false, true},
		{"other platform", 3, "baijiahao", "healthy", false, true},
		{"expired account", 3, "sohu", "expired", false, true},
		{"banned account", 3, "sohu", "banned", false, true},
		{"public pool same platform", 0, "sohu", "healthy", true, false},
		{"public pool other platform", 0, "baijiahao", "healthy", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			// The account must stay locked until the checkpoint transaction
			// commits, including when validation ultimately rejects it.
			mock.ExpectQuery("SELECT id, tenant_id, platform_code, status, is_public_pool FROM `platform_accounts`.*FOR UPDATE").
				WithArgs(286, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "status", "is_public_pool"}).
					AddRow(286, tc.tenantID, tc.platformCode, tc.accountStatus, tc.publicPool))
			err := requireDesktopCheckpointAccountTx(svc.db, &publish.Record{
				TenantID: 3, AccountID: 286, PlatformCode: "sohu"})
			if got := errors.Is(err, ErrDesktopUnsafeCheckpoint); got != tc.wantErr {
				t.Fatalf("unsafe=%v, want %v; err=%v", got, tc.wantErr, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
