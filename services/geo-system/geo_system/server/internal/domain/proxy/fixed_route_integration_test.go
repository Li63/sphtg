package proxy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestFixedRouteSharedStickyAndHistoricalReconciliation(t *testing.T) {
	db := openFixedRouteTestDB(t)
	svc := NewService(db, nil)

	for i := 1; i <= 5; i++ {
		if err := db.Create(&Proxy{
			IP: fmt.Sprintf("150.223.195.%d", i), Port: uint(31000 + i),
			Protocol: "http", Status: StatusHealthy, Enabled: 1,
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for id := int64(1); id <= 7; id++ {
		insertFixedRouteOrg(t, db, id, 0)
	}

	assigned := make(map[int64]int64)
	for id := int64(1); id <= 7; id++ {
		route, err := svc.ConfigureFixedRoute(id, true, 0, false)
		if err != nil {
			t.Fatalf("enable tenant %d: %v", id, err)
		}
		if route.Proxy == nil {
			t.Fatalf("tenant %d enabled without a fixed proxy", id)
		}
		assigned[id] = route.Proxy.ID
	}
	if got := distinctProxyCount(assigned); got != 5 {
		t.Fatalf("5 proxies / 7 enterprises used %d distinct proxies, want 5", got)
	}
	for id, proxyID := range assigned {
		p, err := svc.AssignForTenant(id)
		if err != nil || p.ID != proxyID {
			t.Fatalf("tenant %d sticky proxy=%v err=%v, want %d", id, p, err, proxyID)
		}
	}

	// Manual binding to a proxy already fixed for another enterprise is allowed.
	sharedProxyID := assigned[1]
	route, err := svc.ConfigureFixedRoute(7, true, sharedProxyID, false)
	if err != nil {
		t.Fatalf("manual shared fixed binding: %v", err)
	}
	if route.Proxy == nil || route.Proxy.ID != sharedProxyID || route.Proxy.BindingTenantCount < 2 {
		t.Fatalf("manual shared route=%+v", route.Proxy)
	}
	payload, err := json.Marshal(route)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"\"port\"", "\"username\"", "\"password", "proxy_url"} {
		if strings.Contains(string(payload), forbidden) {
			t.Fatalf("fixed route response leaked %s: %s", forbidden, payload)
		}
	}

	// Historical shared marker is converted in place, preserving its IP.
	insertFixedRouteOrg(t, db, 8, 1)
	if err := db.Create(&Assignment{PlatformCode: TenantSharedPlatformCode, AccountID: 8, ProxyID: 2, AssignedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&Assignment{PlatformCode: "doubao", AccountID: 100, ProxyID: 1, AssignedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	// When both markers exist, a healthy fixed marker wins and the duplicate is removed.
	insertFixedRouteOrg(t, db, 9, 1)
	if err := db.Create(&[]Assignment{
		{PlatformCode: TenantProxyPlatformCode, AccountID: 9, ProxyID: 3, AssignedAt: time.Now()},
		{PlatformCode: TenantSharedPlatformCode, AccountID: 9, ProxyID: 4, AssignedAt: time.Now()},
	}).Error; err != nil {
		t.Fatal(err)
	}
	// If the fixed marker is unhealthy, a healthy historical shared marker wins.
	if err := db.Create(&Proxy{IP: "150.223.195.99", Port: 31999, Protocol: "http", Status: StatusFailed, Enabled: 1}).Error; err != nil {
		t.Fatal(err)
	}
	var failed Proxy
	if err := db.Where("ip = ?", "150.223.195.99").First(&failed).Error; err != nil {
		t.Fatal(err)
	}
	insertFixedRouteOrg(t, db, 10, 1)
	if err := db.Create(&[]Assignment{
		{PlatformCode: TenantProxyPlatformCode, AccountID: 10, ProxyID: failed.ID, AssignedAt: time.Now()},
		{PlatformCode: TenantSharedPlatformCode, AccountID: 10, ProxyID: 5, AssignedAt: time.Now()},
	}).Error; err != nil {
		t.Fatal(err)
	}

	// A stale fixed marker on a disabled enterprise is released by reconciliation.
	insertFixedRouteOrg(t, db, 11, 0)
	if err := db.Create(&Assignment{PlatformCode: TenantProxyPlatformCode, AccountID: 11, ProxyID: 1, AssignedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	report, err := svc.ReconcileFixedRoutes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if report.Released != 1 {
		t.Fatalf("released=%d, want 1", report.Released)
	}
	assertTenantBinding(t, db, 8, 2)
	assertTenantBinding(t, db, 9, 3)
	assertTenantBinding(t, db, 10, 5)
	for _, tenantID := range []int64{8, 9, 10} {
		var count int64
		if err := db.Model(&Assignment{}).
			Where("platform_code = ? AND account_id = ?", TenantSharedPlatformCode, tenantID).
			Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("tenant %d shared marker count=%d err=%v", tenantID, count, err)
		}
	}
	var platformBindingCount int64
	if err := db.Model(&Assignment{}).Where("platform_code = ? AND account_id = ?", "doubao", 100).
		Count(&platformBindingCount).Error; err != nil || platformBindingCount != 1 {
		t.Fatalf("historical platform binding count=%d err=%v", platformBindingCount, err)
	}

	// Closing releases only the tenant-level fixed marker. Existing sessions keep
	// their own persisted proxy_id and are intentionally not rewritten here.
	if _, err := svc.ConfigureFixedRoute(7, false, 0, false); err != nil {
		t.Fatal(err)
	}
	var fixedCount int64
	if err := db.Model(&Assignment{}).Where("platform_code = ? AND account_id = ?", TenantProxyPlatformCode, 7).
		Count(&fixedCount).Error; err != nil || fixedCount != 0 {
		t.Fatalf("disabled tenant fixed markers=%d err=%v", fixedCount, err)
	}

	// Concurrent enables serialize on the proxy pool and all succeed even though
	// there are fewer proxies than fixed-route enterprises.
	for id := int64(20); id < 28; id++ {
		insertFixedRouteOrg(t, db, id, 0)
	}
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for id := int64(20); id < 28; id++ {
		id := id
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.ConfigureFixedRoute(id, true, 0, false)
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent enable: %v", err)
		}
	}

	// A new enable is transactional: no healthy proxy means the switch remains off.
	if err := db.Model(&Proxy{}).Where("1 = 1").Update("enabled", 0).Error; err != nil {
		t.Fatal(err)
	}
	insertFixedRouteOrg(t, db, 30, 0)
	if _, err := svc.ConfigureFixedRoute(30, true, 0, false); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("enable without proxy err=%v, want ErrProxyUnavailable", err)
	}
	var dedicated int8
	if err := db.Table("organizations").Where("id = ?", 30).Pluck("proxy_dedicated", &dedicated).Error; err != nil {
		t.Fatal(err)
	}
	if dedicated != 0 {
		t.Fatalf("failed enable persisted proxy_dedicated=%d", dedicated)
	}
	if _, err := svc.ConfigureFixedRoute(30, true, 1, false); !errors.Is(err, ErrProxyNotEligible) {
		t.Fatalf("manual bind to disabled proxy err=%v, want ErrProxyNotEligible", err)
	}

	// Historical enabled enterprises stay enabled but visibly pending when the
	// upgraded system has no eligible proxy. Other disabled tenants are cleaned.
	if err := db.Table("organizations").Where("id <> ?", 31).Update("proxy_dedicated", 0).Error; err != nil {
		t.Fatal(err)
	}
	insertFixedRouteOrg(t, db, 31, 1)
	pendingReport, err := svc.ReconcileFixedRoutes(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pendingReport.Pending != 1 {
		t.Fatalf("pending=%d, want 1", pendingReport.Pending)
	}
	pendingRoute, err := svc.GetFixedRoute(31)
	if err != nil {
		t.Fatal(err)
	}
	if !pendingRoute.Enabled || pendingRoute.State != "unassigned" || pendingRoute.Proxy != nil {
		t.Fatalf("pending route=%+v", pendingRoute)
	}
}

func TestTenantRoutePreviewAndAtomicSeed(t *testing.T) {
	db := openFixedRouteTestDB(t)
	svc := NewService(db, nil)
	insertFixedRouteOrg(t, db, 101, 0)
	if err := db.Create(&Proxy{
		IP: "150.223.195.101", Port: 31101, Protocol: "http",
		Status: StatusHealthy, Enabled: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}

	selected, err := svc.PickTenantRoute(101, 2)
	if err != nil || selected == nil {
		t.Fatalf("preview selected=%+v err=%v", selected, err)
	}
	var count int64
	if err := db.Model(&Assignment{}).Where("account_id = ? AND platform_code IN ?", 101,
		[]string{TenantProxyPlatformCode, TenantSharedPlatformCode}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("preview persisted %d tenant bindings", count)
	}

	rollbackErr := errors.New("rollback credential CAS")
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := svc.SeedTenantBindingInTx(tx, 101, selected.ID, 2); err != nil {
			return err
		}
		return rollbackErr
	})
	if !errors.Is(err, rollbackErr) {
		t.Fatalf("rollback transaction err=%v", err)
	}
	if err := db.Model(&Assignment{}).Where("account_id = ? AND platform_code IN ?", 101,
		[]string{TenantProxyPlatformCode, TenantSharedPlatformCode}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("rolled-back credential transaction left %d bindings", count)
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		return svc.SeedTenantBindingInTx(tx, 101, selected.ID, 2)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("platform_code = ? AND account_id = ?", TenantSharedPlatformCode, 101).
		First(&Assignment{}).Error; err != nil {
		t.Fatalf("committed route missing: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return svc.AssertTenantBindingInTx(tx, 101, selected.ID)
	}); err != nil {
		t.Fatalf("assert committed route: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return svc.AssertTenantBindingInTx(tx, 101, selected.ID+1)
	}); !errors.Is(err, ErrProxyBindingChanged) {
		t.Fatalf("assert wrong route err=%v, want ErrProxyBindingChanged", err)
	}
}

func openFixedRouteTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	adminDSN := os.Getenv("TEST_MYSQL_ADMIN_DSN")
	if adminDSN == "" {
		t.Skip("set TEST_MYSQL_ADMIN_DSN to run fixed route integration tests")
	}
	cfg, err := mysqldriver.ParseDSN(adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	admin, err := sql.Open("mysql", adminDSN)
	if err != nil {
		t.Fatal(err)
	}
	const database = "geo_fixed_route_test"
	if _, err := admin.Exec("DROP DATABASE IF EXISTS `" + database + "`"); err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec("CREATE DATABASE `" + database + "` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec("DROP DATABASE IF EXISTS `" + database + "`")
		_ = admin.Close()
	})
	cfg.DBName = database
	cfg.ParseTime = true
	db, err := gorm.Open(mysql.Open(cfg.FormatDSN()), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE organizations (
		id BIGINT NOT NULL PRIMARY KEY,
		org_type VARCHAR(20) NOT NULL,
		parent_agent_id BIGINT NOT NULL DEFAULT 0,
		proxy_pool_enabled TINYINT NOT NULL DEFAULT 0,
		proxy_dedicated TINYINT NOT NULL DEFAULT 0,
		status TINYINT NOT NULL DEFAULT 1,
		service_expires_at DATETIME NULL,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		deleted_at DATETIME NULL
	)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&Proxy{}, &Assignment{}, &UsageSnapshot{}, &AgentProxy{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX uk_proxy_assignment ON proxy_assignments(platform_code, account_id)").Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func insertFixedRouteOrg(t *testing.T, db *gorm.DB, id int64, dedicated int8) {
	t.Helper()
	now := time.Now()
	if err := db.Exec(`INSERT INTO organizations
		(id, org_type, proxy_dedicated, status, created_at, updated_at)
		VALUES (?, 'enterprise', ?, 1, ?, ?)`, id, dedicated, now, now).Error; err != nil {
		t.Fatal(err)
	}
}

func assertTenantBinding(t *testing.T, db *gorm.DB, tenantID, wantProxyID int64) {
	t.Helper()
	var row Assignment
	if err := db.Where("platform_code = ? AND account_id = ?", TenantProxyPlatformCode, tenantID).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.ProxyID != wantProxyID {
		t.Fatalf("tenant %d proxy=%d, want %d", tenantID, row.ProxyID, wantProxyID)
	}
}

func distinctProxyCount(assignments map[int64]int64) int {
	ids := make(map[int64]struct{})
	for _, id := range assignments {
		ids[id] = struct{}{}
	}
	return len(ids)
}
