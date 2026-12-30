package selfmedia

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

func TestNightlyHealthSweepPagesAllAccountsAndContinuesAfterFailure(t *testing.T) {
	accounts := make([]platformaccount.Account, 115)
	for i := range accounts {
		accounts[i] = platformaccount.Account{ID: int64(i + 1), TenantID: 42}
	}
	accounts[50].TenantID = 0 // public pool must be checked too
	var mu sync.Mutex
	visited := make(map[int64]int)
	active, maxActive := 0, 0
	list := func(afterID int64) ([]platformaccount.Account, error) {
		start := int(afterID)
		if start >= len(accounts) {
			return nil, nil
		}
		end := start + nightlyHealthBatchSize
		if end > len(accounts) {
			end = len(accounts)
		}
		return accounts[start:end], nil
	}
	check := func(_ context.Context, tenantID, accountID int64) error {
		mu.Lock()
		active++
		if active > maxActive {
			maxActive = active
		}
		visited[accountID] = int(tenantID)
		mu.Unlock()
		time.Sleep(time.Millisecond)
		mu.Lock()
		active--
		mu.Unlock()
		if accountID == 31 {
			return errors.New("temporary platform error")
		}
		return nil
	}
	attempted, failed, err := runNightlyHealthSweep(context.Background(), list, check, zap.NewNop())
	if err != nil || attempted != 115 || failed != 1 {
		t.Fatalf("sweep result: attempted=%d failed=%d err=%v", attempted, failed, err)
	}
	if len(visited) != 115 || visited[51] != 0 {
		t.Fatalf("missing account or public pool: count=%d public_tenant=%d", len(visited), visited[51])
	}
	if maxActive > nightlyHealthConcurrency {
		t.Fatalf("max concurrent checks=%d", maxActive)
	}
}
