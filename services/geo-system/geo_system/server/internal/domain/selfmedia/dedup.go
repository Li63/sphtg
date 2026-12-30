package selfmedia

import (
	"errors"
	"time"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/yuanxujie/geo-system/internal/domain/publish"
)

var errCompetingSubmit = errors.New("该文章已有其它发布任务进入最终提交，禁止重复提交")

// 文章去重模式(organizations.selfmedia_dedup_mode;客户在门户「自媒体·发布设置」自助切换)。
//
// 这是叠加在「同一 (租户,文章,账号) 最多一条发布记录」这条基础设施硬幂等之上的**内容策略**:
// 硬幂等只防「选 5 发 30」式记录暴涨(失败也占位、靠 RetryRecord 重发),与本策略正交,永远生效;
// 本策略额外限制「同一篇文章铺到多少个平台/账号」,防同文软文多平台重复被大模型判成垃圾推广。
const (
	DedupModeNone        = "none"         // 不去重:同一篇可发到所有平台/账号(仅基础设施硬幂等)
	DedupModeAll         = "all"          // 全部去重:每篇全网只发一次(一个平台一个账号)
	DedupModePerPlatform = "per_platform" // 单平台去重:同一篇在每个平台只发一次(同平台多账号不重复),跨平台可发
)

// defaultDedupMode 未配置/脏值时回落:'all' = 默认开启最强保护(本能力的初衷)。
const defaultDedupMode = DedupModeAll

// IsValidDedupMode 是否合法去重模式(handler 入参校验用)。
func IsValidDedupMode(mode string) bool {
	switch mode {
	case DedupModeNone, DedupModeAll, DedupModePerPlatform:
		return true
	default:
		return false
	}
}

// NormalizeDedupMode 空串/未知值归一到默认模式(读取侧统一入口)。
func NormalizeDedupMode(mode string) string {
	if IsValidDedupMode(mode) {
		return mode
	}
	return defaultDedupMode
}

// dedupModeForTenant 读企业当前的去重模式(轻量列查询,与 isProxyDedicated 同口径,
// 不经 tenant.Service 以避免热路径多拉整行;查不到/出错按默认 'all' 保守处理)。
func (s *Service) dedupModeForTenant(tenantID int64) string {
	var mode string
	err := s.db.Table("organizations").
		Where("id = ?", tenantID).
		Select("selfmedia_dedup_mode").Scan(&mode).Error
	if err != nil {
		s.log.Warn("selfmedia read selfmedia_dedup_mode failed, fallback default",
			zap.Int64("tenant", tenantID), zap.String("default", defaultDedupMode), zap.Error(err))
		return defaultDedupMode
	}
	return NormalizeDedupMode(mode)
}

// activeDedupStatuses 参与「内容去重」的活跃状态:排队中/发布中/已发布/结果未知。
//
// 关键:**不含 failed** —— 失败说明那个平台没发成功,理应允许换平台/账号重投;若失败也挡去重,
// 一篇文章在某平台发失败后就永远发不到别处了。这与基础设施硬幂等(连 failed 也占位、靠 Retry 重发
// 同一条)正交:硬幂等针对「同一账号同一篇」,本策略针对「同一篇的其它平台/账号」。
// unknown means the final submit may already have reached the platform. It
// must consume the same safety slot and daily allowance as success; otherwise
// a lost response could let another account/channel submit the same content or
// exceed the account's configured daily cap.
var activeDedupStatuses = []string{
	publish.StatusPending,
	publish.StatusRunning,
	publish.StatusSuccess,
	publish.StatusUnknown,
}

