package selfmedia

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

func TestManualReceiptConfirmationRequiresExactScopedEvidence(t *testing.T) {
	valid := ManualReceiptConfirmation{
		TenantID: 1, RecordID: 2, ArticleID: 3, AccountID: 4,
		PlatformCode: "sohu", EvidenceSource: manualReceiptReviewList,
		ExactAccountArticleVerified: true, AdminUserID: 5,
	}
	if err := validateManualReceiptConfirmation(valid); err != nil {
		t.Fatalf("valid confirmation rejected: %v", err)
	}
	tests := map[string]func(*ManualReceiptConfirmation){
		"missing record":        func(v *ManualReceiptConfirmation) { v.RecordID = 0 },
		"missing account":       func(v *ManualReceiptConfirmation) { v.AccountID = 0 },
		"missing article":       func(v *ManualReceiptConfirmation) { v.ArticleID = 0 },
		"missing tenant":        func(v *ManualReceiptConfirmation) { v.TenantID = 0 },
		"missing actor":         func(v *ManualReceiptConfirmation) { v.AdminUserID = 0 },
		"no exact confirmation": func(v *ManualReceiptConfirmation) { v.ExactAccountArticleVerified = false },
		"unsupported source":    func(v *ManualReceiptConfirmation) { v.EvidenceSource = "screenshot" },
		"media square":          func(v *ManualReceiptConfirmation) { v.PlatformCode = "meiti" },
		"untrimmed platform":    func(v *ManualReceiptConfirmation) { v.PlatformCode = " sohu" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			input := valid
			mutate(&input)
			if err := validateManualReceiptConfirmation(input); !errors.Is(err, ErrUnknownVerificationRejected) {
				t.Fatalf("error = %v, want rejection", err)
			}
		})
	}
}

func TestManualReceiptRecordRejectsUnsubmittedOrDefiniteFailure(t *testing.T) {
	checkpoint := time.Now()
	input := ManualReceiptConfirmation{ArticleID: 3, AccountID: 4, PlatformCode: "sohu"}
	valid := publish.Record{
		ArticleID: 3, AccountID: 4, PlatformCode: "sohu",
		ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusUnknown,
		FinalSubmitStartedAt: &checkpoint,
	}
	if err := validateManualReceiptRecord(valid, input); err != nil {
		t.Fatalf("eligible unknown rejected: %v", err)
	}
	tests := map[string]func(*publish.Record){
		"no final submit":    func(v *publish.Record) { v.FinalSubmitStartedAt = nil },
		"content rejected":   func(v *publish.Record) { v.Status, v.ErrorCode = publish.StatusFailed, "content_rejected" },
		"different article":  func(v *publish.Record) { v.ArticleID++ },
		"different account":  func(v *publish.Record) { v.AccountID++ },
		"different platform": func(v *publish.Record) { v.PlatformCode = "csdn" },
		"desktop record":     func(v *publish.Record) { v.ExecutionChannel = publish.ExecutionDesktop },
		"existing post id":   func(v *publish.Record) { v.PlatformPostID = "post-id" },
		"existing post url":  func(v *publish.Record) { v.PublishedURL = "https://example.com/post" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			record := valid
			mutate(&record)
			if err := validateManualReceiptRecord(record, input); !errors.Is(err, ErrUnknownVerificationRejected) {
				t.Fatalf("error=%v, want rejection", err)
			}
		})
	}
}

func TestManualReceiptConfirmationSingleWinnerIntegration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	checkpoint := time.Now().Add(-time.Minute).Truncate(time.Second)
	extra, _ := json.Marshal(map[string]any{"kind": "selfmedia"})
	record := publish.Record{
		ID: seed, TenantID: seed + 1, ArticleID: seed + 2,
		AccountID: seed + 3, PlatformCode: "sohu", Mode: publish.ModeManual,
		ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusUnknown,
		ErrorCode: "submit_result_unknown", FinalSubmitStartedAt: &checkpoint,
		Extra: extra,
	}
	if err := db.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Table("admin_audit_logs").Where("target_type = ? AND target_id = ?", "publish_record", seed).Delete(map[string]any{})
		db.Delete(&publish.Record{}, seed)
	})
	svc := &Service{db: db, articles: article.NewService(db)}
	input := ManualReceiptConfirmation{
		TenantID: record.TenantID, RecordID: record.ID, ArticleID: record.ArticleID,
		AccountID: record.AccountID, PlatformCode: record.PlatformCode,
		EvidenceSource: manualReceiptReviewList, ExactAccountArticleVerified: true,
		AdminUserID: seed + 4,
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- svc.ConfirmUnknownReceiptManually(input)
		}()
	}
	wg.Wait()
	close(results)
	succeeded, rejected := 0, 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrUnknownVerificationRejected):
			rejected++
		default:
			t.Fatalf("unexpected confirmation error: %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("success=%d rejection=%d, want one each", succeeded, rejected)
	}
	var after publish.Record
	if err := db.First(&after, record.ID).Error; err != nil {
		t.Fatal(err)
	}
	if after.Status != publish.StatusSuccess || after.FinalSubmitStartedAt == nil ||
		after.PlatformPostID != "" || after.PublishedURL != "" || after.PublishedAt != nil {
		t.Fatalf("invalid corrected state: status=%q checkpoint=%v id=%q url=%q published_at=%v",
			after.Status, after.FinalSubmitStartedAt, after.PlatformPostID, after.PublishedURL, after.PublishedAt)
	}
	var auditCount int64
	if err := db.Table("admin_audit_logs").
		Where("action = ? AND target_type = ? AND target_id = ?", "confirm_selfmedia_submission", "publish_record", record.ID).
		Count(&auditCount).Error; err != nil {
		t.Fatal(err)
	}
	if auditCount != 1 {
		t.Fatalf("audit count=%d, want 1", auditCount)
	}
}
