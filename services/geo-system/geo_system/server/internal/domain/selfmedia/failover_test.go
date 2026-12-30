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

// TestShouldFailover 验证安全合约禁止任何失败码自动换账号重发。
func TestShouldFailover(t *testing.T) {
	noFailover := []string{"login_required", "account_banned", "platform_down", "timeout", "unknown", "captcha", "rate_limit", "content_rejected", "unsupported", "duplicate", ""}
	for _, c := range noFailover {
		if shouldFailover(c) {
			t.Errorf("code %q 不应触发转投,实际触发了", c)
		}
	}
}

// TestAccountFailover_Integration 真 MySQL 集成测试(env-gated,与 TestDispatch_Dedup 同套库):
// 验证「账号失败转投」开关语义 + 同平台兄弟账号轮询 + 天然终止 + 去重正交。
//
// 起库见 dispatch_dedup_integration_test.go 顶部说明;运行:
//
//	GEO_TEST_MYSQL_DSN='...' go test ./internal/domain/selfmedia/ -run TestAccountFailover -v
func TestAccountFailover_Integration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试 MySQL 失败: %v", err)
	}
	for _, m := range []any{&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}} {
		_ = db.Migrator().DropTable(m)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}); err != nil {
		t.Fatalf("AutoMigrate 失败: %v", err)
	}
	if err := db.Exec("CREATE TABLE IF NOT EXISTS `tenant_seq_counters` (`tenant_id` bigint NOT NULL, `entity` varchar(64) NOT NULL, `seq` bigint NOT NULL DEFAULT 0, PRIMARY KEY (`tenant_id`, `entity`))").Error; err != nil {
		t.Fatalf("建 tenant_seq_counters 失败: %v", err)
	}

	// 企业默认转投关闭(显式 0),后面用 setter 打开;org_type 必须 enterprise(setter 限定)。
	org := &tenant.Organization{
		Name: "转投测试企业", OrgType: "enterprise", SelfmediaEnabled: 1,
		SelfmediaDedupMode: "none", SelfmediaAccountFailover: 0,
		CertStatus: tenant.CertStatusVerified,
	}
	if err := db.Create(org).Error; err != nil {
		t.Fatalf("建企业失败: %v", err)
	}
	// 文章须通过 toutiao.Validate:标题 2-30 字、正文 ≥50 字、无封面要求。
	body := strings.Repeat("自媒体账号失败转投集成测试正文内容。", 6) // 远超 50 字
	art := &article.Article{TenantID: org.ID, Title: "账号失败转投测试文章", Status: "approved", Content: body, ContentMD: body}
	if err := db.Create(art).Error; err != nil {
		t.Fatalf("建文章失败: %v", err)
	}
	mkAcc := func(name, status string) *platformaccount.Account {
		a := &platformaccount.Account{TenantID: org.ID, PlatformCode: "toutiao", AccountName: name, CookiesCipher: "x", Status: status}
		if err := db.Create(a).Error; err != nil {
			t.Fatalf("建账号 %s 失败: %v", name, err)
		}
		return a
	}
	accA := mkAcc("头条号A", "healthy")
	accB := mkAcc("头条号B", "healthy")
	accC := mkAcc("头条号C", "banned") // 封禁账号:绝不被选为转投目标

	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("建 cipher 失败: %v", err)
	}
	tenants := tenant.NewService(db)
	svc := NewService(db, nil, platformaccount.NewService(db, cipher), article.NewService(db), tenants, nil, nil, "", "", zap.NewNop())

	// 模拟 accA 发文失败:建一条 failed 记录(转投挑兄弟时 accA 因已有记录被排除)。
	failedRec := &publish.Record{TenantID: org.ID, ArticleID: art.ID, PlatformCode: "toutiao", AccountID: accA.ID,
		Mode: publish.ModeManual, Status: publish.StatusFailed, ReviewStatus: publish.ReviewAutoApproved}
	if err := db.Create(failedRec).Error; err != nil {
		t.Fatalf("建失败记录失败: %v", err)
	}

	pendingForAccount := func(accID int64) int64 {
		var n int64
		db.Model(&publish.Record{}).Where("tenant_id = ? AND article_id = ? AND account_id = ? AND status = ?",
			org.ID, art.ID, accID, publish.StatusPending).Count(&n)
		return n
	}

	// 1) 开关关闭:即便有可用兄弟账号,也不转投。
	if newID := svc.tryAccountFailover(failedRec.ID, org.ID, art.ID, "toutiao", accA.ID, 0, "login_required", false); newID != 0 {
		t.Fatalf("开关关闭时不应转投,却新建了记录 #%d", newID)
	}
	if n := pendingForAccount(accB.ID); n != 0 {
		t.Fatalf("开关关闭时 accB 不应有 pending,实际 %d 条", n)
	}

	// 打开转投开关。
	if err := tenants.SetSelfmediaAccountFailover(org.ID, 1); err != nil {
		t.Fatalf("开启转投失败: %v", err)
	}

	// 2) 不可转投的失败码(内容被拒):换账号同样失败,不转投。
	if newID := svc.tryAccountFailover(failedRec.ID, org.ID, art.ID, "toutiao", accA.ID, 0, "content_rejected", false); newID != 0 {
		t.Fatalf("content_rejected 不应转投,却新建了记录 #%d", newID)
	}

	// 3) 即使历史转投开关仍为开启状态，login_required 也只标记原账号，
	// 不得为兄弟账号创建新记录。
	newID := svc.tryAccountFailover(failedRec.ID, org.ID, art.ID, "toutiao", accA.ID, 0, "login_required", false)
	if newID != 0 {
		t.Fatalf("安全合约下 login_required 不得自动转投,却新建了记录 #%d", newID)
	}
	if n := pendingForAccount(accB.ID); n != 0 {
		t.Fatalf("登录失效后 accB 不应有自动 pending,实际 %d 条", n)
	}
	_ = accC
}