// dedupConflict 按去重模式判断「把 articleID 派发到 accountID(属 platformCode)」是否与该文章
// 在**其它账号**上的活跃记录冲突。返回 (是否冲突, 跳过原因文案, 查询错误)。
//
//   - DedupModeNone:永不冲突(只靠基础设施硬幂等)。
//   - DedupModeAll:该文章在任意其它账号有活跃记录即冲突(每篇全网一次)。
//   - DedupModePerPlatform:该文章在**同平台**其它账号有活跃记录即冲突(同平台不重复)。
//
// 一律排除本账号(account_id <> ?):本账号自身的已有记录由调用方的「基础设施硬幂等」守卫负责
// (其文案更贴切,如「已有进行中的发布」「请到记录里重试」),本函数只管跨账号/跨平台的内容策略。
func (s *Service) dedupConflict(mode string, tenantID, articleID, accountID int64, platformCode string) (bool, string, error) {
	switch mode {
	case DedupModeAll:
		// platform_code IN AllCodes():publish_records 与媒体广场(meiti)共用,meiti 记录 account_id=0、
		// platform_code 非自媒体码。不限定平台会把「同文已投媒体广场」误判成去重冲突,导致默认全部去重下
		// 该文章对所有自媒体账号都发不出。只在自媒体记录范围内判去重。
		var n int64
		if err := s.db.Model(&publish.Record{}).
			Where("tenant_id = ? AND article_id = ? AND account_id <> ? AND platform_code IN ? AND status IN ?",
				tenantID, articleID, accountID, AllCodes(), activeDedupStatuses).
			Count(&n).Error; err != nil {
			return false, "", err
		}
		if n > 0 {
			return true, "已开启「全部去重」:该文章已发布/排队到其它平台账号,每篇文章全网只发一次;如需多平台铺量请在「自媒体·发布设置」切换去重模式,或为每个平台单独生成文章", nil
		}
	case DedupModePerPlatform:
		var n int64
		if err := s.db.Model(&publish.Record{}).
			Where("tenant_id = ? AND article_id = ? AND platform_code = ? AND account_id <> ? AND status IN ?",
				tenantID, articleID, platformCode, accountID, activeDedupStatuses).
			Count(&n).Error; err != nil {
			return false, "", err
		}
		if n > 0 {
			return true, "已开启「单平台去重」:该文章已在本平台的其它账号发布/排队,同一平台不重复发布", nil
		}
	}
	return false, "", nil
}

// lockArticleForPublish is the cross-channel serialization point. Both online
// and desktop claims/checkpoints lock the same durable article row before
// deciding whether dedup policy permits another irreversible submission.
func lockArticleForPublish(tx *gorm.DB, rec publish.Record) error {
	var row struct{ ID int64 }
	return tx.Table("articles").Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id").Where("id = ? AND tenant_id = ?", rec.ArticleID, rec.TenantID).
		Take(&row).Error
}

func dedupModeForTenantTx(tx *gorm.DB, tenantID int64) string {
	var mode string
	if err := tx.Table("organizations").Where("id = ?", tenantID).
		Select("selfmedia_dedup_mode").Scan(&mode).Error; err != nil {
		return defaultDedupMode
	}
	return NormalizeDedupMode(mode)
}

// lockArticleAndCheckClaim prevents two channels from both moving tasks for
// the same article into running. Pending siblings are intentionally ignored:
// after this transaction commits, the winner is running and blocks the next
// serialized claimant. A failed winner therefore allows a later safe claim.
func (s *Service) lockArticleAndCheckClaim(tx *gorm.DB, rec publish.Record) (bool, error) {
	if err := lockArticleForPublish(tx, rec); err != nil {
		return false, err
	}
	if blocked, err := douyinGroupRecordConflict(tx, rec, false); err != nil {
		return false, err
	} else if blocked {
		if err := tx.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND final_submit_started_at IS NULL", rec.ID, publish.StatusPending).
			Updates(map[string]any{"status": publish.StatusFailed, "error_code": "duplicate",
				"error_message": "该文章在同一抖音账号已有发布记录，已阻止跨入口重复提交", "updated_at": time.Now()}).Error; err != nil {
			return false, err
		}
		return true, nil
	}
	// User-configurable dedup may allow the same article on multiple accounts,
	// but an ambiguous submission on this platform is never safe to fan out.
	// This guard also covers legacy failed/pending rows that retain a durable
	// checkpoint or receipt and therefore are absent from activeDedupStatuses.
	if blocked, err := hasAmbiguousPlatformSubmit(tx, rec); err != nil {
		return false, err
	} else if blocked {
		if err := tx.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND final_submit_started_at IS NULL", rec.ID, publish.StatusPending).
			Updates(map[string]any{
				"status": publish.StatusFailed, "error_code": "duplicate",
				"error_message": "该文章在本平台已有最终提交结果待核验的记录，已阻止换号重复发布",
				"updated_at":    time.Now(),
			}).Error; err != nil {
			return false, err
		}
		return true, nil
	}
	mode := dedupModeForTenantTx(tx, rec.TenantID)
	q := tx.Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND id <> ? AND platform_code IN ?",
			rec.TenantID, rec.ArticleID, rec.ID, AllCodes()).
		Where("status IN ?", []string{publish.StatusRunning, publish.StatusSuccess, publish.StatusUnknown})
	q = claimDedupScope(q, mode, rec)
	var matches []struct {
		ID     int64
		Status string
	}
	// Claim transactions run at READ COMMITTED. The article row above is the
	// mutex, so this statement sees the previously committed winner without
	// also locking that winner's record. Avoiding the extra record lock matters:
	// final-checkpoint paths already hold their own record before waiting for the
	// article row, and article -> sibling-record would create an avoidable
	// deadlock cycle with that record -> article order.
	if err := q.Select("id, status").Limit(1).Find(&matches).Error; err != nil {
		return false, err
	}
	if len(matches) == 0 {
		return false, nil
	}
	// A running sibling is only a temporary claim conflict, so the current
	// record stays pending and may proceed if that sibling fails before submit.
	// Success/unknown are durable dedup evidence: retire the pending sibling now
	// instead of leaving it in an endless claim loop.
	if matches[0].Status == publish.StatusSuccess || matches[0].Status == publish.StatusUnknown {
		message := "该文章已有受去重策略保护的发布结果，跳过重复发布"
		if matches[0].Status == publish.StatusUnknown {
			message = "该文章已有最终提交结果待核验的记录，已阻止重复发布"
		}
		if err := tx.Model(&publish.Record{}).
			Where("id = ? AND status = ? AND final_submit_started_at IS NULL", rec.ID, publish.StatusPending).
			Updates(map[string]any{
				"status": publish.StatusFailed, "error_code": "duplicate",
				"error_message": message, "updated_at": time.Now(),
			}).Error; err != nil {
			return false, err
		}
	}
	return true, nil
}

