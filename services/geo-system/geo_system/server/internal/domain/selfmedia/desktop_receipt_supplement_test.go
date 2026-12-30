package selfmedia

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

func TestDesktopReceiptSupplementRequiresOriginalIDLessSuccessAndExactReceipt(t *testing.T) {
	now := time.Now().UTC()
	checkpoint := now.Add(-48 * time.Hour)
	rec := publish.Record{ID: 6111, TenantID: 3, AccountID: 298, ArticleID: 3931,
		PlatformCode: "eastmoney", ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		FinalSubmitStartedAt: &checkpoint}
	ex := recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{ID: 31, Outcome: "success",
		PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true}}
	in := DesktopReceiptSupplementInput{TenantID: 3, RecordID: 6111, AccountID: 298, ArticleID: 3931,
		PlatformCode: "eastmoney", PlatformPostID: "20261029123456789",
		PublishedURL:         "https://caifuhao.eastmoney.com/news/20261029123456789",
		PlatformReviewStatus: "pending_review", PlatformObservedAt: now,
		EvidenceSource: manualReceiptReviewList, ExactAccountArticleVerified: true, ActorUserID: 7}
	if !validDesktopReceiptSupplement(rec, ex, in, now) {
		t.Fatal("a current exact Eastmoney list receipt should be eligible for append-only supplement")
	}
	for _, tc := range []struct {
		name   string
		change func(*publish.Record, *recordExtra, *DesktopReceiptSupplementInput)
	}{
		{"unknown outcome", func(r *publish.Record, _ *recordExtra, _ *DesktopReceiptSupplementInput) {
			r.Status = publish.StatusUnknown
		}},
		{"failed outcome", func(r *publish.Record, _ *recordExtra, _ *DesktopReceiptSupplementInput) {
			r.Status = publish.StatusFailed
		}},
		{"online channel", func(r *publish.Record, _ *recordExtra, _ *DesktopReceiptSupplementInput) {
			r.ExecutionChannel = publish.ExecutionOnline
		}},
		{"missing checkpoint", func(r *publish.Record, _ *recordExtra, _ *DesktopReceiptSupplementInput) {
			r.FinalSubmitStartedAt = nil
		}},
		{"different tenant", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) { v.TenantID = 4 }},
		{"different account", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) { v.AccountID = 299 }},
		{"different article", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) { v.ArticleID = 3932 }},
		{"different platform", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) { v.PlatformCode = "zhihu" }},
		{"unverified account article", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.ExactAccountArticleVerified = false
		}},
		{"missing admin", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) { v.ActorUserID = 0 }},
		{"already supplemented", func(_ *publish.Record, x *recordExtra, _ *DesktopReceiptSupplementInput) {
			x.ReceiptSupplement = &desktopReceiptSupplement{EventID: 2}
		}},
		{"original review not success", func(_ *publish.Record, x *recordExtra, _ *DesktopReceiptSupplementInput) {
			x.ManualReview.Outcome = "failed"
		}},
		{"original review not pending", func(_ *publish.Record, x *recordExtra, _ *DesktopReceiptSupplementInput) {
			x.ManualReview.PlatformReviewStatus = "published"
		}},
		{"receipt already present", func(r *publish.Record, _ *recordExtra, _ *DesktopReceiptSupplementInput) { r.PlatformPostID = "other" }},
		{"wrong URL host", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.PublishedURL = "https://example.com/news/20261029123456789"
		}},
		{"mismatched URL ID", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.PlatformPostID = "20261029123456788"
		}},
		{"URL tracking query", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.PublishedURL += "?from=list"
		}},
		{"stale observation", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.PlatformObservedAt = now.Add(-11 * time.Minute)
		}},
		{"future observation", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.PlatformObservedAt = now.Add(2 * time.Minute)
		}},
		{"unsupported evidence source", func(_ *publish.Record, _ *recordExtra, v *DesktopReceiptSupplementInput) {
			v.EvidenceSource = "user_says_success"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changedRec, changedExtra, changedInput := rec, ex, in
			originalReview := *ex.ManualReview
			changedExtra.ManualReview = &originalReview
			tc.change(&changedRec, &changedExtra, &changedInput)
			if validDesktopReceiptSupplement(changedRec, changedExtra, changedInput, now) {
				t.Fatal("unverified receipt qualified for supplement")
			}
		})
	}
}

