package platformaccount

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/yuanxujie/geo-system/internal/domain/platform"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	appcrypto "github.com/yuanxujie/geo-system/internal/pkg/crypto"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestOperatorMetricCandidatesAndHistoricalRedactionMySQL(t *testing.T) {
	dsn := os.Getenv("GEO_TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("set GEO_TEST_MYSQL_DSN to run operator credential integration test")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasTable(&tenant.Organization{}) || !db.Migrator().HasTable(&Account{}) {
		t.Skip("organizations and platform_accounts test schema required")
	}
	cipher, err := appcrypto.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(platform.CookieBundle{Domain: "example.com", Cookies: []platform.Cookie{{Name: "sid", Value: "token"}}})
	if err != nil {
		t.Fatal(err)
	}
	credential, err := cipher.Encrypt(plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		suffix := time.Now().UnixNano()
		operator := &tenant.Organization{Name: "metric-test-operator-" + time.Unix(0, suffix).Format("20060102150405.000000000"), OrgType: "internal"}
		agent := &tenant.Organization{Name: operator.Name + "-agent", OrgType: "agent"}
		enterprise := &tenant.Organization{Name: operator.Name + "-enterprise", OrgType: "enterprise"}
		for _, org := range []*tenant.Organization{operator, agent, enterprise} {
			if err := tx.Create(org).Error; err != nil {
				return err
			}
		}
		rows := []*Account{
			{TenantID: operator.ID, PlatformCode: "doubao", AccountName: "operator-healthy", Status: StatusHealthy, CookiesCipher: credential},
			{TenantID: operator.ID, PlatformCode: "doubao", AccountName: "operator-unknown", Status: StatusUnknown, CookiesCipher: credential},
			{TenantID: operator.ID, PlatformCode: "doubao", AccountName: "operator-empty", Status: StatusHealthy, CookiesCipher: ""},
			{TenantID: agent.ID, PlatformCode: "doubao", AccountName: "agent", Status: StatusHealthy, CookiesCipher: credential},
			{TenantID: enterprise.ID, PlatformCode: "doubao", AccountName: "enterprise", Status: StatusHealthy, CookiesCipher: credential},
			{TenantID: 0, IsPublicPool: 1, PlatformCode: "doubao", AccountName: "legacy-public", Status: StatusHealthy, CookiesCipher: credential},
		}
		for _, row := range rows {
			if err := tx.Create(row).Error; err != nil {
				return err
			}
		}
		svc := NewService(tx, cipher)
		candidates, err := svc.ListOperatorMetricCandidates(operator.ID, "doubao")
		if err != nil || len(candidates) != 1 || candidates[0].ID != rows[0].ID {
			t.Fatalf("operator candidates = %+v, err=%v", candidates, err)
		}
		if _, err := svc.ListOperatorMetricCandidates(agent.ID, "doubao"); err == nil {
			t.Fatal("agent organization accepted as platform operator")
		}
		if account, _, err := svc.GetWithCookiesForMetricExecutionFromOperator(enterprise.ID, rows[0].ID, operator.ID); err != nil || account.ID != rows[0].ID {
			t.Fatalf("operator account not readable by metric execution: account=%+v err=%v", account, err)
		}
		if _, _, err := svc.GetWithCookiesForMetricExecutionFromOperator(enterprise.ID, rows[3].ID, operator.ID); err == nil {
			t.Fatal("agent credential leaked into enterprise metric execution")
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		managed, err := svc.ManagedMetricAccountIDs(ids)
		if err != nil {
			t.Fatal(err)
		}
		if !managed[rows[0].ID] || !managed[rows[5].ID] || managed[rows[3].ID] || managed[rows[4].ID] {
			t.Fatalf("managed account redaction classification = %+v", managed)
		}
		operatorView, err := svc.ManagedMetricAccountIDsForViewer(operator.ID, ids)
		if err != nil {
			t.Fatal(err)
		}
		if operatorView[rows[0].ID] || !operatorView[rows[5].ID] {
			t.Fatalf("operator should retain own evidence while legacy pool stays hidden: %+v", operatorView)
		}
		enterpriseView, err := svc.ManagedMetricAccountIDsForViewer(enterprise.ID, ids)
		if err != nil {
			t.Fatal(err)
		}
		if !enterpriseView[rows[0].ID] || !enterpriseView[rows[5].ID] {
			t.Fatalf("enterprise view exposed a managed credential: %+v", enterpriseView)
		}
		return errRollbackOperatorMetricTest
	}); err != errRollbackOperatorMetricTest {
		t.Fatal(err)
	}
}

var errRollbackOperatorMetricTest = &operatorMetricTestRollback{}

type operatorMetricTestRollback struct{}

func (*operatorMetricTestRollback) Error() string { return "rollback operator metric test" }