// lockArticleAndRejectCompetingSubmit is the last cross-channel gate before an
// irreversible click. It tolerates human edits: identity is the record,
// article and attempt, while the editor's final-content hash is audited
// separately. Only durable final-submit evidence from a dedup sibling blocks.
func (s *Service) lockArticleAndRejectCompetingSubmit(tx *gorm.DB, rec publish.Record) error {
	if err := lockArticleForPublish(tx, rec); err != nil {
		return err
	}
	if blocked, err := douyinGroupRecordConflict(tx, rec, true); err != nil {
		return err
	} else if blocked {
		return errCompetingSubmit
	}
	if blocked, err := hasAmbiguousPlatformSubmit(tx, rec); err != nil {
		return err
	} else if blocked {
		return errCompetingSubmit
	}
	mode := dedupModeForTenantTx(tx, rec.TenantID)
	q := tx.Model(&publish.Record{}).
		Where("tenant_id = ? AND article_id = ? AND id <> ? AND platform_code IN ?",
			rec.TenantID, rec.ArticleID, rec.ID, AllCodes()).
		Where(`(final_submit_started_at IS NOT NULL OR status IN ? OR
			COALESCE(platform_post_id, '') <> '' OR COALESCE(published_url, '') <> '' OR published_at IS NOT NULL)`,
			[]string{publish.StatusSuccess, publish.StatusUnknown})
	q = claimDedupScope(q, mode, rec)
	var matches []struct{ ID int64 }
	// The locked article row serializes every competing checkpoint. A plain
	// READ COMMITTED read is sufficient and avoids locking a sibling record
	// that another checkpoint may already own while waiting for this article.
	if err := q.Select("id").Limit(1).Find(&matches).Error; err != nil {
		return err
	}
	if len(matches) > 0 {
		return errCompetingSubmit
	}
	return nil
}

// hasAmbiguousPlatformSubmit is a hard safety boundary independent of the
// tenant's content-distribution preference. A success may intentionally be
// published to another account when dedup=none, but an unknown result or a
// non-success row with durable submit evidence cannot be repeated safely.
func hasAmbiguousPlatformSubmit(tx *gorm.DB, rec publish.Record) (bool, error) {
	var siblings []publish.Record
	if err := tx.Select("id, status, execution_channel, error_code, extra, final_submit_started_at, platform_post_id, published_url, published_at").
		Where("tenant_id = ? AND article_id = ? AND platform_code = ? AND id <> ?",
			rec.TenantID, rec.ArticleID, rec.PlatformCode, rec.ID).
		Find(&siblings).Error; err != nil {
		return false, err
	}
	for _, sibling := range siblings {
		if sibling.Status == publish.StatusUnknown ||
			(sibling.Status != publish.StatusSuccess && RecordHasFinalSubmitEvidence(sibling)) {
			return true, nil
		}
		// A manually retried record keeps its previous submit evidence in an
		// append-only event, even when the current attempt is only pending/failed.
		if sibling.Status != publish.StatusSuccess {
			historical, err := hasManualSubmitHistory(tx, sibling.ID)
			if err != nil {
				return false, err
			}
			if historical {
				return true, nil
			}
		}
	}
	return false, nil
}

func claimDedupScope(q *gorm.DB, mode string, rec publish.Record) *gorm.DB {
	// Same account/article is a hard idempotency boundary in every mode.
	switch mode {
	case DedupModeAll:
		return q
	case DedupModePerPlatform:
		return q.Where("(account_id = ? OR platform_code = ?)", rec.AccountID, rec.PlatformCode)
	default:
		return q.Where("account_id = ?", rec.AccountID)
	}
}
