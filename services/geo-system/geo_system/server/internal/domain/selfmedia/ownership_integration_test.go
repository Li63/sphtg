package selfmedia

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

// TestAccountAndLoginSessionOwnership_Integration 验证账号清单的租户范围，以及登录会话的 created_by 隔离。
//
// 运行：GEO_TEST_MYSQL_DSN='...' go test ./internal/domain/selfmedia -run Ownership -v
func TestAccountAndLoginSessionOwnership_Integration(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("未设 GEO_TEST_MYSQL_DSN(真 MySQL),跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接测试 MySQL 失败:%v", err)
	}
	if err := db.AutoMigrate(&platformaccount.Account{}, &LoginSession{}); err != nil {
		t.Fatalf("AutoMigrate 失败:%v", err)
	}

	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	seed := time.Now().UnixNano() & 0x1fffffffffffffff
	tenantA, tenantB := seed, seed+1
	const userA, userB = int64(101), int64(202)
	errRollback := errors.New("rollback ownership test")

	err = db.Transaction(func(tx *gorm.DB) error {
		accounts := platformaccount.NewService(tx, cipher)
		svc := &Service{
			db:           tx,
			accounts:     accounts,
			loginWorkers: map[int64]context.CancelFunc{},
		}
		ownAccount := &platformaccount.Account{TenantID: tenantA, PlatformCode: "toutiao", AccountName: "own", CookiesCipher: "x", CreatedBy: userA}
		peerAccount := &platformaccount.Account{TenantID: tenantA, PlatformCode: "toutiao", AccountName: "peer", CookiesCipher: "x", CreatedBy: userB}
		legacyAccount := &platformaccount.Account{TenantID: tenantA, PlatformCode: "toutiao", AccountName: "legacy", CookiesCipher: "x", CreatedBy: 0}
		crossAccount := &platformaccount.Account{TenantID: tenantB, PlatformCode: "toutiao", AccountName: "cross", CookiesCipher: "x", CreatedBy: userA}
		for _, account := range []*platformaccount.Account{ownAccount, peerAccount, legacyAccount, crossAccount} {
			if err := tx.Create(account).Error; err != nil {
				t.Fatalf("创建测试账号失败:%v", err)
			}
		}

		memberRows, err := svc.ListAccountsForActor(tenantA, userA, false)
		if err != nil {
			t.Fatalf("成员账号列表失败:%v", err)
		}
		if len(memberRows) != 1 || memberRows[0].ID != ownAccount.ID {
			t.Errorf("成员只能看到自己的账号,got=%v", accountIDs(memberRows))
		}
		sharedRows, err := svc.ListAccountsForActor(tenantA, userA, true)
		if err != nil {
			t.Fatalf("企业共享账号列表失败:%v", err)
		}
		if len(sharedRows) != 3 {
			t.Errorf("共享账号列表应看到租户内全部账号,got=%v", accountIDs(sharedRows))
		}

		ownSession := &LoginSession{TenantID: tenantA, PlatformCode: "toutiao", Status: LoginStatusWaiting, Phase: LoginPhaseInteractive, CreatedBy: userA}
		peerSession := &LoginSession{TenantID: tenantA, PlatformCode: "toutiao", Status: LoginStatusWaiting, Phase: LoginPhaseInteractive, CreatedBy: userB}
		crossSession := &LoginSession{TenantID: tenantB, PlatformCode: "toutiao", Status: LoginStatusWaiting, Phase: LoginPhaseInteractive, CreatedBy: userA}
		for _, session := range []*LoginSession{ownSession, peerSession, crossSession} {
			if err := tx.Create(session).Error; err != nil {
				t.Fatalf("创建测试会话失败:%v", err)
			}
		}

		if _, err := svc.GetLoginSessionForActor(tenantA, userA, false, ownSession.ID); err != nil {
			t.Errorf("成员读取自己的会话失败:%v", err)
		}
		if _, err := svc.GetLoginSessionForActor(tenantA, userA, false, peerSession.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("猜测同租户其他成员会话 ID 应返回 not found,got %v", err)
		}
		if _, err := svc.GetLoginSessionForActor(tenantA, userA, false, crossSession.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("跨租户会话应返回 not found,got %v", err)
		}
		if _, err := svc.GetLoginSessionForActor(tenantA, userA, true, peerSession.ID); err != nil {
			t.Errorf("管理员应能读取同租户成员会话:%v", err)
		}
		if _, err := svc.GetLoginSessionForActor(tenantA, userA, true, crossSession.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("管理员仍不能跨租户读取会话,got %v", err)
		}

		if err := svc.ConfirmLoginSessionForActor(tenantA, userA, false, peerSession.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("成员确认其他成员会话应被拒,got %v", err)
		}
		if err := svc.ConfirmLoginSessionForActor(tenantA, userA, false, ownSession.ID); err != nil {
			t.Errorf("成员确认自己的会话失败:%v", err)
		}
		if err := svc.ConfirmLoginSessionForActor(tenantA, userA, false, ownSession.ID); err != nil {
			t.Errorf("重复确认自己的会话应幂等成功:%v", err)
		}
		if err := svc.CancelLoginSessionForActor(tenantA, userA, false, peerSession.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("成员取消其他成员会话应被拒,got %v", err)
		}
		if err := svc.CancelLoginSessionForActor(tenantA, userA, false, ownSession.ID); err != nil {
			t.Errorf("成员取消自己的会话失败:%v", err)
		}

		var gotOwn, gotPeer LoginSession
		if err := tx.First(&gotOwn, ownSession.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := tx.First(&gotPeer, peerSession.ID).Error; err != nil {
			t.Fatal(err)
		}
		if gotOwn.ManualConfirm != 1 || gotOwn.Status != LoginStatusCancelled {
			t.Errorf("自有会话确认/取消状态错误:%+v", gotOwn)
		}
		if gotPeer.ManualConfirm != 0 || gotPeer.Status != LoginStatusWaiting {
			t.Errorf("其他成员会话不应被修改:%+v", gotPeer)
		}
		return errRollback
	})
	if err != nil && !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}

func accountIDs(rows []platformaccount.Account) []int64 {
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}
