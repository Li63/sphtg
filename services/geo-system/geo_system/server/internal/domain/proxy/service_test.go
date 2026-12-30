package proxy

import (
	"testing"
	"time"
)

func TestQuotaStateThresholds(t *testing.T) {
	tests := []struct {
		ratio float64
		want  string
	}{
		{0.79, QuotaStateNormal},
		{0.80, QuotaStateWarning},
		{0.90, QuotaStateDeprioritize},
		{0.9499, QuotaStateDeprioritize},
		{0.95, QuotaStateBlocked},
		{1.10, QuotaStateBlocked},
	}
	for _, tt := range tests {
		if got := quotaState(tt.ratio); got != tt.want {
			t.Fatalf("quotaState(%v) = %q, want %q", tt.ratio, got, tt.want)
		}
	}
}

func TestQuotaDisplayMarksStaleSnapshot(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.Local)
	row := &UsageSnapshot{
		PeriodStart: time.Date(2026, 9, 1, 0, 0, 0, 0, time.Local),
		PeriodEnd:   datePtr(time.Date(2026, 9, 30, 0, 0, 0, 0, time.Local)),
		QuotaGB:     10,
		UsedGB:      1.02,
		CapturedAt:  now.Add(-25 * time.Hour),
	}
	if got := quotaDisplay(row, now).State; got != QuotaStateStale {
		t.Fatalf("stale snapshot state = %q, want %q", got, QuotaStateStale)
	}
}

func TestRankProxyCandidates(t *testing.T) {
	last := time.Date(2026, 9, 9, 10, 0, 0, 0, time.Local)
	candidates := []proxyCandidate{
		{proxy: Proxy{ID: 4}, knownUsage: true, usageRatio: 0.32, lastAssignedAt: &last},
		{proxy: Proxy{ID: 2}, knownUsage: true, usageRatio: 0.22},
		{proxy: Proxy{ID: 3}, knownUsage: false},
		{proxy: Proxy{ID: 1}, knownUsage: true, usageRatio: 0.22, lastAssignedAt: &last},
	}
	rankProxyCandidates(candidates)
	want := []int64{2, 1, 4, 3}
	for i, id := range want {
		if candidates[i].proxy.ID != id {
			t.Fatalf("rank position %d = proxy %d, want %d", i, candidates[i].proxy.ID, id)
		}
	}
}

func TestRankProxyCandidatesBalancesFixedTenantsBeforeUsage(t *testing.T) {
	candidates := []proxyCandidate{
		{proxy: Proxy{ID: 1}, knownUsage: true, usageRatio: 0.10, fixedTenantCount: 3},
		{proxy: Proxy{ID: 2}, knownUsage: true, usageRatio: 0.40, fixedTenantCount: 1},
		{proxy: Proxy{ID: 3}, knownUsage: true, usageRatio: 0.20, fixedTenantCount: 1},
	}
	rankFixedProxyCandidates(candidates)
	want := []int64{3, 2, 1}
	for i, id := range want {
		if candidates[i].proxy.ID != id {
			t.Fatalf("rank position %d = proxy %d, want %d", i, candidates[i].proxy.ID, id)
		}
	}
}

func TestProxyUsableDoesNotGiveDedicatedBindingsAnException(t *testing.T) {
	now := time.Date(2026, 9, 9, 12, 0, 0, 0, time.Local)
	expired := now.Add(-time.Minute)
	cases := []struct {
		name string
		p    *Proxy
		want bool
	}{
		{name: "healthy", p: &Proxy{Status: StatusHealthy, Enabled: 1}, want: true},
		{name: "failed", p: &Proxy{Status: StatusFailed, Enabled: 1}, want: false},
		{name: "disabled", p: &Proxy{Status: StatusHealthy, Enabled: 0}, want: false},
		{name: "expired", p: &Proxy{Status: StatusHealthy, Enabled: 1, ExpiresAt: &expired}, want: false},
		{name: "missing", p: nil, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := proxyUsable(tc.p, now); got != tc.want {
				t.Fatalf("proxyUsable() = %v, want %v", got, tc.want)
			}
		})
	}
}

func datePtr(v time.Time) *time.Time { return &v }
