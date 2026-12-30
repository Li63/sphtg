package selfmedia

import (
	"os"
	"strings"
	"testing"

	"go.uber.org/zap"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// TestDispatch_DedupBlocksFailedRecord 真 MySQL 集成测试:验证「批量选 5 发头条 30 条」根因修复。
//
// 这不是假站——它打到一个**真实的 MySQL**(docker 起的 mysql:8.0),跑真实的 gorm 查询和真实的
// Dispatch 代码路径。env-gated:只在 GEO_TEST_MYSQL_DSN 指向真库时运行,普通 CI 自动跳过。
//
// 起库命令(已验证):
//
//	docker run -d --name geo-test-mysql -e MYSQL_ROOT_PASSWORD=testpass -e MYSQL_DATABASE=geotest \
//	  -p 3399:3306 mysql:8.0 --default-authentication-plugin=mysql_native_password
//	GEO_TEST_MYSQL_DSN='root:testpass@tcp(127.0.0.1:3399)/geotest?charset=utf8mb4&parseTime=True&loc=Local' \
//	  go test ./internal/domain/selfmedia/ -run TestDispatch_Dedup -v
//
// 断言的核心不变量:同一 (租户, 文章, 账号) **最多一条发布记录**。失败记录(failed)也算占位,
// 二次 Dispatch 不再新建第二条 —— 这正是修复前 failed 不挡去重、被对账重投反复堆出 30 条的根因。
func TestDispatch_DedupBlocksFailedRecord(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试 MySQL 失败: %v", err)
	}

	// 每次跑用独立表前缀隔离:直接 drop + 重建,保证干净。
	for _, m := range []any{&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}} {
		_ = db.Migrator().DropTable(m)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}); err != nil {
		t.Fatalf("AutoMigrate 失败: %v", err)
	}
	// 文章/账号 Create 会触发 seqno 的 BeforeCreate 钩子(裸 SQL 写 tenant_seq_counters,无 gorm 模型)。
	if err := db.Exec("CREATE TABLE IF NOT EXISTS `tenant_seq_counters` (`tenant_id` bigint NOT NULL, `entity` varchar(64) NOT NULL, `seq` bigint NOT NULL DEFAULT 0, PRIMARY KEY (`tenant_id`, `entity`))").Error; err != nil {
		t.Fatalf("建 tenant_seq_counters 失败: %v", err)
	}

	// ── 播种:开通自媒体的企业 + 一篇文章 + 一个头条账号 ──
	org := &tenant.Organization{
		Name: "去重测试企业", SelfmediaEnabled: 1,
		CertStatus: tenant.CertStatusVerified,
	}
	if err := db.Create(org).Error; err != nil {
		t.Fatalf("建企业失败: %v", err)
	}
	body := strings.Repeat("这是用于验证去重与重试安全的正文。", 8)
	art := &article.Article{TenantID: org.ID, Title: "去重测试文章", Status: "approved",
		Content: body, ContentMD: body}
	if err := db.Create(art).Error; err != nil {
		t.Fatalf("建文章失败: %v", err)
	}
	acc := &platformaccount.Account{TenantID: org.ID, PlatformCode: "toutiao", AccountName: "测试头条号",
		CookiesCipher: "x", Status: "healthy"}
	if err := db.Create(acc).Error; err != nil {
		t.Fatalf("建账号失败: %v", err)
	}

	// ── 构造 Service(只接 Dispatch 用得到的子服务;provider/settings/proxies 置 nil) ──
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("建 cipher 失败: %v", err)
	}
	svc := NewService(db, nil,
		platformaccount.NewService(db, cipher),
		article.NewService(db),
		tenant.NewService(db),
		nil, nil, "", "", zap.NewNop())

	countRecords := func() int64 {
		var n int64
		db.Model(&publish.Record{}).Where("tenant_id = ? AND article_id = ? AND account_id = ?", org.ID, art.ID, acc.ID).Count(&n)
		return n
	}

	in := DispatchInput{TenantID: org.ID, ArticleID: art.ID, AccountIDs: []int64{acc.ID}, SkipContentCheck: true}

	// 1) 首次派发:建 1 条 pending。
	res1, err := svc.Dispatch(in)
	if err != nil {
		t.Fatalf("首次 Dispatch 出错: %v", err)
	}
	if len(res1.Created) != 1 {
		t.Fatalf("首次派发应建 1 条,实际 created=%d skipped=%d", len(res1.Created), len(res1.Skipped))
	}
	recID := res1.Created[0].ID

	// 2) 把这条翻成 failed(模拟头条假发布失败)——修复前这正是"去重窗口重新打开"的触发点。
	if err := db.Model(&publish.Record{}).Where("id = ?", recID).Updates(map[string]any{
		"status":     publish.StatusFailed,
		"error_code": "platform_down",
		"extra":      []byte(`{"retry_safety":"safe_before_submit"}`),
	}).Error; err != nil {
		t.Fatalf("置 failed 失败: %v", err)
	}

	// 3) 再次派发(模拟 batchpublish 媒体广场失败 retryOrFail 把 job 翻回 pending 后又 dispatchSelfmedia,
	//    或用户手动重提):**不应再新建记录**。修复前 failed 不挡去重 → 会再建一条 → 反复堆叠成 30。
	res2, err := svc.Dispatch(in)
	if err != nil {
		t.Fatalf("二次 Dispatch 出错: %v", err)
	}
	if len(res2.Created) != 0 {
		t.Errorf("二次派发不应新建记录(failed 也该挡去重),实际 created=%d", len(res2.Created))
	}
	if len(res2.Skipped) != 1 {
		t.Errorf("二次派发应跳过 1 条,实际 skipped=%d", len(res2.Skipped))
	}

	// 4) 模拟对账重投 10 轮:记录数必须恒为 1(硬上限),绝不增长。
	for i := range 10 {
		if _, err := svc.Dispatch(in); err != nil {
			t.Fatalf("第 %d 轮 Dispatch 出错: %v", i, err)
		}
	}
	if n := countRecords(); n != 1 {
		t.Fatalf("⚠ 重投 10 轮后 (租户,文章,账号) 记录数=%d,期望恒为 1 —— 「选5发30」会复发!", n)
	}

	// 5) 反向验证:RetryRecord 把 failed→pending 翻转(不经 Dispatch),仍是同一条、不新增。
	if err := svc.RetryRecord(org.ID, recID); err != nil {
		t.Fatalf("RetryRecord 失败: %v", err)
	}
	if n := countRecords(); n != 1 {
		t.Errorf("RetryRecord 后记录数=%d,期望仍为 1(重试是翻转同一条而非新建)", n)
	}
	var after publish.Record
	_ = db.First(&after, recID).Error
	if after.Status != publish.StatusPending {
		t.Errorf("RetryRecord 后状态应为 pending,实际 %q", after.Status)
	}
}
