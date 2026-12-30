package metric

import (
	"context"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPlanAccountProxies(t *testing.T) {
	proxies := []AccountProxy{{ID: 17}, {ID: 19}, {ID: 23}}
	accounts := []proxyRouteAccount{
		{ID: 5, PlatformCode: "wenxin", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23, Pinned: true}},
		{ID: 1, PlatformCode: "deepseek", Status: "expired", AccountProxyRoute: AccountProxyRoute{ProxyID: 23}},
		{ID: 2, PlatformCode: "deepseek", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23, Pinned: true}},
		{ID: 3, PlatformCode: "deepseek", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23, Pinned: true}},
		{ID: 4, PlatformCode: "doubao", AccountProxyRoute: AccountProxyRoute{ProxyID: 23}},
		{ID: 6, PlatformCode: "wenxin", Busy: true, AccountName: "忙碌", AccountProxyRoute: AccountProxyRoute{ProxyID: 17}},
	}
	result := planAccountProxies(accounts, proxies)
	want := []ProxyPlanItem{
		{AccountID: 2, PlatformCode: "deepseek", Status: "healthy", SourceProxyID: 23, TargetProxyID: 23},
		{AccountID: 3, PlatformCode: "deepseek", Status: "healthy", SourceProxyID: 23, TargetProxyID: 19, Changed: true},
		{AccountID: 1, PlatformCode: "deepseek", Status: "expired", SourceProxyID: 23, TargetProxyID: 17, Changed: true},
		{AccountID: 5, PlatformCode: "wenxin", Status: "healthy", SourceProxyID: 23, TargetProxyID: 23},
		{AccountID: 4, PlatformCode: "doubao", SourceProxyID: 23, TargetProxyID: 19, Changed: true},
	}
	if !reflect.DeepEqual(result.Plan, want) || result.UnchangedCount != 2 {
		t.Fatalf("plan=%+v unchanged=%d", result.Plan, result.UnchangedCount)
	}
	if len(result.Skipped) != 1 || result.Skipped[0] != (ProxySkippedItem{6, "wenxin", "忙碌", "account_busy"}) {
		t.Fatalf("skipped=%+v", result.Skipped)
	}
	for index, before := range []int{1, 0, 5} {
		if load := result.Proxies[index]; load.BeforeCount != before || load.AfterCount != 2 {
			t.Fatalf("load=%+v", load)
		}
	}
}

func TestPlanAccountProxiesPlatformTakesPriorityOverTotal(t *testing.T) {
	accounts := []proxyRouteAccount{
		{ID: 1, PlatformCode: "deepseek", Busy: true, AccountProxyRoute: AccountProxyRoute{ProxyID: 17}},
		{ID: 2, PlatformCode: "doubao", Busy: true, AccountProxyRoute: AccountProxyRoute{ProxyID: 19}},
		{ID: 3, PlatformCode: "doubao", Busy: true, AccountProxyRoute: AccountProxyRoute{ProxyID: 19}},
		{ID: 4, PlatformCode: "deepseek", AccountProxyRoute: AccountProxyRoute{ProxyID: 17, Pinned: true}},
	}
	result := planAccountProxies(accounts, []AccountProxy{{ID: 17}, {ID: 19}})
	if len(result.Plan) != 1 || result.Plan[0].TargetProxyID != 19 || len(result.Skipped) != 3 {
		t.Fatalf("unexpected plan: %+v", result)
	}
}

func newProxyRouteService(t *testing.T) (*Service, sqlmock.Sqlmock) {
	t.Helper()
	conn, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
		_ = conn.Close()
	})
	db, err := gorm.Open(mysql.New(mysql.Config{Conn: conn, SkipInitializeWithVersion: true}), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	return &Service{repo: NewRepository(db)}, mock
}

const routeTenantScope = `FROM platform_accounts AS a .*a.tenant_id = \? AND a.is_public_pool = 0 AND a.deleted_at IS NULL`
const routeRuleScope = `a.platform_code IN \(SELECT platform_code FROM metric_rules WHERE deleted_at IS NULL`
const routeAccountScope = routeTenantScope + ".*" + routeRuleScope
const healthyPoolScope = "FROM `proxy_pool` WHERE .*deleted_at IS NULL AND enabled = 1 AND status = 'healthy' AND \\(expires_at IS NULL OR expires_at > NOW\\(\\)\\)"
const busyScope = `metric_queries q WHERE q.account_id = a.id AND \(q.status = 'running' OR q.dispatch_owner <> ''\).*metric_login_sessions l WHERE l.target_account_id = a.id AND l.status IN \('waiting','scanned'\).*desktop_login_sessions d WHERE d.target_account_id = a.id AND d.mode IN \('relogin','open'\) AND d.status IN \('waiting_credentials','uploaded','validating','confirmation_required'\)`

