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
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestTaojianghuScheduleSpec(t *testing.T) {
	spec, ok := Get(taojianghuCode)
	if !ok || !spec.ScheduleEnabled {
		t.Fatal("淘江湖应声明支持服务端定时")
	}
	if spec.MinPublishIntervalSeconds != 330 || spec.MaxScheduleDays != 7 {
		t.Fatalf("排期规格=%d秒/%d天", spec.MinPublishIntervalSeconds, spec.MaxScheduleDays)
	}
}

// TestTaojianghuScheduleMySQL 覆盖账号级排期、跨账号独立、每日上限顺延、并发领取和最终检查点。
//
//	GEO_TEST_MYSQL_DSN='root:test@tcp(127.0.0.1:3306)/geotest?parseTime=true&loc=Local' go test ./internal/domain/selfmedia -run TestTaojianghuScheduleMySQL -v
func TestTaojianghuScheduleMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN，跳过淘江湖排期集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range []any{&LoginSession{}, &desktoplogin.LoginSession{}, &publish.Record{}, &platformaccount.Account{}, &article.Article{}, &tenant.Organization{}, &systemsettings.Setting{}} {
		_ = db.Migrator().DropTable(model)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}, &LoginSession{}, &desktoplogin.LoginSession{}, &systemsettings.Setting{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE IF NOT EXISTS tenant_seq_counters (tenant_id BIGINT NOT NULL, entity VARCHAR(64) NOT NULL, seq BIGINT NOT NULL DEFAULT 0, PRIMARY KEY (tenant_id, entity))").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&tenant.Organization{ID: 1, Name: "taojianghu tenant", SelfmediaDedupMode: DedupModeAll}).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2, 3, 4, 5, 6, 7, 30, 31, 60, 61} {
		art := article.Article{ID: id, TenantID: 1, Title: "article", Status: article.StatusApproved}
		if err := db.Create(&art).Error; err != nil {
			t.Fatal(err)
		}
	}
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db, accounts: platformaccount.NewService(db, cipher)}
	armExactCanary := func(rec *publish.Record) recordExtra {
		t.Helper()
		digest, err := svc.currentPublishEvidenceDigestTx(db, *rec)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		config, _ := json.Marshal(map[string]rolloutPlatformConfig{taojianghuCode: {
			Phase: rolloutPhaseCanary, CanaryAccountID: rec.AccountID, CanaryRecordID: rec.ID,
		}})
		targets, _ := json.Marshal(map[string]safeProbeTarget{taojianghuCode: {
			TenantID: rec.TenantID, AccountID: rec.AccountID, ArticleID: rec.ArticleID,
			DeclareAI: rec.DeclareAIGenerated,
		}})
		states, _ := json.Marshal(map[string]safeProbeOutcome{taojianghuCode: {
			Status: "passed", TenantID: rec.TenantID, AccountID: rec.AccountID,
			ArticleID: rec.ArticleID, DeclareAI: rec.DeclareAIGenerated,
			SnapshotDigest: digest, CheckedAt: now,
		}})
		if err := db.Where("category = ? AND setting_key IN ?", settingsCategory,
			[]string{keyRolloutGateConfig, keyRolloutGateState, keySafeProbeTargets, keySafeProbeState, keyFailureCircuitState}).
			Delete(&systemsettings.Setting{}).Error; err != nil {
			t.Fatal(err)
		}
		rows := []systemsettings.Setting{
			{Category: settingsCategory, SettingKey: keyRolloutGateConfig, SettingValue: string(config)},
			{Category: settingsCategory, SettingKey: keyRolloutGateState, SettingValue: "{}"},
			{Category: settingsCategory, SettingKey: keySafeProbeTargets, SettingValue: string(targets)},
			{Category: settingsCategory, SettingKey: keySafeProbeState, SettingValue: string(states)},
			{Category: settingsCategory, SettingKey: keyFailureCircuitState, SettingValue: "{}"},
		}
		if err := db.Create(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return recordExtra{Kind: "selfmedia", SubmitState: submitStateFinalStarted,
			CurrentStep: "提交淘江湖最终发布", CheckpointSnapshotDigest: digest}
	}
	mkAccount := func(name string, limit int) *platformaccount.Account {
		acc := &platformaccount.Account{TenantID: 1, PlatformCode: taojianghuCode, AccountName: name, CookiesCipher: "", DailyPublishLimit: limit}
		if err := db.Create(acc).Error; err != nil {
			t.Fatal(err)
		}
		return acc
	}
	mkRecord := func(articleID int64, accountID int64) *publish.Record {
		extra, _ := json.Marshal(recordExtra{Kind: "selfmedia", CurrentStep: "排队中"})
		return &publish.Record{TenantID: 1, ArticleID: articleID, AccountID: accountID, PlatformCode: taojianghuCode,
			Mode: publish.ModeManual, Status: publish.StatusPending, ReviewStatus: publish.ReviewAutoApproved, Extra: extra}
	}

	requested := time.Now().Add(time.Hour).Truncate(time.Second)
	acc1 := mkAccount("账号一", 10)
	first := mkRecord(1, acc1.ID)
	second := mkRecord(2, acc1.ID)
	if err := svc.createPublishRecord(first, acc1, &requested); err != nil {
		t.Fatal(err)
	}
	if err := svc.createPublishRecord(second, acc1, &requested); err != nil {
		t.Fatal(err)
	}
	if second.ScheduledAt.Sub(*first.ScheduledAt) < 330*time.Second {
		t.Fatalf("同账号间隔不足: %s", second.ScheduledAt.Sub(*first.ScheduledAt))
	}

	acc2 := mkAccount("账号二", 10)
	otherAccount := mkRecord(3, acc2.ID)
	if err := svc.createPublishRecord(otherAccount, acc2, &requested); err != nil {
		t.Fatal(err)
	}
	if !otherAccount.ScheduledAt.Equal(*first.ScheduledAt) {
		t.Fatalf("不同账号不应互相顺延: first=%s other=%s", first.ScheduledAt, otherAccount.ScheduledAt)
	}
	tooFar := time.Now().AddDate(0, 0, 8)
	if err := svc.createPublishRecord(mkRecord(30, acc2.ID), acc2, &tooFar); err == nil {
		t.Fatal("超过 7 天的淘江湖排期应被拒绝")
	}
	nonTao := mkRecord(31, acc2.ID)
	nonTao.PlatformCode = "toutiao"
	if err := svc.createPublishRecord(nonTao, acc2, &requested); err != nil {
		t.Fatal(err)
	}
	if nonTao.ScheduledAt != nil {
		t.Fatal("非淘江湖平台不应应用 schedule_at")
	}

	limited := mkAccount("每日一篇", 1)
	dayOne := mkRecord(4, limited.ID)
	dayTwo := mkRecord(5, limited.ID)
	if err := svc.createPublishRecord(dayOne, limited, &requested); err != nil {
		t.Fatal(err)
	}
	if err := svc.createPublishRecord(dayTwo, limited, &requested); err != nil {
		t.Fatal(err)
	}
	if startOfBeijingDay(*dayOne.ScheduledAt).Equal(startOfBeijingDay(*dayTwo.ScheduledAt)) {
		t.Fatalf("每日上限应把第二篇顺延到次日: %s / %s", dayOne.ScheduledAt, dayTwo.ScheduledAt)
	}

	// 人工构造两条同时到期任务，验证账号行锁下只有一个能进入 running。
	claimAcc := mkAccount("并发领取", 10)
	due := time.Now().Add(-time.Second)
	r1, r2 := mkRecord(6, claimAcc.ID), mkRecord(7, claimAcc.ID)
	r1.ScheduledAt, r2.ScheduledAt = &due, &due
	if err := db.Create(r1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(r2).Error; err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); svc.claimTaojianghuRecord(*r1) }()
	go func() { defer wg.Done(); svc.claimTaojianghuRecord(*r2) }()
	wg.Wait()
	var running int64
	if err := db.Model(&publish.Record{}).Where("account_id = ? AND status = ?", claimAcc.ID, publish.StatusRunning).Count(&running).Error; err != nil {
		t.Fatal(err)
	}
	if running != 1 {
		t.Fatalf("同账号并发领取 running=%d want 1", running)
	}

	var runningRecord publish.Record
	if err := db.Where("account_id = ? AND status = ?", claimAcc.ID, publish.StatusRunning).First(&runningRecord).Error; err != nil {
		t.Fatal(err)
	}
	ungated := recordExtra{Kind: "selfmedia", SubmitState: submitStateFinalStarted,
		CurrentStep: "提交淘江湖最终发布", CheckpointSnapshotDigest: testSnapshotDigest}
	if err := svc.persistTaojianghuFinalCheckpoint(&runningRecord, ungated); !errors.Is(err, platform.ErrContentRejected) {
		t.Fatalf("未授权淘江湖检查点 error=%v, want content_rejected", err)
	}
	if err := db.First(&runningRecord, runningRecord.ID).Error; err != nil {
		t.Fatal(err)
	}
	if runningRecord.FinalSubmitStartedAt != nil {
		t.Fatal("未授权淘江湖任务不得写入最终提交检查点")
	}
	checkpoint := armExactCanary(&runningRecord)
	circuit, _ := json.Marshal(map[string]durablePlatformCircuit{taojianghuCode: {
		Fingerprint: "taojianghu:body:platform_down",
		TriggeredAt: time.Now().Add(-time.Minute), ResumeAt: time.Now().Add(time.Hour),
	}})
	if err := db.Model(&systemsettings.Setting{}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Update("setting_value", string(circuit)).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.writeExtraWithCheckpoint(runningRecord.ID, checkpoint); !errors.Is(err, errFinalSubmitCircuitOpen) {
		t.Fatalf("普通检查点应被新熔断拦截: %v", err)
	}
	if err := svc.persistTaojianghuFinalCheckpoint(&runningRecord, checkpoint); !errors.Is(err, errFinalSubmitCircuitOpen) {
		t.Fatalf("已领取任务在最终点击前应被新熔断拦截: %v", err)
	}
	if err := db.First(&runningRecord, runningRecord.ID).Error; err != nil {
		t.Fatal(err)
	}
	if runningRecord.FinalSubmitStartedAt != nil {
		t.Fatal("熔断任务不得写入最终提交检查点")
	}
	if err := db.Model(&systemsettings.Setting{}).
		Where("category = ? AND setting_key = ?", settingsCategory, keyFailureCircuitState).
		Update("setting_value", "{}").Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.persistTaojianghuFinalCheckpoint(&runningRecord, checkpoint); err != nil {
		t.Fatal(err)
	}
	var stored platformaccount.Account
	if err := db.First(&stored, claimAcc.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.LastSubmitStartedAt == nil {
		t.Fatal("最终提交检查点应同时写入账号冷却锚点")
	}
	publicAccount := &platformaccount.Account{
		TenantID: 0, IsPublicPool: 1, PlatformCode: taojianghuCode,
		AccountName: "公共池账号", CookiesCipher: "", DailyPublishLimit: 10,
	}
	if err := db.Create(publicAccount).Error; err != nil {
		t.Fatal(err)
	}
	publicRecord := mkRecord(60, publicAccount.ID)
	publicRecord.Status = publish.StatusRunning
	if err := db.Create(publicRecord).Error; err != nil {
		t.Fatal(err)
	}
	checkpoint = armExactCanary(publicRecord)
	if err := svc.persistTaojianghuFinalCheckpoint(publicRecord, checkpoint); err != nil {
		t.Fatalf("公共池账号检查点落库失败: %v", err)
	}
	var storedPublic platformaccount.Account
	if err := db.First(&storedPublic, publicAccount.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedPublic.TenantID != 0 || storedPublic.IsPublicPool != 1 || storedPublic.LastSubmitStartedAt == nil {
		t.Fatalf("公共池账号冷却锚点未使用实际 tenant 更新: %+v", storedPublic)
	}
	sharedLeaseAccount := &platformaccount.Account{
		TenantID: 0, IsPublicPool: 1, PlatformCode: taojianghuCode,
		AccountName: "跨企业公共账号", CookiesCipher: "", DailyPublishLimit: 10,
	}
	if err := db.Create(sharedLeaseAccount).Error; err != nil {
		t.Fatal(err)
	}
	sharedRecord := mkRecord(61, sharedLeaseAccount.ID)
	sharedRecord.ScheduledAt = &due
	if err := db.Create(sharedRecord).Error; err != nil {
		t.Fatal(err)
	}
	foreignExpiry := time.Now().Add(10 * time.Minute)
	foreignManual := &LoginSession{
		TenantID: 2, PlatformCode: taojianghuCode, TargetAccountID: sharedLeaseAccount.ID,
		Status: LoginStatusWaiting, Phase: LoginPhaseManualBrowse, ExpiresAt: &foreignExpiry, CreatedBy: 22,
	}
	if err := db.Create(foreignManual).Error; err != nil {
		t.Fatal(err)
	}
	if svc.claimTaojianghuRecord(*sharedRecord) {
		t.Fatal("其他企业的云端浏览器未阻止公共账号任务")
	}
	if err := db.Model(foreignManual).Update("status", LoginStatusSuccess).Error; err != nil {
		t.Fatal(err)
	}
	if !svc.claimTaojianghuRecord(*sharedRecord) {
		t.Fatal("云端浏览器终态后公共账号任务未释放")
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", runningRecord.ID).Update("status", publish.StatusSuccess).Error; err != nil {
		t.Fatal(err)
	}
	var next publish.Record
	if err := db.Where("account_id = ? AND status = ?", claimAcc.ID, publish.StatusPending).First(&next).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&publish.Record{}).Where("id = ?", next.ID).Update("status", publish.StatusRunning).Error; err != nil {
		t.Fatal(err)
	}
	next.Status = publish.StatusRunning
	checkpoint = armExactCanary(&next)
	if err := svc.persistTaojianghuFinalCheckpoint(&next, checkpoint); err == nil {
		t.Fatal("冷却期内第二条最终提交必须失败关闭")
	}
	if err := db.First(&next, next.ID).Error; err != nil {
		t.Fatal(err)
	}
	var nextExtra recordExtra
	_ = json.Unmarshal(next.Extra, &nextExtra)
	if nextExtra.SubmitState == submitStateFinalStarted {
		t.Fatal("被冷却拦截的记录不得写入最终提交闩锁")
	}
}
