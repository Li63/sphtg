package selfmedia

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// TestDispatch_PolicyAndDailyLimit 真 MySQL 集成测试:文章去重三模式 + 账号每日上限 + 删除策略。
//
// 与 dispatch_dedup_integration_test 同口径:env-gated(GEO_TEST_MYSQL_DSN),打真库跑真 Dispatch。
// 起库见 dispatch_dedup_integration_test 顶部注释;运行:
//
//	GEO_TEST_MYSQL_DSN='...' go test ./internal/domain/selfmedia/ -run TestDispatch_Policy -v
func TestDispatch_PolicyAndDailyLimit(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试 MySQL 失败: %v", err)
	}
	for _, m := range []any{&acceptancePublishAttempt{}, &DesktopAcceptanceEvent{}, &tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}} {
		_ = db.Migrator().DropTable(m)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}, &acceptancePublishAttempt{}, &DesktopAcceptanceEvent{}); err != nil {
		t.Fatalf("AutoMigrate 失败: %v", err)
	}
	if err := db.Exec("CREATE TABLE IF NOT EXISTS `tenant_seq_counters` (`tenant_id` bigint NOT NULL, `entity` varchar(64) NOT NULL, `seq` bigint NOT NULL DEFAULT 0, PRIMARY KEY (`tenant_id`, `entity`))").Error; err != nil {
		t.Fatalf("建 tenant_seq_counters 失败: %v", err)
	}

	org := &tenant.Organization{Name: "去重模式测试企业", SelfmediaEnabled: 1, CertStatus: tenant.CertStatusVerified}
	if err := db.Create(org).Error; err != nil {
		t.Fatalf("建企业失败: %v", err)
	}
	mkArticle := func(title string) int64 {
		if len([]rune(title)) < 5 {
			title += "发布测试"
		}
		body := strings.Repeat("这是用于验证发布策略与每日上限的正文。", 8)
		a := &article.Article{TenantID: org.ID, Title: title, Status: "approved", Content: body, ContentMD: body}
		if err := db.Create(a).Error; err != nil {
			t.Fatalf("建文章失败: %v", err)
		}
		return a.ID
	}
	mkAccount := func(platformCode, name string) int64 {
		acc := &platformaccount.Account{TenantID: org.ID, PlatformCode: platformCode, AccountName: name, CookiesCipher: "x", Status: "healthy"}
		if err := db.Create(acc).Error; err != nil {
			t.Fatalf("建账号失败: %v", err)
		}
		return acc.ID
	}
	art1 := mkArticle("文章一")
	art2 := mkArticle("文章二")
	tt1 := mkAccount("toutiao", "头条号1")
	tt2 := mkAccount("toutiao", "头条号2")
	bjh := mkAccount("baijiahao", "百家号1")

	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("建 cipher 失败: %v", err)
	}
	svc := NewService(db, nil,
		platformaccount.NewService(db, cipher),
		article.NewService(db),
		tenant.NewService(db),
		nil, nil, "", "", zap.NewNop())
	if _, err := svc.SetDesktopAcceptance("toutiao", DesktopAcceptanceAccepted, "0.2.17",
		"https://reports.example.test/desktop/toutiao/0.2.17/report.json", strings.Repeat("a", 64),
		"isolated dispatch test", 7); err != nil {
		t.Fatalf("approve isolated desktop platform: %v", err)
	}

	clearRecords := func() {
		if err := db.Exec("DELETE FROM publish_records").Error; err != nil {
			t.Fatalf("清记录失败: %v", err)
		}
	}
	setMode := func(m string) {
		if err := db.Model(&tenant.Organization{}).Where("id = ?", org.ID).Update("selfmedia_dedup_mode", m).Error; err != nil {
			t.Fatalf("设去重模式失败: %v", err)
		}
	}
	setLimit := func(accID int64, n int) {
		if err := db.Model(&platformaccount.Account{}).Where("id = ?", accID).Update("daily_publish_limit", n).Error; err != nil {
			t.Fatalf("设每日上限失败: %v", err)
		}
	}
	// 隔离去重测试用:把所有账号每日上限设 0(不限),不让默认 10 干扰(本测试本就 <10)。
	for _, id := range []int64{tt1, tt2, bjh} {
		setLimit(id, 0)
	}
	in := func(art int64, accs ...int64) DispatchInput {
		return DispatchInput{TenantID: org.ID, ArticleID: art, AccountIDs: accs, SkipContentCheck: true}
	}
	t.Run("线上默认与桌面显式派发", func(t *testing.T) {
		clearRecords()
		res, err := svc.Dispatch(in(art1, tt1))
		if err != nil || len(res.Created) != 1 || res.Created[0].ExecutionChannel != publish.ExecutionOnline {
			t.Fatalf("旧配置应派发线上任务: result=%+v err=%v", res, err)
		}
		clearRecords()
		desktop := in(art1, tt1)
		desktop.ExecutionChannel = publish.ExecutionDesktop
		res, err = svc.Dispatch(desktop)
		if err != nil || len(res.Created) != 1 || res.Created[0].ExecutionChannel != publish.ExecutionDesktop {
			t.Fatalf("桌面配置应派发桌面任务: result=%+v err=%v", res, err)
		}
		clearRecords()
		unsupported := mkAccount("zhihu", "仅线上平台")
		desktop.AccountIDs = []int64{unsupported}
		res, err = svc.Dispatch(desktop)
		if err != nil || len(res.Created) != 0 || len(res.Skipped) != 1 ||
			!strings.Contains(strings.Join(res.Skipped[0].Reasons, " "), "桌面发布安全验收") {
			t.Fatalf("不支持桌面的平台须明确跳过: result=%+v err=%v", res, err)
		}
		if err := db.Model(&tenant.Organization{}).Where("id = ?", org.ID).Update("cert_status", "unverified").Error; err != nil {
			t.Fatal(err)
		}
		_, err = svc.Dispatch(in(art1, tt1))
		if !errors.Is(err, tenant.ErrCertUnverified) {
			t.Fatalf("未认证企业必须拦截派发: %v", err)
		}
		if err := db.Model(&tenant.Organization{}).Where("id = ?", org.ID).Update("cert_status", tenant.CertStatusVerified).Error; err != nil {
			t.Fatal(err)
		}
	})

	// ── 全部去重:一篇全网只发一个平台/账号 ──
	t.Run("全部去重", func(t *testing.T) {
		clearRecords()
		setMode(DedupModeAll)
		res, err := svc.Dispatch(in(art1, tt1, bjh))
		if err != nil {
			t.Fatalf("Dispatch 出错: %v", err)
		}
		if len(res.Created) != 1 || len(res.Skipped) != 1 {
			t.Fatalf("全部去重:期望 created=1 skipped=1,实际 created=%d skipped=%d details=%+v", len(res.Created), len(res.Skipped), res.Skipped)
		}
		// 再发到第三个账号也应被挡。
		res2, _ := svc.Dispatch(in(art1, tt2))
		if len(res2.Created) != 0 {
			t.Errorf("全部去重:已有活跃记录后仍新建 %d 条", len(res2.Created))
		}
	})

	// ── 多平台轮转分发:all 模式下多篇文章 × 同序账号,应铺满所选各平台(根治「全压第一个平台」)──
	t.Run("多平台轮转分发", func(t *testing.T) {
		clearRecords()
		setMode(DedupModeAll)
		// 6 篇文章,每篇都以固定顺序 [头条, 百家号] 派发;修复前 6 篇全落头条(列表首位),
		// 修复后按 article_id 轮转,两个平台都应拿到文章。
		platformHits := map[string]int{}
		for i := range 6 {
			art := mkArticle(fmt.Sprintf("轮转文章%d", i))
			res, err := svc.Dispatch(in(art, tt1, bjh))
			if err != nil {
				t.Fatalf("Dispatch 出错: %v", err)
			}
			if len(res.Created) != 1 {
				t.Fatalf("all 模式每篇应只建 1 条,实际 %d", len(res.Created))
			}
			platformHits[res.Created[0].PlatformCode]++
		}
		if platformHits["toutiao"] == 0 || platformHits["baijiahao"] == 0 {
			t.Errorf("6 篇 × [头条,百家号] 应两平台都铺到,实际分布=%v(根因未根治会全压一个平台)", platformHits)
		}
	})

	// ── 单平台去重:同平台只一次,跨平台都可发 ──
	t.Run("单平台去重", func(t *testing.T) {
		clearRecords()
		setMode(DedupModePerPlatform)
		res, err := svc.Dispatch(in(art1, tt1, tt2, bjh))
		if err != nil {
			t.Fatalf("Dispatch 出错: %v", err)
		}
		if len(res.Created) != 2 || len(res.Skipped) != 1 {
			t.Fatalf("单平台去重:期望 created=2(头条1+百家号) skipped=1(头条2),实际 created=%d skipped=%d", len(res.Created), len(res.Skipped))
		}
	})

	// ── 不去重:全部平台/账号都发 ──
	t.Run("不去重", func(t *testing.T) {
		clearRecords()
		setMode(DedupModeNone)
		res, err := svc.Dispatch(in(art1, tt1, tt2, bjh))
		if err != nil {
			t.Fatalf("Dispatch 出错: %v", err)
		}
		if len(res.Created) != 3 || len(res.Skipped) != 0 {
			t.Fatalf("不去重:期望 created=3 skipped=0,实际 created=%d skipped=%d", len(res.Created), len(res.Skipped))
		}
	})

	// ── 每日上限:达上限跳过,提高后恢复 ──
	t.Run("每日上限", func(t *testing.T) {
		clearRecords()
		setMode(DedupModeNone) // 隔离去重,只测上限
		setLimit(tt1, 1)
		defer setLimit(tt1, 0)

		r1, _ := svc.Dispatch(in(art1, tt1))
		if len(r1.Created) != 1 {
			t.Fatalf("上限=1 第一篇应建,实际 created=%d", len(r1.Created))
		}
		r2, _ := svc.Dispatch(in(art2, tt1))
		if len(r2.Created) != 0 || len(r2.Skipped) != 1 {
			t.Fatalf("上限=1 第二篇应被挡,实际 created=%d skipped=%d", len(r2.Created), len(r2.Skipped))
		}
		setLimit(tt1, 5)
		r3, _ := svc.Dispatch(in(art2, tt1))
		if len(r3.Created) != 1 {
			t.Fatalf("上限提高后第二篇应建,实际 created=%d", len(r3.Created))
		}
	})

	// ── 删除策略:pending 可删、running 可中断删、success 受保护 ──
	t.Run("删除策略", func(t *testing.T) {
		clearRecords()
		setMode(DedupModeNone)

		// pending 可删
		r, _ := svc.Dispatch(in(art1, tt1))
		recID := r.Created[0].ID
		if err := svc.DeleteRecord(org.ID, recID); err != nil {
			t.Fatalf("删 pending 失败: %v", err)
		}
		var n int64
		db.Model(&publish.Record{}).Where("id = ?", recID).Count(&n)
		if n != 0 {
			t.Errorf("删 pending 后仍存在 %d 条", n)
		}
		// 二次删 → not found
		if err := svc.DeleteRecord(org.ID, recID); err != ErrNotFound {
			t.Errorf("重复删应 ErrNotFound,实际 %v", err)
		}

		// running 可中断删(无在途 worker,interrupt 为 no-op)
		r2, _ := svc.Dispatch(in(art2, tt1))
		runID := r2.Created[0].ID
		db.Model(&publish.Record{}).Where("id = ?", runID).Update("status", publish.StatusRunning)
		if err := svc.DeleteRecord(org.ID, runID); err != nil {
			t.Fatalf("中断删 running 失败: %v", err)
		}
		db.Model(&publish.Record{}).Where("id = ?", runID).Count(&n)
		if n != 0 {
			t.Errorf("删 running 后仍存在 %d 条", n)
		}

		// success 受保护:不可删
		r3, _ := svc.Dispatch(in(art1, tt2))
		okID := r3.Created[0].ID
		db.Model(&publish.Record{}).Where("id = ?", okID).Update("status", publish.StatusSuccess)
		if err := svc.DeleteRecord(org.ID, okID); err != ErrNotFound {
			t.Errorf("删 success 应被拒(ErrNotFound),实际 %v", err)
		}
		db.Model(&publish.Record{}).Where("id = ?", okID).Count(&n)
		if n != 1 {
			t.Errorf("success 记录应保留,实际剩 %d 条", n)
		}

		// 历史 failed 若已有 unknown、最终提交检查点或平台回执，也必须按
		// 不可变发布凭证保护；只有明确发生在提交前的失败可重试/删除。
		clearRecords()
		ordinaryUnknown := &publish.Record{
			TenantID: org.ID, ArticleID: art1, AccountID: tt1, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "unknown",
			ReviewStatus: publish.ReviewAutoApproved, Extra: []byte(`{}`),
		}
		checkpointExtra, _ := json.Marshal(recordExtra{SubmitState: submitStateFinalStarted})
		ordinaryCheckpoint := &publish.Record{
			TenantID: org.ID, ArticleID: art2, AccountID: tt1, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "platform_down",
			ReviewStatus: publish.ReviewAutoApproved, Extra: checkpointExtra,
		}
		publishedAt := time.Now()
		ordinaryReceipt := &publish.Record{
			TenantID: org.ID, ArticleID: art2, AccountID: tt2, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "unknown",
			PlatformPostID: "post-123", PublishedURL: "https://example.com/post-123", PublishedAt: &publishedAt,
			ReviewStatus: publish.ReviewAutoApproved, Extra: []byte(`{}`),
		}
		retryCandidate := &publish.Record{
			TenantID: org.ID, ArticleID: art2, AccountID: tt2, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "unknown", ErrorMessage: "结果未知",
			PlatformPostID: "post-retry", PublishedURL: "https://example.com/post-retry", PublishedAt: &publishedAt,
			ReviewStatus: publish.ReviewAutoApproved, Extra: checkpointExtra,
		}
		safeRetry := &publish.Record{
			TenantID: org.ID, ArticleID: art2, AccountID: tt2, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "platform_down", ErrorMessage: "提交前平台临时不可用",
			ReviewStatus: publish.ReviewAutoApproved, Extra: []byte(`{"retry_safety":"safe_before_submit"}`),
		}
		desktopLegacyUnknown := &publish.Record{
			TenantID: org.ID, ArticleID: art1, AccountID: tt2, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ExecutionChannel: publish.ExecutionDesktop,
			ErrorCode: "unknown", ErrorMessage: "桌面发布执行失败（RuntimeError）", AttemptID: "attempt-old",
			DeviceID: "device-old", EventSequence: 3, ReviewStatus: publish.ReviewAutoApproved, Extra: []byte(`{}`),
		}
		safeFailed := &publish.Record{
			TenantID: org.ID, ArticleID: art1, AccountID: tt2, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "content_rejected",
			ReviewStatus: publish.ReviewAutoApproved, Extra: []byte(`{}`),
		}
		acceptanceExtra, _ := json.Marshal(recordExtra{Acceptance: true, SubmitState: submitStateFinalStarted})
		acceptanceFailed := &publish.Record{
			TenantID: org.ID, ArticleID: art1, AccountID: tt1, PlatformCode: "toutiao",
			Mode: publish.ModeManual, Status: publish.StatusFailed, ErrorCode: "unknown",
			ReviewStatus: publish.ReviewAutoApproved, Extra: acceptanceExtra,
		}
		for _, rec := range []*publish.Record{ordinaryUnknown, ordinaryCheckpoint, ordinaryReceipt, retryCandidate, safeRetry, desktopLegacyUnknown, safeFailed, acceptanceFailed} {
			if err := db.Create(rec).Error; err != nil {
				t.Fatalf("创建失败记录: %v", err)
			}
		}
		if err := db.Create(&acceptancePublishAttempt{
			TenantID: org.ID, PlatformCode: "toutiao", AccountID: tt1, ArticleID: art1,
			RecordID: acceptanceFailed.ID, Status: publish.StatusFailed,
		}).Error; err != nil {
			t.Fatalf("创建验收凭证: %v", err)
		}
		if err := svc.DeleteRecord(org.ID, ordinaryUnknown.ID); err != ErrNotFound {
			t.Fatalf("历史 unknown 记录必须禁止单删: %v", err)
		}
		if err := svc.DeleteRecord(org.ID, ordinaryCheckpoint.ID); err != ErrNotFound {
			t.Fatalf("历史最终提交检查点记录必须禁止单删: %v", err)
		}
		if err := svc.DeleteRecord(org.ID, ordinaryReceipt.ID); err != ErrNotFound {
			t.Fatalf("带平台回执的失败记录必须禁止单删: %v", err)
		}
		if err := svc.RetryRecord(org.ID, retryCandidate.ID); err != ErrFinalSubmitProtected {
			t.Fatalf("带未知结果、回执和提交检查点的失败记录必须禁止重试: %v", err)
		}
		if err := svc.RetryRecord(org.ID, safeRetry.ID); err != nil {
			t.Fatalf("明确在最终提交前 platform_down 的记录应允许重试: %v", err)
		}
		if err := svc.RetryRecord(org.ID, safeFailed.ID); err != ErrRetryNotSafe {
			t.Fatalf("content_rejected 不得直接重试: %v", err)
		}
		if err := svc.RetryRecord(org.ID, desktopLegacyUnknown.ID); err != ErrFinalSubmitProtected {
			t.Fatalf("历史桌面 unknown 必须保守禁止重试: %v", err)
		}
		var retried publish.Record
		if err := db.First(&retried, safeRetry.ID).Error; err != nil {
			t.Fatalf("读取重试记录: %v", err)
		}
		var retriedExtra recordExtra
		_ = json.Unmarshal(retried.Extra, &retriedExtra)
		if retried.Status != publish.StatusPending || retried.ErrorCode != "" || retried.ErrorMessage != "" ||
			retried.PlatformPostID != "" || retried.PublishedURL != "" || retried.PublishedAt != nil || retriedExtra.SubmitState != "" {
			t.Fatalf("重试未完整清空上次结果: record=%+v extra=%+v", retried, retriedExtra)
		}
		if err := svc.DeleteRecord(org.ID, safeRetry.ID); err != nil {
			t.Fatalf("删除重试后的 pending 记录: %v", err)
		}
		if err := svc.DeleteRecord(org.ID, desktopLegacyUnknown.ID); err != ErrNotFound {
			t.Fatalf("历史桌面 unknown 必须禁止删除: %v", err)
		}
		if err := svc.DeleteRecord(org.ID, acceptanceFailed.ID); err != ErrAcceptanceLocked {
			t.Fatalf("验收记录仍应禁止单删,实际 %v", err)
		}
		if err := svc.RetryRecord(org.ID, acceptanceFailed.ID); err != ErrAcceptanceLocked {
			t.Fatalf("验收记录仍应禁止普通重试,实际 %v", err)
		}
		deletedFailures, err := svc.DeleteAllFailed(org.ID, "toutiao")
		if err != nil {
			t.Fatalf("DeleteAllFailed 失败: %v", err)
		}
		if deletedFailures != 1 {
			t.Fatalf("一键删除只能删除明确提交前失败记录,实际删除 %d", deletedFailures)
		}
		for _, protectedID := range []int64{ordinaryUnknown.ID, ordinaryCheckpoint.ID, ordinaryReceipt.ID, retryCandidate.ID, acceptanceFailed.ID} {
			db.Model(&publish.Record{}).Where("id = ?", protectedID).Count(&n)
			if n != 1 {
				t.Fatalf("最终提交证据记录 %d 必须保留,实际剩 %d 条", protectedID, n)
			}
		}

		// CancelPending:批量停排队中
		clearRecords()
		_, _ = svc.Dispatch(in(art1, tt1))
		_, _ = svc.Dispatch(in(art2, tt1))
		deleted, err := svc.CancelPending(org.ID, "")
		if err != nil {
			t.Fatalf("CancelPending 失败: %v", err)
		}
		if deleted != 2 {
			t.Errorf("CancelPending 期望删 2,实际 %d", deleted)
		}
	})
}
