package selfmedia

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/yuanxujie/geo-system/internal/domain/article"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

func expectPoolPolicy(mock sqlmock.Sqlmock, parent int64, enabled int8) {
	mock.ExpectQuery("SELECT enterprise.parent_agent_id, agent.proxy_pool_enabled FROM organizations AS enterprise").
		WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(parent, enabled))
}

func expectPoolIDs(mock sqlmock.Sqlmock, ids ...int64) {
	rows := sqlmock.NewRows([]string{"proxy_id"})
	for _, id := range ids {
		rows.AddRow(id)
	}
	mock.ExpectQuery("FROM .agent_proxy_pool.*p.deleted_at IS NULL AND p.enabled = 1 AND .*p.expires_at IS NULL OR p.expires_at > NOW").WithArgs(9).WillReturnRows(rows)
}

func TestOnlinePublishPolicy(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.proxies = proxy.NewService(svc.db, nil)
	expectPoolPolicy(mock, 0, 0)
	for _, tenantID := range []int64{0, 7} {
		policy, err := svc.OnlinePublishPolicy(tenantID)
		if err != nil || !policy.Allowed || policy.RestrictedToPool {
			t.Fatalf("direct tenant %d: %+v, %v", tenantID, policy, err)
		}
	}
	expectPoolPolicy(mock, 9, 1)
	expectPoolIDs(mock)
	policy, err := svc.OnlinePublishPolicy(7)
	if err != nil || policy.Allowed || policy.Reason != "所属代理商尚未分配可用代理 IP，当前仅支持桌面客户端发布" {
		t.Fatalf("empty pool: %+v, %v", policy, err)
	}
	expectPoolPolicy(mock, 9, 1)
	expectPoolIDs(mock, 3, 8)
	policy, err = svc.OnlinePublishPolicy(7)
	if err != nil || !policy.Allowed || !policy.RestrictedToPool || !slices.Equal(policy.AllowedProxyIDs, []int64{3, 8}) || policy.permits(4) {
		t.Fatalf("assigned: %+v, %v", policy, err)
	}
	svc.proxies.SetNodeMode(true)
	if policy, err := svc.OnlinePublishPolicy(7); err != nil || !policy.Allowed || policy.RestrictedToPool {
		t.Fatalf("node: %+v, %v", policy, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledAgentBlocksOnlineOperations(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.proxies = proxy.NewService(svc.db, nil)
	svc.tenants = tenant.NewService(svc.db)
	expectPoolPolicy(mock, 9, 0)
	url, id, err := svc.resolveCurrentEgress(7, "zhihu", 4)
	if url != "" || id != 0 || !errors.Is(err, ErrOnlinePublishNotAllowed) || err.Error() != "所属代理商未开启平台代理 IP 池，当前仅支持桌面客户端发布" {
		t.Fatalf("egress = %q %d %v", url, id, err)
	}
	expectPoolPolicy(mock, 9, 0)
	if err := svc.ChangeExecutionChannel(7, 1, publish.ExecutionOnline); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatal(err)
	}
	expectPoolPolicy(mock, 9, 0)
	if _, err := svc.CheckHealth(t.Context(), 7, 1); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatal(err)
	}
	expectEnabledTenant(mock)
	expectPoolPolicy(mock, 9, 0)
	if _, err := svc.CreateLoginSession(7, 1, "zhihu", 0); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatal(err)
	}
	expectEnabledTenant(mock)
	expectPoolPolicy(mock, 9, 0)
	if _, err := svc.CreateManualBrowserSession(7, 1, 2); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatal(err)
	}
	expectPoolPolicy(mock, 9, 0)
	if _, err := svc.DryRunAccountPublish(t.Context(), DryRunInput{TenantID: 7, AccountID: 1, ArticleID: 2}); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatal(err)
	}
	expectPoolPolicy(mock, 9, 0)
	if _, err := svc.AccountConfigOptions(t.Context(), 7, 1, AccountConfigOptionsInput{Field: "city_code"}); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatal(err)
	}
	expectPoolPolicy(mock, 9, 0)
	if displays := svc.AccountProxyDisplays(7, []platformaccount.Account{{ID: 1}}); displays != nil {
		t.Fatal(displays)
	}
	expectPoolPolicy(mock, 9, 0)
	if url, id, err := svc.DesktopValidationFallbackRoute(7, "zhihu", 0, nil); !errors.Is(err, ErrOnlinePublishNotAllowed) || url != "" || id != 0 {
		t.Fatalf("fallback = %q %d %v", url, id, err)
	}
	expectPoolPolicy(mock, 9, 0)
	if svc.DesktopDirectRouteAllowed(7) {
		t.Fatal("unexpected direct route")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func expectEnabledTenant(mock sqlmock.Sqlmock) {
	mock.ExpectQuery("FROM .organizations.").WillReturnRows(sqlmock.NewRows([]string{"id", "selfmedia_enabled", "cert_status"}).AddRow(7, 1, tenant.CertStatusVerified))
}

func TestAgentPoolDispatchAndRetry(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.tenants = tenant.NewService(svc.db)
	svc.articles = article.NewService(svc.db)
	in := DispatchInput{TenantID: 7, ArticleID: 3, AccountIDs: []int64{8}}
	for _, channel := range []string{"", publish.ExecutionOnline} {
		in.ExecutionChannel = channel
		expectEnabledTenant(mock)
		expectEnabledTenant(mock)
		expectPoolPolicy(mock, 9, 0)
		if _, err := svc.Dispatch(in); !errors.Is(err, ErrOnlinePublishNotAllowed) {
			t.Fatalf("channel=%q: %v", channel, err)
		}
	}
	in.ExecutionChannel = publish.ExecutionDesktop
	expectEnabledTenant(mock)
	expectEnabledTenant(mock)
	articleErr := errors.New("desktop reached article validation")
	mock.ExpectQuery("FROM .articles.").WillReturnError(articleErr)
	if _, err := svc.Dispatch(in); !errors.Is(err, articleErr) {
		t.Fatalf("desktop: %v", err)
	}
	mock.ExpectQuery("FROM .selfmedia_acceptance_attempts.").WillReturnRows(sqlmock.NewRows([]string{"count(*)"}).AddRow(0))
	mock.ExpectQuery("FROM .publish_records.").WillReturnRows(sqlmock.NewRows([]string{"id", "execution_channel"}).AddRow(2, publish.ExecutionOnline))
	expectPoolPolicy(mock, 9, 0)
	if err := svc.RetryRecord(7, 2); !errors.Is(err, ErrOnlinePublishNotAllowed) {
		t.Fatalf("retry: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPoolRevokedBeforeCheckpoint(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	expectPoolPolicy(mock, 9, 1)
	expectPoolIDs(mock, 3)
	locked := int64(8)
	var latch finalSubmitLatch
	err := latch.checkpoint(func() error { return svc.checkOnlineRoute(7, &locked) })
	if !errors.Is(err, ErrOnlinePublishNotAllowed) || latch.checkpointed() || classifyErr(latch.checkpointRefusal()) != "online_publish_disabled" {
		t.Fatalf("unexpected submit decision: %v", err)
	}
	if !errors.Is(resolvePublishFailure(&latch, ErrProxyUnavailable), ErrOnlinePublishNotAllowed) {
		t.Fatal("publisher error masked policy refusal")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAgentPoolFallbackRechecksAssignment(t *testing.T) {
	for _, revoked := range []bool{false, true} {
		svc, mock := onlineRolloutMockService(t)
		svc.proxies = proxy.NewService(svc.db, nil)
		expectPoolPolicy(mock, 9, 1)
		expectPoolIDs(mock, 3, 8)
		mock.ExpectQuery("SELECT .*proxy_dedicated.* FROM .organizations.").WillReturnRows(sqlmock.NewRows([]string{"proxy_dedicated"}).AddRow(0))
		mock.ExpectBegin()
		mock.ExpectQuery("FROM .proxy_pool.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(8))
		mock.ExpectQuery("FROM .proxy_assignments.*HAVING").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		mock.ExpectQuery("FROM .proxy_pool.*id IN .*id NOT IN .*FOR UPDATE").WithArgs(proxy.StatusHealthy, sqlmock.AnyArg(), 3, 8, 3).
			WillReturnRows(sqlmock.NewRows([]string{"id", "enabled", "status"}).AddRow(8, 1, proxy.StatusHealthy))
		mock.ExpectQuery("FROM .proxy_usage_snapshots.").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		mock.ExpectQuery("FROM .proxy_assignments.*GROUP BY").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
		mock.ExpectCommit()
		expectPoolPolicy(mock, 9, 1)
		if revoked {
			expectPoolIDs(mock, 3)
		} else {
			expectPoolIDs(mock, 3, 8)
			mock.ExpectQuery("FROM .proxy_pool.").WillReturnRows(sqlmock.NewRows([]string{"id", "enabled", "status", "protocol", "ip", "port"}).AddRow(8, 1, proxy.StatusHealthy, "http", "192.0.2.8", 8080))
		}
		url, id, err := svc.DesktopValidationFallbackRoute(7, "zhihu", 0, []int64{3})
		if revoked && (!errors.Is(err, ErrOnlinePublishNotAllowed) || url != "" || id != 0) {
			t.Fatalf("revoked fallback = %q %d %v", url, id, err)
		}
		if !revoked && (err != nil || id != 8 || url != "http://192.0.2.8:8080") {
			t.Fatalf("fallback = %q %d %v", url, id, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentEgressFailsWithoutHealthyIP(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	svc.proxies = proxy.NewService(svc.db, nil)
	expectPoolPolicy(mock, 9, 1)
	expectPoolIDs(mock, 8)
	mock.ExpectQuery("SELECT .*proxy_dedicated.* FROM .organizations.").WillReturnRows(sqlmock.NewRows([]string{"proxy_dedicated"}).AddRow(0))
	mock.ExpectBegin()
	mock.ExpectQuery("FROM .proxy_pool.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(8))
	mock.ExpectQuery("FROM .proxy_assignments.*HAVING").WillReturnRows(sqlmock.NewRows([]string{"proxy_id"}))
	mock.ExpectQuery("FROM .proxy_pool.*id IN .*FOR UPDATE").WithArgs(proxy.StatusHealthy, sqlmock.AnyArg(), 8).WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectCommit()
	if url, id, err := svc.resolveCurrentEgress(7, "zhihu", 0); !errors.Is(err, ErrProxyUnavailable) || url != "" || id != 0 {
		t.Fatalf("egress = %q %d %v", url, id, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestDisabledAgentFailsPendingOnlineWithoutClaim(t *testing.T) {
	svc, mock := onlineRolloutMockService(t)
	for _, code := range []string{"zhihu", taojianghuCode} {
		rec := publish.Record{ID: 42, TenantID: 7, PlatformCode: code, Status: publish.StatusPending, ExecutionChannel: publish.ExecutionOnline}
		expectPoolPolicy(mock, 9, 0)
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE .publish_records.*execution_channel = .*final_submit_started_at IS NULL").
			WithArgs("线上发布已停用", "online_publish_disabled", proxy.ErrAgentPoolDisabled.Error(), publish.StatusFailed, sqlmock.AnyArg(), rec.ID, rec.TenantID, publish.StatusPending, publish.ExecutionOnline).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		if svc.claimPublishRecord(rec) {
			t.Fatal("claimed blocked record")
		}
		now := time.Now()
		rec.FinalSubmitStartedAt = &now
		if svc.claimPublishRecord(rec) {
			t.Fatal("claimed checkpointed record")
		}
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