func expectRouteAssignment(mock sqlmock.Sqlmock, code string, accountID, proxyID int64) {
	rows := sqlmock.NewRows([]string{"proxy_id"})
	if proxyID != 0 {
		rows.AddRow(proxyID)
	}
	mock.ExpectQuery("SELECT `proxy_id` FROM `proxy_assignments` WHERE platform_code = \\? AND account_id = \\?").
		WithArgs(code, accountID).WillReturnRows(rows)
}

func expectRouteOperator(mock sqlmock.Sqlmock, dedicated int) {
	mock.ExpectQuery("SELECT id, proxy_dedicated FROM `organizations` WHERE org_type = 'internal' AND deleted_at IS NULL ORDER BY id ASC").
		WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_dedicated"}).AddRow(7, dedicated))
}

func expectRoutePool(mock sqlmock.Sqlmock, rows *sqlmock.Rows) {
	mock.ExpectQuery("SELECT id, ip, location, status, enabled " + healthyPoolScope + " ORDER BY id ASC").WillReturnRows(rows)
}

func TestListAccountProxyRoutes(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	mock.ExpectBegin()
	expectRouteAssignment(mock, "*tenant-shared*", 7, 23)
	expectRoutePool(mock, sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled"}).
		AddRow(17, "1.2.3.4", "上海", "healthy", 1).AddRow(23, "5.6.7.8", "", "healthy", 1))
	mock.ExpectQuery(`SELECT a.id, COALESCE\(pin.proxy_id, \?\) AS proxy_id, pin.proxy_id IS NOT NULL AS pinned, p.ip AS proxy_ip, p.location AS proxy_location, p.status AS proxy_status `+routeAccountScope).
		WithArgs(23, 23, 7).WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "pinned", "proxy_ip", "proxy_location", "proxy_status"}).
		AddRow(421, 17, true, "1.2.3.4", "上海", "healthy").AddRow(402, 23, false, "5.6.7.8", "", "healthy").
		AddRow(403, 23, true, "5.6.7.8", "", "healthy").AddRow(404, 99, true, "9.9.9.9", "", "failed"))
	mock.ExpectCommit()
	routes, err := svc.ListAccountProxyRoutes(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if routes.DefaultProxyID != 23 || len(routes.Proxies) != 2 || routes.Proxies[0].AccountCount != 1 || routes.Proxies[1].AccountCount != 2 ||
		len(routes.Routes) != 4 || routes.Routes[402].Pinned || routes.Routes[402].ProxyID != 23 || !routes.Routes[421].Pinned ||
		routes.Routes[421].ProxyIP != "1.2.3.4" || routes.Routes[404].ProxyStatus != "failed" {
		t.Fatalf("routes=%+v", routes)
	}
	body, err := json.Marshal(routes)
	if err != nil || strings.Contains(string(body), "password") || strings.Contains(string(body), "username") || !strings.Contains(string(body), `"421":{"proxy_id":17`) {
		t.Fatalf("unsafe or malformed response: %s (%v)", body, err)
	}
}

func TestListAccountProxyRoutesWithoutDefault(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	mock.ExpectBegin()
	expectRouteAssignment(mock, "*tenant-shared*", 7, 0)
	expectRoutePool(mock, sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled"}))
	mock.ExpectQuery(`LEFT JOIN proxy_assignments pin ON pin.platform_code = a.platform_code AND pin.account_id = a.id LEFT JOIN proxy_pool p ON p.id = COALESCE\(pin.proxy_id, \?\) AND p.deleted_at IS NULL`).
		WithArgs(0, 0, 7).WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "pinned", "proxy_ip", "proxy_location", "proxy_status"}).
		AddRow(402, 0, false, nil, nil, nil))
	mock.ExpectCommit()
	routes, err := svc.ListAccountProxyRoutes(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if route, found := routes.Routes[402]; !found || route != (AccountProxyRoute{}) || routes.DefaultProxyID != 0 || routes.Proxies == nil || len(routes.Proxies) != 0 {
		t.Fatalf("expected empty route and proxy array: %+v", routes)
	}
}

