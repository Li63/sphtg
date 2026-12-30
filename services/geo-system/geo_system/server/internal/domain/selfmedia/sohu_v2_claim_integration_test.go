package selfmedia

import (
	"context"
	"encoding/json"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/desktoplogin"
	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/systemsettings"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	pybrowserinfra "github.com/yuanxujie/geo-system/internal/infra/pybrowser"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"net"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestSohuV2CredentialClaimMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN for isolated MySQL integration")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []any{&LoginSession{}, &desktoplogin.LoginSession{}, &ManualRecordEvent{}, &publish.Record{}, &platformaccount.Account{}, &article.Article{}, &tenant.Organization{}, &systemsettings.Setting{}} {
		_ = db.Migrator().DropTable(m)
	}
	if err := db.AutoMigrate(&tenant.Organization{}, &article.Article{}, &platformaccount.Account{}, &publish.Record{}, &LoginSession{}, &desktoplogin.LoginSession{}, &ManualRecordEvent{}, &systemsettings.Setting{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE IF NOT EXISTS tenant_seq_counters (tenant_id BIGINT NOT NULL, entity VARCHAR(64) NOT NULL, seq BIGINT NOT NULL DEFAULT 0, PRIMARY KEY (tenant_id, entity))").Error; err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE IF EXISTS tenant_seq_counters") //nolint:errcheck
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	accounts := platformaccount.NewService(db, cipher)
	org := &tenant.Organization{Name: "sohu claim test"}
	if err := db.Create(org).Error; err != nil {
		t.Fatal(err)
	}
	art := &article.Article{TenantID: org.ID, Title: "sohu claim test article", Status: article.StatusApproved}
	if err := db.Create(art).Error; err != nil {
		t.Fatal(err)
	}
	parentHash := platformaccount.HashPlatformSubject("sohu", "123")
	account := &platformaccount.Account{TenantID: org.ID, PlatformCode: "sohu", AccountName: "matrix", Status: platformaccount.StatusHealthy, PlatformSubjectHash: parentHash, CookiesCipher: "legacy-placeholder"}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	bundle := platform.CookieBundle{SchemaVersion: 2, PrimaryOrigin: "https://mp.sohu.com", SessionStorage: map[string]string{"currentAccount": `{"id":123,"name":"parent","status":1}`}, Extra: map[string]string{sohuChildNameExtraKey: "child", sohuChildIDExtraKey: "456"}}
	if err := accounts.ReplaceCredentials(org.ID, account.ID, bundle, platformaccount.StatusHealthy, "test credential"); err != nil {
		t.Fatal(err)
	}
	var storedAccount platformaccount.Account
	if err := db.First(&storedAccount, account.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedAccount.BundleSchemaVersion != 2 || storedAccount.CredentialVersion == 0 {
		t.Fatal("v2 AAD credential not persisted")
	}
	extra, _ := json.Marshal(recordExtra{Kind: "selfmedia"})
	rec := &publish.Record{TenantID: org.ID, ArticleID: art.ID, AccountID: account.ID, PlatformCode: "sohu", ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusPending, ReviewStatus: publish.ReviewAutoApproved, Extra: extra}
	if err := db.Create(rec).Error; err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db, accounts: accounts}
	if !svc.claimPublishRecord(*rec) {
		t.Fatal("v2 Sohu credential was not decoded and claimed")
	}
	var claimed publish.Record
	if err := db.First(&claimed, rec.ID).Error; err != nil {
		t.Fatal(err)
	}
	expected, err := sohuChildHashFromBundle(&bundle, parentHash)
	if err != nil {
		t.Fatal(err)
	}
	if claimed.Status != publish.StatusRunning || sohuHistoricalChildHash(claimed.Extra) != "" {
		t.Fatal("legacy route unexpectedly bound child ID")
	}
	if expected == "" {
		t.Fatal("v2 credential child ID should be parseable for a new route")
	}

	// A fake local executor provides a verified executable digest without
	// contacting a browser or publishing service. No real account is used.
	fake := t.TempDir() + "/fake-pybrowser"
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nexec sleep 120\n"), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	sup := pybrowserinfra.New(pybrowserinfra.Options{Enabled: true, BinPath: fake, Port: port})
	if err := sup.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = sup.Stop(ctx)
	}()
	svc.pyClient = pybrowserinfra.NewClient(sup)
	if svc.onlineExecutorRevision() == "" {
		t.Fatal("fake executor digest unavailable")
	}

	// The existing encrypted session has only a child name, not a numeric ID.
	// New .3 attempts must claim, then bind the observed ID before writing.
	legacy := bundle
	legacy.Extra = map[string]string{sohuChildNameExtraKey: "child"}
	second := &platformaccount.Account{TenantID: org.ID, PlatformCode: "sohu", AccountName: "matrix2", Status: platformaccount.StatusHealthy, PlatformSubjectHash: parentHash, CookiesCipher: "legacy-placeholder"}
	if err := db.Create(second).Error; err != nil {
		t.Fatal(err)
	}
	if err := accounts.ReplaceCredentials(org.ID, second.ID, legacy, platformaccount.StatusHealthy, "legacy test credential"); err != nil {
		t.Fatal(err)
	}
	route := systemsettings.Setting{Category: settingsCategory, SettingKey: keyOnlinePageRulesRoutes,
		SettingValue: `{"sohu":{"version":"2026-12-05.3","account_ids":[` + strconv.FormatInt(second.ID, 10) + `]}}`}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	art2 := &article.Article{TenantID: org.ID, Title: "sohu runtime binding test article", Status: article.StatusApproved}
	if err := db.Create(art2).Error; err != nil {
		t.Fatal(err)
	}
	secondRec := &publish.Record{TenantID: org.ID, ArticleID: art2.ID, AccountID: second.ID, PlatformCode: "sohu", ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusPending, ReviewStatus: publish.ReviewAutoApproved, Extra: extra}
	if err := db.Create(secondRec).Error; err != nil {
		t.Fatal(err)
	}
	if !svc.claimPublishRecordWithGrantAndVersion(secondRec, false) {
		var observed publish.Record
		_ = db.First(&observed, secondRec.ID).Error
		t.Fatalf(".3 route did not claim old credential: step=%q", observed.CurrentStep)
	}
	if secondRec.PageRulesVersion != sohuOnlinePageRulesVersion || secondRec.AttemptID == "" || sohuHistoricalChildHash(secondRec.Extra) != "" {
		t.Fatal(".3 claim must defer child binding until browser proof")
	}
	boundResults := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { boundResults <- svc.persistSohuRuntimeChildHash(*secondRec, expected) }()
	}
	for i := 0; i < 2; i++ {
		if err := <-boundResults; err != nil {
			t.Fatalf("concurrent duplicate bind must be idempotent: %v", err)
		}
	}
	if err := svc.persistSohuRuntimeChildHash(*secondRec, platformaccount.HashPlatformSubject("sohu-child", "789")); err == nil {
		t.Fatal("changed child accepted")
	}
	stale := *secondRec
	stale.AttemptID = "wrong"
	if err := svc.persistSohuRuntimeChildHash(stale, expected); err == nil {
		t.Fatal("wrong attempt accepted")
	}
	claimed = publish.Record{}
	if err := db.First(&claimed, secondRec.ID).Error; err != nil {
		t.Fatal(err)
	}
	if sohuHistoricalChildHash(claimed.Extra) != expected {
		t.Fatal("runtime child hash not durable")
	}
	if err := db.Model(secondRec).Update("final_submit_started_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.persistSohuRuntimeChildHash(*secondRec, expected); err == nil {
		t.Fatal("post-checkpoint bind accepted")
	}

	// A .2 route keeps its historical behavior and does not require this callback.
	third := &platformaccount.Account{TenantID: org.ID, PlatformCode: "sohu", AccountName: "matrix3", Status: platformaccount.StatusHealthy, PlatformSubjectHash: parentHash, CookiesCipher: "legacy-placeholder"}
	if err := db.Create(third).Error; err != nil {
		t.Fatal(err)
	}
	if err := accounts.ReplaceCredentials(org.ID, third.ID, legacy, platformaccount.StatusHealthy, "legacy test credential"); err != nil {
		t.Fatal(err)
	}
	route.SettingValue = `{"sohu":{"version":"2026-12-05.2","account_ids":[` + strconv.FormatInt(third.ID, 10) + `]}}`
	if err := db.Model(&route).Update("setting_value", route.SettingValue).Error; err != nil {
		t.Fatal(err)
	}
	art3 := &article.Article{TenantID: org.ID, Title: "sohu prior route test article", Status: article.StatusApproved}
	if err := db.Create(art3).Error; err != nil {
		t.Fatal(err)
	}
	thirdRec := &publish.Record{TenantID: org.ID, ArticleID: art3.ID, AccountID: third.ID, PlatformCode: "sohu", ExecutionChannel: publish.ExecutionOnline, Status: publish.StatusPending, ReviewStatus: publish.ReviewAutoApproved, Extra: extra}
	if err := db.Create(thirdRec).Error; err != nil {
		t.Fatal(err)
	}
	if !svc.claimPublishRecordWithGrantAndVersion(thirdRec, false) || thirdRec.PageRulesVersion != sohuIntermediatePageRulesVersion {
		t.Fatal("old .2 route changed")
	}
	if sohuHistoricalChildHash(thirdRec.Extra) != "" {
		t.Fatal("old .2 route acquired new child binding")
	}
}
