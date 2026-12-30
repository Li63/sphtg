package selfmedia

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestDesktopPreSubmitReviewInput(t *testing.T) {
	now := time.Now().UTC()
	input := DesktopPreSubmitReview{ExpectedToken: "record-version", EvidenceSHA256: strings.Repeat("a", 64),
		PlatformObservedAt: now, ExactAccountArticleVerified: true, DraftOnlyVerified: true,
		PublishedAndReviewListsChecked: true}
	if !validDesktopPreSubmitReview(input, now) {
		t.Fatal("complete evidence rejected")
	}
	for _, mutate := range []func(*DesktopPreSubmitReview){
		func(v *DesktopPreSubmitReview) { v.EvidenceSHA256 = "not-a-digest" },
		func(v *DesktopPreSubmitReview) { v.DraftOnlyVerified = false },
		func(v *DesktopPreSubmitReview) { v.PublishedAndReviewListsChecked = false },
		func(v *DesktopPreSubmitReview) { v.ExactAccountArticleVerified = false },
		func(v *DesktopPreSubmitReview) { v.PlatformObservedAt = now.Add(-31 * time.Minute) },
		func(v *DesktopPreSubmitReview) { v.PlatformObservedAt = now.Add(6 * time.Minute) },
	} {
		invalid := input
		mutate(&invalid)
		if validDesktopPreSubmitReview(invalid, now) {
			t.Fatal("incomplete or stale evidence accepted")
		}
	}
}

func TestDesktopFinalValidationFailureCannotBeDeleted(t *testing.T) {
	for _, code := range []string{"csdn", "zhihu", "toutiao"} {
		rec := publish.Record{ExecutionChannel: publish.ExecutionDesktop, PlatformCode: code,
			ErrorCode: "desktop_pre_submit_validation_failed"}
		if !desktopPreSubmitDeleteProtected(rec) {
			t.Fatalf("%s final validation failure must retain its original record", code)
		}
	}
	if desktopPreSubmitDeleteProtected(publish.Record{ExecutionChannel: publish.ExecutionDesktop,
		PlatformCode: "zhihu", ErrorCode: "platform_down"}) {
		t.Fatal("unrelated Zhihu pre-submit failure must retain the ordinary delete policy")
	}
}

