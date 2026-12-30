package metric

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/proxy"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
	"github.com/yuanxujie/geo-system/internal/pkg/crypto"
)

func TestExecutionChannelForTenant(t *testing.T) {
	for _, test := range []struct {
		name, source, channel   string
		parent                  int64
		enabled, assigned, node bool
	}{
		{"direct", "tenant", "online", 0, false, false, false},
		{"platform", "platform", "online", 9, false, false, false},
		{"node", "tenant", "online", 9, false, false, true},
		{"disabled", "tenant", "desktop", 9, false, false, false},
		{"empty", "tenant", "desktop", 9, true, false, false},
		{"assigned", "tenant", "online", 9, true, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, mock := newProxyRouteService(t)
			svc.tenants = tenant.NewService(svc.repo.db)
			svc.proxySvc = proxy.NewService(svc.repo.db, nil)
			svc.proxySvc.SetNodeMode(test.node)
			mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"id", "parent_agent_id", "metric_account_source", "org_type"}).AddRow(7, test.parent, test.source, "enterprise"))
			if !test.node && test.parent > 0 && test.source == "tenant" {
				mock.ExpectQuery("enterprise.parent_agent_id, agent.proxy_pool_enabled").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(test.parent, boolToInt8(test.enabled)))
				if test.enabled {
					rows := sqlmock.NewRows([]string{"proxy_id"})
					if test.assigned {
						rows.AddRow(42)
					}
					mock.ExpectQuery("JOIN proxy_pool p").WillReturnRows(rows)
				}
			}
			channel, reason, err := svc.ExecutionChannelForTenant(7)
			if err != nil || channel != test.channel || (reason != "") != (channel == "desktop") {
				t.Fatalf("channel=%s reason=%q err=%v", channel, reason, err)
			}
		})
	}
}

func expectDesktopFailClosed(mock sqlmock.Sqlmock, leaseStatus, queryStatus, reason string, total, terminal int) {
	mock.ExpectExec("UPDATE `metric_desktop_leases`").WithArgs(leaseStatus, sqlmock.AnyArg(), "lease").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("FROM `metric_tasks` .*FOR UPDATE").WithArgs(5, 7, "desktop", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(5, "running"))
	mock.ExpectExec("UPDATE `metric_queries` SET .* WHERE id = .* AND task_id = .* AND tenant_id = .* AND status = ").
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), reason, queryStatus, 11, 5, 7, "running").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("FROM `metric_queries` WHERE task_id = ").
		WillReturnRows(sqlmock.NewRows([]string{"total", "terminal", "done"}).AddRow(total, terminal, 0))
	mock.ExpectExec("UPDATE `metric_tasks` SET").WillReturnResult(sqlmock.NewResult(0, 1))
}

