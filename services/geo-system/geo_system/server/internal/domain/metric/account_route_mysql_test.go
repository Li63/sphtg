package metric

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestManagedAccountRouteOnlyUsesExplicitHealthyPinMySQL(t *testing.T) {
	db := openMetricSchedulerMySQL(t)
	if err := db.Exec(`INSERT INTO organizations (name, description, org_type, status, metric_enabled, proxy_dedicated)
		VALUES ('route-operator', '', 'internal', 1, 1, 0),
		       ('route-enterprise', '', 'enterprise', 1, 1, 0)`).Error; err != nil {
		t.Fatal(err)
	}
	var orgs []struct{ ID int64; OrgType string }
	if err := db.Table("organizations").Select("id, org_type").Where("name IN ('route-operator','route-enterprise')").Find(&orgs).Error; err != nil {
		t.Fatal(err)
	}
	var operatorID, enterpriseID int64
	for _, o := range orgs {
		if o.OrgType == "internal" {
			operatorID = o.ID
		} else {
			enterpriseID = o.ID
		}
	}
	for id, ip := range map[int64]string{9101: "127.0.0.1", 9102: "127.0.0.2"} {
		if err := db.Exec(`INSERT INTO proxy_pool (id, ip, port, password_cipher, status, enabled)
			VALUES (?, ?, 3128, '', 'healthy', 1)`, id, ip).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, orgID := range []int64{operatorID, enterpriseID} {
		if err := db.Exec(`INSERT INTO proxy_assignments (platform_code, account_id, proxy_id)
			VALUES ('*tenant-shared*', ?, 9101)`, orgID).Error; err != nil {
			t.Fatal(err)
		}
	}
	cipher, err := crypto.New(strings.Repeat("33", 32))
	if err != nil {
		t.Fatal(err)
	}
	svc := &Service{repo: NewRepository(db), proxySvc: proxy.NewService(db, cipher), tenants: tenant.NewService(db)}
	managed := &platformaccount.Account{ID: 501, TenantID: operatorID, PlatformCode: "deepseek"}
	personal := &platformaccount.Account{ID: 502, TenantID: enterpriseID, PlatformCode: "deepseek"}
	if got, _, err := svc.resolveCredentialExecutionRoute(managed); err != nil || got != 9101 {
		t.Fatalf("legacy route got=%d err=%v", got, err)
	}
	if err := db.Exec(`INSERT INTO proxy_assignments (platform_code, account_id, proxy_id)
		VALUES ('deepseek', 501, 9102), ('deepseek', 502, 9102)`).Error; err != nil {
		t.Fatal(err)
	}
	if got, _, err := svc.resolveCredentialExecutionRoute(managed); err != nil || got != 9102 {
		t.Fatalf("managed pin got=%d err=%v", got, err)
	}
	if got, _, err := svc.resolveCredentialExecutionRoute(personal); err != nil || got != 9101 {
		t.Fatalf("enterprise account route changed got=%d err=%v", got, err)
	}
	if err := db.Exec("UPDATE proxy_pool SET status = 'failed' WHERE id = 9102").Error; err != nil {
		t.Fatal(err)
	}
	if got, _, err := svc.resolveCredentialExecutionRoute(managed); err == nil || got != 0 {
		t.Fatalf("unhealthy pin fell back to another IP got=%d err=%v", got, err)
	}
}
