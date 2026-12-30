package selfmedia

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
)

func TestDesktopAutoApprovalMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run desktop auto approval integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	var databaseName string
	if err := db.Raw("SELECT DATABASE()").Scan(&databaseName).Error; err != nil ||
		!strings.Contains(strings.ToLower(databaseName), "test") {
		t.Fatalf("refuse destructive integration test outside a dedicated test database: database=%q err=%v", databaseName, err)
	}
	models := []any{&DesktopAutoApprovalState{}, &DesktopAutoApprovalEvent{}, &DesktopAutoCanaryConfirmationEvent{},
		&DesktopAcceptanceEvent{}, &DesktopPublishEvent{}, &ManualRecordEvent{}, &publish.Record{}, &systemsettings.Setting{}}
	for _, model := range models {
		if err := db.Migrator().DropTable(model); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(models...); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	reviewedAt := now.Add(-25 * time.Hour)
	checkpointAt := reviewedAt.Add(-time.Hour)
	postID := "1093705511_122646526"
	url := "https://www.sohu.com/a/" + postID
	config, _ := json.Marshal(map[string]rolloutPlatformConfig{"sohu": {
		Phase: rolloutPhaseCanary, CanaryAccountID: 286, CanaryRecordID: 5963}})
	state, _ := json.Marshal(map[string]rolloutPlatformState{"sohu": {
		Status: rolloutStateFailed, CanaryAccountID: 286, CanaryRecordID: 5963,
		UpdatedAt: reviewedAt.Add(-time.Hour), ErrorCode: "unknown"}})
	onlineConfig, _ := json.Marshal(map[string]rolloutPlatformConfig{"sohu": {
		Phase: rolloutPhaseManualOpen, ManualReview: true, ApprovedAt: reviewedAt.Add(-time.Hour)}})
	for key, value := range map[string]string{
		keyRolloutGateConfig: string(onlineConfig), keyRolloutGateState: "{}",
		keyDesktopRolloutGateConfig: string(config), keyDesktopRolloutGateState: string(state),
		keyFailureCircuitState: "{}",
	} {
		if err := db.Create(&systemsettings.Setting{Category: settingsCategory, SettingKey: key, SettingValue: value}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&DesktopAcceptanceEvent{PlatformCode: "sohu", Status: DesktopAcceptanceAccepted,
		MinimumExecutorRevision: "0.2.26", EvidenceURL: "https://reports.example.test/sohu-acceptance.json",
		EvidenceSHA256: strings.Repeat("a", 64), ActorUserID: 7, CreatedAt: reviewedAt.Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	rec := publish.Record{ID: 5963, TenantID: 3, AccountID: 286, ArticleID: 3054, PlatformCode: "sohu",
		ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		PlatformPostID: postID, PublishedURL: url, PublishedAt: &reviewedAt,
		FinalSubmitStartedAt: &checkpointAt, CreatedAt: checkpointAt, UpdatedAt: reviewedAt}
	if err := db.Create(&rec).Error; err != nil {
		t.Fatal(err)
	}
	receipt, _ := json.Marshal(map[string]any{"manual_review_evidence": map[string]any{
		"account_id": rec.AccountID, "article_id": rec.ArticleID,
		"platform_post_id": postID, "published_url": url, "exact_account_article_verified": true}})
	review := ManualRecordEvent{TenantID: 3, RecordID: rec.ID, Action: "success", ActorUserID: 7,
		HadFinalSubmitEvidence: true, RecordSnapshot: receipt, CreatedAt: reviewedAt}
	if err := db.Create(&review).Error; err != nil {
		t.Fatal(err)
	}
	extra, _ := json.Marshal(recordExtra{ManualReview: &manualRecordReview{ID: review.ID,
		Outcome: "success", ReviewedAt: reviewedAt, UserID: 7, PlatformPostID: postID,
		PublishedURL: url, ExactAccountArticleVerified: true}})
	if err := db.Model(&publish.Record{}).Where("id = ?", rec.ID).UpdateColumn("extra", extra).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db}
	if _, err := svc.SetDesktopAutoApproval("sohu", DesktopAutoApproved, "0.2.27",
		"https://reports.example.test/sohu-auto.json", strings.Repeat("b", 64), "observed", 8); err == nil {
		t.Fatal("failed rollout state must block approval")
	}
	startedAt, err := svc.ConfirmDesktopAutoCanary("sohu", 8)
	if err != nil || startedAt.Sub(reviewedAt) > time.Second || reviewedAt.Sub(startedAt) > time.Second {
		t.Fatalf("confirm audited receipt: start=%v err=%v", startedAt, err)
	}
	if _, err := svc.ConfirmDesktopAutoCanary("sohu", 8); err != nil {
		t.Fatalf("confirmation must be idempotent: %v", err)
	}
	var confirmations int64
	if err := db.Model(&DesktopAutoCanaryConfirmationEvent{}).Count(&confirmations).Error; err != nil || confirmations != 1 {
		t.Fatalf("confirmation audit count=%d err=%v", confirmations, err)
	}
	duplicate := publish.Record{TenantID: 3, AccountID: 286, ArticleID: 3054, PlatformCode: "sohu",
		ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusUnknown,
		FinalSubmitStartedAt: &checkpointAt}
	if err := db.Create(&duplicate).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAutoApproval("sohu", DesktopAutoApproved, "0.2.27",
		"https://reports.example.test/sohu-auto.json", strings.Repeat("b", 64), "observed", 8); err == nil {
		t.Fatal("duplicate same-account article must block automatic approval")
	}
	if err := db.Delete(&duplicate).Error; err != nil {
		t.Fatal(err)
	}
	reused := publish.Record{TenantID: 4, AccountID: 999, ArticleID: 999, PlatformCode: "sohu",
		ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		PlatformPostID: postID, PublishedURL: url}
	if err := db.Create(&reused).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAutoApproval("sohu", DesktopAutoApproved, "0.2.27",
		"https://reports.example.test/sohu-auto.json", strings.Repeat("b", 64), "observed", 8); err == nil {
		t.Fatal("reused platform receipt must block automatic approval")
	}
	if err := db.Delete(&reused).Error; err != nil {
		t.Fatal(err)
	}
	approval, err := svc.SetDesktopAutoApproval("sohu", DesktopAutoApproved, "0.2.27",
		"https://reports.example.test/sohu-auto.json", strings.Repeat("b", 64), "observed", 8)
	if err != nil || approval.Status != DesktopAutoApproved {
		t.Fatalf("approve after observation: %+v err=%v", approval, err)
	}
	for _, test := range []struct {
		revision string
		want     bool
	}{{"0.2.26", false}, {"0.2.27", true}} {
		var got bool
		if err := db.Transaction(func(tx *gorm.DB) error { got, err = desktopAutoAdmissionTx(tx, "sohu", test.revision); return err }); err != nil || got != test.want {
			t.Fatalf("revision %s admission=%v err=%v", test.revision, got, err)
		}
	}
	if _, err := svc.SetDesktopAutoApproval("sohu", DesktopAutoRevoked, "", "", "", "stop", 8); err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		approved, err := desktopAutoAdmissionTx(tx, "sohu", "0.2.27")
		if approved {
			t.Fatal("revocation must block checkpoint")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var unchangedOnline systemsettings.Setting
	if err := db.Where("category = ? AND setting_key = ?", settingsCategory, keyRolloutGateConfig).
		Take(&unchangedOnline).Error; err != nil || unchangedOnline.SettingValue != string(onlineConfig) {
		t.Fatalf("desktop observation or revocation modified online gate: value=%q err=%v", unchangedOnline.SettingValue, err)
	}

	// The Baijiahao content list confirms publication, but does not supply an
	// exact platform timestamp. Keep PublishedAt NULL and observe from the
	// server's append-only review event and the record update instead.
	baijiaPostID := "1880725322464123451"
	baijiaURL := "https://baijiahao.baidu.com/s?id=" + baijiaPostID
	baijiaObservedAt := reviewedAt.Add(-time.Minute)
	baijiaCheckpointAt := baijiaObservedAt.Add(-time.Minute)
	baijiaConfig, _ := json.Marshal(map[string]rolloutPlatformConfig{"baijiahao": {
		Phase: rolloutPhaseCanary, CanaryAccountID: 287, CanaryRecordID: 6290}})
	baijiaState, _ := json.Marshal(map[string]rolloutPlatformState{"baijiahao": {
		Status: rolloutStateFailed, CanaryAccountID: 287, CanaryRecordID: 6290,
		UpdatedAt: reviewedAt.Add(-time.Hour), ErrorCode: "unknown"}})
	for key, value := range map[string]string{keyDesktopRolloutGateConfig: string(baijiaConfig),
		keyDesktopRolloutGateState: string(baijiaState)} {
		if err := db.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, key).
			UpdateColumn("setting_value", value).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&DesktopAcceptanceEvent{PlatformCode: "baijiahao", Status: DesktopAcceptanceAccepted,
		MinimumExecutorRevision: "0.2.64", EvidenceURL: "https://reports.example.test/baijiahao.json",
		EvidenceSHA256: strings.Repeat("c", 64), ActorUserID: 7, CreatedAt: reviewedAt.Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	baijia := publish.Record{ID: 6290, TenantID: 3, AccountID: 287, ArticleID: 5567, PlatformCode: "baijiahao",
		ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		PlatformPostID: baijiaPostID, PublishedURL: baijiaURL,
		FinalSubmitStartedAt: &baijiaCheckpointAt, CreatedAt: baijiaCheckpointAt, UpdatedAt: reviewedAt}
	if err := db.Create(&baijia).Error; err != nil {
		t.Fatal(err)
	}
	baijiaReceipt, _ := json.Marshal(map[string]any{"manual_review_evidence": map[string]any{
		"account_id": baijia.AccountID, "article_id": baijia.ArticleID,
		"platform_post_id": baijiaPostID, "published_url": baijiaURL,
		"platform_review_status": "published", "platform_observed_at": baijiaObservedAt,
		"exact_account_article_verified": true}})
	baijiaReview := ManualRecordEvent{TenantID: 3, RecordID: baijia.ID, Action: "success", ActorUserID: 7,
		HadFinalSubmitEvidence: true, RecordSnapshot: baijiaReceipt, CreatedAt: reviewedAt}
	if err := db.Create(&baijiaReview).Error; err != nil {
		t.Fatal(err)
	}
	baijiaExtra, _ := json.Marshal(recordExtra{ManualReview: &manualRecordReview{ID: baijiaReview.ID,
		Outcome: "success", ReviewedAt: reviewedAt, UserID: 7, PlatformPostID: baijiaPostID,
		PublishedURL: baijiaURL, PlatformReviewStatus: "published", PlatformObservedAt: &baijiaObservedAt,
		ExactAccountArticleVerified: true}})
	if err := db.Model(&publish.Record{}).Where("id = ?", baijia.ID).UpdateColumn("extra", baijiaExtra).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAutoApproval("baijiahao", DesktopAutoApproved, "0.2.64",
		"https://reports.example.test/baijiahao-auto.json", strings.Repeat("d", 64), "observed", 8); err == nil {
		t.Fatal("failed observation state must block Baijiahao approval")
	}
	baijiaReview.RecordSnapshot = []byte(`{"manual_review_evidence":{"account_id":287,"article_id":5567,"platform_post_id":"1880725322464123451","published_url":"https://baijiahao.baidu.com/s?id=1880725322464123451","platform_review_status":"pending_review","exact_account_article_verified":true}}`)
	if err := db.Model(&ManualRecordEvent{}).Where("id = ?", baijiaReview.ID).
		UpdateColumn("record_snapshot", baijiaReview.RecordSnapshot).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ConfirmDesktopAutoCanary("baijiahao", 8); err == nil {
		t.Fatal("mismatched review snapshot must not start observation")
	}
	if err := db.Model(&ManualRecordEvent{}).Where("id = ?", baijiaReview.ID).
		UpdateColumn("record_snapshot", baijiaReceipt).Error; err != nil {
		t.Fatal(err)
	}
	// Manual reconciliation can already place the canary in observing state.
	// Confirmation must still append its own administrator audit event.
	var persistedReview ManualRecordEvent
	if err := db.Where("id = ?", baijiaReview.ID).Take(&persistedReview).Error; err != nil {
		t.Fatal(err)
	}
	observingState, _ := json.Marshal(map[string]rolloutPlatformState{"baijiahao": {
		Status: rolloutStateObserving, CanaryAccountID: 287, CanaryRecordID: baijia.ID,
		ObservationStartedAt: persistedReview.CreatedAt.UTC(), UpdatedAt: persistedReview.CreatedAt.UTC()}})
	if err := db.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?",
		settingsCategory, keyDesktopRolloutGateState).UpdateColumn("setting_value", string(observingState)).Error; err != nil {
		t.Fatal(err)
	}
	startedAt, err = svc.ConfirmDesktopAutoCanary("baijiahao", 8)
	if err != nil || startedAt.Sub(reviewedAt) > time.Second || reviewedAt.Sub(startedAt) > time.Second {
		t.Fatalf("confirm Baijiahao content-list receipt: start=%v err=%v", startedAt, err)
	}
	if _, err := svc.ConfirmDesktopAutoCanary("baijiahao", 8); err != nil {
		t.Fatalf("repeat Baijiahao confirmation: %v", err)
	}
	var baijiaConfirmations int64
	if err := db.Model(&DesktopAutoCanaryConfirmationEvent{}).Where("platform_code = ? AND canary_record_id = ?",
		"baijiahao", baijia.ID).Count(&baijiaConfirmations).Error; err != nil || baijiaConfirmations != 1 {
		t.Fatalf("Baijiahao confirmation audit count=%d err=%v", baijiaConfirmations, err)
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", baijia.ID).
		UpdateColumn("updated_at", now.Add(-23*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAutoApproval("baijiahao", DesktopAutoApproved, "0.2.64",
		"https://reports.example.test/baijiahao-auto.json", strings.Repeat("d", 64), "observed", 8); err == nil {
		t.Fatal("record receipt update under 24 hours old must block approval")
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", baijia.ID).
		UpdateColumn("updated_at", reviewedAt).Error; err != nil {
		t.Fatal(err)
	}
	approval, err = svc.SetDesktopAutoApproval("baijiahao", DesktopAutoApproved, "0.2.64",
		"https://reports.example.test/baijiahao-auto.json", strings.Repeat("d", 64), "observed", 8)
	if err != nil || approval.Status != DesktopAutoApproved || approval.CanaryRecordID != baijia.ID {
		t.Fatalf("audited Baijiahao publication should qualify after 24h: %+v err=%v", approval, err)
	}

	// A platform can accept a CSDN submission and subsequently reject it in
	// moderation. The exact article URL and audited content-list observation
	// prove receipt without inventing a public publish time.
	csdnID := "169946159"
	csdnURL := "https://blog.csdn.net/li778888/article/details/" + csdnID
	csdnObservedAt := reviewedAt.Add(-time.Minute)
	csdnCheckpointAt := csdnObservedAt.Add(-time.Minute)
	csdnConfig, _ := json.Marshal(map[string]rolloutPlatformConfig{"csdn": {
		Phase: rolloutPhaseCanary, CanaryAccountID: 291, CanaryRecordID: 6338}})
	csdnState, _ := json.Marshal(map[string]rolloutPlatformState{"csdn": {
		Status: rolloutStateFailed, CanaryAccountID: 291, CanaryRecordID: 6338,
		UpdatedAt: reviewedAt.Add(-time.Hour), ErrorCode: "unknown"}})
	for key, value := range map[string]string{keyDesktopRolloutGateConfig: string(csdnConfig),
		keyDesktopRolloutGateState: string(csdnState)} {
		if err := db.Model(&systemsettings.Setting{}).Where("category = ? AND setting_key = ?", settingsCategory, key).
			UpdateColumn("setting_value", value).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&DesktopAcceptanceEvent{PlatformCode: "csdn", Status: DesktopAcceptanceAccepted,
		MinimumExecutorRevision: "0.2.49", EvidenceURL: "https://reports.example.test/csdn.json",
		EvidenceSHA256: strings.Repeat("e", 64), ActorUserID: 7, CreatedAt: reviewedAt.Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	csdn := publish.Record{ID: 6338, TenantID: 3, AccountID: 291, ArticleID: 5913, PlatformCode: "csdn",
		ExecutionChannel: publish.ExecutionDesktop, Status: publish.StatusSuccess,
		PlatformPostID: csdnID, PublishedURL: csdnURL,
		FinalSubmitStartedAt: &csdnCheckpointAt, CreatedAt: csdnCheckpointAt, UpdatedAt: reviewedAt}
	if err := db.Create(&csdn).Error; err != nil {
		t.Fatal(err)
	}
	csdnReceipt, _ := json.Marshal(map[string]any{"manual_review_evidence": map[string]any{
		"account_id": csdn.AccountID, "article_id": csdn.ArticleID,
		"platform_post_id": csdnID, "published_url": csdnURL,
		"platform_review_status": "review_rejected", "platform_observed_at": csdnObservedAt,
		"exact_account_article_verified": true}})
	csdnReview := ManualRecordEvent{TenantID: 3, RecordID: csdn.ID, Action: "success", ActorUserID: 7,
		HadFinalSubmitEvidence: true, RecordSnapshot: csdnReceipt, CreatedAt: reviewedAt}
	if err := db.Create(&csdnReview).Error; err != nil {
		t.Fatal(err)
	}
	csdnExtra, _ := json.Marshal(recordExtra{ManualReview: &manualRecordReview{ID: csdnReview.ID,
		Outcome: "success", ReviewedAt: reviewedAt, UserID: 7, PlatformPostID: csdnID,
		PublishedURL: csdnURL, PlatformReviewStatus: "review_rejected", PlatformObservedAt: &csdnObservedAt,
		ExactAccountArticleVerified: true}})
	if err := db.Model(&publish.Record{}).Where("id = ?", csdn.ID).UpdateColumn("extra", csdnExtra).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAutoApproval("csdn", DesktopAutoApproved, "0.2.78",
		"https://reports.example.test/csdn-auto.json", strings.Repeat("f", 64), "observed", 8); err == nil {
		t.Fatal("unconfirmed CSDN observation must block approval")
	}
	if _, err := svc.ConfirmDesktopAutoCanary("csdn", 8); err != nil {
		t.Fatalf("confirm audited CSDN acceptance despite moderation rejection: %v", err)
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", csdn.ID).
		UpdateColumn("updated_at", now.Add(-23*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetDesktopAutoApproval("csdn", DesktopAutoApproved, "0.2.78",
		"https://reports.example.test/csdn-auto.json", strings.Repeat("f", 64), "observed", 8); err == nil {
		t.Fatal("CSDN receipt younger than 24 hours must block approval")
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", csdn.ID).
		UpdateColumn("updated_at", reviewedAt).Error; err != nil {
		t.Fatal(err)
	}
	approval, err = svc.SetDesktopAutoApproval("csdn", DesktopAutoApproved, "0.2.78",
		"https://reports.example.test/csdn-auto.json", strings.Repeat("f", 64), "observed", 8)
	if err != nil || approval.Status != DesktopAutoApproved || approval.CanaryRecordID != csdn.ID {
		t.Fatalf("audited CSDN acceptance should qualify after 24h: %+v err=%v", approval, err)
	}
}