func TestDesktopPreSubmitReviewIsDryRunOnlyIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN not set")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{},
		&publish.Record{}, &DesktopPublishLease{}, &DesktopPublishEvent{}, &DesktopDryRun{},
		&ManualRecordEvent{}, &acceptancePublishAttempt{}); err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	tenantID, articleID := seed+1, seed+3
	now := time.Now().UTC()
	if err := db.Create(&tenant.Organization{ID: tenantID, Name: "pre-submit recovery test",
		SelfmediaEnabled: 1, CertStatus: tenant.CertStatusVerified}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(&tenant.Organization{}, tenantID) })
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	accounts := platformaccount.NewService(db, cipher)
	account, err := accounts.Save(platformaccount.SaveInput{TenantID: tenantID, PlatformCode: "csdn",
		AccountName: "CSDN recovery test", CookieJSON: `[{"name":"UserToken","value":"fixture","domain":".csdn.net","path":"/","secure":true}]`,
		CookieDefaultDomain: "https://mp.csdn.net", CreatedBy: 9})
	if err != nil {
		t.Fatal(err)
	}
	accountID := account.ID
	t.Cleanup(func() { db.Delete(&platformaccount.Account{}, accountID) })
	if err := db.Table("articles").Create(map[string]any{"id": articleID, "tenant_id": tenantID,
		"title": "预提交恢复测试", "content": strings.Repeat("正文内容", 15),
		"content_md": strings.Repeat("正文内容", 15), "prompt_snapshot": "测试",
		"status": "approved"}).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Table("articles").Where("id = ?", articleID).Delete(map[string]any{}) })
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", RetrySafety: "outcome_unknown"})
	rec := publish.Record{ID: seed, TenantID: tenantID, AccountID: accountID, ArticleID: articleID,
		PlatformCode: "csdn", Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop,
		ErrorCode: "desktop_pre_submit_validation_failed", EventSequence: 2, Extra: extra}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Where("record_id = ?", rec.ID).Delete(&DesktopPublishEvent{})
		db.Where("record_id = ?", rec.ID).Delete(&ManualRecordEvent{})
		db.Delete(&publish.Record{}, rec.ID)
	})
	for i, kind := range []string{"manual_submit_requested", "publish_failed"} {
		if err := db.Create(&DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID,
			AttemptID: "test", LeaseID: "test", EventSequence: uint64(i + 1), EventType: kind,
			Payload:    json.RawMessage(`{"failureStage":"final_validation"}`),
			OccurredAt: now, CreatedAt: now}).Error; err != nil {
			t.Fatal(err)
		}
	}
	var loaded publish.Record
	if err := db.First(&loaded, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db, accounts: accounts, articles: article.NewService(db), tenants: tenant.NewService(db)}
	if err := svc.DeleteRecord(tenantID, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("single delete removed recovery candidate: %v", err)
	}
	if n, err := svc.BatchDeleteRecords(tenantID, []int64{rec.ID}); err != nil || n != 0 {
		t.Fatalf("batch delete removed recovery candidate: %d, %v", n, err)
	}
	// Other desktop platforms also retain a final-validation failure even
	// though audited same-record recovery is currently limited to CSDN.
	for offset, code := range []string{"zhihu", "toutiao"} {
		blocked := publish.Record{ID: seed + int64(30+offset), TenantID: tenantID,
			AccountID: accountID, ArticleID: articleID + int64(30+offset),
			PlatformCode: code, Status: publish.StatusFailed,
			ExecutionChannel: publish.ExecutionDesktop,
			ErrorCode:        "desktop_pre_submit_validation_failed", Extra: extra}
		if err := db.Create(&blocked).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Delete(&publish.Record{}, blocked.ID) })
		if err := svc.DeleteRecord(tenantID, blocked.ID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("%s single delete removed failed final check: %v", code, err)
		}
		if n, err := svc.BatchDeleteRecords(tenantID, []int64{blocked.ID}); err != nil || n != 0 {
			t.Fatalf("%s batch delete removed failed final check: %d, %v", code, n, err)
		}
		if n, err := svc.DeleteAllFailed(tenantID, code); err != nil || n != 0 {
			t.Fatalf("%s delete-all removed failed final check: %d, %v", code, n, err)
		}
	}
	ordinary := publish.Record{ID: seed + 20, TenantID: tenantID, AccountID: accountID, ArticleID: articleID + 20,
		PlatformCode: "csdn", Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop,
		ErrorCode: "platform_down", Extra: extra}
	if err := db.Create(&ordinary).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(&publish.Record{}, ordinary.ID) })
	if n, err := svc.DeleteAllFailed(tenantID, "csdn"); err != nil || n != 1 {
		t.Fatalf("delete-all failed should delete ordinary row only: %d, %v", n, err)
	}
	if err := db.First(&loaded, rec.ID).Error; err != nil {
		t.Fatalf("recovery candidate deleted by delete-all: %v", err)
	}
	if err := desktopDryRunRecordSafe(db, tenantID, accountID, articleID, "csdn", false, false); !errors.Is(err, ErrDesktopDryRunConflict) {
		t.Fatalf("pre-review dry-run = %v", err)
	}
	invalid := loaded
	invalid.Status = publish.StatusUnknown
	if err := desktopPreSubmitRecoverySafe(db, invalid); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("unknown accepted = %v", err)
	}
	invalid = loaded
	invalid.PlatformCode = "zhihu"
	if err := desktopPreSubmitRecoverySafe(db, invalid); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("other platform accepted = %v", err)
	}
	duplicate := publish.Record{ID: seed + 10, TenantID: tenantID, AccountID: accountID, ArticleID: articleID,
		PlatformCode: "csdn", Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop}
	if err := db.Create(&duplicate).Error; err != nil {
		t.Fatal(err)
	}
	if err := desktopPreSubmitRecoverySafe(db, loaded); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("duplicate same-account record accepted = %v", err)
	}
	if err := db.Delete(&duplicate).Error; err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"checkpoint_request", "platform_submit_request"} {
		e := DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: "test", LeaseID: "test",
			EventSequence: 3, EventType: kind, OccurredAt: now, CreatedAt: now}
		if err := db.Create(&e).Error; err != nil {
			t.Fatal(err)
		}
		if err := desktopPreSubmitRecoverySafe(db, loaded); !errors.Is(err, ErrManualReviewConflict) {
			t.Fatalf("%s history accepted = %v", kind, err)
		}
		if err := db.Delete(&e).Error; err != nil {
			t.Fatal(err)
		}
	}
	input := DesktopPreSubmitReview{ExpectedToken: ManualReviewToken(loaded),
		EvidenceSHA256: strings.Repeat("a", 64), PlatformObservedAt: now,
		ExactAccountArticleVerified: true, DraftOnlyVerified: true, PublishedAndReviewListsChecked: true}
	if _, err := svc.ReviewDesktopPreSubmit(tenantID+1, rec.ID, 9, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant review = %v", err)
	}
	reviewID, err := svc.ReviewDesktopPreSubmit(tenantID, rec.ID, 9, input)
	if err != nil || reviewID <= 0 {
		t.Fatalf("review = %d, %v", reviewID, err)
	}
	if err := svc.DeleteRecord(tenantID, rec.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("audited recovery row deleted: %v", err)
	}
	if err := db.First(&loaded, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if loaded.Status != publish.StatusFailed || loaded.FinalSubmitStartedAt != nil {
		t.Fatal("review must not requeue or start final submit")
	}
	input.ExpectedToken = ManualReviewToken(loaded)
	input.SingleRecordRetryAuthorized = true
	reviewedExtra := append(json.RawMessage(nil), loaded.Extra...)
	if err := svc.RetryRecord(tenantID, rec.ID); !errors.Is(err, ErrRetryNotSafe) {
		t.Fatalf("ordinary retry unexpectedly allowed = %v", err)
	}
	if err := desktopDryRunRecordSafe(db, tenantID, accountID, articleID, "csdn", false, false); err != nil {
		t.Fatalf("reviewed dry-run guard = %v", err)
	}
	prepared, err := svc.PrepareDesktopDryRun(context.Background(), DesktopDryRunPrepareInput{TenantID: tenantID,
		DeviceID: "recovery-test-device", ClientVersion: "0.2.77", AccountID: accountID, ArticleID: articleID})
	if err != nil {
		t.Fatalf("new same-record dry-run prepare = %v", err)
	}
	t.Cleanup(func() { db.Where("id = ?", prepared.RunID).Delete(&DesktopDryRun{}) })
	if _, err := svc.CompleteDesktopDryRun(context.Background(), tenantID, "recovery-test-device", prepared.RunID,
		DesktopDryRunCompleteInput{Status: desktopDryRunPassed, PlatformPostID: "dry-run", OpenedEditor: true}); err != nil {
		t.Fatalf("new same-record dry-run complete = %v", err)
	}
	state, err := svc.DesktopPreSubmitRecovery(tenantID, rec.ID)
	if err != nil || !state.DryRunPassed || !state.RetryReady || state.ReviewID != reviewID {
		t.Fatalf("recovery projection = %+v, %v", state, err)
	}
	unauthorized := input
	unauthorized.SingleRecordRetryAuthorized = false
	if err := svc.RetryDesktopPreSubmit(tenantID, rec.ID, 9, reviewID, unauthorized); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("retry without exact-record authorization = %v", err)
	}
	if err := db.Model(&DesktopDryRun{}).Where("id = ?", prepared.RunID).
		Update("completed_at", now.Add(-13*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	state, err = svc.DesktopPreSubmitRecovery(tenantID, rec.ID)
	if err != nil || state.RetryReady || state.DryRunPassed {
		t.Fatalf("expired dry-run still ready = %+v, %v", state, err)
	}
	if err := svc.RetryDesktopPreSubmit(tenantID, rec.ID, 9, reviewID, input); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("expired dry-run retry = %v", err)
	}
	if err := db.Model(&DesktopDryRun{}).Where("id = ?", prepared.RunID).
		Update("completed_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&DesktopDryRun{}).Where("id = ?", prepared.RunID).
		Update("snapshot_digest", strings.Repeat("b", 64)).Error; err != nil {
		t.Fatal(err)
	}
	state, err = svc.DesktopPreSubmitRecovery(tenantID, rec.ID)
	if err != nil || state.RetryReady || state.DryRunPassed {
		t.Fatalf("changed content digest still ready = %+v, %v", state, err)
	}
	if err := db.Model(&DesktopDryRun{}).Where("id = ?", prepared.RunID).
		Update("snapshot_digest", prepared.SnapshotDigest).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.RetryDesktopPreSubmit(tenantID+1, rec.ID, 9, reviewID, input); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cross-tenant retry = %v", err)
	}
	stale := input
	stale.PlatformObservedAt = now.Add(-time.Hour)
	if err := svc.RetryDesktopPreSubmit(tenantID, rec.ID, 9, reviewID, stale); !errors.Is(err, ErrManualReviewConflict) {
		t.Fatalf("stale platform recheck = %v", err)
	}
	if err := svc.RetryDesktopPreSubmit(tenantID, rec.ID, 9, reviewID, input); err != nil {
		t.Fatalf("explicit same-record retry = %v", err)
	}
	if err := db.First(&loaded, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if loaded.Status != publish.StatusPending || loaded.ManualAttemptNo != 1 || loaded.FinalSubmitStartedAt != nil {
		t.Fatalf("retry state = %+v", loaded)
	}
	var recordCount int64
	if err := db.Model(&publish.Record{}).Where("tenant_id = ? AND article_id = ? AND account_id = ?",
		tenantID, articleID, accountID).Count(&recordCount).Error; err != nil || recordCount != 1 {
		t.Fatalf("same-account record count = %d, %v", recordCount, err)
	}
	var audits []ManualRecordEvent
	if err := db.Where("record_id = ?", rec.ID).Order("id").Find(&audits).Error; err != nil ||
		len(audits) != 2 || audits[0].Action != "pre_submit_review" || audits[1].Action != "pre_submit_retry" ||
		audits[0].HadFinalSubmitEvidence || audits[1].HadFinalSubmitEvidence {
		t.Fatalf("audit sequence = %+v, %v", audits, err)
	}
	// A later attempt with a checkpoint cannot reopen the dry-run path.
	if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).Updates(map[string]any{
		"status": publish.StatusFailed, "error_code": "desktop_pre_submit_validation_failed", "extra": reviewedExtra}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: "test",
		LeaseID: "test", EventSequence: 3, EventType: "final_submit_checkpoint",
		OccurredAt: now, CreatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&DesktopPublishEvent{RecordID: rec.ID, TenantID: tenantID, AttemptID: "test",
		LeaseID: "test", EventSequence: 4, EventType: "publish_failed",
		Payload:    json.RawMessage(`{"failureStage":"final_validation"}`),
		OccurredAt: now, CreatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	if err := desktopDryRunRecordSafe(db, tenantID, accountID, articleID, "csdn", false, false); !errors.Is(err, ErrDesktopDryRunConflict) {
		t.Fatalf("historical checkpoint did not close dry-run = %v", err)
	}
}