func TestDesktopReceiptSupplementMatchesManualReceiptStatusAndCanonicalURL(t *testing.T) {
	now := time.Now().UTC()
	checkpoint := now.Add(-time.Hour)
	rec := publish.Record{ID: 6290, TenantID: 3, AccountID: 287, ArticleID: 5567,
		PlatformCode: "baijiahao", ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		FinalSubmitStartedAt: &checkpoint}
	ex := recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{ID: 31, Outcome: "success",
		PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true}}
	in := DesktopReceiptSupplementInput{TenantID: rec.TenantID, RecordID: rec.ID,
		AccountID: rec.AccountID, ArticleID: rec.ArticleID, PlatformCode: rec.PlatformCode,
		PlatformPostID:       "1880725322464123451",
		PublishedURL:         "https://baijiahao.baidu.com/s?id=1880725322464123451",
		PlatformReviewStatus: "published", PlatformObservedAt: now,
		EvidenceSource: manualReceiptContentList, ExactAccountArticleVerified: true, ActorUserID: 7}
	if !validDesktopReceiptSupplement(rec, ex, in, now) {
		t.Fatal("Baijiahao canonical ?id= receipt and observed publication must be accepted")
	}
	svc, mock := onlineRolloutMockService(t)
	rec.Extra, _ = json.Marshal(ex)
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").WithArgs(rec.ID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "article_id", "platform_code",
			"execution_channel", "status", "final_submit_started_at", "extra"}).
			AddRow(rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode,
				rec.ExecutionChannel, rec.Status, checkpoint, rec.Extra))
	mock.ExpectCommit()
	candidate, err := svc.DesktopReceiptSupplementCandidate(rec.ID)
	if err != nil || candidate.PlatformCode != rec.PlatformCode || candidate.ExpectedToken != ManualReviewToken(rec) {
		t.Fatalf("Baijiahao candidate=%+v err=%v", candidate, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*publish.Record, *DesktopReceiptSupplementInput)
	}{
		{"tracking query", func(_ *publish.Record, v *DesktopReceiptSupplementInput) { v.PublishedURL += "&from=list" }},
		{"duplicate id", func(_ *publish.Record, v *DesktopReceiptSupplementInput) { v.PublishedURL += "&id=1880725322464123451" }},
		{"fragment", func(_ *publish.Record, v *DesktopReceiptSupplementInput) { v.PublishedURL += "#top" }},
		{"other platform observed publication", func(r *publish.Record, v *DesktopReceiptSupplementInput) {
			r.PlatformCode, v.PlatformCode = "eastmoney", "eastmoney"
			v.PlatformPostID = "20261029123456789"
			v.PublishedURL = "https://caifuhao.eastmoney.com/news/20261029123456789"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changedRec, changedInput := rec, in
			tc.change(&changedRec, &changedInput)
			if validDesktopReceiptSupplement(changedRec, ex, changedInput, now) {
				t.Fatal("supplement accepted a noncanonical URL or unsupported observed-publication status")
			}
		})
	}
	in.PlatformReviewStatus = "pending_review"
	if !validDesktopReceiptSupplement(rec, ex, in, now) {
		t.Fatal("Baijiahao pending-review receipt should remain accepted")
	}
	in.PlatformReviewStatus = "review_rejected"
	if validDesktopReceiptSupplement(rec, ex, in, now) {
		t.Fatal("Baijiahao review rejection with a query URL must follow the existing manual receipt rejection rule")
	}
}