func desktopTestCredential(t *testing.T, svc *Service) string {
	t.Helper()
	cipher, err := crypto.New(strings.Repeat("33", 32))
	if err != nil {
		t.Fatal(err)
	}
	svc.accountsSvc = platformaccount.NewService(svc.repo.db, cipher)
	credential, err := cipher.Encrypt([]byte(`{"cookies":[{"name":"sid","value":"ok"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	return credential
}

func TestDesktopStartRechecksDraftChannel(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	credential := desktopTestCredential(t, svc)
	svc.tenants = tenant.NewService(svc.repo.db)
	svc.proxySvc = proxy.NewService(svc.repo.db, nil)
	expectOrg := func() {
		mock.ExpectQuery("FROM `organizations`").WillReturnRows(sqlmock.NewRows([]string{"id", "org_type", "metric_enabled", "cert_status", "parent_agent_id", "metric_account_source"}).AddRow(7, "enterprise", 1, "verified", 9, "tenant"))
	}
	mock.ExpectQuery("FROM `metric_tasks`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "status", "execution_channel", "platforms"}).AddRow(5, 7, "pending", "online", "doubao"))
	expectOrg()
	expectOrg()
	mock.ExpectQuery("FROM `metric_questions`").WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "tenant_id", "question"}).AddRow(23, 5, 7, "哪家好？"))
	expectOrg()
	mock.ExpectQuery("enterprise.parent_agent_id").WillReturnRows(sqlmock.NewRows([]string{"parent_agent_id", "proxy_pool_enabled"}).AddRow(9, 0))
	mock.ExpectQuery("FROM `platform_accounts`").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "status", "cookies_cipher"}).AddRow(8, 7, "doubao", "healthy", credential))
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_tasks` .*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "status"}).AddRow(5, 7, "pending"))
	mock.ExpectExec("UPDATE `metric_tasks` SET `execution_channel`").WithArgs("desktop", "doubao", 1, TaskStageAsking, "queued", sqlmock.AnyArg(), 5, 7, "pending").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("FROM `platform_accounts` .*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id"}).AddRow(8, 7))
	mock.ExpectExec("INSERT INTO `metric_queries`").WillReturnResult(sqlmock.NewResult(11, 1))
	mock.ExpectCommit()
	if err := svc.StartTask(context.Background(), 7, 5); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopClaimReclaimsExpiredQuery(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	credential := desktopTestCredential(t, svc)
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_desktop_leases` .*lease_expires_at <= .*FOR UPDATE").WithArgs(sqlmock.AnyArg(), 7, 50).
		WillReturnRows(sqlmock.NewRows([]string{"id", "query_id", "task_id", "tenant_id"}).AddRow("lease", 11, 5, 7))
	expectDesktopFailClosed(mock, "expired", QueryStatusFailed, "desktop_lease_expired", 2, 1)
	mock.ExpectQuery(`FROM metric_queries AS q .*JOIN metric_rules AS r .*r.enabled = 1.*t.execution_channel = .*a.is_public_pool = 0.*a.created_by = .*q.platform_code IN .*FOR UPDATE SKIP LOCKED`).
		WithArgs(7, "pending", "desktop", "queued", "running", sqlmock.AnyArg(), platformaccount.StatusHealthy, platformaccount.StatusUnknown, 13, "doubao", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "question_id", "platform_code", "account_id"}).AddRow(11, 5, 23, "doubao", 8))
	mock.ExpectQuery("FROM `platform_accounts` .*is_public_pool = 0").WithArgs(8, 7, "doubao", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "platform_code", "cookies_cipher"}).AddRow(8, 7, "doubao", credential))
	mock.ExpectQuery("FROM `metric_rules`").WillReturnRows(sqlmock.NewRows([]string{"platform_code", "enabled"}).AddRow("doubao", 1))
	mock.ExpectQuery("FROM `metric_questions`").WillReturnRows(sqlmock.NewRows([]string{"id", "question"}).AddRow(23, "哪家好？"))
	mock.ExpectQuery("FROM `metric_tasks`").WillReturnRows(sqlmock.NewRows([]string{"id", "status", "brand_name", "brand_aliases"}).AddRow(5, "queued", "品牌", []byte(`["别名"]`)))
	mock.ExpectExec("INSERT INTO `metric_desktop_leases`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `metric_queries`").WithArgs(sqlmock.AnyArg(), "running", 11).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("UPDATE `metric_tasks`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	claim, err := svc.ClaimMemberDesktopQuery(context.Background(), 7, 13, "device", "rev", []string{"doubao"})
	if err != nil {
		t.Fatal(err)
	}
	if claim == nil || len(claim.LeaseID) != 48 || claim.QueryID != 11 || claim.Question != "哪家好？" || claim.CookieBundle.Cookies[0].Value != "ok" || claim.Rule.PlatformCode != "doubao" || strings.Join(claim.BrandNames, ",") != "品牌,别名" || time.Until(claim.LeaseExpiresAt) < 4*time.Minute {
		t.Fatal("incomplete desktop claim")
	}
}

func expectDesktopLease(mock sqlmock.Sqlmock, taskStatus string, expiry time.Time) {
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_desktop_leases` .*device_id = .*query_id = .*status = 'active'.*FOR UPDATE").WithArgs("lease", 7, "device", 11, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "tenant_id", "query_id", "lease_expires_at"}).AddRow("lease", 5, 7, 11, expiry))
	mock.ExpectQuery("FROM `metric_tasks` .*FOR UPDATE").WithArgs(5, 7, "desktop", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "brand_name"}).AddRow(5, taskStatus, "企来客"))
	mock.ExpectQuery("FROM `metric_queries` .*FOR UPDATE").WithArgs(11, 7, 5, "running", 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "screenshot_path"}).AddRow(11, "task-5/11.png"))
}

