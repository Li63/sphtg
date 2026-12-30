package selfmedia

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestDouyinLoginSavesPairAtomically(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run Douyin login transaction test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &platformaccount.Account{}, &LoginSession{}, &article.Article{}, &publish.Record{}, &desktoplogin.LoginSession{}); err != nil {
		t.Fatal(err)
	}
	cipher, err := crypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback Douyin login test")
	err = db.Transaction(func(tx *gorm.DB) error {
		org := &tenant.Organization{Name: "douyin paired login"}
		if err := tx.Create(org).Error; err != nil {
			return err
		}
		accounts := platformaccount.NewService(tx, cipher)
		svc := &Service{db: tx, accounts: accounts}
		spec, _ := Get("douyin")
		bundle := platform.CookieBundle{SchemaVersion: 2, Cookies: []platform.Cookie{
			{Name: "sessionid", Value: "first", Domain: ".douyin.com", Path: "/"},
			{Name: "sid_tt", Value: "first", Domain: ".douyin.com", Path: "/"},
		}}
		sess := &LoginSession{TenantID: org.ID, PlatformCode: spec.Code, Status: LoginStatusWaiting, CreatedBy: 9}
		if err := tx.Create(sess).Error; err != nil {
			return err
		}
		const callbackName = "test:reject_douyin_article_pair"
		if err := tx.Callback().Create().Before("gorm:create").Register(callbackName, func(db *gorm.DB) {
			if account, ok := db.Statement.Dest.(*platformaccount.Account); ok && account.PlatformCode == "douyin_article" {
				db.AddError(errors.New("injected peer failure"))
			}
		}); err != nil {
			return err
		}
		if _, err := svc.completeLoginWithBundle(sess.ID, org.ID, 9, spec, bundle, 0, 0, 0, "creator", ""); err == nil {
			t.Fatal("peer failure did not roll back login")
		}
		if err := tx.Callback().Create().Remove(callbackName); err != nil {
			return err
		}
		var beforeCount int64
		if err := tx.Model(&platformaccount.Account{}).Where("tenant_id = ?", org.ID).Count(&beforeCount).Error; err != nil || beforeCount != 0 {
			t.Fatalf("partial pair survived rollback: %d err=%v", beforeCount, err)
		}
		var pending LoginSession
		if err := tx.First(&pending, sess.ID).Error; err != nil || pending.Status != LoginStatusWaiting {
			t.Fatalf("failed save changed session status: %+v err=%v", pending, err)
		}
		primaryID, err := svc.completeLoginWithBundle(sess.ID, org.ID, 9, spec, bundle, 0, 0, 0, "creator", "")
		if err != nil {
			t.Fatalf("save pair: %v", err)
		}
		ids, err := svc.LoginAccountIDs(org.ID, primaryID)
		if err != nil || len(ids) != 2 {
			t.Fatalf("pair ids=%v err=%v", ids, err)
		}
		var saved []platformaccount.Account
		if err := tx.Where("tenant_id = ? AND douyin_group_id = ?", org.ID, primaryID).
			Order("id").Find(&saved).Error; err != nil {
			return err
		}
		if len(saved) != 2 || saved[0].PlatformCode != "douyin" || saved[1].PlatformCode != "douyin_article" ||
			saved[0].CookiesCipher == saved[1].CookiesCipher {
			t.Fatalf("invalid encrypted pair: %+v", saved)
		}
		_, finishFirst, err := svc.acquireAccountBrowserLeaseControlled(context.Background(), org.ID, ids[0], "pair test")
		if err != nil {
			t.Fatalf("first paired browser lease: %v", err)
		}
		_, _, secondErr := svc.acquireAccountBrowserLeaseControlled(context.Background(), org.ID, ids[1], "pair test")
		finishFirst(false)
		if !errors.Is(secondErr, ErrAccountPublishing) {
			t.Fatalf("paired format acquired a second browser lease: %v", secondErr)
		}
		for _, account := range saved {
			decoded, err := accounts.DecodeCredentialBundle(&account)
			if err != nil || len(decoded.Cookies) != 2 || decoded.Cookies[0].Value != "first" {
				t.Fatalf("credential for %s: bundle=%+v err=%v", account.PlatformCode, decoded, err)
			}
		}
		art := &article.Article{TenantID: org.ID, SeqNo: 1, Title: "抖音配对幂等测试", Content: "测试正文", Status: article.StatusApproved}
		if err := tx.Create(art).Error; err != nil {
			return err
		}
		first := &publish.Record{TenantID: org.ID, ArticleID: art.ID, PlatformCode: "douyin",
			AccountID: ids[0], Status: publish.StatusFailed}
		if err := svc.createPublishRecord(first, &saved[0], nil); err != nil {
			t.Fatalf("first record: %v", err)
		}
		second := &publish.Record{TenantID: org.ID, ArticleID: art.ID, PlatformCode: "douyin_article",
			AccountID: ids[1], Status: publish.StatusPending}
		if err := svc.createPublishRecord(second, &saved[1], nil); !errors.Is(err, errDouyinGroupDuplicate) {
			t.Fatalf("cross-format duplicate: got %v", err)
		}
		var recordCount int64
		if err := tx.Model(&publish.Record{}).Where("tenant_id = ? AND article_id = ?", org.ID, art.ID).
			Count(&recordCount).Error; err != nil || recordCount != 1 {
			t.Fatalf("cross-format duplicate persisted: count=%d err=%v", recordCount, err)
		}
		quotaArticle := &article.Article{TenantID: org.ID, SeqNo: 2, Title: "抖音配对额度测试", Content: "测试正文", Status: article.StatusApproved}
		if err := tx.Create(quotaArticle).Error; err != nil {
			return err
		}
		quota := &publish.Record{TenantID: org.ID, ArticleID: quotaArticle.ID, PlatformCode: "douyin_article",
			AccountID: ids[1], Status: publish.StatusSuccess}
		if err := tx.Create(quota).Error; err != nil {
			return err
		}
		reached, err := claimDailyLimitReachedForAccountsTx(tx, ids, 0, 1, time.Now())
		if err != nil || !reached {
			t.Fatalf("pair quota not shared: reached=%v err=%v", reached, err)
		}
		var completed LoginSession
		if err := tx.First(&completed, sess.ID).Error; err != nil || completed.Status != LoginStatusSuccess || completed.AccountID != primaryID {
			t.Fatalf("session not committed with pair: %+v err=%v", completed, err)
		}
		cancelled := &LoginSession{TenantID: org.ID, PlatformCode: spec.Code, Status: LoginStatusCancelled, CreatedBy: 9}
		if err := tx.Create(cancelled).Error; err != nil {
			return err
		}
		if _, err := svc.completeLoginWithBundle(cancelled.ID, org.ID, 9, spec, bundle, 0, 0, 0, "creator", ""); err == nil {
			t.Fatal("cancelled session saved accounts")
		}
		var count int64
		if err := tx.Model(&platformaccount.Account{}).Where("tenant_id = ?", org.ID).Count(&count).Error; err != nil || count != 2 {
			t.Fatalf("cancelled session left accounts: %d err=%v", count, err)
		}
		bundle.Cookies[0].Value = "second"
		bundle.Cookies[1].Value = "second"
		relogin := &LoginSession{TenantID: org.ID, PlatformCode: "douyin_article", Status: LoginStatusWaiting,
			TargetAccountID: ids[1], ExpectedCredentialVersion: 1, ExpectedPeerCredentialVersion: 1, CreatedBy: 9}
		if err := tx.Create(relogin).Error; err != nil {
			return err
		}
		articleSpec, _ := Get("douyin_article")
		if _, err := svc.completeLoginWithBundle(relogin.ID, org.ID, 9, articleSpec, bundle, ids[1], 1, 0, "creator", ""); err != nil {
			t.Fatalf("relogin pair: %v", err)
		}
		saved = nil
		if err := tx.Where("tenant_id = ? AND douyin_group_id = ?", org.ID, primaryID).Find(&saved).Error; err != nil {
			return err
		}
		for _, account := range saved {
			if account.CredentialVersion != 2 {
				t.Fatalf("peer credential not refreshed: id=%d version=%d", account.ID, account.CredentialVersion)
			}
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
}
