package pricing

import (
	"os"
	"sync"
	"testing"

	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/yuanxujie/geo-system/internal/domain/credit"
	"github.com/yuanxujie/geo-system/internal/domain/wallet"
)

// TestRefundLocalByRefConcurrent 真实 MySQL 并发验证:同一 ref 几十个 goroutine 同时退款,
// 只能成功返还一次(Critical 修复的回归钉子:旧实现事务外判"是否已退",并发重复返还)。
//
// 需要真实 MySQL(FOR UPDATE 行锁语义;sqlite 单写锁验证不了并发路径):
//
//	GEO_TEST_MYSQL_DSN="root:root@tcp(127.0.0.1:3307)/geo_test?charset=utf8mb4&parseTime=True&loc=Local" \
//	  go test ./internal/domain/pricing/ -run TestRefundLocalByRefConcurrent -v
//
// 未设 DSN 时跳过(CI/本机无库不阻塞全量测试)。测试库须可自由建删表,勿指向生产库。
func TestRefundLocalByRefConcurrent(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("GEO_TEST_MYSQL_DSN 未设置,跳过真实 MySQL 并发退款测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	// 干净起步:只动本测试用到的表。
	for _, tbl := range []string{"revenue_shares", "credit_balances", "credit_transactions", "wallet_balances", "wallet_transactions"} {
		db.Exec("DROP TABLE IF EXISTS " + tbl)
	}
	if err := db.AutoMigrate(&RevenueShare{}, &credit.Balance{}, &credit.Transaction{}, &wallet.Balance{}, &wallet.Transaction{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	// (ref_type, ref_id) 索引:生产库由迁移建;FOR UPDATE 锁范围依赖它。
	db.Exec("CREATE INDEX idx_rs_ref ON revenue_shares (ref_type, ref_id)")

	log := zap.NewNop()
	walletSvc := wallet.NewService(db, log)
	creditSvc := credit.NewService(db, walletSvc, nil, log) // settings=nil:测试走默认兑换比例
	svc := NewService(db, walletSvc, creditSvc, log)

	const tenantID, refID = int64(9001), int64(777001)
	// 造一笔已扣费:客户先入账再扣 10 算力,并写一条正向分账行(净额=10 待退)。
	if _, err := creditSvc.Add(credit.TxnInput{
		TenantID: tenantID, Credits: 100, BizType: "test_grant", RefType: "seed", RefID: 1, Memo: "test seed",
	}); err != nil {
		t.Fatalf("seed 算力失败: %v", err)
	}
	if _, err := creditSvc.Deduct(credit.TxnInput{
		TenantID: tenantID, Credits: 10, BizType: "consume_article", RefType: "article", RefID: refID, Memo: "test consume",
	}); err != nil {
		t.Fatalf("seed 扣费失败: %v", err)
	}
	if err := db.Create(&RevenueShare{
		EventType: "article_generate", RefType: "article", RefID: refID,
		PayerTenantID: tenantID, GrossCredits: 10, GrossCents: 100,
	}).Error; err != nil {
		t.Fatalf("seed 分账行失败: %v", err)
	}
	balBefore, _ := creditSvc.Get(tenantID)

	// 32 个 goroutine 并发退同一 ref。
	const workers = 32
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if e := svc.refundLocalByRef("article", refID); e != nil {
				errs <- e
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		// 所有事务按同序只锁同一 ref 的行,不应死锁/报错。
		t.Errorf("并发退款报错: %v", e)
	}

	// 断言一:余额只多退了一次(+10,不是 +320)。
	balAfter, _ := creditSvc.Get(tenantID)
	if got, want := balAfter-balBefore, int64(10); got != want {
		t.Fatalf("并发退款重复返还:余额净变化 %d,应为 %d(只退一次)", got, want)
	}
	// 断言二:反向分账行只有一条。
	var negRows int64
	db.Model(&RevenueShare{}).
		Where("ref_type = ? AND ref_id = ? AND gross_credits < 0", "article", refID).
		Count(&negRows)
	if negRows != 1 {
		t.Fatalf("反向分账行应恰好 1 条,实际 %d 条", negRows)
	}
}
