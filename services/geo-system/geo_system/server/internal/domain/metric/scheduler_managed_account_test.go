package metric

import (
	"errors"
	"testing"

	"github.com/yuanxujie/geo-system/internal/domain/metric/prober"
	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestSyncPendingQueryAccountsUsesPersistedManagedFailover(t *testing.T) {
	queued := []*Query{
		{ID: 11, AccountID: 100, Status: QueryStatusPending},
		{ID: 12, AccountID: 100, Status: QueryStatusPending},
		{ID: 13, AccountID: 200, Status: QueryStatusPending},
	}
	persisted := []*Query{
		{ID: 11, AccountID: 101, Status: QueryStatusPending},
		{ID: 12, AccountID: 100, Status: QueryStatusDone},
		{ID: 13, AccountID: 200, Status: QueryStatusPending},
	}
	syncPendingQueryAccounts(queued, persisted)
	if queued[0].AccountID != 101 {
		t.Fatalf("future managed query kept stale account %d", queued[0].AccountID)
	}
	if queued[1].AccountID != 100 || queued[2].AccountID != 200 {
		t.Fatalf("terminal/unrelated query assignment changed: %d, %d", queued[1].AccountID, queued[2].AccountID)
	}
}

func TestManagedFailedOperatorAccountsDoNotBounceOnLaterQuestions(t *testing.T) {
	const operatorOrgID int64 = 900
	failed := &managedAccountFailures{causes: map[int64]error{}}
	failed.remember(101, prober.ErrLoginRequired)
	failed.remember(102, prober.ErrAccountBanned)

	// The next question was already rebound to B. It must not run B again.
	runCalls := 0
	err, skipped := runUnlessManagedInvalid(failed, 102, func() error {
		runCalls++
		return nil
	})
	if !skipped || !errors.Is(err, prober.ErrAccountBanned) || runCalls != 0 {
		t.Fatalf("known-invalid B was sent again: skipped=%v err=%v runs=%d", skipped, err, runCalls)
	}

	// Both healthy-looking rows are excluded despite stale persisted health.
	// A third healthy account would be selected once, not every account in pool.
	accounts := []platformaccount.Account{
		{ID: 101, TenantID: operatorOrgID, PlatformCode: "doubao", Status: platformaccount.StatusHealthy},
		{ID: 102, TenantID: operatorOrgID, PlatformCode: "doubao", Status: platformaccount.StatusHealthy},
	}
	exclude := failed.exclusions(102)
	if picked := pickAccountFrom(accounts, operatorOrgID, false, exclude); picked != nil {
		t.Fatalf("A/B exhausted but picked %d", picked.ID)
	}
	accounts = append(accounts, platformaccount.Account{ID: 103, TenantID: operatorOrgID, PlatformCode: "doubao", Status: platformaccount.StatusHealthy})
	if picked := pickAccountFrom(accounts, operatorOrgID, false, exclude); picked == nil || picked.ID != 103 {
		t.Fatalf("replacement should be only C, got %+v", picked)
	}
}