func TestSupplementDesktopReceiptAppendsAuditAndUpdatesOnlyReceipt(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	now := time.Now().UTC()
	checkpoint := now.Add(-48 * time.Hour)
	extra, err := json.Marshal(recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{
		ID: 17, Outcome: "success", PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true}})
	if err != nil {
		t.Fatal(err)
	}
	rec := publish.Record{ID: 6111, TenantID: 3, ArticleID: 3931, AccountID: 298, PlatformCode: "eastmoney",
		ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		FinalSubmitStartedAt: &checkpoint, Extra: extra}
	reviewSnapshot, err := json.Marshal(map[string]any{"manual_review_evidence": map[string]any{
		"account_id": 298, "article_id": 3931, "platform_post_id": "", "published_url": "",
		"platform_review_status": "pending_review", "exact_account_article_verified": true}})
	if err != nil {
		t.Fatal(err)
	}
	in := DesktopReceiptSupplementInput{TenantID: 3, RecordID: rec.ID, ArticleID: rec.ArticleID,
		AccountID: rec.AccountID, PlatformCode: rec.PlatformCode, ExpectedToken: ManualReviewToken(rec),
		PlatformPostID: "20261029123456789", PublishedURL: "https://caifuhao.eastmoney.com/news/20261029123456789",
		PlatformReviewStatus: "pending_review", PlatformObservedAt: now, EvidenceSource: manualReceiptReviewList,
		ExactAccountArticleVerified: true, ActorUserID: 7}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`.*FOR UPDATE").
		WithArgs(rec.ID, rec.TenantID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "article_id", "account_id", "platform_code",
			"execution_channel", "status", "final_submit_started_at", "platform_post_id", "published_url", "extra"}).
			AddRow(rec.ID, rec.TenantID, rec.ArticleID, rec.AccountID, rec.PlatformCode, rec.ExecutionChannel,
				rec.Status, checkpoint, "", "", extra))
	mock.ExpectQuery("SELECT `id` FROM `system_settings`.*FOR UPDATE").
		WithArgs(settingsCategory, keyDesktopRolloutGateState, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(12))
	mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
		WithArgs(int64(17), rec.TenantID, rec.ID, "success", true, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "record_id", "action", "actor_user_id", "had_final_submit_evidence", "record_snapshot"}).
			AddRow(17, rec.TenantID, rec.ID, "success", 8, true, reviewSnapshot))
	mock.ExpectQuery("SELECT `id` FROM `platform_accounts`").
		WithArgs(rec.AccountID, rec.TenantID, rec.PlatformCode, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(rec.AccountID))
	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `publish_records`").
		WithArgs(rec.ID, rec.PlatformCode, in.PlatformPostID, in.PublishedURL).
		WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(0))
	mock.ExpectQuery("SELECT count\\(\\*\\) FROM `publish_records`").
		WithArgs(rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode,
			publish.StatusRunning, publish.StatusSuccess, publish.StatusUnknown).
		WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(0))
	mock.ExpectExec("INSERT INTO `selfmedia_manual_record_events`").
		WillReturnResult(sqlmock.NewResult(31, 1))
	mock.ExpectExec("UPDATE `publish_records`").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	eventID, err := svc.SupplementDesktopReceipt(in)
	if err != nil || eventID != 31 {
		t.Fatalf("append receipt event=%d err=%v", eventID, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopSupplementReceiptAuditBindsOriginalRecordAndNewReceipt(t *testing.T) {
	now := time.Now().UTC()
	checkpoint := now.Add(-48 * time.Hour)
	ex := recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{ID: 17, Outcome: "success",
		PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true},
		ReceiptSupplement: &desktopReceiptSupplement{EventID: 31}}
	oldExtra := ex
	oldExtra.ReceiptSupplement = nil
	oldExtraJSON, err := json.Marshal(oldExtra)
	if err != nil {
		t.Fatal(err)
	}
	old := publish.Record{ID: 6111, TenantID: 3, AccountID: 298, ArticleID: 3931,
		PlatformCode: "eastmoney", ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		FinalSubmitStartedAt: &checkpoint, Extra: oldExtraJSON}
	current := old
	current.PlatformPostID = "20261029123456789"
	current.PublishedURL = "https://caifuhao.eastmoney.com/news/20261029123456789"
	for _, tc := range []struct {
		name       string
		mutate     func(*desktopReceiptSupplementEvidence)
		shouldPass bool
	}{
		{"matching append-only receipt", nil, true},
		{"wrong account in event", func(e *desktopReceiptSupplementEvidence) { e.AccountID = 299 }, false},
		{"wrong URL in event", func(e *desktopReceiptSupplementEvidence) { e.PublishedURL += "other" }, false},
		{"published without timestamp outside Baijiahao", func(e *desktopReceiptSupplementEvidence) { e.PlatformReviewStatus = "published" }, false},
		{"stale observation in event", func(e *desktopReceiptSupplementEvidence) { e.PlatformObservedAt = now.Add(-11 * time.Minute) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			evidence := desktopReceiptSupplementEvidence{AccountID: old.AccountID, ArticleID: old.ArticleID,
				PlatformCode: old.PlatformCode, PlatformPostID: current.PlatformPostID, PublishedURL: current.PublishedURL,
				PlatformReviewStatus: "pending_review", PlatformObservedAt: now,
				EvidenceSource: manualReceiptReviewList, ExactAccountArticleVerified: true}
			if tc.mutate != nil {
				tc.mutate(&evidence)
			}
			before, err := json.Marshal(old)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot map[string]json.RawMessage
			if err := json.Unmarshal(before, &snapshot); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(evidence)
			if err != nil {
				t.Fatal(err)
			}
			snapshot["receipt_supplement_evidence"] = encoded
			before, err = json.Marshal(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
				WithArgs(int64(31), old.TenantID, old.ID, desktopReceiptSupplementAction, int64(17), true, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "record_id", "action", "review_id", "actor_user_id", "had_final_submit_evidence", "record_snapshot", "created_at"}).
					AddRow(31, old.TenantID, old.ID, desktopReceiptSupplementAction, 17, 7, true, before, now))
			_, err = desktopSupplementReceiptAuditTx(svc.db, current, ex)
			if (err == nil) != tc.shouldPass {
				t.Fatalf("audit accepted=%v err=%v", err == nil, err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDesktopReceiptSupplementMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var databaseName string
	if err := db.Raw("SELECT DATABASE()").Scan(&databaseName).Error; err != nil ||
		!strings.Contains(strings.ToLower(databaseName), "test") {
		t.Fatalf("refuse receipt integration outside test database: database=%q err=%v", databaseName, err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	checkpoint := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	account := platformaccount.Account{ID: seed + 1, TenantID: seed + 2, PlatformCode: "eastmoney",
		AccountName: "receipt test", CookiesCipher: "test-only-placeholder", Status: platformaccount.StatusHealthy}
	if err := db.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(&platformaccount.Account{}, account.ID) })
	var setting systemsettings.Setting
	createdSetting := false
	if err := db.Where("category = ? AND setting_key = ?", settingsCategory, keyDesktopRolloutGateState).
		Take(&setting).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal(err)
		}
		setting = systemsettings.Setting{Category: settingsCategory, SettingKey: keyDesktopRolloutGateState, SettingValue: "{}"}
		if err := db.Create(&setting).Error; err != nil {
			t.Fatal(err)
		}
		createdSetting = true
	}
	if createdSetting {
		t.Cleanup(func() { db.Delete(&systemsettings.Setting{}, setting.ID) })
	}
	rec := publish.Record{ID: seed + 3, TenantID: account.TenantID, AccountID: account.ID,
		ArticleID: seed + 4, PlatformCode: "eastmoney", ExecutionChannel: publish.ExecutionDesktop,
		Status: publish.StatusSuccess, FinalSubmitStartedAt: &checkpoint}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", rec.ID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, rec.ID)
	})
	originalSnapshot, _ := json.Marshal(map[string]any{"manual_review_evidence": map[string]any{
		"account_id": rec.AccountID, "article_id": rec.ArticleID, "platform_post_id": "", "published_url": "",
		"platform_review_status": "pending_review", "exact_account_article_verified": true}})
	original := ManualRecordEvent{TenantID: rec.TenantID, RecordID: rec.ID, Action: "success",
		ActorUserID: 7, HadFinalSubmitEvidence: true, RecordSnapshot: originalSnapshot}
	if err := db.Create(&original).Error; err != nil {
		t.Fatal(err)
	}
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{ID: original.ID,
		Outcome: "success", PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true}})
	if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).UpdateColumn("extra", extra).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id = ?", rec.ID).Take(&rec).Error; err != nil {
		t.Fatal(err)
	}
	input := DesktopReceiptSupplementInput{TenantID: rec.TenantID, RecordID: rec.ID,
		AccountID: rec.AccountID, ArticleID: rec.ArticleID, PlatformCode: rec.PlatformCode,
		ExpectedToken: ManualReviewToken(rec), PlatformPostID: "20261029123456789",
		PublishedURL:         "https://caifuhao.eastmoney.com/news/20261029123456789",
		PlatformReviewStatus: "pending_review", PlatformObservedAt: time.Now().UTC().Truncate(time.Second),
		EvidenceSource: manualReceiptReviewList, ExactAccountArticleVerified: true, ActorUserID: 9}
	svc := &Service{db: db}
	eventID, err := svc.SupplementDesktopReceipt(input)
	if err != nil || eventID <= original.ID {
		t.Fatalf("supplement event=%d err=%v", eventID, err)
	}
	if err := db.Where("id = ?", rec.ID).Take(&rec).Error; err != nil {
		t.Fatal(err)
	}
	var after recordExtra
	if err := json.Unmarshal(rec.Extra, &after); err != nil || after.ManualReview == nil ||
		after.ManualReview.ID != original.ID || after.ReceiptSupplement == nil ||
		after.ReceiptSupplement.EventID != eventID || rec.PublishedAt != nil ||
		rec.PlatformPostID != input.PlatformPostID || rec.PublishedURL != input.PublishedURL {
		t.Fatalf("original review or supplemented receipt changed unexpectedly: event=%d err=%v", eventID, err)
	}
	if _, err := desktopSupplementReceiptAuditTx(db, rec, after); err != nil {
		t.Fatalf("supplement audit invalid: %v", err)
	}
	if _, err := svc.SupplementDesktopReceipt(input); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("second supplement must be rejected, got %v", err)
	}
	var unchanged ManualRecordEvent
	if err := db.Where("id = ?", original.ID).Take(&unchanged).Error; err != nil ||
		string(unchanged.RecordSnapshot) != string(original.RecordSnapshot) {
		t.Fatalf("original success audit was modified: %v", err)
	}
}

func TestSupplementReceiptResetsAutoObservationToNewEvent(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	oldStart := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	newStart := time.Now().UTC().Truncate(time.Second)
	oldState, err := json.Marshal(map[string]rolloutPlatformState{"eastmoney": {
		Status: rolloutStateObserving, CanaryAccountID: 298, CanaryRecordID: 6111,
		ObservationStartedAt: oldStart, UpdatedAt: oldStart}})
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `system_settings`.*FOR UPDATE").
		WithArgs(settingsCategory, keyDesktopRolloutGateState, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "setting_value"}).AddRow(12, string(oldState)))
	mock.ExpectExec("UPDATE `system_settings`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT .* FROM `desktop_auto_canary_confirmation_events`").
		WithArgs("eastmoney", int64(6111), int64(31), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectExec("INSERT INTO `desktop_auto_canary_confirmation_events`").WillReturnResult(sqlmock.NewResult(41, 1))
	mock.ExpectCommit()
	rec := publish.Record{ID: 6111, AccountID: 298}
	if err := svc.db.Transaction(func(tx *gorm.DB) error {
		return confirmDesktopAutoCanaryObservationTx(tx, "eastmoney", 7, rec, newStart, 31)
	}); err != nil {
		t.Fatalf("reanchor observation: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if desktopAutoObservationMature(newStart, newStart, newStart.Add(23*time.Hour)) {
		t.Fatal("new supplement event cannot inherit the original ID-less observation period")
	}
}

func TestDesktopReceiptSupplementCandidateProvidesExactVersion(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	checkpoint := time.Now().UTC().Add(-time.Hour)
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{
		ID: 17, Outcome: "success", PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true}})
	rec := publish.Record{ID: 6111, TenantID: 3, AccountID: 298, ArticleID: 3931,
		PlatformCode: "eastmoney", ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		FinalSubmitStartedAt: &checkpoint, Extra: extra}
	mock.ExpectBegin()
	mock.ExpectQuery("SELECT .* FROM `publish_records`").WithArgs(rec.ID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "article_id", "platform_code",
			"execution_channel", "status", "final_submit_started_at", "extra"}).
			AddRow(rec.ID, rec.TenantID, rec.AccountID, rec.ArticleID, rec.PlatformCode,
				rec.ExecutionChannel, rec.Status, checkpoint, extra))
	mock.ExpectCommit()
	candidate, err := svc.DesktopReceiptSupplementCandidate(rec.ID)
	if err != nil || candidate.ExpectedToken != ManualReviewToken(rec) ||
		candidate.RecordID != rec.ID || candidate.TenantID != rec.TenantID ||
		candidate.AccountID != rec.AccountID || candidate.ArticleID != rec.ArticleID ||
		candidate.OriginalReviewEventID != 17 || candidate.Supplemented || candidate.Receipt != nil {
		t.Fatalf("candidate=%+v err=%v", candidate, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopReceiptSupplementCandidateReturnsAuditedSupplement(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	checkpoint := now.Add(-48 * time.Hour)
	oldExtra := recordExtra{Kind: "selfmedia", ManualReview: &manualRecordReview{
		ID: 17, Outcome: "success", PlatformReviewStatus: "pending_review", ExactAccountArticleVerified: true}}
	oldExtraJSON, _ := json.Marshal(oldExtra)
	old := publish.Record{ID: 6111, TenantID: 3, AccountID: 298, ArticleID: 3931,
		PlatformCode: "eastmoney", ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		FinalSubmitStartedAt: &checkpoint, Extra: oldExtraJSON}
	current := old
	current.PlatformPostID = "20261029123456789"
	current.PublishedURL = "https://caifuhao.eastmoney.com/news/20261029123456789"
	newExtra := oldExtra
	newExtra.ReceiptSupplement = &desktopReceiptSupplement{EventID: 31}
	current.Extra, _ = json.Marshal(newExtra)
	for _, tc := range []struct {
		name           string
		originalActor  int64
		receiptAccount int64
		wantOK         bool
	}{
		{"valid audited supplement", 7, old.AccountID, true},
		{"invalid original audit", 0, old.AccountID, false},
		{"receipt account mismatch", 7, old.AccountID + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, mock := onlineRolloutMockService(t)
			originalSnapshot, _ := json.Marshal(map[string]any{"manual_review_evidence": map[string]any{
				"account_id": old.AccountID, "article_id": old.ArticleID,
				"platform_post_id": "", "published_url": "", "platform_review_status": "pending_review",
				"exact_account_article_verified": true}})
			evidence := desktopReceiptSupplementEvidence{AccountID: tc.receiptAccount, ArticleID: old.ArticleID,
				PlatformCode: old.PlatformCode, PlatformPostID: current.PlatformPostID, PublishedURL: current.PublishedURL,
				PlatformReviewStatus: "pending_review", PlatformObservedAt: now,
				EvidenceSource: manualReceiptReviewList, ExactAccountArticleVerified: true}
			supplementSnapshot, _ := json.Marshal(old)
			var snapshot map[string]json.RawMessage
			if err := json.Unmarshal(supplementSnapshot, &snapshot); err != nil {
				t.Fatal(err)
			}
			snapshot["receipt_supplement_evidence"], _ = json.Marshal(evidence)
			supplementSnapshot, _ = json.Marshal(snapshot)
			mock.ExpectBegin()
			mock.ExpectQuery("SELECT .* FROM `publish_records`").WithArgs(current.ID, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "account_id", "article_id", "platform_code",
					"execution_channel", "status", "final_submit_started_at", "platform_post_id", "published_url", "extra"}).
					AddRow(current.ID, current.TenantID, current.AccountID, current.ArticleID, current.PlatformCode,
						current.ExecutionChannel, current.Status, checkpoint, current.PlatformPostID, current.PublishedURL, current.Extra))
			mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
				WithArgs(int64(17), old.TenantID, old.ID, "success", true, 1).
				WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "record_id", "action", "actor_user_id", "had_final_submit_evidence", "record_snapshot"}).
					AddRow(17, old.TenantID, old.ID, "success", tc.originalActor, true, originalSnapshot))
			if tc.originalActor > 0 {
				mock.ExpectQuery("SELECT .* FROM `selfmedia_manual_record_events`").
					WithArgs(int64(31), old.TenantID, old.ID, desktopReceiptSupplementAction, int64(17), true, 1).
					WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "record_id", "action", "review_id", "actor_user_id", "had_final_submit_evidence", "record_snapshot", "created_at"}).
						AddRow(31, old.TenantID, old.ID, desktopReceiptSupplementAction, 17, 9, true, supplementSnapshot, now))
			}
			if tc.wantOK {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			candidate, err := svc.DesktopReceiptSupplementCandidate(current.ID)
			if (err == nil) != tc.wantOK {
				t.Fatalf("candidate=%+v err=%v", candidate, err)
			}
			if tc.wantOK {
				if !candidate.Supplemented || candidate.ExpectedToken != "" || candidate.SupplementEventID != 31 ||
					candidate.OriginalReviewEventID != 17 || candidate.Receipt == nil ||
					candidate.Receipt.PlatformReviewStatus != "pending_review" || candidate.Receipt.PublishedURL != current.PublishedURL {
					t.Fatalf("incomplete audited supplement: %+v", candidate)
				}
				encoded, _ := json.Marshal(candidate)
				if strings.Contains(string(encoded), "expected_token") || strings.Contains(string(encoded), "record_snapshot") {
					t.Fatalf("supplement leaked token or audit snapshot: %s", encoded)
				}
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