func TestDesktopLeaseLifecycle(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	ctx := context.Background()
	expectDesktopLease(mock, "running", time.Now().Add(-time.Second))
	mock.ExpectRollback()
	if err := svc.ReleaseDesktopQuery(ctx, 7, "device", 11, "lease", ""); !errors.Is(err, ErrDesktopLeaseLost) {
		t.Fatalf("expired lease: %v", err)
	}
	expectDesktopLease(mock, "running", time.Now().Add(time.Minute))
	mock.ExpectExec("UPDATE `metric_desktop_leases` SET `lease_expires_at`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	cancelled, expiry, err := svc.RenewDesktopLease(ctx, 7, "device", 11, "lease")
	if err != nil || cancelled || time.Until(expiry) < 4*time.Minute {
		t.Fatalf("renew: %v %v %v", cancelled, expiry, err)
	}
	expectDesktopLease(mock, "running", expiry)
	expectDesktopFailClosed(mock, "released", QueryStatusFailed, "desktop_stopped", 2, 1)
	mock.ExpectCommit()
	if err := svc.ReleaseDesktopQuery(ctx, 7, "device", 11, "lease", "shutdown"); err != nil {
		t.Fatal(err)
	}
	expectDesktopLease(mock, "cancelled", expiry)
	expectDesktopFailClosed(mock, "cancelled", QueryStatusSkipped, "task_cancelled", 2, 1)
	mock.ExpectCommit()
	cancelled, _, err = svc.RenewDesktopLease(ctx, 7, "device", 11, "lease")
	if err != nil || !cancelled {
		t.Fatalf("cancelled: %v %v", cancelled, err)
	}
}

func TestDesktopScreenshot(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	svc.shotRoot = t.TempDir()
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	expectDesktopLease(mock, "running", time.Now().Add(time.Minute))
	mock.ExpectExec("UPDATE `metric_queries` SET `screenshot_path`").WithArgs("task-5/11.png", 11).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	path, err := svc.SaveDesktopQueryScreenshot(context.Background(), 7, "device", 11, "lease", data.Bytes())
	if err != nil || path != "task-5/11.png" {
		t.Fatalf("path=%q err=%v", path, err)
	}
	stored, err := os.ReadFile(filepath.Join(svc.shotRoot, path))
	if err != nil || !bytes.Equal(stored, data.Bytes()) {
		t.Fatalf("screenshot mismatch: %v", err)
	}
}

func TestDesktopCompleteTriggersAnalysisAfterCommit(t *testing.T) {
	for _, test := range []struct {
		name, status, leaseStatus, taskStatus string
		terminal, hit, rank                   int
		commitFails                           bool
	}{
		{"partial", "done", "completed", "running", 1, 1, 3, false},
		{"last", "done", "completed", "analyzing", 2, 1, 3, false},
		{"failed-last", "failed", "failed", "analyzing", 2, 0, 0, false},
		{"rollback", "done", "completed", "analyzing", 2, 1, 3, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, mock := newProxyRouteService(t)
			var triggered []int64
			svc.desktopAnalysis = func(taskID int64) { triggered = append(triggered, taskID) }
			expectDesktopLease(mock, "running", time.Now().Add(time.Minute))
			input := DesktopQueryCompleteInput{LeaseID: "lease", Status: test.status, ResponseText: "推荐企来客", DurationMs: 150, ShareURL: "https://example.org/share", Citations: []prober.Citation{{Link: "https://example.org", Title: "来源"}}}
			if test.status == "failed" {
				input.ErrorCode, input.ErrorMessage = "timeout", "超时"
			}
			mock.ExpectExec("UPDATE `metric_queries` SET `citations`.*`mentioned_brand`.*`status`").
				WithArgs([]byte(citationJSON(input.Citations)), sqlmock.AnyArg(), 150, input.ErrorMessage, input.ErrorCode, test.rank, test.hit, input.ResponseText, "natural", "task-5/11.png", input.ShareURL, test.status, 11).WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("UPDATE `metric_desktop_leases`").WithArgs(test.leaseStatus, sqlmock.AnyArg(), "lease").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery("COUNT.*AS terminal.*FROM `metric_queries`").WithArgs("done", "failed", "skipped", "done", 5).
				WillReturnRows(sqlmock.NewRows([]string{"total", "terminal"}).AddRow(2, test.terminal))
			update := mock.ExpectExec("UPDATE `metric_tasks` SET `progress`")
			if test.terminal == 2 {
				update.WithArgs(92, TaskStageAnalyzing, "analyzing", sqlmock.AnyArg(), 5)
			} else {
				update.WithArgs(50, sqlmock.AnyArg(), 5)
			}
			update.WillReturnResult(sqlmock.NewResult(0, 1))
			commit := mock.ExpectCommit()
			if test.commitFails {
				commit.WillReturnError(errors.New("commit failed"))
			}
			status, err := svc.CompleteDesktopQuery(context.Background(), 7, "device", 11, input)
			if (err != nil) != test.commitFails || (err == nil && status != test.taskStatus) {
				t.Fatalf("status=%s err=%v", status, err)
			}
			wantTrigger := !test.commitFails && test.terminal == 2
			if (wantTrigger && (len(triggered) != 1 || triggered[0] != 5)) || (!wantTrigger && len(triggered) != 0) {
				t.Fatalf("analysis tasks = %v", triggered)
			}
		})
	}
}

