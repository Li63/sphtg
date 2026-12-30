package metric

import (
	"context"
	"errors"
	"sort"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
)

type ProxyRebalance struct {
	DryRun         bool                 `json:"dry_run"`
	Proxies        []ProxyRebalanceLoad `json:"proxies"`
	Plan           []ProxyPlanItem      `json:"plan"`
	AppliedCount   int                  `json:"applied_count"`
	UnchangedCount int                  `json:"unchanged_count"`
	Skipped        []ProxySkippedItem   `json:"skipped"`
}

type ProxyRebalanceLoad struct {
	ID          int64  `json:"id"`
	IP          string `json:"ip"`
	Location    string `json:"location"`
	BeforeCount int    `json:"before_count"`
	AfterCount  int    `json:"after_count"`
}

type ProxyPlanItem struct {
	AccountID     int64  `json:"account_id"`
	PlatformCode  string `json:"platform_code"`
	AccountName   string `json:"account_name"`
	Status        string `json:"status"`
	SourceProxyID int64  `json:"source_proxy_id"`
	TargetProxyID int64  `json:"target_proxy_id"`
	Changed       bool   `json:"changed"`
}

type ProxySkippedItem struct {
	AccountID    int64  `json:"account_id"`
	PlatformCode string `json:"platform_code"`
	AccountName  string `json:"account_name"`
	Reason       string `json:"reason"`
}

func (result *ProxyRebalance) skipBusy(accountID int64, platform, name string) {
	result.Skipped = append(result.Skipped, ProxySkippedItem{AccountID: accountID, PlatformCode: platform, AccountName: name, Reason: "account_busy"})
}

func (account proxyRouteAccount) prefers(candidate, best *ProxyRebalanceLoad, counts map[int64]int) bool {
	if counts[candidate.ID] != counts[best.ID] {
		return counts[candidate.ID] < counts[best.ID]
	}
	if candidate.AfterCount != best.AfterCount {
		return candidate.AfterCount < best.AfterCount
	}
	if account.Pinned && (candidate.ID == account.ProxyID || best.ID == account.ProxyID) {
		return candidate.ID == account.ProxyID
	}
	return candidate.ID < best.ID
}

func planAccountProxies(accounts []proxyRouteAccount, proxies []AccountProxy) *ProxyRebalance {
	platformTotal := make(map[string]int)
	platformBusy := make(map[string]int)
	for _, account := range accounts {
		platformTotal[account.PlatformCode]++
		if account.Busy {
			platformBusy[account.PlatformCode]++
		}
	}
	sort.Slice(accounts, func(left, right int) bool {
		first, second := accounts[left], accounts[right]
		if first.PlatformCode != second.PlatformCode {
			if platformTotal[first.PlatformCode] != platformTotal[second.PlatformCode] {
				return platformTotal[first.PlatformCode] > platformTotal[second.PlatformCode]
			}
			if platformBusy[first.PlatformCode] != platformBusy[second.PlatformCode] {
				return platformBusy[first.PlatformCode] > platformBusy[second.PlatformCode]
			}
			return first.PlatformCode < second.PlatformCode
		}
		if (first.Status == platformaccount.StatusHealthy) != (second.Status == platformaccount.StatusHealthy) {
			return first.Status == platformaccount.StatusHealthy
		}
		return first.ID < second.ID
	})
	result := &ProxyRebalance{
		Proxies: make([]ProxyRebalanceLoad, len(proxies)),
		Plan:    make([]ProxyPlanItem, 0, len(accounts)),
		Skipped: []ProxySkippedItem{},
	}
	loads := make(map[int64]*ProxyRebalanceLoad, len(proxies))
	for index, candidate := range proxies {
		result.Proxies[index] = ProxyRebalanceLoad{ID: candidate.ID, IP: candidate.IP, Location: candidate.Location}
		loads[candidate.ID] = &result.Proxies[index]
	}
	byPlatform := make(map[string]map[int64]int)
	for _, account := range accounts {
		if byPlatform[account.PlatformCode] == nil {
			byPlatform[account.PlatformCode] = make(map[int64]int)
		}
		if load := loads[account.ProxyID]; load != nil {
			load.BeforeCount++
			if account.Busy {
				load.AfterCount++
				byPlatform[account.PlatformCode][account.ProxyID]++
			}
		}
		if account.Busy {
			result.skipBusy(account.ID, account.PlatformCode, account.AccountName)
		}
	}
	for _, account := range accounts {
		if account.Busy {
			continue
		}
		counts := byPlatform[account.PlatformCode]
		best := &result.Proxies[0]
		for index := 1; index < len(result.Proxies); index++ {
			candidate := &result.Proxies[index]
			if account.prefers(candidate, best, counts) {
				best = candidate
			}
		}
		best.AfterCount++
		counts[best.ID]++
		changed := !account.Pinned || account.ProxyID != best.ID
		if !changed {
			result.UnchangedCount++
		}
		result.Plan = append(result.Plan, ProxyPlanItem{
			AccountID: account.ID, PlatformCode: account.PlatformCode, AccountName: account.AccountName,
			Status: account.Status, SourceProxyID: account.ProxyID, TargetProxyID: best.ID, Changed: changed,
		})
	}
	rebalanceImbalancedTotals(result, accounts, loads, byPlatform)
	return result
}