func expectRouteLocks(mock sqlmock.Sqlmock, accountID int64, found bool) {
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_query_dispatch_gate` WHERE id = 1 .*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	rows := sqlmock.NewRows([]string{"id"})
	if found {
		rows.AddRow(accountID)
	}
	mock.ExpectQuery(routeTenantScope+`.*a.id = \?.*FOR UPDATE`).WithArgs(7, accountID, 1).WillReturnRows(rows)
}

func expectRouteTarget(mock sqlmock.Sqlmock, proxyID int64, found bool) {
	rows := sqlmock.NewRows([]string{"id"})
	if found {
		rows.AddRow(proxyID)
	}
	mock.ExpectQuery("SELECT `id` "+healthyPoolScope+".*FOR UPDATE").WithArgs(proxyID, 1).WillReturnRows(rows)
}

func expectRouteIdle(mock sqlmock.Sqlmock, accountID int64, busy bool) {
	mock.ExpectQuery(busyScope+`.*FROM platform_accounts AS a WHERE a.id = \? AND \(`+routeRuleScope).WithArgs(accountID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"platform_code", "credential_version", "busy", "pending_queries"}).AddRow("deepseek", 3, busy, 4))
}

type routeDigest struct{}

func (routeDigest) Match(value driver.Value) bool {
	digest, ok := value.(string)
	_, err := hex.DecodeString(digest)
	return ok && len(digest) == 64 && err == nil && digest != strings.Repeat("0", 64)
}

func expectRouteWrite(mock sqlmock.Sqlmock, accountID, proxyID, targetID int64) {
	if proxyID == 0 {
		mock.ExpectExec(`DELETE FROM proxy_assignments WHERE platform_code = \? AND account_id = \?`).
			WithArgs("deepseek", accountID).WillReturnResult(sqlmock.NewResult(0, 1))
	} else {
		mock.ExpectExec(`INSERT INTO proxy_assignments .*'metric admin ui route'\) ON DUPLICATE KEY UPDATE proxy_id = VALUES\(proxy_id\)`).
			WithArgs("deepseek", accountID, proxyID).WillReturnResult(sqlmock.NewResult(0, 1))
	}
	mock.ExpectExec(`UPDATE metric_queries SET proxy_id = \? WHERE account_id = \? AND status = 'pending' AND dispatch_owner = ''`).
		WithArgs(targetID, accountID).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(`UPDATE metric_query_waiters w JOIN metric_queries q ON q.id = w.query_id SET w.proxy_id = \?, w.next_eligible_at = NULL WHERE q.account_id = \? AND q.status = 'pending' AND q.dispatch_owner = ''`).
		WithArgs(targetID, accountID).WillReturnResult(sqlmock.NewResult(0, 1))
}

func expectRouteAudit(mock sqlmock.Sqlmock, accountID, sourceID, targetID int64) *sqlmock.ExpectedExec {
	return mock.ExpectExec("INSERT INTO `metric_account_route_audits` .*NOW\\(\\)").
		WithArgs(accountID, strings.Repeat("0", 64), 3, routeDigest{}, "42", 4, "deepseek", sourceID, targetID, 7)
}

func TestSetAccountProxy(t *testing.T) {
	for _, test := range []struct {
		name                                 string
		pin, shared, request, source, target int64
		audit                                bool
	}{
		{"pin", 0, 23, 19, 23, 19, true},
		{"unpin", 19, 23, 0, 19, 23, true},
		{"pin shared IP", 0, 23, 23, 23, 23, true},
		{"unpin same IP", 23, 23, 0, 23, 23, true},
		{"unchanged pin", 19, 23, 19, 19, 19, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, mock := newProxyRouteService(t)
			expectRouteLocks(mock, 402, true)
			expectRouteOperator(mock, 0)
			if test.request > 0 {
				expectRouteTarget(mock, test.request, true)
			}
			expectRouteIdle(mock, 402, false)
			expectRouteAssignment(mock, "deepseek", 402, test.pin)
			if test.pin == 0 || test.request == 0 {
				expectRouteAssignment(mock, "*tenant-shared*", 7, test.shared)
			}
			if test.request == 0 && test.shared > 0 {
				expectRouteTarget(mock, test.shared, true)
			}
			expectRouteWrite(mock, 402, test.request, test.target)
			if test.audit {
				expectRouteAudit(mock, 402, test.source, test.target).WillReturnResult(sqlmock.NewResult(1, 1))
			}
			mock.ExpectCommit()
			got, err := svc.SetAccountProxy(context.Background(), 7, 402, test.request, 42)
			if err != nil || *got != (AccountProxyChange{true, 402, test.source, test.target, test.request > 0, 2}) {
				t.Fatalf("change=%+v err=%v", got, err)
			}
		})
	}
}

func TestSetAccountProxyRejectsAndRollsBack(t *testing.T) {
	auditErr := errors.New("audit failed")
	for _, want := range []error{ErrNotFound, ErrAccountProxyMode, ErrProxyUnavailable, ErrAccountBusy, auditErr} {
		t.Run(want.Error(), func(t *testing.T) {
			svc, mock := newProxyRouteService(t)
			expectRouteLocks(mock, 402, want != ErrNotFound)
			switch want {
			case ErrNotFound:
			case ErrAccountProxyMode:
				expectRouteOperator(mock, 1)
			default:
				expectRouteOperator(mock, 0)
				expectRouteTarget(mock, 19, want != ErrProxyUnavailable)
				if want != ErrProxyUnavailable {
					expectRouteIdle(mock, 402, want == ErrAccountBusy)
				}
				if want == auditErr {
					expectRouteAssignment(mock, "deepseek", 402, 23)
					expectRouteWrite(mock, 402, 19, 19)
					expectRouteAudit(mock, 402, 23, 19).WillReturnError(auditErr)
				}
			}
			mock.ExpectRollback()
			got, err := svc.SetAccountProxy(context.Background(), 7, 402, 19, 42)
			if got != nil || !errors.Is(err, want) {
				t.Fatalf("change=%+v err=%v, want %v", got, err, want)
			}
		})
	}
}

func TestRebalanceAccountProxies(t *testing.T) {
	for _, test := range []struct {
		name   string
		dryRun bool
	}{
		{"preview", true},
		{"apply skips newly busy account and continues", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, mock := newProxyRouteService(t)
			mock.ExpectBegin()
			expectRouteOperator(mock, 0)
			expectRouteAssignment(mock, "*tenant-shared*", 7, 23)
			expectRoutePool(mock, sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled"}).
				AddRow(17, "1.2.3.4", "上海", "healthy", 1).AddRow(23, "5.6.7.8", "", "healthy", 1))
			mock.ExpectQuery(busyScope+".*"+routeAccountScope).WithArgs(23, 7).
				WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id", "pinned", "platform_code", "account_name", "status", "busy"}).
					AddRow(402, 23, false, "deepseek", "甲", "healthy", false).
					AddRow(403, 23, false, "deepseek", "乙", "healthy", false))
			mock.ExpectCommit()
			if !test.dryRun {
				expectRouteLocks(mock, 402, true)
				expectRouteOperator(mock, 0)
				expectRouteTarget(mock, 17, true)
				expectRouteIdle(mock, 402, true)
				mock.ExpectRollback()
				expectRouteLocks(mock, 403, true)
				expectRouteOperator(mock, 0)
				expectRouteTarget(mock, 23, true)
				expectRouteIdle(mock, 403, false)
				expectRouteAssignment(mock, "deepseek", 403, 0)
				expectRouteAssignment(mock, "*tenant-shared*", 7, 23)
				expectRouteWrite(mock, 403, 23, 23)
				expectRouteAudit(mock, 403, 23, 23).WillReturnResult(sqlmock.NewResult(1, 1))
				mock.ExpectCommit()
			}
			result, err := svc.RebalanceAccountProxies(context.Background(), 7, 42, test.dryRun)
			if err != nil {
				t.Fatal(err)
			}
			if result.DryRun != test.dryRun || result.UnchangedCount != 0 || result.Proxies[1].BeforeCount != 2 {
				t.Fatalf("unexpected response: %+v", result)
			}
			if test.dryRun {
				if result.AppliedCount != 0 || len(result.Skipped) != 0 || len(result.Plan) != 2 || !result.Plan[1].Changed ||
					result.Proxies[0].AfterCount != 1 || result.Proxies[1].AfterCount != 1 {
					t.Fatalf("unexpected preview: %+v", result)
				}
			} else if result.AppliedCount != 1 || len(result.Skipped) != 1 || result.Skipped[0].AccountID != 402 ||
				len(result.Plan) != 1 || result.Plan[0].AccountID != 403 || result.Proxies[0].AfterCount != 0 || result.Proxies[1].AfterCount != 2 {
				t.Fatalf("unexpected applied result: %+v", result)
			}
		})
	}
}

func TestRebalanceAccountProxiesEmptyPool(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	mock.ExpectBegin()
	expectRouteOperator(mock, 0)
	expectRouteAssignment(mock, "*tenant-shared*", 7, 0)
	expectRoutePool(mock, sqlmock.NewRows([]string{"id", "ip", "location", "status", "enabled"}))
	mock.ExpectRollback()
	if _, err := svc.RebalanceAccountProxies(context.Background(), 7, 42, false); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("empty pool: %v", err)
	}
}

func TestSetAccountProxyRejectsUnpinWithoutDefault(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	expectRouteLocks(mock, 402, true)
	expectRouteOperator(mock, 0)
	expectRouteIdle(mock, 402, false)
	expectRouteAssignment(mock, "deepseek", 402, 19)
	expectRouteAssignment(mock, "*tenant-shared*", 7, 0)
	mock.ExpectRollback()
	got, err := svc.SetAccountProxy(context.Background(), 7, 402, 0, 42)
	if got != nil || !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("unpin without default: got=%+v err=%v", got, err)
	}
}

func TestPlanAccountProxiesBalancesWithBusyPlatform(t *testing.T) {
	proxies := []AccountProxy{{ID: 17}, {ID: 19}}
	accounts := []proxyRouteAccount{
		{ID: 1, PlatformCode: "deepseek", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 19}},
		{ID: 2, PlatformCode: "doubao", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 19}},
		{ID: 3, PlatformCode: "wenxin", Status: "healthy", Busy: true, AccountProxyRoute: AccountProxyRoute{ProxyID: 19, Pinned: true}},
		{ID: 4, PlatformCode: "wenxin", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 19}},
	}
	got := planAccountProxies(accounts, proxies)
	if got.Proxies[0].AfterCount != 2 || got.Proxies[1].AfterCount != 2 {
		t.Fatalf("want 2:2 balanced loads, got %+v", got.Proxies)
	}
	for _, item := range got.Plan {
		if item.AccountID == 4 && item.TargetProxyID != 17 {
			t.Fatalf("idle wenxin should spread away from busy wenxin on 19, got %+v", item)
		}
	}
}

func TestVerifyLockedAccountRouteUnchangedRejectsDrift(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	expectRouteOperator(mock, 0)
	expectRouteAssignment(mock, "deepseek", 402, 19)
	if err := verifyLockedAccountRouteUnchanged(svc.repo.db, 7, 402, "deepseek", 23); !errors.Is(err, ErrAccountBusy) {
		t.Fatalf("route drift: got %v, want ErrAccountBusy", err)
	}
}

func TestSetAccountProxyRejectsUnpinToUnhealthyDefault(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	expectRouteLocks(mock, 402, true)
	expectRouteOperator(mock, 0)
	expectRouteIdle(mock, 402, false)
	expectRouteAssignment(mock, "deepseek", 402, 19)
	expectRouteAssignment(mock, "*tenant-shared*", 7, 23)
	expectRouteTarget(mock, 23, false)
	mock.ExpectRollback()
	got, err := svc.SetAccountProxy(context.Background(), 7, 402, 0, 42)
	if got != nil || !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("unpin to unhealthy default: got=%+v err=%v", got, err)
	}
}

func TestPlanAccountProxiesSmoothsResidualTotalSkew(t *testing.T) {
	proxies := []AccountProxy{{ID: 17}, {ID: 19}}
	accounts := []proxyRouteAccount{
		{ID: 1, PlatformCode: "deepseek", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23}},
		{ID: 2, PlatformCode: "deepseek", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23}},
		{ID: 3, PlatformCode: "deepseek", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23}},
		{ID: 4, PlatformCode: "doubao", Status: "healthy", Busy: true, AccountProxyRoute: AccountProxyRoute{ProxyID: 19, Pinned: true}},
		{ID: 5, PlatformCode: "doubao", Status: "healthy", AccountProxyRoute: AccountProxyRoute{ProxyID: 23}},
		{ID: 6, PlatformCode: "wenxin", Status: "healthy", Busy: true, AccountProxyRoute: AccountProxyRoute{ProxyID: 17, Pinned: true}},
	}
	got := planAccountProxies(accounts, proxies)
	if got.Proxies[0].AfterCount != 3 || got.Proxies[1].AfterCount != 3 {
		t.Fatalf("want 3:3 balanced loads, got %+v", got.Proxies)
	}
	for _, item := range got.Plan {
		if item.AccountID == 5 && item.TargetProxyID != 17 {
			t.Fatalf("idle doubao should spread away from busy doubao on 19, got %+v", item)
		}
	}
}
