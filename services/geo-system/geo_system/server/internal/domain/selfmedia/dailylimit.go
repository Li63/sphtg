package selfmedia

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/yuanxujie/geo-system/internal/domain/platformaccount"
	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

// beijingZone 北京时区(+08:00,固定数字偏移,不受 UTC 宿主机影响)。「每日上限」按北京自然日计。
var beijingZone = time.FixedZone("CST", 8*3600)

// startOfTodayBeijing 北京时区「今天 00:00」对应的绝对时刻。
// 作为绝对时刻传给 DB(created_at >= ?),驱动按连接 loc 归一比较,与存库口径一致。
func startOfTodayBeijing() time.Time {
	start, _ := beijingDayBounds(time.Now())
	return start
}

func beijingDayBounds(at time.Time) (time.Time, time.Time) {
	local := at.In(beijingZone)
	y, m, d := local.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, beijingZone)
	return start, start.AddDate(0, 0, 1)
}

// countTodayForAccount 统计某账号「今天(北京)已提交/发布」的发布记录条数:
// status IN(排队中/发布中/已发布/结果未知)。unknown 可能已真实发布,必须占额度;
// failed 明确未提交,不占当日额度。用于每日上限软限流。
func (s *Service) countTodayForAccount(accountID int64) (int64, error) {
	return s.countTodayForAccounts([]int64{accountID})
}

func (s *Service) countTodayForAccounts(accountIDs []int64) (int64, error) {
	var n int64
	// platform_code IN AllCodes():与本域其它查询(ListRecords/DeleteRecord)同口径,
	// 只数自媒体发布记录(account_id 已唯一归属一租户一账号,这层为防御性一致)。
	err := s.db.Model(&publish.Record{}).
		Where("account_id IN ? AND platform_code IN ? AND status IN ? AND created_at >= ?",
			accountIDs, AllCodes(), activeDedupStatuses, startOfTodayBeijing()).
		Count(&n).Error
	return n, err
}

// claimDailyLimitReachedTx is the hard claim-time daily quota gate shared by
// online and desktop executors. Dispatch performs an earlier soft check, but a
// pending task may wait offline across midnight or race another channel. Every
// claimant already holds the platform account row lock before calling this
// helper, so the count and pending -> running transition are serialized across
// channels and tenants (including public-pool accounts).
//
// Pending rows do not consume this hard gate: the current row would otherwise
// block itself. Running rows consume it from their latest claim/heartbeat time;
// submitted rows prefer the durable checkpoint/published timestamp. Legacy
// receipt evidence is counted even if its status was not normalized yet.
func claimDailyLimitReachedTx(tx *gorm.DB, accountID, excludeRecordID int64, limit int, now time.Time) (bool, error) {
	return claimDailyLimitReachedForAccountsTx(tx, []int64{accountID}, excludeRecordID, limit, now)
}

func claimDailyLimitReachedForAccountsTx(tx *gorm.DB, accountIDs []int64, excludeRecordID int64, limit int, now time.Time) (bool, error) {
	if tx == nil || len(accountIDs) == 0 || limit <= 0 {
		return false, nil
	}
	start, end := beijingDayBounds(now)
	effectiveAt := `COALESCE(final_submit_started_at, published_at, updated_at, created_at)`
	var count int64
	err := tx.Model(&publish.Record{}).
		Where("account_id IN ? AND id <> ? AND platform_code IN ?", accountIDs, excludeRecordID, AllCodes()).
		Where(`(status IN ? OR final_submit_started_at IS NOT NULL OR
			COALESCE(platform_post_id, '') <> '' OR COALESCE(published_url, '') <> '' OR published_at IS NOT NULL)`,
			[]string{publish.StatusRunning, publish.StatusSuccess, publish.StatusUnknown}).
		Where(effectiveAt+" >= ? AND "+effectiveAt+" < ?", start, end).
		Count(&count).Error
	return count >= int64(limit), err
}

// SetAccountDailyLimit 企业为自有自媒体账号设置「每日发布上限」(0=不限)。
// 校验账号确属本企业的已知自媒体平台账号,防把上限误设到 AI 测评账号上。
func (s *Service) SetAccountDailyLimit(tenantID, accountID int64, limit int) error {
	acc, err := s.accounts.Get(tenantID, accountID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if !IsKnownPlatform(acc.PlatformCode) {
		return ErrPlatformDisabled
	}
	ids, _, err := douyinAccountIDs(s.db, tenantID, accountID)
	if err != nil {
		return err
	}
	if len(ids) == 1 {
		return s.accounts.SetDailyPublishLimit(tenantID, accountID, limit)
	}
	return s.db.Model(&platformaccount.Account{}).
		Where("tenant_id = ? AND id IN ?", tenantID, ids).
		Updates(map[string]any{"daily_publish_limit": limit, "updated_at": time.Now()}).Error
}