// rebalanceImbalancedTotals smooths residual total-load skew (max-min >= 2)
// caused by busy-account platform constraints without worsening per-platform spread.
func rebalanceImbalancedTotals(
	result *ProxyRebalance,
	accounts []proxyRouteAccount,
	loads map[int64]*ProxyRebalanceLoad,
	byPlatform map[string]map[int64]int,
) {
	if len(result.Proxies) < 2 || len(result.Plan) == 0 {
		return
	}
	pinnedByID := make(map[int64]bool, len(accounts))
	for _, a := range accounts {
		pinnedByID[a.ID] = a.Pinned
	}
	for {
		var maxLoad, minLoad *ProxyRebalanceLoad
		for i := range result.Proxies {
			p := &result.Proxies[i]
			if maxLoad == nil || p.AfterCount > maxLoad.AfterCount {
				maxLoad = p
			}
			if minLoad == nil || p.AfterCount < minLoad.AfterCount {
				minLoad = p
			}
		}
		if maxLoad == nil || minLoad == nil || maxLoad.AfterCount-minLoad.AfterCount < 2 {
			return
		}
		moveIdx := -1
		for i := range result.Plan {
			item := &result.Plan[i]
			if item.TargetProxyID != maxLoad.ID {
				continue
			}
			counts := byPlatform[item.PlatformCode]
			if counts[minLoad.ID]+1 > counts[maxLoad.ID] {
				continue
			}
			if moveIdx == -1 {
				moveIdx = i
				continue
			}
			// Prefer moving an account whose platform has strictly higher count on maxLoad.
			curCounts := byPlatform[result.Plan[moveIdx].PlatformCode]
			if counts[maxLoad.ID]-counts[minLoad.ID] > curCounts[maxLoad.ID]-curCounts[minLoad.ID] {
				moveIdx = i
			}
		}
		if moveIdx == -1 {
			return
		}
		item := &result.Plan[moveIdx]
		wasChanged := item.Changed
		loads[maxLoad.ID].AfterCount--
		loads[minLoad.ID].AfterCount++
		byPlatform[item.PlatformCode][maxLoad.ID]--
		byPlatform[item.PlatformCode][minLoad.ID]++
		item.TargetProxyID = minLoad.ID
		item.Changed = !pinnedByID[item.AccountID] || item.SourceProxyID != item.TargetProxyID
		if wasChanged && !item.Changed {
			result.UnchangedCount++
		} else if !wasChanged && item.Changed {
			result.UnchangedCount--
		}
	}
}

func (s *Service) RebalanceAccountProxies(ctx context.Context, tenantID, operatorID int64, dryRun bool) (*ProxyRebalance, error) {
	routes, accounts, err := s.repo.accountProxySnapshot(ctx, tenantID, true)
	if err != nil {
		return nil, err
	}
	result := planAccountProxies(accounts, routes.Proxies)
	result.DryRun = dryRun
	if dryRun {
		return result, nil
	}
	plan := result.Plan
	result.Plan = result.Plan[:0]
	for _, item := range plan {
		if item.Changed {
			_, err := s.SetAccountProxy(ctx, tenantID, item.AccountID, item.TargetProxyID, operatorID)
			if errors.Is(err, ErrAccountBusy) {
				result.skipBusy(item.AccountID, item.PlatformCode, item.AccountName)
				for index, load := range result.Proxies {
					if load.ID == item.TargetProxyID {
						result.Proxies[index].AfterCount--
					}
					if load.ID == item.SourceProxyID {
						result.Proxies[index].AfterCount++
					}
				}
				continue
			}
			if err != nil {
				return nil, err
			}
			result.AppliedCount++
		}
		result.Plan = append(result.Plan, item)
	}
	return result, nil
}
