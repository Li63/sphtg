package proxy

import (
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestAgentPoolReplacementIsAtomicAndDeduplicated(t *testing.T) {
	svc, mock := mockProxyService(t)
	for _, valid := range []bool{false, true} {
		mock.ExpectBegin()
		mock.ExpectQuery("FROM .organizations.*org_type = 'agent'.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
		found := sqlmock.NewRows([]string{"id"})
		if valid {
			found.AddRow(3)
		}
		mock.ExpectQuery("FROM .proxy_pool.*id IN .*deleted_at.*IS NULL FOR UPDATE").WillReturnRows(found)
		if valid {
			mock.ExpectExec("DELETE FROM .agent_proxy_pool.*agent_id = ").WithArgs(7).WillReturnResult(sqlmock.NewResult(0, 2))
			mock.ExpectExec("INSERT INTO .agent_proxy_pool.").WithArgs(7, 3, 12, sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
			mock.ExpectCommit()
		} else {
			mock.ExpectRollback()
		}
		if err := svc.SetAgentProxies(7, []int64{3, 3}, 12); (err == nil) != valid {
			t.Fatalf("valid=%v: %v", valid, err)
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPoolCountsAndDeletion(t *testing.T) {
	svc, mock := mockProxyService(t)
	mock.ExpectQuery("SELECT agent_id, COUNT.*p.deleted_at IS NULL AND p.enabled = 1 AND .*p.expires_at IS NULL OR p.expires_at > NOW.*GROUP BY").
		WithArgs(7, 8).WillReturnRows(sqlmock.NewRows([]string{"agent_id", "total"}).AddRow(7, 2))
	if counts, err := svc.AgentAssignedProxyCounts([]int64{7, 8}); err != nil || counts[7] != 2 || counts[8] != 0 {
		t.Fatalf("counts=%v: %v", counts, err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE .proxy_pool. SET .deleted_at.").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("DELETE FROM .agent_proxy_pool.*proxy_id = ").WithArgs(8).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()
	if err := svc.Delete(8); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPoolEmptyCannotUseGlobalCandidates(t *testing.T) {
	svc, _ := mockProxyService(t)
	for _, ids := range [][]int64{nil, {}} {
		_, shared := svc.AssignSharedInPool("zhihu", 1, 2, ids)
		_, pick := svc.PickSharedProxyInPool("zhihu", 2, nil, ids)
		_, fixed := svc.AssignForTenantInPool(7, ids)
		for _, err := range []error{shared, pick, fixed} {
			if !errors.Is(err, ErrProxyUnavailable) {
				t.Fatalf("unexpected error: %v", err)
			}
		}
	}
	if _, _, err := svc.assignFixedForTenantTx(svc.db, 7, 3, false, []int64{8}); !errors.Is(err, ErrProxyNotEligible) {
		t.Fatal(err)
	}
}

func TestAgentPoolReplacesStaleBindings(t *testing.T) {
	for _, fixed := range []bool{false, true} {
		svc, mock := mockProxyService(t)
		mock.ExpectBegin()
		mock.ExpectQuery("FROM .proxy_pool.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(3).AddRow(8))
		mock.ExpectQuery("FROM .proxy_assignments.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "proxy_id"}).AddRow(20, 3))
		mock.ExpectExec("DELETE FROM .proxy_assignments.").WithArgs(20).WillReturnResult(sqlmock.NewResult(0, 1))
		if !fixed {
			mock.ExpectQuery("FROM .proxy_assignments.*HAVING").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		}
		mock.ExpectQuery("FROM .proxy_pool.*id IN .*FOR UPDATE").WithArgs(StatusHealthy, sqlmock.AnyArg(), 8).
			WillReturnRows(sqlmock.NewRows([]string{"id", "enabled", "status"}).AddRow(8, 1, StatusHealthy))
		mock.ExpectQuery("FROM .proxy_usage_snapshots.").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		mock.ExpectQuery("FROM .proxy_assignments.*GROUP BY").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		if fixed {
			mock.ExpectQuery("COUNT.DISTINCT account_id.*FROM .proxy_assignments.").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		}
		mock.ExpectExec("INSERT INTO .proxy_assignments.").WillReturnResult(sqlmock.NewResult(21, 1))
		mock.ExpectCommit()
		var selected *Proxy
		var err error
		if fixed {
			selected, err = svc.AssignForTenantInPool(7, []int64{8})
		} else {
			selected, err = svc.AssignSharedInPool("zhihu", 7, 2, []int64{8})
		}
		if err != nil || selected == nil || selected.ID != 8 {
			t.Fatalf("fixed=%v selected=%v err=%v", fixed, selected, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentPoolMigrationScope(t *testing.T) {
	svc, mock := mockProxyService(t)
	mock.ExpectQuery("FROM organizations AS enterprise.*LEFT JOIN .*agent_proxy_pool.*p.enabled = 1.*agent.proxy_pool_enabled = 1").WithArgs(7, 8, 9, 10).
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "parent_agent_id", "proxy_id"}).AddRow(7, 12, 3).AddRow(8, 13, nil).AddRow(9, 0, nil))
	scopes, err := svc.migrationPoolScopes(svc.db, []int64{7, 8, 9, 10})
	if err != nil || scopes[8] == nil || scopes[9] != nil || scopes[10] == nil {
		t.Fatalf("scopes=%v err=%v", scopes, err)
	}
	input := planInput([]Assignment{{ID: 1, PlatformCode: "zhihu", AccountID: 11, ProxyID: 1}, {ID: 2, PlatformCode: "zhihu", AccountID: 12, ProxyID: 1}},
		map[int64]accountBindingInfo{11: accountInfo(11, 7, "甲"), 12: accountInfo(12, 8, "乙")}, healthyProxy(2), healthyProxy(3))
	input.AllowedByTenant = scopes
	result := planProxyMigration(input, MigrationRequest{Mode: MigrationModeDrain})
	if result.PlannedCount != 1 || result.SkippedCount != 1 || result.Items[0].TargetProxyID != 3 {
		t.Fatalf("migration: %+v", result)
	}
	input.SourceAssignments = []Assignment{{ID: 3, PlatformCode: TenantSharedPlatformCode, AccountID: 8, ProxyID: 1}}
	if result := planProxyMigration(input, MigrationRequest{Mode: MigrationModeDrain}); result.PlannedCount != 1 {
		t.Fatalf("metric marker should be unaffected: %+v", result)
	}
}

func TestAgentPoolDoesNotBlockMetricFixedRouteAndVerifiesTx(t *testing.T) {
	svc, mock := mockProxyService(t)
	// Fixed-route candidate list stays isolated from self-media agent pool limits.
	mock.ExpectQuery("FROM .proxy_pool.*status = .*enabled = 1").WithArgs(StatusHealthy, sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if candidates, err := svc.ListFixedRouteCandidates(7); err != nil || len(candidates) != 0 {
		t.Fatalf("candidates=%v err=%v", candidates, err)
	}
	// VerifyTenantProxyTx rejects disabled agent pool inside transaction.
	mock.ExpectQuery("FROM .organizations.*FOR UPDATE").WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(9))
	mock.ExpectQuery("FROM .organizations.*FOR UPDATE").WithArgs(9, 1).WillReturnRows(sqlmock.NewRows([]string{"proxy_pool_enabled"}).AddRow(0))
	if err := svc.VerifyTenantProxyTx(svc.db, 7, 8, time.Now()); !errors.Is(err, ErrAgentPoolDisabled) {
		t.Fatalf("disabled pool err=%v", err)
	}
	// VerifyTenantProxyTx rejects unhealthy proxy inside transaction.
	mock.ExpectQuery("FROM .organizations.*FOR UPDATE").WithArgs(7, 1).WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id"}).AddRow(9))
	mock.ExpectQuery("FROM .organizations.*FOR UPDATE").WithArgs(9, 1).WillReturnRows(sqlmock.NewRows([]string{"proxy_pool_enabled"}).AddRow(1))
	mock.ExpectQuery("SELECT count.*FROM .agent_proxy_pool.").WithArgs(9, 8).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("FROM .proxy_pool.*FOR UPDATE").WithArgs(8, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "enabled", "status"}).AddRow(8, 1, StatusFailed))
	if err := svc.VerifyTenantProxyTx(svc.db, 7, 8, time.Now()); !errors.Is(err, ErrProxyUnavailable) {
		t.Fatalf("unhealthy proxy err=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