func TestDesktopCompleteRejectsUnboundScreenshotAndReplay(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	input := DesktopQueryCompleteInput{LeaseID: "lease", Status: "done", ResponseText: "回答", ScreenshotPath: "task-6/11.png"}
	expectDesktopLease(mock, "running", time.Now().Add(time.Minute))
	mock.ExpectRollback()
	if _, err := svc.CompleteDesktopQuery(context.Background(), 7, "device", 11, input); !errors.Is(err, ErrDesktopInput) {
		t.Fatalf("unbound screenshot: %v", err)
	}
	input.ScreenshotPath = ""
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_desktop_leases` .*status = 'active'.*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectRollback()
	if _, err := svc.CompleteDesktopQuery(context.Background(), 7, "device", 11, input); !errors.Is(err, ErrDesktopLeaseLost) {
		t.Fatalf("replay: %v", err)
	}
}

func TestDesktopAnalysisRecoveryOnlyForClaimedTask(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	var started []int64
	svc.desktopAnalysis = func(taskID int64) { started = append(started, taskID) }
	mock.ExpectQuery("SELECT `id` FROM `metric_tasks` .*execution_channel = .*updated_at <").WithArgs("desktop", "analyzing", sqlmock.AnyArg(), 20).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5).AddRow(6))
	for _, affected := range []int64{0, 1} {
		mock.ExpectBegin()
		mock.ExpectExec("UPDATE `metric_tasks` SET `updated_at`.*execution_channel = .*updated_at <").WithArgs(sqlmock.AnyArg(), "desktop", "analyzing", sqlmock.AnyArg(), 5+affected).WillReturnResult(sqlmock.NewResult(0, affected))
		mock.ExpectCommit()
	}
	svc.recoverDesktopAnalyses(context.Background())
	if len(started) != 1 || started[0] != 6 {
		t.Fatalf("recovered tasks: %v", started)
	}
}

func TestDesktopAnalysisBuildsReport(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	log := zap.NewNop()
	analyzer := NewAnalyzer(svc.repo, nil, nil, nil, log)
	scheduler := NewScheduler(svc.repo, nil, nil, nil, nil, nil, nil, analyzer, "", log)
	scheduler.SetService(svc)
	mock.ExpectQuery("FROM `metric_tasks`").WithArgs(5, 1).WillReturnRows(sqlmock.NewRows([]string{"id", "tenant_id", "status", "brand_name", "execution_channel", "eval_kind"}).AddRow(5, 7, "analyzing", "企来客", "desktop", "unbranded"))
	mock.ExpectQuery("FROM `metric_queries`").WillReturnRows(sqlmock.NewRows([]string{"id", "task_id", "platform_code", "status", "response_text", "mentioned_brand", "mention_rank"}).AddRow(11, 5, "doubao", "done", "推荐企来客", 1, 3))
	mock.ExpectQuery("FROM `metric_query_waiters`").WillReturnRows(sqlmock.NewRows([]string{"query_id"}))
	mock.ExpectQuery("FROM `metric_query_insights`").WillReturnRows(sqlmock.NewRows([]string{"query_id"}))
	mock.ExpectQuery("FROM `metric_reports`").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO `metric_reports` .*`summary_md`").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `metric_tasks` SET `overall_score`").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	mock.ExpectQuery("FROM `metric_tasks`").WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).AddRow(5, "analyzing"))
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `metric_tasks` SET `completed_at`").WithArgs(sqlmock.AnyArg(), 100, TaskStageDone, "done", sqlmock.AnyArg(), 5, "analyzing").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	svc.desktopAnalysis(5)
	scheduler.wg.Wait()
}

func TestDesktopQueriesExcludedFromOnlineDispatch(t *testing.T) {
	svc, mock := newProxyRouteService(t)
	ctx := context.Background()
	mock.ExpectQuery("JOIN metric_tasks AS t .*t.execution_channel = 'online'").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	if heads, err := svc.repo.ListDispatchHeads(ctx, 10); err != nil || len(heads) != 0 {
		t.Fatalf("heads=%v err=%v", heads, err)
	}
	mock.ExpectBegin()
	mock.ExpectExec("UPDATE `metric_tasks` .*execution_channel = ").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	if claimed, err := svc.repo.ClaimQueuedTask(ctx, 5); err != nil || claimed {
		t.Fatalf("legacy claim=%v err=%v", claimed, err)
	}
	mock.ExpectBegin()
	mock.ExpectQuery("FROM `metric_query_dispatch_gate` .*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery("FROM `metric_queries`").WillReturnRows(sqlmock.NewRows([]string{"id", "task_id"}).AddRow(11, 5))
	mock.ExpectQuery("FROM `metric_tasks` .*FOR UPDATE").WillReturnRows(sqlmock.NewRows([]string{"id", "status", "execution_channel"}).AddRow(5, "queued", "desktop"))
	mock.ExpectCommit()
	claim, err := svc.repo.TryClaimQuery(ctx, 11, 8, 0, "online-worker", QueryDispatchLimits{Global: 4, Tenant: 2, Proxy: 1})
	if err != nil || claim.Claimed {
		t.Fatalf("claim=%v err=%v", claim, err)
	}
}
