package metric

import (
	"strings"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/tenant"
)

func TestPickAccountFromStrictSourceAndStatus(t *testing.T) {
	accounts := []platformaccount.Account{
		{ID: 1, TenantID: 7, IsPublicPool: 0, Status: platformaccount.StatusHealthy},
		{ID: 2, TenantID: 7, IsPublicPool: 0, Status: platformaccount.StatusExpired},
		{ID: 3, TenantID: 0, IsPublicPool: 1, Status: platformaccount.StatusUnknown},
		{ID: 4, TenantID: 0, IsPublicPool: 1, Status: platformaccount.StatusBanned},
		{ID: 5, TenantID: 8, IsPublicPool: 0, Status: platformaccount.StatusHealthy},
	}

	private := pickAccountFrom(accounts, 7, false, nil)
	if private == nil || private.ID != 1 {
		t.Fatalf("private selection = %+v, want tenant account 1", private)
	}
	public := pickAccountFrom(accounts, 7, true, nil)
	if public == nil || public.ID != 3 {
		t.Fatalf("public selection = %+v, want public account 3", public)
	}
	if got := pickAccountFrom(accounts, 7, true, map[int64]bool{3: true}); got != nil {
		t.Fatalf("excluded public candidate should not cross source or use banned fallback: %+v", got)
	}
}

func TestPickOperatorAccountFromRequiresInternalOwnerAndHealthy(t *testing.T) {
	accounts := []platformaccount.Account{
		{ID: 1, TenantID: 7, Status: platformaccount.StatusHealthy},
		{ID: 2, TenantID: 0, IsPublicPool: 1, Status: platformaccount.StatusHealthy},
		{ID: 3, TenantID: 42, Status: platformaccount.StatusUnknown},
		{ID: 4, TenantID: 42, Status: platformaccount.StatusExpired},
		{ID: 5, TenantID: 42, Status: platformaccount.StatusBanned},
		{ID: 6, TenantID: 42, Status: platformaccount.StatusHealthy},
		{ID: 7, TenantID: 42, Status: platformaccount.StatusHealthy},
	}
	for i := 0; i < 30; i++ {
		got := pickOperatorAccountFrom(accounts, 42, nil)
		if got == nil || (got.ID != 6 && got.ID != 7) {
			t.Fatalf("operator selection = %+v, want one healthy internal account", got)
		}
	}
	got := pickOperatorAccountFrom(accounts, 42, map[int64]bool{6: true})
	if got == nil || got.ID != 7 {
		t.Fatalf("operator selection after exclude = %+v, want account 7", got)
	}
	if got := pickOperatorAccountFrom(accounts, 42, map[int64]bool{6: true, 7: true}); got != nil {
		t.Fatalf("all healthy operator accounts excluded = %+v, want none", got)
	}
}

func TestOperatorSelectionStaysOneAccountPerPlatformForAllQuestions(t *testing.T) {
	candidates := map[string][]platformaccount.Account{
		"doubao": {
			{ID: 11, TenantID: 42, Status: platformaccount.StatusHealthy},
			{ID: 12, TenantID: 42, Status: platformaccount.StatusHealthy},
		},
	}
	selected := selectOperatorAccountsByPlatform([]string{"doubao"}, candidates, 42)
	if selected["doubao"] == nil {
		t.Fatal("operator platform not selected")
	}
	queries := make([]*Query, 0, 3)
	for questionID := int64(1); questionID <= 3; questionID++ {
		queries = append(queries, &Query{QuestionID: questionID, PlatformCode: "doubao", AccountID: selected["doubao"].ID, Status: QueryStatusPending})
	}
	for _, q := range queries {
		if q.AccountID != selected["doubao"].ID {
			t.Fatalf("question %d selected different account %d", q.QuestionID, q.AccountID)
		}
	}
	if units, err := metricChargeUnits(tenant.MetricAccountSourcePlatform, queries); err != nil || units != 3 {
		t.Fatalf("three questions using one account: units=%d err=%v", units, err)
	}
}

func TestManagedHistoryRedactionDoesNotDependOnCurrentSource(t *testing.T) {
	// Both legacy public-pool and new GEO checkup account IDs are classified by
	// persisted owner. The tenant's current mode is intentionally absent here.
	managedIDs := map[int64]bool{101: true, 202: true}
	for _, accountID := range []int64{101, 202} {
		q := &Query{
			AccountID: accountID, ProxyID: 9, ScreenshotPath: "task/shot.png",
			ShareURL: "https://platform.example/share", DebugBundleAvailable: true,
		}
		redactManagedMetricQuery(q, managedIDs)
		if q.AccountID != 0 || q.ProxyID != 0 || q.ScreenshotPath != "" || q.ShareURL != "" || q.DebugBundleAvailable {
			t.Fatalf("managed history account %d leaked: %+v", accountID, q)
		}
	}
	private := &Query{AccountID: 303, ProxyID: 8, ScreenshotPath: "private.png"}
	redactManagedMetricQuery(private, managedIDs)
	if private.AccountID != 303 || private.ProxyID != 8 || private.ScreenshotPath != "private.png" {
		t.Fatalf("private query unexpectedly redacted: %+v", private)
	}
}

func TestUniquePlatformCodes(t *testing.T) {
	got := uniquePlatformCodes([]string{"doubao", " deepseek ", "doubao", "", "deepseek"})
	if len(got) != 2 || got[0] != "doubao" || got[1] != "deepseek" {
		t.Fatalf("uniquePlatformCodes() = %#v", got)
	}
}

func TestValidateMetricAvailabilityAllowsPartialRunsForBothSources(t *testing.T) {
	tests := []struct {
		name      string
		source    string
		available int
		selected  int
		wantErr   string
	}{
		{name: "tenant full", source: tenant.MetricAccountSourceTenant, available: 2, selected: 2},
		{name: "tenant partial allowed", source: tenant.MetricAccountSourceTenant, available: 1, selected: 2},
		{name: "tenant empty rejected", source: tenant.MetricAccountSourceTenant, available: 0, selected: 2, wantErr: "未启动且未扣费"},
		{name: "platform full", source: tenant.MetricAccountSourcePlatform, available: 2, selected: 2},
		{name: "platform partial allowed", source: tenant.MetricAccountSourcePlatform, available: 1, selected: 2},
		{name: "platform empty rejected", source: tenant.MetricAccountSourcePlatform, available: 0, selected: 2, wantErr: "均没有可用"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateMetricAvailability(tt.source, tt.available, tt.selected)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
			}
		})
	}
}

func TestMetricChargeUnits(t *testing.T) {
	queries := make([]*Query, 0, 40)
	for questionID := int64(1); questionID <= 10; questionID++ {
		for _, accountID := range []int64{101, 102, 103} {
			queries = append(queries, &Query{
				QuestionID: questionID, AccountID: accountID, Status: QueryStatusPending,
			})
		}
		// Historical skipped rows remain non-billable even though new starts omit them.
		queries = append(queries, &Query{
			QuestionID: questionID, AccountID: 0, Status: QueryStatusSkipped,
		})
	}

	got, err := metricChargeUnits(tenant.MetricAccountSourceTenant, queries)
	if err != nil || got != 1 {
		t.Fatalf("tenant units = %d, err=%v, want 1", got, err)
	}
	got, err = metricChargeUnits(tenant.MetricAccountSourcePlatform, queries)
	if err != nil || got != 30 {
		t.Fatalf("platform units = %d, err=%v, want 30 (10 questions x 3 accounts)", got, err)
	}
	if _, err := metricChargeUnits(tenant.MetricAccountSourcePlatform, []*Query{
		{QuestionID: 1, AccountID: 0, Status: QueryStatusSkipped},
	}); err == nil || !strings.Contains(err.Error(), "未扣费") {
		t.Fatalf("all-skipped platform units error = %v", err)
	}
}
